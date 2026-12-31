package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSettingsTimezoneValidatedAndPersisted(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	session := filepath.Join(dir, "s.jsonl")
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "auto", Reasoning: "high", MaxSteps: 50, ContextLimit: 64000, ConfigPath: cfgPath, SessionPath: session},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	h := srv.Handler()

	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := put(`{"timezone":"Mars/Olympus"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid timezone accepted: %d %s", rec.Code, rec.Body.String())
	}
	if a.Cfg.Timezone != "" || a.Cfg.reportLocation() != time.Local {
		t.Fatalf("invalid timezone changed config: %q %v", a.Cfg.Timezone, a.Cfg.reportLocation())
	}
	if rec := put(`{"timezone":"Europe/Berlin"}`); rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	if a.Cfg.Timezone != "Europe/Berlin" || a.Cfg.reportLocation().String() != "Europe/Berlin" {
		t.Fatalf("timezone not applied: %q %v", a.Cfg.Timezone, a.Cfg.reportLocation())
	}
	fc, err := readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if fc.Timezone != "Europe/Berlin" {
		t.Fatalf("persisted timezone: %q", fc.Timezone)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"timezone":"Europe/Berlin"`) {
		t.Fatalf("snapshot timezone: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"timezone":""}`); rec.Code != http.StatusOK {
		t.Fatalf("clear timezone: %d %s", rec.Code, rec.Body.String())
	}
	if a.Cfg.Timezone != "" || a.Cfg.reportLocation() != time.Local {
		t.Fatalf("timezone not cleared: %q %v", a.Cfg.Timezone, a.Cfg.reportLocation())
	}
	fc, err = readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if fc.Timezone != "" {
		t.Fatalf("persisted cleared timezone: %q", fc.Timezone)
	}
}

func TestTimezoneLocalizesReportedTimesAndExec(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	if err := a.Cfg.setTimezone("Europe/Berlin"); err != nil {
		t.Fatal(err)
	}
	// Same instant: 08:38 UTC must be reported as 10:38 local wall-clock time.
	w := AgentWatch{ID: "w1", Kind: "time", FireAt: time.Date(2026, 7, 1, 8, 38, 0, 0, time.UTC), Message: "check"}
	got := watchSummary(w, a.Cfg.reportLocation())
	if !strings.Contains(got, "2026-07-01T10:38:00+02:00") || strings.Contains(got, "08:38") {
		t.Fatalf("watch summary not localized: %q", got)
	}
	if w.FireAt.Location() != time.UTC {
		t.Fatalf("stored fire time changed zone: %v", w.FireAt.Location())
	}
	if got := watchSummary(w, time.UTC); !strings.Contains(got, "2026-07-01T08:38:00Z") {
		t.Fatalf("UTC watch summary changed: %q", got)
	}
	now := time.Date(2026, 7, 1, 8, 0, 0, 0, loc)
	fireAt, _, err := parseAlarmWhen("at 10:38", now)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 7, 1, 10, 38, 0, 0, loc)
	if !fireAt.Equal(want) {
		t.Fatalf("parsed time: %v want %v", fireAt, want)
	}
	if fireAt.UTC().Location() != time.UTC {
		t.Fatalf("parsed UTC conversion: %v", fireAt.UTC().Location())
	}
	// Prompt tells the model the configured timezone and the wall-clock rule.
	prompt := a.timePrompt()
	if !strings.Contains(prompt, "Europe/Berlin") || !strings.Contains(prompt, "wall-clock") {
		t.Fatalf("time prompt: %q", prompt)
	}
	const prefix = "Local time at this point: "
	i := strings.Index(prompt, prefix)
	if i < 0 {
		t.Fatalf("time prompt missing point-in-time label: %q", prompt)
	}
	stamp := strings.Fields(prompt[i+len(prefix):])[0]
	ts, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatalf("prompt timestamp %q: %v", stamp, err)
	}
	if _, off := ts.Zone(); off != func() int { _, o := time.Now().In(loc).Zone(); return o }() {
		t.Fatalf("prompt offset does not match Europe/Berlin now: %v", ts)
	}
	if d := time.Since(ts); d < -time.Minute || d > time.Minute {
		t.Fatalf("prompt timestamp %v too far from now", ts)
	}
	// Counter-case: no configured timezone keeps the server local default.
	plain := &Agent{}
	if plain.Cfg.reportLocation() != time.Local {
		t.Fatalf("default location: %v", plain.Cfg.reportLocation())
	}
	// exec gets TZ explicitly when configured, and no TZ is added otherwise.
	oldTZ, hadTZ := os.LookupEnv("TZ")
	if err := os.Unsetenv("TZ"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if hadTZ {
			os.Setenv("TZ", oldTZ)
		} else {
			os.Unsetenv("TZ")
		}
	})
	run := func(agent *Agent, cmd string) string {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout_seconds": 10})
		return agent.runExecWithCredentials(context.Background(), string(args))
	}
	if out := run(a, `printf '%s' "${TZ-unset}"`); !strings.Contains(out, "Europe/Berlin") {
		t.Fatalf("exec TZ not injected: %q", out)
	}
	if out := run(plain, `printf '%s' "${TZ-unset}"`); !strings.Contains(out, "unset") {
		t.Fatalf("exec TZ injected without setting: %q", out)
	}
	// Background job status reports the finish time in the configured zone.
	store := &execJobStore{jobs: map[string]*execJob{}, agent: a}
	job := &execJob{
		ID:       "job-1",
		Command:  "true",
		Started:  time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC),
		finished: time.Date(2026, 7, 1, 8, 38, 0, 0, time.UTC),
		store:    store,
	}
	if out := formatJobStatus(job, false); !strings.Contains(out, "finished=2026-07-01T10:38:00+02:00") {
		t.Fatalf("job finish time not localized: %q", out)
	}
}
