package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// approvalItem is one question waiting for the user, gathered from a live worker.
type approvalItem struct {
	Worker   string `json:"worker"`
	Kind     string `json:"kind"`
	Ref      string `json:"ref"`
	Name     string `json:"name"`
	ThreadID string `json:"thread_id"`
	Tool     string `json:"tool"`
	Reason   string `json:"reason"`
	Command  string `json:"command"`
	Preview  string `json:"preview"`
}

func (h *Host) handleApprovals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"approvals": h.listApprovals(r.Context())})
}

func (h *Host) handleApprovalDecide(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		Worker   string `json:"worker"`
		ThreadID string `json:"thread_id"`
		Allow    bool   `json:"allow"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.Worker) == "" {
		http.Error(w, "worker required", http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	worker := h.workers[strings.TrimSpace(body.Worker)]
	h.mu.Unlock()
	if worker == nil || worker.Handler == nil {
		http.Error(w, "worker is not running", http.StatusNotFound)
		return
	}
	payload, _ := json.Marshal(map[string]any{"allow": body.Allow, "thread_id": strings.TrimSpace(body.ThreadID)})
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := h.callWorker(ctx, worker, http.MethodPost, "/api/approve", string(payload))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 1<<16))
}

func (h *Host) listApprovals(ctx context.Context) []approvalItem {
	h.mu.Lock()
	workers := make([]*hostWorker, 0, len(h.workers))
	for _, w := range h.workers {
		if w != nil && w.Handler != nil {
			workers = append(workers, w)
		}
	}
	h.mu.Unlock()
	out := []approvalItem{}
	if len(workers) == 0 {
		return out
	}
	// One slow worker must not hold up the others.
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *hostWorker) {
			defer wg.Done()
			items := h.workerApprovals(ctx, w)
			if len(items) == 0 {
				return
			}
			mu.Lock()
			out = append(out, items...)
			mu.Unlock()
		}(w)
	}
	wg.Wait()
	return out
}

func (h *Host) workerApprovals(ctx context.Context, w *hostWorker) []approvalItem {
	if w == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	res, err := h.callWorker(cctx, w, http.MethodGet, "/api/approvals", "")
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	var body struct {
		Approvals []map[string]any `json:"approvals"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body) != nil {
		return nil
	}
	name := w.Ref
	if w.Kind == "agent" {
		name = agentInstanceDisplayName(w.Ref)
	}
	out := make([]approvalItem, 0, len(body.Approvals))
	for _, p := range body.Approvals {
		if p == nil {
			continue
		}
		item := approvalItem{
			Worker:   w.Key,
			Kind:     w.Kind,
			Ref:      w.Ref,
			Name:     name,
			ThreadID: approvalString(p, "thread_id"),
			Tool:     approvalString(p, "name"),
			Reason:   approvalString(p, "reason"),
			Command:  approvalString(p, "command"),
			Preview:  approvalString(p, "preview"),
		}
		if item.Tool == "" {
			item.Tool = "tool"
		}
		if interrupted, _ := p["interrupted"].(bool); interrupted && item.Reason == "" {
			item.Reason = "the run was interrupted by a restart"
		}
		out = append(out, item)
	}
	return out
}

func approvalString(p map[string]any, key string) string {
	s, _ := p[key].(string)
	return strings.TrimSpace(s)
}

// threadApprovalFunc reports pending approvals of one workspace's chat threads
// from the live workers; it feeds the waiting map of the host's GET /api/threads
// into the shared unit activity computation.
func (h *Host) threadApprovalFunc(ctx context.Context, workspaceID string) func(threadID string) bool {
	pending := map[string]bool{}
	for _, a := range h.listApprovals(ctx) {
		if a.Kind == "workspace" && a.Ref == workspaceID && a.ThreadID != "" {
			pending[a.ThreadID] = true
		}
	}
	return func(threadID string) bool { return pending[threadID] }
}
