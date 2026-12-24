package main

import (
	"math"
	"strings"
	"time"
)

// usageInfo is one model response's normalized usage, shared by the ledger,
// the session estimate and every provider transport.
type usageInfo struct {
	Requests           int64    `json:"requests,omitempty"`
	InputTokens        int64    `json:"input_tokens,omitempty"`
	OutputTokens       int64    `json:"output_tokens,omitempty"`
	CachedReadTokens   int64    `json:"cached_read_tokens,omitempty"`
	CacheWriteTokens   int64    `json:"cache_write_tokens,omitempty"`    // 5m/default TTL
	CacheWrite1hTokens int64    `json:"cache_write_1h_tokens,omitempty"` // 1h TTL
	AudioCacheTokens   int64    `json:"audio_cache_tokens,omitempty"`
	ImageInputTokens   int64    `json:"image_input_tokens,omitempty"`
	AudioInputTokens   int64    `json:"audio_input_tokens,omitempty"`
	ImageOutputTokens  int64    `json:"image_output_tokens,omitempty"`
	AudioOutputTokens  int64    `json:"audio_output_tokens,omitempty"`
	ReasoningTokens    int64    `json:"reasoning_tokens,omitempty"`
	WebSearchRequests  int64    `json:"web_search_requests,omitempty"`
	ProviderCostUSD    *float64 `json:"provider_cost_usd,omitempty"`
}

func (u *usageInfo) add(v usageInfo) {
	if v.Requests > 0 {
		u.Requests += v.Requests
	}
	u.InputTokens += v.InputTokens
	u.OutputTokens += v.OutputTokens
	u.CachedReadTokens += v.CachedReadTokens
	u.CacheWriteTokens += v.CacheWriteTokens
	u.CacheWrite1hTokens += v.CacheWrite1hTokens
	u.AudioCacheTokens += v.AudioCacheTokens
	u.ImageInputTokens += v.ImageInputTokens
	u.AudioInputTokens += v.AudioInputTokens
	u.ImageOutputTokens += v.ImageOutputTokens
	u.AudioOutputTokens += v.AudioOutputTokens
	u.ReasoningTokens += v.ReasoningTokens
	u.WebSearchRequests += v.WebSearchRequests
}

func (u usageInfo) empty() bool {
	return u.Requests == 0 && u.InputTokens == 0 && u.OutputTokens == 0 &&
		u.CachedReadTokens == 0 && u.CacheWriteTokens == 0 && u.CacheWrite1hTokens == 0 &&
		u.AudioCacheTokens == 0 && u.ImageInputTokens == 0 && u.AudioInputTokens == 0 &&
		u.ImageOutputTokens == 0 && u.AudioOutputTokens == 0 && u.ReasoningTokens == 0 &&
		u.WebSearchRequests == 0 && u.ProviderCostUSD == nil
}

type anthropicCacheCreation struct {
	Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
	Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
}

type serverToolUseUsage struct {
	ToolCallsRequested int64 `json:"tool_calls_requested"`
	ToolCallsExecuted  int64 `json:"tool_calls_executed"`
	WebSearchRequests  int64 `json:"web_search_requests"`
}

// responseUsage is the Responses API usage object (OpenAI and OpenRouter).
type responseUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
	InputDetails struct {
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
	} `json:"input_tokens_details"`
	OutputDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
		AudioTokens     int64 `json:"audio_tokens"`
		ImageTokens     int64 `json:"image_tokens"`
		ThinkingTokens  int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	Cost                     *float64                `json:"cost"`
	ServerToolUse            serverToolUseUsage      `json:"server_tool_use"`
	ServerToolUseDetails     serverToolUseUsage      `json:"server_tool_use_details"`
	CacheCreation            *anthropicCacheCreation `json:"cache_creation"`
	CacheCreationInputTokens int64                   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                   `json:"cache_read_input_tokens"`
}

