package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// Turn timing buckets. A turn runs from the user message until the agent is
// idle again; anything not attributed below lands in "rest".
const (
	timePrep       = "prep"       // turn started → request leaves (slot wait, request build)
	timeWaiting    = "waiting"    // request sent → first streamed token
	timeThinking   = "thinking"   // reasoning streamed to the UI
	timeAnswer     = "answer"     // visible assistant text streaming
	timeToolArgs   = "tool_args"  // streamed function-call arguments
	timeToolRun    = "tool_run"   // tool bodies (exec, MCP, delegate, …)
	timeFilter     = "filter"     // output filtering model call
	timeReview     = "review"     // auto-mode safety check of a tool call
	timeApproval   = "approval"   // waiting for the human
	timeAutopilot  = "autopilot"  // autopilot supervisor decisions
	timeCompaction = "compaction" // context compaction
)

var turnTimingCats = []string{
	timePrep, timeWaiting, timeThinking, timeAnswer, timeToolArgs, timeToolRun,
	timeFilter, timeReview, timeApproval, timeAutopilot, timeCompaction,
}

// turnTimings splits one turn into wall-clock milliseconds per bucket.
type turnTimings struct {
	mu        sync.Mutex
	start     time.Time
	ms        map[string]int64
	phase     string
	phaseMark time.Time
}

func newTurnTimings(at time.Time) *turnTimings {
	return &turnTimings{start: at, ms: map[string]int64{}}
}

func (t *turnTimings) add(cat string, d time.Duration) {
	if t == nil || d <= 0 {
		return
	}
	t.mu.Lock()
	t.ms[cat] += d.Milliseconds()
	t.mu.Unlock()
}

// markPhase closes the running stream phase and opens the next one. Between two
// deltas the time belongs to the kind that was streaming.
func (t *turnTimings) markPhase(kind string) {
	if t == nil {
		return
	}
	now := time.Now()
	t.mu.Lock()
	if t.phase != "" {
		t.ms[t.phase] += now.Sub(t.phaseMark).Milliseconds()
	}
	t.phase = kind
	t.phaseMark = now
	t.mu.Unlock()
}

// closePhase ends the stream split so the trailing silence is not charged to
// the last kind.
func (t *turnTimings) closePhase() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.phase != "" {
		t.ms[t.phase] += time.Since(t.phaseMark).Milliseconds()
		t.phase = ""
	}
	t.mu.Unlock()
}

func (t *turnTimings) snapshot(now time.Time, running bool) map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	total := now.Sub(t.start).Milliseconds()
	taken := map[string]int64{}
	var named int64
	for _, c := range turnTimingCats {
		if v := t.ms[c]; v > 0 {
			taken[c] = v
			named += v
		}
	}
	// Filter time nests inside a single-call tool span; rest is clamped so a
	// small overlap cannot make a bucket negative.
	rest := total - named
	if rest < 0 {
		rest = 0
	}
	return map[string]any{
		"started":  t.start.UTC().Format(time.RFC3339),
		"total_ms": total,
		"rest_ms":  rest,
		"running":  running,
		"ms":       taken,
	}
}

// timingCatForStream maps the stream phase names of the model client.
func timingCatForStream(kind string) string {
	switch kind {
	case "thinking":
		return timeThinking
	case "tool":
		return timeToolArgs
	default:
		return timeAnswer
	}
}

func (a *Agent) beginTurnTimings() {
	a.Turn = newTurnTimings(time.Now())
	a.emitTurnTimings()
}

// beginModelCall opens the request window. The model slot and the request build
// happen inside it, so this is not yet the wait for the model.
func (a *Agent) beginModelCall() {
	a.Turn.markPhase(timePrep)
}

// beginWaiting splits at the moment the request really leaves. Without it a
// queued slot would be reported as time to first token.
func (a *Agent) beginWaiting() {
	if a.Turn != nil {
		a.Turn.markPhase(timeWaiting)
	}
}

// sendHookKey carries the split point from respondMain into the transport.
type sendHookKey struct{}

func withSendHook(ctx context.Context, f func()) context.Context {
	return context.WithValue(ctx, sendHookKey{}, f)
}

func fireSendHook(ctx context.Context) {
	if f, ok := ctx.Value(sendHookKey{}).(func()); ok && f != nil {
		f()
	}
}

func (a *Agent) addTurn(cat string, since time.Time) {
	if a.Turn != nil {
		a.Turn.add(cat, time.Since(since))
	}
}

func (a *Agent) emitTurnTimings() {
	if a.Turn == nil {
		return
	}
	a.emitJSON("timings", a.Turn.snapshot(time.Now(), true))
}

// finishTurnTimings freezes the turn, stores it beside the transcript and
// publishes the final numbers before the idle status goes out.
func (a *Agent) finishTurnTimings() {
	t := a.Turn
	if t == nil {
		return
	}
	t.closePhase()
	a.Turn = nil
	snap := t.snapshot(time.Now(), false)
	if a.Journal != nil {
		_ = a.Journal.AppendRow("timing", snap)
	}
	a.emitJSON("timings", snap)
}

// sessionTimings returns the stored turns of a journal, oldest first.
func sessionTimings(path string) []json.RawMessage {
	rows, err := readJournalRows(path)
	if err != nil {
		return nil
	}
	var out []json.RawMessage
	for _, r := range rows {
		if r.Type == "timing" && r.Branch == "" && len(r.Item) > 0 {
			out = append(out, r.Item)
		}
	}
	if len(out) > 200 {
		out = out[len(out)-200:]
	}
	return out
}
