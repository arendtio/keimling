package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

func (s *appServer) drainThreadQueue() {
	if s.agent == nil || strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		return
	}
	s.mu.Lock()
	view := s.agent.Cfg.ThreadID
	if s.runs[view] != nil {
		s.mu.Unlock()
		return
	}
	ws := s.agent.Cfg.WorkspaceID
	callOn := s.realtimeOn
	callThread := s.realtimeThread
	s.mu.Unlock()
	item, ok, err := dequeueThreadMessage(ws, view)
	if err != nil || !ok {
		return
	}
	// A live call already owns the journal of its chat. Hand the queued text to
	// that call instead of opening the same journal a second time for a run.
	if callOn && callThread != "" && view == callThread {
		if !s.injectRealtimeWake(threadWakeText(item), view) {
			s.requeueThreadItem(ws, view, item)
			return
		}
		s.finishThreadWake(ws, view, item)
		return
	}
	if !s.startAgentRunWake(threadWakeText(item), ws, view, item) {
		s.requeueThreadItem(ws, view, item)
	}
}

func (s *appServer) agentState() string {
	if s.isBusy() {
		return "running"
	}
	return "idle"
}

// shellThreadID names the chat the shell agent currently holds. Events that
// are plain text (line) still have to say which chat they belong to.
func (s *appServer) shellThreadID() string {
	if s == nil || s.agent == nil {
		return ""
	}
	return s.agent.Cfg.ThreadID
}

