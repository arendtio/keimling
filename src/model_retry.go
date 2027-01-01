package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// modelRetryConfig is the one retry/backoff policy for transient model API
// failures. Every model call path (main chat in every wire format, side tasks,
// the auto-mode approval review, and summarization/compaction) runs through
// withModelRetry, so they all share these numbers and this wording.
//
// Budget: MaxAttempts = 8 (the first call plus 7 retries) with a 1 s base delay
// that doubles per retry and is capped at 30 s per wait: 1, 2, 4, 8, 16, 30, 30 s
// = 91 s worst-case wait for one call. That outlasts the old ~63 s main-chat
// budget (5 retries) and gives an upstream shared-pool 429 ("retry shortly")
// room to clear, while every wait selects on ctx.Done() so a user stop or
// context cancel ends the retry at once. A provider Retry-After wins over the
// exponential step but is capped at MaxDelay, so one header cannot stretch the
// budget.
type modelRetryConfig struct {
	MaxAttempts int           // total attempts including the first call
	BaseDelay   time.Duration // wait before the first retry; doubles per retry
	MaxDelay    time.Duration // cap for one wait, also caps a Retry-After value
}

// modelRetry is the single policy shared by every model call path.
var modelRetry = modelRetryConfig{MaxAttempts: 8, BaseDelay: time.Second, MaxDelay: 30 * time.Second}

// modelRetryProgressLine is the one visible progress wording for a retry.
func modelRetryProgressLine(retry, maxRetries int, delay time.Duration) string {
	return fmt.Sprintf("API: transient error; retry %d/%d in %s", retry, maxRetries, delay)
}

// modelRetryProgress prints the one visible progress line for a retry. Tests
// replace it to observe retries without capturing stdout.
var modelRetryProgress = func(retry, maxRetries int, delay time.Duration) {
	fmt.Printf("\n%s\n", modelRetryProgressLine(retry, maxRetries, delay))
}

// modelAPIError is a failed model HTTP call carrying the fields the shared
// retry decision needs: HTTP status, provider error code, and Retry-After.
// Error() keeps the caller-visible message unchanged.
type modelAPIError struct {
	msg           string
	Status        int
	Code          string
	RetryAfter    time.Duration
	hasRetryAfter bool
}

func (e *modelAPIError) Error() string { return e.msg }

// newModelHTTPError records a non-2xx model response. Retry-After is honoured
// only for 429 and 503, where providers mean it for rate limits/overload.
func newModelHTTPError(msg string, status int, header http.Header) *modelAPIError {
	e := &modelAPIError{msg: msg, Status: status}
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		if d, ok := parseRetryAfter(header.Get("Retry-After"), time.Now()); ok {
			e.RetryAfter, e.hasRetryAfter = d, true
		}
	}
	return e
}

// newModelCodeError records a provider-side failure code from an otherwise
// successful HTTP answer (Responses status=failed).
func newModelCodeError(msg, code string) *modelAPIError {
	return &modelAPIError{msg: msg, Code: code}
}

// parseRetryAfter reads a Retry-After header as delta-seconds or an HTTP-date.
func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(value, 10, 64); err == nil {
		if secs < 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if at, err := http.ParseTime(value); err == nil {
		d := at.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// transientModelStatus reports whether an HTTP status is a transient model API
// failure: request timeout, conflict, rate limit, or any server error.
func transientModelStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusConflict || status == http.StatusTooManyRequests || status >= 500
}

// transientModelErrorCode reports whether a provider error code inside a failed
// response is transient.
func transientModelErrorCode(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "server_error", "rate_limit_exceeded", "temporarily_unavailable":
		return true
	}
	return false
}

// nonRetryableError marks a failure the shared helper must not retry even when
// its cause looks transient, such as a stream that broke after text already
// reached the user.
type nonRetryableError struct{ err error }

func (e *nonRetryableError) Error() string { return e.err.Error() }
func (e *nonRetryableError) Unwrap() error { return e.err }

// transientModelFailure classifies err for the shared retry policy and returns
// a provider Retry-After value when that failure carried one.
func transientModelFailure(err error) (retryAfter time.Duration, hasRetryAfter, transient bool) {
	if err == nil {
		return 0, false, false
	}
	var permanent *nonRetryableError
	if errors.As(err, &permanent) {
		return 0, false, false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 0, false, false
	}
	if emptyStreamAnswer(err) {
		return 0, false, true
	}
	var apiErr *modelAPIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Status != 0:
			return apiErr.RetryAfter, apiErr.hasRetryAfter, transientModelStatus(apiErr.Status)
		case apiErr.Code != "":
			return 0, false, transientModelErrorCode(apiErr.Code)
		}
		return 0, false, false
	}
	return 0, false, retryableNetworkError(err)
}

// modelRetryDelay is the wait before 1-based retry retry. A provider
// Retry-After wins over the exponential step but never exceeds MaxDelay.
func modelRetryDelay(cfg modelRetryConfig, retry int, retryAfter time.Duration, hasRetryAfter bool) time.Duration {
	maxDelay := cfg.MaxDelay
	if maxDelay <= 0 {
		maxDelay = time.Second
	}
	if retry > 1 && cfg.BaseDelay <= 0 {
		retry = 1
	}
	if hasRetryAfter && retryAfter > 0 {
		if retryAfter > maxDelay {
			return maxDelay
		}
		return retryAfter
	}
	delay := cfg.BaseDelay
	if delay <= 0 {
		delay = time.Millisecond
	}
	for i := 1; i < retry; i++ {
		if delay >= maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

// withModelRetry runs call under the shared policy and returns the first
// success. call receives the 0-based attempt number. A failure the policy does
// not classify as transient returns at once; so does context cancellation,
// which also interrupts a running wait. After MaxAttempts attempts the last
// error is returned unchanged.
func withModelRetry[T any](ctx context.Context, call func(attempt int) (T, error)) (T, error) {
	cfg := modelRetry
	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 1
	}
	var zero T
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		result, err := call(attempt)
		if err == nil {
			return result, nil
		}
		retryAfter, hasRetryAfter, transient := transientModelFailure(err)
		if !transient || attempt+1 >= cfg.MaxAttempts {
			return zero, err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return zero, ctxErr
		}
		delay := modelRetryDelay(cfg, attempt+1, retryAfter, hasRetryAfter)
		modelRetryProgress(attempt+1, cfg.MaxAttempts-1, delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
	}
}
