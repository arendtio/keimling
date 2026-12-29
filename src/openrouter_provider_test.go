package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRouterProviderPinInRequestBody(t *testing.T) {
	var sent map[string]any
	capture := func(reply string) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			data, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(data, &body); err != nil {
				t.Fatal(err)
			}
			sent = body
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
		})}
	}
	pinned := func(c *Client) {
		c.OpenRouterProvider = "groq"
		_, err := c.Respond(context.Background(), "vendor/model", "low", nil, false, false, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	wantProvider := map[string]any{"only": []any{"groq"}, "allow_fallbacks": false}

	// Responses API on OpenRouter carries the pin.
	c := NewClient("k")
	c.BaseURL = "https://openrouter.ai/api/v1"
	c.HTTP = capture(`{"status":"completed","output":[]}`)
	pinned(c)
	if got, ok := sent["provider"].(map[string]any); !ok || len(got) != 2 || got["allow_fallbacks"] != false {
		t.Fatalf("want %#v got %#v", wantProvider, got)
	}
	if only, _ := sent["provider"].(map[string]any)["only"].([]any); len(only) != 1 || only[0] != "groq" {
		t.Fatalf("provider=%#v", sent["provider"])
	}

	// Chat Completions on OpenRouter carries the pin too.
	c = NewClient("k")
	c.BaseURL = "https://openrouter.ai/api/v1/chat/completions"
	c.HTTP = capture(`{"choices":[{"message":{"content":"ok"}}]}`)
	pinned(c)
	if sent["provider"] == nil {
		t.Fatalf("missing provider in chat completions body")
	}

	// OpenRouter without a pin sends no provider object.
	c = NewClient("k")
	c.BaseURL = "https://openrouter.ai/api/v1"
	c.HTTP = capture(`{"status":"completed","output":[]}`)
	if _, err := c.Respond(context.Background(), "vendor/model", "low", nil, false, false, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := sent["provider"]; ok {
		t.Fatalf("unexpected provider: %#v", sent["provider"])
	}

	// Another endpoint ignores the pin even when set.
	c = NewClient("k")
	c.BaseURL = "https://api.openai.com/v1"
	c.OpenRouterProvider = "groq"
	c.HTTP = capture(`{"status":"completed","output":[]}`)
	if _, err := c.Respond(context.Background(), "vendor/model", "low", nil, false, false, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := sent["provider"]; ok {
		t.Fatalf("provider sent to non-openrouter endpoint: %#v", sent["provider"])
	}
}

func TestOpenRouterProviderFieldPlumbing(t *testing.T) {
	m, err := normalizeProviderModel(providerModel{ID: "m1", OpenRouterProvider: "  Groq  "})
	if err != nil || m.OpenRouterProvider != "groq" {
		t.Fatalf("normalize: %+v %v", m, err)
	}
	out := publicModelProviders([]modelProvider{{
		ID: "p1", Name: "OR", BaseURL: "https://openrouter.ai/api/v1", ActiveModelID: "m1",
		Models: []providerModel{m},
	}})
	models, _ := out[0]["models"].([]map[string]any)
	if len(models) != 1 || models[0]["openrouter_provider"] != "groq" {
		t.Fatalf("public model: %#v", out[0]["models"])
	}

	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "OR", BaseURL: "https://openrouter.ai/api/v1", ActiveModelID: "m1",
			Models: []providerModel{{ID: "m1", OpenRouterProvider: "groq"}, {ID: "m2"}},
		}},
	})
	a := &Agent{
		Cfg:    Config{Model: "m1", Reasoning: "medium", ConfigPath: cfgPath},
		Client: &Client{BaseURL: "https://openrouter.ai/api/v1"},
	}
	if got := a.effectiveChatTarget(); got.OpenRouterProvider != "groq" {
		t.Fatalf("chat target pin=%q", got.OpenRouterProvider)
	}
	side := a.modelClient("m2")
	if side == nil || side.OpenRouterProvider != "" {
		t.Fatalf("model without pin inherited one: %+v", side)
	}
	side = a.modelClient("m1")
	if side == nil || side.OpenRouterProvider != "groq" {
		t.Fatalf("model client lost pin: %+v", side)
	}
	a.withChatEndpoint(func(string, string) {})
	if a.Client.OpenRouterProvider != "" {
		t.Fatalf("withChatEndpoint did not restore pin: %q", a.Client.OpenRouterProvider)
	}
}
