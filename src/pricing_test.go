package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func usdClose(got, want float64) bool {
	return math.Abs(got-want) < 1e-12
}

func TestPriceUsageFixedRequestFee(t *testing.T) {
	m := &providerModel{ID: "google/lyria-4", modelPriceFields: modelPriceFields{PromptPrice: "0", CompletionPrice: "0", RequestPrice: "0.1"}}
	usd, ok := priceUsage(usageInfo{Requests: 1}, m, time.Now().UTC())
	if !ok || !usdClose(usd, 0.1) {
		t.Fatalf("usd=%v ok=%v, want 0.1 true", usd, ok)
	}
	if _, ok := priceUsage(usageInfo{Requests: 1}, &providerModel{}, time.Now().UTC()); ok {
		t.Fatal("a model without prices must stay unpriced")
	}
}

func TestPriceUsageAllCategories(t *testing.T) {
	m := &providerModel{
		modelPriceFields: modelPriceFields{
			PromptPrice:            "0.000001",
			CompletionPrice:        "0.000002",
			RequestPrice:           "0.001",
			InputCacheReadPrice:    "0.0000001",
			InputCacheWritePrice:   "0.0000005",
			InputCacheWrite1hPrice: "0.000001",
			InputAudioCachePrice:   "0.0000002",
			ImageTokenPrice:        "0.0000003",
			AudioPrice:             "0.0000004",
			ImageOutputPrice:       "0.00001",
			AudioOutputPrice:       "0.00002",
			InternalReasoningPrice: "0.000003",
			WebSearchPrice:         "0.01",
		},
	}
	u := usageInfo{
		Requests:           1,
		InputTokens:        1000,
		OutputTokens:       500,
		CachedReadTokens:   100,
		CacheWriteTokens:   50,
		CacheWrite1hTokens: 20,
		AudioCacheTokens:   10,
		ImageInputTokens:   40,
		AudioInputTokens:   30,
		ImageOutputTokens:  100,
		AudioOutputTokens:  50,
		ReasoningTokens:    80,
		WebSearchRequests:  2,
	}
	usd, ok := priceUsage(u, m, time.Now().UTC())
	if !ok {
		t.Fatal("expected priced usage")
	}
	want := 0.001 + // request
		0.000770 + 0.000002 + 0.000020 + 0.000025 + 0.000009 + 0.000012 + 0.000008 + // input buckets (audio cache is carved out of cache-read and audio input)
		0.001 + 0.001 + 0.000240 + 0.000540 + // output buckets
		0.02 // web searches
	if !usdClose(usd, want) {
		t.Fatalf("usd=%v want %v", usd, want)
	}
}

func TestPriceUsageSpecializedPricesFallBackToBase(t *testing.T) {
	m := &providerModel{modelPriceFields: modelPriceFields{PromptPrice: "0.000001", CompletionPrice: "0.000002"}}
	u := usageInfo{
		Requests:          1,
		InputTokens:       100,
		OutputTokens:      100,
		CachedReadTokens:  10,
		ImageInputTokens:  20,
		AudioOutputTokens: 30,
		ReasoningTokens:   40,
	}
	usd, ok := priceUsage(u, m, time.Now().UTC())
	if !ok {
		t.Fatal("expected priced usage")
	}
	want := 100*0.000001 + 100*0.000002
	if !usdClose(usd, want) {
		t.Fatalf("usd=%v want %v", usd, want)
	}
}

func TestPriceUsagePrefersProviderCost(t *testing.T) {
	cost := 0.42
	m := &providerModel{modelPriceFields: modelPriceFields{PromptPrice: "0.000001", CompletionPrice: "0.000002"}}
	usd, ok := priceUsage(usageInfo{Requests: 1, InputTokens: 1000, OutputTokens: 1000, ProviderCostUSD: &cost}, m, time.Now().UTC())
	if !ok || usd != 0.42 {
		t.Fatalf("usd=%v ok=%v want provider cost 0.42", usd, ok)
	}
}

