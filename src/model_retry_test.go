package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// useModelRetry swaps the shared retry policy for a fast test policy and
// records the visible progress lines instead of printing them.
func useModelRetry(t *testing.T, cfg modelRetryConfig) *[]string {
	t.Helper()
	oldPolicy, oldProgress := modelRetry, modelRetryProgress
	modelRetry = cfg
	lines := &[]string{}
	modelRetryProgress = func(retry, maxRetries int, delay time.Duration) {
		*lines = append(*lines, modelRetryProgressLine(retry, maxRetries, delay))
	}
	t.Cleanup(func() { modelRetry, modelRetryProgress = oldPolicy, oldProgress })
	return lines
}

func fastModelRetry(t *testing.T) *[]string {
	t.Helper()
	return useModelRetry(t, modelRetryConfig{MaxAttempts: 4, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond})
}

// The documented policy numbers: 8 attempts, 1 s base doubling to a 30 s cap,
// 91 s worst-case wait for one call.
func TestModelRetryPolicyNumbers(t *testing.T) {
	if modelRetry.MaxAttempts != 8 || modelRetry.BaseDelay != time.Second || modelRetry.MaxDelay != 30*time.Second {
		t.Fatalf("shared policy changed: %+v", modelRetry)
	}
	var total time.Duration
	for retry := 1; retry < modelRetry.MaxAttempts; retry++ {
		total += modelRetryDelay(modelRetry, retry, 0, false)
	}
	if total != 91*time.Second {
		t.Fatalf("worst-case wait = %s, want 91s", total)
	}
}

func TestTransientModelStatusClassification(t *testing.T) {
	for _, status := range []int{408, 409, 429, 500, 502, 503, 504} {
		if !transientModelStatus(status) {
			t.Errorf("status %d must be transient", status)
		}
	}
	for _, status := range []int{400, 401, 403, 404, 405, 422} {
		if transientModelStatus(status) {
			t.Errorf("status %d must not be transient", status)
		}
	}
}

func TestTransientModelFailureClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"429", newModelHTTPError("HTTP 429", 429, nil), true},
		{"408", newModelHTTPError("HTTP 408", 408, nil), true},
		{"409", newModelHTTPError("HTTP 409", 409, nil), true},
		{"500", newModelHTTPError("HTTP 500", 500, nil), true},
		{"503", newModelHTTPError("HTTP 503", 503, nil), true},
		{"400", newModelHTTPError("HTTP 400", 400, nil), false},
		{"401", newModelHTTPError("HTTP 401", 401, nil), false},
		{"403", newModelHTTPError("HTTP 403", 403, nil), false},
		{"404", newModelHTTPError("HTTP 404", 404, nil), false},
		{"422", newModelHTTPError("HTTP 422", 422, nil), false},
		{"code server_error", newModelCodeError("failed", "server_error"), true},
		{"code rate_limit_exceeded", newModelCodeError("failed", "rate_limit_exceeded"), true},
		{"code temporarily_unavailable", newModelCodeError("failed", "temporarily_unavailable"), true},
		{"code invalid_request_error", newModelCodeError("failed", "invalid_request_error"), false},
		{"network refused", fmt.Errorf("dial tcp: %w", syscall.ECONNREFUSED), true},
		{"network reset", fmt.Errorf("read: %w", syscall.ECONNRESET), true},
		{"network unreachable", fmt.Errorf("dial: %w", syscall.ENETUNREACH), true},
		{"empty stream", errors.New("Chat Completions stream ended without content"), true},
		{"context canceled", context.Canceled, false},
		{"context deadline", context.DeadlineExceeded, false},
		{"plain error", errors.New("invalid request"), false},
		{"stream error after headers", &nonRetryableError{syscall.ECONNRESET}, false},
	}
	for _, tc := range cases {
		if _, _, got := transientModelFailure(tc.err); got != tc.want {
			t.Errorf("%s: transient=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if d, ok := parseRetryAfter("3", now); !ok || d != 3*time.Second {
		t.Fatalf("delta-seconds: %s %v", d, ok)
	}
	if d, ok := parseRetryAfter(" 0 ", now); !ok || d != 0 {
		t.Fatalf("zero: %s %v", d, ok)
	}
	if d, ok := parseRetryAfter(now.Add(5*time.Second).Format(http.TimeFormat), now); !ok || d != 5*time.Second {
		t.Fatalf("http-date: %s %v", d, ok)
	}
	if d, ok := parseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now); !ok || d != 0 {
		t.Fatalf("past http-date: %s %v", d, ok)
	}
	for _, bad := range []string{"", "soon", "-2"} {
		if _, ok := parseRetryAfter(bad, now); ok {
			t.Errorf("%q must not parse", bad)
		}
	}
}

