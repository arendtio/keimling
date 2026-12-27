package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseModelCatalogOpenRouterShape(t *testing.T) {
	raw := []byte(`{"data":[{"id":"acme/fast","name":"Fast","context_length":200000,"pricing":{"prompt":"0.000001","completion":"0.000002"}},{"id":"plain"}]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%#v", got)
	}
	if got[0].ContextLimit != 200000 || got[0].PromptPrice != "0.000001" {
		t.Fatalf("%#v", got[0])
	}
	if got[1].ID != "plain" || got[1].ContextLimit != 0 {
		t.Fatalf("%#v", got[1])
	}
}

func TestParseModelCatalogCapabilities(t *testing.T) {
	raw := []byte(`{"data":[
		{"id":"see","architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}},
		{"id":"hear","architecture":{"input_modalities":["text","audio"],"output_modalities":["text"]}},
		{"id":"stt","architecture":{"input_modalities":["audio"],"output_modalities":["transcription"]},"endpoints":["/api/v1/audio/transcriptions"]},
		{"id":"tts","architecture":{"input_modalities":["text"],"output_modalities":["speech"]},"endpoints":["/api/v1/audio/speech"]},
		{"id":"live","endpoints":["/api/v1/realtime"]}
	]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]catalogModel{
		"see":  {SeesImages: true},
		"hear": {HearsAudio: true},
		"stt":  {Transcribes: true},
		"tts":  {Speaks: true},
		"live": {Realtime: true, CapabilitiesKnown: true},
	}
	if len(got) != len(want) {
		t.Fatalf("%#v", got)
	}
	for _, m := range got {
		w := want[m.ID]
		if m.SeesImages != w.SeesImages || m.HearsAudio != w.HearsAudio || m.Transcribes != w.Transcribes || m.Speaks != w.Speaks || m.Realtime != w.Realtime || !m.CapabilitiesKnown {
			t.Fatalf("%s %#v", m.ID, m)
		}
		if m.ID == "tts" && (len(m.Endpoints) != 1 || m.Endpoints[0] != "/api/v1/audio/speech") {
			t.Fatalf("tts endpoints %#v", m)
		}
	}
}

func TestParseModelCatalogGenerationCapabilities(t *testing.T) {
	raw := []byte(`{"data":[
		{"id":"img","architecture":{"input_modalities":["text"],"output_modalities":["image"]}},
		{"id":"vid","architecture":{"input_modalities":["text"],"output_modalities":["video"]}},
		{"id":"aud","architecture":{"input_modalities":["text"],"output_modalities":["audio"]}},
		{"id":"tts","architecture":{"input_modalities":["text"],"output_modalities":["speech"]}},
		{"id":"chat","architecture":{"input_modalities":["text"],"output_modalities":["text"]}}
	]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("%#v", got)
	}
	want := map[string]catalogModel{
		"img":  {GeneratesImages: true},
		"vid":  {GeneratesVideo: true},
		"aud":  {GeneratesAudio: true},
		"tts":  {GeneratesAudio: true, Speaks: true},
		"chat": {},
	}
	for _, m := range got {
		w := want[m.ID]
		if m.GeneratesImages != w.GeneratesImages || m.GeneratesVideo != w.GeneratesVideo || m.GeneratesAudio != w.GeneratesAudio || m.Speaks != w.Speaks {
			t.Fatalf("%s %#v", m.ID, m)
		}
	}
}

func TestParseModelCatalogNumericPrice(t *testing.T) {
	raw := []byte(`{"data":[{"id":"n","context_length":128000,"pricing":{"prompt":0.000001,"completion":0.000002}}]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "n" || got[0].ContextLimit != 128000 {
		t.Fatalf("%#v", got)
	}
	pin, ok := parseUSDPerToken(got[0].PromptPrice)
	if !ok || pin != 0.000001 {
		t.Fatalf("prompt %q", got[0].PromptPrice)
	}
}

func TestParseModelCatalogModelsDevShape(t *testing.T) {
	raw := []byte(`{"data":[
		{"id":"paid","limit":{"context":200000,"output":32000},"cost":{"text":{"input":{"price":3},"output":{"price":15}}}},
		{"id":"free","limit":{"context":128000},"cost":{"text":{"input":{"price":0},"output":{"price":0}}}}
	]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ContextLimit != 200000 {
		t.Fatalf("%#v", got)
	}
	if pin, ok := parseUSDPerToken(got[0].PromptPrice); !ok || pin != 0.000003 {
		t.Fatalf("prompt %q", got[0].PromptPrice)
	}
	if pout, ok := parseUSDPerToken(got[0].CompletionPrice); !ok || pout != 0.000015 {
		t.Fatalf("completion %q", got[0].CompletionPrice)
	}
	if got[1].ContextLimit != 128000 || got[1].PromptPrice != "0" {
		t.Fatalf("%#v", got[1])
	}
}

func TestParseModelCatalogModelsDevFamilies(t *testing.T) {
	raw := []byte(`{"data":[
		{"id":"gpt-x","type":"chat","modalities":{"input":["text","image/png"],"output":["text"]},"api":{"responses":{"base_url":"https://opencode.ai/inference/openai/v1"}}},
		{"id":"kimi-x","type":"chat","modalities":{"input":["text"],"output":["text"]},"api":{"chat-completions":{"base_url":"https://opencode.ai/inference/openai/v1/"}}},
		{"id":"claude-x","type":"chat","api":{"messages":{"base_url":"https://opencode.ai/inference/anthropic/v1"}}},
		{"id":"gemini-x","type":"chat","api":{"interactions":{"base_url":"https://opencode.ai/inference/google/v1beta"},"generate-content":{"base_url":"https://opencode.ai/inference/google/v1beta"}}},
		{"id":"embed","type":"embedding","api":{"embeddings":{"base_url":"https://opencode.ai/inference/openai/v1"}}}
	]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"gpt-x":    "https://opencode.ai/inference/openai/v1",
		"kimi-x":   "https://opencode.ai/inference/openai/v1/chat/completions",
		"claude-x": "https://opencode.ai/inference/anthropic/v1",
		"gemini-x": "https://opencode.ai/inference/google/v1beta",
	}
	if len(got) != len(want) {
		t.Fatalf("%#v", got)
	}
	for _, m := range got {
		if m.BaseURL != want[m.ID] {
			t.Fatalf("%s base %q", m.ID, m.BaseURL)
		}
		if m.ID == "gpt-x" && (!m.SeesImages || !m.CapabilitiesKnown) {
			t.Fatalf("gpt-x %#v", m)
		}
		if m.ID == "kimi-x" && m.SeesImages {
			t.Fatalf("kimi-x %#v", m)
		}
	}
	for _, m := range got {
		if m.ID == "embed" {
			t.Fatalf("embedding model kept")
		}
	}
}

func TestOpenCodeGoURL(t *testing.T) {
	cases := map[string]string{
		"https://opencode.ai/inference/openai/v1":     "https://opencode.ai/inference/go/v1/models",
		"https://opencode.ai/inference/anthropic/v1/": "https://opencode.ai/inference/go/v1/models",
		"https://opencode.ai/inference/v1":            "https://opencode.ai/inference/go/v1/models",
		"https://opencode.ai/inference/go/openai/v1":  "https://opencode.ai/inference/go/v1/models",
		"https://api.openai.com/v1":                   "https://api.openai.com/inference/go/v1/models",
	}
	for base, want := range cases {
		if got := openCodeGoURL(base, "/v1/models"); got != want {
			t.Fatalf("%s: %q want %q", base, got, want)
		}
	}
	if got := openCodeGoURL("https://opencode.ai/inference/v1", "/v1/usage"); got != "https://opencode.ai/inference/go/v1/usage" {
		t.Fatalf("usage url %q", got)
	}
}

func TestMarkGoModels(t *testing.T) {
	plain := []catalogModel{{ID: "shared"}, {ID: "paid"}}
	goList := []catalogModel{
		{ID: "shared", Go: true, GoMonthly: "$100/mo", BaseURL: "https://opencode.ai/inference/go/openai/v1"},
		{ID: "go-only", Go: true, GoMonthly: "$15/mo"},
	}
	got := markGoModels(plain, goList)
	if len(got) != 3 {
		t.Fatalf("%#v", got)
	}
	byID := map[string]catalogModel{}
	for _, m := range got {
		byID[m.ID] = m
	}
	if !byID["shared"].Go || byID["shared"].GoMonthly != "$100/mo" || byID["paid"].Go {
		t.Fatalf("%#v", got)
	}
	if byID["shared"].BaseURL != "https://opencode.ai/inference/go/openai/v1" {
		t.Fatalf("shared base %q", byID["shared"].BaseURL)
	}
	if !byID["go-only"].Go || byID["go-only"].GoMonthly != "$15/mo" {
		t.Fatalf("%#v", got)
	}
}

func TestFetchOpenCodeGoUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"usage":{"rolling":{"status":"ok","percent":30,"resetsAt":"2026-11-21T15:00:00.000Z"},"weekly":{"status":"rate-limited","percent":100,"resetsAt":"2026-11-23T00:00:00.000Z"},"monthly":{"status":"ok","percent":50}}}`)
	}))
	defer srv.Close()
	rolling, weekly, monthly, err := fetchOpenCodeGoUsage(context.Background(), srv.URL+"/inference/v1", "key")
	if err != nil {
		t.Fatal(err)
	}
	if rolling == nil || rolling.Percent != 30 || weekly.Status != "rate-limited" || monthly.Percent != 50 {
		t.Fatalf("%#v %#v %#v", rolling, weekly, monthly)
	}
}

func TestFillOpenCodeModelBases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/inference/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-5","api":{"responses":{"base_url":"https://paid.test/inference/openai/v1"}}},{"id":"glm-5.3","api":{"chat-completions":{"base_url":"https://paid.test/inference/openai/v1"}}}]}`)
		case "/inference/go/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"glm-5.3","go":{"monthly_usage":{"go":200}},"api":{"chat-completions":{"base_url":"https://go.test/inference/go/openai/v1"}}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := modelProvider{BaseURL: srv.URL + "/inference/v1", Kind: "opencode", Models: []providerModel{
		{ID: "glm-5.3"},
		{ID: "gpt-5"},
		{ID: "manual", BaseURL: "https://manual.test/v1"},
	}}
	fillOpenCodeModelBases(context.Background(), &p)
	if p.Models[0].BaseURL != "https://go.test/inference/go/openai/v1/chat/completions" {
		t.Fatalf("glm base %q", p.Models[0].BaseURL)
	}
	if p.Models[1].BaseURL != "https://paid.test/inference/openai/v1" {
		t.Fatalf("gpt base %q", p.Models[1].BaseURL)
	}
	if p.Models[2].BaseURL != "https://manual.test/v1" {
		t.Fatalf("manual base %q", p.Models[2].BaseURL)
	}
}