func TestPriceUsageTierSelection(t *testing.T) {
	m := &providerModel{
		modelPriceFields: modelPriceFields{
			PromptPrice:     "0.000001",
			CompletionPrice: "0.000002",
		},
		PricingTiers: []modelPriceTier{
			{MinPromptTokens: 1000, modelPriceFields: modelPriceFields{PromptPrice: "0.000004", CompletionPrice: "0.000008"}},
			{MinPromptTokens: 500, modelPriceFields: modelPriceFields{PromptPrice: "0.000003", CompletionPrice: "0.000006"}},
		},
	}
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	// Exactly at the lower threshold: strictly greater is required, so base applies.
	usd, ok := priceUsage(usageInfo{Requests: 1, InputTokens: 500, OutputTokens: 100}, m, at)
	if !ok || !usdClose(usd, 500*0.000001+100*0.000002) {
		t.Fatalf("threshold at 500: usd=%v ok=%v", usd, ok)
	}
	// Above the lower threshold the 500 tier applies.
	usd, ok = priceUsage(usageInfo{Requests: 1, InputTokens: 600, OutputTokens: 100}, m, at)
	want := 600*0.000003 + 100*0.000006
	if !ok || !usdClose(usd, want) {
		t.Fatalf("threshold 600: usd=%v want %v ok=%v", usd, want, ok)
	}
	// Above the higher threshold the highest matching min_prompt_tokens override wins.
	usd, ok = priceUsage(usageInfo{Requests: 1, InputTokens: 1001, OutputTokens: 100}, m, at)
	want = 1001*0.000004 + 100*0.000008
	if !ok || !usdClose(usd, want) {
		t.Fatalf("threshold above 1000: usd=%v want %v ok=%v", usd, want, ok)
	}
}

func TestPriceUsageTimeWindowTier(t *testing.T) {
	start, end := 1630, 30
	weekday := []string{"monday", "tuesday", "wednesday", "thursday", "friday"}
	m := &providerModel{
		modelPriceFields: modelPriceFields{
			PromptPrice:     "0.000001",
			CompletionPrice: "0.000002",
		},
		PricingTiers: []modelPriceTier{{
			UTCStart: &start, UTCEnd: &end, UTCDays: weekday,
			modelPriceFields: modelPriceFields{PromptPrice: "0.0000005", CompletionPrice: "0.000001"},
		}},
	}
	inside := time.Date(2026, 6, 1, 17, 0, 0, 0, time.UTC) // Monday 17:00 UTC
	usd, ok := priceUsage(usageInfo{Requests: 1, InputTokens: 1000, OutputTokens: 100}, m, inside)
	if !ok || !usdClose(usd, 1000*0.0000005+100*0.000001) {
		t.Fatalf("inside window: usd=%v ok=%v", usd, ok)
	}
	outside := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	usd, ok = priceUsage(usageInfo{Requests: 1, InputTokens: 1000, OutputTokens: 100}, m, outside)
	if !ok || !usdClose(usd, 1000*0.000001+100*0.000002) {
		t.Fatalf("outside window: usd=%v ok=%v", usd, ok)
	}
	saturday := time.Date(2026, 6, 6, 17, 0, 0, 0, time.UTC)
	usd, ok = priceUsage(usageInfo{Requests: 1, InputTokens: 1000, OutputTokens: 100}, m, saturday)
	if !ok || !usdClose(usd, 1000*0.000001+100*0.000002) {
		t.Fatalf("weekday condition: usd=%v ok=%v", usd, ok)
	}
}

