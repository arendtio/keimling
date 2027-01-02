package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const charterVersion = 2
const charterRecentCap = 24
const charterFindingsCap = 40
const charterQuestionsCap = 12
const charterConstraintsCap = 12

// Charter is the durable structured model context (JSON source of truth).
type Charter struct {
	Version       int            `json:"version"`
	Goal          string         `json:"goal,omitempty"`
	Plan          []PlanStep     `json:"plan,omitempty"`
	ActiveID      string         `json:"active_id,omitempty"`
	PlanRevision  int            `json:"plan_revision,omitempty"`
	PlanHistory   []PlanRevision `json:"plan_history,omitempty"`
	Findings      []string       `json:"findings,omitempty"`
	OpenQuestions []string       `json:"open_questions,omitempty"`
	Constraints   []string       `json:"constraints,omitempty"`
	Recent        []string       `json:"recent,omitempty"` // short notes not yet folded into fields
	// Explicit marks charter fields set deliberately by a tool or the user
	// (update_charter or the context write path), keyed by field name with
	// value "tool" or "user". refreshCharter preserves explicitly set fields
	// and folds new material only into the rest. Old charter files without
	// this key load normally (nil map).
	Explicit map[string]string `json:"explicit,omitempty"`
}

// PlanRevision is the archived plan before an explicit replace_plan call.
type PlanRevision struct {
	Revision int        `json:"revision"`
	Reason   string     `json:"reason,omitempty"`
	Plan     []PlanStep `json:"plan,omitempty"`
	ActiveID string     `json:"active_id,omitempty"`
}

func charterPath(sessionPath string) string {
	return sessionPath + ".charter.json"
}

func loadCharter(sessionPath string) (*Charter, error) {
	p := charterPath(sessionPath)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return &Charter{Version: charterVersion}, nil
		}
		return nil, err
	}
	var c Charter
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.Version == 0 {
		c.Version = charterVersion
	}
	c.normalize()
	return &c, nil
}

func saveCharter(sessionPath string, c *Charter) error {
	if c == nil {
		c = &Charter{Version: charterVersion}
	}
	c.Version = charterVersion
	c.clamp()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	p := charterPath(sessionPath)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	bumpSessionViewRevision()
	return nil
}

func (c *Charter) normalize() {
	if c == nil {
		return
	}
	c.Plan = normalizeStoredPlan(c.Plan)
	for i := range c.PlanHistory {
		c.PlanHistory[i].Plan = normalizeStoredPlan(c.PlanHistory[i].Plan)
	}
	if len(c.Plan) > 0 && c.PlanRevision == 0 {
		c.PlanRevision = 1
	}
	c.ActiveID = strings.TrimSpace(c.ActiveID)
	c.clamp()
}

func (c *Charter) clamp() {
	if c == nil {
		return
	}
	if len(c.Findings) > charterFindingsCap {
		c.Findings = c.Findings[len(c.Findings)-charterFindingsCap:]
	}
	if len(c.OpenQuestions) > charterQuestionsCap {
		c.OpenQuestions = c.OpenQuestions[len(c.OpenQuestions)-charterQuestionsCap:]
	}
	if len(c.Constraints) > charterConstraintsCap {
		c.Constraints = c.Constraints[len(c.Constraints)-charterConstraintsCap:]
	}
	if len(c.Recent) > charterRecentCap {
		c.Recent = c.Recent[len(c.Recent)-charterRecentCap:]
	}
	if len(c.PlanHistory) > planHistoryCap {
		c.PlanHistory = c.PlanHistory[len(c.PlanHistory)-planHistoryCap:]
	}
	if c.ActiveID != "" {
		n := planFind(c.Plan, c.ActiveID)
		if n == nil || len(n.Children) > 0 || planTerminal(n.Status) {
			c.ActiveID = ""
		}
	}
	if c.ActiveID == "" {
		c.ActiveID = planDefaultActiveID(c.Plan)
	}
}

func (c *Charter) Empty() bool {
	if c == nil {
		return true
	}
	return strings.TrimSpace(c.Goal) == "" &&
		len(c.Plan) == 0 &&
		len(c.PlanHistory) == 0 &&
		len(c.Findings) == 0 &&
		len(c.OpenQuestions) == 0 &&
		len(c.Constraints) == 0 &&
		len(c.Recent) == 0
}

