package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

// A wave of calls that need auto-review asks the reviewer concurrently instead
// of reviewing each call one after another before the wave can start.
func TestApprovalReviewsRunParallelInAWave(t *testing.T) {
	var mu sync.Mutex
	var active, maxActive, hits int
	release := make(chan struct{})
	var once sync.Once
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		active++
		if active > maxActive {
			maxActive = active
		}
		if hits >= 3 {
			once.Do(func() { close(release) })
		}
		mu.Unlock()
		select {
		case <-release:
		case <-time.After(500 * time.Millisecond):
		}
		mu.Lock()
		active--
		mu.Unlock()
		writeReviewVerdict(w, "approve", "routine work")
	})

	dir := t.TempDir()
	items := make([]Item, 0, 3)
	for i := 0; i < 3; i++ {
		args := fmt.Sprintf(`{"command":%q,"timeout_seconds":5,"interactive":false,"raw_output":true,"output_focus":""}`,
			fmt.Sprintf("mkdir -p %q", dir+"/m"+fmt.Sprint(i)))
		items = append(items, Item{
			Type: "function_call", Name: "exec", CallID: fmt.Sprintf("call-%d", i), Arguments: args,
		})
	}
	a := &Agent{
		Client: c,
		Cfg:    Config{Mode: "auto", AgentInstanceID: "agent-1", ThreadID: "th-1", WorkspaceRoot: dir},
	}
	if err := a.runFunctionCalls(context.Background(), "check", nil, items); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotMax, gotHits := maxActive, hits
	mu.Unlock()
	// maxActive >= 2 proves the reviews overlapped: the release channel only
	// closes after three hits, so a sequential run would report maxActive 1.
	// No tight upper bound on elapsed time: slow I/O and parallel go test load
	// can stretch the wave to several seconds without changing the outcome.
	if gotMax < 2 {
		t.Fatalf("approval reviews ran sequentially (max active %d, hits %d)", gotMax, gotHits)
	}
}
