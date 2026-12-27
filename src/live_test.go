package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLiveTestConfig(t *testing.T, path, upstreamURL string) {
	t.Helper()
	writeModelConfig(t, path, fileConfig{
		ModelProviders: []modelProvider{{
			ID: "oa", Name: "OpenAI", BaseURL: upstreamURL, APIKey: "operator-key", Kind: "openai",
		}},
	})
}

func newLiveTestAgent(t *testing.T, cfgPath string) *Agent {
	t.Helper()
	j, err := OpenJournal(filepath.Join(t.TempDir(), "call.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	a := &Agent{
		Cfg: Config{
			ConfigPath:         cfgPath,
			Mode:               "ask",
			RealtimeProviderID: "oa",
			RealtimeModel:      "gpt-live-1.2",
			RealtimeVoice:      "marin",
			HasModelProvider:   true,
		},
		Journal: j,
		Client:  NewClient("k"),
	}
	if err := a.add(map[string]any{"role": "user", "content": "hello before the call"}); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestGPTLiveModelDetectionAndURL(t *testing.T) {
	if !isLiveModel("gpt-live-1.2") || !isLiveModel("openai/gpt-live-1.2") || isLiveModel("gpt-realtime-2.1") || isLiveModel("openai/gpt-realtime-2.1") {
		t.Fatal("live model detection")
	}
	got, err := liveWebSocketURL("https://api.openai.com/v1")
	if err != nil || got != "wss://api.openai.com/v1/live/sessions" {
		t.Fatalf("url %q %v", got, err)
	}
	local, err := liveWebSocketURL("http://127.0.0.1:9/v1/")
	if err != nil || local != "ws://127.0.0.1:9/v1/live/sessions" {
		t.Fatalf("local %q %v", local, err)
	}
}

func TestGPTLiveSessionConfigUsesClientDelegation(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Cfg: Config{Mode: "ask"}, Journal: j}
	if err := a.add(map[string]any{"role": "user", "content": "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := a.add(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "hi there"}}}); err != nil {
		t.Fatal(err)
	}
	if err := a.add(map[string]any{"type": "function_call", "name": "read_file", "call_id": "c1", "arguments": "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := a.add(map[string]any{"type": "function_call_output", "call_id": "c1", "output": "hidden tool output"}); err != nil {
		t.Fatal(err)
	}
	ep := realtimeEndpoint{Model: "gpt-live-1.2", Voice: "marin", Live: true}
	cfg := a.liveSessionConfig(ep, false)
	if cfg["model"] != "gpt-live-1.2" {
		t.Fatalf("model %v", cfg["model"])
	}
	if d, _ := cfg["delegation"].(map[string]any); d["type"] != "client" {
		t.Fatalf("delegation %#v", cfg["delegation"])
	}
	if cfg["speech_eagerness"] != "medium" {
		t.Fatalf("speech_eagerness %v", cfg["speech_eagerness"])
	}
	audio, _ := cfg["audio"].(map[string]any)
	format, _ := audio["format"].(map[string]any)
	if format["type"] != "audio/pcm" || format["rate"] != 24000 {
		t.Fatalf("audio format %#v", audio)
	}
	if out, _ := audio["output"].(map[string]any); out["voice"] != "marin" {
		t.Fatalf("audio output %#v", audio)
	}
	input, _ := cfg["input"].([]map[string]any)
	if len(input) != 2 {
		t.Fatalf("input %#v", input)
	}
	if content := input[0]["content"].([]map[string]any); content[0]["text"] != "hello" {
		t.Fatalf("input user %#v", input[0])
	}
	if content := input[1]["content"].([]map[string]any); content[0]["text"] != "hi there" {
		t.Fatalf("input assistant %#v", input[1])
	}

	webRTC := a.liveSessionConfig(ep, true)
	rAudio, _ := webRTC["audio"].(map[string]any)
	if _, ok := rAudio["format"]; ok {
		t.Fatalf("WebRTC must negotiate audio format via SDP: %#v", rAudio)
	}
	if out, _ := rAudio["output"].(map[string]any); out["voice"] != "marin" {
		t.Fatalf("webrtc audio %#v", rAudio)
	}

	openRouter := a.liveSessionConfig(realtimeEndpoint{Model: "openai/gpt-live-1.2", Voice: "marin", Kind: "openrouter", Live: true}, false)
	if _, ok := openRouter["model"]; ok {
		t.Fatalf("OpenRouter selects the model in the query string: %#v", openRouter)
	}
}

func TestGPTLiveSessionUsesLiveAPI(t *testing.T) {
	var sawCreate bool
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/live/sessions":
			sawCreate = true
			if r.Header.Get("Authorization") != "Bearer operator-key" {
				t.Errorf("auth: %s", r.Header.Get("Authorization"))
			}
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("content-type: %s", r.Header.Get("Content-Type"))
			}
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &gotBody); err != nil {
				t.Errorf("body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session":   map[string]any{"id": "live_sess_1"},
				"transport": map[string]any{"type": "webrtc", "sdp": "v=0\r\nanswer\r\n"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeLiveTestConfig(t, cfgPath, upstream.URL+"/v1")
	a := newLiveTestAgent(t, cfgPath)
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	sessionReq := httptest.NewRequest(http.MethodPost, "/api/realtime/session", nil)
	sessionReq.Header.Set("Authorization", "Bearer tok")
	sessionRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(sessionRec, sessionReq)
	if sessionRec.Code != http.StatusOK {
		t.Fatalf("session: %d %s", sessionRec.Code, sessionRec.Body.String())
	}
	var setup struct {
		Live         bool             `json:"live"`
		Tools        []map[string]any `json:"tools"`
		LiveSession  map[string]any   `json:"live_session"`
		Instructions string           `json:"instructions"`
	}
	if err := json.Unmarshal(sessionRec.Body.Bytes(), &setup); err != nil {
		t.Fatal(err)
	}
	if !setup.Live {
		t.Fatal("setup did not mark live mode")
	}
	if len(setup.Tools) != 0 {
		t.Fatalf("live mode must not configure Realtime tools: %#v", setup.Tools)
	}
	if !strings.Contains(setup.Instructions, "delegate") {
		t.Fatalf("instructions: %q", setup.Instructions)
	}
	if setup.LiveSession["model"] != "gpt-live-1.2" {
		t.Fatalf("live session: %#v", setup.LiveSession)
	}
	audio, _ := setup.LiveSession["audio"].(map[string]any)
	format, _ := audio["format"].(map[string]any)
	if format["type"] != "audio/pcm" || format["rate"] != float64(24000) {
		t.Fatalf("live audio: %#v", audio)
	}
	delegation, _ := setup.LiveSession["delegation"].(map[string]any)
	if delegation["type"] != "client" {
		t.Fatalf("delegation: %#v", delegation)
	}

	sdpReq := httptest.NewRequest(http.MethodPost, "/api/realtime/sdp", strings.NewReader(`{"sdp":"v=0\r\noffer"}`))
	sdpReq.Header.Set("Authorization", "Bearer tok")
	sdpRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(sdpRec, sdpReq)
	if sdpRec.Code != http.StatusOK {
		t.Fatalf("sdp: %d %s", sdpRec.Code, sdpRec.Body.String())
	}
	var sdpResp struct {
		SDP       string `json:"sdp"`
		SessionID string `json:"session_id"`
		Live      bool   `json:"live"`
	}
	if err := json.Unmarshal(sdpRec.Body.Bytes(), &sdpResp); err != nil {
		t.Fatal(err)
	}
	if sdpResp.SDP != "v=0\r\nanswer\r\n" {
		t.Fatalf("answer sdp: %q", sdpResp.SDP)
	}
	if sdpResp.SessionID != "live_sess_1" || !sdpResp.Live {
		t.Fatalf("sdp response: %#v", sdpResp)
	}
	if !sawCreate {
		t.Fatal("POST /v1/live/sessions was not called")
	}
	if gotBody["transport"].(map[string]any)["type"] != "webrtc" || gotBody["transport"].(map[string]any)["sdp"] != "v=0\r\noffer" {
		t.Fatalf("transport: %#v", gotBody["transport"])
	}
	session := gotBody["session"].(map[string]any)
	if session["model"] != "gpt-live-1.2" || session["delegation"].(map[string]any)["type"] != "client" {
		t.Fatalf("session: %#v", session)
	}
	if _, ok := session["audio"].(map[string]any)["format"]; ok {
		t.Fatalf("WebRTC session must omit audio.format: %#v", session["audio"])
	}
	if !srv.realtimeCallOpen() || srv.shellBusy() {
		t.Fatalf("call=%v busy=%v", srv.realtimeCallOpen(), srv.shellBusy())
	}
	srv.endRealtimeCall()
}

func TestGPTLiveWebSocketUsesLiveEndpoint(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/live/sessions" || r.URL.RawQuery != "" {
			http.Error(w, "bad url", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Bearer operator-key" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		if err := acceptWebSocket(conn, r.Header.Get("Sec-WebSocket-Key")); err != nil {
			return
		}
		_, _, payload, err := readWSFrame(conn)
		if err != nil {
			return
		}
		var start struct {
			Type    string         `json:"type"`
			Session map[string]any `json:"session"`
		}
		if json.Unmarshal(payload, &start) != nil || start.Type != "session.start" {
			return
		}
		if start.Session["model"] != "gpt-live-1.2" {
			return
		}
		_ = writeWSFrame(conn, true, 0x1, []byte(`{"type":"session.started","session":{"id":"live_ws"}}`), false)
		// Stay open until the browser side goes away.
		_, _, _, _ = readWSFrame(conn)
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeLiveTestConfig(t, cfgPath, upstream.URL+"/v1")
	a := newLiveTestAgent(t, cfgPath)
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	app := httptest.NewServer(srv.Handler())
	defer app.Close()

	conn, err := dialRealtimeWebSocket(t.Context(), "ws"+strings.TrimPrefix(app.URL, "http")+"/api/realtime/ws", "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := writeWSFrame(conn, true, 0x1, []byte(`{"type":"session.start","event_id":"event_start","session":{"model":"gpt-live-1.2","delegation":{"type":"client"}}}`), true); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, payload, err := readWSFrame(conn)
	if err != nil || !strings.Contains(string(payload), `"session.started"`) {
		t.Fatalf("frame %q %v", payload, err)
	}
	if !srv.realtimeCallOpen() {
		t.Fatal("live websocket call was not marked open")
	}
	conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for srv.realtimeCallOpen() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if srv.realtimeCallOpen() {
		t.Fatal("live websocket call stayed open after disconnect")
	}
}

func TestLiveSpeakerAcceptsSessionOutputAudioDelta(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	app := httptest.NewServer(srv.Handler())
	defer app.Close()
	req, err := http.NewRequest(http.MethodGet, app.URL+"/api/realtime/speaker", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	hdr := make([]byte, 44)
	readFullWithin(t, resp.Body, hdr)
	pcm := []byte{0x34, 0x12, 0x78, 0x56}
	srv.teeRealtimeAudio([]byte(`{"type":"session.output_audio.delta","delta":"` + base64.StdEncoding.EncodeToString(pcm) + `"}`))
	got := make([]byte, len(pcm))
	readFullWithin(t, resp.Body, got)
	if string(got) != string(pcm) {
		t.Fatalf("pcm %v", got)
	}
}

func TestLiveAssistantAfterAndSpeechSummary(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "s.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Journal: j}
	if err := a.add(map[string]any{"role": "user", "content": "old"}); err != nil {
		t.Fatal(err)
	}
	before := liveHistoryLen(a)
	if err := a.add(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "intermediate"}}}); err != nil {
		t.Fatal(err)
	}
	if err := a.add(map[string]any{"type": "function_call", "name": "screen_frame", "call_id": "c2", "arguments": "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := a.add(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "final answer"}}}); err != nil {
		t.Fatal(err)
	}
	if got := liveAssistantAfter(a, before); got != "final answer" {
		t.Fatalf("assistant text %q", got)
	}
	long := strings.Repeat("Wort ", 800)
	got := liveSpeechSummary(long)
	if len([]rune(got)) > 1450 || !strings.HasSuffix(got, "…") {
		t.Fatalf("summary len=%d %q", len([]rune(got)), got[len(got)-20:])
	}
}

func TestLiveDelegateValidations(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeLiveTestConfig(t, cfgPath, "http://127.0.0.1:1/v1")
	a := newLiveTestAgent(t, cfgPath)
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/live/delegate", strings.NewReader(`{"delegation_id":"d1","text":"hi"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("no call: %d %s", rec.Code, rec.Body.String())
	}
	srv.mu.Lock()
	srv.realtimeOn = true
	srv.mu.Unlock()
	req = httptest.NewRequest(http.MethodPost, "/api/live/delegate", strings.NewReader(`{"delegation_id":"d1","text":"  "}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty text: %d %s", rec.Code, rec.Body.String())
	}
	srv.endRealtimeCall()
}

func TestRealtimeDebugSettingPersists(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{ConfigPath: cfgPath, WorkspaceID: "ws", ThreadID: "th"}}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	on := true
	if err := srv.applySettings(agentSettings{RealtimeDebug: &on}); err != nil {
		t.Fatal(err)
	}
	if got := srv.settingsSnapshot()["realtime_debug"]; got != true {
		t.Fatalf("snapshot realtime_debug %#v", got)
	}
	fc, err := readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fc.RealtimeDebug {
		t.Fatal("realtime_debug not saved")
	}
	off := false
	if err := srv.applySettings(agentSettings{RealtimeDebug: &off}); err != nil {
		t.Fatal(err)
	}
	if got := srv.settingsSnapshot()["realtime_debug"]; got != false {
		t.Fatalf("snapshot realtime_debug off %#v", got)
	}
	fc, err = readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if fc.RealtimeDebug {
		t.Fatal("realtime_debug stayed on")
	}
}

func TestLiveDelegateRunsRegularAgent(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var sawResponses bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/live/sessions":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session":   map[string]any{"id": "live_sess"},
				"transport": map[string]any{"type": "webrtc", "sdp": "v=0\r\nanswer\r\n"},
			})
		case "/v1/responses":
			sawResponses = true
			if r.Header.Get("Authorization") != "Bearer chat-key" {
				t.Errorf("chat auth: %s", r.Header.Get("Authorization"))
			}
			writeJSON(w, map[string]any{
				"id": "resp_1", "status": "completed",
				"output": []any{map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": "Backend checked the screen."}},
				}},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(dir, "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ContextLimit:          100000,
		Reasoning:             "medium",
		ActiveModelProviderID: "chat",
		ModelProviders: []modelProvider{
			{ID: "chat", Name: "Fake chat", BaseURL: upstream.URL + "/v1", APIKey: "chat-key", Kind: "openai", ActiveModelID: "m1", Models: []providerModel{{ID: "m1", Name: "Model One", SeesImages: true}}},
			{ID: "oa", Name: "OpenAI", BaseURL: upstream.URL + "/v1", APIKey: "operator-key", Kind: "openai"},
		},
	})
	j, err := OpenJournal(filepath.Join(dir, "call.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg: Config{
			ConfigPath: cfgPath, Mode: "ask", SessionPath: filepath.Join(dir, "call.jsonl"), MaxSteps: 5,
			ThreadID:           "livechat",
			RealtimeProviderID: "oa", RealtimeModel: "gpt-live-1.2", RealtimeVoice: "marin",
			HasModelProvider: true,
		},
		Journal: j,
		Client:  NewClient("k"),
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.realtimeOn = true
	srv.mu.Unlock()
	defer srv.endRealtimeCall()

	req := httptest.NewRequest(http.MethodPost, "/api/live/delegate", strings.NewReader(`{"delegation_id":"d1","text":"what is on my screen?","context":"should not appear in the chat"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delegate: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		DelegationID string `json:"delegation_id"`
		Output       string `json:"output"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.DelegationID != "d1" || out.Output != "Backend checked the screen." {
		t.Fatalf("response: %#v", out)
	}
	if !sawResponses {
		t.Fatal("backend agent did not call the chat model")
	}
	if got := liveAssistantAfter(a, 0); got != "Backend checked the screen." {
		t.Fatalf("journal assistant text %q", got)
	}

	sawPlainUser := false
	for _, raw := range liveHistoryItems(a) {
		var item struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Role != "user" {
			continue
		}
		text, _ := item.Content.(string)
		if strings.Contains(text, "[Recent live conversation context") || strings.Contains(text, "should not appear in the chat") {
			t.Fatalf("context leaked into user message: %q", text)
		}
		if text == "what is on my screen?" {
			sawPlainUser = true
		}
	}
	if !sawPlainUser {
		t.Fatalf("plain delegated user message missing from journal: %#v", liveHistoryItems(a))
	}
}