func TestModelRetryDelayBackoffAndRetryAfterCap(t *testing.T) {
	cfg := modelRetryConfig{MaxAttempts: 8, BaseDelay: time.Second, MaxDelay: 30 * time.Second}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, w := range want {
		if got := modelRetryDelay(cfg, i+1, 0, false); got != w {
			t.Fatalf("retry %d delay = %s, want %s", i+1, got, w)
		}
	}
	if got := modelRetryDelay(cfg, 1, 5*time.Second, true); got != 5*time.Second {
		t.Fatalf("Retry-After 5s used as %s", got)
	}
	if got := modelRetryDelay(cfg, 1, 10*time.Minute, true); got != 30*time.Second {
		t.Fatalf("Retry-After beyond the cap used as %s", got)
	}
}

func TestNewModelHTTPErrorHonoursRetryAfterOnlyFor429And503(t *testing.T) {
	header := http.Header{"Retry-After": []string{"7"}}
	for _, status := range []int{429, 503} {
		e := newModelHTTPError("boom", status, header)
		if !e.hasRetryAfter || e.RetryAfter != 7*time.Second {
			t.Fatalf("status %d: Retry-After not honoured: %+v", status, e)
		}
	}
	for _, status := range []int{500, 400, 404} {
		e := newModelHTTPError("boom", status, header)
		if e.hasRetryAfter {
			t.Fatalf("status %d: Retry-After must be ignored: %+v", status, e)
		}
	}
}

