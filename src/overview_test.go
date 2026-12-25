package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func ageThread(t *testing.T, wsID, threadID string, when time.Time) {
	t.Helper()
	meta := ThreadMeta{ID: threadID, Title: "Old chat", UpdatedAt: when}
	b, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(threadMetaPath(wsID, threadID), b, 0o600); err != nil {
		t.Fatal(err)
	}
	session := threadSessionPath(wsID, threadID)
	if err := os.WriteFile(session, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(session, when, when); err != nil {
		t.Fatal(err)
	}
}

func ageAgent(t *testing.T, id string, when time.Time) {
	t.Helper()
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	m.UpdatedAt = when
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentInstanceMetaPath(id), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOverviewListsRecentThreadsAndAgentsAcrossWorkspaces(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	wsA, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renameWorkspace(wsA.ID, "Alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := renameWorkspace(wsB.ID, "Beta"); err != nil {
		t.Fatal(err)
	}
	recent, _, err := createThread(wsA.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldIdle, _, err := createThread(wsB.ID)
	if err != nil {
		t.Fatal(err)
	}
	ageThread(t, wsB.ID, oldIdle.ID, time.Now().Add(-72*time.Hour))
	oldRunning, _, err := createThread(wsB.ID)
	if err != nil {
		t.Fatal(err)
	}
	ageThread(t, wsB.ID, oldRunning.ID, time.Now().Add(-72*time.Hour))

	recipe, err := createAgentRecipe("Reviewer", "")
	if err != nil {
		t.Fatal(err)
	}
	freshAgent, err := createAgentInstance(recipe, wsA.ID, "Ada")
	if err != nil {
		t.Fatal(err)
	}
	staleAgent, err := createAgentInstance(recipe, wsB.ID, "Old")
	if err != nil {
		t.Fatal(err)
	}
	ageAgent(t, staleAgent.ID, time.Now().Add(-72*time.Hour))

	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	h.workers[workspaceWorkerKey(wsB.ID)] = &hostWorker{
		Key: workspaceWorkerKey(wsB.ID), Kind: "workspace", Ref: wsB.ID,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state":           "running",
				"running_threads": []string{oldRunning.ID},
			})
		}),
	}
	rec := httptest.NewRecorder()
	h.handleOverview(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Minutes int              `json:"minutes"`
		Threads []overviewThread `json:"threads"`
		Agents  []overviewAgent  `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Minutes != 48*60 {
		t.Fatalf("minutes %d", got.Minutes)
	}
	byThread := map[string]overviewThread{}
	for _, th := range got.Threads {
		byThread[th.ID] = th
	}
	if _, ok := byThread[oldIdle.ID]; ok {
		t.Fatalf("old idle thread should be hidden: %#v", got.Threads)
	}
	th, ok := byThread[recent.ID]
	if !ok || th.WorkspaceName != "Alpha" || th.Running || th.NeedsYou {
		t.Fatalf("recent thread wrong: %#v", th)
	}
	run, ok := byThread[oldRunning.ID]
	if !ok || !run.Running || run.WorkspaceName != "Beta" {
		t.Fatalf("running old thread should be listed and running: %#v", run)
	}
	if len(got.Agents) != 1 {
		t.Fatalf("agents: %#v", got.Agents)
	}
	ag := got.Agents[0]
	if ag.ID != freshAgent.ID || ag.Name != "Ada" || ag.RecipeName != "Reviewer" || ag.WorkspaceName != "Alpha" || ag.Phase != "idle" {
		t.Fatalf("agent wrong: %#v", ag)
	}
}

func TestOverviewRangeSelectsWindow(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	ageThread(t, ws.ID, th.ID, time.Now().Add(-2*time.Hour))
	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	count := func(query string) int {
		rec := httptest.NewRecorder()
		h.handleOverview(rec, httptest.NewRequest(http.MethodGet, "/api/overview"+query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", query, rec.Code, rec.Body.String())
		}
		var got struct {
			Minutes int              `json:"minutes"`
			Threads []overviewThread `json:"threads"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if query == "" && got.Minutes != 48*60 {
			t.Fatalf("default minutes %d", got.Minutes)
		}
		return len(got.Threads)
	}
	if n := count("?minutes=60"); n != 0 {
		t.Fatalf("1h should hide a 2h thread, got %d", n)
	}
	if n := count("?minutes=360"); n != 1 {
		t.Fatalf("6h should show a 2h thread, got %d", n)
	}
	if n := count(""); n != 1 {
		t.Fatalf("default 48h should show a 2h thread, got %d", n)
	}
	rec := httptest.NewRecorder()
	h.handleOverview(rec, httptest.NewRequest(http.MethodGet, "/api/overview?minutes=0", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid minutes status %d", rec.Code)
	}
}
