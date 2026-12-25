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

// viewFixture is a shell agent on one chat plus a second chat in the same
// workspace, with no process-wide view set.
func viewFixture(t *testing.T) (*appServer, *Agent, string, string, string) {
	t.Helper()
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shell, shellSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, otherSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(shellSession, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	if err := appendSessionItem(otherSession, map[string]any{
		"role":    "user",
		"content": "marker-in-other-chat",
	}); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: shell.ID, SessionPath: shellSession},
		Journal: j,
	}
	return newAppServer(appServerOpts{AccessSecret: "tok", Agent: a}), a, ws.ID, shell.ID, other.ID
}

func getJSON(t *testing.T, srv *appServer, path string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body, rec.Body.String()
}

// The session answer must follow the chat the client names, not a view the
// process happens to hold.
func TestSessionRepliesForRequestedThread(t *testing.T) {
	srv, _, _, shellID, otherID := viewFixture(t)

	if code, body, raw := getJSON(t, srv, "/api/session?thread="+otherID); code != http.StatusOK {
		t.Fatalf("session: %d %s", code, raw)
	} else if body["thread_id"] != otherID {
		t.Fatalf("thread_id = %v, want %s (%s)", body["thread_id"], otherID, raw)
	} else if !strings.Contains(raw, "marker-in-other-chat") {
		t.Fatalf("requested chat's transcript missing: %s", raw)
	}
	if code, body, raw := getJSON(t, srv, "/api/session"); code != http.StatusOK {
		t.Fatalf("session: %d %s", code, raw)
	} else if body["thread_id"] != shellID {
		t.Fatalf("no parameter: thread_id = %v, want the shell chat %s", body["thread_id"], shellID)
	}
}

// Watches belong to a chat. Asking for one chat must not answer with another.
func TestWatchesFollowRequestedThread(t *testing.T) {
	srv, _, wsID, _, otherID := viewFixture(t)
	if err := addAgentWatch(threadWatchesPath(wsID, otherID), AgentWatch{
		ID: "w-other", Kind: "time", FireAt: time.Now().Add(time.Hour), Message: "later",
	}); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := getJSON(t, srv, "/api/watches?thread="+otherID); code != http.StatusOK || !strings.Contains(raw, "w-other") {
		t.Fatalf("requested chat's watches: %d %s", code, raw)
	}
	if code, _, raw := getJSON(t, srv, "/api/watches"); code != http.StatusOK {
		t.Fatalf("shell watches: %d %s", code, raw)
	} else if strings.Contains(raw, "w-other") {
		t.Fatalf("shell chat answered with the other chat's watch: %s", raw)
	}
}

// A chat id belongs to one workspace. A client that names a chat this
// workspace does not have (say, one left over from the workspace it came from)
// must get its own chat back, not an id it could never send to.
func TestSessionIgnoresForeignThread(t *testing.T) {
	srv, a, _, _, _ := viewFixture(t)
	foreign, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := createThread(foreign.ID)
	if err != nil {
		t.Fatal(err)
	}
	code, body, raw := getJSON(t, srv, "/api/session?thread="+other.ID)
	if code != http.StatusOK {
		t.Fatalf("session: %d %s", code, raw)
	}
	if body["thread_id"] != a.Cfg.ThreadID {
		t.Fatalf("thread_id = %v, want the agent's own chat %s (%s)", body["thread_id"], a.Cfg.ThreadID, raw)
	}
}

// Stop must hit the chat the caller names while another chat runs.
func TestStopTargetsRequestedThread(t *testing.T) {
	srv, _, _, _, otherID := viewFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	srv.mu.Lock()
	srv.runs[otherID] = &Run{Chat: otherID, Cancel: cancel}
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/stop?thread="+otherID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the named chat's run was not cancelled")
	}
}

// A decision names the chat it answers. Without that, a fork's question was
// answered on the shell agent's channel and the dialog stayed on screen.
func TestApprovalDecisionReachesTheNamedChat(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	shell := &Agent{Cfg: Config{ThreadID: "shell"}, ApprovalCh: make(chan bool, 1)}
	fork := &Agent{Cfg: Config{ThreadID: "other"}, ApprovalCh: make(chan bool, 1)}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: shell})
	srv.mu.Lock()
	srv.runs["other"] = &Run{Chat: "other", Agent: fork, Cancel: func() {}}
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"allow":true,"thread_id":"other"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case allow := <-fork.ApprovalCh:
		if !allow {
			t.Fatal("the answer was a deny")
		}
	default:
		t.Fatal("the named chat's question was not answered")
	}
	select {
	case <-shell.ApprovalCh:
		t.Fatal("the shell agent answered another chat's question")
	default:
	}
}

// A queued watch wake must keep its role in the session view while it waits,
// not show up as a message from the user.
func TestQueuedWatchWakeShowsAsWatchNotUser(t *testing.T) {
	srv, _, wsID, _, otherID := viewFixture(t)
	if err := enqueueThreadWake(wsID, otherID, "exit_code=0\nERREICHBAR\n\nOnly report when it is up.", "watch-q", 0); err != nil {
		t.Fatal(err)
	}
	code, body, raw := getJSON(t, srv, "/api/session?thread="+otherID)
	if code != http.StatusOK {
		t.Fatalf("session: %d %s", code, raw)
	}
	msgs, _ := body["messages"].([]any)
	found := false
	for _, item := range msgs {
		m, _ := item.(map[string]any)
		text, _ := m["text"].(string)
		if strings.Contains(text, "ERREICHBAR") {
			if m["role"] != "watch" {
				t.Fatalf("queued watch role = %v: %s", m["role"], raw)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("queued watch missing: %s", raw)
	}
}
