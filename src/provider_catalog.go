package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// catalogModel is a non-persisted upstream model entry for Settings prefill.
type catalogModel struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	ContextLimit int    `json:"context_limit,omitempty"`
	modelPriceFields
	PricingTiers    []modelPriceTier `json:"pricing_tiers,omitempty"`
	SeesImages      bool             `json:"sees_images,omitempty"`
	HearsAudio      bool             `json:"hears_audio,omitempty"`
	Transcribes     bool             `json:"transcribes,omitempty"`
	Speaks          bool             `json:"speaks,omitempty"`
	Voices          []string         `json:"voices,omitempty"`
	DefaultVoice    string           `json:"default_voice,omitempty"`
	Realtime        bool             `json:"realtime,omitempty"`
	GeneratesImages bool             `json:"generates_images,omitempty"`
	GeneratesVideo  bool             `json:"generates_video,omitempty"`
	GeneratesAudio  bool             `json:"generates_audio,omitempty"`
	// CapabilitiesKnown is false when the catalog has no capability fields,
	// as with OpenAI's model list. Prefill then leaves the checkboxes alone.
	CapabilitiesKnown bool `json:"capabilities_known,omitempty"`
	// Outputs is the catalog's output kind when it is not plain text, so the
	// prefill list can show speech, transcription, image, and the rest.
	Outputs string `json:"outputs,omitempty"`
	// BaseURL is the endpoint the catalog names for this model. Its path picks
	// the wire format, which is how one provider serves several API families.
	BaseURL string `json:"base_url,omitempty"`
	// Endpoints lists the API paths the provider catalog reports for this model,
	// so audio generation uses the documented path instead of guessing.
	Endpoints []string `json:"endpoints,omitempty"`
	// Go and GoMonthly mark a model the opencode Go subscription pays for, and
	// its monthly allowance on the plain Go plan.
	Go        bool   `json:"go,omitempty"`
	GoMonthly string `json:"go_monthly,omitempty"`
}

func fetchProviderModelCatalog(ctx context.Context, baseURL, apiKey, kind string) ([]catalogModel, error) {
	kindName := detectProviderKind(baseURL, kind)
	models, err := fetchOpenAIModelList(ctx, baseURL, apiKey, openAIModelsPath(baseURL, kind))
	if kindName == "openrouter" && err == nil {
		// Realtime alpha models live in their own catalog outside /api/v1.
		// The request needs the key; a refusal leaves the regular list intact.
		if realtimeModels, rtErr := fetchOpenRouterRealtimeModels(ctx, baseURL, apiKey); rtErr == nil && len(realtimeModels) > 0 {
			models = mergeCatalogModels(models, realtimeModels)
		}
		voices := fetchOpenRouterSpeechVoices(ctx, baseURL, apiKey)
		for i := range models {
			if len(models[i].Voices) > 0 {
				continue
			}
			id := strings.TrimSpace(models[i].ID)
			vs := voices[id]
			if len(vs) == 0 {
				vs = voices[stripModelVariant(id)]
			}
			if len(vs) > 0 {
				models[i].Voices = append([]string(nil), vs...)
				if models[i].DefaultVoice == "" {
					models[i].DefaultVoice = vs[0]
				}
			}
		}
	}
	if kindName == "opencode" {
		// The Go subscription has its own catalog: same fields plus the plan
		// allowance per model. Marking costs one extra request and no state.
		if goModels, goErr := fetchOpenAIModelList(ctx, openCodeGoURL(baseURL, "/v1"), apiKey, "models"); goErr == nil {
			models = markGoModels(models, goModels)
		}
	}
	root, probe := liteLLMCatalogRoot(baseURL, kind)
	if !probe {
		return models, err
	}
	// A LiteLLM proxy publishes per-model metadata on two management routes:
	// GET /model_group/info lists the model groups this key may call, and
	// GET /model/info lists the deployments with their model_info. Both are
	// optional: a plain OpenAI-compatible server answers 404 and the catalog
	// stays the /v1/models list.
	groups, _ := fetchLiteLLMModelGroupInfo(ctx, root, apiKey)
	info, _ := fetchLiteLLMModelInfo(ctx, root, apiKey)
	extra := mergeCatalogModels(groups, info)
	if err != nil {
		if len(extra) > 0 {
			return extra, nil
		}
		return nil, err
	}
	return mergeCatalogModels(models, extra), nil
}

// liteLLMCatalogRoot reports the proxy root to ask for LiteLLM model metadata.
// OpenRouter and opencode are excluded so their catalog stays the /v1/models
// response alone.
func liteLLMCatalogRoot(baseURL, kind string) (string, bool) {
	switch detectProviderKind(baseURL, kind) {
	case "openrouter", "opencode":
		return "", false
	}
	root := providerRootURL(baseURL)
	if root == "" {
		return "", false
	}
	return root, true
}

