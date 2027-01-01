package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type speechTestFrame struct {
	Type      string `json:"type"`
	Data      string `json:"data"`
	Index     int    `json:"index"`
	MediaType string `json:"media_type"`
	Message   string `json:"message"`
}

func decodeSpeechFrames(t *testing.T, body []byte) []speechTestFrame {
	t.Helper()
	var frames []speechTestFrame
	for _, line := range bytes.Split(bytes.TrimSpace(body), []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var frame speechTestFrame
		if err := json.Unmarshal(line, &frame); err != nil {
			t.Fatalf("speech frame %q: %v", line, err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func speechFrameAudio(t *testing.T, frames []speechTestFrame) []byte {
	t.Helper()
	var out []byte
	for _, frame := range frames {
		if frame.Type != "chunk" && frame.Type != "audio" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(frame.Data)
		if err != nil {
			t.Fatalf("speech frame data: %v", err)
		}
		out = append(out, b...)
	}
	return out
}

func TestSpeechEndpointUsesTextToSpeechPurpose(t *testing.T) {
	audioBytes := []byte("ID3fake-tts-mp3-bytes")
	var gotModel, gotInput, gotVoice, gotFormat string
	var gotSpeed *float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			t.Errorf("path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model          string   `json:"model"`
			Input          string   `json:"input"`
			Voice          string   `json:"voice"`
			ResponseFormat string   `json:"response_format"`
			Speed          *float64 `json:"speed"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("body: %v", err)
		}
		gotModel, gotInput, gotVoice, gotFormat = body.Model, body.Input, body.Voice, body.ResponseFormat
		gotSpeed = body.Speed
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(audioBytes)
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "speech-model",
			Models: []providerModel{{ID: "speech-model", Speaks: true, Voices: []string{"alloy", "coral"}, DefaultVoice: "coral"}},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1", SpeechSpeed: 1.1,
	}, Client: NewClient("k")}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"hello world"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech: %d %s", rec.Code, rec.Body.String())
	}
	if gotModel != "speech-model" || gotInput != "hello world" || gotVoice != "coral" || gotFormat != "mp3" {
		t.Fatalf("request = model %q input %q voice %q format %q", gotModel, gotInput, gotVoice, gotFormat)
	}
	if gotSpeed != nil {
		t.Fatalf("provider speed must stay off; the browser applies playbackRate: %v", *gotSpeed)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Fatalf("content-type %q", ct)
	}
	frames := decodeSpeechFrames(t, rec.Body.Bytes())
	if len(frames) != 2 || frames[0].Type != "chunk" || frames[1].Type != "done" {
		t.Fatalf("frames = %+v", frames)
	}
	if !bytes.Equal(speechFrameAudio(t, frames), audioBytes) {
		t.Fatalf("audio bytes differ")
	}
}

func TestSpeechVoiceResolution(t *testing.T) {
	cases := []struct {
		configured, modelDefault, model, want string
		voices                                []string
	}{
		{"", "coral", "openai/gpt-4o-mini-tts", "coral", []string{"alloy", "coral"}},
		{"alloy", "coral", "openai/gpt-4o-mini-tts", "alloy", []string{"alloy", "coral"}},
		{"", "", "openai/gpt-4o-mini-tts", "alloy", []string{"alloy", "coral"}},
		{"", "", "elevenlabs/eleven-v3", "george", nil},
		{"", "", "openai/gpt-4o-mini-tts", "alloy", nil},
	}
	for _, tc := range cases {
		if got := resolveSpeechVoice(tc.configured, tc.modelDefault, tc.voices, tc.model); got != tc.want {
			t.Fatalf("resolveSpeechVoice(%q,%q,%v,%q)=%q want %q", tc.configured, tc.modelDefault, tc.voices, tc.model, got, tc.want)
		}
	}
}

func TestSpeechEndpointRecordsSpendInChat(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3"))
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "speech-model",
			Models: []providerModel{{
				ID: "speech-model", Speaks: true,
				modelPriceFields: modelPriceFields{PromptPrice: "0.00008"},
			}},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1",
		ThreadID: "20261224-120000-000000001",
	}, Client: NewClient("k")}
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = cfgPath
	t.Cleanup(func() { spendConfigFile = prevSpend })
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"Hi"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech: %d %s", rec.Code, rec.Body.String())
	}
	input, output, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || input != 2 || output != 0 || math.Abs(usd-0.00016) > 1e-12 {
		t.Fatalf("chat spend = input %d output %d usd %v priced %v, want 2/0/0.00016/true", input, output, usd, priced)
	}
	for _, rec := range readSpendRecords(spendDir()) {
		if rec.ThreadID == a.Cfg.ThreadID && rec.Call == "speech" && rec.Model == "speech-model" {
			return
		}
	}
	t.Fatal("speech call was not recorded in the spend ledger")
}

func TestSpeechEndpointRewritesTextBeforeSynthesis(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var rewrittenInput, rewrittenInstructions, gotSpeechInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			var body struct {
				Instructions string `json:"instructions"`
				Input        []struct {
					Content string `json:"content"`
				} `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("rewrite body: %v", err)
			}
			rewrittenInstructions = body.Instructions
			if len(body.Input) > 0 {
				rewrittenInput = body.Input[0].Content
			}
			writeJSON(w, map[string]any{
				"status": "completed",
				"output": []map[string]any{{
					"type":    "message",
					"content": []map[string]any{{"type": "output_text", "text": "Workspace oder Worktree"}},
				}},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "cost": 0.02},
			})
		case "/v1/audio/speech":
			var body struct {
				Input string `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("speech body: %v", err)
			}
			gotSpeechInput = body.Input
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "chat-model",
			Models: []providerModel{
				{ID: "chat-model"},
				{ID: "speech-model", Speaks: true, modelPriceFields: modelPriceFields{PromptPrice: "0.0001"}},
			},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, Model: "chat-model", AuxiliaryModel: "chat-model",
		SpeechModel: "speech-model", SpeechProviderID: "p1", SpeechRewrite: true,
		ThreadID: "20261225-120000-000000001",
	}, Client: NewClient("k")}
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = cfgPath
	t.Cleanup(func() { spendConfigFile = prevSpend })
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"Workspace/Worktree"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech: %d %s", rec.Code, rec.Body.String())
	}
	if rewrittenInput != "Workspace/Worktree" {
		t.Fatalf("rewrite input = %q", rewrittenInput)
	}
	if !strings.Contains(rewrittenInstructions, "text-to-speech") || !strings.Contains(rewrittenInstructions, "Workspace/Worktree") {
		t.Fatalf("rewrite instructions missing speech rules: %q", rewrittenInstructions)
	}
	if gotSpeechInput != "Workspace oder Worktree" {
		t.Fatalf("speech input = %q, want rewritten script", gotSpeechInput)
	}
	input, output, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || input != 10+int64(len([]rune("Workspace oder Worktree"))) || output != 5 || math.Abs(usd-(0.02+0.0001*float64(len([]rune("Workspace oder Worktree"))))) > 1e-9 {
		t.Fatalf("chat spend = input %d output %d usd %v priced %v", input, output, usd, priced)
	}
	var rewrote, spoke bool
	for _, rec := range readSpendRecords(spendDir()) {
		if rec.ThreadID != a.Cfg.ThreadID {
			continue
		}
		if rec.Call == "speech_rewrite" && rec.Model == "chat-model" {
			rewrote = true
		}
		if rec.Call == "speech" && rec.Model == "speech-model" && rec.InputTokens == int64(len([]rune("Workspace oder Worktree"))) {
			spoke = true
		}
	}
	if !rewrote || !spoke {
		t.Fatalf("ledger calls rewrite=%v speech=%v", rewrote, spoke)
	}
}

func TestSpeechRewriteFailureIsReported(t *testing.T) {
	useModelRetry(t, modelRetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			http.Error(w, "rewrite unavailable", http.StatusBadGateway)
		case "/v1/audio/speech":
			t.Fatal("speech must not run after a failed rewrite")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "chat-model",
			Models: []providerModel{
				{ID: "chat-model"},
				{ID: "speech-model", Speaks: true},
			},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, Model: "chat-model", AuxiliaryModel: "chat-model",
		SpeechModel: "speech-model", SpeechProviderID: "p1", SpeechRewrite: true,
	}, Client: NewClient("k")}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"hello"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "speech rewrite") {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestSpeechEndpointOffWithoutPurpose(t *testing.T) {
	a := &Agent{Cfg: Config{}}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"hello"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "speech synthesis is off") {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestSpeechPurposeSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	a := &Agent{Cfg: Config{Model: "chat-model", Mode: "auto", ConfigPath: path}}
	s := &appServer{agent: a}
	model, provider, voice, speed := "speech-model", "p1", "sarah", 1.15
	if err := s.applySettings(agentSettings{SpeechModel: &model, SpeechProviderID: &provider, SpeechVoice: &voice, SpeechSpeed: &speed}); err != nil {
		t.Fatal(err)
	}
	fc, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if fc.SpeechModel != model || fc.SpeechProviderID != provider || fc.SpeechVoice != voice || fc.SpeechSpeed != speed ||
		a.Cfg.SpeechModel != model || a.Cfg.SpeechProviderID != provider || a.Cfg.SpeechVoice != voice || a.Cfg.SpeechSpeed != speed {
		t.Fatalf("saved config %+v agent %+v", fc, a.Cfg)
	}
	snap := s.settingsSnapshot()
	if snap["speech_model"] != model || snap["speech_provider_id"] != provider || snap["speech_voice"] != voice || snap["speech_speed"] != speed {
		t.Fatalf("snapshot speech %v/%v/%v/%v", snap["speech_model"], snap["speech_provider_id"], snap["speech_voice"], snap["speech_speed"])
	}
	low, high := 0.1, 4.5
	if err := s.applySettings(agentSettings{SpeechSpeed: &low}); err == nil {
		t.Fatal("speech speed below 0.25 accepted")
	}
	if err := s.applySettings(agentSettings{SpeechSpeed: &high}); err == nil {
		t.Fatal("speech speed above 4 accepted")
	}
	if a.Cfg.SpeechSpeed != speed {
		t.Fatalf("invalid speed changed value to %v", a.Cfg.SpeechSpeed)
	}
	zero := 0.0
	if err := s.applySettings(agentSettings{SpeechSpeed: &zero}); err != nil {
		t.Fatal(err)
	}
	if fc, err = readConfiguration(path); err != nil || fc.SpeechSpeed != 0 || a.Cfg.SpeechSpeed != 0 {
		t.Fatalf("speed reset %+v err %v agent=%v", fc, err, a.Cfg.SpeechSpeed)
	}
	speed = 1.05
	if err := s.applySettings(agentSettings{SpeechSpeed: &speed}); err != nil {
		t.Fatal(err)
	}
	rewrite := false
	if err := s.applySettings(agentSettings{SpeechRewrite: &rewrite}); err != nil {
		t.Fatal(err)
	}
	fc, err = readConfiguration(path)
	if err != nil || fc.SpeechRewrite == nil || *fc.SpeechRewrite || a.Cfg.SpeechRewrite || s.settingsSnapshot()["speech_rewrite"] != false {
		t.Fatalf("speech rewrite off %+v err %v agent=%v", fc, err, a.Cfg.SpeechRewrite)
	}
	rewrite = true
	if err := s.applySettings(agentSettings{SpeechRewrite: &rewrite}); err != nil {
		t.Fatal(err)
	}
	if fc, err = readConfiguration(path); err != nil || fc.SpeechRewrite == nil || !*fc.SpeechRewrite || !a.Cfg.SpeechRewrite {
		t.Fatalf("speech rewrite on %+v err %v", fc, err)
	}
	changed := "george"
	if err := s.applySettings(agentSettings{SpeechVoice: &changed}); err != nil {
		t.Fatal(err)
	}
	if fc, err = readConfiguration(path); err != nil || fc.SpeechVoice != changed || a.Cfg.SpeechVoice != changed {
		t.Fatalf("changed voice %+v err %v", fc, err)
	}
	empty := ""
	if err := s.applySettings(agentSettings{SpeechProviderID: &empty}); err != nil {
		t.Fatal(err)
	}
	fc, err = readConfiguration(path)
	if err != nil || fc.SpeechProviderID != "" || fc.SpeechModel != "" || fc.SpeechVoice != "" || fc.SpeechSpeed != 0 || a.Cfg.SpeechSpeed != 0 {
		t.Fatalf("cleared speech %+v err %v", fc, err)
	}
}

func TestSplitSpeechChunks(t *testing.T) {
	parts := splitSpeechSentences("See V4.1 at src/speech.go. Next one.")
	if len(parts) != 2 || parts[0] != "See V4.1 at src/speech.go." || parts[1] != "Next one." {
		t.Fatalf("sentences = %#v", parts)
	}
	text := "DeepSeek V4.1 Flash 1214:floor\n\nWorkspace/Worktree " + strings.Repeat("and more text ", 20) + "Final sentence here."
	chunks := splitSpeechChunks(text)
	if len(chunks) < 2 || chunks[0] != "DeepSeek V4.1 Flash 1214:floor" {
		t.Fatalf("chunks = %#v", chunks)
	}
	for _, chunk := range chunks {
		if len([]rune(chunk)) > speechMaxChunkChars {
			t.Fatalf("chunk too long (%d runes): %q", len([]rune(chunk)), chunk)
		}
	}
	joined := strings.Join(chunks, " ")
	if !strings.Contains(joined, "V4.1") || !strings.Contains(joined, "Final sentence here.") {
		t.Fatalf("chunks lost text: %q", joined)
	}
}

func TestSpeechEndpointStreamsSSE(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	chunk1 := []byte("ID3chunk-one")
	chunk2 := []byte("chunk-two")
	var got struct {
		Model          string   `json:"model"`
		Input          string   `json:"input"`
		Voice          string   `json:"voice"`
		ResponseFormat string   `json:"response_format"`
		StreamFormat   string   `json:"stream_format"`
		OutputDelivery string   `json:"output_delivery"`
		Speed          *float64 `json:"speed"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("speech body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprintf(w, "data: {\"type\":\"speech.audio.delta\",\"audio\":%q}\n\n", base64.StdEncoding.EncodeToString(chunk1))
		if flusher != nil {
			flusher.Flush()
		}
		fmt.Fprintf(w, "data: {\"type\":\"speech.audio.delta\",\"delta\":%q}\n\n", base64.StdEncoding.EncodeToString(chunk2))
		fmt.Fprint(w, "data: {\"type\":\"speech.audio.done\",\"media_type\":\"audio/mpeg\",\"usage\":{\"input_characters\":11,\"cost\":0.01}}\n\n")
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "speech-model",
			Models: []providerModel{{ID: "speech-model", Speaks: true, modelPriceFields: modelPriceFields{PromptPrice: "0.0001"}}},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1", SpeechSpeed: 1.2,
		ThreadID: "20261226-120000-000000001",
	}, Client: NewClient("k")}
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = cfgPath
	t.Cleanup(func() { spendConfigFile = prevSpend })
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"hello world","stream":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech: %d %s", rec.Code, rec.Body.String())
	}
	if got.StreamFormat != "sse" || got.OutputDelivery != "stream" || got.ResponseFormat != "mp3" || got.Input != "hello world" {
		t.Fatalf("stream request = %+v", got)
	}
	if got.Speed != nil {
		t.Fatalf("stream provider speed must stay off: %v", *got.Speed)
	}
	frames := decodeSpeechFrames(t, rec.Body.Bytes())
	if len(frames) != 3 || frames[0].Type != "audio" || frames[1].Type != "audio" || frames[2].Type != "done" {
		t.Fatalf("frames = %+v", frames)
	}
	if !bytes.Equal(speechFrameAudio(t, frames), append(append([]byte{}, chunk1...), chunk2...)) {
		t.Fatalf("stream audio differs")
	}
	input, output, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || input != 11 || output != 0 || math.Abs(usd-0.01) > 1e-12 {
		t.Fatalf("chat spend = input %d output %d usd %v priced %v", input, output, usd, priced)
	}
}

func TestSpeechEndpointRejectsNonStreamingProvider(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3"))
	}))
	defer srv.Close()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "speech-model",
			Models: []providerModel{{ID: "speech-model", Speaks: true}},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1",
	}, Client: NewClient("k")}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"hello","stream":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "event stream") {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestSpeechEndpointStreamErrorFrame(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"speech.audio.delta\",\"audio\":%q}\n\n", base64.StdEncoding.EncodeToString([]byte("ID3")))
		fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"message\":\"voice failed\"}}\n\n")
	}))
	defer srv.Close()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "speech-model",
			Models: []providerModel{{ID: "speech-model", Speaks: true}},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1",
	}, Client: NewClient("k")}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"hello","stream":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
	frames := decodeSpeechFrames(t, rec.Body.Bytes())
	if len(frames) != 2 || frames[0].Type != "audio" || frames[1].Type != "error" || !strings.Contains(frames[1].Message, "voice failed") {
		t.Fatalf("frames = %+v", frames)
	}
}

