package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpeechEndpointUsesTextToSpeechPurpose(t *testing.T) {
	audioBytes := []byte("ID3fake-tts-mp3-bytes")
	var gotModel, gotInput, gotVoice, gotFormat string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			t.Errorf("path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model          string `json:"model"`
			Input          string `json:"input"`
			Voice          string `json:"voice"`
			ResponseFormat string `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("body: %v", err)
		}
		gotModel, gotInput, gotVoice, gotFormat = body.Model, body.Input, body.Voice, body.ResponseFormat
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
		ConfigPath: cfgPath, SpeechModel: "speech-model", SpeechProviderID: "p1",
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
	if ct := rec.Header().Get("Content-Type"); ct != "audio/mpeg" {
		t.Fatalf("content-type %q", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), audioBytes) {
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
	model, provider, voice := "speech-model", "p1", "sarah"
	if err := s.applySettings(agentSettings{SpeechModel: &model, SpeechProviderID: &provider, SpeechVoice: &voice}); err != nil {
		t.Fatal(err)
	}
	fc, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if fc.SpeechModel != model || fc.SpeechProviderID != provider || fc.SpeechVoice != voice ||
		a.Cfg.SpeechModel != model || a.Cfg.SpeechProviderID != provider || a.Cfg.SpeechVoice != voice {
		t.Fatalf("saved config %+v agent %+v", fc, a.Cfg)
	}
	snap := s.settingsSnapshot()
	if snap["speech_model"] != model || snap["speech_provider_id"] != provider || snap["speech_voice"] != voice {
		t.Fatalf("snapshot speech %v/%v/%v", snap["speech_model"], snap["speech_provider_id"], snap["speech_voice"])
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
	if err != nil || fc.SpeechProviderID != "" || fc.SpeechModel != "" || fc.SpeechVoice != "" {
		t.Fatalf("cleared speech %+v err %v", fc, err)
	}
}
