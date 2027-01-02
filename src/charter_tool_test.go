package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testCharterAgent(t *testing.T) *Agent {
	t.Helper()
	dir := t.TempDir()
	return &Agent{
		Cfg: Config{SessionPath: filepath.Join(dir, "session.jsonl")},
	}
}

func TestUpdateCharterToolSetsFieldsWithSources(t *testing.T) {
	a := testCharterAgent(t)
	out := a.runUpdateCharterTool(`{
		"goal": {"text": "Ship the charter edit tool", "source": "orders/otter-017/order.md"},
		"constraints": [
			{"text": "recent is compression territory", "source": "src/charter_refresh.go:78"},
			{"text": "no silent corruption", "source": ""}
		],
		"findings": [{"text": "refreshCharter wholesale-overwrites", "source": "charter_refresh.go:78"}],
		"open_questions": null
	}`)
	if strings.HasPrefix(out, "update_charter error") {
		t.Fatal(out)
	}
	c := a.ensureCharter()
	if c.Goal != "Ship the charter edit tool (source: orders/otter-017/order.md)" {
		t.Fatalf("goal: %q", c.Goal)
	}
	if len(c.Constraints) != 2 || c.Constraints[0] != "recent is compression territory (source: src/charter_refresh.go:78)" {
		t.Fatalf("constraints: %v", c.Constraints)
	}
	if c.Constraints[1] != "no silent corruption" {
		t.Fatalf("constraint without source: %q", c.Constraints[1])
	}
	if len(c.OpenQuestions) != 0 {
		t.Fatalf("null field must stay untouched: %v", c.OpenQuestions)
	}
	if c.Explicit[charterFieldGoal] != charterExplicitTool || c.Explicit[charterFieldConstraints] != charterExplicitTool {
		t.Fatalf("explicit markers: %v", c.Explicit)
	}
	if _, ok := c.Explicit[charterFieldOpenQuestions]; ok {
		t.Fatal("null field must not be marked")
	}
	// Persisted and rendered with sources visible.
	got, err := loadCharter(a.Cfg.SessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Constraints) != 2 || got.Explicit[charterFieldConstraints] != charterExplicitTool {
		t.Fatalf("persisted: %+v", got)
	}
	md := got.RenderMarkdown()
	if !strings.Contains(md, "src/charter_refresh.go:78") {
		t.Fatalf("source missing in render:\n%s", md)
	}
}

func TestUpdateCharterToolRejectsBadPayloads(t *testing.T) {
	cases := map[string]string{
		"unknown field":  `{"goal": "g", "recent": ["x"]}`,
		"plan rejected":  `{"plan": [{"step": "s"}]}`,
		"typo field":     `{"goal": "g", "constraint": ["x"]}`,
		"malformed json": `{"goal": `,
		"wrong type":     `{"findings": "not an array"}`,
		"bad entry":      `{"findings": [42]}`,
		"empty text":     `{"findings": [{"text": "", "source": ""}]}`,
		"unknown entry":  `{"findings": [{"text": "x", "bogus": 1}]}`,
		"nothing given":  `{"goal": null, "findings": null, "constraints": null, "open_questions": null}`,
	}
	for name, args := range cases {
		a := testCharterAgent(t)
		// Seed the charter so "unchanged" is observable.
		a.ensureCharter().Constraints = []string{"keep me"}
		out := a.runUpdateCharterTool(args)
		if !strings.HasPrefix(out, "update_charter error") {
			t.Fatalf("%s: expected rejection, got %q", name, out)
		}
		c := a.ensureCharter()
		if len(c.Constraints) != 1 || c.Constraints[0] != "keep me" {
			t.Fatalf("%s: charter changed on rejection: %v", name, c.Constraints)
		}
		if len(c.Explicit) != 0 {
			t.Fatalf("%s: marker set on rejection: %v", name, c.Explicit)
		}
	}
}

func TestUpdateCharterToolClearsProvidedEmptyArray(t *testing.T) {
	a := testCharterAgent(t)
	a.ensureCharter().Constraints = []string{"old"}
	out := a.runUpdateCharterTool(`{"constraints": []}`)
	if strings.HasPrefix(out, "update_charter error") {
		t.Fatal(out)
	}
	c := a.ensureCharter()
	if len(c.Constraints) != 0 {
		t.Fatalf("clear failed: %v", c.Constraints)
	}
	if c.Explicit[charterFieldConstraints] != charterExplicitTool {
		t.Fatal("deliberate clear must keep the marker")
	}
}