func TestRecordModelSpendFixedRequestAndProviderCost(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := `{"model_providers":[{"id":"or","name":"OpenRouter","base_url":"https://openrouter.ai/api/v1","kind":"openrouter","models":[{"id":"google/lyria-4","request_price":"0.1"},{"id":"vendor/model","prompt_price":"0.000001","completion_price":"0.000002"}]}]}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := spendConfigFile
	spendConfigFile = cfgPath
	defer func() { spendConfigFile = prev }()

	recordModelSpend(dir, spendRecord{Time: "2026-03-01T00:00:00Z", Model: "google/lyria-4", Requests: 1})
	cost := 0.5
	recordModelSpend(dir, spendRecord{Time: "2026-03-01T00:01:00Z", Model: "vendor/model", Requests: 1, InputTokens: 1000, OutputTokens: 100, ProviderCostUSD: &cost})
	recs := readSpendRecords(dir)
	if len(recs) != 2 {
		t.Fatalf("want 2 records, got %d: %+v", len(recs), recs)
	}
	if !recs[0].Priced || recs[0].USD == nil || !usdClose(*recs[0].USD, 0.1) || recs[0].CostSource != "estimated" {
		t.Fatalf("request-priced record wrong: %+v", recs[0])
	}
	if !recs[1].Priced || recs[1].USD == nil || !usdClose(*recs[1].USD, 0.5) || recs[1].CostSource != "provider" {
		t.Fatalf("provider-cost record wrong: %+v", recs[1])
	}
}

func TestUsageConverters(t *testing.T) {
	chat := chatUsageToUsage(chatUsageDetails{
		PromptTokens:     1000,
		CompletionTokens: 200,
		PromptTokensDetails: struct {
			CachedTokens            int64 `json:"cached_tokens"`
			CacheWriteTokens        int64 `json:"cache_write_tokens"`
			CacheWriteTokensDetails struct {
				TTL1hTokens  int64 `json:"ttl_1h_tokens"`
				TTL12hTokens int64 `json:"ttl_12h_tokens"`
				TTL30mTokens int64 `json:"ttl_30m_tokens"`
				TTL5mTokens  int64 `json:"ttl_5m_tokens"`
			} `json:"cache_write_tokens_details"`
			AudioTokens       int64 `json:"audio_tokens"`
			ImageTokens       int64 `json:"image_tokens"`
			VideoTokens       int64 `json:"video_tokens"`
			FileTokens        int64 `json:"file_tokens"`
			AudioCacheTokens  int64 `json:"audio_cache_tokens"`
			CachedAudioTokens int64 `json:"cached_audio_tokens"`
		}{CachedTokens: 300, CacheWriteTokens: 100, AudioTokens: 20, ImageTokens: 30},
		CompletionTokensDetails: struct {
			ReasoningTokens int64 `json:"reasoning_tokens"`
			AudioTokens     int64 `json:"audio_tokens"`
			ImageTokens     int64 `json:"image_tokens"`
		}{ReasoningTokens: 50, AudioTokens: 10, ImageTokens: 5},
		Cost: func() *float64 { v := 0.25; return &v }(),
	})
	if chat.InputTokens != 1000 || chat.CachedReadTokens != 300 || chat.CacheWriteTokens != 100 ||
		chat.AudioInputTokens != 20 || chat.ImageInputTokens != 30 ||
		chat.ReasoningTokens != 50 || chat.AudioOutputTokens != 10 || chat.ImageOutputTokens != 5 ||
		chat.ProviderCostUSD == nil || *chat.ProviderCostUSD != 0.25 || chat.Requests != 1 {
		t.Fatalf("chat usage conversion wrong: %+v", chat)
	}

	msg := messagesUsageToUsage(messagesUsageDetails{
		InputTokens:              100,
		OutputTokens:             20,
		CacheCreationInputTokens: 60,
		CacheReadInputTokens:     40,
		CacheCreation:            &anthropicCacheCreation{Ephemeral5mInputTokens: 40, Ephemeral1hInputTokens: 20},
		ServerToolUse:            &serverToolUseUsage{WebSearchRequests: 2},
	})
	if msg.InputTokens != 200 || msg.CachedReadTokens != 40 || msg.CacheWriteTokens != 40 || msg.CacheWrite1hTokens != 20 || msg.WebSearchRequests != 2 {
		t.Fatalf("messages usage conversion wrong: %+v", msg)
	}

	gem := geminiUsageToUsage(geminiUsageMetadata{
		PromptTokenCount:        100,
		CandidatesTokenCount:    30,
		CachedContentTokenCount: 10,
		ThoughtsTokenCount:      20,
		PromptTokensDetails:     []geminiModalityTokens{{Modality: "IMAGE", TokenCount: 7}, {Modality: "AUDIO", TokenCount: 5}},
		CandidatesTokensDetails: []geminiModalityTokens{{Modality: "AUDIO", TokenCount: 4}},
		CacheTokensDetails:      []geminiModalityTokens{{Modality: "AUDIO", TokenCount: 2}},
	})
	if gem.InputTokens != 100 || gem.OutputTokens != 50 || gem.CachedReadTokens != 10 || gem.ReasoningTokens != 20 ||
		gem.ImageInputTokens != 7 || gem.AudioInputTokens != 5 || gem.AudioOutputTokens != 4 || gem.AudioCacheTokens != 2 {
		t.Fatalf("gemini usage conversion wrong: %+v", gem)
	}
}