// openAIModelsPath is the /models request. OpenRouter's bare list is text
// output only; speech, transcription, image, and the other kinds are returned
// when output_modalities=all, which is the site's "all models" list.
func openAIModelsPath(baseURL, kind string) string {
	if detectProviderKind(baseURL, kind) == "openrouter" {
		return "models?output_modalities=all"
	}
	return "models"
}

func fetchOpenAIModelList(ctx context.Context, baseURL, apiKey, path string) ([]catalogModel, error) {
	c := NewClient(apiKey)
	c.BaseURL = baseURL
	c.HTTP = &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(path), nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("model catalog: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model catalog HTTP %d: %s", res.StatusCode, truncate(string(b), 240))
	}
	return parseModelCatalog(b)
}

func fetchOpenRouterSpeechVoices(ctx context.Context, baseURL, apiKey string) map[string][]string {
	c := NewClient(apiKey)
	c.BaseURL = baseURL
	c.HTTP = &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("audio/speech/models"), nil)
	if err != nil {
		return nil
	}
	c.authorize(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil || res.StatusCode != http.StatusOK {
		return nil
	}
	return parseOpenRouterSpeechVoices(b)
}

func parseOpenRouterSpeechVoices(b []byte) map[string][]string {
	type voiceValues struct {
		Values []string `json:"values"`
	}
	type outputModality struct {
		SupportedParameters map[string]voiceValues `json:"supported_parameters"`
	}
	var doc struct {
		Data []struct {
			ID               string           `json:"id"`
			Voice            *voiceValues     `json:"voice"`
			OutputModalities []outputModality `json:"output_modalities"`
			Endpoints        []struct {
				OutputModalities []outputModality `json:"output_modalities"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	out := map[string][]string{}
	for _, m := range doc.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		seen := map[string]bool{}
		var voices []string
		add := func(values []string) {
			for _, v := range values {
				if v = strings.TrimSpace(v); v != "" && !seen[v] {
					seen[v] = true
					voices = append(voices, v)
				}
			}
		}
		if m.Voice != nil {
			add(m.Voice.Values)
		}
		for _, om := range m.OutputModalities {
			if vp, ok := om.SupportedParameters["voice"]; ok {
				add(vp.Values)
			}
		}
		for _, ep := range m.Endpoints {
			for _, om := range ep.OutputModalities {
				if vp, ok := om.SupportedParameters["voice"]; ok {
					add(vp.Values)
				}
			}
		}
		if len(voices) > 0 {
			out[id] = voices
		}
	}
	return out
}

// fetchOpenRouterRealtimeModels reads the realtime alpha catalog. It is served
// outside /api/v1 and requires the provider API key.
func fetchOpenRouterRealtimeModels(ctx context.Context, baseURL, apiKey string) ([]catalogModel, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, nil
	}
	endpoint, err := openRouterAlphaURL(baseURL, "/api/alpha/realtime/models")
	if err != nil {
		return nil, err
	}
	c := NewClient(apiKey)
	c.BaseURL = baseURL
	c.HTTP = &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("realtime model catalog: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("realtime model catalog HTTP %d: %s", res.StatusCode, truncate(string(b), 240))
	}
	models, err := parseModelCatalog(b)
	if err != nil {
		return nil, err
	}
	voices := parseOpenRouterSpeechVoices(b)
	for i := range models {
		id := strings.TrimSpace(models[i].ID)
		vs := voices[id]
		if len(vs) == 0 {
			vs = voices[stripModelVariant(id)]
		}
		if len(vs) > 0 {
			models[i].Voices = append([]string(nil), vs...)
			if models[i].DefaultVoice == "" {
				models[i].DefaultVoice = vs[0]
			}
		}
		models[i].Endpoints = []string{"/api/alpha/realtime"}
		if models[i].HearsAudio && (models[i].GeneratesAudio || models[i].Speaks) {
			models[i].Realtime = true
		}
		// OpenRouter bills realtime alpha per minute, not per token. Clearing
		// token prices avoids showing a per-minute price as USD per million.
		models[i].modelPriceFields = modelPriceFields{}
		models[i].PricingTiers = nil
	}
	return models, nil
}

func catalogModalityList(raw json.RawMessage) []string {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || string(item) == "null" {
			continue
		}
		if item[0] == '"' {
			var s string
			if json.Unmarshal(item, &s) == nil {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
			continue
		}
		var obj struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(item, &obj) == nil {
			if s := strings.TrimSpace(obj.Type); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func catalogEndpointPaths(raw json.RawMessage) []string {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var out []string
	for _, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || string(item) == "null" {
			continue
		}
		if item[0] == '"' {
			var s string
			if json.Unmarshal(item, &s) == nil {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
			continue
		}
		var obj struct {
			Path     string `json:"path"`
			Endpoint string `json:"endpoint"`
			URL      string `json:"url"`
		}
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		for _, s := range []string{obj.Path, obj.Endpoint, obj.URL} {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func catalogRawPresent(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

func parseModelCatalog(b []byte) ([]catalogModel, error) {
	var doc struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("invalid model catalog: %w", err)
	}
	if doc.Data == nil {
		return nil, fmt.Errorf("model catalog missing data array")
	}
	out := make([]catalogModel, 0, len(doc.Data))
	for _, raw := range doc.Data {
		var row struct {
			ID             string  `json:"id"`
			Name           string  `json:"name"`
			ContextLength  float64 `json:"context_length"`
			ContextWindow  float64 `json:"context_window"`
			MaxInputTokens float64 `json:"max_input_tokens"`
			MaxTokens      float64 `json:"max_model_len"`
			Pricing        *struct {
				Prompt            json.RawMessage   `json:"prompt"`
				Completion        json.RawMessage   `json:"completion"`
				Request           json.RawMessage   `json:"request"`
				Image             json.RawMessage   `json:"image"`
				ImageToken        json.RawMessage   `json:"image_token"`
				ImageOutput       json.RawMessage   `json:"image_output"`
				ImageRequest      json.RawMessage   `json:"image_request"`
				Audio             json.RawMessage   `json:"audio"`
				AudioOutput       json.RawMessage   `json:"audio_output"`
				InputCacheRead    json.RawMessage   `json:"input_cache_read"`
				InputCacheWrite   json.RawMessage   `json:"input_cache_write"`
				InputCacheWrite1h json.RawMessage   `json:"input_cache_write_1h"`
				InputAudioCache   json.RawMessage   `json:"input_audio_cache"`
				WebSearch         json.RawMessage   `json:"web_search"`
				InternalReasoning json.RawMessage   `json:"internal_reasoning"`
				Overrides         []json.RawMessage `json:"overrides"`
			} `json:"pricing"`
			// models.dev shape, as opencode.ai/inference/v1/models serves it.
			Limit *struct {
				Context float64 `json:"context"`
			} `json:"limit"`
			Cost *struct {
				Text *struct {
					Input struct {
						Price json.RawMessage `json:"price"`
					} `json:"input"`
					Output struct {
						Price json.RawMessage `json:"price"`
					} `json:"output"`
					CacheRead struct {
						Price json.RawMessage `json:"price"`
					} `json:"cache_read"`
					CacheWrite struct {
						Price json.RawMessage `json:"price"`
					} `json:"cache_write"`
					InputAudio struct {
						Price json.RawMessage `json:"price"`
					} `json:"input_audio"`
					OutputAudio struct {
						Price json.RawMessage `json:"price"`
					} `json:"output_audio"`
					Reasoning struct {
						Price json.RawMessage `json:"price"`
					} `json:"reasoning"`
				} `json:"text"`
			} `json:"cost"`
			Type       string `json:"type"`
			Modalities *struct {
				Input  []string `json:"input"`
				Output []string `json:"output"`
			} `json:"modalities"`
			Capabilities *struct {
				Reasoning struct {
					Supported bool `json:"supported"`
				} `json:"reasoning"`
			} `json:"capabilities"`
			API map[string]catalogAPIEntry `json:"api"`
			Go  *struct {
				MonthlyUsage map[string]float64 `json:"monthly_usage"`
			} `json:"go"`
			Architecture *struct {
				Modality         string   `json:"modality"`
				InputModalities  []string `json:"input_modalities"`
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
			InputModalities  json.RawMessage `json:"input_modalities"`
			OutputModalities json.RawMessage `json:"output_modalities"`
			Endpoints        json.RawMessage `json:"endpoints"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			continue
		}
		id := strings.TrimSpace(row.ID)
		if id == "" || strings.EqualFold(row.Type, "embedding") {
			continue
		}
		m := catalogModel{
			ID:   id,
			Name: strings.TrimSpace(row.Name),
		}
		switch {
		case row.ContextLength > 0:
			m.ContextLimit = int(row.ContextLength)
		case row.ContextWindow > 0:
			m.ContextLimit = int(row.ContextWindow)
		case row.MaxInputTokens > 0:
			// LiteLLM /v1/models reports the group's input limit here.
			m.ContextLimit = int(row.MaxInputTokens)
		case row.Limit != nil && row.Limit.Context > 0:
			m.ContextLimit = int(row.Limit.Context)
		case row.MaxTokens > 0:
			m.ContextLimit = int(row.MaxTokens)
		}
		if row.Pricing != nil {
			p := row.Pricing
			m.PromptPrice = catalogPrice(p.Prompt)
			m.CompletionPrice = catalogPrice(p.Completion)
			m.RequestPrice = catalogPrice(p.Request)
			m.ImagePrice = catalogPrice(p.Image)
			m.ImageTokenPrice = catalogPrice(p.ImageToken)
			m.ImageOutputPrice = catalogPrice(p.ImageOutput)
			m.ImageRequestPrice = catalogPrice(p.ImageRequest)
			m.AudioPrice = catalogPrice(p.Audio)
			m.AudioOutputPrice = catalogPrice(p.AudioOutput)
			m.InputCacheReadPrice = catalogPrice(p.InputCacheRead)
			m.InputCacheWritePrice = catalogPrice(p.InputCacheWrite)
			m.InputCacheWrite1hPrice = catalogPrice(p.InputCacheWrite1h)
			m.InputAudioCachePrice = catalogPrice(p.InputAudioCache)
			m.WebSearchPrice = catalogPrice(p.WebSearch)
			m.InternalReasoningPrice = catalogPrice(p.InternalReasoning)
			m.PricingTiers = parseCatalogPriceTiers(p.Overrides)
		} else if row.Cost != nil && row.Cost.Text != nil {
			// models.dev quotes USD per million tokens; the form stores per token.
			c := row.Cost.Text
			m.PromptPrice = catalogPricePerToken(c.Input.Price)
			m.CompletionPrice = catalogPricePerToken(c.Output.Price)
			m.InputCacheReadPrice = catalogPricePerToken(c.CacheRead.Price)
			m.InputCacheWritePrice = catalogPricePerToken(c.CacheWrite.Price)
			m.AudioPrice = catalogPricePerToken(c.InputAudio.Price)
			m.AudioOutputPrice = catalogPricePerToken(c.OutputAudio.Price)
			m.InternalReasoningPrice = catalogPricePerToken(c.Reasoning.Price)
		}
		inputs := catalogModalityList(row.InputModalities)
		outputs := catalogModalityList(row.OutputModalities)
		modality := ""
		if row.Architecture != nil {
			inputs = append(inputs, row.Architecture.InputModalities...)
			outputs = append(outputs, row.Architecture.OutputModalities...)
			modality = row.Architecture.Modality
		}
		endpoints := catalogEndpointPaths(row.Endpoints)
		if len(endpoints) > 0 {
			m.Endpoints = append([]string(nil), endpoints...)
		}
		if row.Modalities != nil {
			inputs = append(inputs, row.Modalities.Input...)
			outputs = append(outputs, row.Modalities.Output...)
		}
		if len(outputs) > 0 {
			m.Outputs = catalogOutputs(outputs)
		}
		if base := catalogAPIBase(row.API); base != "" {
			m.BaseURL = base
		}
		for _, o := range outputs {
			switch strings.ToLower(strings.TrimSpace(o)) {
			case "image":
				m.GeneratesImages = true
			case "video":
				m.GeneratesVideo = true
			case "audio", "speech":
				m.GeneratesAudio = true
			}
		}
		for _, e := range endpoints {
			lower := strings.ToLower(e)
			if strings.Contains(lower, "/audio/speech") || strings.HasSuffix(lower, "/speech") || strings.Contains(lower, "/music") {
				m.GeneratesAudio = true
			}
		}
		if row.Go != nil {
			m.Go = true
			if v := row.Go.MonthlyUsage["go"]; v > 0 {
				m.GoMonthly = "$" + strconv.FormatFloat(v, 'g', -1, 64) + "/mo"
			}
		}
		m.CapabilitiesKnown = row.Architecture != nil || row.Modalities != nil || len(endpoints) > 0 ||
			catalogRawPresent(row.InputModalities) || catalogRawPresent(row.OutputModalities) || catalogRawPresent(row.Endpoints)
		m.SeesImages, m.HearsAudio, m.Transcribes, m.Speaks, m.Realtime = catalogCapabilities(inputs, modality, outputs, endpoints)
		out = append(out, m)
	}
	return out, nil
}

// openCodeGoURL is a path under opencode's Go prefix, for any base URL form:
// a family base, the plain catalog, or the Go prefix itself.
func openCodeGoURL(baseURL, suffix string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return ""
	}
	path := strings.TrimRight(u.Path, "/")
	if i := strings.Index(path, "/inference"); i >= 0 {
		path = path[:i]
	} else {
		path = ""
	}
	return u.Scheme + "://" + u.Host + path + "/inference/go" + suffix
}