func TestLiteLLMCatalogUsesModelInfo(t *testing.T) {
	var modelsQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Fatalf("auth %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/models":
			modelsQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"data":[{"id":"vision-model"}]}`))
		case "/model_group/info":
			http.Error(w, "no", http.StatusNotFound)
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"vision-model","model_info":{"max_input_tokens":128000,"input_cost_per_token":0.000002,"output_cost_per_token":0.000008,"supports_vision":true}}]}`))
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "litellm")
	if err != nil {
		t.Fatal(err)
	}
	if modelsQuery != "" {
		t.Fatalf("non-openrouter query %q", modelsQuery)
	}
	if len(got) != 1 || !got[0].SeesImages || got[0].ContextLimit != 128000 {
		t.Fatalf("%#v", got)
	}
	pin, ok := parseUSDPerToken(got[0].PromptPrice)
	if !ok || pin != 0.000002 {
		t.Fatalf("prompt %q", got[0].PromptPrice)
	}
}

func TestLiteLLMCatalogKeepsNamesWhenInfoIsForbidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/model/info", "/model_group/info":
			http.Error(w, "no", http.StatusForbidden)
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"plain"}]}`))
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "litellm")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "plain" || got[0].SeesImages || got[0].ContextLimit != 0 {
		t.Fatalf("%#v", got)
	}
}

// A LiteLLM proxy usually listens on localhost with kind "auto", which resolves
// to "local". Prefill still has to read the proxy's model metadata there.
func TestLiteLLMCatalogReadsModelGroupInfo(t *testing.T) {
	var gotGroupPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","max_input_tokens":128000}]}`))
		case "/model_group/info":
			gotGroupPath = r.URL.Path
			_, _ = w.Write([]byte(`{"data":[{"model_group":"gpt-4o","description":"GPT-4o","max_input_tokens":128000.0,"max_output_tokens":16384.0,"input_cost_per_token":2.5e-06,"output_cost_per_token":1e-05,"mode":"chat","supports_vision":true}]}`))
		case "/model/info":
			http.Error(w, "no", http.StatusNotFound)
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if gotGroupPath != "/model_group/info" {
		t.Fatalf("group info path %q", gotGroupPath)
	}
	if len(got) != 1 || got[0].ID != "gpt-4o" || got[0].Name != "GPT-4o" {
		t.Fatalf("%#v", got)
	}
	if got[0].ContextLimit != 128000 || !got[0].SeesImages {
		t.Fatalf("%#v", got[0])
	}
	pin, ok := parseUSDPerToken(got[0].PromptPrice)
	if !ok || pin != 0.0000025 {
		t.Fatalf("prompt %q", got[0].PromptPrice)
	}
	pout, ok := parseUSDPerToken(got[0].CompletionPrice)
	if !ok || pout != 0.00001 {
		t.Fatalf("completion %q", got[0].CompletionPrice)
	}
}

