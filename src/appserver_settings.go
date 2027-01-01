package main

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (s *appServer) settingsSnapshot() map[string]any {
	web, auto := s.agent.Cfg.Web, s.agent.Cfg.Autopilot
	steps, limit := s.agent.Cfg.MaxSteps, s.agent.Cfg.ContextLimit
	// Tracing is one global file setting: the process copy goes stale as soon as
	// the tracing tool or another workspace changes it.
	traceLive := s.agent.traceSettings()
	base := s.agent.Cfg.BaseURL
	if s.agent.Client != nil && strings.TrimSpace(s.agent.Client.BaseURL) != "" {
		base = s.agent.Client.BaseURL
	}
	providerKey := strings.TrimSpace(s.agent.Cfg.Key)
	if s.agent.Client != nil && strings.TrimSpace(s.agent.Client.APIKey) != "" {
		providerKey = strings.TrimSpace(s.agent.Client.APIKey)
	}
	openaiSet := false
	if s.agent.Cfg.ExternalClient != nil {
		openaiSet = strings.TrimSpace(s.agent.Cfg.ExternalClient.APIKey) != ""
	}
	providers, activeID := s.loadModelProvidersForSettings()
	globalText := s.agent.globalAutopilotInstructions()
	effectiveGlobal, _ := resolveAutopilotInstructions(globalText, "")
	globalCustom := strings.TrimSpace(globalText) != ""
	return map[string]any{
		"base_url":                      base,
		"model":                         s.agent.Cfg.Model,
		"mode":                          s.agent.Cfg.storedMode(),
		"reasoning":                     s.agent.Cfg.Reasoning,
		"web":                           web,
		"autopilot":                     auto,
		"autopilot_instructions":        effectiveGlobal,
		"autopilot_instructions_custom": globalCustom,
		"approval_policy":               approvalPolicyText(s.agent),
		"approval_policy_custom":        strings.TrimSpace(s.agent.Cfg.ApprovalPolicy) != "" && s.agent.Cfg.ApprovalPolicyReplace,
		"tool_ask":                      builtinToolChoices(s.agent.Cfg.ToolAsk),
		"artifact_proxy":                s.agent.Cfg.ArtifactProxy,
		"devcontainer":                  !s.agent.Cfg.DevcontainerOff,
		"trace_enabled":                 traceLive.Enabled,
		"trace_dir":                     traceDirFor(traceLive),
		"trace_match":                   traceLive.Match,
		"trace_keep":                    traceLive.Keep,
		"output_filter":                 s.agent.Cfg.OutputFilter,
		"skills_sh":                     !s.agent.Cfg.SkillsOff,
		"override_agent_mode":           s.agent.Cfg.OverrideAgentMode,
		"max_steps":                     steps,
		"mcp_parallel":                  mcpParallelLimit(s.agent.Cfg.MCPParallel),
		"context_limit":                 limit,
		"timezone":                      s.agent.Cfg.Timezone,
		"voice_model":                   s.agent.Cfg.VoiceModel,
		"auxiliary_model":               s.agent.Cfg.AuxiliaryModel,
		"decision_model":                s.agent.Cfg.DecisionModel,
		"voice_provider_id":             s.agent.Cfg.VoiceProviderID,
		"vision_model":                  s.agent.Cfg.VisionModel,
		"vision_provider_id":            s.agent.Cfg.VisionProviderID,
		"decision_provider_id":          s.agent.Cfg.DecisionProviderID,
		"image_input":                   s.agent.Cfg.ImageInput,
		"picture_quality":               jpegQuality(),
		"screen_auto_frame":             s.agent.Cfg.ScreenAutoFrame,
		"screen_keep_frames":            s.agent.Cfg.ScreenKeepFrames,
		"realtime_debug":                s.agent.Cfg.RealtimeDebug,
		"safety_pause_seconds":          s.agent.Cfg.SafetyPauseSeconds,
		"speech_model":                  s.agent.Cfg.SpeechModel,
		"speech_provider_id":            s.agent.Cfg.SpeechProviderID,
		"speech_voice":                  s.agent.Cfg.SpeechVoice,
		"speech_speed":                  s.agent.Cfg.SpeechSpeed,
		"speech_rewrite":                s.agent.Cfg.SpeechRewrite,
		"image_generation_model":        s.agent.Cfg.ImageGenerationModel,
		"image_generation_provider_id":  s.agent.Cfg.ImageGenerationProviderID,
		"video_generation_model":        s.agent.Cfg.VideoGenerationModel,
		"video_generation_provider_id":  s.agent.Cfg.VideoGenerationProviderID,
		"audio_generation_model":        s.agent.Cfg.AudioGenerationModel,
		"audio_generation_provider_id":  s.agent.Cfg.AudioGenerationProviderID,
		"idle_sound":                    s.agent.Cfg.IdleSound,
		"idle_notify":                   s.agent.Cfg.IdleNotify,
		"realtime_model":                s.agent.Cfg.RealtimeModel,
		"realtime_provider_id":          s.agent.Cfg.RealtimeProviderID,
		"realtime_voice":                s.agent.Cfg.RealtimeVoice,
		"needs_provider":                !s.agent.Cfg.HasModelProvider,
		"search_kind":                   s.agent.Cfg.Search.Kind,
		"search_url":                    s.agent.Cfg.Search.URL,
		"search_model":                  s.agent.Cfg.Search.Model,
		"search_model_default":          openAISearchModel,
		"search_api_key_set":            strings.TrimSpace(s.agent.Cfg.Search.APIKey) != "",
		"api_key_set":                   providerKey != "",
		"openai_api_key_set":            openaiSet,
		"model_providers":               publicModelProviders(providers),
		"active_model_provider_id":      activeID,
	}
}

