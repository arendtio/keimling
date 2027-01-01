package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEscalateRecordsAnEntryForTheHuman(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Boss", "Raise problems.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor("").setRecipeTools(recipe.ID, []string{"escalate"}); err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Boss-1")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID}}
	got := a.escalateTool(`{"text":"The merger is blocked on a stale purpose."}`)
	if strings.Contains(got, "error") {
		t.Fatal(got)
	}
	list := listEscalations(0)
	if len(list) != 1 {
		t.Fatalf("escalations = %+v", list)
	}
	if list[0].AgentID != inst.ID || list[0].AgentName != "Boss-1" {
		t.Fatalf("entry = %+v", list[0])
	}
	if !strings.Contains(list[0].Text, "stale purpose") || list[0].CreatedAt.IsZero() {
		t.Fatalf("entry = %+v", list[0])
	}
}

func TestEscalateNeedsAnAgentInstance(t *testing.T) {
	withTempAgentHomes(t)
	a := &Agent{}
	if got := a.escalateTool(`{"text":"hello"}`); !strings.Contains(got, "only available on agent instances") {
		t.Fatalf("got %q", got)
	}
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Boss", "Raise problems.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Boss-1")
	if err != nil {
		t.Fatal(err)
	}
	onInstance := &Agent{Cfg: Config{AgentInstanceID: inst.ID}}
	if got := onInstance.escalateTool(`{"text":"   "}`); !strings.Contains(got, "text required") {
		t.Fatalf("empty text: %q", got)
	}
	if len(listEscalations(0)) != 0 {
		t.Fatal("a rejected call must not write an entry")
	}
}

func TestEscalationsAreListedNewestFirst(t *testing.T) {
	withTempAgentHomes(t)
	first, err := addEscalation("agent-1", "One", "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := addEscalation("agent-2", "Two", "second")
	if err != nil {
		t.Fatal(err)
	}
	list := listEscalations(0)
	if len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("order = %+v", list)
	}
	if one := listEscalations(1); len(one) != 1 || one[0].ID != second.ID {
		t.Fatalf("limit = %+v", one)
	}
}

