package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// watchesForWaitingReport builds one watch file per thread: two with a watch
// that can still wake the chat (a pending time watch and a file watch), one
// switched off, one ended and one one-shot past the replay window.
func seedThreadWaitingWatches(t *testing.T, wsID string) (active []ThreadMeta, inactive []ThreadMeta) {
	t.Helper()
	now := time.Now()
	mk := func() ThreadMeta {
		th, _, err := createThread(wsID)
		if err != nil {
			t.Fatal(err)
		}
		return th
	}
	timeOn, fileOn, off, ended, expired, plain := mk(), mk(), mk(), mk(), mk(), mk()
	cases := []struct {
		th    ThreadMeta
		watch []AgentWatch
	}{
		{timeOn, []AgentWatch{{ID: "w-time", Kind: "time", FireAt: now.Add(time.Hour).UTC(), Message: "later"}}},
		{fileOn, []AgentWatch{{ID: "w-file", Kind: "file", Path: "/tmp/log", Message: "on log"}}},
		{off, []AgentWatch{{ID: "w-off", Kind: "time", FireAt: now.Add(time.Hour).UTC(), Disabled: true, Message: "switched off"}}},
		{ended, []AgentWatch{{ID: "w-end", Kind: "command", Command: "true", Exited: "exit status 1", Message: "ended"}}},
		{expired, []AgentWatch{{ID: "w-old", Kind: "time", FireAt: now.Add(-missedWakeMaxAge - time.Hour).UTC(), Message: "too old"}}},
	}
	for _, c := range cases {
		if err := writeWatches(threadWatchesPath(wsID, c.th.ID), c.watch); err != nil {
			t.Fatal(err)
		}
	}
	return []ThreadMeta{timeOn, fileOn}, []ThreadMeta{off, ended, expired, plain}
}

func assertWaitingResponse(t *testing.T, body []byte, want map[string]string) {
	t.Helper()
	var parsed struct {
		Threads []map[string]json.RawMessage `json:"threads"`
		Waiting *map[string]string           `json:"waiting"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("decode threads response: %v\n%s", err, body)
	}
	if parsed.Waiting == nil {
		t.Fatalf("waiting field missing: %s", body)
	}
	if len(*parsed.Waiting) != len(want) {
		t.Fatalf("waiting = %#v, want %#v", *parsed.Waiting, want)
	}
	for id, v := range want {
		if (*parsed.Waiting)[id] != v {
			t.Fatalf("waiting[%s] = %q, want %q (all: %#v)", id, (*parsed.Waiting)[id], v, *parsed.Waiting)
		}
	}
	// The flag is response-only: the threads array keeps its shape.
	for _, th := range parsed.Threads {
		if _, ok := th["waiting"]; ok {
			t.Fatalf("thread entry carries waiting: %s", body)
		}
		if _, ok := th["id"]; !ok {
			t.Fatalf("thread entry lost id: %s", body)
		}
	}
}

func assertThreadJSONHasNoWaiting(t *testing.T, wsID, threadID string) {
	t.Helper()
	b, err := os.ReadFile(threadMetaPath(wsID, threadID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "waiting") {
		t.Fatalf("thread.json persisted the waiting flag: %s", b)
	}
}

func TestThreadsResponseReportsWaitingWatches(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	active, inactive := seedThreadWaitingWatches(t, ws.ID)

	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{WorkspaceID: ws.ID, ThreadID: active[0].ID}

	req := httptest.NewRequest(http.MethodGet, "/api/threads", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("threads: %d %s", rec.Code, rec.Body.String())
	}
	want := map[string]string{}
	for _, th := range active {
		want[th.ID] = "watch"
	}
	assertWaitingResponse(t, rec.Body.Bytes(), want)

	for _, th := range append(active, inactive...) {
		assertThreadJSONHasNoWaiting(t, ws.ID, th.ID)
	}

	// Switching the only watch off removes the flag on the next request.
	if err := writeWatches(threadWatchesPath(ws.ID, active[0].ID), []AgentWatch{
		{ID: "w-time", Kind: "time", FireAt: time.Now().Add(time.Hour).UTC(), Disabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated threads: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/threads", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("threads after off: %d %s", rec.Code, rec.Body.String())
	}
	assertWaitingResponse(t, rec.Body.Bytes(), map[string]string{active[1].ID: "watch"})
}

func TestHostThreadsResponseReportsWaitingWatches(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	active, inactive := seedThreadWaitingWatches(t, ws.ID)

	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/threads?workspace="+ws.ID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("host threads: %d %s", rec.Code, rec.Body.String())
	}
	want := map[string]string{}
	for _, th := range active {
		want[th.ID] = "watch"
	}
	assertWaitingResponse(t, rec.Body.Bytes(), want)

	for _, th := range append(active, inactive...) {
		assertThreadJSONHasNoWaiting(t, ws.ID, th.ID)
	}

	// Same workspace after every watch is gone: the field stays, empty.
	for _, th := range append(active, inactive...) {
		_ = os.Remove(threadWatchesPath(ws.ID, th.ID))
	}
	req = httptest.NewRequest(http.MethodGet, "/api/threads?workspace="+ws.ID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("host threads without watches: %d %s", rec.Code, rec.Body.String())
	}
	assertWaitingResponse(t, rec.Body.Bytes(), map[string]string{})
}

func TestAgentInstanceThreadsResponseReportsWaitingWatches(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Watcher", "Watch things.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Watcher")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWatches(agentInstanceWatchesPath(inst.ID), []AgentWatch{
		{ID: "w-agent", Kind: "time", FireAt: time.Now().Add(time.Hour).UTC(), Message: "later"},
	}); err != nil {
		t.Fatal(err)
	}

	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: "main"}

	get := func() []byte {
		req := httptest.NewRequest(http.MethodGet, "/api/threads", nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("agent threads: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	assertWaitingResponse(t, get(), map[string]string{"main": "watch"})

	// A switched-off watch no longer makes the main thread wait; an empty or
	// missing watch file leaves the field as an empty map.
	if err := writeWatches(agentInstanceWatchesPath(inst.ID), []AgentWatch{
		{ID: "w-agent", Kind: "time", FireAt: time.Now().Add(time.Hour).UTC(), Disabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	assertWaitingResponse(t, get(), map[string]string{})
	if err := os.Remove(agentInstanceWatchesPath(inst.ID)); err != nil {
		t.Fatal(err)
	}
	assertWaitingResponse(t, get(), map[string]string{})
}
