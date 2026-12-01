package main

import (
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"sync"
)

// contextEstimateCache memoizes rawModelContextEstimate. The GUI asks for it
// after every message, tool result and history entry, and the estimate walks
// the whole history (normalizeResponseInput unmarshals and re-marshals every
// item). The key is a hash of the model input itself, so the cache cannot go
// stale: different input means a different key.
var contextEstimateCache struct {
	mu  sync.Mutex
	key uint64
	val int
	set bool
}

func modelInputFingerprint(core []json.RawMessage) uint64 {
	h := fnv.New64a()
	var n [8]byte
	for _, raw := range core {
		binary.LittleEndian.PutUint64(n[:], uint64(len(raw)))
		_, _ = h.Write(n[:])
		_, _ = h.Write(raw)
	}
	return h.Sum64()
}

// rawModelContextEstimate is the local heuristic for charter + recent tail + budget overhead.
func (a *Agent) rawModelContextEstimate() int {
	if a == nil {
		return budgetBlockOverhead
	}
	core := a.modelInputCore()
	key := modelInputFingerprint(core)
	contextEstimateCache.mu.Lock()
	if contextEstimateCache.set && contextEstimateCache.key == key {
		val := contextEstimateCache.val
		contextEstimateCache.mu.Unlock()
		return val
	}
	contextEstimateCache.mu.Unlock()
	if normalized, err := normalizeResponseInput(core); err == nil {
		core = normalized
	}
	est := contextEstimate(core) + budgetBlockOverhead
	contextEstimateCache.mu.Lock()
	contextEstimateCache.key = key
	contextEstimateCache.val = est
	contextEstimateCache.set = true
	contextEstimateCache.mu.Unlock()
	return est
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
