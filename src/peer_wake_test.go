package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// peerDelivery builds the request the host forwards for a received peer
// message.
func peerDelivery(t *testing.T, srv *appServer, wsID, threadID, text string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"workspace_id": wsID,
		"thread_id":    threadID,
		"from_name":    "Ada",
		"from_id":      "agent-ada",
		"text":         text,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/threads/deliver", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// peerServer wires a shell agent on one thread plus a second thread, and
// records the wakes a peer delivery starts.
func peerServer(t *testing.T) (*appServer, *Agent, string, string, string, *[]string) {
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
	other, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(shellSession, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: shell.ID, SessionPath: shellSession},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	woken := &[]string{}
	srv.startPeerRun = func(text, wsID, threadID string, item AgentQueueItem) bool {
		*woken = append(*woken, threadID+": "+text)
		return true
	}
	return srv, a, ws.ID, shell.ID, other.ID, woken
}

// A peer message must wake the chat it names, whether or not the shell agent
// holds that chat (REQ-AG-39, revised 2026-12-06).
func TestPeerDeliveryWakesUnviewedChat(t *testing.T) {
	srv, _, wsID, shellID, otherID, woken := peerServer(t)

	if rec := peerDelivery(t, srv, wsID, otherID, "ping"); rec.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body.String())
	}
	if len(*woken) != 1 {
		t.Fatalf("wakes: %q", *woken)
	}
	if !strings.HasPrefix((*woken)[0], otherID+": ") {
		t.Fatalf("woke %q, want chat %s", (*woken)[0], otherID)
	}
	if strings.HasPrefix((*woken)[0], shellID+": ") {
		t.Fatalf("woke the shell chat instead: %q", (*woken)[0])
	}
}

// The one-wake brake belongs to the chat. A second peer message in another
// chat must still wake that other chat, and a human turn in one chat must not
// re-arm another.
func TestPeerWakeBrakeIsPerChat(t *testing.T) {
	srv, _, wsID, shellID, otherID, woken := peerServer(t)

	deliver := func(threadID, text string) {
		t.Helper()
		if rec := peerDelivery(t, srv, wsID, threadID, text); rec.Code != http.StatusOK {
			t.Fatalf("deliver %s: %d %s", threadID, rec.Code, rec.Body.String())
		}
	}
	deliver(otherID, "one")
	deliver(otherID, "two") // same chat: the brake holds
	if len(*woken) != 1 {
		t.Fatalf("after two messages in one chat: %q", *woken)
	}
	deliver(shellID, "three") // other chat: its own brake
	if len(*woken) != 2 || !strings.HasPrefix((*woken)[1], shellID+": ") {
		t.Fatalf("second chat was not woken: %q", *woken)
	}
	// A human turn in the second chat re-arms only that chat.
	srv.noteUserTurn(shellID)
	deliver(shellID, "four")
	if len(*woken) != 3 {
		t.Fatalf("human turn did not re-arm its chat: %q", *woken)
	}
	deliver(otherID, "five") // still braked: no human turn there
	if len(*woken) != 3 {
		t.Fatalf("other chat woke without a human turn: %q", *woken)
	}
}

// A peer message for a chat that is already running is stored and starts no
// second run for that chat.
func TestPeerDeliveryWhileRunningQueuesOnly(t *testing.T) {
	srv, _, wsID, _, otherID, woken := peerServer(t)
	srv.mu.Lock()
	srv.runs[otherID] = &Run{Chat: otherID, Cancel: func() {}}
	srv.mu.Unlock()

	if rec := peerDelivery(t, srv, wsID, otherID, "ping"); rec.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body.String())
	}
	if len(*woken) != 0 {
		t.Fatalf("woke a running chat: %q", *woken)
	}
}
