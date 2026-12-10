package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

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