// ReplacePlan archives the previous plan with the reason and installs a new one.
// It returns the new revision number. Initial plans start at revision 1.
func (c *Charter) ReplacePlan(plan []PlanStep, activeID, reason string) int {
	if c == nil {
		return 0
	}
	if len(c.Plan) > 0 || c.PlanRevision > 0 {
		rev := c.PlanRevision
		if rev == 0 {
			rev = 1
		}
		c.PlanHistory = append(c.PlanHistory, PlanRevision{
			Revision: rev,
			Reason:   strings.TrimSpace(reason),
			Plan:     clonePlanSteps(c.Plan),
			ActiveID: c.ActiveID,
		})
		c.PlanRevision = rev + 1
	} else {
		c.PlanRevision = 1
	}
	c.Plan = clonePlanSteps(plan)
	c.ActiveID = strings.TrimSpace(activeID)
	c.clamp()
	return c.PlanRevision
}

func (c *Charter) AppendFinding(note string) {
	note = strings.TrimSpace(note)
	if c == nil || note == "" {
		return
	}
	c.Findings = append(c.Findings, note)
	c.clamp()
}

func (c *Charter) AppendQuestion(q string) {
	q = strings.TrimSpace(q)
	if c == nil || q == "" {
		return
	}
	c.OpenQuestions = append(c.OpenQuestions, q)
	c.clamp()
}

func (c *Charter) AppendRecent(note string) {
	note = strings.TrimSpace(note)
	if c == nil || note == "" {
		return
	}
	c.Recent = append(c.Recent, note)
	c.clamp()
}

// Charter fields that update_charter and the user write path may set.
// "recent" is compression territory and "plan" belongs to the plan tools.
const (
	charterFieldGoal          = "goal"
	charterFieldFindings      = "findings"
	charterFieldConstraints   = "constraints"
	charterFieldOpenQuestions = "open_questions"
)

// charterExplicitTool / charterExplicitUser are the Explicit marker values.
const (
	charterExplicitTool = "tool"
	charterExplicitUser = "user"
)

// charterEntry is one charter entry with an optional source pointer
// (path:line, event id, section id). The source travels as part of the
// stored string so every renderer shows it without a parallel structure.
type charterEntry struct {
	Text   string
	Source string
}

// String renders the entry with its source suffix when a source is present.
func (e charterEntry) String() string {
	text := strings.TrimSpace(e.Text)
	source := strings.TrimSpace(e.Source)
	if source == "" {
		return text
	}
	return text + " (source: " + source + ")"
}

// isCharterField reports whether name is a field the update tools may set.
func isCharterField(name string) bool {
	switch name {
	case charterFieldGoal, charterFieldFindings, charterFieldConstraints, charterFieldOpenQuestions:
		return true
	}
	return false
}

// setCharterField replaces one charter field with the given entries and marks
// it explicitly set (by = charterExplicitTool or charterExplicitUser). An
// empty entry list clears the field but keeps the explicit marker, so a
// deliberate clear survives the next compression refresh.
func (c *Charter) setCharterField(name string, entries []charterEntry, by string) error {
	if c == nil {
		return fmt.Errorf("no charter")
	}
	if !isCharterField(name) {
		return fmt.Errorf("unknown charter field %q", name)
	}
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		if s := e.String(); s != "" {
			lines = append(lines, s)
		}
	}
	switch name {
	case charterFieldGoal:
		if len(lines) == 0 {
			c.Goal = ""
		} else {
			c.Goal = lines[0]
		}
	case charterFieldFindings:
		c.Findings = lines
	case charterFieldConstraints:
		c.Constraints = lines
	case charterFieldOpenQuestions:
		c.OpenQuestions = lines
	}
	if c.Explicit == nil {
		c.Explicit = map[string]string{}
	}
	c.Explicit[name] = by
	c.clamp()
	return nil
}

// resetCharterField clears one charter field and removes its explicit marker,
// returning the field to compression ownership.
func (c *Charter) resetCharterField(name string) error {
	if c == nil {
		return fmt.Errorf("no charter")
	}
	if !isCharterField(name) {
		return fmt.Errorf("unknown charter field %q", name)
	}
	switch name {
	case charterFieldGoal:
		c.Goal = ""
	case charterFieldFindings:
		c.Findings = nil
	case charterFieldConstraints:
		c.Constraints = nil
	case charterFieldOpenQuestions:
		c.OpenQuestions = nil
	}
	delete(c.Explicit, name)
	return nil
}

