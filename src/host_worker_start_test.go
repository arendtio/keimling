package main

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testHostWorker(key string) *hostWorker {
	return &hostWorker{
		Key:     key,
		Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
	}
}

// A message handler and the wake ticker can ensure the same agent instance at
// the same time. Both must share one worker instead of starting a second one
// that closes the first one and takes its watches down.
func TestEnsureStartsOneWorkerForConcurrentCalls(t *testing.T) {
	withTempAgentHomes(t)
	h := &Host{workers: map[string]*hostWorker{}}
	defer h.StopAll()
	key := agentWorkerKey("inst-1")
	hub := watchHubFor("inst-1")
	defer watchHubs.Delete("inst-1")

	var starts atomic.Int32
	start := func() (*hostWorker, error) {
		starts.Add(1)
		time.Sleep(80 * time.Millisecond)
		w := testHostWorker(key)
		w.Agent = &Agent{Cfg: Config{AgentInstanceID: "inst-1"}}
		return w, nil
	}

	const callers = 6
	gate := make(chan struct{})
	results := make([]*hostWorker, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-gate
			results[i], errs[i] = h.ensure(key, start)
		}(i)
	}
	close(gate)
	wg.Wait()

	if got := starts.Load(); got != 1 {
		t.Fatalf("started %d workers for one key, want 1", got)
	}
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("caller %d: %v", i, errs[i])
		}
		if results[i] != results[0] {
			t.Fatalf("caller %d got another worker", i)
		}
	}
	h.mu.Lock()
	live := h.workers[key]
	h.mu.Unlock()
	if live != results[0] {
		t.Fatal("worker map does not hold the shared worker")
	}
	if _, ok := watchHubs.Load("inst-1"); !ok || hub == nil {
		t.Fatal("watch hub of the shared instance was removed")
	}
}

// Counter-case: a normal second ensure returns the running worker and leaves
// its watches alone.
func TestEnsureReusesWorkerAndKeepsWatches(t *testing.T) {
	withTempAgentHomes(t)
	h := &Host{workers: map[string]*hostWorker{}}
	defer h.StopAll()
	key := agentWorkerKey("inst-2")
	watchHubFor("inst-2")
	defer watchHubs.Delete("inst-2")

	var starts atomic.Int32
	start := func() (*hostWorker, error) {
		starts.Add(1)
		w := testHostWorker(key)
		w.Agent = &Agent{Cfg: Config{AgentInstanceID: "inst-2"}}
		return w, nil
	}
	first, err := h.ensure(key, start)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.ensure(key, start)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("ensure returned a new worker")
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("started %d workers, want 1", got)
	}
	if _, ok := watchHubs.Load("inst-2"); !ok {
		t.Fatal("watch hub of the running worker was removed")
	}
}

// Closing a stale worker whose replacement is already live must not stop the
// shared instance's watches. Without a live replacement the watches do go.
func TestCloseWorkerKeepsWatchesOfLiveReplacement(t *testing.T) {
	withTempAgentHomes(t)
	h := &Host{workers: map[string]*hostWorker{}}
	defer h.StopAll()
	key := agentWorkerKey("inst-3")
	live := testHostWorker(key)
	h.workers[key] = live
	watchHubFor("inst-3")
	defer watchHubs.Delete("inst-3")

	stale := testHostWorker(key)
	stale.Agent = &Agent{Cfg: Config{AgentInstanceID: "inst-3"}}
	h.closeWorker(stale)
	if _, ok := watchHubs.Load("inst-3"); !ok {
		t.Fatal("closing a stale worker stopped the live worker's watches")
	}

	delete(h.workers, key)
	last := testHostWorker(key)
	last.Agent = &Agent{Cfg: Config{AgentInstanceID: "inst-3"}}
	h.closeWorker(last)
	if _, ok := watchHubs.Load("inst-3"); ok {
		t.Fatal("closing the last worker left its watches behind")
	}
}
