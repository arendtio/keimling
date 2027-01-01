package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// shortenModelRetry keeps the retry tests fast by shrinking the shared policy
// to millisecond waits and restores the real one afterwards. Pass a config to
// test a specific policy.
func shortenModelRetry(t *testing.T, cfg ...modelRetryConfig) func() {
	t.Helper()
	old := modelRetry
	if len(cfg) > 0 {
		modelRetry = cfg[0]
	} else {
		modelRetry = modelRetryConfig{MaxAttempts: old.MaxAttempts, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
	}
	return func() { modelRetry = old }
}

func writeReviewVerdict(w http.ResponseWriter, decision, reason string) {
	text, _ := json.Marshal(fmt.Sprintf(`{"decision":%q,"reason":%q}`, decision, reason))
	fmt.Fprintf(w, `{"output":[{"type":"message","content":[{"type":"output_text","text":%s}]}]}`, text)
}

func reviewTestServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(srv.Close)
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	return c
}

func askReview(c *Client, ctx context.Context) (Verdict, error) {
	return c.Review(ctx, "review-model", "", "exec", `{"command":"ls"}`, "/work", "", "", nil, false)
}

// A reviewer 429 with Retry-After is retried through the shared policy, and
// the review settles only after that budget is exhausted.
func TestReviewRetries429WithRetryAfterThroughSharedPolicy(t *testing.T) {
	lines := useModelRetry(t, modelRetryConfig{MaxAttempts: 4, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond})
	calls := 0
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		writeReviewVerdict(w, "approve", "routine work")
	})
	verdict, err := askReview(c, context.Background())
	if err != nil || verdict.Decision != "approve" || calls != 2 {
		t.Fatalf("decision=%q calls=%d err=%v", verdict.Decision, calls, err)
	}
	if len(*lines) != 1 || !strings.Contains((*lines)[0], "retry 1/3 in 5ms") {
		t.Fatalf("progress lines = %v", *lines)
	}
}