// markGoModels copies Go membership onto the plain catalog. Models only in the
// Go list are appended, because a Go key can call them and nothing else. The
// Go endpoint replaces the plain one, so the subscription pays for the call
// instead of the credit balance.
func markGoModels(models, goModels []catalogModel) []catalogModel {
	byID := map[string]*catalogModel{}
	for i := range models {
		byID[models[i].ID] = &models[i]
	}
	for _, gm := range goModels {
		if m, ok := byID[gm.ID]; ok {
			m.Go = true
			if gm.GoMonthly != "" {
				m.GoMonthly = gm.GoMonthly
			}
			if gm.BaseURL != "" {
				m.BaseURL = gm.BaseURL
			}
			continue
		}
		gm.Go = true
		models = append(models, gm)
	}
	return models
}

// fillOpenCodeModelBases gives a model that arrived without an endpoint the one
// the catalog names, so a typed model id still reaches its API family and, for
// a Go model, the Go subscription. Best effort: an unreachable catalog leaves
// the model on the provider's own endpoint.
func fillOpenCodeModelBases(ctx context.Context, p *modelProvider) {
	if p == nil || len(p.Models) == 0 {
		return
	}
	need := false
	for _, m := range p.Models {
		if strings.TrimSpace(m.BaseURL) == "" {
			need = true
			break
		}
	}
	if !need {
		return
	}
	models, err := fetchProviderModelCatalog(ctx, p.BaseURL, p.APIKey, "opencode")
	if err != nil {
		return
	}
	byID := make(map[string]catalogModel, len(models))
	for _, c := range models {
		byID[c.ID] = c
	}
	for i := range p.Models {
		if strings.TrimSpace(p.Models[i].BaseURL) != "" {
			continue
		}
		if c, ok := byID[p.Models[i].ID]; ok {
			p.Models[i].BaseURL = c.BaseURL
		}
	}
}

