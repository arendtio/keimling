package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRealtimeSeedKeepsChatText(t *testing.T) {
	user, _ := json.Marshal(map[string]any{"role": "user", "content": "hello"})
	asst, _ := json.Marshal(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "hi there"}}})
	call, _ := json.Marshal(map[string]any{"type": "function_call", "name": "read_file", "call_id": "c", "arguments": `{"path":"a.go"}`})
	out, _ := json.Marshal(map[string]any{"type": "function_call_output", "call_id": "c", "output": "package main"})
	budget, _ := json.Marshal(map[string]any{"role": "developer", "content": "<context_budget>\nlimit=1\n</context_budget>"})
	items := realtimeSeedFrom([]json.RawMessage{budget, user, asst, call, out})
	if len(items) != 4 {
		t.Fatalf("items: %#v", items)
	}
	if items[0]["role"] != "user" || items[0]["text"] != "hello" {
		t.Fatalf("user: %#v", items[0])
	}
	if items[1]["role"] != "assistant" || items[1]["text"] != "hi there" {
		t.Fatalf("assistant: %#v", items[1])
	}
	if items[2]["role"] != "assistant" || !strings.Contains(items[2]["text"], "read_file") {
		t.Fatalf("call: %#v", items[2])
	}
	if items[3]["role"] != "user" || !strings.Contains(items[3]["text"], "package main") {
		t.Fatalf("result: %#v", items[3])
	}
}

