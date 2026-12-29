package main

import (
	"strings"
)

// modelProvider is a saved LLM endpoint profile in config.json.
type modelProvider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key,omitempty"`
	// ManagementKey reads the account total. It is not sent with chat calls.
	ManagementKey string          `json:"management_key,omitempty"`
	Kind          string          `json:"kind,omitempty"` // auto|openai|openrouter|litellm|opencode|local
	Models        []providerModel `json:"models,omitempty"`
	ActiveModelID string          `json:"active_model_id,omitempty"`
	// Legacy single-model fields; mirrored from ActiveModelID for older clients.
	Model     string `json:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
}

func newModelProviderID() string {
	return newStampedID("provider")
}

// legacyProviderConfigured reports a saved endpoint from before model_providers
// existed. A default OpenAI URL and a default model name alone are not one:
// those are process defaults, and an empty list must stay empty.
func legacyProviderConfigured(fc *fileConfig) bool {
	if fc == nil {
		return false
	}
	if strings.TrimSpace(fc.API.Key) != "" || strings.TrimSpace(fc.API.KeyFile) != "" {
		return true
	}
	base := strings.TrimRight(strings.TrimSpace(fc.API.BaseURL), "/")
	return base != "" && base != defaultBaseURL
}

// seedOpenAIProvider adds an OpenAI provider from a key only when nothing is configured.
func seedOpenAIProvider(fc *fileConfig, key string) bool {
	key = strings.TrimSpace(key)
	if fc == nil || key == "" || len(fc.ModelProviders) > 0 || legacyProviderConfigured(fc) {
		return false
	}
	id := newModelProviderID()
	fc.ModelProviders = []modelProvider{{
		ID:      id,
		Name:    "OpenAI",
		BaseURL: defaultBaseURL,
		APIKey:  key,
		Kind:    "openai",
	}}
	fc.ActiveModelProviderID = id
	return true
}

func (fc *fileConfig) ensureModelProviders() {
	if fc.ModelProviders == nil {
		fc.ModelProviders = []modelProvider{}
	}
	if len(fc.ModelProviders) == 0 && legacyProviderConfigured(fc) {
		base := strings.TrimSpace(fc.API.BaseURL)
		if base == "" {
			base = defaultBaseURL
		}
		name := "Default"
		if strings.Contains(base, "openrouter") {
			name = "OpenRouter"
		} else if strings.Contains(base, "openai.com") {
			name = "OpenAI"
		}
		id := newModelProviderID()
		fc.ModelProviders = []modelProvider{{
			ID:        id,
			Name:      name,
			BaseURL:   base,
			APIKey:    strings.TrimSpace(fc.API.Key),
			Kind:      "auto",
			Model:     strings.TrimSpace(fc.API.Model),
			Reasoning: "",
		}}
		fc.ActiveModelProviderID = id
	}
	if len(fc.ModelProviders) == 0 {
		fc.ActiveModelProviderID = ""
		return
	}
	seen := map[string]bool{}
	for i := range fc.ModelProviders {
		p := &fc.ModelProviders[i]
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		p.APIKey = strings.TrimSpace(p.APIKey)
		p.Kind = strings.TrimSpace(p.Kind)
		p.Model = strings.TrimSpace(p.Model)
		p.Reasoning = strings.TrimSpace(p.Reasoning)
		p.ActiveModelID = strings.TrimSpace(p.ActiveModelID)
		if p.ID == "" || seen[p.ID] {
			p.ID = newModelProviderID()
		}
		seen[p.ID] = true
		if p.Name == "" {
			p.Name = p.BaseURL
			if p.Name == "" {
				p.Name = "Provider"
			}
		}
		if p.Kind == "" {
			p.Kind = "auto"
		}
		p.ensureProviderModels()
	}
	active := strings.TrimSpace(fc.ActiveModelProviderID)
	if active == "" || modelProviderByID(fc.ModelProviders, active) == nil {
		fc.ActiveModelProviderID = fc.ModelProviders[0].ID
	}
	fc.mirrorActiveModelProvider()
}

func modelProviderByID(list []modelProvider, id string) *modelProvider {
	id = strings.TrimSpace(id)
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

func (fc *fileConfig) mirrorActiveModelProvider() {
	p := modelProviderByID(fc.ModelProviders, fc.ActiveModelProviderID)
	if p == nil {
		return
	}
	p.ensureProviderModels()
	// The mirrored endpoint stays the provider's. Side tasks (compaction,
	// filter, transcription) run on this client and speak only the Responses
	// API; the chat model's own base_url is applied per chat call instead.
	if u := strings.TrimSpace(p.BaseURL); u != "" {
		fc.API.BaseURL = u
	}
	if m := strings.TrimSpace(p.Model); m != "" {
		fc.API.Model = m
	}
	if k := strings.TrimSpace(p.APIKey); k != "" {
		fc.API.Key = k
		fc.API.KeyFile = ""
	}
}

func publicModelProviders(list []modelProvider) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, p := range list {
		p.ensureProviderModels()
		models := make([]map[string]any, 0, len(p.Models))
		for _, m := range p.Models {
			row := map[string]any{
				"id":                         m.ID,
				"name":                       m.Name,
				"context_limit":              m.ContextLimit,
				"reasoning":                  m.Reasoning,
				"prompt_price":               m.PromptPrice,
				"completion_price":           m.CompletionPrice,
				"request_price":              m.RequestPrice,
				"input_cache_read_price":     m.InputCacheReadPrice,
				"input_cache_write_price":    m.InputCacheWritePrice,
				"input_cache_write_1h_price": m.InputCacheWrite1hPrice,
				"input_audio_cache_price":    m.InputAudioCachePrice,
				"image_price":                m.ImagePrice,
				"image_token_price":          m.ImageTokenPrice,
				"image_output_price":         m.ImageOutputPrice,
				"image_request_price":        m.ImageRequestPrice,
				"audio_price":                m.AudioPrice,
				"audio_output_price":         m.AudioOutputPrice,
				"web_search_price":           m.WebSearchPrice,
				"internal_reasoning_price":   m.InternalReasoningPrice,
				"instructions":               m.Instructions,
				"transcribes":                m.Transcribes,
				"speaks":                     m.Speaks,
				"realtime":                   m.Realtime,
				"delegate":                   m.delegateAvailable(),
				"flags_set":                  m.FlagsSet,
			}
			if len(m.PricingTiers) > 0 {
				row["pricing_tiers"] = m.PricingTiers
			}
			if m.GeneratesImages {
				row["generates_images"] = true
			}
			if m.GeneratesVideo {
				row["generates_video"] = true
			}
			if m.GeneratesAudio {
				row["generates_audio"] = true
			}
			if len(m.Endpoints) > 0 {
				row["endpoints"] = m.Endpoints
			}
			if len(m.Voices) > 0 {
				row["voices"] = m.Voices
			}
			if m.DefaultVoice != "" {
				row["default_voice"] = m.DefaultVoice
			}
			if m.BaseURL != "" {
				row["base_url"] = m.BaseURL
			}
			if m.OpenRouterProvider != "" {
				row["openrouter_provider"] = m.OpenRouterProvider
			}
			if m.SeesImages {
				row["sees_images"] = true
				row["use_images"] = m.nativeImages()
			}
			if m.HearsAudio {
				row["hears_audio"] = true
				row["use_audio"] = m.nativeAudio()
			}
			decisionBase := m.BaseURL
			if strings.TrimSpace(decisionBase) == "" {
				decisionBase = p.BaseURL
			}
			if isDecisionFamily(decisionBase) {
				row["decision"] = true
			}
			models = append(models, row)
		}
		out = append(out, map[string]any{
			"id":                 p.ID,
			"name":               p.Name,
			"base_url":           p.BaseURL,
			"kind":               p.Kind,
			"resolved_kind":      detectProviderKind(p.BaseURL, p.Kind),
			"model":              p.Model,
			"reasoning":          p.Reasoning,
			"active_model_id":    p.ActiveModelID,
			"models":             models,
			"api_key_set":        strings.TrimSpace(p.APIKey) != "",
			"management_key_set": strings.TrimSpace(p.ManagementKey) != "",
		})
	}
	return out
}

// applyActiveProviderToAgent copies active provider + model into live Config.
func applyActiveProviderToAgent(a *Agent, fc fileConfig) {
	if a == nil {
		return
	}
	p := modelProviderByID(fc.ModelProviders, fc.ActiveModelProviderID)
	if p == nil {
		return
	}
	p.ensureProviderModels()
	base := strings.TrimSpace(p.BaseURL)
	if base != "" {
		a.Cfg.BaseURL = base
		if a.Client != nil {
			a.Client.BaseURL = base
		}
	}
	if k := strings.TrimSpace(p.APIKey); k != "" {
		a.Cfg.Key = k
		if a.Client != nil {
			a.Client.APIKey = k
			a.Client.SessionID = a.chatSessionID()
		}
	}
	if m := p.activeModel(); m != nil {
		a.Cfg.Model = m.ID
		if a.Client != nil {
			a.Client.OpenRouterProvider = strings.TrimSpace(m.OpenRouterProvider)
		}
		if r := strings.TrimSpace(m.Reasoning); r != "" {
			a.Cfg.Reasoning = r
		} else if r := strings.TrimSpace(p.Reasoning); r != "" {
			a.Cfg.Reasoning = r
		}
		if m.ContextLimit >= 1000 {
			a.Cfg.ContextLimit = m.ContextLimit
		}
	} else if model := strings.TrimSpace(p.Model); model != "" {
		a.Cfg.Model = model
	}
}