func (s *appServer) loadModelProvidersForSettings() ([]modelProvider, string) {
	path := strings.TrimSpace(s.agent.Cfg.ConfigPath)
	fc, err := readConfiguration(path)
	if err != nil {
		fc = fileConfig{}
	}
	// A saved legacy endpoint may still be only in api.*. Do not copy the
	// process default URL into an empty config — that would invent a provider.
	if len(fc.ModelProviders) == 0 && legacyProviderConfigured(&fc) && strings.TrimSpace(fc.API.Key) == "" {
		fc.API.Key = s.agent.Cfg.Key
	}
	fc.ensureModelProviders()
	// Prefer live key on active provider display without writing raw key to response.
	if p := modelProviderByID(fc.ModelProviders, fc.ActiveModelProviderID); p != nil {
		if strings.TrimSpace(p.APIKey) == "" && strings.TrimSpace(s.agent.Cfg.Key) != "" {
			p.APIKey = s.agent.Cfg.Key
		}
		if strings.TrimSpace(p.Reasoning) == "" {
			p.Reasoning = s.agent.Cfg.Reasoning
		}
	}
	return fc.ModelProviders, fc.ActiveModelProviderID
}

func (s *appServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.settingsSnapshot())
	case http.MethodPut, http.MethodPatch:
		var body agentSettings
		if !decodeJSONBody(w, r, &body, 1<<20) {
			return
		}
		if err := s.applySettings(body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, s.settingsSnapshot())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) applySettings(body agentSettings) error {
	prevChat := s.agent.effectiveChatTarget()
	resetInstructions := body.AutopilotInstructionsReset != nil && *body.AutopilotInstructionsReset
	if !resetInstructions && body.AutopilotInstructions != nil {
		if _, err := normalizeAutopilotInstructions(*body.AutopilotInstructions); err != nil {
			return err
		}
	}
	cfg := &s.agent.Cfg
	writeProviders := body.ModelProviders != nil
	s.pendingProviders = nil
	s.pendingActiveProvider = ""
	if writeProviders {
		out, active, err := s.resolveModelProviders(body)
		if err != nil {
			return err
		}
		s.pendingProviders = out
		s.pendingActiveProvider = active
		if len(out) == 0 {
			cfg.Key = ""
			cfg.BaseURL = ""
			cfg.HasModelProvider = false
			if s.agent.Client != nil {
				s.agent.Client.APIKey = ""
				s.agent.Client.BaseURL = ""
			}
		} else {
			applyActiveProviderToAgent(s.agent, fileConfig{
				ModelProviders:        out,
				ActiveModelProviderID: active,
			})
			cfg = &s.agent.Cfg
			cfg.HasModelProvider = true
		}
	}
	if raw := strings.TrimSpace(body.BaseURL); raw != "" && !writeProviders {
		resolved, err := normalizeBaseURL(raw)
		if err != nil {
			return err
		}
		cfg.BaseURL = resolved
		if s.agent.Client != nil {
			s.agent.Client.BaseURL = resolved
		}
	}
	if m := strings.TrimSpace(body.Mode); m != "" {
		if m != "ask" && m != "auto" && m != "yolo" {
			return fmt.Errorf("mode must be ask, auto, or yolo")
		}
		cfg.ConversationMode = m
		if strings.TrimSpace(cfg.AgentInstanceID) == "" {
			cfg.Mode = m
		}
	}
	if model := strings.TrimSpace(body.Model); model != "" && !writeProviders {
		cfg.Model = model
	}
	if r := strings.TrimSpace(body.Reasoning); r != "" {
		switch r {
		case "low", "medium", "high", "xhigh", "max":
			cfg.Reasoning = r
		default:
			return fmt.Errorf("reasoning must be low, medium, high, xhigh, or max")
		}
	}
	if body.Web != nil {
		cfg.Web = *body.Web
	}
	if body.Autopilot != nil {
		cfg.Autopilot = *body.Autopilot
	}
	if body.ApprovalPolicyReset != nil && *body.ApprovalPolicyReset {
		cfg.ApprovalPolicy = ""
		cfg.ApprovalPolicyReplace = false
	} else if body.ApprovalPolicy != nil {
		cfg.ApprovalPolicy = strings.TrimSpace(*body.ApprovalPolicy)
		cfg.ApprovalPolicyReplace = cfg.ApprovalPolicy != ""
	}
	if body.ToolAsk != nil {
		cfg.ToolAsk = body.ToolAsk
	}
	if body.ArtifactProxy != nil {
		cfg.ArtifactProxy = *body.ArtifactProxy
	}
	if body.Devcontainer != nil {
		cfg.DevcontainerOff = !*body.Devcontainer
	}
	if body.TraceEnabled != nil || body.TraceDir != nil || body.TraceMatch != nil || body.TraceKeep != nil {
		// Start from the saved value: this agent may not be the one that last
		// changed it, and its own copy would then write a stale switch back.
		cfg.Trace = s.agent.traceSettings()
	}
	if body.TraceEnabled != nil {
		cfg.Trace.Enabled = *body.TraceEnabled
	}
	if body.TraceDir != nil {
		dir := strings.TrimSpace(*body.TraceDir)
		if dir != "" {
			abs, err := filepath.Abs(dir)
			if err != nil {
				return fmt.Errorf("trace dir: %w", err)
			}
			dir = abs
		}
		cfg.Trace.Dir = dir
	}
	if body.TraceMatch != nil {
		m := strings.TrimSpace(*body.TraceMatch)
		if m != "" {
			if _, err := regexp.Compile(m); err != nil {
				return fmt.Errorf("trace match: %w", err)
			}
		}
		cfg.Trace.Match = m
	}
	if body.TraceKeep != nil {
		if *body.TraceKeep < 0 {
			return fmt.Errorf("trace keep: must be 0 or a positive number of records")
		}
		cfg.Trace.Keep = *body.TraceKeep
	}
	if body.OutputFilter != nil {
		cfg.OutputFilter = *body.OutputFilter
	}
	if body.SkillsSh != nil {
		cfg.SkillsOff = !*body.SkillsSh
	}
	if body.OverrideAgentMode != nil {
		cfg.OverrideAgentMode = *body.OverrideAgentMode
	}
	if resetInstructions {
		cfg.AutopilotInstructions = ""
	} else if body.AutopilotInstructions != nil {
		text, err := normalizeAutopilotInstructions(*body.AutopilotInstructions)
		if err != nil {
			return err
		}
		cfg.AutopilotInstructions = text
	}
	if body.MaxSteps != nil {
		if *body.MaxSteps < 1 {
			return fmt.Errorf("max_steps must be positive")
		}
		cfg.MaxSteps = *body.MaxSteps
	}
	if body.MCPParallel != nil {
		if *body.MCPParallel < 1 {
			return fmt.Errorf("mcp_parallel must be positive")
		}
		cfg.MCPParallel = *body.MCPParallel
	}
	if body.AuxiliaryModel != nil {
		cfg.AuxiliaryModel = strings.TrimSpace(*body.AuxiliaryModel)
	}
	if body.DecisionModel != nil {
		cfg.DecisionModel = strings.TrimSpace(*body.DecisionModel)
	}
	if body.VisionProviderID != nil {
		cfg.VisionProviderID = strings.TrimSpace(*body.VisionProviderID)
		if cfg.VisionProviderID == "" {
			cfg.VisionModel = ""
		} else if body.VisionModel != nil {
			cfg.VisionModel = strings.TrimSpace(*body.VisionModel)
		}
	}
	if body.DecisionProviderID != nil {
		cfg.DecisionProviderID = strings.TrimSpace(*body.DecisionProviderID)
		if cfg.DecisionProviderID == "" {
			cfg.DecisionModel = ""
		} else if body.DecisionModel != nil {
			cfg.DecisionModel = strings.TrimSpace(*body.DecisionModel)
		}
	}
	if body.PictureQuality != nil {
		cfg.PictureQuality = *body.PictureQuality
		setPictureQuality(cfg.PictureQuality)
	}
	if body.ScreenAutoFrame != nil {
		cfg.ScreenAutoFrame = *body.ScreenAutoFrame
	}
	if body.ScreenKeepFrames != nil {
		cfg.ScreenKeepFrames = *body.ScreenKeepFrames
	}
	if body.RealtimeDebug != nil {
		cfg.RealtimeDebug = *body.RealtimeDebug
	}
	if body.SafetyPauseSeconds != nil {
		v := *body.SafetyPauseSeconds
		if v < 0 || v > 10 {
			return fmt.Errorf("safety_pause_seconds must be 0..10")
		}
		cfg.SafetyPauseSeconds = v
	}
	setScreenFrameOptions(cfg.ScreenAutoFrame, cfg.ScreenKeepFrames)
	if body.ImageInput != nil {
		cfg.ImageInput = strings.TrimSpace(*body.ImageInput)
		if !strings.EqualFold(cfg.ImageInput, "delegate") {
			cfg.ImageInput = ""
		}
	}
	if body.SpeechProviderID != nil {
		cfg.SpeechProviderID = strings.TrimSpace(*body.SpeechProviderID)
	}
	if cfg.SpeechProviderID == "" {
		cfg.SpeechModel = ""
		cfg.SpeechVoice = ""
		cfg.SpeechSpeed = 0
	} else {
		if body.SpeechModel != nil {
			cfg.SpeechModel = strings.TrimSpace(*body.SpeechModel)
		}
		if body.SpeechVoice != nil {
			cfg.SpeechVoice = strings.TrimSpace(*body.SpeechVoice)
		}
	}
	if body.SpeechSpeed != nil {
		v := *body.SpeechSpeed
		if v < 0 || v > 4 || (v > 0 && v < 0.25) {
			return fmt.Errorf("speech_speed must be 0 or between 0.25 and 4")
		}
		if cfg.SpeechProviderID != "" {
			cfg.SpeechSpeed = v
		}
	}
	if body.SpeechRewrite != nil {
		cfg.SpeechRewrite = *body.SpeechRewrite
	}
	setGenerationPurpose := func(model *string, providerID *string, modelField, providerField *string) {
		if providerID == nil {
			return
		}
		*providerField = strings.TrimSpace(*providerID)
		if *providerField == "" {
			*modelField = ""
		} else if model != nil {
			*modelField = strings.TrimSpace(*model)
		}
	}
	setGenerationPurpose(body.ImageGenerationModel, body.ImageGenerationProviderID, &cfg.ImageGenerationModel, &cfg.ImageGenerationProviderID)
	setGenerationPurpose(body.VideoGenerationModel, body.VideoGenerationProviderID, &cfg.VideoGenerationModel, &cfg.VideoGenerationProviderID)
	setGenerationPurpose(body.AudioGenerationModel, body.AudioGenerationProviderID, &cfg.AudioGenerationModel, &cfg.AudioGenerationProviderID)
	if body.IdleSound != nil {
		cfg.IdleSound = *body.IdleSound
	}
	if body.IdleNotify != nil {
		cfg.IdleNotify = *body.IdleNotify
	}
	if body.ContextLimit != nil {
		if *body.ContextLimit < 1000 {
			return fmt.Errorf("context_limit too small")
		}
		// Active model context wins when curated; otherwise use the global fallback.
		modelLimit := 0
		if writeProviders {
			if ap := modelProviderByID(s.pendingProviders, s.pendingActiveProvider); ap != nil {
				if m := ap.activeModel(); m != nil {
					modelLimit = m.ContextLimit
				}
			}
		}
		if modelLimit < 1000 {
			cfg.ContextLimit = *body.ContextLimit
		}
	}
	if body.Timezone != nil {
		if err := cfg.setTimezone(*body.Timezone); err != nil {
			return fmt.Errorf("timezone: %w", err)
		}
	}
	if body.VoiceProviderID != nil {
		id := strings.TrimSpace(*body.VoiceProviderID)
		cfg.VoiceProviderID = id
		if id == "" {
			cfg.VoiceModel = ""
		} else if m := strings.TrimSpace(body.VoiceModel); m != "" {
			cfg.VoiceModel = m
		} else if strings.TrimSpace(cfg.VoiceModel) == "" {
			return fmt.Errorf("choose a voice model")
		}
		if id != "" && modelProviderByID(s.pendingProviders, id) == nil {
			fc, err := readConfiguration(cfg.ConfigPath)
			if err != nil {
				return err
			}
			fc.ensureModelProviders()
			if modelProviderByID(fc.ModelProviders, id) == nil {
				return fmt.Errorf("voice provider is not configured")
			}
		}
	} else if v := strings.TrimSpace(body.VoiceModel); v != "" {
		cfg.VoiceModel = v
	}
	if body.RealtimeProviderID != nil {
		id := strings.TrimSpace(*body.RealtimeProviderID)
		cfg.RealtimeProviderID = id
		if id == "" {
			cfg.RealtimeModel = ""
		} else if m := strings.TrimSpace(body.RealtimeModel); m != "" {
			cfg.RealtimeModel = m
		} else if strings.TrimSpace(cfg.RealtimeModel) == "" {
			return fmt.Errorf("choose a realtime model")
		}
		providerKind := ""
		if id != "" {
			if p := modelProviderByID(s.pendingProviders, id); p != nil {
				providerKind = detectProviderKind(p.BaseURL, p.Kind)
			} else {
				fc, err := readConfiguration(cfg.ConfigPath)
				if err != nil {
					return err
				}
				fc.ensureModelProviders()
				p := modelProviderByID(fc.ModelProviders, id)
				if p == nil {
					return fmt.Errorf("realtime provider is not configured")
				}
				providerKind = detectProviderKind(p.BaseURL, p.Kind)
			}
		}
		voice, err := normalizeRealtimeVoiceFor(body.RealtimeVoice, providerKind)
		if err != nil {
			return err
		}
		cfg.RealtimeVoice = voice
	}
	if body.SearchKind != nil {
		kind := strings.TrimSpace(*body.SearchKind)
		switch kind {
		case "", "brave", "url", "openai":
		default:
			return fmt.Errorf("search kind must be brave, url, or openai")
		}
		cfg.Search.Kind = kind
		if body.SearchURL != nil {
			cfg.Search.URL = strings.TrimSpace(*body.SearchURL)
		}
		if body.SearchModel != nil {
			cfg.Search.Model = strings.TrimSpace(*body.SearchModel)
		}
		if body.SearchAPIKey != nil && strings.TrimSpace(*body.SearchAPIKey) != "" {
			cfg.Search.APIKey = strings.TrimSpace(*body.SearchAPIKey)
		}
		if kind == "url" && strings.TrimSpace(cfg.Search.URL) == "" {
			return fmt.Errorf("search URL required")
		}
		if (kind == "brave" || kind == "openai") && strings.TrimSpace(cfg.Search.APIKey) == "" {
			return fmt.Errorf("search API key required")
		}
		if _, err := searchEndpoint(cfg.Search, "q"); kind != "" && kind != "openai" && err != nil {
			return err
		}
		cfg.Web = cfg.Search.enabled() && !cfg.DisableExternal
	}
	writeProviderKey := body.APIKey != nil && !writeProviders
	writeOpenAIKey := body.OpenAIAPIKey != nil
	if writeProviderKey {
		k := strings.TrimSpace(*body.APIKey)
		cfg.Key = k
		if s.agent.Client == nil {
			s.agent.Client = NewClient(k)
			s.agent.Client.BaseURL = cfg.BaseURL
			s.agent.Client.Spend = agentSpendHook(s.agent)
		} else {
			s.agent.Client.APIKey = k
		}
	}
	if writeOpenAIKey {
		k := strings.TrimSpace(*body.OpenAIAPIKey)
		if k == "" {
			cfg.ExternalClient = nil
		} else if cfg.ExternalClient == nil {
			cfg.ExternalClient = NewClient(k)
		} else {
			cfg.ExternalClient.APIKey = k
		}
	}
	writeInstructions := resetInstructions || body.AutopilotInstructions != nil
	if err := s.persistAgentConfig(writeProviderKey || writeProviders, writeOpenAIKey, writeInstructions); err != nil {
		return fmt.Errorf("persist config: %w", err)
	}
	if writeProviders {
		s.budgetCache.invalidate()
	}
	s.agent.noteEncryptedReasoningOnModelChange(prevChat)
	return nil
}

