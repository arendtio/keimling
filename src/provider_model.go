package main

import (
	"errors"
	"strings"
)

// providerModel is a manually curated model favorite on a provider.
type providerModel struct {
	ID              string `json:"id"`
	Name            string `json:"name,omitempty"`
	ContextLimit    int    `json:"context_limit,omitempty"`
	Reasoning       string `json:"reasoning,omitempty"`
	PromptPrice     string `json:"prompt_price,omitempty"`     // USD per input token (OpenRouter-style string)
	CompletionPrice string `json:"completion_price,omitempty"` // USD per output token
	// Full pricing schema. Empty strings mean "not configured"; "0" means free.
	// Token prices are USD per token, matches OpenRouter's /models pricing.
	RequestPrice           string           `json:"request_price,omitempty"`              // USD per API request
	InputCacheReadPrice    string           `json:"input_cache_read_price,omitempty"`     // USD per cached input token read
	InputCacheWritePrice   string           `json:"input_cache_write_price,omitempty"`    // USD per cache-write token (5m/default)
	InputCacheWrite1hPrice string           `json:"input_cache_write_1h_price,omitempty"` // USD per 1h cache-write token
	InputAudioCachePrice   string           `json:"input_audio_cache_price,omitempty"`    // USD per cached audio input token
	ImagePrice             string           `json:"image_price,omitempty"`                // USD per input image
	ImageTokenPrice        string           `json:"image_token_price,omitempty"`          // USD per image token
	ImageOutputPrice       string           `json:"image_output_price,omitempty"`         // USD per output image
	ImageRequestPrice      string           `json:"image_request_price,omitempty"`        // USD per image-route request
	AudioPrice             string           `json:"audio_price,omitempty"`                // USD per audio input token
	AudioOutputPrice       string           `json:"audio_output_price,omitempty"`         // USD per audio output token
	WebSearchPrice         string           `json:"web_search_price,omitempty"`           // USD per web search
	InternalReasoningPrice string           `json:"internal_reasoning_price,omitempty"`   // USD per internal reasoning token
	PricingTiers           []modelPriceTier `json:"pricing_tiers,omitempty"`
	SeesImages             bool             `json:"sees_images,omitempty"`
	HearsAudio             bool             `json:"hears_audio,omitempty"`
	UseImages              *bool            `json:"use_images,omitempty"` // nil means on when SeesImages
	UseAudio               *bool            `json:"use_audio,omitempty"`
	Instructions           string           `json:"instructions,omitempty"`
	Transcribes            bool             `json:"transcribes,omitempty"`
	Speaks                 bool             `json:"speaks,omitempty"`
	Realtime               bool             `json:"realtime,omitempty"`
	// Generation capabilities and delegate allow-list opt-in.
	GeneratesImages bool  `json:"generates_images,omitempty"`
	GeneratesVideo  bool  `json:"generates_video,omitempty"`
	GeneratesAudio  bool  `json:"generates_audio,omitempty"`
	Delegate        *bool `json:"delegate,omitempty"`
	// FlagsSet marks a model saved with the capability checkboxes. Older saved
	// models lack it, so Settings can warn instead of guessing from the id.
	FlagsSet bool `json:"flags_set,omitempty"`
	// Endpoints is the provider catalog's endpoint list for this model.
	Endpoints []string `json:"endpoints,omitempty"`
	// BaseURL overrides the provider endpoint for this model only. It also
	// selects the wire format: ".../anthropic/v1" talks Messages, a
	// ".../google/v1beta" URL talks Gemini, "/chat/completions" talks Chat
	// Completions, anything else the Responses API.
	BaseURL string `json:"base_url,omitempty"`
}

// modelPriceTier is one conditional OpenRouter pricing override. Empty price
// fields inherit the base model price.
type modelPriceTier struct {
	MinPromptTokens        int      `json:"min_prompt_tokens,omitempty"`
	UTCStart               *int     `json:"utc_start,omitempty"`
	UTCEnd                 *int     `json:"utc_end,omitempty"`
	UTCDays                []string `json:"utc_days,omitempty"`
	PromptPrice            string   `json:"prompt_price,omitempty"`
	CompletionPrice        string   `json:"completion_price,omitempty"`
	RequestPrice           string   `json:"request_price,omitempty"`
	InputCacheReadPrice    string   `json:"input_cache_read_price,omitempty"`
	InputCacheWritePrice   string   `json:"input_cache_write_price,omitempty"`
	InputCacheWrite1hPrice string   `json:"input_cache_write_1h_price,omitempty"`
	InputAudioCachePrice   string   `json:"input_audio_cache_price,omitempty"`
	ImagePrice             string   `json:"image_price,omitempty"`
	ImageTokenPrice        string   `json:"image_token_price,omitempty"`
	ImageOutputPrice       string   `json:"image_output_price,omitempty"`
	ImageRequestPrice      string   `json:"image_request_price,omitempty"`
	AudioPrice             string   `json:"audio_price,omitempty"`
	AudioOutputPrice       string   `json:"audio_output_price,omitempty"`
	WebSearchPrice         string   `json:"web_search_price,omitempty"`
	InternalReasoningPrice string   `json:"internal_reasoning_price,omitempty"`
}

