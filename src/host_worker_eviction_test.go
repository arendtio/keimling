package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHostWorkerEvictionProtectsActiveWorkers(t *testing.T) {
	h := &Host{workers: map[string]*hostWorker{}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	add := func(key string, used time.Time) *hostWorker {
		w := &hostWorker{Key: key, Handler: handler, lastUsed: used}
		h.workers[key] = w
		return w
	}
	base := time.Now().Add(-time.Hour)
	// Fill beyond the cap. Oldest workers are evicted first, but active ones stay.
	for i := 0; i < maxCachedWorkers+2; i++ {
		add("old-"+string(rune('a'+i)), base.Add(time.Duration(i)*time.Second))
	}
	attached := add("attached", base.Add(-time.Minute))
	h.attached = attached.Key
	busy := add("busy", base.Add(10*time.Second))
	busy.busy = func() bool { return true }
	inUse := add("inuse", base.Add(11*time.Second))
	inUse.inUse = 1
	watched := add("watched", base.Add(12*time.Second))
	watched.Agent = &Agent{Cfg: Config{WorkspaceID: "ws-watch"}}
	watchHubs.Store("thread:ws-watch/t1", &watchHub{})
	defer watchHubs.Delete("thread:ws-watch/t1")

	h.evictIdleWorkers()
	for _, key := range []string{"attached", "busy", "inuse", "watched"} {
		if _, ok := h.workers[key]; !ok {
			t.Fatalf("%s was evicted", key)
		}
	}
	if len(h.workers) > maxCachedWorkers+4 {
		t.Fatalf("eviction did not run: %d workers", len(h.workers))
	}
	for _, w := range h.workers {
		if w.closed {
			t.Fatalf("evicted worker remained in map: %s", w.Key)
		}
	}
}

func TestServeWorkerRejectsClosedWorker(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	w := &hostWorker{Handler: handler, closed: true}
	rec := httptest.NewRecorder()
	(&Host{}).serveWorker(w, rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d want 503", rec.Code)
	}
}
