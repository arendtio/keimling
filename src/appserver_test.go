package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAppServerHealthRequiresSecret(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "s3cret"}).Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated health: got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated health: got %d body %q", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["call"] != false {
		t.Fatalf("body: %#v", body)
	}
}

func TestHealthReportsOpenCall(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	srv.mu.Lock()
	srv.realtimeOn = true
	srv.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["call"] != true {
		t.Fatalf("body: %#v", body)
	}
}

func TestAppServerAcceptsHeaderSecret(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "tok"}).Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("X-Keimling-Access-Secret", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestAppServerIndexIsPublic(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "tok"}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(body), "Keimling") {
		t.Fatalf("unexpected body: %q", body)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type: %q", ct)
	}
}

func TestAppServerRejectsWrongSecret(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "right"}).Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestAppServerSession(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Cfg: Config{Model: "m", Mode: "ask"}, Journal: j, History: nil}
	if err := a.add(map[string]any{"role": "user", "content": "hello"}); err != nil {
		t.Fatal(err)
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Lines []string `json:"lines"`
		Model string   `json:"model"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Model != "m" || len(body.Lines) != 1 || !strings.Contains(body.Lines[0], "hello") {
		t.Fatalf("%#v", body)
	}
}

func TestAppServerEventsSSE(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.Handler().ServeHTTP(rec, req)
		close(done)
	}()
	// Generous deadlines: the SSE handler and hub broadcast run in goroutines; slow
	// I/O and parallel go test load can delay scheduling. They only bound a hang.
	const sseWait = 60 * time.Second
	deadline := time.Now().Add(sseWait)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.Body.String(), "event: ready") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(rec.Body.String(), "event: ready") {
		cancel()
		<-done
		t.Fatalf("body %q", rec.Body.String())
	}
	srv.hub.Broadcast("line", map[string]string{"text": "ping-line"})
	deadline = time.Now().Add(sseWait)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.Body.String(), "ping-line") {
			cancel()
			<-done
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	t.Fatalf("missing broadcast in %q", rec.Body.String())
}

func TestSessionTranscript(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"role": "user", "content": "hi"})
	lines := sessionTranscript([]json.RawMessage{raw}, 10)
	if len(lines) != 1 || lines[0] != "› hi" {
		t.Fatalf("%#v", lines)
	}
}

func TestAppServerTranscribeRequiresAudio(t *testing.T) {
	a := &Agent{Cfg: Config{VoiceModel: "gpt-transcribe"}, Client: &Client{APIKey: "k"}}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected client error, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestAppServerSettingsCarryTheSearchModel(t *testing.T) {
	a := &Agent{Cfg: Config{}, Client: &Client{APIKey: "k"}}
	h := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a}).Handler()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"search_kind":"openai","search_api_key":"k","search_model":"gpt-5-mini"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["search_kind"] != "openai" || body["search_model"] != "gpt-5-mini" || body["search_api_key_set"] != true {
		t.Fatalf("search settings %#v", body)
	}
	if body["search_model_default"] != openAISearchModel {
		t.Fatalf("search default %#v", body["search_model_default"])
	}
}

func TestAppServerVoiceFlag(t *testing.T) {
	a := &Agent{Client: &Client{APIKey: "k"}}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["voice"] != false {
		t.Fatalf("voice without a chosen provider: %#v", body)
	}
	// The client compares this after a lost event stream to notice a replaced
	// backend and reload instead of staying on a dead page.
	if started, _ := body["started_at"].(string); started == "" {
		t.Fatalf("health has no started_at: %#v", body)
	}
}

func TestAppServerServesAnsiJS(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "tok"}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/ansi.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "ansiToHtml") {
		t.Fatal("missing ansiToHtml")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("asset cache: %q", cc)
	}
}

func TestAppServerServesHighlightJS(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "tok"}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/highlight.min.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "hljs") && !strings.Contains(rec.Body.String(), "highlight") {
		t.Fatal("missing highlight.js payload")
	}
}

func TestAppServerNewChatAndSettings(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "s.jsonl")
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg:     Config{Model: "m1", Mode: "auto", Reasoning: "high", Web: true, MaxSteps: 50, ContextLimit: 64000, SessionPath: session, VoiceModel: "gpt-transcribe"},
		Journal: j,
	}
	if err := a.add(map[string]any{"role": "user", "content": "old"}); err != nil {
		t.Fatal(err)
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	h := srv.Handler()

	a.Client = &Client{BaseURL: "https://api.openai.com/v1"}
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"base_url":"http://127.0.0.1:8080/v1","mode":"ask","model":"m2","reasoning":"low","web":false,"max_steps":12,"output_filter":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	if a.Cfg.Mode != "ask" || a.Cfg.Model != "m2" || a.Cfg.Reasoning != "low" || a.Cfg.Web || a.Cfg.MaxSteps != 12 || !a.Cfg.OutputFilter {
		t.Fatalf("cfg %#v", a.Cfg)
	}
	if a.Cfg.BaseURL != "http://127.0.0.1:8080/v1" || a.Client.BaseURL != "http://127.0.0.1:8080/v1" {
		t.Fatalf("base url cfg=%q client=%q", a.Cfg.BaseURL, a.Client.BaseURL)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/newchat", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("newchat: %d %s", rec.Code, rec.Body.String())
	}
	if len(a.History) != 0 {
		t.Fatalf("history not cleared: %d", len(a.History))
	}
}

func TestAppServerSettingsAPIKeysPersist(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	session := filepath.Join(dir, "s.jsonl")
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg: Config{
			Model: "m1", Mode: "auto", Reasoning: "high", Web: true, MaxSteps: 50, ContextLimit: 64000,
			SessionPath: session, VoiceModel: "gpt-transcribe", BaseURL: "https://api.openai.com/v1",
			ConfigPath: cfgPath,
		},
		Client:  &Client{BaseURL: "https://api.openai.com/v1"},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	h := srv.Handler()

	body := `{"base_url":"https://openrouter.ai/api/v1","model":"or-model","mode":"ask","reasoning":"medium","web":true,"api_key":"sk-or-test","openai_api_key":"sk-openai-test"}`
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-or-test") || strings.Contains(rec.Body.String(), "sk-openai-test") {
		t.Fatalf("response leaked secrets: %s", rec.Body.String())
	}
	var snap map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap["api_key_set"] != true || snap["openai_api_key_set"] != true {
		t.Fatalf("key flags: %#v", snap)
	}
	if a.Client.APIKey != "sk-or-test" || a.Cfg.Key != "sk-or-test" {
		t.Fatalf("provider key not applied: client=%q cfg=%q", a.Client.APIKey, a.Cfg.Key)
	}
	if a.Cfg.ExternalClient == nil || a.Cfg.ExternalClient.APIKey != "sk-openai-test" {
		t.Fatalf("openai key not applied: %#v", a.Cfg.ExternalClient)
	}

	fc, err := readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if fc.API.Key != "sk-or-test" || fc.OpenAI.Key != "sk-openai-test" {
		t.Fatalf("config keys: api=%q openai=%q", fc.API.Key, fc.OpenAI.Key)
	}
	if fc.API.BaseURL != "https://openrouter.ai/api/v1" || fc.API.Model != "or-model" {
		t.Fatalf("config api: %#v", fc.API)
	}

	// Context limit / max steps must survive restart via config.json.
	req = httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"model":"or-model","mode":"ask","reasoning":"medium","context_limit":64000,"max_steps":42}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings context: %d %s", rec.Code, rec.Body.String())
	}
	if a.Cfg.ContextLimit != 64000 || a.Cfg.MaxSteps != 42 {
		t.Fatalf("in-memory limit/steps: %d %d", a.Cfg.ContextLimit, a.Cfg.MaxSteps)
	}
	fc, err = readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if fc.ContextLimit != 64000 || fc.MaxSteps != 42 {
		t.Fatalf("persisted limit/steps: %#v", fc)
	}

	st, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0077 != 0 {
		t.Fatalf("config perms too open: %o", st.Mode().Perm())
	}

	// Omit keys → leave unchanged.
	req = httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"model":"or-model-2","mode":"ask","reasoning":"low"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings2: %d %s", rec.Code, rec.Body.String())
	}
	if a.Client.APIKey != "sk-or-test" || a.Cfg.ExternalClient.APIKey != "sk-openai-test" {
		t.Fatal("keys changed when omitted")
	}
}

func TestAcceptAgentTextSteersWhenBusy(t *testing.T) {
	a := &Agent{Control: newTaskControl(func() {})}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()

	queued, err := srv.acceptAgentText("please pivot", "user", "message", "")
	if err != nil || !queued {
		t.Fatalf("steer: queued=%v err=%v", queued, err)
	}
	select {
	case ev := <-a.Control.events:
		if ev.kind != "steer" || ev.text != "please pivot" {
			t.Fatalf("event %#v", ev)
		}
	default:
		t.Fatal("expected steer event")
	}
}

// An agent instance's chat is the fixed "main" thread, which is not a workspace
// thread. Sending there must not be rejected as an unknown thread.
func TestAgentInstanceAcceptsMessageOnItsMainThread(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Pair", "Talk.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Entertainer 4")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Cfg:     Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: "main", HasModelProvider: true},
		Control: newTaskControl(func() {}),
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"text":"hello","thread_id":"main"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send to agent instance: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case ev := <-a.Control.events:
		if ev.text != "hello" {
			t.Fatalf("event %#v", ev)
		}
	default:
		t.Fatal("expected the message in the run")
	}
}

func TestAcceptAgentTextSteersARunningForkedChat(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	running, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := createParkedThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	shell := &Agent{
		Cfg:     Config{WorkspaceID: ws.ID, ThreadID: running.ID, SessionPath: session},
		Control: newTaskControl(func() {}),
	}
	fork := &Agent{Control: newTaskControl(func() {})}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: shell})
	srv.mu.Lock()
	srv.runs[other.ID] = &Run{Agent: fork, Cancel: func() {}}
	srv.mu.Unlock()

	queued, err := srv.acceptAgentText("please pivot", "user", "message", other.ID)
	if err != nil || !queued {
		t.Fatalf("steer forked chat: queued=%v err=%v", queued, err)
	}
	select {
	case ev := <-fork.Control.events:
		if ev.kind != "steer" || ev.text != "please pivot" {
			t.Fatalf("event %#v", ev)
		}
	default:
		t.Fatal("expected steer event on the forked chat")
	}
	select {
	case ev := <-shell.Control.events:
		t.Fatalf("message went to the shell chat: %#v", ev)
	default:
	}
}

func TestAppServerStopRequiresSecret(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: &Agent{ApprovalCh: make(chan bool, 1)}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/stop", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated stop: got %d", rec.Code)
	}
}

func TestAppServerStopRejectsGet(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: &Agent{ApprovalCh: make(chan bool, 1)}})
	req := httptest.NewRequest(http.MethodGet, "/api/stop", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET stop: got %d", rec.Code)
	}
}

func TestAppServerStopWhenIdle(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: &Agent{ApprovalCh: make(chan bool, 1)}})
	req := httptest.NewRequest(http.MethodPost, "/api/stop", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("idle stop: got %d body %q", rec.Code, rec.Body.String())
	}
}

func TestAppServerStopCancelsRunningTask(t *testing.T) {
	a := &Agent{ApprovalCh: make(chan bool, 1)}
	a.ApprovalCh <- true // decision queued before stopping must be drained
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	ctx, cancel := context.WithCancel(context.Background())
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.testSetRunLocked(cancel)
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/stop", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop: got %d body %q", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["stopped"] != true {
		t.Fatalf("body: %#v", body)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not cancel the run context")
	}
	if n := len(a.ApprovalCh); n != 0 {
		t.Fatalf("stale approval decision not drained: %d", n)
	}
	srv.mu.Lock()
	stopping := srv.testStoppingLocked()
	srv.mu.Unlock()
	if !stopping {
		t.Fatal("stopRequested not set")
	}
}

func TestAppServerApproveRejectedAfterStop(t *testing.T) {
	a := &Agent{ApprovalCh: make(chan bool, 1)}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.testSetRunLocked(func() {})
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/stop", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop: got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"allow":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("approve after stop: got %d body %q", rec.Code, rec.Body.String())
	}
	if n := len(a.ApprovalCh); n != 0 {
		t.Fatalf("decision queued after stop: %d", n)
	}
}

func TestBusyWorkspaceStartsTheViewedThread(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	running, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := createParkedThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg: Config{
			Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: running.ID, SessionPath: session,
			HasModelProvider: true,
		},
		Journal: j,
		Client:  &Client{APIKey: "test", BaseURL: "http://127.0.0.1:1", HTTP: &http.Client{Timeout: 50 * time.Millisecond}, Parallel: -1},
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	otherDone := make(chan string, 1)
	srv.testRunFinished = func(threadID string) { otherDone <- threadID }
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"text":"hold this","thread_id":"`+other.ID+`"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || strings.Contains(rec.Body.String(), `"queued":true`) {
		t.Fatalf("start the other thread: %d %s", rec.Code, rec.Body.String())
	}
	otherPath := threadSessionPath(ws.ID, other.ID)
	// Deadlines only bound a hang: generous for slow I/O and parallel go test load.
	// The other thread's run fails on a refused local port and writes its journal
	// before finishing; neither a fixed sleep nor a tight upper bound is assumed.
	const otherRunWait = 90 * time.Second
	deadline := time.Now().Add(otherRunWait)
	for {
		ev, err := originalEvents(otherPath)
		if err == nil && len(ev) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("other thread did not start: %v %v", ev, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if events, err := originalEvents(session); err != nil || len(events) != 0 {
		t.Fatalf("running journal should stay empty: %v %v", events, err)
	}
	// Wait for the other thread's run goroutine to finish completely (run map
	// cleared, journal closed, wake settled) instead of polling busy with a tight
	// deadline, and so the goroutine cannot write into the next test's home.
	select {
	case <-otherDone:
	case <-time.After(otherRunWait):
		t.Fatal("other thread still running")
	}
	if srv.threadBusy(other.ID) {
		t.Fatal("other thread still running")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/session?thread="+other.ID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("session: %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["thread_id"] != other.ID || body["running_thread"] != running.ID || body["background_busy"] != true || body["busy"] != false {
		t.Fatalf("session view: %#v", body)
	}
	if ids, ok := body["running_threads"].([]any); !ok || len(ids) != 1 || ids[0] != running.ID {
		t.Fatalf("running threads: %#v", body["running_threads"])
	}
	if !strings.Contains(rec.Body.String(), "hold this") {
		t.Fatalf("queued text missing: %s", rec.Body.String())
	}
	if a.Cfg.ThreadID != running.ID {
		t.Fatalf("run journal moved: %s", a.Cfg.ThreadID)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"mode":"auto"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || a.Cfg.Mode != "auto" {
		t.Fatalf("settings while busy: %d %s mode=%s", rec.Code, rec.Body.String(), a.Cfg.Mode)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/threads", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || a.Cfg.ThreadID != running.ID {
		t.Fatalf("new thread while busy: %d %s journal=%s", rec.Code, rec.Body.String(), a.Cfg.ThreadID)
	}
}

func TestMessageToWorkspaceAgentDoesNotStartRun(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Pair", "Talk.")
	if err != nil {
		t.Fatal(err)
	}
	ada, err := createAgentInstance(recipe, ws.ID, "Entertainer 4")
	if err != nil {
		t.Fatal(err)
	}
	th, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: th.ID, SessionPath: session},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"text":"@Entertainer 4 look at this"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), ada.ID) || !strings.Contains(rec.Body.String(), `"text":"look at this"`) || !strings.Contains(rec.Body.String(), `"thread_id":"`+th.ID+`"`) {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body.String())
	}
	if srv.isBusy() {
		t.Fatal("addressing an agent must not start the workspace run")
	}
	events, err := originalEvents(session)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0]), "Entertainer 4") || !strings.Contains(string(events[0]), "look at this") || strings.Contains(string(events[0]), "@Entertainer") {
		t.Fatalf("thread record: %v %v", events, err)
	}
	queued, err := dequeueAgentMessages(ada.ID)
	if err != nil || len(queued) != 0 {
		t.Fatalf("record must not also enqueue: %+v %v", queued, err)
	}
	bare := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"text":"@Entertainer 4"}`))
	bare.Header.Set("Authorization", "Bearer tok")
	bareRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bareRec, bare)
	if bareRec.Code != http.StatusBadRequest {
		t.Fatalf("name without a message: %d %s", bareRec.Code, bareRec.Body.String())
	}
}