func TestEscalationsSkipABrokenLine(t *testing.T) {
	withTempAgentHomes(t)
	if _, err := addEscalation("agent-1", "One", "kept"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(escalationPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	list := listEscalations(0)
	if len(list) != 1 || list[0].Text != "kept" {
		t.Fatalf("list = %+v", list)
	}
}

func TestEscalationCanBeMarkedDone(t *testing.T) {
	withTempAgentHomes(t)
	first, err := addEscalation("agent-1", "One", "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addEscalation("agent-2", "Two", "second"); err != nil {
		t.Fatal(err)
	}
	if openEscalations() != 2 {
		t.Fatalf("open = %d", openEscalations())
	}
	if err := markEscalationDone(first.ID, true); err != nil {
		t.Fatal(err)
	}
	if openEscalations() != 1 {
		t.Fatalf("open after done = %d", openEscalations())
	}
	list := listEscalations(0)
	var got *Escalation
	for i := range list {
		if list[i].ID == first.ID {
			got = &list[i]
		}
	}
	if got == nil || !got.Done || got.DoneAt.IsZero() {
		t.Fatalf("entry = %+v", got)
	}
	if err := markEscalationDone(first.ID, false); err != nil {
		t.Fatal(err)
	}
	if openEscalations() != 2 {
		t.Fatalf("open after undo = %d", openEscalations())
	}
	if err := markEscalationDone("esc-missing", true); err == nil {
		t.Fatal("unknown id should fail")
	}
}

// writeEscalationsRaw writes entries straight to escalations.jsonl, oldest
// first, so tests can place done entries outside the reopen window.
func writeEscalationsRaw(t *testing.T, entries ...Escalation) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(escalationPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(escalationPath(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVisibleEscalationsHideDoneEntriesAfterFiveMinutes(t *testing.T) {
	withTempAgentHomes(t)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	writeEscalationsRaw(t,
		Escalation{ID: "esc-open", Text: "open", CreatedAt: now.Add(-3 * time.Hour)},
		Escalation{ID: "esc-done-old", Text: "done old", CreatedAt: now.Add(-2 * time.Hour), Done: true, DoneAt: now.Add(-6 * time.Minute)},
		Escalation{ID: "esc-done-edge", Text: "done exactly five", CreatedAt: now.Add(-time.Hour), Done: true, DoneAt: now.Add(-5 * time.Minute)},
		Escalation{ID: "esc-done-fresh", Text: "done fresh", CreatedAt: now.Add(-10 * time.Minute), Done: true, DoneAt: now.Add(-5*time.Minute + time.Second)},
		Escalation{ID: "esc-done-nodate", Text: "done without done_at", CreatedAt: now.Add(-9 * time.Minute), Done: true},
	)

	visible := visibleEscalationsAt(0, now)
	ids := make([]string, 0, len(visible))
	for _, e := range visible {
		ids = append(ids, e.ID)
	}
	// Newest first; done older than (or exactly) 5 minutes is hidden, an open
	// entry and a done entry without done_at stay visible.
	want := []string{"esc-done-nodate", "esc-done-fresh", "esc-open"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("visible = %v, want %v", ids, want)
	}

	// The file list keeps every entry; hiding happens on read only.
	if all := listEscalations(0); len(all) != 5 {
		t.Fatalf("file list = %d entries, want 5", len(all))
	}
}

func TestVisibleEscalationsLimitAppliesToFilteredList(t *testing.T) {
	withTempAgentHomes(t)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	entries := make([]Escalation, 0, 60)
	// 55 open entries, oldest first.
	for i := 0; i < 55; i++ {
		entries = append(entries, Escalation{
			ID:        "esc-open-" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Text:      "open",
			CreatedAt: now.Add(-time.Duration(55-i) * time.Minute),
		})
	}
	// 10 newer done entries whose window has expired.
	for i := 0; i < 10; i++ {
		entries = append(entries, Escalation{
			ID:        "esc-expired-" + string(rune('a'+i)),
			Text:      "expired",
			CreatedAt: now.Add(-time.Duration(9-i) * time.Minute),
			Done:      true,
			DoneAt:    now.Add(-6 * time.Minute),
		})
	}
	writeEscalationsRaw(t, entries...)

	visible := visibleEscalationsAt(50, now)
	if len(visible) != 50 {
		t.Fatalf("visible limit 50 = %d entries", len(visible))
	}
	for _, e := range visible {
		if strings.HasPrefix(e.ID, "esc-expired-") {
			t.Fatalf("expired done entry slipped into the limited list: %+v", e)
		}
	}
	// The newest visible entry is the last open one that was written.
	if visible[0].ID != "esc-open-cc" {
		t.Fatalf("newest = %q", visible[0].ID)
	}
	// Without a limit the filtered list has all 55 open entries.
	if all := visibleEscalationsAt(0, now); len(all) != 55 {
		t.Fatalf("visible without limit = %d entries", len(all))
	}
}

func TestEscalationFileKeepsExpiredDoneEntries(t *testing.T) {
	withTempAgentHomes(t)
	now := time.Now().UTC()
	writeEscalationsRaw(t,
		Escalation{ID: "esc-a", Text: "open", CreatedAt: now.Add(-time.Hour)},
		Escalation{ID: "esc-e", Text: "expired", CreatedAt: now.Add(-30 * time.Minute), Done: true, DoneAt: now.Add(-10 * time.Minute)},
	)
	before, err := os.ReadFile(escalationPath())
	if err != nil {
		t.Fatal(err)
	}

	// Reading and hiding never touch the file.
	_ = visibleEscalations(0)
	_ = visibleEscalations(50)
	_ = openEscalations()
	afterRead, err := os.ReadFile(escalationPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(afterRead) {
		t.Fatalf("reading changed the file:\nbefore: %s\nafter:  %s", before, afterRead)
	}

	// Done of another entry keeps the expired one in the file.
	if err := markEscalationDone("esc-a", true); err != nil {
		t.Fatal(err)
	}
	all := listEscalations(0)
	if len(all) != 2 || all[0].ID != "esc-e" || all[1].ID != "esc-a" {
		t.Fatalf("file list after done = %+v", all)
	}
	if !all[0].Done || all[0].DoneAt.IsZero() {
		t.Fatalf("expired entry lost its done_at: %+v", all[0])
	}
	// newest first survives the rewrite: esc-a was written last.
	visible := visibleEscalations(0)
	if len(visible) != 1 || visible[0].ID != "esc-a" {
		t.Fatalf("visible after done = %+v", visible)
	}
	if openEscalations() != 0 {
		t.Fatalf("open after done = %d", openEscalations())
	}

	// Reopen within the window: open again, back in the visible list, expired
	// entry still in the file.
	if err := markEscalationDone("esc-a", false); err != nil {
		t.Fatal(err)
	}
	if openEscalations() != 1 {
		t.Fatalf("open after reopen = %d", openEscalations())
	}
	visible = visibleEscalations(0)
	if len(visible) != 1 || visible[0].ID != "esc-a" || visible[0].Done || !visible[0].DoneAt.IsZero() {
		t.Fatalf("visible after reopen = %+v", visible)
	}
	if all := listEscalations(0); len(all) != 2 {
		t.Fatalf("file list after reopen = %d entries", len(all))
	}
}

func TestHandleEscalationsServesTheVisibleList(t *testing.T) {
	withTempAgentHomes(t)
	now := time.Now().UTC()
	writeEscalationsRaw(t,
		Escalation{ID: "esc-open", Text: "still open", CreatedAt: now.Add(-2 * time.Hour)},
		Escalation{ID: "esc-gone", Text: "finished long ago", CreatedAt: now.Add(-time.Hour), Done: true, DoneAt: now.Add(-10 * time.Minute)},
		Escalation{ID: "esc-fresh", Text: "finished just now", CreatedAt: now.Add(-5 * time.Minute), Done: true, DoneAt: now.Add(-time.Minute)},
	)

	rec := httptest.NewRecorder()
	(&Host{}).handleEscalations(rec, httptest.NewRequest(http.MethodGet, "/api/escalations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Escalations []Escalation `json:"escalations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Escalations) != 2 || body.Escalations[0].ID != "esc-fresh" || body.Escalations[1].ID != "esc-open" {
		t.Fatalf("served = %+v", body.Escalations)
	}
}
