package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// update_charter sets or replaces individual charter fields (goal, findings,
// constraints, open_questions) with per-entry source pointers. Fields set
// this way (or by the user through the context write path) are marked
// explicit and survive the next compression refresh untouched. "recent" is
// compression territory and "plan" belongs to the plan tools; both are
// rejected here.

// parseCharterEntry decodes one entry: a plain string or an object with
// text and an optional source (path:line, event id, section id).
func parseCharterEntry(raw json.RawMessage) (charterEntry, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return charterEntry{}, fmt.Errorf("entry is missing")
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return charterEntry{}, err
		}
		return charterEntry{Text: s}, nil
	}
	var obj struct {
		Text   string          `json:"text"`
		Source json.RawMessage `json:"source"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&obj); err != nil {
		return charterEntry{}, fmt.Errorf("entry must be a string or {text, source}: %w", err)
	}
	source := ""
	if len(obj.Source) > 0 && !bytes.Equal(bytes.TrimSpace(obj.Source), []byte("null")) {
		if err := json.Unmarshal(obj.Source, &source); err != nil {
			return charterEntry{}, fmt.Errorf("entry source must be a string: %w", err)
		}
	}
	return charterEntry{Text: obj.Text, Source: source}, nil
}

// parseCharterEntryList decodes an array of entries, or null (absent).
func parseCharterEntryList(raw json.RawMessage) ([]charterEntry, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, false, nil
	}
	if raw[0] != '[' {
		return nil, false, fmt.Errorf("field must be an array of entries or null")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, false, fmt.Errorf("field must be an array of entries or null: %w", err)
	}
	out := make([]charterEntry, 0, len(items))
	for _, item := range items {
		e, err := parseCharterEntry(item)
		if err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	return out, true, nil
}

// updateCharterPayload is the decoded update_charter (or user write) call:
// the entries per provided field and which fields were provided.
type updateCharterPayload struct {
	Goal          []charterEntry
	Findings      []charterEntry
	Constraints   []charterEntry
	OpenQuestions []charterEntry
	Present       map[string]bool
}

// entriesFor returns the entries of one field.
func (p *updateCharterPayload) entriesFor(name string) []charterEntry {
	switch name {
	case charterFieldGoal:
		return p.Goal
	case charterFieldFindings:
		return p.Findings
	case charterFieldConstraints:
		return p.Constraints
	case charterFieldOpenQuestions:
		return p.OpenQuestions
	}
	return nil
}

// parseUpdateCharterArgs decodes the payload strictly: only the four
// settable fields are accepted, everything else (recent, plan, typos) is
// rejected so a malformed call never half-writes the charter. Null fields
// count as not provided and are left untouched.
func parseUpdateCharterArgs(args string) (*updateCharterPayload, error) {
	raw := json.RawMessage(strings.TrimSpace(args))
	if len(raw) == 0 {
		return nil, fmt.Errorf("invalid tool arguments: empty")
	}
	var fields map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fields); err != nil {
		return nil, fmt.Errorf("invalid tool arguments: %w", err)
	}
	out := &updateCharterPayload{Present: map[string]bool{}}
	for name, value := range fields {
		if !isCharterField(name) {
			return nil, fmt.Errorf("unknown field %q; update_charter sets goal, findings, constraints, open_questions (recent and plan are owned elsewhere)", name)
		}
		var entries []charterEntry
		var present bool
		var err error
		if name == charterFieldGoal {
			// goal is a single entry (object or string), not an array.
			raw := bytes.TrimSpace(value)
			if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
				var e charterEntry
				e, err = parseCharterEntry(raw)
				if err != nil {
					return nil, fmt.Errorf("goal: %w", err)
				}
				entries, present = []charterEntry{e}, true
			}
		} else {
			entries, present, err = parseCharterEntryList(value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		if err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		out.Present[name] = true
		switch name {
		case charterFieldGoal:
			out.Goal = entries
		case charterFieldFindings:
			out.Findings = entries
		case charterFieldConstraints:
			out.Constraints = entries
		case charterFieldOpenQuestions:
			out.OpenQuestions = entries
		}
	}
	return out, nil
}

// applyUpdateCharter validates every provided field first and only then
// writes, so a rejected payload leaves the charter unchanged. A provided
// field with empty entries is a deliberate clear: the field empties but
// keeps its explicit marker. Returns a short summary of what changed.
func applyUpdateCharter(c *Charter, p *updateCharterPayload, by string) (string, error) {
	if c == nil {
		return "", fmt.Errorf("no charter")
	}
	if len(p.Present) == 0 {
		return "", fmt.Errorf("nothing to update: provide at least one of goal, findings, constraints, open_questions")
	}
	names := []string{charterFieldGoal, charterFieldFindings, charterFieldConstraints, charterFieldOpenQuestions}
	for _, name := range names {
		if !p.Present[name] {
			continue
		}
		for _, e := range p.entriesFor(name) {
			if strings.TrimSpace(e.Text) == "" {
				return "", fmt.Errorf("%s: entry text must not be empty", name)
			}
		}
	}
	var done []string
	for _, name := range names {
		if !p.Present[name] {
			continue
		}
		entries := p.entriesFor(name)
		if err := c.setCharterField(name, entries, by); err != nil {
			return "", err
		}
		done = append(done, fmt.Sprintf("%s (%d)", name, len(entries)))
	}
	return strings.Join(done, ", "), nil
}

func (a *Agent) runUpdateCharterTool(args string) string {
	p, err := parseUpdateCharterArgs(args)
	if err != nil {
		return "update_charter error: " + err.Error()
	}
	c := a.ensureCharter()
	summary, err := applyUpdateCharter(c, p, charterExplicitTool)
	if err != nil {
		return "update_charter error: " + err.Error()
	}
	if err := a.persistCharter(); err != nil {
		return "update_charter error: persist: " + err.Error()
	}
	a.print(c.RenderMarkdown())
	return "charter updated: " + summary
}
