package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func (s *appServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// The worker's activity state comes from the one unit computation: for an
	// agent-instance worker its instance, for a workspace worker the aggregate of
	// its chat threads. state keeps its running/idle wire values; activity carries
	// the three-way value.
	act, wait := s.workerActivity(time.Now())
	writeJSON(w, map[string]any{
		"ok":              true,
		"state":           unitStateLabel(act),
		"activity":        string(act),
		"waiting":         wait,
		"running_threads": s.threadIDsRunning(),
		"voice":           s.voiceAvailable(),
		"started_at":      s.startedAt.Format(time.RFC3339Nano),
		"call":            s.realtimeCallOpen(),
	})
}

func (s *appServer) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	s.agent.observeAgentModelChange()
	s.agent.applyDefinitionApproval()
	runningID := s.agent.Cfg.ThreadID
	viewID := s.requestThread(r)
	instance := strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != ""
	threadID := viewID
	if threadID == "" || instance {
		threadID = runningID
	}
	// A client can name a chat of the workspace it came from, or one that was
	// deleted. Answer with this agent's own chat instead of a phantom id: the
	// next message would be rejected as an unknown thread.
	if !instance && threadID != runningID && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
		if st, err := os.Stat(threadDir(s.agent.Cfg.WorkspaceID, threadID)); err != nil || !st.IsDir() {
			threadID = runningID
		}
	}
	path := s.agent.Cfg.SessionPath
	if !instance && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
		path = threadSessionPath(s.agent.Cfg.WorkspaceID, threadID)
	}
	// The transcript keeps the tail by default. A reader who wants the start of a
	// long session asks for a larger limit; the total lets the UI say how much is
	// missing instead of silently cutting it.
	msgLimit := 120
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			msgLimit = n
			if msgLimit > 5000 {
				msgLimit = 5000
			}
		}
	}
	// The reader just opened this thread: warm its prompt cache in the
	// background, so the next message does not wait for the prefill.
	go s.prewarmThreadPrompt(threadID, path)
	view := cachedSessionView(path, msgLimit, func() sessionViewCacheEntry {
		var uiHistory []json.RawMessage
		var branchLines []int
		// The agent's own chat (an instance, or a CLI agent without a workspace)
		// keeps its history in memory; a workspace chat is read from its journal.
		if path == s.agent.Cfg.SessionPath && len(s.agent.History) > 0 {
			uiHistory = s.agent.History
		}
		if items, lines, err := visibleJournal(path); err == nil && len(items) > 0 {
			uiHistory = items
			branchLines = lines
		} else if events, err := originalEvents(path); err == nil && len(events) > 0 {
			uiHistory = events
		}
		total, msgs := sessionMessagesWithTotal(uiHistory, msgLimit)
		annotateBranchMessages(path, msgs, branchLines)
		return sessionViewCacheEntry{
			total:        total,
			msgs:         msgs,
			lines:        sessionTranscript(uiHistory, 200),
			chapters:     sessionChaptersFor(path),
			timings:      sessionTimings(path),
			workingState: sessionWorkingState(path),
		}
	})
	msgTotal := view.total
	msgs := append([]sessionMessage(nil), view.msgs...)
	if !instance {
		if queued, err := peekThreadMessages(s.agent.Cfg.WorkspaceID, threadID); err == nil {
			for _, q := range queued {
				msgs = append(msgs, wakeSessionMessage(threadWakeText(q)))
			}
		}
	}
	chat := s.agent.callChatTarget()
	next := s.agent.effectiveChatTarget()
	if !instance && threadID != runningID {
		chat = s.agent.effectiveChatTargetFor(threadID)
		next = chat
	}
	label := chat.Label
	if label == "" {
		label = s.agent.Cfg.Model
	}
	nextLabel := next.Label
	if nextLabel == "" {
		nextLabel = next.Model
	}
	now := time.Now()
	act, wait := s.unitActivityOf(s.agent.Cfg.WorkspaceID, threadID, s.agent.Cfg.AgentInstanceID, now)
	locked, source, unresolved, saved := s.agent.chatModelLock()
	limit := chat.ContextLimit
	growth := sessionGrowth(msgs, s.contextBudgetForView(threadID).UsedPct)
	writeJSON(w, map[string]any{
		"model":                 label,
		"chat_model_custom":     next.Custom,
		"chat_provider_id":      chat.ProviderID,
		"chat_model_id":         chat.Model,
		"chat_model_next":       nextLabel,
		"chat_model_locked":     locked,
		"chat_model_source":     source,
		"chat_model_unresolved": unresolved,
		"chat_model_saved":      saved,
		"mode":                  s.agent.Cfg.Mode,
		"reasoning":             s.agent.Cfg.Reasoning,
		"web":                   s.agent.Cfg.Web,
		"autopilot":             s.agent.Cfg.Autopilot,
		"max_steps":             s.agent.Cfg.MaxSteps,
		"context_limit":         limit,
		"voice_model":           s.agent.Cfg.VoiceModel,
		"realtime_ready":        s.realtimeReady(),
		"startup":               s.startupNoteText(),
		"realtime_call":         s.realtimeCallOpen(),
		"needs_provider":        !s.agent.Cfg.HasModelProvider,
		"workspace_id":          s.agent.Cfg.WorkspaceID,
		"workspace_root":        s.agent.Cfg.WorkspaceRoot,
		"thread_id":             threadID,
		"low_context":           s.threadLowContext(threadID),
		"running_thread":        runningID,
		"running_threads":       s.threadIDsRunning(),
		"background_busy":       s.otherUnitActive(threadID),
		"approval":              s.pendingApproval(threadID),
		"agent_instance_id":     s.agent.Cfg.AgentInstanceID,
		"lines":                 view.lines,
		"messages":              msgs,
		"messages_total":        msgTotal,
		"chapters":              view.chapters,
		"timings":               view.timings,
		"working_state":         view.workingState,
		"busy":                  act == activityActive,
		"activity":              string(act),
		"waiting":               wait,
		"voice":                 s.voiceAvailable(),
		"state":                 unitStateLabel(act),
		"budget":                s.budgetSnapshot(r.Context(), false),
		"growth":                growth,
	})
}

