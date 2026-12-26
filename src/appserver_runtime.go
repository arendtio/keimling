package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (s *appServer) handleStop(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	view := s.requestThread(r)
	shellID := s.shellThreadID()
	s.mu.Lock()
	run := s.runs[view]
	if run != nil && run.Cancel != nil {
		cancel := run.Cancel
		run.Stopping = true
		others := len(s.runs) > 1
		s.mu.Unlock()
		if id := strings.TrimSpace(s.agent.Cfg.AgentInstanceID); id != "" {
			_ = setAgentWakesHeld(id, true)
		}
		// A decision queued before/while stopping must not auto-approve the next run.
		drainApproval(run.Agent)
		if run.Agent != s.agent {
			drainApproval(s.agent)
		}
		cancel()
		if !others {
			killTrackedCommands()
		}
		if s.agent.Compaction != nil && s.agent.Compaction.cancel != nil {
			s.agent.Compaction.cancel()
		}
		// Catch a decision that slipped in between the drain and cancel.
		drainApproval(run.Agent)
		if run.Agent != s.agent {
			drainApproval(s.agent)
		}
		writeJSON(w, map[string]any{"ok": true, "stopped": true})
		return
	}
	if view != "" && view != shellID {
		s.mu.Unlock()
		http.Error(w, "agent not running", http.StatusConflict)
		return
	}
	on := s.realtimeOn
	cancelCall := s.realtimeCancel
	cancelWork := s.realtimeToolCancel
	if on && cancelWork != nil {
		// An explicit stop also cancels background tool work; ending the call
		// alone does not.
		ctx, next := context.WithCancel(context.Background())
		s.realtimeToolCtx = ctx
		s.realtimeToolCancel = next
	}
	s.mu.Unlock()
	if on && cancelCall != nil {
		cancelCall()
		s.mu.Lock()
		if s.realtimeOn {
			ctx, next := context.WithCancel(context.Background())
			s.realtimeCtx = ctx
			s.realtimeCancel = next
		}
		s.mu.Unlock()
		if cancelWork != nil {
			cancelWork()
		}
		writeJSON(w, map[string]any{"ok": true, "stopped": true})
		return
	}
	http.Error(w, "agent not running", http.StatusConflict)
}

func (s *appServer) handlePause(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Paused bool   `json:"paused"`
		Thread string `json:"thread"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	view := strings.TrimSpace(body.Thread)
	if view == "" {
		view = s.requestThread(r)
	}
	s.mu.Lock()
	run := s.runs[view]
	if run == nil && view == "" {
		run = s.runs[s.shellThreadID()]
	}
	if run == nil || run.Agent == nil || run.Agent.Control == nil {
		s.mu.Unlock()
		http.Error(w, "agent not running", http.StatusConflict)
		return
	}
	run.Agent.Control.setPaused(body.Paused)
	chat := run.Chat
	s.mu.Unlock()
	s.hub.Broadcast("control", map[string]any{"paused": body.Paused, "thread_id": chat})
	writeJSON(w, map[string]any{"ok": true, "paused": body.Paused})
}

func (s *appServer) handleBranch(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Line  int    `json:"line"`
		Text  string `json:"text"`
		Force bool   `json:"force"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	// A forced fork belongs to an agent chat: the running run is stopped first,
	// then the fork starts from the edited message. Workspace threads and an
	// open realtime call keep the conflict.
	forced := body.Force && strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != ""
	if s.isBusy() || s.realtimeCallOpen() {
		if !forced || s.realtimeCallOpen() {
			http.Error(w, "The agent is still working.", http.StatusConflict)
			return
		}
		if !s.stopForFork() {
			http.Error(w, "The agent did not stop in time.", http.StatusConflict)
			return
		}
		defer s.clearForkHold()
	}
	forkAgent, ownsJournal, err := s.runAgentFor(s.shellThreadID())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if ownsJournal && forkAgent.Journal != nil {
		defer func() { _ = forkAgent.Journal.Close() }()
	}
	if err := forkAgent.prepareFork(body.Line, body.Text); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.noteUserTurn(s.shellThreadID())
	if !s.startAgentRun(strings.TrimSpace(body.Text)) {
		s.agent.branchUserReady = false
		http.Error(w, "The agent is still working.", http.StatusConflict)
		return
	}
	writeJSONStatus(w, http.StatusAccepted, map[string]any{"accepted": true})
}