func TestWithModelRetryRetriesTransientUntilSuccess(t *testing.T) {
	lines := useModelRetry(t, modelRetryConfig{MaxAttempts: 4, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	calls := 0
	out, err := withModelRetry(context.Background(), func(attempt int) (string, error) {
		calls++
		if calls < 3 {
			return "", newModelHTTPError("HTTP 429", 429, nil)
		}
		return "ok", nil
	})
	if err != nil || out != "ok" || calls != 3 {
		t.Fatalf("out=%q calls=%d err=%v", out, calls, err)
	}
	want := []string{"API: transient error; retry 1/3 in 1ms", "API: transient error; retry 2/3 in 2ms"}
	if strings.Join(*lines, "|") != strings.Join(want, "|") {
		t.Fatalf("progress lines = %v", *lines)
	}
}

func TestWithModelRetryUsesRetryAfterAndCapsIt(t *testing.T) {
	lines := useModelRetry(t, modelRetryConfig{MaxAttempts: 3, BaseDelay: 2 * time.Millisecond, MaxDelay: 20 * time.Millisecond})
	calls := 0
	header := http.Header{"Retry-After": []string{"1"}}
	out, err := withModelRetry(context.Background(), func(attempt int) (string, error) {
		calls++
		if calls == 1 {
			return "", newModelHTTPError("HTTP 429", 429, header)
		}
		return "ok", nil
	})
	if err != nil || out != "ok" || calls != 2 {
		t.Fatalf("out=%q calls=%d err=%v", out, calls, err)
	}
	if len(*lines) != 1 || !strings.Contains((*lines)[0], "in 20ms") {
		t.Fatalf("Retry-After not capped by the shared budget: %v", *lines)
	}
}

func TestWithModelRetryBudgetExhaustedReturnsLastError(t *testing.T) {
	lines := useModelRetry(t, modelRetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
	calls := 0
	wantErr := newModelHTTPError("Responses API HTTP 429 at x: rate limited", 429, nil)
	_, err := withModelRetry(context.Background(), func(attempt int) (string, error) {
		calls++
		return "", wantErr
	})
	if calls != 3 || err == nil || err.Error() != wantErr.Error() {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	if len(*lines) != 2 || !strings.Contains((*lines)[1], "retry 2/2") {
		t.Fatalf("progress lines = %v", *lines)
	}
}

func TestWithModelRetryDoesNotRetryPermanentFailure(t *testing.T) {
	lines := fastModelRetry(t)
	calls := 0
	_, err := withModelRetry(context.Background(), func(attempt int) (string, error) {
		calls++
		return "", newModelHTTPError("HTTP 400: bad request", 400, nil)
	})
	if calls != 1 || err == nil || !strings.Contains(err.Error(), "HTTP 400") || len(*lines) != 0 {
		t.Fatalf("calls=%d err=%v lines=%v", calls, err, *lines)
	}
}

func TestWithModelRetryCancelDuringWait(t *testing.T) {
	useModelRetry(t, modelRetryConfig{MaxAttempts: 5, BaseDelay: 5 * time.Second, MaxDelay: 5 * time.Second})
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := withModelRetry(ctx, func(attempt int) (string, error) {
		calls++
		return "", newModelHTTPError("HTTP 429", 429, nil)
	})
	if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) > time.Second {
		t.Fatalf("calls=%d elapsed=%s err=%v", calls, time.Since(start), err)
	}
}

func TestWithModelRetryCanceledBeforeCall(t *testing.T) {
	useModelRetry(t, modelRetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	_, err := withModelRetry(ctx, func(attempt int) (string, error) {
		calls++
		return "ok", nil
	})
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

// Every non-Responses wire format retries a transient 429 under the shared
// policy and succeeds within the budget instead of aborting the run.
func TestRespondFamilyRetries429AcrossWireFormats(t *testing.T) {
	cases := []struct {
		name, suffix, success string
	}{
		{"chat-completions", "/openai/v1/chat/completions", "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"},
		{"messages", "/anthropic/v1", "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n"},
		{"gemini", "/google/v1beta", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := fastModelRetry(t)
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", "1")
					http.Error(w, "temporarily rate-limited upstream (limit_source: upstream_provider_shared_pool)", http.StatusTooManyRequests)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.success)
			}))
			defer srv.Close()
			c := NewClient("key")
			c.BaseURL = srv.URL + tc.suffix
			c.HTTP = srv.Client()
			resp, err := c.Respond(context.Background(), "model", "", []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"hi"}`)}, false, false, "", nil, nil)
			if err != nil || responseText(resp) != "ok" || calls.Load() != 2 {
				t.Fatalf("text=%q calls=%d err=%v", responseText(resp), calls.Load(), err)
			}
			if len(*lines) != 1 || !strings.Contains((*lines)[0], "retry 1/3 in 5ms") {
				t.Fatalf("progress lines = %v", *lines)
			}
		})
	}
}

// A permanent HTTP failure in a non-Responses format is not retried and keeps
// the existing error text.
func TestRespondFamilyDoesNotRetryPermanentHTTPError(t *testing.T) {
	cases := []struct {
		name, suffix string
		status       int
	}{
		{"chat-completions 400", "/openai/v1/chat/completions", http.StatusBadRequest},
		{"messages 401", "/anthropic/v1", http.StatusUnauthorized},
		{"gemini 403", "/google/v1beta", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := fastModelRetry(t)
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				http.Error(w, "nope", tc.status)
			}))
			defer srv.Close()
			c := NewClient("key")
			c.BaseURL = srv.URL + tc.suffix
			c.HTTP = srv.Client()
			_, err := c.Respond(context.Background(), "model", "", []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"hi"}`)}, false, false, "", nil, nil)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("API HTTP %d", tc.status)) || calls.Load() != 1 || len(*lines) != 0 {
				t.Fatalf("calls=%d err=%v lines=%v", calls.Load(), err, *lines)
			}
		})
	}
}

// A stream that closed before any content reached the caller is retried under
// the same shared budget.
func TestRespondFamilyRetriesEmptyStreamWithinBudget(t *testing.T) {
	fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, "data: {\"choices\":[]}\n\n")
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
	}))
	defer srv.Close()
	c := NewClient("key")
	c.BaseURL = srv.URL + "/openai/v1/chat/completions"
	c.HTTP = srv.Client()
	resp, err := c.Respond(context.Background(), "model", "", []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"hi"}`)}, false, false, "", nil, nil)
	if err != nil || responseText(resp) != "ok" || calls.Load() != 2 {
		t.Fatalf("text=%q calls=%d err=%v", responseText(resp), calls.Load(), err)
	}
}

// The main Responses path retries 429 with a capped Retry-After.
func TestRespondRetries429WithRetryAfterInResponses(t *testing.T) {
	lines := fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "temporarily rate-limited upstream (limit_source: upstream_provider_shared_pool)", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":1}}`)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	out, err := c.Respond(context.Background(), "model", "low", nil, false, false, "", nil, nil)
	if err != nil || out.Status != "completed" || calls.Load() != 2 || c.InputTokens != 5 {
		t.Fatalf("status=%q calls=%d input=%d err=%v", out.Status, calls.Load(), c.InputTokens, err)
	}
	if len(*lines) != 1 || !strings.Contains((*lines)[0], "in 5ms") {
		t.Fatalf("progress lines = %v", *lines)
	}
}