// hasPricing reports whether any price field is configured. A model with no
// price fields stays unpriced instead of being recorded as a free call.
func (m providerModel) hasPricing() bool {
	for _, s := range []string{
		m.PromptPrice, m.CompletionPrice, m.RequestPrice,
		m.InputCacheReadPrice, m.InputCacheWritePrice, m.InputCacheWrite1hPrice, m.InputAudioCachePrice,
		m.ImagePrice, m.ImageTokenPrice, m.ImageOutputPrice, m.ImageRequestPrice,
		m.AudioPrice, m.AudioOutputPrice, m.WebSearchPrice, m.InternalReasoningPrice,
	} {
		if _, ok := parseUSDPerToken(s); ok {
			return true
		}
	}
	for _, t := range m.PricingTiers {
		if tierHasPricing(t) {
			return true
		}
	}
	return false
}

func tierHasPricing(t modelPriceTier) bool {
	for _, s := range []string{
		t.PromptPrice, t.CompletionPrice, t.RequestPrice,
		t.InputCacheReadPrice, t.InputCacheWritePrice, t.InputCacheWrite1hPrice, t.InputAudioCachePrice,
		t.ImagePrice, t.ImageTokenPrice, t.ImageOutputPrice, t.ImageRequestPrice,
		t.AudioPrice, t.AudioOutputPrice, t.WebSearchPrice, t.InternalReasoningPrice,
	} {
		if _, ok := parseUSDPerToken(s); ok {
			return true
		}
	}
	return false
}

func normalizePriceTier(t modelPriceTier) modelPriceTier {
	t.PromptPrice = strings.TrimSpace(t.PromptPrice)
	t.CompletionPrice = strings.TrimSpace(t.CompletionPrice)
	t.RequestPrice = strings.TrimSpace(t.RequestPrice)
	t.InputCacheReadPrice = strings.TrimSpace(t.InputCacheReadPrice)
	t.InputCacheWritePrice = strings.TrimSpace(t.InputCacheWritePrice)
	t.InputCacheWrite1hPrice = strings.TrimSpace(t.InputCacheWrite1hPrice)
	t.InputAudioCachePrice = strings.TrimSpace(t.InputAudioCachePrice)
	t.ImagePrice = strings.TrimSpace(t.ImagePrice)
	t.ImageTokenPrice = strings.TrimSpace(t.ImageTokenPrice)
	t.ImageOutputPrice = strings.TrimSpace(t.ImageOutputPrice)
	t.ImageRequestPrice = strings.TrimSpace(t.ImageRequestPrice)
	t.AudioPrice = strings.TrimSpace(t.AudioPrice)
	t.AudioOutputPrice = strings.TrimSpace(t.AudioOutputPrice)
	t.WebSearchPrice = strings.TrimSpace(t.WebSearchPrice)
	t.InternalReasoningPrice = strings.TrimSpace(t.InternalReasoningPrice)
	if len(t.UTCDays) > 0 {
		cleaned := make([]string, 0, len(t.UTCDays))
		for _, d := range t.UTCDays {
			if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
				cleaned = append(cleaned, d)
			}
		}
		t.UTCDays = cleaned
	}
	return t
}

func (m providerModel) displayName() string {
	if n := strings.TrimSpace(m.Name); n != "" {
		return n
	}
	return strings.TrimSpace(m.ID)
}

// delegateAvailable keeps older saved models usable by delegate; only an
// explicit false from Settings removes a model from the delegate allow-list.
func (m providerModel) delegateAvailable() bool {
	return m.Delegate == nil || *m.Delegate
}

// stripModelVariant removes an OpenRouter routing suffix such as :floor or
// :nitro. The suffix selects priority/price routing, not a distinct model.
func stripModelVariant(id string) string {
	id = strings.TrimSpace(id)
	i := strings.LastIndex(id, ":")
	if i <= 0 {
		return id
	}
	switch strings.ToLower(strings.TrimSpace(id[i+1:])) {
	case "floor", "nitro", "free", "online", "exacto", "extended", "thinking":
		return id[:i]
	}
	return id
}

