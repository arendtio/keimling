package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Claude reuses a cached prefix only where a breakpoint sits, so the tools, the
// system prompt and the newest turn must carry one.
func TestMessagesRequestCarriesCacheBreakpoints(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"message","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":3,"output_tokens":1}}`)
	}))
	defer srv.Close()
	c := NewClient("key")
	c.BaseURL = srv.URL + "/anthropic/v1"
	tools := []map[string]any{{"name": "exec", "description": "run", "parameters": map[string]any{"type": "object"}}}
	if _, err := c.respondMessages(context.Background(), "claude-opus-5", "be brief", testHistory(), tools); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		System   []map[string]any `json:"system"`
		Tools    []map[string]any `json:"tools"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.System) == 0 || sent.System[0]["cache_control"] == nil {
		t.Fatalf("system without breakpoint: %s", body)
	}
	if len(sent.Tools) == 0 || sent.Tools[len(sent.Tools)-1]["cache_control"] == nil {
		t.Fatalf("tools without breakpoint: %s", body)
	}
	last, _ := json.Marshal(sent.Messages[len(sent.Messages)-1])
	if !strings.Contains(string(last), "cache_control") {
		t.Fatalf("newest turn without breakpoint: %s", last)
	}
}

func TestPromptCacheKeyIsStablePerPrefix(t *testing.T) {
	same := promptCacheKey("gpt-5", "instructions")
	if same != promptCacheKey("gpt-5", "instructions") || len(same) != 32 {
		t.Fatalf("key = %q", same)
	}
	if same == promptCacheKey("gpt-5", "other instructions") {
		t.Fatal("a different prefix shares the cache entry")
	}
	if !documentsPromptCacheKey("https://api.openai.com/v1") || documentsPromptCacheKey("http://localhost:8080/v1") {
		t.Fatal("cache key is sent to endpoints that may reject it")
	}
}

func TestPrewarmFillsTheCacheOnceForTheMessagesFamily(t *testing.T) {
	var calls int
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"message","content":[{"type":"text","text":""}]}`)
	}))
	defer srv.Close()
	a := &Agent{Cfg: Config{Model: "claude-opus-5"}, Client: NewClient("key")}
	a.Client.BaseURL = srv.URL + "/anthropic/v1"
	a.prewarmPromptCache()
	a.prewarmPromptCache()
	if calls != 1 {
		t.Fatalf("prewarm sent %d requests, want 1", calls)
	}
	var sent struct {
		MaxTokens int              `json:"max_tokens"`
		System    []map[string]any `json:"system"`
		Messages  []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatal(err)
	}
	// A zero-token request reads the prompt into the cache without answering.
	if sent.MaxTokens != 0 || len(sent.System) == 0 || sent.System[0]["cache_control"] == nil || len(sent.Messages) == 0 {
		t.Fatalf("warm request: %s", body)
	}
}