func responseUsageToUsage(u responseUsage) usageInfo {
	out := usageInfo{
		Requests:     1,
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
	}
	cachedRead := u.InputDetails.CachedTokens
	if cachedRead == 0 && u.CacheReadInputTokens > 0 {
		cachedRead = u.CacheReadInputTokens
	}
	out.CachedReadTokens = cachedRead

	writeTotal := u.InputDetails.CacheWriteTokens
	if writeTotal == 0 {
		writeTotal = u.CacheCreationInputTokens
	}
	write1h := u.InputDetails.CacheWriteTokensDetails.TTL1hTokens
	if u.CacheCreation != nil && u.CacheCreation.Ephemeral1hInputTokens > 0 {
		write1h = u.CacheCreation.Ephemeral1hInputTokens
	}
	if writeTotal == 0 && u.CacheCreation != nil {
		writeTotal = u.CacheCreation.Ephemeral5mInputTokens + u.CacheCreation.Ephemeral1hInputTokens
	}
	if write1h > writeTotal {
		write1h = writeTotal
	}
	out.CacheWrite1hTokens = write1h
	if writeTotal > write1h {
		out.CacheWriteTokens = writeTotal - write1h
	}

	out.AudioCacheTokens = u.InputDetails.AudioCacheTokens
	if out.AudioCacheTokens == 0 {
		out.AudioCacheTokens = u.InputDetails.CachedAudioTokens
	}
	out.ImageInputTokens = u.InputDetails.ImageTokens
	out.AudioInputTokens = u.InputDetails.AudioTokens

	reasoning := u.OutputDetails.ReasoningTokens
	if reasoning == 0 {
		reasoning = u.OutputDetails.ThinkingTokens
	}
	out.ReasoningTokens = reasoning
	out.AudioOutputTokens = u.OutputDetails.AudioTokens
	out.ImageOutputTokens = u.OutputDetails.ImageTokens

	out.WebSearchRequests = u.ServerToolUseDetails.WebSearchRequests
	if out.WebSearchRequests == 0 {
		out.WebSearchRequests = u.ServerToolUse.WebSearchRequests
	}
	if u.Cost != nil {
		cost := *u.Cost
		out.ProviderCostUSD = &cost
	}
	return out
}

func basePriceFields(m *providerModel) modelPriceTier {
	return modelPriceTier{
		modelPriceFields: modelPriceFields{
			PromptPrice:            m.PromptPrice,
			CompletionPrice:        m.CompletionPrice,
			RequestPrice:           m.RequestPrice,
			InputCacheReadPrice:    m.InputCacheReadPrice,
			InputCacheWritePrice:   m.InputCacheWritePrice,
			InputCacheWrite1hPrice: m.InputCacheWrite1hPrice,
			InputAudioCachePrice:   m.InputAudioCachePrice,
			ImagePrice:             m.ImagePrice,
			ImageTokenPrice:        m.ImageTokenPrice,
			ImageOutputPrice:       m.ImageOutputPrice,
			ImageRequestPrice:      m.ImageRequestPrice,
			AudioPrice:             m.AudioPrice,
			AudioOutputPrice:       m.AudioOutputPrice,
			WebSearchPrice:         m.WebSearchPrice,
			InternalReasoningPrice: m.InternalReasoningPrice,
		},
	}
}

func overlayPriceFields(dst *modelPriceTier, src modelPriceTier) {
	set := func(d *string, s string) {
		if strings.TrimSpace(s) != "" {
			*d = s
		}
	}
	set(&dst.PromptPrice, src.PromptPrice)
	set(&dst.CompletionPrice, src.CompletionPrice)
	set(&dst.RequestPrice, src.RequestPrice)
	set(&dst.InputCacheReadPrice, src.InputCacheReadPrice)
	set(&dst.InputCacheWritePrice, src.InputCacheWritePrice)
	set(&dst.InputCacheWrite1hPrice, src.InputCacheWrite1hPrice)
	set(&dst.InputAudioCachePrice, src.InputAudioCachePrice)
	set(&dst.ImagePrice, src.ImagePrice)
	set(&dst.ImageTokenPrice, src.ImageTokenPrice)
	set(&dst.ImageOutputPrice, src.ImageOutputPrice)
	set(&dst.ImageRequestPrice, src.ImageRequestPrice)
	set(&dst.AudioPrice, src.AudioPrice)
	set(&dst.AudioOutputPrice, src.AudioOutputPrice)
	set(&dst.WebSearchPrice, src.WebSearchPrice)
	set(&dst.InternalReasoningPrice, src.InternalReasoningPrice)
}

