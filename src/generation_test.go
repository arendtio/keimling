package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func delegateAgentForTest(t *testing.T, srv *httptest.Server, providers []modelProvider) *Agent {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	active := ""
	if len(providers) > 0 {
		active = providers[0].ID
	}
	fc := fileConfig{ModelProviders: providers, ActiveModelProviderID: active}
	if err := writeFileConfigForTest(path, fc); err != nil {
		t.Fatal(err)
	}
	client := NewClient("test-key")
	client.BaseURL = srv.URL + "/v1"
	client.HTTP = srv.Client()
	return &Agent{
		Cfg: Config{
			Model:         "chat-model",
			ConfigPath:    path,
			WorkspaceRoot: t.TempDir(),
		},
		Client: client,
	}
}

func TestDelegateImageGenerationSavesFileAndChainsToVisionModel(t *testing.T) {
	var mu sync.Mutex
	var visionBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			var body struct {
				Model  string `json:"model"`
				Prompt string `json:"prompt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model != "image-model" || !strings.Contains(body.Prompt, "red circle") {
				t.Errorf("image request %+v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"b64_json": tinyPNG, "revised_prompt": "a red circle concept"}},
			})
		case "/v1/responses":
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			visionBody = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"vision saw it"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai", ActiveModelID: "chat-model",
		Models: []providerModel{
			{ID: "chat-model"},
			{ID: "image-model", GeneratesImages: true, Delegate: boolPtr(true)},
			{ID: "vision-model", SeesImages: true, Delegate: boolPtr(true)},
		},
	}}
	a := delegateAgentForTest(t, srv, providers)
	ctx := context.Background()

	out, err := a.runDelegate(ctx, DelegateArgs{Model: "image-model", Task: "a red circle", Profile: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a red circle concept") {
		t.Fatalf("result %q", out)
	}
	path := strings.TrimSpace(strings.Split(strings.TrimPrefix(out, "Generated image saved to "), "\n")[0])
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("generated file %q: %v", path, err)
	}
	if string(data) != func() string { b, _ := base64.StdEncoding.DecodeString(tinyPNG); return string(b) }() {
		t.Fatalf("saved bytes differ")
	}
	if filepath.Base(filepath.Dir(path)) != "generated" || !filepath.IsAbs(path) {
		t.Fatalf("unexpected generated path %q", path)
	}

	answer, err := a.runDelegate(ctx, DelegateArgs{Model: "vision-model", Image: path, Task: "what is it?", Profile: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "vision saw it" {
		t.Fatalf("answer %q", answer)
	}
	mu.Lock()
	body := visionBody
	mu.Unlock()
	if !strings.Contains(body, `"model":"vision-model"`) {
		t.Fatalf("vision request did not use selected model: %s", body)
	}
	if !strings.Contains(body, `"type":"input_image"`) || !strings.Contains(body, "data:image/png;base64,") {
		t.Fatalf("vision request missing image: %s", body)
	}
}

func TestDelegateOpenRouterImageAndAllowList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model      string   `json:"model"`
			Modalities []string `json:"modalities"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "image-model" && body.Model != "google/gemini-nano-banana-3:floor" {
			t.Errorf("unexpected image model %q", body.Model)
		}
		if len(body.Modalities) == 0 || body.Modalities[0] != "image" {
			t.Errorf("image request missing image modality: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{
				"role": "assistant",
				"images": []map[string]any{{
					"image_url": map[string]any{"url": "data:image/png;base64," + tinyPNG},
				}},
			}}},
		})
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "or", Name: "OpenRouter", BaseURL: srv.URL + "/api/v1", Kind: "openrouter", ActiveModelID: "chat-model",
		Models: []providerModel{
			{ID: "chat-model"},
			{ID: "image-model", GeneratesImages: true, Delegate: boolPtr(true)},
			{ID: "hidden-image", GeneratesImages: true, Delegate: boolPtr(false)},
			// OpenRouter routing variant on a saved model; caller may name the base id.
			{ID: "google/gemini-nano-banana-3:floor", GeneratesImages: true},
		},
	}}
	a := delegateAgentForTest(t, srv, providers)
	ctx := context.Background()
	out, err := a.runDelegate(ctx, DelegateArgs{Model: "image-model", Task: "a shape", Profile: "fast"})
	if err != nil || !strings.Contains(out, "Generated image saved to") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, err = a.runDelegate(ctx, DelegateArgs{Model: "google/gemini-nano-banana-3", Modality: "image", Task: "a shape", Profile: "fast"})
	if err != nil || !strings.Contains(out, "Generated image saved to") {
		t.Fatalf("variant base id out=%q err=%v", out, err)
	}
	if _, err := a.runDelegate(ctx, DelegateArgs{Model: "hidden-image", Task: "a shape"}); err == nil || !strings.Contains(err.Error(), "not enabled for delegate") || !strings.Contains(err.Error(), "image-model") {
		t.Fatalf("expected allow-list error listing enabled models, got %v", err)
	}
}

