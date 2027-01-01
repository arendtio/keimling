package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The reasoning item's readable text is replayed as its own developer message
// by prepareReasoningInput. normalizeResponseItem drops that content, so the
// history estimate has to add it explicitly or the Now tab under-reports.
func TestContextEstimateCountsReadableReasoning(t *testing.T) {
	text := strings.Repeat("x", 300)
	raw := mustRaw(map[string]any{
		"type": "reasoning", "id": "rs_1", "status": "completed",
		"content": []map[string]string{{"type": "reasoning_text", "text": text}},
		"summary": []any{},
	})
	msg, err := reasoningTextMessage(text)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := historyItemCost(raw), len(msg)/3+16; got != want {
		t.Fatalf("reasoning text cost: got %d want %d", got, want)
	}
	withBlob := mustRaw(map[string]any{
		"type": "reasoning", "id": "rs_2", "status": "completed",
		"encrypted_content": "opaque",
		"content":           []map[string]string{{"type": "reasoning_text", "text": text}},
		"summary":           []any{},
	})
	norm, err := normalizeResponseItem(withBlob)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := historyItemCost(withBlob), len(msg)/3+16+len(norm)/3+16; got != want {
		t.Fatalf("reasoning text and blob cost: got %d want %d", got, want)
	}
}

// The meter is recomputed on every appended journal item, so one pass over the
// history has to stay cheap: a wave of parallel tool results used to land one
// per second because each of them walked the whole history with an unmarshal.
func TestContextEstimateStaysCheapOnALongHistory(t *testing.T) {
	hist := make([]json.RawMessage, 0, 3000)
	for i := 0; i < 3000; i++ {
		hist = append(hist, mustRaw(map[string]any{
			"type": "message", "role": "user",
			"content": fmt.Sprintf("%s %d", strings.Repeat("x", 120), i),
		}))
	}
	a := &Agent{Cfg: Config{ContextLimit: 1000000}, History: hist}
	a.contextOccupancyEstimate() // first pass fills the caches

	a.History = append(append([]json.RawMessage(nil), hist...),
		mustRaw(map[string]any{"type": "function_call_output", "call_id": "c1", "output": "y"}))
	a.costMu.Lock()
	scansBefore := a.costScans
	a.costMu.Unlock()
	start := time.Now()
	a.contextOccupancyEstimate()
	d := time.Since(start)
	// The estimate is a running sum: one new item costs one history scan, not
	// another walk over all 3000 (that would be 3001 scans and is what the old
	// 250 ms wall-clock bound caught). The elapsed time is logged, not asserted:
	// slow I/O and parallel go test load must not fail the test.
	a.costMu.Lock()
	scans := a.costScans - scansBefore
	a.costMu.Unlock()
	t.Logf("one estimate over %d items: %v, %d items evaluated", len(a.History), d, scans)
	if scans > 2 {
		t.Fatalf("one estimate over %d items evaluated %d history items; it must only evaluate the new one", len(a.History), scans)
	}
}