// catalogAPIEntry is one wire format a catalog model is served on.
type catalogAPIEntry struct {
	BaseURL string `json:"base_url"`
}

// catalogAPIBase picks the endpoint to call, preferring the family Keimling
// speaks natively. Chat Completions shares its base with the Responses API, so
// that one is stored as the full endpoint to make the format detectable.
func catalogAPIBase(api map[string]catalogAPIEntry) string {
	for _, family := range []string{"responses", "chat-completions", "messages", "generate-content"} {
		entry, ok := api[family]
		base := strings.TrimRight(strings.TrimSpace(entry.BaseURL), "/")
		if !ok || base == "" {
			continue
		}
		if family == "chat-completions" && !strings.HasSuffix(base, "/chat/completions") {
			base += "/chat/completions"
		}
		return base
	}
	return ""
}

// catalogCapabilities reads what the catalog actually reports. A model whose
// only output is a transcript takes audio, but that is transcription, not a
// chat model that hears. OpenAI's list has none of these fields, so every
// flag stays off and the form leaves the choice to the user.
func catalogCapabilities(inputs []string, modality string, outputs, endpoints []string) (images, audio, transcribes, speaks, realtime bool) {
	images, audio = catalogModalities(inputs, modality)
	note := func(s string) {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "transcription":
			transcribes = true
		case "speech":
			speaks = true
		case "realtime":
			realtime = true
		}
	}
	for _, o := range outputs {
		note(o)
	}
	for _, e := range endpoints {
		e = strings.ToLower(e)
		switch {
		case strings.Contains(e, "transcription"):
			transcribes = true
		case strings.Contains(e, "realtime"):
			realtime = true
		case strings.Contains(e, "/audio/speech") || strings.HasSuffix(e, "/speech"):
			speaks = true
		}
	}
	textOut := len(outputs) == 0
	for _, o := range outputs {
		if strings.EqualFold(strings.TrimSpace(o), "text") {
			textOut = true
		}
	}
	if transcribes && !textOut {
		audio = false
	}
	return images, audio, transcribes, speaks, realtime
}