func TestLiteLLMCatalogModelInfoAddsAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"voice-model"}]}`))
		case "/model_group/info":
			http.Error(w, "no", http.StatusNotFound)
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"voice-model","model_info":{"max_input_tokens":32000,"supports_audio_input":true}}]}`))
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].HearsAudio || got[0].ContextLimit != 32000 {
		t.Fatalf("%#v", got)
	}
}

// OpenRouter keeps its own catalog: no LiteLLM management route is probed.
func TestOpenRouterCatalogSkipsLiteLLMRoutes(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			gotQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"data":[{"id":"acme/fast","context_length":200000,"pricing":{"prompt":"0.000001","completion":"0.000002"},"architecture":{"input_modalities":["text","image"],"output_modalities":["speech"]}},{"id":"acme/chat","architecture":{"output_modalities":["text"]}}]}`))
		case "/v1/audio/speech/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/alpha/realtime/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != "output_modalities=all" {
		t.Fatalf("query %q", gotQuery)
	}
	if len(got) != 2 || got[0].ID != "acme/fast" || !got[0].SeesImages || got[0].ContextLimit != 200000 || got[0].Outputs != "speech" || !got[0].Speaks {
		t.Fatalf("%#v", got)
	}
	if got[1].Outputs != "" {
		t.Fatalf("text output label %q", got[1].Outputs)
	}
}

func TestOpenRouterRealtimeCatalogMergesV2Models(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"acme/chat","architecture":{"output_modalities":["text"]}}]}`))
		case "/v1/audio/speech/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/alpha/realtime/models":
			auth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"data":[
				{"id":"elevenlabs/realtime-v1-max","name":"ElevenLabs: Realtime v1 Max","pricing":{"prompt":"0.08","completion":"0"},
				 "input_modalities":[{"type":"audio","supported_inputs":{"formats":{"type":"enum","values":["audio/pcm"]}}},{"type":"text"}],
				 "output_modalities":[{"type":"audio","supported_parameters":{"voice":{"type":"enum","values":["rachel","adam"]}}}],
				 "endpoints":[{"provider_slug":"elevenlabs","protocol":"openai_realtime","event_schema":"openai_realtime","delegation_modes":["client"]}]},
				{"id":"elevenlabs/scribe-v3","input_modalities":[{"type":"audio"}],"output_modalities":[{"type":"transcription"}],"endpoints":[]}
			]}`))
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok" {
		t.Fatalf("realtime catalog auth %q", auth)
	}
	if len(got) != 3 {
		t.Fatalf("models %#v", got)
	}
	var rt, stt *catalogModel
	for i := range got {
		switch got[i].ID {
		case "elevenlabs/realtime-v1-max":
			rt = &got[i]
		case "elevenlabs/scribe-v3":
			stt = &got[i]
		}
	}
	if rt == nil {
		t.Fatal("realtime model missing")
	}
	if !rt.Realtime || !rt.HearsAudio || !rt.GeneratesAudio || rt.PromptPrice != "" || rt.CompletionPrice != "" || rt.DefaultVoice != "rachel" || strings.Join(rt.Voices, ",") != "rachel,adam" || len(rt.Endpoints) != 1 || rt.Endpoints[0] != "/api/alpha/realtime" {
		t.Fatalf("realtime model %#v", rt)
	}
	if stt == nil || stt.Realtime || !stt.Transcribes {
		t.Fatalf("stt model %#v", stt)
	}
}

func TestLiteLLMCatalogModelInfoBeatsPlaceholderPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"priced"}]}`))
		case "/model_group/info":
			_, _ = w.Write([]byte(`{"data":[{"model_group":"priced","input_cost_per_token":0.0,"output_cost_per_token":0.0}]}`))
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"priced","model_info":{"input_cost_per_token":0.000003,"output_cost_per_token":0.000009}}]}`))
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "litellm")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("%#v", got)
	}
	if pin, ok := parseUSDPerToken(got[0].PromptPrice); !ok || pin != 0.000003 {
		t.Fatalf("prompt %q", got[0].PromptPrice)
	}
	if pout, ok := parseUSDPerToken(got[0].CompletionPrice); !ok || pout != 0.000009 {
		t.Fatalf("completion %q", got[0].CompletionPrice)
	}
}

func TestFetchProviderModelCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer tok" {
				t.Fatalf("auth %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"m1","context_window":8192}]}`))
		case "/model_group/info", "/model/info":
			http.Error(w, "no", http.StatusNotFound)
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	models, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "m1" || models[0].ContextLimit != 8192 {
		t.Fatalf("%#v", models)
	}
}

