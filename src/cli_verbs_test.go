package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveThreadRef(t *testing.T) {
	threads := []ThreadInfo{{ID: "abc123"}, {ID: "abd456"}, {ID: "xyz789"}}
	if got, err := resolveThreadRef(threads, "abc123"); err != nil || got.ID != "abc123" {
		t.Fatalf("exact: %v %v", got, err)
	}
	if got, err := resolveThreadRef(threads, "xyz"); err != nil || got.ID != "xyz789" {
		t.Fatalf("prefix: %v %v", got, err)
	}
	if _, err := resolveThreadRef(threads, "ab"); err == nil || !strings.Contains(err.Error(), "abc123") {
		t.Fatalf("ambiguous: %v", err)
	}
	if _, err := resolveThreadRef(threads, "nope"); err == nil {
		t.Fatal("unknown reference resolved")
	}
}

// verbServer answers the endpoints the verbs use and records the writes.
func verbServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/threads", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"threads": []ThreadInfo{{ID: "abc123", Title: "Fix the leak"}, {ID: "xyz789", Title: "Notes"}},
		})
	})
	mux.HandleFunc("/api/approvals", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"approvals": []map[string]any{
			{"thread_id": "xyz789", "tool": "exec", "reason": "rm -rf build"},
		}})
	})
	mux.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) {
		busy := strings.TrimSpace(r.URL.Query().Get("thread")) == "abc123"
		_ = json.NewEncoder(w).Encode(map[string]any{"busy": busy, "state": map[bool]string{true: "running", false: "idle"}[busy]})
	})
	mux.HandleFunc("/api/message", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, "message "+body["thread_id"]+" "+body["text"])
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "stop "+r.URL.Query().Get("thread"))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/approve", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, "approve "+str(body["thread_id"]))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &calls
}

func runVerbExpect(t *testing.T, srv *httptest.Server, args ...string) (bool, string, error) {
	t.Helper()
	var out bytes.Buffer
	handled, err := runVerb(append(args, "--connect", srv.URL, "--access-secret", "tok"), &out, &out)
	return handled, out.String(), err
}

func TestVerbSendAddressesTheNamedChat(t *testing.T) {
	srv, calls := verbServer(t)
	handled, out, err := runVerbExpect(t, srv, "send", "xyz", "hello", "world")
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v out=%s", handled, err, out)
	}
	if len(*calls) != 1 || (*calls)[0] != "message xyz789 hello world" {
		t.Fatalf("calls: %q", *calls)
	}
}

func TestVerbStopTargetsTheNamedChat(t *testing.T) {
	srv, calls := verbServer(t)
	if handled, out, err := runVerbExpect(t, srv, "stop", "abc"); !handled || err != nil {
		t.Fatalf("handled=%v err=%v out=%s", handled, err, out)
	}
	if len(*calls) != 1 || (*calls)[0] != "stop abc123" {
		t.Fatalf("calls: %q", *calls)
	}
}

func TestVerbApprovePassesTheChat(t *testing.T) {
	srv, calls := verbServer(t)
	if handled, out, err := runVerbExpect(t, srv, "approve", "xyz"); !handled || err != nil {
		t.Fatalf("handled=%v err=%v out=%s", handled, err, out)
	}
	if len(*calls) != 1 || (*calls)[0] != "approve xyz789" {
		t.Fatalf("calls: %q", *calls)
	}
}

func TestVerbLsShowsStateAndWaiting(t *testing.T) {
	srv, _ := verbServer(t)
	handled, out, err := runVerbExpect(t, srv, "ls")
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v out=%s", handled, err, out)
	}
	if !strings.Contains(out, "abc123") || !strings.Contains(out, "running") {
		t.Fatalf("ls out: %s", out)
	}
	if !strings.Contains(out, "xyz789") || !strings.Contains(out, "1 waiting") {
		t.Fatalf("ls out: %s", out)
	}
}

func TestVerbWaitReturnsWhenIdle(t *testing.T) {
	srv, _ := verbServer(t)
	handled, out, err := runVerbExpect(t, srv, "wait", "xyz")
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v out=%s", handled, err, out)
	}
	if !strings.Contains(out, "idle") {
		t.Fatalf("wait out: %s", out)
	}
}

func TestUnknownFirstArgumentIsNotAVerb(t *testing.T) {
	if handled, _ := runVerb([]string{"--ui"}, nil, nil); handled {
		t.Fatal("a flag was treated as a verb")
	}
	if handled, _ := runVerb([]string{"somefile.md"}, nil, nil); handled {
		t.Fatal("a path was treated as a verb")
	}
}