// stopForFork stops the running agent-instance run for a forced fork and waits
// until the server is idle again. It holds the wake pump from the stop until the
// caller clears the hold, so no queued wake starts a run between stop and fork.
// It reports false when the run did not end within the deadline.
func (s *appServer) stopForFork() bool {
	shell := s.shellThreadID()
	s.mu.Lock()
	run := s.runs[shell]
	if run == nil {
		s.mu.Unlock()
		return true
	}
	run.Stopping = true
	s.forkHold = true
	cancel := run.Cancel
	others := len(s.runs) > 1
	s.mu.Unlock()
	// A decision queued before/while stopping must not auto-approve the next run.
	drainApproval(s.agent)
	if cancel != nil {
		cancel()
	}
	if !others {
		killTrackedCommands()
	}
	if s.agent.Compaction != nil && s.agent.Compaction.cancel != nil {
		s.agent.Compaction.cancel()
	}
	// Catch a decision that slipped in between the drain and cancel.
	drainApproval(s.agent)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !s.isBusy() {
			return true
		}
		time.Sleep(30 * time.Millisecond)
	}
	return !s.isBusy()
}

func (s *appServer) clearForkHold() {
	s.mu.Lock()
	s.forkHold = false
	s.mu.Unlock()
}

func (s *appServer) handleBranchSelect(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	if s.isBusy() {
		http.Error(w, "The agent is still working.", http.StatusConflict)
		return
	}
	var body struct {
		Line  int `json:"line"`
		Index int `json:"index"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	if err := s.agent.selectContinuation(body.Line, body.Index); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *appServer) pendingApproval(id string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.runs[id]; run != nil && run.Approval != nil {
		return run.Approval
	}
	return nil
}

func (s *appServer) voiceAvailable() bool {
	if s.agent == nil {
		return false
	}
	_, _, err := s.agent.voiceClient()
	return err == nil
}

func (s *appServer) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	client, model, err := s.agent.voiceClient()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseMultipartForm(28 << 20); err != nil {
		http.Error(w, "invalid multipart form", http.StatusBadRequest)
		return
	}
	file, hdr, err := r.FormFile("audio")
	if err != nil {
		http.Error(w, "audio file required", http.StatusBadRequest)
		return
	}
	defer file.Close()
	ext := filepath.Ext(hdr.Filename)
	if ext == "" {
		ext = ".webm"
	}
	tmp, err := os.CreateTemp("", "keimling-ui-*"+ext)
	if err != nil {
		http.Error(w, "temp file", http.StatusInternalServerError)
		return
	}
	path := tmp.Name()
	defer os.Remove(path)
	if _, err := io.Copy(tmp, io.LimitReader(file, 25<<20)); err != nil {
		tmp.Close()
		http.Error(w, "read audio", http.StatusBadRequest)
		return
	}
	if err := tmp.Close(); err != nil {
		http.Error(w, "save audio", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	text, err := client.Transcribe(ctx, path, model)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"text": text})
}

func (s *appServer) handleApprove(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		Allow    bool   `json:"allow"`
		ThreadID string `json:"thread_id"`
	}
	if !decodeJSONBody(w, r, &body, 4096) {
		return
	}
	target, threadID := s.approvalTarget(strings.TrimSpace(body.ThreadID))
	s.mu.Lock()
	stopping := false
	if run := s.runs[threadID]; run != nil {
		stopping = run.Stopping
	}
	s.mu.Unlock()
	if stopping {
		http.Error(w, "no pending approval", http.StatusConflict)
		return
	}
	// A question restored after a restart has no run waiting for it. Sending
	// its answer into ApprovalCh would auto-approve the next run.
	if s.dropInterruptedApproval(strings.TrimSpace(body.ThreadID)) {
		writeJSON(w, map[string]any{"ok": true, "interrupted": true})
		return
	}
	if target == nil || target.ApprovalCh == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	select {
	case target.ApprovalCh <- body.Allow:
		s.clearApproval(threadID)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "no pending approval", http.StatusConflict)
	}
}

// dropInterruptedApproval clears a question whose run a restart ended. It
// reports whether such a question was there.
func (s *appServer) dropInterruptedApproval(threadID string) bool {
	threadID = strings.TrimSpace(threadID)
	s.mu.Lock()
	if threadID == "" {
		threadID = "main"
	}
	p := s.approvals[threadID]
	interrupted, _ := p["interrupted"].(bool)
	s.mu.Unlock()
	if !interrupted {
		return false
	}
	s.clearApproval(threadID)
	return true
}

// approvalTarget is the agent whose ApprovalCh should receive a decision.
// An explicit thread id wins, so the sidebar can answer a run that is not the
// one on screen. An empty id keeps the previous rule: the viewed forked run,
// otherwise the worker's own agent.
func (s *appServer) approvalTarget(threadID string) (*Agent, string) {
	if s == nil {
		return nil, ""
	}
	if threadID != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if run := s.runs[threadID]; run != nil && run.Agent != nil && run.Agent.ApprovalCh != nil {
			return run.Agent, threadID
		}
		if s.agent != nil && s.agent.Cfg.ThreadID == threadID {
			return s.agent, threadID
		}
		return nil, threadID
	}
	if view := s.shellThreadID(); view != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if run := s.runs[view]; run != nil && run.Agent != nil && run.Agent.ApprovalCh != nil {
			return run.Agent, view
		}
	}
	id := ""
	if s.agent != nil {
		id = s.agent.Cfg.ThreadID
	}
	return s.agent, id
}

func (s *appServer) noteApproval(threadID string, payload map[string]any) {
	if s == nil {
		return
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		threadID = "main"
	}
	s.mu.Lock()
	if s.approvals == nil {
		s.approvals = map[string]map[string]any{}
	}
	if payload == nil {
		delete(s.approvals, threadID)
		path, data, remove := s.pendingSnapshotLocked()
		s.mu.Unlock()
		persistPending(path, data, remove)
		return
	}
	if clear, _ := payload["clear"].(bool); clear {
		delete(s.approvals, threadID)
		path, data, remove := s.pendingSnapshotLocked()
		s.mu.Unlock()
		persistPending(path, data, remove)
		return
	}
	cp := map[string]any{}
	for k, v := range payload {
		cp[k] = v
	}
	cp["thread_id"] = threadID
	if s.agent != nil {
		if id := strings.TrimSpace(s.agent.Cfg.AgentInstanceID); id != "" {
			cp["agent_instance_id"] = id
		}
	}
	s.approvals[threadID] = cp
	path, data, remove := s.pendingSnapshotLocked()
	s.mu.Unlock()
	persistPending(path, data, remove)
}

func (s *appServer) clearApproval(threadID string) {
	threadID = strings.TrimSpace(threadID)
	s.mu.Lock()
	if threadID == "" {
		threadID = "main"
	}
	delete(s.approvals, threadID)
	if run := s.runs[threadID]; run != nil {
		run.Approval = nil
	}
	path, data, remove := s.pendingSnapshotLocked()
	s.mu.Unlock()
	persistPending(path, data, remove)
}

// pendingPath is where one worker keeps what a restart must not forget.
func (s *appServer) pendingPath() string {
	if s == nil || s.agent == nil {
		return ""
	}
	if id := strings.TrimSpace(s.agent.Cfg.AgentInstanceID); id != "" {
		return filepath.Join(agentInstanceDir(id), "pending.json")
	}
	if id := strings.TrimSpace(s.agent.Cfg.WorkspaceID); id != "" {
		return filepath.Join(workspaceDir(id), "pending.json")
	}
	return ""
}

// pendingSnapshotLocked marshals what a restart must not forget. Callers hold s.mu.
func (s *appServer) pendingSnapshotLocked() (string, []byte, bool) {
	path := s.pendingPath()
	if path == "" {
		return "", nil, false
	}
	st := workerPending{
		Approvals:         s.approvals,
		PeerPending:       s.peerPending,
		PeerWokenByThread: s.peerWoken,
	}
	if len(st.Approvals) == 0 && len(st.PeerPending) == 0 && len(st.PeerWokenByThread) == 0 {
		return path, nil, true
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return "", nil, false
	}
	return path, append(b, '\n'), false
}

// savePendingLocked is the synchronous form for callers that still hold s.mu
// (rare background paths and tests). Hot paths snapshot under the lock and call
// persistPending after unlocking.
func (s *appServer) savePendingLocked() {
	persistPendingNow(s)
}

// restorePending loads what the previous process asked and could not finish.
// It reports whether an interrupted question was found.
func (s *appServer) restorePending() bool {
	path := s.pendingPath()
	if path == "" {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var st workerPending
	if json.Unmarshal(b, &st) != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerPending == nil {
		s.peerPending = map[string][]pendingPeer{}
	}
	if s.peerWoken == nil {
		s.peerWoken = map[string]bool{}
	}
	for id, list := range st.PeerPending {
		if len(list) > 0 {
			s.peerPending[id] = list
		}
	}
	for id, on := range st.PeerWokenByThread {
		if on {
			s.peerWoken[id] = true
		}
	}
	// A file written before the brake was per chat restores into the chat the
	// shell agent holds.
	shell := ""
	if s.agent != nil {
		shell = strings.TrimSpace(s.agent.Cfg.ThreadID)
	}
	if shell != "" {
		if len(st.Peers) > 0 {
			s.peerPending[shell] = append(st.Peers, s.peerPending[shell]...)
		}
		if st.PeerWoken {
			s.peerWoken[shell] = true
		}
	}
	if len(st.Approvals) == 0 {
		return false
	}
	if s.approvals == nil {
		s.approvals = map[string]map[string]any{}
	}
	for tid, p := range st.Approvals {
		if p == nil {
			continue
		}
		// The run that asked is gone. The call it waited for is not replayed,
		// so the question stays only as a notice until the user answers it.
		p["interrupted"] = true
		s.approvals[tid] = p
	}
	return true
}

func (s *appServer) approvalList() []map[string]any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.approvals))
	for _, p := range s.approvals {
		if p == nil {
			continue
		}
		if clear, _ := p["clear"].(bool); clear {
			continue
		}
		out = append(out, p)
	}
	return out
}

func (s *appServer) handleApprovals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"approvals": s.approvalList(), "scope": "workspace"})
}

func (s *appServer) handleArtifactProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil || !s.agent.Cfg.ArtifactProxy {
		http.Error(w, "artifact proxy is off", http.StatusForbidden)
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		http.Error(w, "http(s) url required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		http.Error(w, "bad url", http.StatusBadRequest)
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

func (s *appServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	// A client may name the chats it shows; an empty set keeps the old
	// behaviour (everything) for clients that still filter on their own.
	filter := map[string]struct{}{}
	for _, id := range r.URL.Query()["thread"] {
		if id = strings.TrimSpace(id); id != "" {
			filter[id] = struct{}{}
		}
	}
	// since=t1:12,t2:4 names the last frame the client saw per chat.
	since := map[string]uint64{}
	for _, part := range strings.Split(r.URL.Query().Get("since"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, num, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(num), 10, 64); err == nil {
			since[strings.TrimSpace(id)] = n
		}
	}
	// A burst of model deltas must survive a short UI hiccup instead of being
	// dropped by the non-blocking hub; still bounded per subscriber.
	ch := s.hub.Subscribe(filter, 512)
	defer s.hub.Unsubscribe(ch)

	fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true,\"started_at\":%q}\n\n", s.startedAt.Format(time.RFC3339Nano))
	flusher.Flush()

	// Replay what the cursor missed before streaming new frames.
	lastSent := map[string]uint64{}
	if len(since) > 0 {
		frames, stale := s.hub.Replay(filter, since)
		for _, id := range stale {
			fmt.Fprintf(w, "event: reload\ndata: {\"chat\":%q}\n\n", id)
		}
		for _, ev := range frames {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, marshalEventData(ev.Data))
			if id := eventThread(ev.Data); id != "" {
				lastSent[id] = ev.Seq
			}
		}
		if len(frames) > 0 || len(stale) > 0 {
			flusher.Flush()
		}
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Seq != 0 {
				if id := eventThread(ev.Data); id != "" {
					if ev.Seq <= lastSent[id] {
						continue
					}
					lastSent[id] = ev.Seq
				}
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, marshalEventData(ev.Data))
			flusher.Flush()
		}
	}
}

func (s *appServer) isBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.runs) > 0
}

// anyBusy is true while any chat runs.
func (s *appServer) anyBusy() bool {
	return s.isBusy()
}

func (s *appServer) requireSecret(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := accessSecretFromRequest(r)
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.secret)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
