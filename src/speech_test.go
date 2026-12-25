package main

import (
	"bytes"
	"encoding/json"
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
			Models: []providerModel{{ID: "speech-model", Speaks: true}},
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
	if gotModel != "speech-model" || gotInput != "hello world" || gotVoice == "" || gotFormat != "mp3" {
		t.Fatalf("request = model %q input %q voice %q format %q", gotModel, gotInput, gotVoice, gotFormat)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "audio/mpeg" {
		t.Fatalf("content-type %q", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), audioBytes) {
		t.Fatalf("audio bytes differ")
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
	model, provider := "speech-model", "p1"
	if err := s.applySettings(agentSettings{SpeechModel: &model, SpeechProviderID: &provider}); err != nil {
		t.Fatal(err)
	}
	fc, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if fc.SpeechModel != model || fc.SpeechProviderID != provider ||
		a.Cfg.SpeechModel != model || a.Cfg.SpeechProviderID != provider {
		t.Fatalf("saved config %+v agent %+v", fc, a.Cfg)
	}
	snap := s.settingsSnapshot()
	if snap["speech_model"] != model || snap["speech_provider_id"] != provider {
		t.Fatalf("snapshot speech %v/%v", snap["speech_model"], snap["speech_provider_id"])
	}
	empty := ""
	if err := s.applySettings(agentSettings{SpeechProviderID: &empty}); err != nil {
		t.Fatal(err)
	}
	fc, err = readConfiguration(path)
	if err != nil || fc.SpeechProviderID != "" || fc.SpeechModel != "" {
		t.Fatalf("cleared speech %+v err %v", fc, err)
	}
}