func TestMergeExplicitCharterKeepsSetFields(t *testing.T) {
	cur := &Charter{
		Goal:        "user goal",
		Constraints: []string{"explicit constraint"},
		Findings:    []string{"explicit finding"},
		Recent:      []string{"old note"},
		Explicit: map[string]string{
			charterFieldGoal:        charterExplicitUser,
			charterFieldConstraints: charterExplicitTool,
		},
	}
	next := &Charter{
		Goal:          "model goal",
		Constraints:   []string{"model constraint"},
		Findings:      []string{"model finding"},
		OpenQuestions: []string{"model question"},
		Recent:        []string{},
	}
	merged := mergeExplicitCharter(cur, next)
	if merged.Goal != "user goal" {
		t.Fatalf("explicit goal overwritten: %q", merged.Goal)
	}
	if len(merged.Constraints) != 1 || merged.Constraints[0] != "explicit constraint" {
		t.Fatalf("explicit constraint overwritten: %v", merged.Constraints)
	}
	// Findings were not explicit: the refresh result wins.
	if len(merged.Findings) != 1 || merged.Findings[0] != "model finding" {
		t.Fatalf("non-explicit findings not folded: %v", merged.Findings)
	}
	if len(merged.OpenQuestions) != 1 || merged.OpenQuestions[0] != "model question" {
		t.Fatalf("non-explicit questions not folded: %v", merged.OpenQuestions)
	}
	if merged.Explicit[charterFieldGoal] != charterExplicitUser || merged.Explicit[charterFieldConstraints] != charterExplicitTool {
		t.Fatalf("markers lost: %v", merged.Explicit)
	}
	if _, ok := merged.Explicit[charterFieldFindings]; ok {
		t.Fatal("marker invented for a folded field")
	}
}

