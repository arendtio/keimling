package main

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Concurrent requests for an uncached workspace must share one worker start.
// A duplicate start called resumeInterruptedRuns and cleared the marker of the
// run that was just starting, so a real restart no longer resumed it.
func TestHostEnsureCoalescesConcurrentStarts(t *testing.T) {
	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	start := func() (*hostWorker, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return &hostWorker{Key: "ws:test", Handler: http.NotFoundHandler()}, nil
	}
	const n = 5
	results := make([]*hostWorker, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = h.ensure("ws:test", start)
		}(i)
	}
	<-started
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("start called %d times, want 1", got)
	}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}
		if results[i] == nil || results[i] != results[0] {
			t.Fatalf("caller %d got a different worker", i)
		}
	}
}
