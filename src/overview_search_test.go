package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func overviewTestThread(t *testing.T, wsID, title, text string) (ThreadMeta, string) {
	t.Helper()
	th, session, err := createThread(wsID)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateWorkspaceThreadMeta(wsID, th.ID, func(meta *ThreadMeta) error {
		meta.Title = title
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	item, err := json.Marshal(map[string]any{"role": "user", "content": text})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendItem(item); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	return th, session
}

func TestOverviewSearchJobFindsAndRanksChat(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	wsA, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renameWorkspace(wsA.ID, "Alpha"); err != nil {
		t.Fatal(err)
	}
	wsB, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renameWorkspace(wsB.ID, "Beta"); err != nil {
		t.Fatal(err)
	}
	target, _ := overviewTestThread(t, wsA.ID, "Deploy errors", "The deploy failed with error 500 in nginx.")
	overviewTestThread(t, wsB.ID, "Pasta recipe", "Boil water and cook the pasta.")

	callRaw, _ := json.Marshal(chatCallItem("c1", "search_chats", `{"query":"deploy error"}`, ""))
	finalText, _ := json.Marshal(map[string]any{
		"results": []map[string]any{{
			"workspace_id": wsA.ID, "thread_id": target.ID, "score": 0.93,
			"reason": "mentions the failed deploy and nginx error", "excerpt": "deploy failed with error 500",
		}},
	})
	finalRaw, _ := json.Marshal(chatMessageItem(string(finalText)))
	scriptCalls := 0
	seenToolOutput := false
	client := &Client{
		ScriptReply: func(ctx context.Context, instructions string, history []json.RawMessage) (Response, error) {
			scriptCalls++
			if scriptCalls == 1 {
				return Response{Status: "completed", Output: []json.RawMessage{callRaw}}, nil
			}
			blob, _ := json.Marshal(history)
			if strings.Contains(string(blob), "workspace_id="+wsA.ID) && strings.Contains(string(blob), target.ID) {
				seenToolOutput = true
			}
			return Response{Status: "completed", Output: []json.RawMessage{finalRaw}}, nil
		},
	}
	base := &Agent{Cfg: Config{Model: "test-model"}, Client: client}
	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	h.workers[workspaceWorkerKey(wsA.ID)] = &hostWorker{Key: workspaceWorkerKey(wsA.ID), Kind: "workspace", Ref: wsA.ID, Agent: base}

	req := httptest.NewRequest(http.MethodPost, "/api/overview/search", strings.NewReader(`{"question":"Which chat had deploy errors?"}`))
	rec := httptest.NewRecorder()
	h.handleOverviewSearch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start status %d: %s", rec.Code, rec.Body.String())
	}
	var started overviewSearchJob
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if started.ID == "" || started.Status != "running" {
		t.Fatalf("started: %+v", started)
	}

	var done overviewSearchJob
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		req := httptest.NewRequest(http.MethodGet, "/api/overview/search?id="+started.ID, nil)
		rec := httptest.NewRecorder()
		h.handleOverviewSearch(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status code %d: %s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &done); err != nil {
			t.Fatal(err)
		}
		if done.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if done.Status != "done" {
		t.Fatalf("job did not finish: %+v", done)
	}
	if len(done.Steps) == 0 || done.Results == nil {
		t.Fatalf("missing progress or results: %+v", done)
	}
	if len(done.Results) != 1 {
		t.Fatalf("results: %+v", done.Results)
	}
	r := done.Results[0]
	if r.WorkspaceID != wsA.ID || r.ThreadID != target.ID || r.Title != "Deploy errors" || r.WorkspaceName != "Alpha" || r.Score != 0.93 || r.Reason == "" {
		t.Fatalf("result wrong: %+v", r)
	}
	if !seenToolOutput {
		t.Fatal("model did not receive the tool output with chat ids")
	}
	// Search must not create chats or agents.
	if list, _ := listThreads(wsA.ID); len(list) != 1 {
		t.Fatalf("workspace A threads changed: %+v", list)
	}
	if list, _ := listThreads(wsB.ID); len(list) != 1 {
		t.Fatalf("workspace B threads changed: %+v", list)
	}
	if list, _ := listAgentInstances(); len(list) != 0 {
		t.Fatalf("search created agents: %+v", list)
	}
}

func TestOverviewSearchDropsUnknownChatsFromModel(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _ := overviewTestThread(t, ws.ID, "Real chat", "Some real content.")
	client := &Client{
		ScriptReply: func(ctx context.Context, instructions string, history []json.RawMessage) (Response, error) {
			text, _ := json.Marshal(map[string]any{
				"results": []map[string]any{
					{"workspace_id": ws.ID, "thread_id": "made-up", "score": 0.99, "reason": "invented"},
					{"workspace_id": ws.ID, "thread_id": th.ID, "score": 0.4, "reason": "real"},
				},
			})
			raw, _ := json.Marshal(chatMessageItem(string(text)))
			return Response{Status: "completed", Output: []json.RawMessage{raw}}, nil
		},
	}
	base := &Agent{Cfg: Config{Model: "test-model"}, Client: client}
	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	id := "job-unknown"
	h.searchJobs[id] = &overviewSearchJob{ID: id, Question: "Which?", Status: "running", StartedAt: time.Now()}
	h.runOverviewSearch(id, base, client, "test-model", "")
	got, ok := h.snapshotOverviewSearch(id)
	if !ok || got.Status != "done" {
		t.Fatalf("job: %+v", got)
	}
	if len(got.Results) != 1 || got.Results[0].ThreadID != th.ID {
		t.Fatalf("invented chat was not dropped: %+v", got.Results)
	}
}
