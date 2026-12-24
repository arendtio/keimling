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
	start := time.Now()
	a.contextOccupancyEstimate()
	if d := time.Since(start); d > 250*time.Millisecond {
		t.Fatalf("one estimate over 3000 items took %v", d)
	}
}