func TestSpeechEndpointFallbackSplitsTextOnServer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("speech body: %v", err)
		}
		inputs = append(inputs, body.Input)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("AUDIO:" + body.Input))
	}))
	defer srv.Close()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "speech-model",
			Models: []providerModel{{ID: "speech-model", Speaks: true}},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1",
	}, Client: NewClient("k")}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	text := strings.Repeat("Workspace/Worktree ", 20) + "Final sentence."
	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(fmt.Sprintf(`{"text":%q,"stream":false}`, text)))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech: %d %s", rec.Code, rec.Body.String())
	}
	wantChunks := splitSpeechChunks(text)
	frames := decodeSpeechFrames(t, rec.Body.Bytes())
	if len(wantChunks) < 2 || len(frames) != len(wantChunks)+1 || frames[len(frames)-1].Type != "done" {
		t.Fatalf("chunks=%d frames=%+v", len(wantChunks), frames)
	}
	if strings.Join(inputs, "|") != strings.Join(wantChunks, "|") {
		t.Fatalf("tts inputs = %#v want %#v", inputs, wantChunks)
	}
	for i, chunk := range wantChunks {
		if frames[i].Type != "chunk" || frames[i].Index != i || string(speechFrameAudio(t, []speechTestFrame{frames[i]})) != "AUDIO:"+chunk {
			t.Fatalf("chunk frame %d = %+v want input %q", i, frames[i], chunk)
		}
	}
}