func TestMentionOnAgentPlaceholderUsesWorkspaceThread(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Pair", "Talk.")
	if err != nil {
		t.Fatal(err)
	}
	ada, err := createAgentInstance(recipe, ws.ID, "Entertainer 4")
	if err != nil {
		t.Fatal(err)
	}
	th, realSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	mainSession := threadSessionPath(ws.ID, "main")
	j, err := OpenJournal(mainSession, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: "main", SessionPath: mainSession},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"text":"@Entertainer 4 hello from the thread","thread_id":"`+th.ID+`"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"thread_id":"`+th.ID+`"`) {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body.String())
	}
	if a.Cfg.ThreadID != "main" {
		t.Fatalf("shell agent moved to %s", a.Cfg.ThreadID)
	}
	events, err := originalEvents(realSession)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0]), "hello from the thread") {
		t.Fatalf("real thread: %v %v", events, err)
	}
	queued, err := dequeueAgentMessages(ada.ID)
	if err != nil || len(queued) != 0 {
		t.Fatalf("record must not enqueue: %+v %v", queued, err)
	}
}

func TestUnauthenticatedPageIsLoginOnly(t *testing.T) {
	h := newAppServer(appServerOpts{AccessSecret: "tok"}).Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("login: %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="login-secret"`) {
		t.Fatal("login field missing")
	}
	for _, forbidden := range []string{`id="pane-secrets"`, `id="cred-edit-secret"`, `id="app"`, `settings-tabs`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("unauthorized / contains %s", forbidden)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ui without secret: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `id="pane-secrets"`) {
		t.Fatal("unauthorized /ui returned the app")
	}

	req := httptest.NewRequest(http.MethodGet, "/ui", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ui: %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `id="pane-secrets"`) || !strings.Contains(rec.Body.String(), `id="app"`) {
		t.Fatal("authorized /ui missing the app")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache: %q", rec.Header().Get("Cache-Control"))
	}
}

