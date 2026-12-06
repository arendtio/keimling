package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// waitForBody polls the recorder until the marker shows up. The SSE handler
// writes from its own goroutine, so the test cannot read synchronously.
func waitForBody(t *testing.T, rec *httptest.ResponseRecorder, marker string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.Body.String(), marker) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("missing %q in %q", marker, rec.Body.String())
}

// Every event kind the server broadcasts must name its chat. Without it a
// background run's growth, timings or notice lands in whatever chat the client
// shows.
func TestEmitCarriesThreadID(t *testing.T) {
	agent := &Agent{Cfg: Config{ThreadID: "t1"}}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	ch := srv.hub.Subscribe(nil, 16)
	defer srv.hub.Unsubscribe(ch)

	for _, kind := range []string{"message", "growth", "timings", "artifact", "compaction", "progress"} {
		agent.emitJSON(kind, map[string]any{"kind": kind})
		select {
		case ev := <-ch:
			payload, ok := ev.Data.(map[string]any)
			if !ok {
				t.Fatalf("%s: payload is not an object: %#v", kind, ev.Data)
			}
			if payload["thread_id"] != "t1" {
				t.Fatalf("%s: thread_id = %v, want t1", kind, payload["thread_id"])
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no event reached the hub", kind)
		}
	}
}

// A stream that names one chat must not receive another chat's events, even
// when both run at the same time.
func TestHubDeliversOnlyRequestedThreads(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	only := srv.hub.Subscribe(map[string]struct{}{"t1": {}}, 16)
	defer srv.hub.Unsubscribe(only)
	all := srv.hub.Subscribe(nil, 16)
	defer srv.hub.Unsubscribe(all)

	srv.hub.Broadcast("message", map[string]any{"thread_id": "t2", "text": "foreign"})
	srv.hub.Broadcast("message", map[string]any{"thread_id": "t1", "text": "mine"})

	var got []string
	for i := 0; i < 2; i++ {
		select {
		case ev := <-all:
			got = append(got, ev.Data.(map[string]any)["text"].(string))
		case <-time.After(2 * time.Second):
			t.Fatal("unfiltered subscriber missed an event")
		}
	}
	if len(got) != 2 {
		t.Fatalf("unfiltered subscriber: %v", got)
	}
	select {
	case ev := <-only:
		if ev.Data.(map[string]any)["text"] != "mine" {
			t.Fatalf("filtered subscriber got %#v", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("filtered subscriber missed its own event")
	}
	select {
	case ev := <-only:
		t.Fatalf("filtered subscriber got a foreign event: %#v", ev.Data)
	case <-time.After(100 * time.Millisecond):
	}
}

// The SSE endpoint takes the chats it wants, so the server filters instead of
// every client handler.
func TestEventsEndpointFiltersThreads(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events?thread=t1", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.Handler().ServeHTTP(rec, req)
		close(done)
	}()
	waitForBody(t, rec, "event: ready")

	srv.hub.Broadcast("message", map[string]any{"thread_id": "t2", "text": "foreign"})
	srv.hub.Broadcast("message", map[string]any{"thread_id": "t1", "text": "mine"})
	waitForBody(t, rec, "mine")
	if strings.Contains(rec.Body.String(), "foreign") {
		cancel()
		<-done
		t.Fatalf("foreign event leaked into the stream: %q", rec.Body.String())
	}
	cancel()
	<-done
}
