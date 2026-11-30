package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestTurnTimingsSplitAndRest(t *testing.T) {
	start := time.Now()
	tm := newTurnTimings(start)
	tm.add(timeAnswer, 2*time.Second)
	tm.add(timeToolRun, 1500*time.Millisecond)
	snap := tm.snapshot(start.Add(6*time.Second), false)
	if snap["total_ms"].(int64) != 6000 {
		t.Fatalf("total_ms = %v, want 6000", snap["total_ms"])
	}
	ms := snap["ms"].(map[string]int64)
	if ms[timeAnswer] != 2000 || ms[timeToolRun] != 1500 {
		t.Fatalf("buckets = %v", ms)
	}
	if snap["rest_ms"].(int64) != 2500 {
		t.Fatalf("rest_ms = %v, want 2500", snap["rest_ms"])
	}
}

func TestTurnTimingsTracksStreamPhases(t *testing.T) {
	tm := newTurnTimings(time.Now())
	tm.markPhase(timingCatForStream("thinking"))
	time.Sleep(30 * time.Millisecond)
	tm.markPhase(timingCatForStream("text"))
	time.Sleep(10 * time.Millisecond)
	tm.closePhase()
	snap := tm.snapshot(time.Now(), false)
	ms := snap["ms"].(map[string]int64)
	if ms[timeThinking] < 20 || ms[timeAnswer] < 5 {
		t.Fatalf("stream split = %v", ms)
	}
}

func TestTurnTimingsChargeTimeToFirstTokenBeforeTheStream(t *testing.T) {
	tm := newTurnTimings(time.Now())
	tm.markPhase(timeWaiting)
	time.Sleep(30 * time.Millisecond)
	tm.markPhase(timingCatForStream("thinking"))
	time.Sleep(10 * time.Millisecond)
	tm.closePhase()
	ms := tm.snapshot(time.Now(), false)["ms"].(map[string]int64)
	if ms[timeWaiting] < 25 {
		t.Fatalf("waiting = %d ms, want the pre-stream gap", ms[timeWaiting])
	}
	if ms[timeThinking] > 25 {
		t.Fatalf("thinking = %d ms, first-token wait leaked in", ms[timeThinking])
	}
}

func TestTimingRowSurvivesResumeWithoutEnteringHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	j, err := OpenJournal(path, false)
	if err != nil {
		t.Fatal(err)
	}
	snap := newTurnTimings(time.Now()).snapshot(time.Now(), false)
	if err := j.AppendRow("timing", snap); err != nil {
		t.Fatal(err)
	}
	if err := j.AppendItem(json.RawMessage(`{"role":"user","content":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	_ = j.Close()

	turns := sessionTimings(path)
	if len(turns) != 1 {
		t.Fatalf("timings = %d rows, want 1", len(turns))
	}
	var back map[string]any
	if err := json.Unmarshal(turns[0], &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back["total_ms"]; !ok {
		t.Fatalf("stored turn lacks total_ms: %s", turns[0])
	}

	reopened, err := OpenJournal(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if len(reopened.History) != 1 {
		t.Fatalf("history = %d items, want 1 (timing row must stay out)", len(reopened.History))
	}
}

func TestTurnTimingsWaitForFirstTokenStartsAtSend(t *testing.T) {
	a := &Agent{Turn: newTurnTimings(time.Now())}
	a.beginModelCall()
	time.Sleep(30 * time.Millisecond) // slot wait and request build
	a.beginWaiting()
	time.Sleep(10 * time.Millisecond)
	a.Turn.closePhase()
	ms := a.Turn.snapshot(time.Now(), false)["ms"].(map[string]int64)
	if ms[timePrep] < 20 {
		t.Fatalf("prep = %d ms, want the slot wait", ms[timePrep])
	}
	if ms[timeWaiting] > 25 {
		t.Fatalf("waiting = %d ms, slot wait leaked in", ms[timeWaiting])
	}
}

func TestSendHookReachesTheTransport(t *testing.T) {
	fired := 0
	fireSendHook(withSendHook(context.Background(), func() { fired++ }))
	fireSendHook(context.Background())
	if fired != 1 {
		t.Fatalf("hook fired %d times, want 1", fired)
	}
}