func TestModelCatalogUsesFormKeyAndURL(t *testing.T) {
	var gotAuth, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"gpt-form"}]}`))
		case "/model_group/info", "/model/info":
			http.Error(w, "no", http.StatusNotFound)
		default:
			t.Fatalf("path %s", r.URL.Path)
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := updateConfiguration(cfgPath, func(fc *fileConfig) {
		fc.ModelProviders = []modelProvider{{
			ID: "or", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or-stored",
		}}
		fc.ActiveModelProviderID = "or"
		fc.API.Key = "sk-or-stored"
	}); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Cfg:    Config{ConfigPath: cfgPath, Key: "sk-or-stored"},
		Client: &Client{APIKey: "sk-or-stored"},
	}
	h := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a}).Handler()

	body := `{"base_url":"` + upstream.URL + `/v1","api_key":"sk-form-key","provider_id":"or"}`
	req := httptest.NewRequest(http.MethodPost, "/api/settings/model-catalog", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog: %d %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer sk-form-key" {
		t.Fatalf("upstream auth %q", gotAuth)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("upstream path %q", gotPath)
	}
	if strings.Contains(rec.Body.String(), "sk-form-key") || strings.Contains(rec.Body.String(), "sk-or-stored") {
		t.Fatalf("response leaked a key: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "gpt-form") {
		t.Fatalf("models: %s", rec.Body.String())
	}
}

func TestModelCatalogBlankKeyKeepsEditedProvider(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"gpt-saved"}]}`))
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := updateConfiguration(cfgPath, func(fc *fileConfig) {
		fc.ModelProviders = []modelProvider{
			{ID: "or", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or-stored"},
			{ID: "oa", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", APIKey: "sk-saved"},
		}
		fc.ActiveModelProviderID = "or"
		fc.API.Key = "sk-or-stored"
	}); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Cfg:    Config{ConfigPath: cfgPath, Key: "sk-or-stored"},
		Client: &Client{APIKey: "sk-or-stored"},
	}
	h := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a}).Handler()

	body := `{"base_url":"` + upstream.URL + `/v1","provider_id":"oa"}`
	req := httptest.NewRequest(http.MethodPost, "/api/settings/model-catalog", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog: %d %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer sk-saved" {
		t.Fatalf("upstream auth %q", gotAuth)
	}
}