func catalogOutputs(outs []string) string {
	clean := make([]string, 0, len(outs))
	for _, o := range outs {
		o = strings.TrimSpace(o)
		if o != "" {
			clean = append(clean, o)
		}
	}
	if len(clean) == 0 || (len(clean) == 1 && clean[0] == "text") {
		return ""
	}
	return strings.Join(clean, ", ")
}

func catalogPrice(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return ""
		}
		if f, err := strconv.ParseFloat(s, 64); err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return ""
		}
		return s
	}
	var n float64
	if json.Unmarshal(raw, &n) != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return ""
	}
	return strconv.FormatFloat(n, 'g', -1, 64)
}

// parseCatalogPriceTiers reads OpenRouter pricing.overrides into modelPriceTier
// entries. Entries with unknown condition or price keys are skipped: applying
// a price the engine does not understand would invent a rate.
func parseCatalogPriceTiers(rows []json.RawMessage) []modelPriceTier {
	if len(rows) == 0 {
		return nil
	}
	out := make([]modelPriceTier, 0, len(rows))
	for _, raw := range rows {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		known := true
		for k := range obj {
			switch k {
			case "min_prompt_tokens", "utc_start", "utc_end", "utc_days",
				"prompt", "completion", "request", "image", "image_token", "image_output", "image_request",
				"audio", "audio_output", "input_cache_read", "input_cache_write", "input_cache_write_1h",
				"input_audio_cache", "web_search", "internal_reasoning":
			default:
				known = false
			}
		}
		if !known {
			continue
		}
		var t modelPriceTier
		if v, ok := obj["min_prompt_tokens"]; ok {
			var n float64
			if json.Unmarshal(v, &n) != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				continue
			}
			t.MinPromptTokens = int(n)
		}
		if v, ok := obj["utc_start"]; ok {
			var n float64
			if json.Unmarshal(v, &n) != nil {
				continue
			}
			i := int(n)
			t.UTCStart = &i
		}
		if v, ok := obj["utc_end"]; ok {
			var n float64
			if json.Unmarshal(v, &n) != nil {
				continue
			}
			i := int(n)
			t.UTCEnd = &i
		}
		if v, ok := obj["utc_days"]; ok {
			var days []string
			if json.Unmarshal(v, &days) != nil || len(days) == 0 {
				continue
			}
			t.UTCDays = days
		}
		set := func(key string, dst *string) {
			if v, ok := obj[key]; ok {
				if s := catalogPrice(v); s != "" {
					*dst = s
				}
			}
		}
		set("prompt", &t.PromptPrice)
		set("completion", &t.CompletionPrice)
		set("request", &t.RequestPrice)
		set("image", &t.ImagePrice)
		set("image_token", &t.ImageTokenPrice)
		set("image_output", &t.ImageOutputPrice)
		set("image_request", &t.ImageRequestPrice)
		set("audio", &t.AudioPrice)
		set("audio_output", &t.AudioOutputPrice)
		set("input_cache_read", &t.InputCacheReadPrice)
		set("input_cache_write", &t.InputCacheWritePrice)
		set("input_cache_write_1h", &t.InputCacheWrite1hPrice)
		set("input_audio_cache", &t.InputAudioCachePrice)
		set("web_search", &t.WebSearchPrice)
		set("internal_reasoning", &t.InternalReasoningPrice)
		t = normalizePriceTier(t)
		if tierHasPricing(t) {
			out = append(out, t)
		}
	}
	return out
}