func TestDelegateAudioAndVideoGeneration(t *testing.T) {
	audioBytes := []byte("ID3fake-mp3-bytes")
	videoBytes := []byte("\x00\x00\x00\x18ftypmp42fake-video")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/speech":
			var body struct {
				Model string `json:"model"`
				Input string `json:"input"`
				Voice string `json:"voice"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model == "audio-model" && (body.Input != "say hi" || body.Voice != "nova") {
				t.Errorf("audio request %+v", body)
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(audioBytes)
		case "/v1/videos":
			if r.Method != http.MethodPost {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job1","status":"queued"}`))
		case "/v1/videos/job1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job1","status":"completed"}`))
		case "/v1/videos/job1/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(videoBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai", ActiveModelID: "chat-model",
		Models: []providerModel{
			{ID: "chat-model"},
			{ID: "audio-model", GeneratesAudio: true, Delegate: boolPtr(true)},
			{ID: "video-model", GeneratesVideo: true, Delegate: boolPtr(true), HearsAudio: true},
			{ID: "legacy-tts", Speaks: true},
		},
	}}
	a := delegateAgentForTest(t, srv, providers)
	ctx := context.Background()

	out, err := a.runDelegate(ctx, DelegateArgs{Model: "audio-model", Task: "say hi", Voice: "nova", Profile: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	path := strings.TrimSpace(strings.Split(strings.TrimPrefix(out, "Generated audio saved to "), "\n")[0])
	if !strings.HasSuffix(path, ".mp3") {
		t.Fatalf("audio path %q", path)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(audioBytes) {
		t.Fatalf("audio file %q: %v %q", path, err, data)
	}
	// A TTS flag alone does not imply audio generation; old flags missing is an
	// explicit error telling the user to set capabilities in Settings.
	out, err = a.runDelegate(ctx, DelegateArgs{Model: "legacy-tts", Task: "say hi", Voice: "Bella", Profile: "fast"})
	if err == nil || !strings.Contains(err.Error(), "no capability flags saved") {
		t.Fatalf("legacy tts out=%q err=%v", out, err)
	}
	// modality/voice without a generation model must not silently fall back to chat text.
	if _, err := a.runDelegate(ctx, DelegateArgs{Modality: "audio", Voice: "Bella", Task: "say hi", Profile: "fast"}); err == nil || !strings.Contains(err.Error(), "require model") {
		t.Fatalf("expected modality without model error, got %v", err)
	}

	out, err = a.runDelegate(ctx, DelegateArgs{Model: "video-model", Task: "a clip", Profile: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	path = strings.TrimSpace(strings.Split(strings.TrimPrefix(out, "Generated video saved to "), "\n")[0])
	if !strings.HasSuffix(path, ".mp4") {
		t.Fatalf("video path %q", path)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(videoBytes) {
		t.Fatalf("video file %q: %v %q", path, err, data)
	}
}

func TestDelegateOpenRouterChatAudio(t *testing.T) {
	audioBytes := []byte("ID3lyria-audio-bytes")
	b64 := base64.StdEncoding.EncodeToString(audioBytes)
	mid := len(b64) / 2
	var speechCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/audio/speech":
			speechCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model google/lyria-4 does not exist","code":400}}`))
		case "/api/v1/chat/completions":
			var body struct {
				Model      string   `json:"model"`
				Stream     bool     `json:"stream"`
				Modalities []string `json:"modalities"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model != "google/lyria-4" || !body.Stream {
				t.Errorf("chat audio request %+v", body)
			}
			hasAudio := false
			for _, m := range body.Modalities {
				if m == "audio" {
					hasAudio = true
				}
			}
			if !hasAudio {
				t.Errorf("missing audio modality: %+v", body)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(": OPENROUTER PROCESSING\n\n"))
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"audio":{"data":"` + b64[:mid] + `"}}}]}` + "\n\n"))
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"audio":{"data":"` + b64[mid:] + `"}}}]}` + "\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "or", Name: "OpenRouter", BaseURL: srv.URL + "/api/v1", Kind: "openrouter", ActiveModelID: "chat-model",
		Models: []providerModel{
			{ID: "chat-model"},
			{ID: "google/lyria-4", GeneratesAudio: true, Delegate: boolPtr(true), Endpoints: []string{"/api/v1/chat/completions"}},
			{ID: "google/lyria-no-meta", GeneratesAudio: true, Delegate: boolPtr(true)},
		},
	}}
	a := delegateAgentForTest(t, srv, providers)
	out, err := a.runDelegate(context.Background(), DelegateArgs{Model: "google/lyria-4", Modality: "audio", Task: "a song", Profile: "fast"})
	if err != nil || !strings.Contains(out, "Generated audio saved to") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if speechCalls.Load() != 0 {
		t.Fatalf("endpoint metadata should skip /audio/speech, got %d calls", speechCalls.Load())
	}
	path := strings.TrimSpace(strings.Split(strings.TrimPrefix(out, "Generated audio saved to "), "\n")[0])
	if !strings.HasSuffix(path, ".mp3") {
		t.Fatalf("audio path %q", path)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(audioBytes) {
		t.Fatalf("audio file %q: %v %q", path, err, data)
	}
	if _, err := a.runDelegate(context.Background(), DelegateArgs{Model: "google/lyria-no-meta", Modality: "audio", Task: "a song", Profile: "fast"}); err == nil || !strings.Contains(err.Error(), "no endpoint metadata saved") {
		t.Fatalf("expected endpoint metadata error, got %v", err)
	}
}

func TestDelegateAudioInputIsSent(t *testing.T) {
	var mu sync.Mutex
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"heard"}]}]}`))
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai", ActiveModelID: "chat-model",
		Models: []providerModel{
			{ID: "chat-model"},
			{ID: "hearing-model", HearsAudio: true, Delegate: boolPtr(true)},
		},
	}}
	a := delegateAgentForTest(t, srv, providers)
	audioPath := filepath.Join(t.TempDir(), "clip.mp3")
	if err := os.WriteFile(audioPath, []byte("ID3audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Model: "hearing-model", Audio: audioPath, Task: "transcribe", Profile: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "heard" {
		t.Fatalf("answer %q", answer)
	}
	mu.Lock()
	got := body
	mu.Unlock()
	if !strings.Contains(got, `"type":"input_audio"`) || !strings.Contains(got, `"format":"mp3"`) {
		t.Fatalf("request missing audio input: %s", got)
	}
}