func TestCharterLoadBackwardCompatibleWithoutMarkers(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	old := `{"version":2,"goal":"old goal","constraints":["c1"],"findings":["f1"],"recent":["r1"]}`
	if err := os.WriteFile(charterPath(session), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := loadCharter(session)
	if err != nil {
		t.Fatal(err)
	}
	if c.Goal != "old goal" || len(c.Constraints) != 1 || len(c.Findings) != 1 || len(c.Recent) != 1 {
		t.Fatalf("old charter lost data: %+v", c)
	}
	if len(c.Explicit) != 0 {
		t.Fatalf("old charter invented markers: %v", c.Explicit)
	}
	// Round-trip keeps everything.
	if err := saveCharter(session, c); err != nil {
		t.Fatal(err)
	}
	got, err := loadCharter(session)
	if err != nil {
		t.Fatal(err)
	}
	if got.Goal != c.Goal || len(got.Constraints) != 1 {
		t.Fatalf("round trip: %+v", got)
	}
}

func TestRefreshCharterKeepsExplicitConstraints(t *testing.T) {
	// End-to-end through the merge point refreshCharter uses: the parsed
	// model output never touches an explicit field.
	a := testCharterAgent(t)
	c := a.ensureCharter()
	if _, err := applyUpdateCharter(c, &updateCharterPayload{
		Constraints: []charterEntry{{Text: "must keep", Source: "src/x.go:1"}},
		Present:     map[string]bool{charterFieldConstraints: true},
	}, charterExplicitTool); err != nil {
		t.Fatal(err)
	}
	modelOut := `{"goal":"new goal","constraints":["model wants different"],"findings":["folded"],"open_questions":[],"recent":[]}`
	next, err := parseCharterJSON(modelOut)
	if err != nil {
		t.Fatal(err)
	}
	a.Charter = mergeExplicitCharter(c, next)
	if len(a.Charter.Constraints) != 1 || a.Charter.Constraints[0] != "must keep (source: src/x.go:1)" {
		t.Fatalf("explicit constraint lost in refresh: %v", a.Charter.Constraints)
	}
	if a.Charter.Goal != "new goal" {
		t.Fatalf("non-explicit goal not folded: %q", a.Charter.Goal)
	}
}

func TestUserCharterWriteOverridesToolSet(t *testing.T) {
	a := testCharterAgent(t)
	// An instance agent is the view agent, so writes hit its live charter.
	a.Cfg.AgentInstanceID = "otter-test-instance"
	a.runUpdateCharterTool(`{"constraints": [{"text": "agent wrote this", "source": ""}]}`)
	s := &appServer{agent: a}
	body := strings.NewReader(`{"field": "constraints", "value": ["user fixed this"]}`)
	rec := httptest.NewRecorder()
	s.handleContext(rec, httptest.NewRequest(http.MethodPost, "/api/context", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	c := a.ensureCharter()
	if len(c.Constraints) != 1 || c.Constraints[0] != "user fixed this" {
		t.Fatalf("user override failed: %v", c.Constraints)
	}
	if c.Explicit[charterFieldConstraints] != charterExplicitUser {
		t.Fatalf("marker not user: %v", c.Explicit)
	}
	// User reset returns the field to compression ownership.
	rec = httptest.NewRecorder()
	s.handleContext(rec, httptest.NewRequest(http.MethodPost, "/api/context", strings.NewReader(`{"field": "constraints", "value": null}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status %d: %s", rec.Code, rec.Body.String())
	}
	if len(c.Constraints) != 0 {
		t.Fatalf("reset failed: %v", c.Constraints)
	}
	if _, ok := c.Explicit[charterFieldConstraints]; ok {
		t.Fatal("reset must drop the marker")
	}
}

func TestUserCharterWriteValidates(t *testing.T) {
	a := testCharterAgent(t)
	a.Cfg.AgentInstanceID = "otter-test-instance"
	s := &appServer{agent: a}
	for _, body := range []string{
		`{"field": "recent", "value": ["x"]}`,
		`{"field": "plan", "value": []}`,
		`{"field": "goal", "value": 42}`,
		`{"field": "goal", "bogus": 1}`,
		`{"field": "findings", "value": [{"text": "x", "nope": 2}]}`,
	} {
		rec := httptest.NewRecorder()
		s.handleContext(rec, httptest.NewRequest(http.MethodPost, "/api/context", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	// Goal set with a plain string works.
	rec := httptest.NewRecorder()
	s.handleContext(rec, httptest.NewRequest(http.MethodPost, "/api/context", strings.NewReader(`{"field": "goal", "value": "new goal"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("goal status %d: %s", rec.Code, rec.Body.String())
	}
	if a.ensureCharter().Goal != "new goal" {
		t.Fatalf("goal: %q", a.ensureCharter().Goal)
	}
}

func TestUpdateCharterToolIsRegisteredAndGranted(t *testing.T) {
	found := false
	for _, tool := range definitions(false, false) {
		if name, _ := tool["name"].(string); name == "update_charter" {
			found = true
		}
	}
	if !found {
		t.Fatal("update_charter missing from definitions()")
	}
	inCatalog := false
	for _, tool := range agentToolCatalog() {
		if tool.Name == "update_charter" {
			inCatalog = true
		}
	}
	if !inCatalog {
		t.Fatal("update_charter missing from the tool catalog")
	}
	inGroup := false
	for _, g := range agentToolGroups() {
		for _, name := range g.Write {
			if name == "update_charter" {
				inGroup = true
			}
		}
	}
	if !inGroup {
		t.Fatal("update_charter missing from a grant group")
	}
}

func TestParseCharterEntryPlainAndObject(t *testing.T) {
	e, err := parseCharterEntry(json.RawMessage(`"plain"`))
	if err != nil || e.Text != "plain" || e.Source != "" {
		t.Fatalf("plain: %+v %v", e, err)
	}
	e, err = parseCharterEntry(json.RawMessage(`{"text": "obj", "source": "src/x.go:3"}`))
	if err != nil || e.Text != "obj" || e.Source != "src/x.go:3" {
		t.Fatalf("object: %+v %v", e, err)
	}
	if _, err := parseCharterEntry(json.RawMessage(`{"text": "obj", "extra": 1}`)); err == nil {
		t.Fatal("unknown entry key must be rejected")
	}
}
