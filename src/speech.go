package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// defaultSpeechVoice picks a voice that the configured TTS model family accepts.
// The voice is not configurable yet; extend the speech purpose with a voice
// setting when providers need a choice.
func defaultSpeechVoice(model string) string {
	if strings.Contains(strings.ToLower(model), "elevenlabs") {
		return "george"
	}
	return "alloy"
}

// speechClient resolves the dedicated Text-to-Speech purpose. It mirrors
// voiceClient for transcription, with its own provider and model choice.
func (a *Agent) speechClient() (*Client, string, error) {
	if a == nil {
		return nil, "", fmt.Errorf("no agent")
	}
	id := strings.TrimSpace(a.Cfg.SpeechProviderID)
	model := strings.TrimSpace(a.Cfg.SpeechModel)
	if id == "" || model == "" {
		return nil, "", fmt.Errorf("speech synthesis is off")
	}
	fc, err := readConfiguration(a.Cfg.ConfigPath)
	if err != nil {
		return nil, "", err
	}
	fc.ensureModelProviders()
	p := modelProviderByID(fc.ModelProviders, id)
	if p == nil {
		return nil, "", fmt.Errorf("speech provider is not configured")
	}
	base := strings.TrimSpace(p.BaseURL)
	if m := providerModelByID(p.Models, model); m != nil && strings.TrimSpace(m.BaseURL) != "" {
		base = strings.TrimSpace(m.BaseURL)
	}
	if base == "" {
		return nil, "", fmt.Errorf("speech provider has no URL")
	}
	c := NewClient(p.APIKey)
	c.BaseURL = base
	return c, model, nil
}

// Speak calls the provider's speech endpoint and returns the audio bytes.
func (c *Client) Speak(ctx context.Context, model, text string) ([]byte, string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, "", fmt.Errorf("speech text is empty")
	}
	if c == nil {
		return nil, "", fmt.Errorf("no client")
	}
	body := map[string]any{
		"model":           model,
		"input":           text,
		"voice":           defaultSpeechVoice(model),
		"response_format": "mp3",
	}
	raw, header, err := generationRequest(ctx, c, http.MethodPost, generationURL(generationBaseURL(c.BaseURL), "/audio/speech"), body, true)
	if err != nil {
		return nil, "", err
	}
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("speech response was empty")
	}
	ct := "audio/mpeg"
	if header != nil {
		if v := strings.TrimSpace(header.Get("Content-Type")); v != "" {
			ct = v
		}
	}
	return raw, ct, nil
}

func (s *appServer) handleSpeech(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	client, model, err := s.agent.speechClient()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	data, ct, err := client.Speak(ctx, model, text)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