// mergeExplicitCharter builds the refreshed charter on top of next but keeps
// every field a tool or the user set explicitly from cur. The markers travel
// with the values, so later refreshes keep protecting them.
func mergeExplicitCharter(cur, next *Charter) *Charter {
	if cur == nil || next == nil {
		return next
	}
	for field := range cur.Explicit {
		switch field {
		case charterFieldGoal:
			next.Goal = cur.Goal
		case charterFieldFindings:
			next.Findings = cur.Findings
		case charterFieldConstraints:
			next.Constraints = cur.Constraints
		case charterFieldOpenQuestions:
			next.OpenQuestions = cur.OpenQuestions
		}
	}
	if len(cur.Explicit) > 0 {
		next.Explicit = cur.Explicit
	}
	return next
}

func writePlanMarkdown(b *strings.Builder, nodes []PlanStep, activeID string, depth int) {
	for i := range nodes {
		n := nodes[i]
		indent := strings.Repeat("  ", depth)
		mark := "- "
		if activeID != "" && n.ID == activeID {
			mark = "→ "
		}
		fmt.Fprintf(b, "%s%s[%s] %s %s\n", indent, mark, n.Status, n.ID, n.Step)
		writePlanMarkdown(b, n.Children, activeID, depth+1)
	}
}

// RenderMarkdown is the model- and GUI-facing view of the charter.
func (c *Charter) RenderMarkdown() string {
	if c == nil || c.Empty() {
		return "_Charter empty._"
	}
	var b strings.Builder
	b.WriteString("# Project charter\n")
	if g := strings.TrimSpace(c.Goal); g != "" {
		b.WriteString("\n## Goal\n")
		b.WriteString(g)
		b.WriteByte('\n')
	}
	if len(c.Plan) > 0 {
		b.WriteString("\n## Plan\n")
		writePlanMarkdown(&b, c.Plan, c.ActiveID, 0)
		if n := planFind(c.Plan, c.ActiveID); n != nil {
			fmt.Fprintf(&b, "\nActive task: %s %s\n", n.ID, n.Step)
		}
		if c.PlanRevision > 0 {
			fmt.Fprintf(&b, "Plan revision: %d\n", c.PlanRevision)
		}
	}
	if len(c.PlanHistory) > 0 {
		prev := c.PlanHistory[len(c.PlanHistory)-1]
		fmt.Fprintf(&b, "\n## Previous plan (revision %d", prev.Revision)
		if prev.Reason != "" {
			fmt.Fprintf(&b, ", replaced: %s", prev.Reason)
		}
		b.WriteString(")\n")
		writePlanMarkdown(&b, prev.Plan, prev.ActiveID, 0)
	}
	if len(c.Findings) > 0 {
		b.WriteString("\n## Findings\n")
		for _, f := range c.Findings {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	if len(c.OpenQuestions) > 0 {
		b.WriteString("\n## Open questions\n")
		for _, q := range c.OpenQuestions {
			fmt.Fprintf(&b, "- %s\n", q)
		}
	}
	if len(c.Constraints) > 0 {
		b.WriteString("\n## Constraints\n")
		for _, x := range c.Constraints {
			fmt.Fprintf(&b, "- %s\n", x)
		}
	}
	if len(c.Recent) > 0 {
		b.WriteString("\n## Recent (not yet folded)\n")
		for _, r := range c.Recent {
			fmt.Fprintf(&b, "- %s\n", r)
		}
	}
	return strings.TrimSpace(b.String())
}

func (a *Agent) ensureCharter() *Charter {
	if a == nil {
		return &Charter{Version: charterVersion}
	}
	if a.Charter == nil {
		c, err := loadCharter(a.Cfg.SessionPath)
		if err != nil || c == nil {
			c = &Charter{Version: charterVersion}
		}
		a.Charter = c
	}
	return a.Charter
}

func (a *Agent) persistCharter() error {
	if a == nil {
		return nil
	}
	c := a.ensureCharter()
	if a.Cfg.SessionPath == "" {
		return nil
	}
	if err := saveCharter(a.Cfg.SessionPath, c); err != nil {
		return err
	}
	return a.recordCharterTip()
}