func TestRealtimeCallInAnotherThreadIgnoresTheRunningChat(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	running, runSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, otherSession, err := createParkedThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	seed := func(threadID, session, text string) {
		j, err := OpenJournal(session, false)
		if err != nil {
			t.Fatal(err)
		}
		a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: threadID}, Journal: j}
		if err := a.add(map[string]any{"role": "user", "content": text}); err != nil {
			t.Fatal(err)
		}
		_ = j.Close()
	}
	seed(running.ID, runSession, "running hello")
	seed(other.ID, otherSession, "other hello")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeModelConfig(t, cfgPath, fileConfig{ModelProviders: []modelProvider{{
		ID: "oa", Name: "OpenAI", BaseURL: "http://127.0.0.1:1/v1", APIKey: "k", Kind: "openai",
	}}})
	j, err := OpenJournal(runSession, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg: Config{
			ConfigPath: cfgPath, WorkspaceID: ws.ID, ThreadID: running.ID, SessionPath: runSession,
			Mode: "ask", RealtimeProviderID: "oa", RealtimeModel: "gpt-realtime-2.1",
			RealtimeVoice: "marin", HasModelProvider: true,
		},
		Journal: j,
		Client:  &Client{},
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.realtimeThread = other.ID
	srv.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/realtime/session", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("session while another chat runs: %d %s", rec.Code, rec.Body.String())
	}
	var setup struct {
		History []map[string]string `json:"history"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &setup); err != nil {
		t.Fatal(err)
	}
	sawOther, sawRunning := false, false
	for _, item := range setup.History {
		if item["text"] == "other hello" {
			sawOther = true
		}
		if item["text"] == "running hello" {
			sawRunning = true
		}
	}
	if !sawOther || sawRunning {
		t.Fatalf("call history other=%v running=%v", sawOther, sawRunning)
	}
	srv.mu.Lock()
	callThread := srv.realtimeThread
	srv.mu.Unlock()
	if callThread != other.ID {
		t.Fatalf("call belongs to %q, want %q", callThread, other.ID)
	}
	srv.endRealtimeCall()
}

func TestRealtimeHTTPErrorUsesTheMessage(t *testing.T) {
	err := realtimeHTTPError("realtime secret", []byte(`{"error":{"message":"Incorrect API key provided"}}`))
	if err == nil || err.Error() != "realtime secret: Incorrect API key provided" {
		t.Fatal(err)
	}
}

func TestParseRealtimeSecret(t *testing.T) {
	for _, body := range []string{
		`{"value":"ephemeral"}`,
		`{"secret":"ephemeral"}`,
		`{"client_secret":{"value":"ephemeral"}}`,
		`{"client_secret":{"secret":"ephemeral"}}`,
	} {
		got, err := parseRealtimeSecret([]byte(body))
		if err != nil || got != "ephemeral" {
			t.Fatalf("%s: %q %v", body, got, err)
		}
	}
}

func TestRealtimeCallUsesEphemeralSecretAndStaysIdle(t *testing.T) {
	var sawOffer, sawOperator bool
	var mintBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realtime/client_secrets":
			if r.Header.Get("Authorization") == "Bearer operator-key" {
				sawOperator = true
			}
			mintBody, _ = io.ReadAll(r.Body)
			_ = json.NewEncoder(w).Encode(map[string]string{"value": "ephemeral-token"})
		case "/realtime/calls":
			if r.Header.Get("Authorization") != "Bearer ephemeral-token" {
				t.Errorf("calls auth: %s", r.Header.Get("Authorization"))
			}
			if r.Header.Get("Content-Type") != "application/sdp" {
				t.Errorf("content-type: %s", r.Header.Get("Content-Type"))
			}
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), "v=0") {
				t.Errorf("offer: %q", b)
			}
			sawOffer = true
			_, _ = io.WriteString(w, "v=0\r\nanswer\r\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw, _ := json.Marshal(fileConfig{ModelProviders: []modelProvider{{
		ID: "oa", Name: "OpenAI", BaseURL: upstream.URL, APIKey: "operator-key", Kind: "openai",
	}}})
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(filepath.Join(dir, "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg: Config{
			ConfigPath:         cfgPath,
			Mode:               "ask",
			RealtimeProviderID: "oa", RealtimeModel: "gpt-realtime-2.1", RealtimeVoice: "marin",
			HasModelProvider: true,
		},
		Journal: j,
	}
	if err := a.add(map[string]any{"role": "user", "content": "hello"}); err != nil {
		t.Fatal(err)
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/realtime/session", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("session: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "operator-key") || strings.Contains(rec.Body.String(), "ephemeral-token") {
		t.Fatalf("secret leaked")
	}
	var setup struct {
		History            []map[string]string `json:"history"`
		Voice              string              `json:"voice"`
		TranscriptionModel string              `json:"transcription_model"`
		Instructions       string              `json:"instructions"`
		Tools              []map[string]any    `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &setup); err != nil {
		t.Fatal(err)
	}
	if setup.Voice != "marin" || setup.TranscriptionModel != realtimeTranscriptionModel {
		t.Fatalf("voice %q transcription %q", setup.Voice, setup.TranscriptionModel)
	}
	if !strings.Contains(setup.Instructions, "mcp__") {
		t.Fatal("instructions do not tell the call that mcp__ is a function")
	}
	if !strings.Contains(setup.Instructions, "screen or window") {
		t.Fatal("instructions do not tell the call that a shared picture is the screen")
	}
	if len(setup.History) == 0 || setup.History[len(setup.History)-1]["text"] != "hello" {
		t.Fatalf("history: %#v", setup.History)
	}
	sawExec := false
	for _, tool := range setup.Tools {
		if tool["name"] == "exec" {
			sawExec = true
		}
	}
	if !sawExec {
		t.Fatal("exec missing")
	}

	sdpReq := httptest.NewRequest(http.MethodPost, "/api/realtime/sdp", strings.NewReader(`{"sdp":"v=0\r\noffer"}`))
	sdpReq.Header.Set("Authorization", "Bearer tok")
	sdpRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(sdpRec, sdpReq)
	if sdpRec.Code != http.StatusOK {
		t.Fatalf("sdp: %d %s", sdpRec.Code, sdpRec.Body.String())
	}
	var sdpResp struct {
		SDP string `json:"sdp"`
	}
	if err := json.Unmarshal(sdpRec.Body.Bytes(), &sdpResp); err != nil {
		t.Fatal(err)
	}
	if sdpResp.SDP != "v=0\r\nanswer\r\n" {
		t.Fatalf("answer sdp: %q", sdpResp.SDP)
	}
	if !sawOperator || !sawOffer {
		t.Fatalf("operator=%v offer=%v", sawOperator, sawOffer)
	}
	if !strings.Contains(string(mintBody), realtimeTranscriptionModel) {
		t.Fatalf("mint body: %s", mintBody)
	}
	if !srv.realtimeCallOpen() || srv.shellBusy() {
		t.Fatalf("call=%v busy=%v", srv.realtimeCallOpen(), srv.shellBusy())
	}

	msg := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"text":"while we talk"}`))
	msg.Header.Set("Authorization", "Bearer tok")
	msgRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(msgRec, msg)
	if msgRec.Code != http.StatusAccepted || !strings.Contains(msgRec.Body.String(), `"realtime":true`) {
		t.Fatalf("message: %d %s", msgRec.Code, msgRec.Body.String())
	}
	if srv.shellBusy() {
		t.Fatal("text model started during the call")
	}

	line := httptest.NewRequest(http.MethodPost, "/api/realtime/line", strings.NewReader(`{"role":"assistant","text":"I heard you"}`))
	line.Header.Set("Authorization", "Bearer tok")
	lineRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(lineRec, line)
	if lineRec.Code != http.StatusOK {
		t.Fatalf("line: %d %s", lineRec.Code, lineRec.Body.String())
	}
	view := sessionMessages(a.History, 20)
	var sawUser, sawAssistant bool
	for _, m := range view {
		if m.Role == "user" && m.Text == "while we talk" {
			sawUser = true
		}
		if m.Role == "assistant" && m.Text == "I heard you" {
			sawAssistant = true
		}
	}
	if !sawUser || !sawAssistant {
		t.Fatalf("transcript: %#v", view)
	}

	tool := httptest.NewRequest(http.MethodPost, "/api/realtime/tool", strings.NewReader(`{"name":"replace_plan","call_id":"c1","arguments":{"reason":"","steps":[{"step":"look","status":"pending"}]}}`))
	tool.Header.Set("Authorization", "Bearer tok")
	toolRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(toolRec, tool)
	if toolRec.Code != http.StatusOK || !strings.Contains(toolRec.Body.String(), "plan replaced") {
		t.Fatalf("tool: %d %s", toolRec.Code, toolRec.Body.String())
	}
	if srv.shellBusy() {
		t.Fatal("tool started a text run")
	}
}

func TestRealtimeSafeToolKeepsMCPAndFillsArrayItems(t *testing.T) {
	tools := realtimeSafeTools([]map[string]any{
		{"type": "function", "name": "exec", "description": "run", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
		{"type": "function", "name": "bad name", "description": "no", "parameters": map[string]any{"type": "object"}},
		{
			"type": "function", "name": "mcp__Operations__list_projects", "description": "List projects (MCP)",
			"parameters": map[string]any{
				"type":    "object",
				"$schema": "http://json-schema.org/draft-07/schema#",
				"properties": map[string]any{
					"tags": map[string]any{"type": "array"},
					"note": map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}},
				},
			},
		},
	})
	if len(tools) != 2 {
		t.Fatalf("tools: %#v", tools)
	}
	if tools[0]["name"] != "mcp__Operations__list_projects" || tools[1]["name"] != "exec" {
		t.Fatalf("order: %#v", tools)
	}
	params, _ := tools[0]["parameters"].(map[string]any)
	if params["additionalProperties"] != false {
		t.Fatalf("additionalProperties: %#v", params["additionalProperties"])
	}
	props, _ := params["properties"].(map[string]any)
	tags, _ := props["tags"].(map[string]any)
	if _, ok := tags["items"]; !ok {
		t.Fatalf("tags: %#v", tags)
	}
	if _, ok := params["$schema"]; ok {
		t.Fatal("schema keyword kept")
	}
}

func TestRealtimeOpenRouterUsesWebSocket(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw, _ := json.Marshal(fileConfig{ModelProviders: []modelProvider{{
		ID: "or", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIKey: "k", Kind: "openrouter",
	}}})
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{ConfigPath: cfgPath, RealtimeProviderID: "or", RealtimeModel: "elevenlabs/realtime-v1-max", RealtimeVoice: "VoiceIdAbC"}}
	c, ep, err := a.realtimeClient()
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "https://openrouter.ai/api/v1" || ep.Kind != "openrouter" || ep.Model != "elevenlabs/realtime-v1-max" || ep.Voice != "VoiceIdAbC" || ep.Live {
		t.Fatalf("client=%#v endpoint=%#v", c, ep)
	}
	if got := realtimeTransport(ep); got != "websocket" {
		t.Fatalf("transport %q", got)
	}
	if mode, model := realtimeTranscriptionConfig(ep); mode != "builtin" || model != "" {
		t.Fatalf("transcription %q %q", mode, model)
	}
	openai := realtimeEndpoint{Model: "openai/gpt-realtime-2.1", Kind: "openrouter"}
	if mode, model := realtimeTranscriptionConfig(openai); mode != "model" || model != "gpt-transcribe" {
		t.Fatalf("openai transcription %q %q", mode, model)
	}
}

func TestRealtimeVoiceValidationKeepsOpenAIList(t *testing.T) {
	if _, err := normalizeRealtimeVoiceFor("custom", "openai"); err == nil {
		t.Fatal("custom voice accepted for OpenAI")
	}
	if got, err := normalizeRealtimeVoiceFor("Coral", "openai"); err != nil || got != "coral" {
		t.Fatalf("openai voice %q %v", got, err)
	}
	if got, err := normalizeRealtimeVoiceFor("VoiceIdAbC", "openrouter"); err != nil || got != "VoiceIdAbC" {
		t.Fatalf("openrouter voice %q %v", got, err)
	}
}

func TestRealtimeSessionOpenRouterUsesWebSocket(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw, _ := json.Marshal(fileConfig{ModelProviders: []modelProvider{{
		ID: "or", Name: "OpenRouter", BaseURL: "http://127.0.0.1:1/v1", APIKey: "k", Kind: "openrouter",
	}}})
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(filepath.Join(dir, "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Cfg: Config{ConfigPath: cfgPath, Mode: "ask", RealtimeProviderID: "or", RealtimeModel: "elevenlabs/realtime-v1-max", RealtimeVoice: "marin"}, Journal: j}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/realtime/session", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("session: %d %s", rec.Code, rec.Body.String())
	}
	var setup struct {
		Transport          string         `json:"transport"`
		Transcription      string         `json:"transcription"`
		TranscriptionModel string         `json:"transcription_model"`
		TurnDetection      map[string]any `json:"turn_detection"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &setup); err != nil {
		t.Fatal(err)
	}
	if setup.Transport != "websocket" || setup.Transcription != "builtin" || setup.TranscriptionModel != "" || setup.TurnDetection["type"] != "server_vad" {
		t.Fatalf("setup %#v", setup)
	}

	sdp := httptest.NewRequest(http.MethodPost, "/api/realtime/sdp", strings.NewReader(`{"sdp":"v=0"}`))
	sdp.Header.Set("Authorization", "Bearer tok")
	sdpRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(sdpRec, sdp)
	if sdpRec.Code != http.StatusConflict || !strings.Contains(sdpRec.Body.String(), "WebSocket") {
		t.Fatalf("sdp: %d %s", sdpRec.Code, sdpRec.Body.String())
	}
}