func (s *appServer) handleMessage(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Text        string   `json:"text"`
		ThreadID    string   `json:"thread_id"`
		Attachments []string `json:"attachments"`
		To          []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"to"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	text := strings.TrimSpace(body.Text)
	var uploads []chatFile
	for _, id := range body.Attachments {
		f, err := openChatUpload(attachmentRoot(), id)
		if err != nil {
			http.Error(w, "unknown attachment", http.StatusBadRequest)
			return
		}
		uploads = append(uploads, f)
	}
	uploads = withScreenShare(uploads)
	uploads = withCameraShare(uploads)
	text = joinChatFiles(text, uploads)
	if s.agent != nil {
		text = s.agent.bindChatFiles(text)
	}
	shown, attached := splitChatFiles(text)
	if strings.TrimSpace(shown) == "" && len(attached) == 0 {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(s.agent.Cfg.AgentInstanceID) == "" && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
		var picks []agentMentionPick
		for _, p := range body.To {
			picks = append(picks, agentMentionPick{ID: p.ID, Name: p.Name})
		}
		mentions, ambiguous, err := resolveWorkspaceAgentMentions(s.agent.Cfg.WorkspaceID, text, picks)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if ambiguous {
			http.Error(w, "choose the agent instance", http.StatusConflict)
			return
		}
		if len(mentions) > 0 {
			bodyText := stripResolvedMentions(text, mentions)
			if s.agent != nil {
				bodyText = s.agent.bindChatFiles(bodyText)
			}
			shownBody, attachedBody := splitChatFiles(bodyText)
			if strings.TrimSpace(shownBody) == "" && len(attachedBody) == 0 {
				http.Error(w, "write the message after the name", http.StatusBadRequest)
				return
			}
			view, err := s.workspaceMentionThread()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := s.recordAgentMentions(bodyText, mentions, body.ThreadID); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			delivered := make([]map[string]string, 0, len(mentions))
			for _, m := range mentions {
				delivered = append(delivered, map[string]string{"id": m.ID, "name": m.Name})
			}
			writeJSONStatus(w, http.StatusAccepted, map[string]any{"accepted": true, "queued": false, "delivered": delivered, "text": strings.TrimSpace(shownBody), "wake": bodyText, "files": chatFileNames(attachedBody), "thread_id": view})
			return
		}
	}
	if s.realtimeCallOpen() {
		s.mu.Lock()
		callThread := s.realtimeThread
		s.mu.Unlock()
		if callThread == "" || strings.TrimSpace(body.ThreadID) == "" || strings.TrimSpace(body.ThreadID) == callThread {
			if err := s.realtimeCallAgent().add(map[string]any{"role": "user", "content": text}); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSONStatus(w, http.StatusAccepted, map[string]any{"accepted": true, "realtime": true, "text": text})
			return
		}
	}
	if !s.agent.Cfg.HasModelProvider {
		http.Error(w, "no model provider is configured", http.StatusConflict)
		return
	}
	target := strings.TrimSpace(body.ThreadID)
	// An agent instance keeps its chat on a fixed "main" thread that is not a
	// workspace thread, so the thread the agent already runs on needs no lookup.
	if target != "" && target != s.agent.Cfg.ThreadID {
		if _, err := readThreadMeta(s.agent.Cfg.WorkspaceID, target); err != nil {
			http.Error(w, "unknown thread", http.StatusBadRequest)
			return
		}
	}
	queued, err := s.acceptAgentText(text, "user", "message", target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSONStatus(w, http.StatusAccepted, map[string]any{"accepted": true, "queued": queued})
}

// acceptAgentText takes one human message. view is the thread the human is
// looking at; empty falls back to the view this process tracks. Naming it
// keeps two open chats apart: the message lands where it was typed, not where
// another window happens to point.
func (s *appServer) acceptAgentText(text, from, kind, view string) (queued bool, err error) {
	text = trimChatText(text)
	if text == "" {
		return false, fmt.Errorf("text required")
	}
	if err := agentSpendLimitError(s.agent); err != nil {
		return false, err
	}
	s.noteUserTurn(view)
	inst := ""
	if s.agent != nil {
		inst = strings.TrimSpace(s.agent.Cfg.AgentInstanceID)
	}
	if inst != "" && strings.TrimSpace(from) == "" && (strings.TrimSpace(kind) == "" || kind == "message") {
		_ = setAgentWakesHeld(inst, false)
	}
	if inst == "" && s.agent != nil && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
		view = strings.TrimSpace(view)
		if view == "" {
			view = s.shellThreadID()
		}
		run := s.agent.Cfg.ThreadID
		if view != "" && view != run {
			if s.startupWaiting() {
				if err := enqueueThreadItem(s.agent.Cfg.WorkspaceID, view, AgentQueueItem{Text: text, From: from, Kind: kind}); err != nil {
					return false, err
				}
				return true, nil
			}
			if s.threadBusy(view) {
				return s.steerThread(view, text)
			}
			if err := s.startForkedRun(view, text); err != nil {
				return false, err
			}
			return false, nil
		}
	}
	if s.startAgentRun(text) {
		return false, nil
	}
	// Busy: steer the in-flight run of that chat (same idea as CLI typing
	// while working). The shell's own chat runs on a forked agent, so the
	// run's agent is the one that reads steering — not the idle shell.
	chat := strings.TrimSpace(view)
	if chat == "" {
		chat = s.shellThreadID()
	}
	if queued, err := s.steerThread(chat, text); err == nil {
		return queued, nil
	}
	// Durable wake queue for agent instances (alarms / multi-agent).
	if inst == "" {
		// A workspace chat also keeps its text while the worker still waits for
		// the MCP servers, instead of rejecting it as busy.
		if s.startupWaiting() && strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
			if err := enqueueThreadItem(s.agent.Cfg.WorkspaceID, chat, AgentQueueItem{Text: text, From: from, Kind: kind}); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, fmt.Errorf("agent busy")
	}
	if err := enqueueAgentMessage(inst, text, from, kind); err != nil {
		return false, err
	}
	return true, nil
}

func (s *appServer) startAgentRun(text string) bool {
	return s.startAgentRunWake(text, s.agent.Cfg.WorkspaceID, s.shellThreadID(), AgentQueueItem{})
}

// wakeAttachedThreadForPeer starts a run for a peer message that was just
// appended to the attached thread, in the [From ...] form parsePeerUserText
// reads.
// wakePeerForChat starts one run for a peer message in the chat it names.
// Whether a client shows that chat does not matter (REQ-AG-39).
func (s *appServer) wakePeerForChat(name, text, ws, threadID string) bool {
	return s.wakePeerRun(formatPeerUserText(name, text), ws, threadID)
}

