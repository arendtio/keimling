package main

import (
	"bytes"
	"encoding/json"
)

// historyItemCost is one transcript item's contribution to the estimate.
func historyItemCost(raw json.RawMessage) int {
	drop, ok := historyItemDrop(raw)
	if !ok {
		drop = isArchivalMemoryItem(raw) || compactionSkipEvent(raw)
		rememberHistoryItem(raw, drop)
	}
	if drop {
		return 0
	}
	norm, err := normalizeResponseItem(raw)
	if err != nil || norm == nil {
		return 0
	}
	var item map[string]json.RawMessage
	if json.Unmarshal(raw, &item) == nil && isReasoningItem(item) {
		cost := 0
		if text := readableReasoning(item); text != "" {
			if msg, merr := reasoningTextMessage(text); merr == nil {
				cost += len(msg)/3 + 16
			}
		}
		if encryptedBlob(item) != "" {
			cost += len(norm)/3 + 16
		}
		return cost
	}
	return len(norm)/3 + 16
}

// historyCost advances a running sum instead of walking the whole transcript.
// Walking it on every recorded tool result cost 376 ms on a long chat, and the
// model reads one file per turn, so that price was paid for every read.
func (a *Agent) historyCost() int {
	a.costMu.Lock()
	defer a.costMu.Unlock()
	h := a.History
	if a.costN > len(h) || (a.costN > 0 && (len(h) == 0 || !bytes.Equal(h[a.costN-1], a.costLast))) {
		a.costN, a.costSum, a.costLast = 0, 0, nil
	}
	for i := a.costN; i < len(h); i++ {
		a.costSum += historyItemCost(h[i])
		a.costScans++
	}
	a.costN = len(h)
	if len(h) > 0 {
		a.costLast = h[len(h)-1]
	}
	return a.costSum
}

// rawModelContextEstimate is the local heuristic for history + charter + tail +
// budget block. The tail is two items, so only the transcript needs the sum.
func (a *Agent) rawModelContextEstimate() int {
	if a == nil {
		return budgetBlockOverhead
	}
	est := a.historyCost()
	for _, raw := range a.modelInputTail() {
		est += len(raw)/3 + 16
	}
	return est + budgetBlockOverhead
}

// contextOccupancyEstimate calibrates the raw JSON-size heuristic against the
// latest provider-measured main-model input. The baseline includes the provider's
// effective prompt overhead, while subsequent growth uses only the local delta.
func (a *Agent) contextOccupancyEstimate() int {
	raw := a.rawModelContextEstimate()
	if !a.contextUsageCalibrated() {
		return raw
	}
	u := a.Client.LastMainUsage
	growth := raw - u.EstimatedBefore
	if growth < 0 {
		return raw
	}
	measured := int(u.InputTokens) + growth
	// Reserve 15% for drift in token estimation and hidden request overhead.
	return measured + (measured+6)/7
}

func (a *Agent) contextUsageCalibrated() bool {
	if a == nil || a.Client == nil {
		return false
	}
	u := a.Client.LastMainUsage
	raw := a.rawModelContextEstimate()
	return u.Available && u.InputTokens > 0 && u.EstimatedBefore > 0 && raw >= u.EstimatedBefore
}
