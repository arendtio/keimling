package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A client that reconnects names the last sequence it saw per chat and gets the
// frames it missed, so a dropped stream costs frames instead of a reload.
func TestEventsReplayFromCursor(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	srv.hub.Broadcast("message", map[string]any{"thread_id": "t1", "text": "one"})
	srv.hub.Broadcast("message", map[string]any{"thread_id": "t1", "text": "two"})
	srv.hub.Broadcast("message", map[string]any{"thread_id": "t2", "text": "other"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events?thread=t1&since=t1:1", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.Handler().ServeHTTP(rec, req)
		close(done)
	}()
	waitForBody(t, rec, "two")
	body := rec.Body.String()
	if strings.Contains(body, `"text":"one"`) {
		t.Fatalf("replayed a frame the client already had: %s", body)
	}
	if strings.Contains(body, "other") {
		t.Fatalf("replayed another chat's frame: %s", body)
	}
	cancel()
	<-done
}

// A cursor older than the ring asks for a reload instead of silently skipping
// frames.
func TestEventsCursorTooOldAsksForReload(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	for i := 0; i < eventRingMax+10; i++ {
		srv.hub.Broadcast("message", map[string]any{"thread_id": "t1", "text": "x"})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events?thread=t1&since=t1:1", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.Handler().ServeHTTP(rec, req)
		close(done)
	}()
	waitForBody(t, rec, "event: reload")
	cancel()
	<-done
}
