package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed webui/*
var webuiFS embed.FS

type appServerOpts struct {
	AccessSecret string
	Agent        *Agent
	// noWakeLoop, set only by tests, keeps the background wake pump off: the
	// test calls pumpAgentWakes() itself instead of racing a ticker goroutine.
	noWakeLoop bool
}

type appServer struct {
	secret string
	agent  *Agent
	hub    *eventHub
	mux    *http.ServeMux
	// startedAt identifies this process. A client compares it after a lost
	// event stream, so a replaced backend turns into a page reload.
	startedAt time.Time

	mu sync.Mutex
	// runs holds every live run, keyed by chat. The shell chat is one of them;
	// there is no separate "busy" flag that only the shell run could set.
	runs     map[string]*Run
	forkHold bool // keeps the wake pump off between a forced stop and its fork
	// startupNote is set while the worker holds the wake pump back for the
	// initial MCP connect. Clients show it and clear it by the same SSE event.
	startupNote           string
	skillCandidates       []SkillCandidate
	skillPreviews         *skillPreviewHub
	pendingProviders      []modelProvider
	pendingActiveProvider string
	budgetCache           providerBudgetCache
	callTitleRunning      bool
	callTitleDone         bool
	callTitleStarted      time.Time
	realtimeOn            bool
	realtimeGen           uint64
	realtimeCtx           context.Context
	realtimeCancel        context.CancelFunc
	// realtimeThread is the chat the live call belongs to. The call reads and
	// writes that thread's journal, not whichever run currently holds the
	// shell agent.
	realtimeThread string
	realtimeAgent  *Agent
	// realtimeToolCtx belongs to tool work started from the live call. Ending
	// the call must not cancel it; only an explicit stop does.
	realtimeToolCtx     context.Context
	realtimeToolCancel  context.CancelFunc
	realtimeToolActive  int
	realtimeCloseAgents []*Agent
	speakerMu           sync.Mutex
	speaker             *speakerPipe
	speakerDrop         bool
	// liveDelegateMu serialises GPT-Live client delegations so two backend
	// agent runs never write the same call journal at once.
	liveDelegateMu sync.Mutex

	// peerWoken records, per chat, that the last run there came from a peer
	// message. A further peer message does not wake that chat until the human
	// writes in it, so two agents cannot answer each other forever. The brake
	// belongs to the chat, never to what a client shows (REQ-AG-39).
	peerWoken map[string]bool
	// peerPending holds, per chat, peer messages that arrived while that chat
	// was running. The journal stores them, but the run never loaded them, so
	// pumpPeerWakes starts one run for them once that run is over.
	peerPending map[string][]pendingPeer
	// startPeerRun starts the run for a peer message. Tests replace it to
	// observe the wake without a model call.
	startPeerRun func(text, ws, threadID string, item AgentQueueItem) bool
	// testRunFinished, set only by tests, is called when a run goroutine has
	// fully finished: run map cleared, journal closed, wake settled, queue
	// drained. A test waits on it so its temp home cleanup does not race the
	// goroutine and leak writes into the next test's home.
	testRunFinished func(threadID string)
	// approvals is the question currently waiting on each thread of this worker.
	// The sidebar reads it so a chat switch does not hide the question.
	approvals map[string]map[string]any
	// calibLast is the newest click reported by the realtime calibration page.
	calibMu   sync.Mutex
	calibLast map[string]any
}

// pendingPeer is one peer message that arrived during a run of the attached
// thread and has not reached a run yet.
type pendingPeer struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// workerPending survives a restart: the questions a run asked and the peer
// messages no run has seen. The journal holds neither.
type workerPending struct {
	Approvals map[string]map[string]any `json:"approvals,omitempty"`
	// Peers and PeerWoken are the flat fields written before the peer brake
	// became per chat. They still load and restore into the shell chat.
	Peers     []pendingPeer `json:"peers,omitempty"`
	PeerWoken bool          `json:"peer_woken,omitempty"`

	PeerPending       map[string][]pendingPeer `json:"peer_pending,omitempty"`
	PeerWokenByThread map[string]bool          `json:"peer_woken_by_thread,omitempty"`
}

func newAppServer(opts appServerOpts) *appServer {
	s := &appServer{
		secret:        opts.AccessSecret,
		agent:         opts.Agent,
		hub:           newEventHub(),
		mux:           http.NewServeMux(),
		skillPreviews: newSkillPreviewHub(),
		runs:          map[string]*Run{},
		approvals:     map[string]map[string]any{},
		peerWoken:     map[string]bool{},
		peerPending:   map[string][]pendingPeer{},
		startedAt:     time.Now().UTC(),
	}
	if s.agent != nil {
		if s.agent.Shares == nil {
			s.agent.Shares = newFileShareHub()
		}
		if s.agent.Client != nil && s.agent.Client.session == nil {
			s.agent.Client.session = newSessionUsage(s.agent.Client.InputTokens, s.agent.Client.OutputTokens)
		}
		if base := strings.TrimSpace(s.agent.Cfg.PublicURL); base != "" {
			s.agent.Shares.SetPublicBase(base)
		}
		s.agent.TakeWakes = func() []string {
			return s.takeActiveWakes(s.agent)
		}
		s.agent.Emit = func(kind, text string) {
			switch kind {
			case "status":
				s.hub.Broadcast("status", map[string]string{"state": text, "thread_id": s.agent.Cfg.ThreadID})
			case "progress":
				var payload map[string]any
				if json.Unmarshal([]byte(text), &payload) == nil {
					s.hub.Broadcast("progress", payload)
					return
				}
			case "message", "tool", "thinking", "growth", "timings", "screen_overlay", "safety_countdown":
				var payload map[string]any
				if json.Unmarshal([]byte(text), &payload) == nil {
					s.hub.Broadcast(kind, payload)
					return
				}
			case "approval":
				var payload map[string]any
				if json.Unmarshal([]byte(text), &payload) == nil {
					tid := ""
					if s.agent != nil {
						tid = s.agent.Cfg.ThreadID
					}
					s.noteApproval(tid, payload)
					s.hub.Broadcast("approval", payload)
					return
				}
				s.hub.Broadcast("line", map[string]string{"text": text, "thread_id": s.shellThreadID()})
			case "artifact":
				var payload map[string]any
				if json.Unmarshal([]byte(text), &payload) == nil {
					s.hub.Broadcast("artifact", payload)
					return
				}
				s.hub.Broadcast("line", map[string]string{"text": text, "thread_id": s.shellThreadID()})
			case "compaction":
				var payload map[string]any
				if json.Unmarshal([]byte(text), &payload) == nil {
					s.hub.Broadcast("compaction", payload)
					return
				}
				s.hub.Broadcast("line", map[string]string{"text": text, "thread_id": s.shellThreadID()})
			case "thread":
				var payload map[string]any
				if json.Unmarshal([]byte(text), &payload) == nil {
					s.hub.Broadcast("thread", payload)
					return
				}
				s.hub.Broadcast("line", map[string]string{"text": text, "thread_id": s.shellThreadID()})
			default:
				s.hub.Broadcast("line", map[string]string{"text": text, "thread_id": s.shellThreadID()})
			}
		}
		if s.agent.ApprovalCh == nil {
			s.agent.ApprovalCh = make(chan bool, 1)
		}
		// A restart drops the run, not the question it was waiting on or the
		// peer messages no run has seen yet.
		s.restorePending()
		if strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
			if !opts.noWakeLoop {
				go s.agentWakeLoop()
			}
		} else if strings.TrimSpace(s.agent.Cfg.WorkspaceID) != "" {
			// A workspace chat keeps watches too; the loop replays what it missed
			// while the process was gone.
			s.agent.Cfg.WatchesLive = true
			// A run the restart killed continues on its own, with an interrupted
			// tool call marked for inspection instead of a blind retry.
			resumeInterruptedRuns(s.agent.Cfg.WorkspaceID)
			if !opts.noWakeLoop {
				go s.agentWakeLoop()
			}
		}
	}
	ui, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(ui))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			writeWebUIPage(w, "login.html")
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/assets/") {
			http.NotFound(w, r)
			return
		}
		// Without this, mobile browsers keep an old app.css/app.js across deploys.
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})
	s.mux.Handle("/ui", s.requireSecret(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeWebUIPage(w, "index.html")
	})))
	s.mux.HandleFunc("/calibration", s.handleCalibration)
	s.mux.HandleFunc("/api/calibration/click", s.handleCalibrationClick)
	s.mux.HandleFunc("/api/calibration/state", s.handleCalibrationState)
	s.mux.Handle("/api/health", s.requireSecret(http.HandlerFunc(s.handleHealth)))
	s.mux.Handle("/api/session", s.requireSecret(http.HandlerFunc(s.handleSession)))
	s.mux.Handle("/api/workspaces", s.requireSecret(http.HandlerFunc(s.handleWorkspaces)))
	s.mux.Handle("/api/workspaces/open", s.requireSecret(http.HandlerFunc(s.handleWorkspaceOpen)))
	s.mux.Handle("/api/workspaces/switch", s.requireSecret(http.HandlerFunc(s.handleWorkspaceSwitch)))
	s.mux.Handle("/api/workspaces/hide", s.requireSecret(http.HandlerFunc(s.handleWorkspaceHide)))
	s.mux.Handle("/api/workspaces/rename", s.requireSecret(http.HandlerFunc(s.handleWorkspaceRename)))
	s.mux.Handle("/api/workspaces/instructions", s.requireSecret(http.HandlerFunc(s.handleWorkspaceInstructions)))
	s.mux.Handle("/api/workspaces/restore", s.requireSecret(http.HandlerFunc(s.handleWorkspaceRestore)))
	s.mux.Handle("/api/threads", s.requireSecret(http.HandlerFunc(s.handleThreads)))
	s.mux.Handle("/api/threads/switch", s.requireSecret(http.HandlerFunc(s.handleThreadSwitch)))
	s.mux.Handle("/api/threads/delete", s.requireSecret(http.HandlerFunc(s.handleThreadDelete)))
	s.mux.Handle("/api/threads/autopilot", s.requireSecret(http.HandlerFunc(s.handleThreadAutopilot)))
	s.mux.Handle("/api/threads/model", s.requireSecret(http.HandlerFunc(s.handleThreadModel)))
	s.mux.Handle("/api/threads/low-context", s.requireSecret(http.HandlerFunc(s.handleLowContext)))
	s.mux.Handle("/api/threads/deliver", s.requireSecret(http.HandlerFunc(s.handleThreadDeliver)))
	s.mux.Handle("/api/context", s.requireSecret(http.HandlerFunc(s.handleContext)))
	s.mux.Handle("/api/watches", s.requireSecret(http.HandlerFunc(s.handleWatches)))
	s.mux.Handle("/api/instance/reset", s.requireSecret(http.HandlerFunc(s.handleInstanceReset)))
	s.mux.Handle("/api/compact", s.requireSecret(http.HandlerFunc(s.handleCompact)))
	s.mux.Handle("/api/skills", s.requireSecret(http.HandlerFunc(s.handleSkills)))
	s.mux.Handle("/api/skills/enabled", s.requireSecret(http.HandlerFunc(s.handleSkillEnabled)))
	s.mux.Handle("/api/skills/policy", s.requireSecret(http.HandlerFunc(s.handleSkillPolicy)))
	s.mux.Handle("/api/skills/add", s.requireSecret(http.HandlerFunc(s.handleSkillsAdd)))
	s.mux.Handle("/api/skills/search", s.requireSecret(http.HandlerFunc(s.handleSkillsSearch)))
	s.mux.Handle("/api/skills/preview", s.requireSecret(http.HandlerFunc(s.handleSkillsPreview)))
	s.mux.Handle("/api/skills/preview/file", s.requireSecret(http.HandlerFunc(s.handleSkillsPreviewFile)))
	s.mux.Handle("/api/skills/review", s.requireSecret(http.HandlerFunc(s.handleSkillsReview)))
	s.mux.Handle("/api/skills/install", s.requireSecret(http.HandlerFunc(s.handleSkillsInstall)))
	s.mux.Handle("/api/skills/remove", s.requireSecret(http.HandlerFunc(s.handleSkillsRemove)))
	s.mux.Handle("/api/skills/check-update", s.requireSecret(http.HandlerFunc(s.handleSkillsCheckUpdate)))
	s.mux.Handle("/api/skills/update", s.requireSecret(http.HandlerFunc(s.handleSkillsUpdate)))
	s.mux.Handle("/api/mcp", s.requireSecret(http.HandlerFunc(s.handleMCP)))
	s.mux.Handle("/api/artifact-proxy", s.requireSecret(http.HandlerFunc(s.handleArtifactProxy)))
	s.mux.Handle("/api/mcp/add", s.requireSecret(http.HandlerFunc(s.handleMCPAdd)))
	s.mux.Handle("/api/mcp/start", s.requireSecret(http.HandlerFunc(s.handleMCPStart)))
	s.mux.Handle("/api/mcp/before", s.requireSecret(http.HandlerFunc(s.handleMCPBefore)))
	s.mux.Handle("/api/mcp/remove", s.requireSecret(http.HandlerFunc(s.handleMCPRemove)))
	s.mux.Handle("/api/mcp/enabled", s.requireSecret(http.HandlerFunc(s.handleMCPEnabled)))
	s.mux.Handle("/api/mcp/reload", s.requireSecret(http.HandlerFunc(s.handleMCPReload)))
	s.mux.Handle("/api/mcp/reload-one", s.requireSecret(http.HandlerFunc(s.handleMCPReloadOne)))
	s.mux.Handle("/api/mcp/log", s.requireSecret(http.HandlerFunc(s.handleMCPLog)))
	s.mux.Handle("/api/mcp/allow", s.requireSecret(http.HandlerFunc(s.handleMCPAllow)))
	s.mux.Handle("/api/mcp/sign-in", s.requireSecret(http.HandlerFunc(s.handleMCPSignIn)))
	s.mux.Handle("/api/plugins", s.requireSecret(http.HandlerFunc(s.handlePlugins)))
	s.mux.Handle("/api/plugins/add", s.requireSecret(http.HandlerFunc(s.handlePluginAdd)))
	s.mux.Handle("/api/plugins/enabled", s.requireSecret(http.HandlerFunc(s.handlePluginEnabled)))
	s.mux.Handle("/api/plugins/unit", s.requireSecret(http.HandlerFunc(s.handlePluginUnit)))
	s.mux.Handle("/api/plugins/refresh", s.requireSecret(http.HandlerFunc(s.handlePluginRefresh)))
	s.mux.Handle("/api/plugins/remove", s.requireSecret(http.HandlerFunc(s.handlePluginRemove)))
	s.mux.Handle("/api/plugins/code", s.requireSecret(http.HandlerFunc(s.handlePluginCode)))
	s.mux.Handle("/api/plugins/agent", s.requireSecret(http.HandlerFunc(s.handlePluginAgent)))
	s.mux.Handle("/api/plugin-commands", s.requireSecret(http.HandlerFunc(s.handlePluginCommands)))
	s.mux.Handle(mcpOAuthCallbackPath, http.HandlerFunc(s.handleOAuthCallback))
	s.mux.Handle(mcpOAuthMetaPath, http.HandlerFunc(s.handleOAuthClientMetadata))
	s.mux.Handle("/api/artifacts", s.requireSecret(http.HandlerFunc(s.handleArtifacts)))
	s.mux.Handle("/api/message", s.requireSecret(http.HandlerFunc(s.handleMessage)))
	s.mux.Handle("/api/branch", s.requireSecret(http.HandlerFunc(s.handleBranch)))
	s.mux.Handle("/api/branch/select", s.requireSecret(http.HandlerFunc(s.handleBranchSelect)))
	s.mux.Handle("/api/attachments", s.requireSecret(http.HandlerFunc(s.handleAttachment)))
	s.mux.Handle("/api/workspace-file", s.requireSecret(http.HandlerFunc(s.handleWorkspaceFile)))
	s.mux.Handle("/api/files", s.requireSecret(http.HandlerFunc(s.handleWorkspaceFiles)))
	s.mux.Handle("/api/stop", s.requireSecret(http.HandlerFunc(s.handleStop)))
	s.mux.Handle("/api/pause", s.requireSecret(http.HandlerFunc(s.handlePause)))
	s.mux.Handle("/api/newchat", s.requireSecret(http.HandlerFunc(s.handleNewChat)))
	s.mux.Handle("/api/settings", s.requireSecret(http.HandlerFunc(s.handleSettings)))
	s.mux.Handle("/api/settings/model-catalog", s.requireSecret(http.HandlerFunc(s.handleModelCatalog)))
	s.mux.Handle("/api/settings/budget", s.requireSecret(http.HandlerFunc(s.handleProviderBudget)))
	s.mux.Handle("/api/spend", s.requireSecret(http.HandlerFunc(s.handleSpend)))
	s.mux.Handle("/api/gui-prefs", s.requireSecret(http.HandlerFunc(s.handleGuiPrefs)))
	s.mux.Handle("/api/client-connections", s.requireSecret(http.HandlerFunc(s.handleClientConnections)))
	s.mux.Handle("/api/credentials", s.requireSecret(http.HandlerFunc(s.handleCredentials)))
	s.mux.Handle("/api/credentials/unlock", s.requireSecret(http.HandlerFunc(s.handleCredentialsUnlock)))
	s.mux.Handle("/api/credentials/", s.requireSecret(http.HandlerFunc(s.handleCredentialsItem)))
	s.mux.Handle("/api/approve", s.requireSecret(http.HandlerFunc(s.handleApprove)))
	s.mux.Handle("/api/approvals", s.requireSecret(http.HandlerFunc(s.handleApprovals)))
	s.mux.Handle("/api/transcribe", s.requireSecret(http.HandlerFunc(s.handleTranscribe)))
	s.mux.Handle("/api/speech", s.requireSecret(http.HandlerFunc(s.handleSpeech)))
	s.mux.Handle("/api/screen/targets", s.requireSecret(http.HandlerFunc(s.handleScreenTargets)))
	s.mux.Handle("/api/screen/share", s.requireSecret(http.HandlerFunc(s.handleScreenShare)))
	s.mux.Handle("/api/camera/share", s.requireSecret(http.HandlerFunc(s.handleCameraShare)))
	s.mux.Handle("/api/realtime/session", s.requireSecret(http.HandlerFunc(s.handleRealtimeSession)))
	s.mux.Handle("/api/realtime/sdp", s.requireSecret(http.HandlerFunc(s.handleRealtimeSDP)))
	s.mux.Handle("/api/realtime/ws", s.requireSecret(http.HandlerFunc(s.handleRealtimeWS)))
	s.mux.Handle("/api/realtime/speaker", s.requireSecret(http.HandlerFunc(s.handleRealtimeSpeaker)))
	s.mux.Handle("/api/realtime/end", s.requireSecret(http.HandlerFunc(s.handleRealtimeEnd)))
	s.mux.Handle("/api/realtime/line", s.requireSecret(http.HandlerFunc(s.handleRealtimeLine)))
	s.mux.Handle("/api/realtime/tool", s.requireSecret(http.HandlerFunc(s.handleRealtimeTool)))
	s.mux.Handle("/api/live/delegate", s.requireSecret(http.HandlerFunc(s.handleLiveDelegate)))
	s.mux.Handle("/events", s.requireSecret(http.HandlerFunc(s.handleEvents)))
	s.mux.HandleFunc("/files/", s.handleFileShare)
	return s
}

func writeWebUIPage(w http.ResponseWriter, name string) {
	b, err := webuiFS.ReadFile("webui/" + name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (s *appServer) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.agent != nil && s.agent.Shares != nil && strings.TrimSpace(s.agent.Cfg.PublicURL) == "" {
			if base := publicBaseFromRequest(r); base != "" {
				s.agent.Shares.SetPublicBase(base)
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *appServer) requireAgent(w http.ResponseWriter) bool {
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// threadWakeText marks a queued watch wake so the run and the transcript show
// where the text came from.
func threadWakeText(item AgentQueueItem) string {
	if item.Kind == "watch" || item.Kind == "alarm" {
		return formatWatchWake(item.Text)
	}
	return item.Text
}

func (s *appServer) handleContext(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.handleContextWrite(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	c, b, raw := s.contextForView(s.requestThread(r))
	writeJSON(w, map[string]any{
		"charter":  c,
		"markdown": c.RenderMarkdown(),
		"budget":   b,
		"raw":      raw,
		"scope":    "chat",
	})
}

// handleContextWrite is the user override path: the user sets or resets one
// charter field (goal, findings, constraints, open_questions) over the
// existing context endpoint. User writes are validated, marked explicit with
// "user" priority, and saved atomically like saveCharter. This is the escape
// hatch against charter poisoning: anything a tool wrote stays overridable.
func (s *appServer) handleContextWrite(w http.ResponseWriter, r *http.Request) {
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var p struct {
		Field string          `json:"field"`
		Value json.RawMessage `json:"value"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		http.Error(w, "invalid body: expected {field, value}", http.StatusBadRequest)
		return
	}
	if !isCharterField(p.Field) {
		http.Error(w, fmt.Sprintf("unknown field %q; settable fields: goal, findings, constraints, open_questions", p.Field), http.StatusBadRequest)
		return
	}
	viewID := s.requestThread(r)
	value := bytes.TrimSpace(p.Value)
	reset := len(value) == 0 || string(value) == "null"

	// Resolve the target charter: the live run/agent charter when there is
	// one, else the thread's persisted charter file.
	var c *Charter
	var persist func() error
	if a := s.viewAgent(viewID); a != nil {
		c = a.ensureCharter()
		persist = a.persistCharter
	} else {
		path := threadSessionPath(s.agent.Cfg.WorkspaceID, viewID)
		loaded, err := loadCharter(path)
		if err != nil {
			http.Error(w, "load charter: "+err.Error(), http.StatusInternalServerError)
			return
		}
		c = loaded
		persist = func() error { return saveCharter(path, c) }
	}

	if reset {
		if err := c.resetCharterField(p.Field); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	} else {
		payload := &updateCharterPayload{Present: map[string]bool{p.Field: true}}
		if p.Field == charterFieldGoal {
			e, err := parseCharterEntry(value)
			if err != nil {
				http.Error(w, "goal: "+err.Error(), http.StatusBadRequest)
				return
			}
			payload.Goal = []charterEntry{e}
		} else {
			entries, _, err := parseCharterEntryList(value)
			if err != nil {
				http.Error(w, p.Field+": "+err.Error(), http.StatusBadRequest)
				return
			}
			switch p.Field {
			case charterFieldFindings:
				payload.Findings = entries
			case charterFieldConstraints:
				payload.Constraints = entries
			case charterFieldOpenQuestions:
				payload.OpenQuestions = entries
			}
		}
		if _, err := applyUpdateCharter(c, payload, charterExplicitUser); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := persist(); err != nil {
		http.Error(w, "persist charter: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"charter":  c,
		"markdown": c.RenderMarkdown(),
		"scope":    "chat",
	})
}

// viewAgent is the agent that writes the chat on screen: its run while it
// runs, else the shell agent when that agent owns the chat. A workspace
// server's shell agent is only a runtime template (runs always use a fresh
// newRunAgent), so its startup history must not answer for an idle chat.
func (s *appServer) viewAgent(viewID string) *Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.runs[viewID]; run != nil && run.Agent != nil {
		return run.Agent
	}
	if s.agent != nil && strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" &&
		(viewID == "" || viewID == s.agent.Cfg.ThreadID) {
		return s.agent
	}
	return nil
}

func (a *Agent) keepLastChatRequest() {
	if a == nil || a.Client == nil || len(a.Client.builtChatBody) == 0 {
		return
	}
	a.noteSentChat(a.Cfg.ThreadID, a.Client.builtChatBody)
}

// sentChats keeps the last chat request of a chat, not of one agent. The same
// chat is served by the shell agent and by forked ones, and the context view
// must find the request whichever agent sent it last.
var sentChats = struct {
	mu   sync.Mutex
	body map[string][]byte
}{}

func sentChatKey(workspaceID, threadID string) string {
	return workspaceID + "\x00" + threadID
}

func (a *Agent) noteSentChat(threadID string, body []byte) {
	if a == nil || len(body) == 0 {
		return
	}
	sentChats.mu.Lock()
	defer sentChats.mu.Unlock()
	if sentChats.body == nil {
		sentChats.body = map[string][]byte{}
	}
	sentChats.body[sentChatKey(a.Cfg.WorkspaceID, threadID)] = append([]byte(nil), body...)
}

func (a *Agent) lastChatRequestFor(threadID string) []byte {
	if a == nil {
		return nil
	}
	sentChats.mu.Lock()
	defer sentChats.mu.Unlock()
	return append([]byte(nil), sentChats.body[sentChatKey(a.Cfg.WorkspaceID, threadID)]...)
}

func (a *Agent) rawContextView() map[string]any {
	id := ""
	if a != nil {
		id = a.Cfg.ThreadID
	}
	return a.rawContextFor(id)
}

func (a *Agent) rawContextFor(threadID string) map[string]any {
	type part struct {
		Name      string `json:"name"`
		Text      string `json:"text"`
		Chars     int    `json:"chars"`
		EstTokens int    `json:"est_tokens"`
	}
	var parts []part
	add := func(name, text string) {
		parts = append(parts, part{Name: name, Text: text, Chars: len(text), EstTokens: len(text)/4 + 1})
	}
	measured := 0
	if a != nil && a.Client != nil && a.Client.LastMainUsage.Available {
		measured = int(a.Client.LastMainUsage.InputTokens)
	}
	body := a.lastChatRequestFor(threadID)
	if len(body) == 0 {
		return map[string]any{
			"parts":                 parts,
			"est_tokens":            0,
			"measured_input_tokens": measured,
			"note":                  "No chat request has been sent to the model in this session.",
		}
	}
	var sent struct {
		Instructions string            `json:"instructions"`
		Tools        json.RawMessage   `json:"tools"`
		Input        []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		add("request", string(body))
	} else {
		add("instructions", sent.Instructions)
		if len(sent.Tools) > 0 {
			var pretty bytes.Buffer
			if json.Indent(&pretty, sent.Tools, "", "  ") == nil {
				add("tools", pretty.String())
			} else {
				add("tools", string(sent.Tools))
			}
		}
		for i, item := range sent.Input {
			add(fmt.Sprintf("input %d", i+1), string(item))
		}
	}
	est := 0
	for _, p := range parts {
		est += p.EstTokens
	}
	return map[string]any{
		"parts":                 parts,
		"est_tokens":            est,
		"measured_input_tokens": measured,
		"note":                  "This is the last chat request sent to the model: its instructions, its tool definitions, and its transcript.",
	}
}

func (s *appServer) handleInstanceReset(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil || strings.TrimSpace(s.agent.Cfg.AgentInstanceID) == "" {
		http.Error(w, "not an agent instance", http.StatusBadRequest)
		return
	}
	shell := s.shellThreadID()
	s.mu.Lock()
	var cancel context.CancelFunc
	if run := s.runs[shell]; run != nil {
		run.Stopping = true
		cancel = run.Cancel
	}
	s.mu.Unlock()
	_ = setAgentWakesHeld(s.agent.Cfg.AgentInstanceID, true)
	if cancel != nil {
		cancel()
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		busy := s.shellBusyLocked()
		s.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err := s.agent.resetInstanceContext(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.hub.Broadcast("status", map[string]string{"state": "idle", "thread_id": s.agent.Cfg.ThreadID})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *appServer) handleCompact(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Guidance string `json:"guidance"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	}
	shell := s.shellThreadID()
	s.mu.Lock()
	if s.runs[shell] != nil {
		s.mu.Unlock()
		http.Error(w, "agent busy", http.StatusConflict)
		return
	}
	agent, ownsJournal, err := s.runAgentFor(shell)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.runs[shell] = &Run{Chat: shell, Shell: true, Agent: agent, Cancel: cancel, Started: time.Now()}
	s.mu.Unlock()

	s.hub.Broadcast("status", map[string]string{"state": "compacting", "thread_id": s.agent.Cfg.ThreadID})
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.runs, shell)
			s.mu.Unlock()
			if ownsJournal && agent.Journal != nil {
				_ = agent.Journal.Close()
			}
			s.hub.Broadcast("status", map[string]string{"state": "idle", "thread_id": s.agent.Cfg.ThreadID})
		}()
		if err := agent.compactContext(ctx, "hard", body.Guidance); err != nil && ctx.Err() == nil {
			s.hub.Broadcast("compaction", map[string]any{
				"phase":   "error",
				"message": err.Error(),
				"done":    true,
				"error":   err.Error(),
			})
		}
	}()

	writeJSONStatus(w, http.StatusAccepted, map[string]any{"accepted": true})
}

func (s *appServer) handleArtifacts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, map[string]any{"artifacts": s.agent.ensureArtifacts().List()})
}

func writeOAuthCallbackPage(w http.ResponseWriter, message string, failed bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	title := "Keimling sign-in"
	if failed {
		title = "Keimling sign-in failed"
	}
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>body{font-family:system-ui,sans-serif;margin:3rem auto;max-width:36rem;padding:0 1rem;line-height:1.5}</style>
</head>
<body>
<p>%s</p>
<p id="closing">Closing this window in 5 seconds…</p>
<script>
(function () {
  var left = 5;
  var el = document.getElementById("closing");
  var timer = setInterval(function () {
    left--;
    if (left > 0) {
      el.textContent = "Closing this window in " + left + " seconds…";
      return;
    }
    clearInterval(timer);
    window.close();
    el.textContent = "You can close this window now.";
  }, 1000);
})();
</script>
</body>
</html>`, htmlEscape(title), htmlEscape(message))
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;")
	return r.Replace(s)
}

type agentSettings struct {
	BaseURL                    string          `json:"base_url,omitempty"`
	Model                      string          `json:"model"`
	Mode                       string          `json:"mode"`
	Reasoning                  string          `json:"reasoning"`
	Web                        *bool           `json:"web,omitempty"`
	Autopilot                  *bool           `json:"autopilot,omitempty"`
	AutopilotInstructions      *string         `json:"autopilot_instructions,omitempty"`
	AutopilotInstructionsReset *bool           `json:"autopilot_instructions_reset,omitempty"`
	ApprovalPolicy             *string         `json:"approval_policy,omitempty"`
	ApprovalPolicyReset        *bool           `json:"approval_policy_reset,omitempty"`
	ToolAsk                    map[string]bool `json:"tool_ask,omitempty"`
	ArtifactProxy              *bool           `json:"artifact_proxy,omitempty"`
	TraceEnabled               *bool           `json:"trace_enabled,omitempty"`
	TraceDir                   *string         `json:"trace_dir,omitempty"`
	TraceMatch                 *string         `json:"trace_match,omitempty"`
	TraceKeep                  *int            `json:"trace_keep,omitempty"`
	OutputFilter               *bool           `json:"output_filter,omitempty"`
	SkillsSh                   *bool           `json:"skills_sh,omitempty"`
	Devcontainer               *bool           `json:"devcontainer,omitempty"`
	OverrideAgentMode          *bool           `json:"override_agent_mode,omitempty"`
	MaxSteps                   *int            `json:"max_steps,omitempty"`
	MCPParallel                *int            `json:"mcp_parallel,omitempty"`
	ContextLimit               *int            `json:"context_limit,omitempty"`
	Timezone                   *string         `json:"timezone,omitempty"`
	VoiceModel                 string          `json:"voice_model,omitempty"`
	AuxiliaryModel             *string         `json:"auxiliary_model,omitempty"`
	DecisionModel              *string         `json:"decision_model,omitempty"`
	VoiceProviderID            *string         `json:"voice_provider_id,omitempty"`
	VisionModel                *string         `json:"vision_model,omitempty"`
	VisionProviderID           *string         `json:"vision_provider_id,omitempty"`
	DecisionProviderID         *string         `json:"decision_provider_id,omitempty"`
	ImageInput                 *string         `json:"image_input,omitempty"`
	PictureQuality             *int            `json:"picture_quality,omitempty"`
	ScreenAutoFrame            *bool           `json:"screen_auto_frame,omitempty"`
	ScreenKeepFrames           *bool           `json:"screen_keep_frames,omitempty"`
	RealtimeDebug              *bool           `json:"realtime_debug,omitempty"`
	SafetyPauseSeconds         *int            `json:"safety_pause_seconds,omitempty"`
	SpeechModel                *string         `json:"speech_model,omitempty"`
	SpeechProviderID           *string         `json:"speech_provider_id,omitempty"`
	SpeechVoice                *string         `json:"speech_voice,omitempty"`
	SpeechSpeed                *float64        `json:"speech_speed,omitempty"`
	SpeechRewrite              *bool           `json:"speech_rewrite,omitempty"`
	ImageGenerationModel       *string         `json:"image_generation_model,omitempty"`
	ImageGenerationProviderID  *string         `json:"image_generation_provider_id,omitempty"`
	VideoGenerationModel       *string         `json:"video_generation_model,omitempty"`
	VideoGenerationProviderID  *string         `json:"video_generation_provider_id,omitempty"`
	AudioGenerationModel       *string         `json:"audio_generation_model,omitempty"`
	AudioGenerationProviderID  *string         `json:"audio_generation_provider_id,omitempty"`
	RealtimeModel              string          `json:"realtime_model,omitempty"`
	RealtimeProviderID         *string         `json:"realtime_provider_id,omitempty"`
	RealtimeVoice              string          `json:"realtime_voice,omitempty"`
	IdleSound                  *bool           `json:"idle_sound,omitempty"`
	IdleNotify                 *bool           `json:"idle_notify,omitempty"`
	SearchKind                 *string         `json:"search_kind,omitempty"`
	SearchURL                  *string         `json:"search_url,omitempty"`
	SearchModel                *string         `json:"search_model,omitempty"`
	SearchAPIKey               *string         `json:"search_api_key,omitempty"`
	APIKey                     *string         `json:"api_key,omitempty"`        // write-only
	OpenAIAPIKey               *string         `json:"openai_api_key,omitempty"` // write-only
	APIKeySet                  bool            `json:"api_key_set"`              // GET only
	OpenAIKeySet               bool            `json:"openai_api_key_set"`       // GET only
	ModelProviders             []modelProvider `json:"model_providers,omitempty"`
	ActiveModelProviderID      string          `json:"active_model_provider_id,omitempty"`
}

func approvalPolicyText(a *Agent) string {
	if a == nil || !a.Cfg.ApprovalPolicyReplace || strings.TrimSpace(a.Cfg.ApprovalPolicy) == "" {
		return defaultPolicy
	}
	return a.Cfg.ApprovalPolicy
}

func drainApproval(a *Agent) {
	if a == nil || a.ApprovalCh == nil {
		return
	}
	for {
		select {
		case <-a.ApprovalCh:
		default:
			return
		}
	}
}

func (s *appServer) recordAgentMentions(text string, mentions []resolvedAgentMention, view string) error {
	if s.agent == nil {
		return fmt.Errorf("no agent")
	}
	view = strings.TrimSpace(view)
	if view == "" {
		view = s.shellThreadID()
	}
	ws := s.agent.Cfg.WorkspaceID
	busy := s.threadBusy(view)
	for _, m := range mentions {
		meta, err := readAgentInstanceMeta(m.ID)
		if err != nil {
			return err
		}
		if !agentInstanceAllowsWorkspace(meta, ws) {
			return fmt.Errorf("agent %s is not in this workspace", m.ID)
		}
		name := strings.TrimSpace(meta.Name)
		if name == "" {
			name = m.ID
		}
		item := peerSentItem(name, text)
		raw, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if journal := s.runJournal(view); journal != nil && busy {
			if err := journal.AppendItemFileOnly(raw); err != nil {
				return err
			}
			continue
		}
		if err := appendSessionItem(threadSessionPath(ws, view), item); err != nil {
			return err
		}
	}
	return nil
}

// peerWakeText is the wake text that carries every pending peer message.
func peerWakeText(peers []pendingPeer) string {
	lines := make([]string, 0, len(peers))
	for _, p := range peers {
		lines = append(lines, formatPeerUserText(p.Name, p.Text))
	}
	return strings.Join(lines, "\n")
}

// Run is one live model run in one chat. The chat is the key: a run belongs to
// a journal, never to a client's view. The shell chat is a run like any other.
type Run struct {
	Chat      string
	Workspace string
	Shell     bool
	Agent     *Agent
	Cancel    context.CancelFunc
	Approval  map[string]any
	Started   time.Time
	Stopping  bool
}

// prewarmedThreads remembers which threads this process already warmed.
var prewarmedThreads sync.Map

func withThreadID(id, text string) string {
	var payload map[string]any
	if json.Unmarshal([]byte(text), &payload) != nil {
		return text
	}
	if _, ok := payload["thread_id"]; !ok {
		payload["thread_id"] = id
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return text
	}
	return string(b)
}

const mcpStartupNote = "Starting up: waiting for MCP servers…"

// startupWaiting reports whether the initial MCP connect pass is still running.
func (s *appServer) startupWaiting() bool {
	return s != nil && s.agent != nil && s.agent.MCP != nil && !s.agent.MCP.startupReady()
}

func (s *appServer) startupNoteText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startupNote
}

// setStartupNote updates the startup banner state and tells connected clients
// only when it changes.
func (s *appServer) setStartupNote(note string) {
	note = strings.TrimSpace(note)
	s.mu.Lock()
	if s.startupNote == note {
		s.mu.Unlock()
		return
	}
	s.startupNote = note
	s.mu.Unlock()
	if s.hub != nil {
		s.hub.Broadcast("startup", map[string]any{"active": note != "", "text": note})
	}
}

func (s *appServer) agentWakeLoop() {
	var done <-chan struct{}
	if s.agent != nil && s.agent.SessionCtx != nil {
		done = s.agent.SessionCtx.Done()
	}
	// Wake processing waits for the MCP servers, but the HTTP server and the UI
	// are already up: only this goroutine waits.
	if s.startupWaiting() {
		s.setStartupNote(mcpStartupNote)
		ready := make(chan struct{})
		go func() {
			s.agent.MCP.awaitStartup()
			close(ready)
		}()
		select {
		case <-done:
			return
		case <-ready:
		}
		s.setStartupNote("")
	}
	if s.sessionClosed() {
		return
	}
	s.pumpAgentWakes()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if s.sessionClosed() {
				return
			}
			s.pumpAgentWakes()
		}
	}
}

// sessionClosed reports whether the worker that owns this server has shut down.
// A closed worker has closed its journal; waking it would write nowhere.
func (s *appServer) sessionClosed() bool {
	return s != nil && s.agent != nil && s.agent.SessionCtx != nil && s.agent.SessionCtx.Err() != nil
}

// wakeThreadRetryLimit bounds how often a failed run puts a wake back.
const wakeThreadRetryLimit = 2

var pendingPersistMu sync.Mutex

func persistPending(path string, data []byte, remove bool) {
	if path == "" {
		return
	}
	pendingPersistMu.Lock()
	defer pendingPersistMu.Unlock()
	if remove {
		_ = os.Remove(path)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func persistPendingNow(s *appServer) {
	path, data, remove := s.pendingSnapshotLocked()
	persistPending(path, data, remove)
}

func accessSecretFromRequest(r *http.Request) string {
	if h := r.Header.Get("X-Keimling-Access-Secret"); h != "" {
		return h
	}
	auth := r.Header.Get("Authorization")
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	// The audio element and the call socket cannot set headers. The page URL
	// already carries this secret, and the host accepts it the same way.
	if q := strings.TrimSpace(r.URL.Query().Get("access_secret")); q != "" {
		return q
	}
	return ""
}

func sessionTranscript(history []json.RawMessage, limit int) []string {
	if limit <= 0 {
		limit = 100
	}
	var lines []string
	for _, raw := range history {
		var item struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content any    `json:"content"`
			Name    string `json:"name"`
			Output  string `json:"output"`
		}
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		switch {
		case item.Role == "user":
			if s, ok := item.Content.(string); ok {
				if shown := lineChatText(s); shown != "" {
					lines = append(lines, "› "+shown)
				}
			}
		case item.Type == "message":
			if text := messageText(item.Content); text != "" {
				lines = append(lines, text)
			}
		case item.Type == "function_call":
			lines = append(lines, "⚙ "+item.Name)
		case item.Type == "function_call_output":
			if strings.TrimSpace(item.Output) != "" {
				lines = append(lines, truncate(item.Output, 400))
			}
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

func messageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, part := range v {
			m, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if m["type"] == "output_text" {
				if t, ok := m["text"].(string); ok {
					b.WriteString(t)
				}
			}
		}
		return b.String()
	default:
		return ""
	}
}