func (s *appServer) resolveModelProviders(body agentSettings) ([]modelProvider, string, error) {
	if len(body.ModelProviders) == 0 {
		return []modelProvider{}, "", nil
	}
	existing, _ := s.loadModelProvidersForSettings()
	byID := map[string]modelProvider{}
	for _, p := range existing {
		byID[p.ID] = p
	}
	out := make([]modelProvider, 0, len(body.ModelProviders))
	for _, in := range body.ModelProviders {
		p := modelProvider{
			ID:            strings.TrimSpace(in.ID),
			Name:          strings.TrimSpace(in.Name),
			BaseURL:       strings.TrimSpace(in.BaseURL),
			Kind:          strings.TrimSpace(in.Kind),
			Model:         strings.TrimSpace(in.Model),
			Reasoning:     strings.TrimSpace(in.Reasoning),
			ActiveModelID: strings.TrimSpace(in.ActiveModelID),
			Models:        in.Models,
		}
		if p.BaseURL == "" {
			return nil, "", fmt.Errorf("provider base_url required")
		}
		resolved, err := normalizeBaseURL(p.BaseURL)
		if err != nil {
			return nil, "", fmt.Errorf("provider %q: %w", p.Name, err)
		}
		p.BaseURL = resolved
		switch strings.ToLower(p.Kind) {
		case "", "auto", "openai", "openrouter", "litellm", "local", "opencode":
			if p.Kind == "" {
				p.Kind = "auto"
			}
		default:
			return nil, "", fmt.Errorf("provider %q: invalid kind %q", p.Name, p.Kind)
		}
		if prev, ok := byID[p.ID]; ok {
			p.APIKey = prev.APIKey
			p.ManagementKey = prev.ManagementKey
		}
		if k := strings.TrimSpace(in.APIKey); k != "" {
			p.APIKey = k
		}
		if k := strings.TrimSpace(in.ManagementKey); k != "" {
			p.ManagementKey = k
		}
		if p.ID == "" {
			p.ID = newModelProviderID()
		}
		if p.Name == "" {
			p.Name = p.BaseURL
		}
		cleaned := make([]providerModel, 0, len(p.Models))
		for _, m := range p.Models {
			nm, err := normalizeProviderModel(m)
			if err != nil {
				return nil, "", fmt.Errorf("provider %q: %w", p.Name, err)
			}
			cleaned = append(cleaned, nm)
		}
		p.Models = cleaned
		if detectProviderKind(p.BaseURL, p.Kind) == "opencode" {
			// A model saved without an endpoint falls back to the provider URL
			// and would miss its family and the Go subscription.
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			fillOpenCodeModelBases(ctx, &p)
			cancel()
		}
		if p.Reasoning != "" {
			switch p.Reasoning {
			case "low", "medium", "high", "xhigh", "max":
			default:
				return nil, "", fmt.Errorf("provider %q: invalid reasoning", p.Name)
			}
		}
		p.ensureProviderModels()
		out = append(out, p)
	}
	active := strings.TrimSpace(body.ActiveModelProviderID)
	if active == "" || modelProviderByID(out, active) == nil {
		active = out[0].ID
	}
	return out, active, nil
}

