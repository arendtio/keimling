package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A watch the user switched off stays in the file but no runner fires it.
func TestDisabledWatchDoesNotFire(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	path := threadWatchesPath(ws.ID, th.ID)
	list := []AgentWatch{
		{ID: "watch-off", Kind: "time", FireAt: now.Add(-time.Minute), Message: "silent", Disabled: true},
		{ID: "watch-on", Kind: "time", FireAt: now.Add(-time.Minute), Every: time.Hour, Message: "loud"},
	}
	if err := writeWatches(path, list); err != nil {
		t.Fatal(err)
	}
	fired, err := fireDueThreadWatches(ws.ID, th.ID, now)
	if err != nil || fired != 1 {
		t.Fatalf("fired %d %v", fired, err)
	}
	items, err := peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 || items[0].WatchID != "watch-on" {
		t.Fatalf("%+v %v", items, err)
	}
	left, err := readWatches(path)
	if err != nil || len(left) != 2 || !left[0].Disabled {
		t.Fatalf("a disabled watch must stay: %+v %v", left, err)
	}
}

// Switching a watch off and on again goes through one helper, and an ended
// command watch starts over when it is switched on.
func TestSetWatchEnabledTogglesAndRestarts(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := threadWatchesPath(ws.ID, th.ID)
	list := []AgentWatch{{ID: "watch-cmd", Kind: "command", Command: "sleep 5", Message: "tail", Exited: "command ended"}}
	if err := writeWatches(path, list); err != nil {
		t.Fatal(err)
	}
	if watchActive(list[0], time.Now()) {
		t.Fatal("an ended command watch is not active")
	}
	if err := setWatchEnabled(path, "watch-cmd", true); err != nil {
		t.Fatal(err)
	}
	got, err := readWatches(path)
	if err != nil || len(got) != 1 || got[0].Disabled || got[0].Exited != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if !watchActive(got[0], time.Now()) {
		t.Fatal("a started watch is active again")
	}
	if err := setWatchEnabled(path, "watch-cmd", false); err != nil {
		t.Fatal(err)
	}
	got, _ = readWatches(path)
	if len(got) != 1 || !got[0].Disabled || watchActive(got[0], time.Now()) {
		t.Fatalf("%+v", got)
	}
	if err := setWatchEnabled(path, "nope", true); err == nil {
		t.Fatal("unknown id must fail")
	}
}

// One expired one-shot is inactive in the sidebar, a queued one is not.
func TestWatchActiveCoversExpiredOneShots(t *testing.T) {
	now := time.Now()
	old := AgentWatch{ID: "old", Kind: "time", FireAt: now.Add(-25 * time.Hour)}
	if watchActive(old, now) {
		t.Fatal("an expired one-shot is inactive")
	}
	queued := old
	queued.FiredAt = now.Add(-25 * time.Hour)
	if !watchActive(queued, now) {
		t.Fatal("a queued wake still counts as active")
	}
	recurring := AgentWatch{ID: "rep", Kind: "time", FireAt: now.Add(-25 * time.Hour), Every: time.Hour}
	if !watchActive(recurring, now) {
		t.Fatal("a recurring watch never expires")
	}
	file := AgentWatch{ID: "f", Kind: "file", Path: "/tmp"}
	if !watchActive(file, now) {
		t.Fatal("a file watch has no fire time")
	}
	if watchActive(AgentWatch{ID: "x", Kind: "file", Path: "/tmp", Exited: "command ended"}, now) {
		t.Fatal("an ended watch is inactive")
	}
}

// The sidebar switches a watch off through the HTTP API and lists it still.
func TestWatchesEndpointSwitchesAWatchOffAndOn(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := threadWatchesPath(ws.ID, th.ID)
	if err := writeWatches(path, []AgentWatch{{ID: "watch-1", Kind: "time", FireAt: time.Now().Add(time.Hour).UTC(), Message: "check the build"}}); err != nil {
		t.Fatal(err)
	}
	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{WorkspaceID: ws.ID, ThreadID: th.ID}

	post := func(body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/watches", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, out := post(`{"id":"watch-1","enabled":false}`); code != http.StatusOK {
		t.Fatalf("disable: %d %s", code, out)
	}
	got, _ := readWatches(path)
	if len(got) != 1 || !got[0].Disabled {
		t.Fatalf("%+v", got)
	}
	if code, out := post(`{"id":"watch-1","enabled":true}`); code != http.StatusOK {
		t.Fatalf("enable: %d %s", code, out)
	}
	got, _ = readWatches(path)
	if len(got) != 1 || got[0].Disabled {
		t.Fatalf("%+v", got)
	}

	// The list still carries the row, so the sidebar can show it as inactive.
	req := httptest.NewRequest(http.MethodGet, "/api/watches", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var body struct {
		Watches []AgentWatch `json:"watches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Watches) != 1 {
		t.Fatalf("%s %v", rec.Body.String(), err)
	}

	if code, out := post(`{"id":"watch-1","remove":true}`); code != http.StatusOK {
		t.Fatalf("remove: %d %s", code, out)
	}
	if left, _ := readWatches(path); len(left) != 0 {
		t.Fatalf("%+v", left)
	}
	if code, _ := post(`{"id":""}`); code != http.StatusBadRequest {
		t.Fatalf("empty id: %d", code)
	}
}