func TestModelCatalogDoesNotBorrowAnotherKey(t *testing.T) {
	called := false
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"local"}]}`))
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := updateConfiguration(cfgPath, func(fc *fileConfig) {
		fc.ModelProviders = []modelProvider{{
			ID: "or", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or-stored",
		}}
		fc.ActiveModelProviderID = "or"
		fc.API.Key = "sk-or-stored"
	}); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Cfg:    Config{ConfigPath: cfgPath, Key: "sk-or-stored"},
		Client: &Client{APIKey: "sk-or-stored"},
	}
	h := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a}).Handler()

	body := `{"base_url":"` + upstream.URL + `/v1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/settings/model-catalog", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog: %d %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("upstream not called")
	}
	if gotAuth != "" || strings.Contains(gotAuth, "sk-or-stored") {
		t.Fatalf("borrowed key: %q", gotAuth)
	}
}

func TestParseModelCatalogFullPricingAndOverrides(t *testing.T) {
	raw := []byte(`{"data":[{"id":"priced","pricing":{
		"prompt":"0.000001","completion":"0.000002","request":"0.1",
		"image":"0.000003","image_token":"0.0000001","image_output":"0.00003","image_request":"0.02",
		"audio":"0.000004","audio_output":"0.00005",
		"input_cache_read":"0.0000001","input_cache_write":"0.0000005","input_cache_write_1h":"0.000001",
		"input_audio_cache":"0.0000002","web_search":"0.014","internal_reasoning":"0.000003",
		"overrides":[
			{"min_prompt_tokens":200000,"prompt":"0.000005","completion":"0.00001","input_cache_read":"0.0000005"},
			{"utc_start":1630,"utc_end":30,"utc_days":["Monday"],"prompt":"0.0000005"},
			{"unknown_condition":true,"prompt":"9"}
		]
	}}]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("%#v", got)
	}
	m := got[0]
	if m.PromptPrice != "0.000001" || m.CompletionPrice != "0.000002" || m.RequestPrice != "0.1" ||
		m.ImagePrice != "0.000003" || m.ImageTokenPrice != "0.0000001" || m.ImageOutputPrice != "0.00003" || m.ImageRequestPrice != "0.02" ||
		m.AudioPrice != "0.000004" || m.AudioOutputPrice != "0.00005" ||
		m.InputCacheReadPrice != "0.0000001" || m.InputCacheWritePrice != "0.0000005" || m.InputCacheWrite1hPrice != "0.000001" ||
		m.InputAudioCachePrice != "0.0000002" || m.WebSearchPrice != "0.014" || m.InternalReasoningPrice != "0.000003" {
		t.Fatalf("pricing fields not mapped: %#v", m)
	}
	if len(m.PricingTiers) != 2 {
		t.Fatalf("want 2 valid overrides, got %#v", m.PricingTiers)
	}
	if m.PricingTiers[0].MinPromptTokens != 200000 || m.PricingTiers[0].PromptPrice != "0.000005" || m.PricingTiers[0].InputCacheReadPrice != "0.0000005" {
		t.Fatalf("tier 0 wrong: %#v", m.PricingTiers[0])
	}
	tier := m.PricingTiers[1]
	if tier.UTCStart == nil || *tier.UTCStart != 1630 || tier.UTCEnd == nil || *tier.UTCEnd != 30 || len(tier.UTCDays) != 1 || tier.UTCDays[0] != "monday" || tier.PromptPrice != "0.0000005" {
		t.Fatalf("time tier wrong: %#v", tier)
	}
	if got[0].RequestPrice == "" {
		t.Fatal("request price missing")
	}
}

func TestCatalogPriceRejectsNegativeRouterPrice(t *testing.T) {
	raw := []byte(`{"data":[{"id":"auto","pricing":{"prompt":"-1","completion":"-1"}}]}`)
	got, err := parseModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PromptPrice != "" || got[0].CompletionPrice != "" {
		t.Fatalf("-1 router pricing should stay unset: %#v", got)
	}
}

func TestParseOpenRouterSpeechVoices(t *testing.T) {
	raw := []byte(`{"data":[
		{"id":"openai/gpt-4o-mini-tts",
		 "output_modalities":[{"type":"speech","supported_parameters":{"voice":{"type":"enum","values":["alloy","coral"," alloy "]}}}],
		 "endpoints":[{"output_modalities":[{"supported_parameters":{"voice":{"values":["alloy","sage"]}}}]}]},
		{"id":"elevenlabs/eleven-v3","voice":{"type":"enum","values":["george","sarah"]}},
		{"id":"silent","output_modalities":[{"type":"speech"}]}
	]}`)
	got := parseOpenRouterSpeechVoices(raw)
	if len(got) != 2 {
		t.Fatalf("voices = %#v", got)
	}
	if strings.Join(got["openai/gpt-4o-mini-tts"], ",") != "alloy,coral,sage" {
		t.Fatalf("openai voices = %#v", got["openai/gpt-4o-mini-tts"])
	}
	if strings.Join(got["elevenlabs/eleven-v3"], ",") != "george,sarah" {
		t.Fatalf("elevenlabs voices = %#v", got["elevenlabs/eleven-v3"])
	}
}

func TestOpenRouterCatalogAttachesSpeechVoices(t *testing.T) {
	var gotVoicePath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini-tts","architecture":{"input_modalities":["text"],"output_modalities":["speech"]}},{"id":"openai/gpt-4o-mini-tts:floor"}]}`))
		case "/v1/audio/speech/models":
			gotVoicePath = r.URL.Path
			_, _ = w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini-tts","output_modalities":[{"type":"speech","supported_parameters":{"voice":{"type":"enum","values":["alloy","coral"]}}}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	got, err := fetchProviderModelCatalog(context.Background(), srv.URL+"/v1", "tok", "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if gotVoicePath != "/v1/audio/speech/models" {
		t.Fatalf("voices path %q", gotVoicePath)
	}
	if len(got) != 2 {
		t.Fatalf("%#v", got)
	}
	for _, m := range got {
		if strings.Join(m.Voices, ",") != "alloy,coral" || m.DefaultVoice != "alloy" {
			t.Fatalf("model %s voices=%#v default=%q", m.ID, m.Voices, m.DefaultVoice)
		}
	}
}