func (s *appServer) configPath() string {
	if s.agent != nil {
		return s.agent.Cfg.ConfigPath
	}
	return ""
}

func (s *appServer) handleClientConnections(w http.ResponseWriter, r *http.Request) {
	path := s.configPath()
	switch r.Method {
	case http.MethodGet:
		f, err := readClientConnections(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, f.public())
	case http.MethodPut, http.MethodPatch:
		var body struct {
			Connections *[]connectionProfile `json:"connections"`
			ActiveID    *string              `json:"active_id"`
		}
		if !decodeJSONBody(w, r, &body, 1<<20) {
			return
		}
		if err := updateClientConnections(path, func(f *clientConnectionsFile) {
			if body.Connections != nil {
				prevByID := map[string]connectionProfile{}
				for _, c := range f.Connections {
					prevByID[c.ID] = c
				}
				next := *body.Connections
				for i := range next {
					if strings.TrimSpace(next[i].AccessSecret) != "" {
						continue
					}
					if prev, ok := prevByID[strings.TrimSpace(next[i].ID)]; ok && prev.AccessSecret != "" {
						next[i].AccessSecret = prev.AccessSecret
					}
				}
				f.Connections = next
			}
			if body.ActiveID != nil {
				f.ActiveID = strings.TrimSpace(*body.ActiveID)
			}
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		f, err := readClientConnections(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, f.public())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) handleGuiPrefs(w http.ResponseWriter, r *http.Request) {
	path := s.configPath()
	switch r.Method {
	case http.MethodGet:
		p, err := readGuiPrefs(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{
			"connect":              p.Connect,
			"access_secret":        p.AccessSecret,
			"connections":          p.publicConnections(),
			"active_connection_id": p.ActiveConnectionID,
			"bg_light":             p.BgLight,
			"bg_dark":              p.BgDark,
			"themes":               p.Themes,
			"active_theme":         p.ActiveTheme,
			"color_scheme":         colorSchemeOrAuto(p.ColorScheme),
			"workspace_id":         p.WorkspaceID,
			"window_width":         p.WindowWidth,
			"window_height":        p.WindowHeight,
			"sidebar_open":         p.SidebarOpen,
			"sidebar_tab":          p.SidebarTab,
			"sidebar_width":        p.SidebarWidth,
			"nav_width":            p.NavWidth,
			"growth_logo":          p.GrowthLogo == nil || *p.GrowthLogo,
		})
	case http.MethodPut, http.MethodPatch:
		var body struct {
			Connect            *string              `json:"connect"`
			AccessSecret       *string              `json:"access_secret"`
			Connections        *[]connectionProfile `json:"connections"`
			ActiveConnectionID *string              `json:"active_connection_id"`
			BgLight            *string              `json:"bg_light"`
			BgDark             *string              `json:"bg_dark"`
			Themes             *[]themeRecord       `json:"themes"`
			ActiveTheme        *string              `json:"active_theme"`
			ColorScheme        *string              `json:"color_scheme"`
			WorkspaceID        *string              `json:"workspace_id"`
			SidebarOpen        *bool                `json:"sidebar_open"`
			SidebarTab         *string              `json:"sidebar_tab"`
			SidebarWidth       *int                 `json:"sidebar_width"`
			NavWidth           *int                 `json:"nav_width"`
			GrowthLogo         *bool                `json:"growth_logo"`
		}
		if !decodeJSONBody(w, r, &body, 1<<20) {
			return
		}
		if err := updateGuiPrefs(path, func(p *guiPrefs) {
			if body.Connections != nil {
				prevByID := map[string]connectionProfile{}
				for _, c := range p.Connections {
					prevByID[c.ID] = c
				}
				next := *body.Connections
				for i := range next {
					if strings.TrimSpace(next[i].AccessSecret) != "" {
						continue
					}
					if prev, ok := prevByID[strings.TrimSpace(next[i].ID)]; ok && prev.AccessSecret != "" {
						next[i].AccessSecret = prev.AccessSecret
					}
				}
				p.Connections = next
			}
			if body.ActiveConnectionID != nil {
				p.ActiveConnectionID = strings.TrimSpace(*body.ActiveConnectionID)
			}
			if body.Connect != nil {
				p.Connect = strings.TrimSpace(*body.Connect)
				if p.Connect == "" {
					p.AccessSecret = ""
				} else if body.AccessSecret != nil {
					p.AccessSecret = strings.TrimSpace(*body.AccessSecret)
				}
			} else if body.AccessSecret != nil {
				p.AccessSecret = strings.TrimSpace(*body.AccessSecret)
			}
			if body.BgLight != nil {
				if c, ok := normalizeBgColor(*body.BgLight); ok {
					p.BgLight = c
				}
			}
			if body.BgDark != nil {
				if c, ok := normalizeBgColor(*body.BgDark); ok {
					p.BgDark = c
				}
			}
			if body.Themes != nil {
				p.Themes = cleanThemeRecords(*body.Themes)
			}
			if body.ColorScheme != nil {
				if scheme, ok := normalizeColorScheme(*body.ColorScheme); ok {
					p.ColorScheme = scheme
				}
			}
			if body.ActiveTheme != nil {
				id := strings.TrimSpace(*body.ActiveTheme)
				ok := id == "" || id == "keimling"
				for _, t := range p.Themes {
					if t.ID == id {
						ok = true
					}
				}
				if ok {
					p.ActiveTheme = id
				}
			}
			if body.WorkspaceID != nil {
				p.WorkspaceID = strings.TrimSpace(*body.WorkspaceID)
			}
			if body.SidebarOpen != nil {
				p.SidebarOpen = body.SidebarOpen
			}
			if body.SidebarTab != nil {
				switch strings.TrimSpace(*body.SidebarTab) {
				case "now", "artifacts", "context", "connections", "instructions", "agents":
					p.SidebarTab = strings.TrimSpace(*body.SidebarTab)
				}
			}
			if body.SidebarWidth != nil && *body.SidebarWidth >= 280 && *body.SidebarWidth <= 4000 {
				p.SidebarWidth = *body.SidebarWidth
			}
			if body.NavWidth != nil && *body.NavWidth >= 120 && *body.NavWidth <= 4000 {
				p.NavWidth = *body.NavWidth
			}
			if body.GrowthLogo != nil {
				p.GrowthLogo = body.GrowthLogo
			}
			normalizeConnectionProfiles(p)
			// If only legacy connect was patched without connections array, sync profiles.
			if body.Connections == nil && body.Connect != nil {
				_ = body
				connect := strings.TrimSpace(*body.Connect)
				secret := ""
				if body.AccessSecret != nil {
					secret = strings.TrimSpace(*body.AccessSecret)
				} else {
					secret = p.AccessSecret
				}
				if connect == "" {
					p.ActiveConnectionID = localConnectionID
				} else {
					matched := false
					for i := range p.Connections {
						c := &p.Connections[i]
						if c.Kind == connectionKindRemote && c.URL == connect {
							if body.AccessSecret != nil {
								c.AccessSecret = secret
							}
							p.ActiveConnectionID = c.ID
							matched = true
							break
						}
					}
					if !matched {
						id := newConnectionID(connectionKindRemote)
						p.Connections = append(p.Connections, connectionProfile{
							ID: id, Name: "Remote", Kind: connectionKindRemote, URL: connect, AccessSecret: secret,
						})
						p.ActiveConnectionID = id
					}
				}
				normalizeConnectionProfiles(p)
			}
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		p, err := readGuiPrefs(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, p)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) persistAgentConfig(writeProviderKey, writeOpenAIKey, writeAutopilotInstructions bool) error {
	path := strings.TrimSpace(s.agent.Cfg.ConfigPath)
	if path == "" {
		return nil
	}
	cfg := &s.agent.Cfg
	providers := s.pendingProviders
	active := s.pendingActiveProvider
	return updateConfiguration(path, func(fc *fileConfig) {
		if providers != nil && len(providers) == 0 {
			fc.ModelProviders = []modelProvider{}
			fc.ActiveModelProviderID = ""
			fc.API.Key = ""
			fc.API.KeyFile = ""
			fc.API.BaseURL = ""
			fc.API.Model = ""
		} else {
			if providers != nil {
				fc.ModelProviders = providers
				fc.ActiveModelProviderID = active
				fc.ensureModelProviders()
			}
			fc.API.BaseURL = cfg.BaseURL
			fc.API.Model = cfg.Model
			if writeProviderKey {
				fc.API.Key = cfg.Key
				fc.API.KeyFile = ""
				if p := modelProviderByID(fc.ModelProviders, fc.ActiveModelProviderID); p != nil && cfg.Key != "" {
					p.APIKey = cfg.Key
				}
			}
			if len(fc.ModelProviders) > 0 {
				fc.ensureModelProviders()
			}
		}
		fc.API.Mode = cfg.storedMode()
		web := cfg.Web
		fc.Features.WebSearch = &web
		auto := cfg.Autopilot
		fc.Features.Autopilot = &auto
		if writeAutopilotInstructions {
			fc.Features.AutopilotInstructions = cfg.AutopilotInstructions
		}
		if cfg.ApprovalPolicyReplace {
			fc.Features.ApprovalPolicy = cfg.ApprovalPolicy
		} else {
			fc.Features.ApprovalPolicy = ""
		}
		fc.Features.ToolAsk = cfg.ToolAsk
		fc.Features.ArtifactProxy = cfg.ArtifactProxy
		fc.Trace = cfg.Trace
		fc.Features.OutputFilter = cfg.OutputFilter
		skillsSh := !cfg.SkillsOff
		fc.Features.SkillsSh = &skillsSh
		devcontainer := !cfg.DevcontainerOff
		fc.Features.Devcontainer = &devcontainer
		fc.OverrideAgentMode = cfg.OverrideAgentMode
		fc.Reasoning = cfg.Reasoning
		fc.VoiceModel = cfg.VoiceModel
		fc.AuxiliaryModel = cfg.AuxiliaryModel
		fc.DecisionModel = cfg.DecisionModel
		fc.VoiceProviderID = cfg.VoiceProviderID
		fc.VisionModel = cfg.VisionModel
		fc.VisionProviderID = cfg.VisionProviderID
		fc.DecisionProviderID = cfg.DecisionProviderID
		fc.ImageInput = cfg.ImageInput
		fc.PictureQuality = cfg.PictureQuality
		autoFrame := cfg.ScreenAutoFrame
		fc.ScreenAutoFrame = &autoFrame
		fc.ScreenKeepFrames = cfg.ScreenKeepFrames
		fc.RealtimeDebug = cfg.RealtimeDebug
		safetyPause := cfg.SafetyPauseSeconds
		fc.SafetyPauseSeconds = &safetyPause
		fc.SpeechModel = cfg.SpeechModel
		fc.SpeechProviderID = cfg.SpeechProviderID
		fc.SpeechVoice = cfg.SpeechVoice
		fc.SpeechSpeed = cfg.SpeechSpeed
		speechRewrite := cfg.SpeechRewrite
		fc.SpeechRewrite = &speechRewrite
		fc.ImageGenerationModel = cfg.ImageGenerationModel
		fc.ImageGenerationProvider = cfg.ImageGenerationProviderID
		fc.VideoGenerationModel = cfg.VideoGenerationModel
		fc.VideoGenerationProvider = cfg.VideoGenerationProviderID
		fc.AudioGenerationModel = cfg.AudioGenerationModel
		fc.AudioGenerationProvider = cfg.AudioGenerationProviderID
		fc.Features.IdleSound = cfg.IdleSound
		fc.Features.IdleNotify = cfg.IdleNotify
		fc.RealtimeModel = cfg.RealtimeModel
		fc.RealtimeProviderID = cfg.RealtimeProviderID
		fc.RealtimeVoice = cfg.RealtimeVoice
		fc.Search = cfg.Search
		fc.ServicesChosen = true
		fc.MaxSteps = cfg.MaxSteps
		fc.MCPParallel = cfg.MCPParallel
		fc.ContextLimit = cfg.ContextLimit
		fc.Timezone = cfg.Timezone
		if writeOpenAIKey {
			k := ""
			if cfg.ExternalClient != nil {
				k = strings.TrimSpace(cfg.ExternalClient.APIKey)
			}
			fc.OpenAI.Key = k
			fc.OpenAI.KeyFile = ""
			if fc.Search.Kind == "openai" && k != "" {
				fc.Search.APIKey = k
				cfg.Search.APIKey = k
			}
		}
	})
}