func normalizeProviderModel(m providerModel) (providerModel, error) {
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.Reasoning = strings.TrimSpace(m.Reasoning)
	m.PromptPrice = strings.TrimSpace(m.PromptPrice)
	m.CompletionPrice = strings.TrimSpace(m.CompletionPrice)
	m.RequestPrice = strings.TrimSpace(m.RequestPrice)
	m.InputCacheReadPrice = strings.TrimSpace(m.InputCacheReadPrice)
	m.InputCacheWritePrice = strings.TrimSpace(m.InputCacheWritePrice)
	m.InputCacheWrite1hPrice = strings.TrimSpace(m.InputCacheWrite1hPrice)
	m.InputAudioCachePrice = strings.TrimSpace(m.InputAudioCachePrice)
	m.ImagePrice = strings.TrimSpace(m.ImagePrice)
	m.ImageTokenPrice = strings.TrimSpace(m.ImageTokenPrice)
	m.ImageOutputPrice = strings.TrimSpace(m.ImageOutputPrice)
	m.ImageRequestPrice = strings.TrimSpace(m.ImageRequestPrice)
	m.AudioPrice = strings.TrimSpace(m.AudioPrice)
	m.AudioOutputPrice = strings.TrimSpace(m.AudioOutputPrice)
	m.WebSearchPrice = strings.TrimSpace(m.WebSearchPrice)
	m.InternalReasoningPrice = strings.TrimSpace(m.InternalReasoningPrice)
	if len(m.PricingTiers) > 0 {
		cleaned := make([]modelPriceTier, 0, len(m.PricingTiers))
		for _, t := range m.PricingTiers {
			t = normalizePriceTier(t)
			if tierHasPricing(t) {
				cleaned = append(cleaned, t)
			}
		}
		m.PricingTiers = cleaned
	}
	m.Instructions = strings.TrimSpace(m.Instructions)
	m.BaseURL = strings.TrimSpace(m.BaseURL)
	if m.ID == "" {
		return m, errors.New("model id required")
	}
	if m.ContextLimit < 0 {
		m.ContextLimit = 0
	}
	if m.Reasoning != "" {
		switch m.Reasoning {
		case "low", "medium", "high", "xhigh", "max":
		default:
			return m, errors.New("invalid model reasoning")
		}
	}
	if len(m.Endpoints) > 0 {
		cleaned := make([]string, 0, len(m.Endpoints))
		for _, ep := range m.Endpoints {
			if ep = strings.TrimSpace(ep); ep != "" {
				cleaned = append(cleaned, ep)
			}
		}
		m.Endpoints = cleaned
	}
	if m.GeneratesImages || m.GeneratesVideo || m.GeneratesAudio {
		m.FlagsSet = true
	}
	return m, nil
}

func providerModelByID(list []providerModel, id string) *providerModel {
	id = strings.TrimSpace(id)
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

// ensureProviderModels migrates legacy provider.Model into models[] when needed.
func (p *modelProvider) ensureProviderModels() {
	if p == nil {
		return
	}
	if p.Models == nil {
		p.Models = []providerModel{}
	}
	for i := range p.Models {
		if m, err := normalizeProviderModel(p.Models[i]); err == nil {
			p.Models[i] = m
		}
	}
	// Drop empty ids
	cleaned := p.Models[:0]
	for _, m := range p.Models {
		if strings.TrimSpace(m.ID) != "" {
			cleaned = append(cleaned, m)
		}
	}
	p.Models = cleaned

	legacy := strings.TrimSpace(p.Model)
	if len(p.Models) == 0 && legacy != "" {
		p.Models = []providerModel{{
			ID:        legacy,
			Reasoning: strings.TrimSpace(p.Reasoning),
		}}
	}
	active := strings.TrimSpace(p.ActiveModelID)
	if active == "" || providerModelByID(p.Models, active) == nil {
		if legacy != "" && providerModelByID(p.Models, legacy) != nil {
			p.ActiveModelID = legacy
		} else if len(p.Models) > 0 {
			p.ActiveModelID = p.Models[0].ID
		} else {
			p.ActiveModelID = ""
		}
	}
	p.syncLegacyModelFields()
}

func (p *modelProvider) syncLegacyModelFields() {
	if p == nil {
		return
	}
	m := providerModelByID(p.Models, p.ActiveModelID)
	if m == nil {
		return
	}
	p.Model = m.ID
	if r := strings.TrimSpace(m.Reasoning); r != "" {
		p.Reasoning = r
	}
}

func (p *modelProvider) activeModel() *providerModel {
	if p == nil {
		return nil
	}
	p.ensureProviderModels()
	return providerModelByID(p.Models, p.ActiveModelID)
}

func detectProviderKind(baseURL, kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "openai", "openrouter", "litellm", "local", "opencode", "auto":
		if k != "auto" {
			return k
		}
	}
	u := strings.ToLower(baseURL)
	switch {
	case strings.Contains(u, "opencode.ai"):
		return "opencode"
	case strings.Contains(u, "openrouter"):
		return "openrouter"
	case strings.Contains(u, "litellm"):
		return "litellm"
	case strings.Contains(u, "127.0.0.1") || strings.Contains(u, "localhost") || strings.Contains(u, "::1"):
		return "local"
	default:
		return "openai"
	}
}