func TestSummarizeRetriesTransientThenSucceeds(t *testing.T) {
	lines := fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"compact memory"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	got, err := c.Summarize(context.Background(), "model", "long history", 100)
	if err != nil || got != "compact memory" || calls.Load() != 2 || len(*lines) != 1 {
		t.Fatalf("summary=%q calls=%d err=%v lines=%v", got, calls.Load(), err, *lines)
	}
}

func TestSummarizeExhaustsSharedBudgetThenFails(t *testing.T) {
	useModelRetry(t, modelRetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "overloaded", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	_, err := c.Summarize(context.Background(), "model", "long history", 100)
	if err == nil || !strings.Contains(err.Error(), "Summarization HTTP 503") || calls.Load() != 3 {
		t.Fatalf("calls=%d err=%v", calls.Load(), err)
	}
}

// A permanent error stops Summarize at once instead of burning the budget.
func TestSummarizeDoesNotRetryPermanentFailure(t *testing.T) {
	fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	_, err := c.Summarize(context.Background(), "model", "long history", 100)
	if err == nil || !strings.Contains(err.Error(), "Summarization HTTP 400") || calls.Load() != 1 {
		t.Fatalf("calls=%d err=%v", calls.Load(), err)
	}
}

func TestFilterOutputRetriesTransientThenSucceeds(t *testing.T) {
	lines := fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"kept line"}]}],"usage":{"input_tokens":2,"output_tokens":1}}`)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	got, err := c.FilterOutput(context.Background(), "model", "task", "ls", "", "output")
	if err != nil || got != "kept line" || calls.Load() != 2 || len(*lines) != 1 {
		t.Fatalf("filtered=%q calls=%d err=%v lines=%v", got, calls.Load(), err, *lines)
	}
}

func TestOneShotRetries429OnChatCompletions(t *testing.T) {
	fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"side answer\"}}]}\n\n")
	}))
	defer srv.Close()
	c := NewClient("key")
	c.BaseURL = srv.URL + "/openai/v1/chat/completions"
	c.HTTP = srv.Client()
	got, err := c.oneShot(context.Background(), "model", "instructions", "question")
	if err != nil || got != "side answer" || calls.Load() != 2 {
		t.Fatalf("got=%q calls=%d err=%v", got, calls.Load(), err)
	}
}

// The definition-test side task goes through Respond and therefore through the
// shared policy as well.
func TestDefinitionJudgeRetriesTransientThenSucceeds(t *testing.T) {
	fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"pass\":true,\"reason\":\"ok\"}"}]}]}`)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	a := &Agent{Cfg: Config{Model: "model"}, Client: c}
	pass, reason, err := a.judgeDefinitionMessage(context.Background(), "the check", "the message")
	if err != nil || !pass || reason != "ok" || calls.Load() != 2 {
		t.Fatalf("pass=%v reason=%q calls=%d err=%v", pass, reason, calls.Load(), err)
	}
}

// Compaction retries a transient 429 through the shared helper and still raises
// its output ceiling for a truncated answer.
func TestCompactionAskRetriesTransientAndRaisesCeiling(t *testing.T) {
	fastModelRetry(t)
	var calls atomic.Int64
	var ceilings []float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxOutputTokens float64 `json:"max_output_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ceilings = append(ceilings, body.MaxOutputTokens)
		switch calls.Add(1) {
		case 1:
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case 2:
			_, _ = io.WriteString(w, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}`)
		default:
			_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"compacted"}]}],"usage":{"input_tokens":2,"output_tokens":1}}`)
		}
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	got, err := c.compactionAsk(context.Background(), "model", "instructions", "long input", 100)
	if err != nil || got != "compacted" || calls.Load() != 3 {
		t.Fatalf("got=%q calls=%d err=%v", got, calls.Load(), err)
	}
	if len(ceilings) != 3 || ceilings[1] != ceilings[0] || ceilings[2] <= ceilings[1] {
		t.Fatalf("ceiling was not raised after the incomplete answer: %v", ceilings)
	}
}

func TestAutopilotPilotRetriesTransientThenSucceeds(t *testing.T) {
	fastModelRetry(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"action\":\"done\",\"message\":\"\",\"reason\":\"all good\"}"}]}],"usage":{"input_tokens":2,"output_tokens":1}}`)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	dec, err := c.Pilot(context.Background(), "model", "low", "objective", "report", "", nil)
	if err != nil || dec.Action != "done" || calls.Load() != 2 {
		t.Fatalf("dec=%+v calls=%d err=%v", dec, calls.Load(), err)
	}
}
