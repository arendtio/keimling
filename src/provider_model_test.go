package main

import (
	"strings"
	"testing"
)

func TestEnsureProviderModelsMigratesLegacy(t *testing.T) {
	p := modelProvider{Model: "acme/x", Reasoning: "high"}
	p.ensureProviderModels()
	if len(p.Models) != 1 || p.Models[0].ID != "acme/x" {
		t.Fatalf("models=%#v", p.Models)
	}
	if p.ActiveModelID != "acme/x" {
		t.Fatalf("active=%q", p.ActiveModelID)
	}
	if p.Model != "acme/x" || p.Reasoning != "high" {
		t.Fatalf("legacy sync: %#v", p)
	}
}

func TestEnsureProviderModelsActiveWins(t *testing.T) {
	p := modelProvider{
		Models: []providerModel{
			{ID: "a", ContextLimit: 8000},
			{ID: "b", ContextLimit: 128000, Reasoning: "low"},
		},
		ActiveModelID: "b",
		Model:         "a",
	}
	p.ensureProviderModels()
	if p.Model != "b" || p.Reasoning != "low" {
		t.Fatalf("sync: model=%q reasoning=%q", p.Model, p.Reasoning)
	}
	m := p.activeModel()
	if m == nil || m.ContextLimit != 128000 {
		t.Fatalf("active model: %#v", m)
	}
}

func TestDetectProviderKindOpenCode(t *testing.T) {
	cases := []struct{ base, kind, want string }{
		{"https://opencode.ai/inference/openai/v1", "", "opencode"},
		{"https://opencode.ai/inference/anthropic/v1", "auto", "opencode"},
		{"https://opencode.ai/inference/v1", "openai", "openai"},
		{"https://openrouter.ai/api/v1", "", "openrouter"},
		{"http://localhost:8080/v1", "", "local"},
	}
	for _, c := range cases {
		if got := detectProviderKind(c.base, c.kind); got != c.want {
			t.Fatalf("%s kind=%q: %s want %s", c.base, c.kind, got, c.want)
		}
	}
}

func TestDetectProviderKind(t *testing.T) {
	cases := []struct {
		url, kind, want string
	}{
		{"https://openrouter.ai/api/v1", "auto", "openrouter"},
		{"https://api.openai.com/v1", "auto", "openai"},
		{"http://127.0.0.1:4000/v1", "auto", "local"},
		{"https://proxy.example/v1", "litellm", "litellm"},
		{"https://openrouter.ai/api/v1", "openai", "openai"},
	}
	for _, tc := range cases {
		if got := detectProviderKind(tc.url, tc.kind); got != tc.want {
			t.Fatalf("%s/%s: got %q want %q", tc.url, tc.kind, got, tc.want)
		}
	}
}

func TestEstimateSessionUSD(t *testing.T) {
	m := &providerModel{modelPriceFields: modelPriceFields{PromptPrice: "0.001", CompletionPrice: "0.002"}}
	usd, ok := estimateSessionUSD(1000, 500, m)
	if !ok || usd == nil {
		t.Fatal("expected estimate")
	}
	want := 1000*0.001 + 500*0.002
	if *usd != want {
		t.Fatalf("got %v want %v", *usd, want)
	}
	if _, ok := estimateSessionUSD(10, 10, &providerModel{}); ok {
		t.Fatal("unpriced should be false")
	}
}

func TestFindProviderModelMatchesVariantBase(t *testing.T) {
	providers := []modelProvider{{
		ID: "or", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1",
		ActiveModelID: "google/gemini-nano-banana-3:floor",
		Models:        []providerModel{{ID: "google/gemini-nano-banana-3:floor", GeneratesImages: true}},
	}}
	p, m := findProviderModel(providers, "google/gemini-nano-banana-3", "or")
	if p == nil || m == nil || m.ID != "google/gemini-nano-banana-3:floor" {
		t.Fatalf("p=%#v m=%#v", p, m)
	}
	if stripModelVariant("meta/llama-3:free") != "meta/llama-3" {
		t.Fatal("free variant not stripped")
	}
	if stripModelVariant("llama3:8b") != "llama3:8b" {
		t.Fatal("non-routing colon must stay")
	}
}

func TestPublicModelProvidersIncludesModels(t *testing.T) {
	out := publicModelProviders([]modelProvider{{
		ID: "1", Name: "N", BaseURL: "https://openrouter.ai/api/v1", APIKey: "secret",
		Kind: "auto", ActiveModelID: "m1",
		Models: []providerModel{{ID: "m1", ContextLimit: 64000, modelPriceFields: modelPriceFields{PromptPrice: "0.1"}, GeneratesImages: true, Delegate: boolPtr(true), Endpoints: []string{"/api/v1/chat/completions"}, Voices: []string{"alloy", "coral"}, DefaultVoice: "coral"}},
	}})
	if len(out) != 1 {
		t.Fatal(out)
	}
	if out[0]["api_key_set"] != true {
		t.Fatal(out[0])
	}
	models, ok := out[0]["models"].([]map[string]any)
	if !ok || len(models) != 1 || models[0]["id"] != "m1" {
		t.Fatalf("models=%#v", out[0]["models"])
	}
	if models[0]["generates_images"] != true || models[0]["delegate"] != true || models[0]["flags_set"] != true {
		t.Fatalf("generation flags missing: %#v", models[0])
	}
	if eps, ok := models[0]["endpoints"].([]string); !ok || len(eps) != 1 || eps[0] != "/api/v1/chat/completions" {
		t.Fatalf("endpoints missing: %#v", models[0])
	}
	if voices, ok := models[0]["voices"].([]string); !ok || strings.Join(voices, ",") != "alloy,coral" || models[0]["default_voice"] != "coral" {
		t.Fatalf("voices missing: %#v", models[0])
	}
	if out[0]["resolved_kind"] != "openrouter" {
		t.Fatalf("resolved_kind=%v", out[0]["resolved_kind"])
	}
}

func TestNormalizeProviderModelCleansVoices(t *testing.T) {
	got, err := normalizeProviderModel(providerModel{
		ID:           "speech-model",
		Voices:       []string{" coral ", "alloy", "coral", ""},
		DefaultVoice: " coral ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Voices) != 2 || got.Voices[0] != "coral" || got.Voices[1] != "alloy" {
		t.Fatalf("voices = %#v", got.Voices)
	}
	if got.DefaultVoice != "coral" {
		t.Fatalf("default_voice = %q", got.DefaultVoice)
	}
}