// catalogPricePerToken turns a per-million price into the per-token string the
// model form stores. 0 stays "0" so a free model lists as free.
func catalogPricePerToken(raw json.RawMessage) string {
	v, ok := parseUSDPerToken(catalogPrice(raw))
	if !ok {
		return ""
	}
	return strconv.FormatFloat(v/1e6, 'g', -1, 64)
}

func mergeCatalogModels(base, extra []catalogModel) []catalogModel {
	index := map[string]int{}
	for i, m := range base {
		index[m.ID] = i
	}
	for _, e := range extra {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue
		}
		i, ok := index[id]
		if !ok {
			base = append(base, e)
			index[id] = len(base) - 1
			continue
		}
		cur := base[i]
		if cur.Name == "" {
			cur.Name = e.Name
		}
		if cur.ContextLimit == 0 {
			cur.ContextLimit = e.ContextLimit
		}
		mergePrice := func(dst *string, src string) {
			if *dst == "" {
				*dst = src
			}
		}
		mergePrice(&cur.PromptPrice, e.PromptPrice)
		mergePrice(&cur.CompletionPrice, e.CompletionPrice)
		mergePrice(&cur.RequestPrice, e.RequestPrice)
		mergePrice(&cur.InputCacheReadPrice, e.InputCacheReadPrice)
		mergePrice(&cur.InputCacheWritePrice, e.InputCacheWritePrice)
		mergePrice(&cur.InputCacheWrite1hPrice, e.InputCacheWrite1hPrice)
		mergePrice(&cur.InputAudioCachePrice, e.InputAudioCachePrice)
		mergePrice(&cur.ImagePrice, e.ImagePrice)
		mergePrice(&cur.ImageTokenPrice, e.ImageTokenPrice)
		mergePrice(&cur.ImageOutputPrice, e.ImageOutputPrice)
		mergePrice(&cur.ImageRequestPrice, e.ImageRequestPrice)
		mergePrice(&cur.AudioPrice, e.AudioPrice)
		mergePrice(&cur.AudioOutputPrice, e.AudioOutputPrice)
		mergePrice(&cur.WebSearchPrice, e.WebSearchPrice)
		mergePrice(&cur.InternalReasoningPrice, e.InternalReasoningPrice)
		if len(cur.PricingTiers) == 0 && len(e.PricingTiers) > 0 {
			cur.PricingTiers = append([]modelPriceTier(nil), e.PricingTiers...)
		}
		if e.SeesImages {
			cur.SeesImages = true
		}
		if e.HearsAudio {
			cur.HearsAudio = true
		}
		if e.Transcribes {
			cur.Transcribes = true
		}
		if e.Speaks {
			cur.Speaks = true
		}
		if len(cur.Voices) == 0 && len(e.Voices) > 0 {
			cur.Voices = append([]string(nil), e.Voices...)
		}
		if cur.DefaultVoice == "" && e.DefaultVoice != "" {
			cur.DefaultVoice = e.DefaultVoice
		}
		if e.Realtime {
			cur.Realtime = true
		}
		if e.CapabilitiesKnown {
			cur.CapabilitiesKnown = true
		}
		base[i] = cur
	}
	return base
}