// queuePendingPeer remembers, per chat, a peer message that reached a running
// chat. The journal keeps it for the transcript, but no run has seen it yet.
func (s *appServer) queuePendingPeer(threadID, name, text string) {
	threadID = strings.TrimSpace(threadID)
	name = strings.TrimSpace(name)
	text = trimChatText(text)
	if threadID == "" || name == "" || text == "" {
		return
	}
	s.mu.Lock()
	if s.peerPending == nil {
		s.peerPending = map[string][]pendingPeer{}
	}
	s.peerPending[threadID] = append(s.peerPending[threadID], pendingPeer{Name: name, Text: text})
	path, data, remove := s.pendingSnapshotLocked()
	s.mu.Unlock()
	persistPending(path, data, remove)
}

// pumpPeerWakes starts one run for peer messages that arrived while their chat
// was busy. One chat per pump keeps a fan-out bounded; each chat keeps its own
// brake.
func (s *appServer) pumpPeerWakes() bool {
	if s.agent == nil || s.realtimeCallOpen() {
		// A live call owns delivery while it lasts; the stored messages wait
		// for it to end. The call slot is one for the process.
		return false
	}
	ws := s.agent.Cfg.WorkspaceID
	s.mu.Lock()
	ids := make([]string, 0, len(s.peerPending))
	for id, list := range s.peerPending {
		if len(list) > 0 {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		s.mu.Lock()
		peers := s.peerPending[id]
		delete(s.peerPending, id)
		path, data, remove := s.pendingSnapshotLocked()
		s.mu.Unlock()
		persistPending(path, data, remove)
		if len(peers) == 0 {
			continue
		}
		if s.wakePeerRun(peerWakeText(peers), ws, id) {
			return true
		}
		// The chat is busy again or its peer chain waits for the human: keep
		// the messages for the next idle moment after a human turn there.
		s.mu.Lock()
		s.peerPending[id] = append(peers, s.peerPending[id]...)
		path, data, remove = s.pendingSnapshotLocked()
		s.mu.Unlock()
		persistPending(path, data, remove)
	}
	return false
}

// wakePeerRun starts one run for peer wake text in the named chat. The text
// carries the peer name in the form parsePeerUserText reads, so the run shows
// it as a peer message and not as user text. A chat that is already running
// keeps the message for its next run, and one peer message wakes a chat at
// most once until a human writes there (noteUserTurn). The brake is per chat:
// two chats do not consume each other's.
func (s *appServer) wakePeerRun(text, ws, threadID string) bool {
	s.mu.Lock()
	if s.agent == nil || s.peerWoken[threadID] {
		s.mu.Unlock()
		return false
	}
	if s.runs[threadID] != nil {
		s.mu.Unlock()
		return false
	}
	shell := s.agent.Cfg.ThreadID
	if s.peerWoken == nil {
		s.peerWoken = map[string]bool{}
	}
	s.peerWoken[threadID] = true
	path, data, remove := s.pendingSnapshotLocked()
	wake := s.startPeerRun
	s.mu.Unlock()
	persistPending(path, data, remove)
	if wake == nil {
		if threadID == shell {
			wake = s.startAgentRunWake
		} else {
			wake = func(text, ws, id string, item AgentQueueItem) bool {
				return s.startForkedRunWake(id, text, ws, item) == nil
			}
		}
	}
	if wake(text, ws, threadID, AgentQueueItem{}) {
		return true
	}
	// Nothing started (a race with another run or a closed realtime call). Allow
	// the next peer message to wake the chat again instead of swallowing it.
	s.mu.Lock()
	delete(s.peerWoken, threadID)
	path, data, remove = s.pendingSnapshotLocked()
	s.mu.Unlock()
	persistPending(path, data, remove)
	fmt.Fprintf(os.Stderr, "keimling: peer message for thread %s stored, no run started\n", threadID)
	return false
}

// noteUserTurn ends a peer chain in one chat: once the human writes there, a
// peer message may wake that chat again.
func (s *appServer) noteUserTurn(threadID string) {
	if s == nil {
		return
	}
	threadID = strings.TrimSpace(threadID)
	s.mu.Lock()
	if threadID == "" && s.agent != nil {
		threadID = strings.TrimSpace(s.agent.Cfg.ThreadID)
	}
	changed := false
	if threadID != "" {
		if _, ok := s.peerWoken[threadID]; ok {
			delete(s.peerWoken, threadID)
			changed = true
		}
	}
	if changed {
		path, data, remove := s.pendingSnapshotLocked()
		s.mu.Unlock()
		persistPending(path, data, remove)
		return
	}
	s.mu.Unlock()
}

// broadcastWakeMessage shows a queued wake in the transcript with its real role:
// a watch result, a peer message, a collapsed system note, or else user text.
func (s *appServer) broadcastWakeMessage(text, threadID string) {
	if s == nil || s.hub == nil {
		return
	}
	m := wakeSessionMessage(text)
	payload := map[string]any{"role": m.Role, "text": m.Text, "thread_id": threadID}
	if m.Name != "" {
		payload["name"] = m.Name
	}
	if m.Collapsed {
		payload["collapsed"] = true
	}
	if len(m.Files) > 0 {
		payload["files"] = m.Files
	}
	s.hub.Broadcast("message", payload)
}

// takeActiveWakes drains wakes queued for a chat whose run is still working.
// They join the transcript at the next model-round boundary instead of waiting
// for the run to become idle. The hook shows each wake to connected clients.
func (s *appServer) takeActiveWakes(a *Agent) []string {
	if s == nil || a == nil {
		return nil
	}
	inst := strings.TrimSpace(a.Cfg.AgentInstanceID)
	var items []AgentQueueItem
	var ws, thread string
	if inst != "" {
		if agentWakesHeld(inst) {
			return nil
		}
		got, err := dequeueAgentMessages(inst)
		if err != nil || len(got) == 0 {
			return nil
		}
		items = got
	} else {
		ws = strings.TrimSpace(a.Cfg.WorkspaceID)
		thread = strings.TrimSpace(a.Cfg.ThreadID)
		if ws == "" || thread == "" {
			return nil
		}
		got, err := dequeueThreadMessages(ws, thread)
		if err != nil || len(got) == 0 {
			return nil
		}
		items = got
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		var text string
		if inst != "" {
			text = formatQueueWake(it)
		} else {
			text = threadWakeText(it)
			if it.WatchID != "" {
				_ = dropThreadWatch(ws, thread, it.WatchID)
			}
		}
		text = trimChatText(text)
		if text == "" {
			continue
		}
		s.broadcastWakeMessage(text, a.Cfg.ThreadID)
		out = append(out, text)
	}
	return out
}

// preloadMCPForRun restores the MCP tools this chat used before on the agent
// that carries the run. A fresh run agent has an empty loaded set, so the
// shell agent's set would not reach the model request.
func preloadMCPForRun(a *Agent) {
	if a == nil {
		return
	}
	if note := a.preloadMCPTools(); note != "" {
		a.println(note)
	}
}

// startAgentRunWake starts a run of the shell agent for a queued wake. It
// reports the watch it handled once that run ends.
func (s *appServer) startAgentRunWake(text, ws, threadID string, item AgentQueueItem) bool {
	if s.sessionClosed() {
		return false
	}
	if s.startupWaiting() {
		s.setStartupNote(mcpStartupNote)
		return false
	}
	if s.realtimeCallOpen() {
		s.mu.Lock()
		callThread := s.realtimeThread
		s.mu.Unlock()
		if callThread == "" || callThread == threadID {
			preloadMCPForRun(s.realtimeCallAgent())
			if s.injectRealtimeWake(text, threadID) {
				s.finishThreadWake(ws, threadID, item)
				return true
			}
			return false
		}
		// The live call belongs to another chat. This thread still gets its run.
	}
	s.mu.Lock()
	if s.agent == nil || s.runs[threadID] != nil {
		s.mu.Unlock()
		return false
	}
	agent, ownsJournal, err := s.runAgentFor(threadID)
	if err != nil {
		return false
	}
	agent.wakeWatchID = ""
	if item.Kind == "watch" || item.Kind == "alarm" {
		agent.wakeWatchID = strings.TrimSpace(item.WatchID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.runs[threadID] = &Run{Chat: threadID, Workspace: ws, Shell: true, Agent: agent, Cancel: cancel, Started: time.Now()}
	control := newTaskControl(cancel)
	agent.Control = control
	s.mu.Unlock()

	s.hub.Broadcast("line", map[string]string{"text": "\n› " + lineChatText(text) + "\n"})
	s.broadcastWakeMessage(text, agent.Cfg.ThreadID)
	s.hub.Broadcast("status", map[string]string{"state": "running", "thread_id": agent.Cfg.ThreadID})

	go func() {
		markThreadRun(s.runMarkerPlace(ws, threadID, agent))
		preloadMCPForRun(agent)
		finished := false
		defer func() {
			agent.wakeWatchID = ""
			clearThreadRun(s.runMarkerPlace(ws, threadID, agent))
			s.mu.Lock()
			delete(s.runs, threadID)
			s.mu.Unlock()
			if ownsJournal && agent.Journal != nil {
				_ = agent.Journal.Close()
			}
			s.hub.Broadcast("status", map[string]string{"state": "idle", "thread_id": agent.Cfg.ThreadID})
			s.settleThreadWake(ws, threadID, item, finished)
			s.pumpAgentWakes()
			s.drainThreadQueue()
			if hook := s.testRunFinished; hook != nil {
				hook(threadID)
			}
		}()
		err := agent.Run(ctx, text, bufio.NewReader(strings.NewReader("")))
		if err != nil && ctx.Err() != nil {
			// A cancelled run can leave a dangling function_call (e.g. while
			// awaiting approval) which the Responses API rejects on the next
			// message. Mark such calls interrupted before releasing busy.
			// Run already recorded a Stopped note in the transcript.
			_ = agent.repairInterruptedCalls()
		}
		// A user stop counts as handled; only a real failure retries.
		finished = err == nil || ctx.Err() != nil
	}()
	return true
}

// newRunAgent builds the agent that carries one run: the shared runtime plus the
// journal of that chat. The server's own agent stays runtime-only for a
// workspace; an agent instance has exactly one chat and keeps its journal.
func (s *appServer) newRunAgent(threadID string) (*Agent, error) {
	if s.agent == nil || s.agent.Client == nil {
		return nil, fmt.Errorf("no model client")
	}
	session := s.agent.Client.session
	if session == nil {
		session = newSessionUsage(s.agent.Client.InputTokens, s.agent.Client.OutputTokens)
		s.agent.Client.session = session
	}
	b := &Agent{
		Cfg:         s.agent.Cfg,
		Client:      &Client{APIKey: s.agent.Client.APIKey, BaseURL: s.agent.Client.BaseURL, HTTP: s.agent.Client.HTTP, Parallel: s.agent.Client.Parallel, Spend: s.agent.Client.Spend, SessionID: s.agent.Client.SessionID, session: session},
		Skills:      s.agent.Skills,
		MCP:         s.agent.MCP,
		Credentials: s.agent.Credentials,
		SessionCtx:  s.agent.SessionCtx,
		Shares:      s.agent.Shares,
		Artifacts:   s.agent.Artifacts,
		ApprovalCh:  make(chan bool, 1),
		dirs:        s.agent.dirTable(),
	}
	// Account this run's calls to the run's own thread, not the shell agent's
	// current thread: background runs and delegate subagents share this client.
	if b.Client.Spend != nil {
		b.Client.Spend = agentSpendHook(b)
	}
	if err := b.attachThreadJournal(threadID); err != nil {
		return nil, err
	}
	b.Emit = func(kind, text string) {
		s.emitFork(b, kind, text)
	}
	b.TakeWakes = func() []string {
		return s.takeActiveWakes(b)
	}
	return b, nil
}

// runAgentFor returns the agent that should carry a run of this chat, and
// whether the caller owns (and must close) its journal.
func (s *appServer) runAgentFor(threadID string) (*Agent, bool, error) {
	if s.agent == nil {
		return nil, false, fmt.Errorf("no agent")
	}
	if strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		return s.agent, false, nil
	}
	b, err := s.newRunAgent(threadID)
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

// runJournal is the journal a chat is writing right now, whether a forked run
// or the shell agent holds it.
func (s *appServer) runJournal(id string) *Journal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.runs[id]; run != nil && run.Agent != nil {
		return run.Agent.Journal
	}
	if s.agent != nil && s.agent.Cfg.ThreadID == id {
		return s.agent.Journal
	}
	return nil
}

// shellBusyLocked reports whether the shell chat holds a run. Callers hold s.mu.
func (s *appServer) shellBusyLocked() bool {
	return s.agent != nil && s.runs[s.agent.Cfg.ThreadID] != nil
}

func (s *appServer) shellBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shellBusyLocked()
}

func (s *appServer) threadBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.runs[id]
	return ok
}