func TestRealtimeWakeDoesNotStartTheTextModel(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Cfg: Config{Mode: "ask", ThreadID: "t1"}, Journal: j}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.realtimeOn = true
	if !srv.startAgentRun("[Watch]\nping") {
		t.Fatal("wake was not accepted")
	}
	if srv.shellBusy() {
		t.Fatal("wake started a text run")
	}
	if len(a.History) != 2 {
		t.Fatalf("history: %d", len(a.History))
	}
	if !strings.Contains(string(a.History[0]), "Runtime context at this point:") {
		t.Fatalf("wake snapshot missing: %s", a.History[0])
	}
	if !strings.Contains(string(a.History[1]), `"role":"user"`) || !strings.Contains(string(a.History[1]), "ping") {
		t.Fatalf("wake message missing: %s", a.History[1])
	}
}

func TestRealtimeCallEndKeepsBackgroundToolRunning(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER: ok"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`))
	}))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		modelSrv.Close()
	}()
	dir := t.TempDir()
	j, err := OpenJournal(filepath.Join(dir, "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	c := NewClient("k")
	c.BaseURL = "http://127.0.0.1:1/v1"
	c.HTTP = modelSrv.Client()
	a := &Agent{
		Client:  c,
		Journal: j,
		Cfg:     Config{Mode: "yolo", Model: "chat-model", WorkspaceRoot: dir, ThreadID: "t"},
		runChat: &chatTarget{ProviderID: "active", Model: "chat-model", BaseURL: modelSrv.URL, APIKey: "k"},
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.realtimeOn = true
	callCtx, callCancel := context.WithCancel(context.Background())
	srv.realtimeCtx = callCtx
	srv.realtimeCancel = callCancel
	srv.mu.Unlock()
	body := `{"name":"delegate","call_id":"c9","arguments":{"task":"say ok","context":"","profile":"fast","image":"","source":"","tools":"all","model":"","modality":"","voice":"","audio":""}}`
	req := httptest.NewRequest(http.MethodPost, "/api/realtime/tool", strings.NewReader(body))
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.handleRealtimeTool(rec, req)
		close(done)
	}()
	<-started
	srv.endRealtimeCall()
	close(release)
	// Drain the closed-channel release used by the deferred closer too.
	<-done
	if rec.Code != http.StatusOK {
		t.Fatalf("tool status %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "context canceled") || !strings.Contains(rec.Body.String(), "ANSWER: ok") {
		t.Fatalf("tool result: %s", rec.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(dir, "s.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ANSWER: ok") || !strings.Contains(string(data), `"call_id":"c9"`) {
		t.Fatalf("journal: %s", data)
	}
}

func TestRealtimeStopCancelsBackgroundTool(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER: late"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`))
	}))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		modelSrv.Close()
	}()
	dir := t.TempDir()
	j, err := OpenJournal(filepath.Join(dir, "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	c := NewClient("k")
	c.BaseURL = "http://127.0.0.1:1/v1"
	c.HTTP = modelSrv.Client()
	a := &Agent{
		Client:  c,
		Journal: j,
		Cfg:     Config{Mode: "yolo", Model: "chat-model", WorkspaceRoot: dir, ThreadID: "t"},
		runChat: &chatTarget{ProviderID: "active", Model: "chat-model", BaseURL: modelSrv.URL, APIKey: "k"},
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.realtimeOn = true
	callCtx, callCancel := context.WithCancel(context.Background())
	srv.realtimeCtx = callCtx
	srv.realtimeCancel = callCancel
	srv.mu.Unlock()
	body := `{"name":"delegate","call_id":"c10","arguments":{"task":"say ok","context":"","profile":"fast","image":"","source":"","tools":"all","model":"","modality":"","voice":"","audio":""}}`
	req := httptest.NewRequest(http.MethodPost, "/api/realtime/tool", strings.NewReader(body))
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.handleRealtimeTool(rec, req)
		close(done)
	}()
	<-started
	stopRec := httptest.NewRecorder()
	stopReq := httptest.NewRequest(http.MethodPost, "/api/stop", nil)
	srv.handleStop(stopRec, stopReq)
	<-done
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop status %d %s", stopRec.Code, stopRec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "context canceled") {
		t.Fatalf("tool result after stop: %s", rec.Body.String())
	}
}