func TestSpeechRewriteRunsOnceBeforeServerChunking(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rewrites := 0
	var inputs []string
	rewritten := strings.Repeat("Workspace oder Worktree. ", 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			rewrites++
			writeJSON(w, map[string]any{
				"status": "completed",
				"output": []map[string]any{{
					"type":    "message",
					"content": []map[string]any{{"type": "output_text", "text": rewritten}},
				}},
			})
		case "/v1/audio/speech":
			var body struct {
				Input string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			inputs = append(inputs, body.Input)
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "chat-model",
			Models: []providerModel{
				{ID: "chat-model"},
				{ID: "speech-model", Speaks: true},
			},
		}},
	})
	a := &Agent{Cfg: Config{
		ConfigPath: cfgPath, Model: "chat-model", AuxiliaryModel: "chat-model",
		SpeechModel: "speech-model", SpeechProviderID: "p1", SpeechRewrite: true,
	}, Client: NewClient("k")}
	app := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	req := httptest.NewRequest(http.MethodPost, "/api/speech", strings.NewReader(`{"text":"Workspace/Worktree","stream":false}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech: %d %s", rec.Code, rec.Body.String())
	}
	wantChunks := splitSpeechChunks(rewritten)
	if rewrites != 1 || len(wantChunks) < 2 || len(inputs) != len(wantChunks) {
		t.Fatalf("rewrites=%d inputs=%d want %d chunks", rewrites, len(inputs), len(wantChunks))
	}
	for i, chunk := range wantChunks {
		if inputs[i] != chunk {
			t.Fatalf("tts input %d = %q want %q", i, inputs[i], chunk)
		}
	}
}