func TestPeerDeliveryWakesTheNamedChatOnce(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, otherSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: th.ID, SessionPath: session},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	var woken []string
	srv.startPeerRun = func(text, wsID, threadID string, item AgentQueueItem) bool {
		woken = append(woken, wsID+"/"+threadID+": "+text)
		return true
	}
	deliver := func(threadID, text string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]string{
			"workspace_id": ws.ID,
			"thread_id":    threadID,
			"from_name":    "Ada",
			"from_id":      "agent-ada",
			"text":         text,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/threads/deliver", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// An idle attached thread runs once, with the text parsePeerUserText reads.
	if rec := deliver(th.ID, "ping"); rec.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body.String())
	}
	if len(woken) != 1 || woken[0] != ws.ID+"/"+th.ID+": [From Ada] ping" {
		t.Fatalf("idle wake: %q", woken)
	}
	if name, body, ok := parsePeerUserText("[From Ada] ping"); !ok || name != "Ada" || body != "ping" {
		t.Fatalf("wake text is not a peer message: %q %q %v", name, body, ok)
	}

	// A retry of the same text and a further peer message stay quiet: the peer
	// chain is one step long.
	if rec := deliver(th.ID, "ping"); rec.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	if rec := deliver(th.ID, "again"); rec.Code != http.StatusOK {
		t.Fatalf("second peer message: %d %s", rec.Code, rec.Body.String())
	}
	if len(woken) != 1 {
		t.Fatalf("peer chain woke twice: %q", woken)
	}

	// After the human writes, a peer message wakes the thread again.
	srv.noteUserTurn(th.ID)
	if rec := deliver(th.ID, "third"); rec.Code != http.StatusOK {
		t.Fatalf("after a user turn: %d %s", rec.Code, rec.Body.String())
	}
	if len(woken) != 2 {
		t.Fatalf("user turn did not rearm the wake: %q", woken)
	}

	// A busy agent stores the message and starts no second run.
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()
	srv.noteUserTurn(th.ID)
	if rec := deliver(th.ID, "while busy"); rec.Code != http.StatusOK {
		t.Fatalf("busy deliver: %d %s", rec.Code, rec.Body.String())
	}
	if len(woken) != 2 {
		t.Fatalf("busy thread started a run: %q", woken)
	}
	srv.mu.Lock()
	srv.testClearRunLocked()
	srv.mu.Unlock()

	// Another thread is woken too; delivering does not move the shell agent.
	if rec := deliver(other.ID, "elsewhere"); rec.Code != http.StatusOK {
		t.Fatalf("other thread: %d %s", rec.Code, rec.Body.String())
	}
	if len(woken) != 3 || !strings.Contains(woken[2], "/"+other.ID+": ") {
		t.Fatalf("other thread was not woken: %q", woken)
	}
	if a.Cfg.ThreadID != th.ID {
		t.Fatalf("worker left the attached thread for %s", a.Cfg.ThreadID)
	}
	events, err := originalEvents(session)
	if err != nil || len(events) != 5 {
		t.Fatalf("attached thread record: %d %v", len(events), err)
	}
	for _, ev := range events {
		if !strings.Contains(string(ev), `"keimling_peer"`) || !strings.Contains(string(ev), `"Ada"`) {
			t.Fatalf("stored peer item: %s", ev)
		}
	}
	foreign, err := originalEvents(otherSession)
	if err != nil || len(foreign) != 1 || !strings.Contains(string(foreign[0]), "elsewhere") {
		t.Fatalf("foreign thread record: %v %v", foreign, err)
	}
}