// threadIDsRunning lists every thread a run holds right now. The sidebar lamp
// follows this, so a run in a thread the shell is not on still shows green.
func (s *appServer) threadIDsRunning() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.runs))
	for id := range s.runs {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (s *appServer) otherBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tid := range s.runs {
		if tid != id {
			return true
		}
	}
	return false
}

func (s *appServer) steerThread(id, text string) (bool, error) {
	s.mu.Lock()
	var agent *Agent
	if run := s.runs[id]; run != nil {
		agent = run.Agent
	}
	if agent == nil && s.agent != nil && s.agent.Cfg.ThreadID == id {
		agent = s.agent
	}
	s.mu.Unlock()
	if agent == nil || agent.Control == nil {
		return false, fmt.Errorf("agent busy")
	}
	select {
	case agent.Control.events <- controlEvent{kind: "steer", text: text}:
		return true, nil
	default:
		return false, fmt.Errorf("steering queue is full")
	}
}

func (s *appServer) startForkedRun(threadID, text string) error {
	return s.startForkedRunWake(threadID, text, "", AgentQueueItem{})
}

// startForkedRunWake runs one thread outside the shell agent, for a wake whose
// watch is dropped once that run succeeded.
func (s *appServer) startForkedRunWake(threadID, text, ws string, item AgentQueueItem) error {
	if s.agent == nil || s.agent.Client == nil {
		return fmt.Errorf("no model client")
	}
	if s.sessionClosed() {
		return fmt.Errorf("worker is closed")
	}
	s.mu.Lock()
	callOn := s.realtimeOn
	callThread := s.realtimeThread
	s.mu.Unlock()
	if callOn && callThread != "" && callThread == threadID {
		return fmt.Errorf("thread is on a call")
	}
	b, err := s.newRunAgent(threadID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	control := newTaskControl(cancel)
	b.Control = control
	s.mu.Lock()
	if s.runs[threadID] != nil {
		s.mu.Unlock()
		cancel()
		if b.Journal != nil {
			_ = b.Journal.Close()
		}
		return fmt.Errorf("thread is already running")
	}
	s.runs[threadID] = &Run{Chat: threadID, Workspace: ws, Agent: b, Cancel: cancel, Started: time.Now()}
	s.mu.Unlock()
	markThreadRun(s.runMarkerPlace(ws, threadID, b))
	s.broadcastWakeMessage(text, threadID)
	s.hub.Broadcast("status", map[string]string{"state": "running", "thread_id": threadID})
	go func() {
		finished := false
		defer func() {
			clearThreadRun(s.runMarkerPlace(ws, threadID, b))
			s.mu.Lock()
			delete(s.runs, threadID)
			s.mu.Unlock()
			if b.Journal != nil {
				_ = b.Journal.Close()
			}
			s.hub.Broadcast("status", map[string]string{"state": "idle", "thread_id": threadID})
			s.settleThreadWake(ws, threadID, item, finished)
			if hook := s.testRunFinished; hook != nil {
				hook(threadID)
			}
		}()
		preloadMCPForRun(b)
		err := b.Run(ctx, text, bufio.NewReader(strings.NewReader("")))
		if err != nil && ctx.Err() != nil {
			_ = b.repairInterruptedCalls()
		}
		finished = err == nil || ctx.Err() != nil
	}()
	return nil
}

// prewarmThreadPrompt fills the provider cache for the thread a reader just
// opened. It is a head start only: every failure stays silent.
func (s *appServer) prewarmThreadPrompt(threadID, sessionPath string) {
	if s == nil || s.agent == nil || s.agent.Client == nil {
		return
	}
	// One warm per thread. Building the instructions (AGENTS.md files, skills
	// catalog, plugin rules) costs more than the warm, and this runs on every
	// session GET, not only when the reader opens the thread.
	// shortcut: a changed instruction prefix is warmed again only after a restart.
	if _, seen := prewarmedThreads.LoadOrStore(sessionPath+"\x00"+s.agent.Client.BaseURL, true); seen {
		return
	}
	warm := &Agent{
		Cfg:         s.agent.Cfg,
		Client:      s.agent.Client,
		MCP:         s.agent.MCP,
		Credentials: s.agent.Credentials,
		Skills:      s.agent.Skills,
		Shares:      s.agent.Shares,
	}
	warm.Cfg.ThreadID = threadID
	warm.Cfg.SessionPath = sessionPath
	warm.prewarmPromptCache()
}

func (s *appServer) emitFork(a *Agent, kind, text string) {
	if a == nil {
		return
	}
	id := a.Cfg.ThreadID
	if kind == "status" {
		s.hub.Broadcast("status", map[string]string{"state": text, "thread_id": id})
		return
	}
	if kind == "approval" {
		var payload map[string]any
		if json.Unmarshal([]byte(text), &payload) == nil {
			payload["thread_id"] = id
			s.mu.Lock()
			if run := s.runs[id]; run != nil {
				run.Approval = payload
			}
			s.mu.Unlock()
			s.noteApproval(id, payload)
			s.hub.Broadcast("approval", payload)
		}
		return
	}
	if kind == "line" {
		s.hub.Broadcast("line", map[string]string{"text": text, "thread_id": id})
		return
	}
	if s.agent != nil && s.agent.Emit != nil {
		// emitJSON already stamped the chat; the shell emitter only broadcasts.
		s.agent.Emit(kind, text)
	}
}

func (s *appServer) pumpAgentWakes() {
	if s.agent == nil || s.sessionClosed() {
		return
	}
	if s.startupWaiting() {
		s.setStartupNote(mcpStartupNote)
		return
	}
	s.setStartupNote("")
	s.mu.Lock()
	hold := s.forkHold
	s.mu.Unlock()
	if hold {
		return
	}
	inst := strings.TrimSpace(s.agent.Cfg.AgentInstanceID)
	if inst != "" && agentWakesHeld(inst) {
		return
	}
	// A peer message that arrived during the last run wakes the attached
	// thread now that the run is over.
	if s.pumpPeerWakes() {
		return
	}
	s.agent.retryFailedMCP()
	if inst != "" {
		now := time.Now()
		if due, err := dueAgentAlarms(inst, now); err == nil {
			for _, al := range due {
				// The watch id keeps a switched-off watch from waking once more.
				_ = enqueueAgentQueueItem(inst, AgentQueueItem{Text: al.Message, From: "watch", Kind: "watch", WatchID: al.ID})
			}
		}
		s.agent.runDueIntervalWatches(context.Background(), now)
		s.agent.ensureLiveWatches()
	} else {
		s.pumpThreadWakes(time.Now())
		return
	}
	s.mu.Lock()
	busy := s.shellBusyLocked()
	s.mu.Unlock()
	if busy {
		return
	}
	items, err := dequeueAgentMessages(inst)
	if err != nil || len(items) == 0 {
		return
	}
	first := items[0]
	for _, it := range items[1:] {
		_ = enqueueAgentQueueItem(inst, it)
	}
	if !s.startAgentRunWake(formatQueueWake(first), s.agent.Cfg.WorkspaceID, s.shellThreadID(), first) {
		// Still busy (race) — put the head back so nothing is lost.
		_ = enqueueAgentQueueItem(inst, first)
	}
}

// pumpThreadWakes fires the due watches of every thread in this workspace and
// starts one pending thread run per tick. A restart runs the same path, so a
// wake that arrived while the process was gone is queued once and handled.
// A chat arms its file, command, and interval watches through a forked agent,
// which carries the thread's journal and directory.
func (s *appServer) pumpThreadWakes(now time.Time) {
	ws := strings.TrimSpace(s.agent.Cfg.WorkspaceID)
	if ws == "" {
		return
	}
	threads, err := listThreads(ws)
	if err != nil {
		return
	}
	started := false
	for _, th := range threads {
		s.armThreadWatches(ws, th.ID, now)
		if _, err := fireDueThreadWatches(ws, th.ID, now); err != nil {
			continue
		}
		if started {
			continue
		}
		if s.drainThreadQueueFor(ws, th.ID, now) {
			started = true
		}
	}
}

// armThreadWatches keeps the live processes and file watchers of one chat in
// step with its watch file, exactly as an agent instance does.
func (s *appServer) armThreadWatches(ws, threadID string, now time.Time) {
	place := threadWatchPlace(ws, threadID)
	list, err := readWatches(place.path)
	if err != nil || len(list) == 0 {
		watchHubFor(place.key).stopMissing(map[string]bool{})
		return
	}
	a := s.threadWatchAgent(ws, threadID)
	if a == nil {
		return
	}
	a.ensureLiveWatchesAt(place)
	// A chain runs off the pump: a step that asks a human, or one that takes a
	// while, must not stall every other watch. tryStart keeps one run per watch.
	go a.runDueIntervalWatchesAt(context.Background(), now, place)
}

// threadWatchAgent builds a short-lived agent for the watch chain of one chat.
// It uses that thread's working directory and its tools, but writes no journal
// and starts no run of its own: a watch reports through its wake.
func (s *appServer) threadWatchAgent(ws, threadID string) *Agent {
	if s.agent == nil {
		return nil
	}
	a := &Agent{
		Cfg:         s.agent.Cfg,
		Client:      s.agent.Client,
		Skills:      s.agent.Skills,
		MCP:         s.agent.MCP,
		Credentials: s.agent.Credentials,
		SessionCtx:  s.agent.SessionCtx,
		Shares:      s.agent.Shares,
		Artifacts:   s.agent.Artifacts,
		dirs:        s.agent.dirTable(),
	}
	a.Cfg.AgentInstanceID = ""
	a.Cfg.WorkspaceID = ws
	a.Cfg.ThreadID = threadID
	a.Cfg.SessionPath = threadSessionPath(ws, threadID)
	if a.Client != nil && a.Client.Spend != nil {
		c := *a.Client
		c.Spend = agentSpendHook(a)
		a.Client = &c
	}
	return a
}

// drainThreadQueueFor starts the head wake of one thread queue. It reports
// whether a run started.
func (s *appServer) drainThreadQueueFor(ws, threadID string, now time.Time) bool {
	s.mu.Lock()
	if s.agent == nil || s.runs[threadID] != nil {
		s.mu.Unlock()
		return false
	}
	shellThread := s.agent.Cfg.ThreadID
	callOn := s.realtimeOn
	callThread := s.realtimeThread
	s.mu.Unlock()
	item, ok, err := dequeueThreadMessage(ws, threadID)
	if err != nil || !ok {
		return false
	}
	text := threadWakeText(item)
	// The live call already owns this chat's journal, so hand the wake to it
	// instead of opening a second writer for the same thread.
	if callOn && callThread != "" && callThread == threadID {
		if !s.injectRealtimeWake(text, threadID) {
			s.requeueThreadItem(ws, threadID, item)
			return false
		}
		s.finishThreadWake(ws, threadID, item)
		return true
	}
	if shellThread == threadID {
		if s.startAgentRunWake(text, ws, threadID, item) {
			return true
		}
	} else if s.startForkedRunWake(threadID, text, ws, item) == nil {
		return true
	}
	s.requeueThreadItem(ws, threadID, item)
	return false
}

// requeueThreadItem puts a wake back after its run could not start or failed.
// A watch wake that already failed often enough gives up and drops its watch. A
// plain message wake has no watch to drop and stays queued until a run handles
// it, so text is never lost to a failed run.
func (s *appServer) requeueThreadItem(ws, threadID string, item AgentQueueItem) {
	if item.Attempts+1 >= wakeThreadRetryLimit && (item.WatchID != "" || item.Kind == "watch" || item.Kind == "alarm") {
		if item.WatchID != "" {
			_ = dropThreadWatch(ws, threadID, item.WatchID)
		}
		return
	}
	item.Attempts++
	_ = enqueueThreadItem(ws, threadID, item)
}

// settleThreadWake settles a wake after its run ends. A failed run puts the wake
// back, whether it came from a watch or from queued message text.
func (s *appServer) settleThreadWake(ws, threadID string, item AgentQueueItem, finished bool) {
	if item.Text == "" && item.WatchID == "" {
		return
	}
	if finished {
		s.finishThreadWake(ws, threadID, item)
		return
	}
	s.requeueThreadItem(ws, threadID, item)
}

// finishThreadWake drops the watch of a wake whose run succeeded.
func (s *appServer) finishThreadWake(ws, threadID string, item AgentQueueItem) {
	if item.WatchID == "" {
		return
	}
	_ = dropThreadWatch(ws, threadID, item.WatchID)
}