func (s *appServer) threadLowContext(threadID string) bool {
	if s == nil || s.agent == nil || strings.TrimSpace(threadID) == "" {
		return false
	}
	meta, err := readThreadMeta(s.agent.Cfg.WorkspaceID, threadID)
	if err != nil {
		return false
	}
	return meta.LowContext
}

func (s *appServer) handleLowContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	id := s.shellThreadID()
	if err := s.agent.setLowContext(id, body.Enabled); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "enabled": body.Enabled, "thread_id": id})
}

// requestThread is the chat a request names. A client that names it wins over
// the process view, so two windows on different chats do not overwrite each
// other. Without a name the old view remains the fallback.
func (s *appServer) requestThread(r *http.Request) string {
	if r != nil {
		for _, key := range []string{"thread", "chat"} {
			if id := strings.TrimSpace(r.URL.Query().Get(key)); id != "" {
				return id
			}
		}
	}
	return s.shellThreadID()
}

func (s *appServer) composerThreadID() string {
	if s.agent == nil {
		return ""
	}
	if strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		return s.agent.Cfg.ThreadID
	}
	id := s.shellThreadID()
	if !isWorkspaceThreadID(id) {
		return s.agent.Cfg.ThreadID
	}
	return id
}

// contextBudgetForView is the one answer to "how full is this chat", for the
// sidebar plant and the context tab alike. A chat without a live agent answers
// with the last request it sent.
func (s *appServer) contextBudgetForView(viewID string) ContextBudget {
	if a := s.viewAgent(viewID); a != nil {
		return a.contextBudget()
	}
	if s.agent == nil {
		return budgetNumbers(0, 0)
	}
	limit := s.agent.effectiveChatTargetFor(viewID).ContextLimit
	if limit <= 0 {
		limit = s.agent.Cfg.ContextLimit
	}
	if b, ok := s.agent.lastKnownContextBudgetFor(viewID); ok {
		if b.Limit == limit {
			return b
		}
		next := budgetNumbers(limit, b.Used)
		next.Source = b.Source
		return next
	}
	return budgetNumbers(limit, 0)
}

// contextForView is the open chat. While a run holds another thread, this is
// the thread on screen, not the one the run is writing.
func (s *appServer) contextForView(viewID string) (*Charter, ContextBudget, map[string]any) {
	if a := s.viewAgent(viewID); a != nil {
		return a.ensureCharter(), a.contextBudget(), a.rawContextView()
	}
	if s.agent == nil {
		return &Charter{Version: charterVersion}, budgetNumbers(0, 0), nil
	}
	c, err := loadCharter(threadSessionPath(s.agent.Cfg.WorkspaceID, viewID))
	if err != nil || c == nil {
		c = &Charter{Version: charterVersion}
	}
	return c, s.contextBudgetForView(viewID), s.agent.rawContextFor(viewID)
}