// branchSourceLine returns the journal line of the last user message that
// contains want, so a fork test does not depend on numbering.
func branchSourceLine(t *testing.T, path, want string) int {
	t.Helper()
	rows, err := readJournalRows(path)
	if err != nil {
		t.Fatal(err)
	}
	line := 0
	for _, row := range rows {
		if strings.Contains(string(row.Item), want) {
			line = row.Line
		}
	}
	if line == 0 {
		t.Fatalf("missing journal line for %q", want)
	}
	return line
}

func TestBranchForceStopsTheRunningAgentInstanceRun(t *testing.T) {
	withTempAgentHomes(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	j, err := OpenJournal(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Journal: j,
		History: j.History,
		Cfg:     Config{Mode: "ask", SessionPath: path, AgentInstanceID: "agent-force-fork"},
	}
	if err := a.addBranchableUser("FIRST-MSG"); err != nil {
		t.Fatal(err)
	}
	source := branchSourceLine(t, path, "FIRST-MSG")
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	forkedDone := make(chan struct{}, 1)
	srv.testRunFinished = func(string) { forkedDone <- struct{}{} }
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.testSetRunLocked(cancel)
	srv.mu.Unlock()

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/branch", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// Without force a running agent keeps the conflict.
	rec := post(`{"line":` + strconv.Itoa(source) + `,"text":"SECOND-MSG"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("fork while busy without force: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-ctx.Done():
		t.Fatal("a rejected fork stopped the run")
	default:
	}

	// The stopped run ends; record that the fork asked for the stop first.
	// Poll for the handler's Stopping flag instead of reading it once after a
	// fixed 50 ms sleep: under slow I/O or parallel go test load the handler can
	// start much later. runWait only bounds a hang, it is not a timing assumption.
	const runWait = 90 * time.Second
	stopSeen := make(chan bool, 1)
	go func() {
		deadline := time.Now().Add(runWait)
		for {
			srv.mu.Lock()
			stopping := srv.testStoppingLocked()
			if stopping {
				srv.testClearRunLocked()
			}
			srv.mu.Unlock()
			if stopping {
				stopSeen <- true
				return
			}
			if time.Now().After(deadline) {
				stopSeen <- false
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	rec = post(`{"line":` + strconv.Itoa(source) + `,"text":"SECOND-MSG","force":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("forced fork: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case saw := <-stopSeen:
		if !saw {
			t.Fatal("forced fork did not ask the running agent to stop")
		}
	case <-time.After(runWait):
		t.Fatal("forced fork did not ask the running agent to stop")
	}
	select {
	case <-ctx.Done():
	case <-time.After(runWait):
		t.Fatal("forced fork did not cancel the run")
	}
	// Wait for the forked run goroutine to finish completely (journal close and
	// wake settle included) before the test returns and cleans its temp home.
	select {
	case <-forkedDone:
	case <-time.After(runWait):
		t.Fatal("forked run did not finish")
	}
	if srv.isBusy() {
		t.Fatal("forked run still busy after it finished")
	}
	srv.mu.Lock()
	held := srv.forkHold
	srv.mu.Unlock()
	if held {
		t.Fatal("the wake pump stayed held after the fork")
	}
}

func TestBranchForceNeedsAnAgentInstance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	j, err := OpenJournal(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Journal: j, History: j.History, Cfg: Config{SessionPath: path}}
	if err := a.addBranchableUser("FIRST-MSG"); err != nil {
		t.Fatal(err)
	}
	source := branchSourceLine(t, path, "FIRST-MSG")
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/branch", strings.NewReader(`{"line":`+strconv.Itoa(source)+`,"text":"NEXT","force":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("force on a workspace thread: %d %s", rec.Code, rec.Body.String())
	}
}

// The plant needs its own event type; the pre-existing stream dropped it.
func TestGrowthReachesEventStream(t *testing.T) {
	a := &Agent{Cfg: Config{Model: "m", ContextLimit: 1000}}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	ch := srv.hub.Subscribe(nil, 4)
	defer srv.hub.Unsubscribe(ch)
	a.presentContextGrowth()
	select {
	case ev := <-ch:
		if ev.Type != "growth" {
			t.Fatalf("event %q", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("no growth event")
	}
}

func TestWatchesEndpointListsTheViewedThreadWatches(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	list := []AgentWatch{
		{ID: "watch-1", Kind: "time", FireAt: time.Now().Add(time.Hour).UTC(), Message: "check the build"},
		{ID: "watch-2", Kind: "file", Path: "/tmp/x", Message: "watch the file"},
	}
	if err := writeWatches(threadWatchesPath(ws.ID, th.ID), list); err != nil {
		t.Fatal(err)
	}
	// The wake loop starts from the workspace at construction; set it afterwards
	// so this bare agent leaves no loop running in the test binary.
	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{WorkspaceID: ws.ID, ThreadID: th.ID}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/watches", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated watches: %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/watches", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("watches: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Watches []AgentWatch `json:"watches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Watches) != 2 || body.Watches[0].Message != "check the build" || body.Watches[1].Kind != "file" {
		t.Fatalf("watches: %#v", body.Watches)
	}
}

// A workspace shell's own chat runs on a forked agent too (runAgentFor). A
// message typed while that run is live must reach the running agent, not the
// idle shell runtime that holds no Control.
func TestAcceptAgentTextSteersTheShellChatsOwnRun(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shell := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: "main"}}
	fork := &Agent{Control: newTaskControl(func() {})}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: shell})
	srv.mu.Lock()
	srv.runs["main"] = &Run{Agent: fork, Cancel: func() {}}
	srv.mu.Unlock()

	queued, err := srv.acceptAgentText("please pivot", "user", "message", "main")
	if err != nil || !queued {
		t.Fatalf("steer own run: queued=%v err=%v", queued, err)
	}
	select {
	case ev := <-fork.Control.events:
		if ev.kind != "steer" || ev.text != "please pivot" {
			t.Fatalf("event %#v", ev)
		}
	default:
		t.Fatal("expected steer event on the shell chat's run")
	}
}