// The decision-model review path uses the shared policy too: a 503 is retried,
// a 400 is not.
func TestReviewDecisionUsesSharedPolicy(t *testing.T) {
	for _, tc := range []struct {
		status   int
		wantCall int64
	}{
		{http.StatusServiceUnavailable, 2},
		{http.StatusBadRequest, 1},
	} {
		fastModelRetry(t)
		var calls int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls++; calls == 1 {
				http.Error(w, "nope", tc.status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"answers":[{"type":"choice","name":"decision","choice":"approve","confidence":0.91}]}`)
		}))
		c := NewClient("key")
		c.BaseURL = srv.URL + "/v1"
		c.HTTP = srv.Client()
		v, err := c.ReviewDecision(context.Background(), "ms/decision-1.1", "", "exec", `{"command":"ls"}`, "/tmp", "", "", nil, true)
		srv.Close()
		if calls != tc.wantCall {
			t.Fatalf("status %d: calls=%d want %d", tc.status, calls, tc.wantCall)
		}
		if tc.status == http.StatusServiceUnavailable {
			if err != nil || v.Decision != "approve" {
				t.Fatalf("status %d: verdict=%+v err=%v", tc.status, v, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "review HTTP 400") {
			t.Fatalf("status %d: err=%v", tc.status, err)
		}
	}
}

// A short reviewer outage is retried, so a hiccup no longer ends the plan.
func TestReviewRetriesATransientOutage(t *testing.T) {
	defer shortenModelRetry(t)()
	calls := 0
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		writeReviewVerdict(w, "approve", "routine work")
	})
	verdict, err := askReview(c, context.Background())
	if err != nil || verdict.Decision != "approve" || calls != 3 {
		t.Fatalf("decision=%q calls=%d err=%v", verdict.Decision, calls, err)
	}
}

// The shared budget is retried first; then the outage stands and the caller decides.
func TestReviewGivesUpAfterTheSharedBudget(t *testing.T) {
	defer shortenModelRetry(t)()
	calls := 0
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "server error", http.StatusInternalServerError)
	})
	verdict, err := askReview(c, context.Background())
	if err == nil || !strings.Contains(err.Error(), "review HTTP 500") || calls != modelRetry.MaxAttempts {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	human := settleReview(true, true, verdict.Decision, verdict.Reason, err)
	if !human.Ask || human.Deny || !strings.Contains(human.Reason, "review unavailable") {
		t.Fatalf("attended outage: %+v", human)
	}
	alone := settleReview(true, false, verdict.Decision, verdict.Reason, err)
	if !alone.Deny || alone.Ask || !strings.Contains(alone.Reason, "review unavailable") {
		t.Fatalf("unattended outage: %+v", alone)
	}
}

// A reviewer model on a Chat Completions endpoint is asked in that format
// instead of posting an OpenAI Responses request to the same host.
func TestReviewSpeaksTheEndpointsWireFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openai/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
			http.Error(w, "wrong endpoint", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"decision\\\":\\\"approve\\\",\\\"reason\\\":\\\"routine\\\"}\"}}]}\n\n")
	}))
	defer srv.Close()
	c := NewClient("key")
	c.BaseURL = srv.URL + "/openai/v1/chat/completions"
	verdict, err := askReview(c, context.Background())
	if err != nil || verdict.Decision != "approve" {
		t.Fatalf("verdict=%+v err=%v", verdict, err)
	}
}

// A canceled run does not wait out the backoff.
func TestReviewBackoffStopsWhenTheContextIsCanceled(t *testing.T) {
	defer shortenModelRetry(t, modelRetryConfig{MaxAttempts: modelRetry.MaxAttempts, BaseDelay: 5 * time.Second, MaxDelay: 5 * time.Second})()
	calls := 0
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "server error", http.StatusInternalServerError)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := askReview(c, ctx)
	if err == nil || calls != 1 || time.Since(start) > 2*time.Second {
		t.Fatalf("calls=%d elapsed=%s err=%v", calls, time.Since(start), err)
	}
}

// The distinction the outage needs: a human decides when one can be asked, and
// a run with nobody there (a live realtime call, a headless run) refuses.
func TestReviewOutageAsksTheHumanUnlessNobodyCanAnswer(t *testing.T) {
	human := settleReview(true, true, "", "", errReviewDown)
	if !human.Ask || human.Deny || !strings.Contains(human.Reason, "review unavailable") {
		t.Fatalf("attended: %+v", human)
	}
	alone := settleReview(true, false, "", "", errReviewDown)
	if !alone.Deny || alone.Ask || !strings.Contains(alone.Reason, "review unavailable") {
		t.Fatalf("unattended: %+v", alone)
	}
	workspace := settleReview(false, true, "", "", errReviewDown)
	if !workspace.Ask || workspace.Deny {
		t.Fatalf("workspace: %+v", workspace)
	}
	if !(&Agent{ApprovalCh: make(chan bool, 1)}).canAskHuman(context.Background(), nil) {
		t.Fatal("the app shows the question, so the agent can ask")
	}
	stdin := bufio.NewReader(strings.NewReader("y\n"))
	if !(&Agent{}).canAskHuman(context.Background(), stdin) {
		t.Fatal("the CLI reads the answer from stdin")
	}
	if (&Agent{}).canAskHuman(context.Background(), nil) {
		t.Fatal("no channel, no reader, no terminal: nobody to ask")
	}
	if !inRealtimeCall(withRealtimeCall(context.Background())) || inRealtimeCall(context.Background()) {
		t.Fatal("the realtime marker is not carried by the context")
	}
	live := withRealtimeCall(context.Background())
	if (&Agent{ApprovalCh: make(chan bool, 1)}).canAskHuman(live, stdin) {
		t.Fatal("a live realtime call has no approval prompt")
	}
	if g := gateToolCall(true, "yolo", "exec", `{"command":"make check"}`, false); !g.Allow || g.Review {
		t.Fatalf("yolo never reviews, so an outage cannot refuse it: %+v", g)
	}
}

// The card shows the review before the gate passes, and the run only after it.
func TestReviewedCallEmitsReviewThenGo(t *testing.T) {
	defer shortenModelRetry(t)()
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeReviewVerdict(w, "approve", "routine work")
	})
	var phases []string
	a := &Agent{
		Client: c,
		Cfg:    Config{Mode: "auto", AgentInstanceID: "agent-1", ThreadID: "th-1"},
		Emit: func(kind, text string) {
			var m map[string]any
			if kind != "tool" || json.Unmarshal([]byte(text), &m) != nil {
				return
			}
			if name, _ := m["name"].(string); name == "mcp__demo__echo" {
				phase, _ := m["phase"].(string)
				phases = append(phases, phase)
			}
		},
	}
	adm, err := a.beginToolCall(context.Background(), nil, Item{Name: "mcp__demo__echo", CallID: "call-1", Arguments: `{}`})
	if err != nil || !adm.Allowed {
		t.Fatalf("admit=%+v err=%v", adm, err)
	}
	if strings.Join(phases, ",") != "start,review,go" {
		t.Fatalf("phases=%v", phases)
	}
}

// A review that asks refuses an agent run, and no go phase follows.
func TestRefusedCallEmitsReviewWithoutGo(t *testing.T) {
	defer shortenModelRetry(t)()
	c := reviewTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeReviewVerdict(w, "ask", "touches the network")
	})
	var phases []string
	a := &Agent{
		Client: c,
		Cfg:    Config{Mode: "auto", AgentInstanceID: "agent-1", ThreadID: "th-1"},
		Emit: func(kind, text string) {
			var m map[string]any
			if kind != "tool" || json.Unmarshal([]byte(text), &m) != nil {
				return
			}
			if name, _ := m["name"].(string); name == "mcp__demo__echo" {
				phase, _ := m["phase"].(string)
				phases = append(phases, phase)
			}
		},
	}
	adm, err := a.beginToolCall(context.Background(), nil, Item{Name: "mcp__demo__echo", CallID: "call-2", Arguments: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	if adm.Allowed || !adm.Deny {
		t.Fatalf("admit=%+v", adm)
	}
	if strings.Join(phases, ",") != "start,review" {
		t.Fatalf("phases=%v", phases)
	}
}
