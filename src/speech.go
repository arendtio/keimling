package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// defaultSpeechVoice is the last-resort voice when neither the model nor the
// Text-to-speech purpose names one.
func defaultSpeechVoice(model string) string {
	if strings.Contains(strings.ToLower(model), "elevenlabs") {
		return "george"
	}
	return "alloy"
}

func resolveSpeechVoice(configured, modelDefault string, voices []string, model string) string {
	if v := strings.TrimSpace(configured); v != "" {
		return v
	}
	if v := strings.TrimSpace(modelDefault); v != "" {
		return v
	}
	for _, v := range voices {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return defaultSpeechVoice(model)
}

// speechClient resolves the dedicated Text-to-Speech purpose. It mirrors
// voiceClient for transcription, with its own provider, model, and voice choice.
func (a *Agent) speechClient() (*Client, string, string, error) {
	if a == nil {
		return nil, "", "", fmt.Errorf("no agent")
	}
	id := strings.TrimSpace(a.Cfg.SpeechProviderID)
	model := strings.TrimSpace(a.Cfg.SpeechModel)
	if id == "" || model == "" {
		return nil, "", "", fmt.Errorf("speech synthesis is off")
	}
	fc, err := readConfiguration(a.Cfg.ConfigPath)
	if err != nil {
		return nil, "", "", err
	}
	fc.ensureModelProviders()
	p := modelProviderByID(fc.ModelProviders, id)
	if p == nil {
		return nil, "", "", fmt.Errorf("speech provider is not configured")
	}
	base := strings.TrimSpace(p.BaseURL)
	modelDefault := ""
	var voices []string
	if m := providerModelByID(p.Models, model); m != nil {
		if strings.TrimSpace(m.BaseURL) != "" {
			base = strings.TrimSpace(m.BaseURL)
		}
		modelDefault = m.DefaultVoice
		voices = m.Voices
	}
	if base == "" {
		return nil, "", "", fmt.Errorf("speech provider has no URL")
	}
	c := NewClient(p.APIKey)
	c.BaseURL = base
	if a.Client != nil && a.Client.Spend != nil {
		c.Spend = a.Client.Spend
	}
	voice := resolveSpeechVoice(a.Cfg.SpeechVoice, modelDefault, voices, model)
	return c, model, voice, nil
}

// Speak calls the provider's speech endpoint and returns the audio bytes.
func (c *Client) Speak(ctx context.Context, model, voice, text string) ([]byte, string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, "", fmt.Errorf("speech text is empty")
	}
	if c == nil {
		return nil, "", fmt.Errorf("no client")
	}
	if strings.TrimSpace(voice) == "" {
		voice = defaultSpeechVoice(model)
	}
	body := map[string]any{
		"model":           model,
		"input":           text,
		"voice":           voice,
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
		Text   string `json:"text"`
		Stream bool   `json:"stream"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	client, model, voice, err := s.agent.speechClient()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	script := text
	if s.agent.Cfg.SpeechRewrite {
		script, err = s.agent.speechScript(ctx, text)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	if body.Stream {
		s.handleSpeechStream(w, ctx, client, model, voice, script)
		return
	}
	s.handleSpeechChunks(w, ctx, client, model, voice, script)
}

func (s *appServer) handleSpeechStream(w http.ResponseWriter, ctx context.Context, client *Client, model, voice, script string) {
	started := false
	done, err := client.StreamSpeech(ctx, model, voice, script, func(chunk []byte) error {
		return writeSpeechFrame(w, &started, map[string]any{
			"type": "audio",
			"data": base64.StdEncoding.EncodeToString(chunk),
		})
	})
	if err != nil {
		if !started {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = writeSpeechFrame(w, &started, map[string]any{"type": "error", "message": err.Error()})
		return
	}
	if err := writeSpeechFrame(w, &started, map[string]any{"type": "done"}); err != nil {
		return
	}
	// The speech catalog prices input by character; carry the character count
	// in InputTokens so the shared pricing engine records the estimated cost.
	if client.Spend != nil {
		client.accountUsage("speech", model, speechStreamUsage(done.Usage, int64(utf8.RuneCountInString(script))))
	}
}

func (s *appServer) handleSpeechChunks(w http.ResponseWriter, ctx context.Context, client *Client, model, voice, script string) {
	chunks := splitSpeechChunks(script)
	if len(chunks) == 0 {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	started := false
	fail := func(err error) {
		if !started {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = writeSpeechFrame(w, &started, map[string]any{"type": "error", "message": err.Error()})
	}
	for i, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		data, ct, err := client.Speak(ctx, model, voice, chunk)
		if err != nil {
			fail(err)
			return
		}
		if err := writeSpeechFrame(w, &started, map[string]any{
			"type":       "chunk",
			"index":      i,
			"media_type": ct,
			"data":       base64.StdEncoding.EncodeToString(data),
		}); err != nil {
			return
		}
		if client.Spend != nil {
			client.accountUsage("speech", model, usageInfo{
				Requests: 1, InputTokens: int64(utf8.RuneCountInString(chunk)),
			})
		}
	}
	_ = writeSpeechFrame(w, &started, map[string]any{"type": "done"})
}