func hhmmMinutes(v int) (int, bool) {
	if v < 0 || v > 2359 {
		return 0, false
	}
	h, m := v/100, v%100
	if h > 23 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func tierTimeMatches(t modelPriceTier, at time.Time) bool {
	if len(t.UTCDays) > 0 {
		day := strings.ToLower(at.UTC().Weekday().String())
		found := false
		for _, d := range t.UTCDays {
			if strings.ToLower(strings.TrimSpace(d)) == day {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if t.UTCStart == nil && t.UTCEnd == nil {
		return true
	}
	if t.UTCStart == nil || t.UTCEnd == nil {
		return false
	}
	start, ok1 := hhmmMinutes(*t.UTCStart)
	end, ok2 := hhmmMinutes(*t.UTCEnd)
	if !ok1 || !ok2 {
		return false
	}
	utc := at.UTC()
	now := utc.Hour()*60 + utc.Minute()
	if *t.UTCEnd == 0 {
		end = 24 * 60
	}
	if start == end {
		return true
	}
	if start < end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

func tierTierApplies(t modelPriceTier, inputTokens int64, at time.Time) bool {
	if !tierTimeMatches(t, at) {
		return false
	}
	if t.MinPromptTokens > 0 && inputTokens <= int64(t.MinPromptTokens) {
		return false
	}
	return true
}

// effectivePriceFields applies matching pricing overrides. Entries without a
// min_prompt_tokens condition apply in order; then only the matching entry with
// the highest min_prompt_tokens applies on top of the base prices.
func effectivePriceFields(m *providerModel, inputTokens int64, at time.Time) modelPriceTier {
	eff := basePriceFields(m)
	if m == nil || len(m.PricingTiers) == 0 {
		return eff
	}
	for _, t := range m.PricingTiers {
		if t.MinPromptTokens > 0 {
			continue
		}
		if tierTimeMatches(t, at) {
			overlayPriceFields(&eff, t)
		}
	}
	best := -1
	for i, t := range m.PricingTiers {
		if t.MinPromptTokens <= 0 || !tierTierApplies(t, inputTokens, at) {
			continue
		}
		if best < 0 || t.MinPromptTokens > m.PricingTiers[best].MinPromptTokens {
			best = i
		}
	}
	if best >= 0 {
		overlayPriceFields(&eff, m.PricingTiers[best])
	}
	return eff
}

func priceValue(s string) (float64, bool) {
	v, ok := parseUSDPerToken(s)
	if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func firstPrice(values ...string) (float64, bool) {
	for _, s := range values {
		if v, ok := priceValue(s); ok {
			return v, true
		}
	}
	return 0, false
}

// priceUsage prices one response, preferring provider-reported cost. It returns
// priced=false only when neither a provider cost nor any usable model price is
// known.
func priceUsage(u usageInfo, m *providerModel, at time.Time) (float64, bool) {
	if u.ProviderCostUSD != nil {
		return *u.ProviderCostUSD, true
	}
	if m == nil || !m.hasPricing() {
		return 0, false
	}
	eff := effectivePriceFields(m, u.InputTokens, at)
	var total float64
	add := func(tokens int64, value float64, ok bool) {
		if tokens > 0 && ok {
			total += float64(tokens) * value
		}
	}
	addPrice := func(tokens int64, values ...string) {
		v, ok := firstNonEmptyPrice(values...)
		add(tokens, v, ok)
	}

	promptVal, _ := priceValue(eff.PromptPrice)
	completionVal, _ := priceValue(eff.CompletionPrice)

	// Request fee, including fixed image-route requests where configured.
	reqPrice, okReq := firstPrice(eff.RequestPrice)
	if !okReq && u.ImageOutputTokens > 0 {
		reqPrice, okReq = priceValue(eff.ImageRequestPrice)
	}
	requests := u.Requests
	if requests == 0 {
		requests = 1
	}
	add(requests, reqPrice, okReq)

	// Input tokens: peel off specialized buckets first so every token is
	// charged once, with specialized prices falling back to the base prompt rate.
	remainingIn := u.InputTokens
	takeIn := func(n int64) int64 {
		if n <= 0 || remainingIn <= 0 {
			return 0
		}
		if n > remainingIn {
			n = remainingIn
		}
		remainingIn -= n
		return n
	}
	audioCache := u.AudioCacheTokens
	if audioCache > remainingIn {
		audioCache = remainingIn
	}
	cachedRead := u.CachedReadTokens
	audioIn := u.AudioInputTokens
	if audioCache > 0 {
		if cachedRead > audioCache {
			cachedRead -= audioCache
		} else {
			cachedRead = 0
		}
		if audioIn > audioCache {
			audioIn -= audioCache
		} else {
			audioIn = 0
		}
	}
	addPrice(takeIn(audioCache), eff.InputAudioCachePrice, eff.InputCacheReadPrice, eff.AudioPrice, eff.PromptPrice)
	addPrice(takeIn(u.CacheWrite1hTokens), eff.InputCacheWrite1hPrice, eff.InputCacheWritePrice, eff.PromptPrice)
	addPrice(takeIn(u.CacheWriteTokens), eff.InputCacheWritePrice, eff.PromptPrice)
	addPrice(takeIn(cachedRead), eff.InputCacheReadPrice, eff.PromptPrice)
	addPrice(takeIn(u.ImageInputTokens), eff.ImageTokenPrice, eff.ImagePrice, eff.PromptPrice)
	addPrice(takeIn(audioIn), eff.AudioPrice, eff.PromptPrice)
	add(remainingIn, promptVal, promptVal > 0 || eff.PromptPrice != "")

	// Output tokens: reasoning, audio and image subsets are peeled off before
	// the base completion rate.
	remainingOut := u.OutputTokens
	takeOut := func(n int64) int64 {
		if n <= 0 || remainingOut <= 0 {
			return 0
		}
		if n > remainingOut {
			n = remainingOut
		}
		remainingOut -= n
		return n
	}
	addPrice(takeOut(u.ImageOutputTokens), eff.ImageOutputPrice, eff.CompletionPrice)
	addPrice(takeOut(u.AudioOutputTokens), eff.AudioOutputPrice, eff.CompletionPrice)
	addPrice(takeOut(u.ReasoningTokens), eff.InternalReasoningPrice, eff.CompletionPrice)
	add(remainingOut, completionVal, completionVal > 0 || eff.CompletionPrice != "")

	// Web search is a per-operation charge, independent of tokens.
	if u.WebSearchRequests > 0 {
		wsPrice, wsOK := firstPrice(eff.WebSearchPrice)
		add(u.WebSearchRequests, wsPrice, wsOK)
	}
	return total, true
}

func firstNonEmptyPrice(values ...string) (float64, bool) {
	for _, s := range values {
		if strings.TrimSpace(s) != "" {
			if v, ok := priceValue(s); ok {
				return v, true
			}
			// The first configured price is authoritative even when invalid;
			// do not silently fall back to another field after a typo.
			return 0, false
		}
	}
	return 0, false
}

// estimateSessionUSD is the original token-only entry point kept for callers
// that only know input/output token counts.
func estimateSessionUSD(inputTokens, outputTokens int64, m *providerModel) (*float64, bool) {
	if m == nil {
		return nil, false
	}
	usd, ok := priceUsage(usageInfo{
		Requests:     1,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
	}, m, time.Now().UTC())
	if !ok {
		return nil, false
	}
	return &usd, true
}

type chatUsageDetails struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	PromptTokensDetails struct {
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
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
		AudioTokens     int64 `json:"audio_tokens"`
		ImageTokens     int64 `json:"image_tokens"`
	} `json:"completion_tokens_details"`
	Cost                     *float64                `json:"cost"`
	ResponseCost             *float64                `json:"response_cost"`
	TotalCost                *float64                `json:"total_cost"`
	ServerToolUse            serverToolUseUsage      `json:"server_tool_use"`
	ServerToolUseDetails     serverToolUseUsage      `json:"server_tool_use_details"`
	CacheCreation            *anthropicCacheCreation `json:"cache_creation"`
	CacheCreationInputTokens int64                   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                   `json:"cache_read_input_tokens"`
}

func chatUsageToUsage(u chatUsageDetails) usageInfo {
	out := usageInfo{
		Requests:     1,
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
	}
	cachedRead := u.PromptTokensDetails.CachedTokens
	if cachedRead == 0 && u.CacheReadInputTokens > 0 {
		cachedRead = u.CacheReadInputTokens
	}
	out.CachedReadTokens = cachedRead

	writeTotal := u.PromptTokensDetails.CacheWriteTokens
	if writeTotal == 0 {
		writeTotal = u.CacheCreationInputTokens
	}
	write1h := u.PromptTokensDetails.CacheWriteTokensDetails.TTL1hTokens
	if u.CacheCreation != nil && u.CacheCreation.Ephemeral1hInputTokens > 0 {
		write1h = u.CacheCreation.Ephemeral1hInputTokens
	}
	if writeTotal == 0 && u.CacheCreation != nil {
		writeTotal = u.CacheCreation.Ephemeral5mInputTokens + u.CacheCreation.Ephemeral1hInputTokens
	}
	if write1h > writeTotal {
		write1h = writeTotal
	}
	out.CacheWrite1hTokens = write1h
	if writeTotal > write1h {
		out.CacheWriteTokens = writeTotal - write1h
	}

	out.AudioCacheTokens = u.PromptTokensDetails.AudioCacheTokens
	if out.AudioCacheTokens == 0 {
		out.AudioCacheTokens = u.PromptTokensDetails.CachedAudioTokens
	}
	out.ImageInputTokens = u.PromptTokensDetails.ImageTokens
	out.AudioInputTokens = u.PromptTokensDetails.AudioTokens
	out.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
	out.AudioOutputTokens = u.CompletionTokensDetails.AudioTokens
	out.ImageOutputTokens = u.CompletionTokensDetails.ImageTokens
	out.WebSearchRequests = u.ServerToolUseDetails.WebSearchRequests
	if out.WebSearchRequests == 0 {
		out.WebSearchRequests = u.ServerToolUse.WebSearchRequests
	}
	cost := u.Cost
	if cost == nil {
		cost = u.ResponseCost
	}
	if cost == nil {
		cost = u.TotalCost
	}
	if cost != nil {
		c := *cost
		out.ProviderCostUSD = &c
	}
	return out
}

type messagesUsageDetails struct {
	InputTokens              int64                   `json:"input_tokens"`
	OutputTokens             int64                   `json:"output_tokens"`
	CacheCreationInputTokens int64                   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                   `json:"cache_read_input_tokens"`
	CacheCreation            *anthropicCacheCreation `json:"cache_creation"`
	OutputTokensDetails      *struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	ServerToolUse        *serverToolUseUsage `json:"server_tool_use"`
	ServerToolUseDetails *serverToolUseUsage `json:"server_tool_use_details"`
	Cost                 *float64            `json:"cost"`
	ResponseCost         *float64            `json:"response_cost"`
}

func messagesUsageToUsage(u messagesUsageDetails) usageInfo {
	writeTotal := u.CacheCreationInputTokens
	write1h := int64(0)
	write5m := int64(0)
	if u.CacheCreation != nil {
		write5m = u.CacheCreation.Ephemeral5mInputTokens
		write1h = u.CacheCreation.Ephemeral1hInputTokens
	}
	if writeTotal == 0 {
		writeTotal = write5m + write1h
	}
	if write1h > writeTotal {
		write1h = writeTotal
	}
	writeBase := writeTotal - write1h
	if writeBase == 0 && write5m > 0 && writeTotal == write1h {
		writeBase = write5m
	}
	out := usageInfo{
		Requests:           1,
		InputTokens:        u.InputTokens + writeTotal + u.CacheReadInputTokens,
		OutputTokens:       u.OutputTokens,
		CachedReadTokens:   u.CacheReadInputTokens,
		CacheWriteTokens:   writeBase,
		CacheWrite1hTokens: write1h,
	}
	if u.OutputTokensDetails != nil {
		out.ReasoningTokens = u.OutputTokensDetails.ThinkingTokens
	}
	if u.ServerToolUse != nil {
		out.WebSearchRequests = u.ServerToolUse.WebSearchRequests
	}
	if out.WebSearchRequests == 0 && u.ServerToolUseDetails != nil {
		out.WebSearchRequests = u.ServerToolUseDetails.WebSearchRequests
	}
	cost := u.Cost
	if cost == nil {
		cost = u.ResponseCost
	}
	if cost != nil {
		c := *cost
		out.ProviderCostUSD = &c
	}
	return out
}

type geminiModalityTokens struct {
	Modality   string `json:"modality"`
	TokenCount int64  `json:"tokenCount"`
}

type geminiUsageMetadata struct {
	PromptTokenCount           int64                  `json:"promptTokenCount"`
	CandidatesTokenCount       int64                  `json:"candidatesTokenCount"`
	TotalTokenCount            int64                  `json:"totalTokenCount"`
	CachedContentTokenCount    int64                  `json:"cachedContentTokenCount"`
	ThoughtsTokenCount         int64                  `json:"thoughtsTokenCount"`
	ToolUsePromptTokenCount    int64                  `json:"toolUsePromptTokenCount"`
	PromptTokensDetails        []geminiModalityTokens `json:"promptTokensDetails"`
	CandidatesTokensDetails    []geminiModalityTokens `json:"candidatesTokensDetails"`
	CacheTokensDetails         []geminiModalityTokens `json:"cacheTokensDetails"`
	ToolUsePromptTokensDetails []geminiModalityTokens `json:"toolUsePromptTokensDetails"`
}

func geminiUsageToUsage(u geminiUsageMetadata) usageInfo {
	out := usageInfo{
		Requests:         1,
		InputTokens:      u.PromptTokenCount + u.ToolUsePromptTokenCount,
		OutputTokens:     u.CandidatesTokenCount + u.ThoughtsTokenCount,
		CachedReadTokens: u.CachedContentTokenCount,
		ReasoningTokens:  u.ThoughtsTokenCount,
	}
	for _, d := range u.PromptTokensDetails {
		switch strings.ToUpper(strings.TrimSpace(d.Modality)) {
		case "IMAGE":
			out.ImageInputTokens += d.TokenCount
		case "AUDIO":
			out.AudioInputTokens += d.TokenCount
		}
	}
	for _, d := range u.CandidatesTokensDetails {
		switch strings.ToUpper(strings.TrimSpace(d.Modality)) {
		case "IMAGE":
			out.ImageOutputTokens += d.TokenCount
		case "AUDIO":
			out.AudioOutputTokens += d.TokenCount
		}
	}
	for _, d := range u.CacheTokensDetails {
		if strings.EqualFold(strings.TrimSpace(d.Modality), "AUDIO") {
			out.AudioCacheTokens += d.TokenCount
		}
	}
	return out
}

func mergeMessagesUsage(dst *messagesUsageDetails, src messagesUsageDetails) {
	if src.InputTokens > 0 {
		dst.InputTokens = src.InputTokens
	}
	if src.OutputTokens > 0 {
		dst.OutputTokens = src.OutputTokens
	}
	if src.CacheCreationInputTokens > 0 {
		dst.CacheCreationInputTokens = src.CacheCreationInputTokens
	}
	if src.CacheReadInputTokens > 0 {
		dst.CacheReadInputTokens = src.CacheReadInputTokens
	}
	if src.CacheCreation != nil {
		dst.CacheCreation = src.CacheCreation
	}
	if src.OutputTokensDetails != nil {
		dst.OutputTokensDetails = src.OutputTokensDetails
	}
	if src.ServerToolUse != nil {
		dst.ServerToolUse = src.ServerToolUse
	}
	if src.ServerToolUseDetails != nil {
		dst.ServerToolUseDetails = src.ServerToolUseDetails
	}
	if src.Cost != nil {
		dst.Cost = src.Cost
	}
	if src.ResponseCost != nil {
		dst.ResponseCost = src.ResponseCost
	}
}