func fetchLiteLLMModelInfo(ctx context.Context, root, apiKey string) ([]catalogModel, error) {
	b, err := getLiteLLMJSON(ctx, root, "/model/info", apiKey)
	if err != nil || len(b) == 0 {
		return nil, err
	}
	return parseLiteLLMModelInfo(b)
}

func fetchLiteLLMModelGroupInfo(ctx context.Context, root, apiKey string) ([]catalogModel, error) {
	b, err := getLiteLLMJSON(ctx, root, "/model_group/info", apiKey)
	if err != nil || len(b) == 0 {
		return nil, err
	}
	return parseLiteLLMModelGroupInfo(b)
}

// getLiteLLMJSON reads one LiteLLM management route. An empty result means the
// route does not exist here or this key may not read it; that is not an error,
// because most OpenAI-compatible servers have neither route.
func getLiteLLMJSON(ctx context.Context, root, path, apiKey string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, root+path, nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("litellm %s HTTP %d", path, res.StatusCode)
	}
	return b, nil
}

// parseLiteLLMModelGroupInfo reads GET /model_group/info: one row per model
// group with the fields the proxy serves on /chat/completions.
func parseLiteLLMModelGroupInfo(b []byte) ([]catalogModel, error) {
	var doc struct {
		Data []struct {
			ModelGroup      string   `json:"model_group"`
			Description     string   `json:"description"`
			MaxInputTokens  float64  `json:"max_input_tokens"`
			InputCost       *float64 `json:"input_cost_per_token"`
			OutputCost      *float64 `json:"output_cost_per_token"`
			CacheReadCost   *float64 `json:"cache_read_input_token_cost"`
			CacheWriteCost  *float64 `json:"cache_creation_input_token_cost"`
			InputAudioCost  *float64 `json:"input_cost_per_audio_token"`
			OutputAudioCost *float64 `json:"output_cost_per_audio_token"`
			InputImageCost  *float64 `json:"input_cost_per_image"`
			OutputImageCost *float64 `json:"output_cost_per_image"`
			SupportsVision  bool     `json:"supports_vision"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	out := make([]catalogModel, 0, len(doc.Data))
	for _, row := range doc.Data {
		id := strings.TrimSpace(row.ModelGroup)
		if id == "" {
			continue
		}
		m := catalogModel{ID: id, SeesImages: row.SupportsVision}
		if name := strings.TrimSpace(row.Description); name != "" && len(name) <= 120 {
			m.Name = name
		}
		if row.MaxInputTokens > 0 {
			m.ContextLimit = int(row.MaxInputTokens)
		}
		// 0.0 is the proxy's placeholder for "no price known"; leaving it empty
		// lets /model/info supply the real rate.
		if row.InputCost != nil && *row.InputCost > 0 {
			m.PromptPrice = strconv.FormatFloat(*row.InputCost, 'g', -1, 64)
		}
		if row.OutputCost != nil && *row.OutputCost > 0 {
			m.CompletionPrice = strconv.FormatFloat(*row.OutputCost, 'g', -1, 64)
		}
		if row.CacheReadCost != nil && *row.CacheReadCost > 0 {
			m.InputCacheReadPrice = strconv.FormatFloat(*row.CacheReadCost, 'g', -1, 64)
		}
		if row.CacheWriteCost != nil && *row.CacheWriteCost > 0 {
			m.InputCacheWritePrice = strconv.FormatFloat(*row.CacheWriteCost, 'g', -1, 64)
		}
		if row.InputAudioCost != nil && *row.InputAudioCost > 0 {
			m.AudioPrice = strconv.FormatFloat(*row.InputAudioCost, 'g', -1, 64)
		}
		if row.OutputAudioCost != nil && *row.OutputAudioCost > 0 {
			m.AudioOutputPrice = strconv.FormatFloat(*row.OutputAudioCost, 'g', -1, 64)
		}
		if row.InputImageCost != nil && *row.InputImageCost > 0 {
			m.ImagePrice = strconv.FormatFloat(*row.InputImageCost, 'g', -1, 64)
		}
		if row.OutputImageCost != nil && *row.OutputImageCost > 0 {
			m.ImageOutputPrice = strconv.FormatFloat(*row.OutputImageCost, 'g', -1, 64)
		}
		out = append(out, m)
	}
	return out, nil
}

// parseLiteLLMModelInfo reads GET /model/info: one row per deployment with
// model_name and model_info. model_info carries the per-token prices, the token
// limits, and the capability flags, including audio input which /model_group/info
// does not report.
func parseLiteLLMModelInfo(b []byte) ([]catalogModel, error) {
	var doc struct {
		Data []struct {
			ModelName string                     `json:"model_name"`
			ModelInfo map[string]json.RawMessage `json:"model_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	out := make([]catalogModel, 0, len(doc.Data))
	for _, row := range doc.Data {
		id := strings.TrimSpace(row.ModelName)
		if id == "" {
			continue
		}
		mi := row.ModelInfo
		m := catalogModel{ID: id}
		if raw, ok := mi["max_input_tokens"]; ok {
			var n float64
			if json.Unmarshal(raw, &n) == nil && n > 0 {
				m.ContextLimit = int(n)
			}
		}
		if raw, ok := mi["supports_vision"]; ok {
			_ = json.Unmarshal(raw, &m.SeesImages)
		}
		if raw, ok := mi["supports_audio_input"]; ok {
			_ = json.Unmarshal(raw, &m.HearsAudio)
		}
		m.PromptPrice = litellmPrice(mi, "input_cost_per_token", "prompt_cost_per_token")
		m.CompletionPrice = litellmPrice(mi, "output_cost_per_token", "completion_cost_per_token")
		m.RequestPrice = litellmPrice(mi, "input_cost_per_request", "output_cost_per_request", "cost_per_request", "request_cost")
		m.InputCacheReadPrice = litellmPrice(mi, "cache_read_input_token_cost", "input_cache_read_cost_per_token")
		m.InputCacheWritePrice = litellmPrice(mi, "cache_creation_input_token_cost", "input_cache_write_cost_per_token", "cache_write_input_token_cost")
		m.InputCacheWrite1hPrice = litellmPrice(mi, "cache_creation_input_token_cost_above_1hr", "cache_creation_input_token_cost_1h", "input_cache_write_1h_cost_per_token")
		m.InputAudioCachePrice = litellmPrice(mi, "input_audio_cache_cost_per_token", "cache_read_input_audio_token_cost")
		m.ImagePrice = litellmPrice(mi, "input_cost_per_image")
		m.ImageTokenPrice = litellmPrice(mi, "input_cost_per_image_token", "image_token_cost")
		m.ImageOutputPrice = litellmPrice(mi, "output_cost_per_image", "image_output_cost")
		m.AudioPrice = litellmPrice(mi, "input_cost_per_audio_token", "audio_input_cost_per_token")
		m.AudioOutputPrice = litellmPrice(mi, "output_cost_per_audio_token", "audio_output_cost_per_token")
		m.WebSearchPrice = litellmPrice(mi, "web_search_cost_per_request", "search_cost_per_request", "web_search_cost")
		m.InternalReasoningPrice = litellmPrice(mi, "internal_reasoning_cost_per_token", "output_cost_per_reasoning_token", "reasoning_cost_per_token")
		out = append(out, m)
	}
	return out, nil
}

// litellmPrice returns the first configured, non-negative price among names.
func litellmPrice(mi map[string]json.RawMessage, names ...string) string {
	for _, name := range names {
		raw, ok := mi[name]
		if !ok {
			continue
		}
		if s := catalogPrice(raw); s != "" {
			return s
		}
	}
	return ""
}

func catalogModelByID(list []catalogModel, id string) *catalogModel {
	id = strings.TrimSpace(id)
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

func parseUSDPerToken(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
