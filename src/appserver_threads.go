package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func (s *appServer) handleThreads(w http.ResponseWriter, r *http.Request) {
	if s.agent == nil || s.agent.Cfg.WorkspaceID == "" {
		http.Error(w, "no workspace", http.StatusServiceUnavailable)
		return
	}
	if aid := strings.TrimSpace(s.agent.Cfg.AgentInstanceID); aid != "" {
		s.handleAgentInstanceThreads(w, r, aid)
		return
	}
	switch r.Method {
	case http.MethodGet:
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		var (
			list []ThreadMeta
			err  error
		)
		if q != "" {
			list, err = searchThreads(s.agent.Cfg.WorkspaceID, q)
		} else {
			list, err = listThreads(s.agent.Cfg.WorkspaceID)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Annotate active thread with live agent state. The state comes from the
		// one unit activity state of the shell chat and the waiting map from the
		// same computation per thread.
		now := time.Now()
		act, _ := s.unitActivityOf(s.agent.Cfg.WorkspaceID, s.agent.Cfg.ThreadID, "", now)
		state := unitStateLabel(act)
		for i := range list {
			if list[i].ID == s.agent.Cfg.ThreadID {
				list[i].Active = true
			} else {
				list[i].Active = false
			}
		}
		writeJSON(w, map[string]any{
			"workspace_id": s.agent.Cfg.WorkspaceID,
			"current":      s.agent.Cfg.ThreadID,
			"state":        state,
			"query":        q,
			"threads":      list,
			"waiting":      s.threadWaitingReasons(s.agent.Cfg.WorkspaceID, list, now),
		})
	case http.MethodPost:
		if s.realtimeCallOpen() {
			http.Error(w, "hang up the call first", http.StatusConflict)
			return
		}
		s.mu.Lock()
		busy := s.shellBusyLocked()
		s.mu.Unlock()
		if busy && strings.TrimSpace(s.agent.Cfg.AgentInstanceID) == "" && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
			th, _, err := createParkedThread(s.agent.Cfg.WorkspaceID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]any{"ok": true, "thread_id": th.ID})
			return
		}
		if busy {
			http.Error(w, "agent busy", http.StatusConflict)
			return
		}
		if err := s.agent.NewChat(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{
			"ok":        true,
			"thread_id": s.agent.Cfg.ThreadID,
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) handleAgentInstanceThreads(w http.ResponseWriter, r *http.Request, instanceID string) {
	switch r.Method {
	case http.MethodGet:
		now := time.Now()
		act, wait := s.unitActivityOf(s.agent.Cfg.WorkspaceID, instanceMainThreadID, instanceID, now)
		state := unitStateLabel(act)
		waiting := map[string]string{}
		if act == activityWaiting && wait != "" {
			waiting[instanceMainThreadID] = wait
		}
		title := "Main"
		if m, err := readAgentInstanceMeta(instanceID); err == nil && strings.TrimSpace(m.Name) != "" {
			title = m.Name
		}
		list := []ThreadMeta{{
			ID:     instanceMainThreadID,
			Title:  title,
			Active: true,
		}}
		writeJSON(w, map[string]any{
			"workspace_id":      s.agent.Cfg.WorkspaceID,
			"agent_instance_id": instanceID,
			"current":           instanceMainThreadID,
			"state":             state,
			"query":             "",
			"threads":           list,
			"waiting":           waiting,
		})
	case http.MethodPost:
		http.Error(w, "agent instances use a fixed main thread", http.StatusBadRequest)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) handleThreadSwitch(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	if strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		http.Error(w, "agent instances use a fixed main thread", http.StatusBadRequest)
		return
	}
	if s.realtimeCallOpen() {
		http.Error(w, "hang up the call first", http.StatusConflict)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	s.mu.Lock()
	busy := s.shellBusyLocked()
	_, forkOwns := s.runs[id]
	callOn := s.realtimeOn
	callThread := s.realtimeThread
	shellID := ""
	if s.agent != nil {
		shellID = s.agent.Cfg.ThreadID
	}
	s.mu.Unlock()
	// The live call owns this thread's journal. Show the chat without moving
	// the shell agent's journal onto the same file.
	if callOn && callThread != "" && id == callThread {
		if st, err := os.Stat(threadDir(s.agent.Cfg.WorkspaceID, id)); err != nil || !st.IsDir() {
			http.Error(w, "unknown thread", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "thread_id": id})
		return
	}
	if forkOwns || (busy && id != shellID) {
		if st, err := os.Stat(threadDir(s.agent.Cfg.WorkspaceID, id)); err != nil || !st.IsDir() {
			http.Error(w, "unknown thread", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "thread_id": id})
		return
	}
	if busy {
		writeJSON(w, map[string]any{"ok": true, "thread_id": s.agent.Cfg.ThreadID})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "thread_id": id})
	s.drainThreadQueue()
}

func (s *appServer) handleThreadDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	if strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		http.Error(w, "delete the agent instance instead", http.StatusBadRequest)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	s.mu.Lock()
	busy := s.shellBusyLocked()
	s.mu.Unlock()
	if (busy && id == s.agent.Cfg.ThreadID) || s.threadBusy(id) {
		http.Error(w, "agent busy", http.StatusConflict)
		return
	}
	if err := s.agent.DeleteThread(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{
		"ok":        true,
		"thread_id": s.agent.Cfg.ThreadID,
	})
}

func (s *appServer) handleThreadAutopilot(w http.ResponseWriter, r *http.Request) {
	if s.agent == nil || strings.TrimSpace(s.agent.Cfg.WorkspaceID) == "" || strings.TrimSpace(s.agent.Cfg.ThreadID) == "" {
		http.Error(w, "no thread", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.writeThreadAutopilot(w)
	case http.MethodPut:
		var body struct {
			Instructions *string `json:"instructions"`
			Reset        *bool   `json:"reset"`
		}
		if !decodeJSONBody(w, r, &body, 1<<20) {
			return
		}
		if body.Reset != nil && *body.Reset {
			if err := s.agent.resetThreadAutopilotInstructions(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		} else if body.Instructions != nil {
			if err := s.agent.saveThreadAutopilotInstructions(*body.Instructions); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		} else {
			http.Error(w, "instructions required", http.StatusBadRequest)
			return
		}
		s.writeThreadAutopilot(w)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) writeThreadAutopilot(w http.ResponseWriter) {
	text, custom, source := s.agent.threadAutopilotView()
	writeJSON(w, map[string]any{
		"instructions": text,
		"custom":       custom,
		"source":       source,
	})
}

func (s *appServer) handleThreadModel(w http.ResponseWriter, r *http.Request) {
	if s.agent == nil || strings.TrimSpace(s.agent.Cfg.WorkspaceID) == "" || strings.TrimSpace(s.composerThreadID()) == "" {
		http.Error(w, "no thread", http.StatusServiceUnavailable)
		return
	}
	threadID := s.requestThread(r)
	switch r.Method {
	case http.MethodGet:
		s.writeThreadModel(w, threadID)
	case http.MethodPut:
		var body struct {
			ProviderID string `json:"provider_id"`
			ModelID    string `json:"model_id"`
		}
		if !decodeJSONBody(w, r, &body, 1<<20) {
			return
		}
		if err := s.agent.saveThreadChatModelOn(threadID, body.ProviderID, body.ModelID); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.writeThreadModel(w, threadID)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *appServer) writeThreadModel(w http.ResponseWriter, threadID string) {
	writeJSON(w, s.agent.threadModelViewFor(threadID))
}

// handleWatches lists the watches a chat holds, so the sidebar can show what
// will wake it while it sits idle. A POST switches one watch off or on, or
// removes it.
func (s *appServer) handleWatches(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"watches": s.watchesFor(s.requestThread(r)), "scope": "chat"})
	case http.MethodPost:
		s.handleWatchUpdate(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleWatchUpdate switches a watch off or on, or removes it. Switching off
// also stops its process and drops its queued wakes, so an off watch cannot
// wake the chat once more.
func (s *appServer) handleWatchUpdate(w http.ResponseWriter, r *http.Request) {
	place, ok := s.viewedWatchPlace()
	if !ok {
		http.Error(w, "no chat", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
		Remove  bool   `json:"remove"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	var err error
	if body.Remove {
		err = cancelWatchAt(place.path, id)
	} else {
		err = setWatchEnabled(place.path, id, body.Enabled)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.Remove || !body.Enabled {
		place.takeWatchWakes(id)
		watchHubFor(place.key).stop(id)
	}
	writeJSON(w, map[string]any{"ok": true, "id": id, "enabled": body.Enabled && !body.Remove, "removed": body.Remove})
}

// viewedWatchPlace is where the chat on screen keeps its watches.
func (s *appServer) viewedWatchPlace() (watchPlace, bool) {
	return s.watchPlaceFor(s.shellThreadID())
}

// watchPlaceFor names the watch file of one chat.
func (s *appServer) watchPlaceFor(threadID string) (watchPlace, bool) {
	if s.agent == nil {
		return watchPlace{}, false
	}
	if id := strings.TrimSpace(s.agent.Cfg.AgentInstanceID); id != "" {
		return watchPlace{key: id, path: agentInstanceWatchesPath(id), instance: id}, true
	}
	ws := strings.TrimSpace(s.agent.Cfg.WorkspaceID)
	if ws == "" || !isWorkspaceThreadID(threadID) {
		return watchPlace{}, false
	}
	return threadWatchPlace(ws, threadID), true
}

// viewedWatches reads the watch file of the chat on screen, not the one a run
// may be writing.
func (s *appServer) viewedWatches() []AgentWatch {
	return s.watchesFor(s.shellThreadID())
}

// watchesFor reads the watch file of one chat, not the one a run may be
// writing.
func (s *appServer) watchesFor(threadID string) []AgentWatch {
	list := []AgentWatch{}
	place, ok := s.watchPlaceFor(threadID)
	if !ok {
		return list
	}
	if found, err := readWatches(place.path); err == nil && found != nil {
		return found
	}
	return list
}

func (s *appServer) handleNewChat(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	s.mu.Lock()
	busy := s.shellBusyLocked()
	s.mu.Unlock()
	if busy && strings.TrimSpace(s.agent.Cfg.AgentInstanceID) == "" && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
		th, _, err := createParkedThread(s.agent.Cfg.WorkspaceID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "thread_id": th.ID})
		return
	}
	if busy {
		http.Error(w, "agent busy", http.StatusConflict)
		return
	}
	if err := s.agent.NewChat(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.hub.Broadcast("status", map[string]string{"state": "idle", "thread_id": s.agent.Cfg.ThreadID})
	s.hub.Broadcast("line", map[string]string{"text": "\n[session] New chat started.\n"})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *appServer) handleThreadDeliver(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		WorkspaceID string `json:"workspace_id"`
		ThreadID    string `json:"thread_id"`
		FromName    string `json:"from_name"`
		FromID      string `json:"from_id"`
		Text        string `json:"text"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	wsID := strings.TrimSpace(body.WorkspaceID)
	threadID := strings.TrimSpace(body.ThreadID)
	text := trimChatText(body.Text)
	name := strings.TrimSpace(body.FromName)
	if name == "" {
		name = strings.TrimSpace(body.FromID)
	}
	if s.agent == nil || wsID == "" || threadID == "" || text == "" || name == "" {
		http.Error(w, "workspace_id, thread_id, from_name, and text required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(s.agent.Cfg.WorkspaceID) != wsID {
		http.Error(w, "workspace mismatch", http.StatusBadRequest)
		return
	}
	if st, err := os.Stat(threadDir(wsID, threadID)); err != nil || !st.IsDir() {
		http.Error(w, "unknown thread", http.StatusNotFound)
		return
	}
	item := map[string]any{
		"type":      "keimling_peer",
		"direction": "received",
		"peer":      name,
		"text":      text,
	}
	raw, err := json.Marshal(item)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A running chat stores the message without loading it into that run.
	if journal := s.runJournal(threadID); journal != nil && s.threadBusy(threadID) {
		if err := journal.AppendItemFileOnly(raw); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.queuePendingPeer(threadID, name, text)
	} else if err := appendSessionItem(threadSessionPath(wsID, threadID), item); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	shown, files := splitChatFiles(text)
	peerOut := map[string]any{
		"role":      "peer",
		"name":      "From " + name,
		"text":      strings.TrimSpace(shown),
		"thread_id": threadID,
	}
	if names := chatFileNames(files); len(names) > 0 {
		peerOut["files"] = names
	}
	s.agent.emitJSON("message", peerOut)
	// A peer message wakes the chat it names, whether or not any client shows
	// it (REQ-AG-39). The item is stored already, so a wake that cannot start
	// stays silent for the sender: no 5xx and no retry loop.
	s.wakePeerForChat(name, text, wsID, threadID)
	writeJSON(w, map[string]any{"ok": true})
}
