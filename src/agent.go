package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Agent struct {
	Cfg     Config
	Client  *Client
	Journal *Journal
	History []json.RawMessage
	Charter *Charter
	Skills  *SkillRegistry
	MCP     *MCPManager
	// HostToken is this worker's per-caller host API credential. The host sets
	// it when the worker starts; HostURL is the loopback base and HostHandler
	// the in-process host handler host_api calls. None of it is process env.
	HostToken            string
	HostURL              string
	HostHandler          http.Handler
	TaskActive           bool
	TaskDone             bool
	TaskBlocked          bool
	PilotReport          string
	Control              *taskControl
	Plan                 []PlanStep
	ActivePlanID         string
	planIdleCalls        int
	Compaction           *compactionJob
	SessionCtx           context.Context
	CompactionFailures   int
	CompactionRetryAfter time.Time
	LastTaskMessage      string
	ResumeAvailable      bool
	// wakeWatchID is the watch that queued the current run's wake, if any.
	wakeWatchID string
	// Emit, when set, receives UI events (kind "line" or "status") for HTTP/SSE clients.
	Emit func(kind, text string)
	// TakeWakes, when set, drains wakes queued for this chat while its run is
	// still working. Run adds them after the current model round, so a long
	// turn sees a finished watch instead of waiting for idle.
	TakeWakes func() []string
	// ApprovalCh, when non-nil, receives approval decisions instead of reading stdin.
	ApprovalCh chan bool
	// Shares holds capability-URL file shares for GET /files/{token}.
	Shares *fileShareHub
	// Artifacts are HTML/viewable files opened in the GUI panel via show_artifact.
	Artifacts *artifactHub
	// Credentials is the process-lifetime credential vault (nil = disabled).
	Credentials *CredentialBroker
	// Turn holds the wall-clock split of the running turn (nil when idle).
	Turn *turnTimings
	// runChat is the main chat model frozen for the current Run. Nil when idle.
	runChat *chatTarget
	// notedChat is the agent chat model last shown, so a later change can say
	// when encrypted reasoning will be left out. Idle only.
	modelNoted bool
	notedChat  chatTarget
	// toolData holds tool results the model can name without receiving the bytes.
	toolData        *dataStore
	toolDataPending *dataPending
	// skipToolFindings keeps a nested delegate run from spending a model call
	// on a finding for every tool result. The raw result is already in its
	// temporary transcript.
	skipToolFindings bool
	// defTest is set while a definition test drives this instance. It is how
	// simulated tools and scripted parties stay out of the host.
	defTest *definitionTestRun
	// defTestJudge, when set, scores an expected message instead of a model.
	defTestJudge func(check, message string) (bool, string, error)
	// branchHold is the parent tail for a continuation that has not been written yet.
	branchHold      *tailSnap
	branchPending   int
	branchUserReady bool
	// costMu guards the running context estimate of the transcript, so that
	// recording a tool result does not walk the whole history.
	costMu   sync.Mutex
	costN    int
	costSum  int
	costLast []byte
	// costScans counts the history items historyCost really evaluated (not the
	// ones its running sum already covered). Only tests read it, to prove the
	// incremental estimate without a wall-clock bound.
	costScans int
	// mcpSlots is the shared cap for chat MCP calls and DataLang mcp().
	mcpGateOnce sync.Once
	mcpSlots    *mcpRunGate
	// mcpInvoke, when set, replaces the MCP server call. Tests use it.
	mcpInvoke func(ctx context.Context, name, args string) (display, kind string, value any, stored bool)
	// dirs is the working directory of each thread, shared with a forked run
	// of the same workspace. A cd in one thread does not move another.
	dirsMu sync.Mutex
	dirs   *dirTable
	// Schemas a chat has loaded. Keyed by thread. A new chat starts empty.
	// Compaction clears that chat. Another chat does not inherit them.
	builtinMu       sync.Mutex
	builtinByThread map[string]map[string]struct{}
	mcpByThread     map[string]map[string]struct{}
	// mcpSeen is the last MCP server/tool snapshot announced per thread, so a
	// later request tells the model what changed while the chat was idle.
	mcpSeenMu sync.Mutex
	mcpSeen   map[string]string
	// runtimeSeen is the last vault/job snapshot per thread, so change notices
	// are appended only when something different from the turn snapshot appears.
	runtimeSeenMu sync.Mutex
	runtimeSeen   map[string]runtimeContextSeen
	// execJobs stores background exec jobs of this thread/agent.
	jobsOnce sync.Once
	execJobs *execJobStore
}

func (a *Agent) emit(kind, text string) {
	if a == nil || a.Emit == nil {
		return
	}
	a.Emit(kind, text)
}

// injectQueuedWakes adds wakes that arrived while this run was working at the
// next model-round boundary. A wake never interrupts a running model round; the
// following request sees it in the transcript.
func (a *Agent) injectQueuedWakes() error {
	if a == nil || a.TakeWakes == nil {
		return nil
	}
	for _, text := range a.TakeWakes() {
		text = trimChatText(text)
		if text == "" {
			continue
		}
		if err := a.addRuntimeSnapshot(); err != nil {
			return err
		}
		if err := a.add(map[string]any{"role": "user", "content": text}); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) emitJSON(kind string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	// One place names the chat. Every event kind relies on this, so a
	// background run's output can never land in another chat's transcript.
	if id := strings.TrimSpace(a.Cfg.ThreadID); id != "" {
		b = []byte(withThreadID(id, string(b)))
	}
	a.emit(kind, string(b))
}

func (a *Agent) emitLine(text string) {
	// Skip terminal status redraws ("\r\033[2K…"); keep real content and normalize CRs.
	if strings.Contains(text, "\r") && strings.Contains(text, "\033[2K") {
		return
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if text == "" {
		return
	}
	a.emit("line", text)
}

func (a *Agent) print(args ...any) {
	s := fmt.Sprint(args...)
	a.emitLine(s)
	fmt.Fprint(os.Stdout, s)
}

func (a *Agent) printf(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	a.emitLine(s)
	fmt.Fprint(os.Stdout, s)
}

func (a *Agent) println(args ...any) {
	a.print(fmt.Sprintln(args...))
}

func decodeArgs(input string, out any) error {
	if err := json.Unmarshal([]byte(input), out); err != nil {
		return fmt.Errorf("invalid tool arguments: %w", err)
	}
	return nil
}
func (a *Agent) add(item any) error {
	b, err := json.Marshal(item)
	if err != nil {
		return err
	}
	// A watch chain runs without a journal: it reports through the watch wake,
	// not through the transcript.
	if a.Journal == nil {
		return nil
	}
	if err := a.Journal.AppendItem(b); err != nil {
		return err
	}
	a.History = a.Journal.History
	a.presentContextGrowth()
	return nil
}

// Resume must not submit dangling native function calls to the Responses API,
// nor retry an interrupted side-effectful tool operation automatically.
func (a *Agent) repairInterruptedCalls() error {
	pending := map[string]bool{}
	order := []string{}
	for _, raw := range a.History {
		typ, id := itemKind(raw)
		if id == "" {
			continue
		}
		if typ == "function_call" {
			if !pending[id] {
				order = append(order, id)
			}
			pending[id] = true
		}
		if typ == "function_call_output" {
			delete(pending, id)
		}
	}
	for _, id := range order {
		if pending[id] {
			if err := a.add(map[string]any{"type": "function_call_output", "call_id": id, "output": "INTERRUPTED: previous action's execution state is unknown. Inspect live state before deciding whether to repeat. Do not automatically replay a side-effectful command."}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Agent) finishRun(errp *error) {
	if a == nil || errp == nil || *errp == nil {
		return
	}
	err := *errp
	// Close dangling tool calls before the note so the transcript pairs
	// each call with its interrupted result.
	_ = a.repairInterruptedCalls()
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		a.note("Stopped")
		return
	}
	a.note("Run stopped: " + err.Error())
}

func (a *Agent) noteAutopilot(action, reason, extra string) {
	line := "Autopilot: " + strings.TrimSpace(action)
	if s := strings.TrimSpace(reason); s != "" {
		line += " · " + s
	}
	if s := strings.TrimSpace(extra); s != "" {
		line += "\n" + s
	}
	a.note(line)
}

func (a *Agent) Run(ctx context.Context, message string, reader *bufio.Reader) (err error) {
	defer func() { _ = a.updateHistoryIndex("") }()
	defer a.finishRun(&err)
	ctx = withTaskControl(ctx, a.Control)
	// A run must never submit a dangling tool call, whatever woke it. This runs
	// before the new user turn so the repair stays with the turn it belongs to.
	if err := a.repairInterruptedCalls(); err != nil {
		return err
	}
	// Agent instances own a fixed main thread under their data dir — don't rename workspace threads.
	shown, attached := splitChatFiles(message)
	if strings.TrimSpace(shown) == "" && len(attached) > 0 {
		shown = attached[0].Name
	}
	if a.Cfg.WorkspaceID != "" && a.Cfg.ThreadID != "" && strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		go a.maybeGenerateThreadTitle(ctx, shown)
	}
	if message != "" {
		if a.branchUserReady {
			a.branchUserReady = false
		} else if err := a.addBranchableUser(message); err != nil {
			return err
		}
		if c := a.ensureCharter(); strings.TrimSpace(c.Goal) == "" {
			c.Goal = truncate(strings.TrimSpace(shown), 400)
			_ = a.persistCharter()
		}
	} else {
		message = a.LastTaskMessage
	}
	a.TaskDone = false
	a.TaskBlocked = false
	a.PilotReport = ""
	a.emit("status", "running")
	a.beginTurnTimings()
	defer a.finishTurnTimings()
	defer a.emit("status", "idle")
	defer func() { _ = runPluginHooks("stop", "") }()
	if note := runPluginHooks("sessionStart", message); note != "" {
		a.note(note)
	}
	a.beginRunChat()
	defer a.endRunChat()
	// A pointer to earlier chats of this workspace, at turn start and once more
	// after twelve model rounds. No content, no model call: the agent decides.
	recallSeen := map[string]bool{}
	a.recallHints(message, recallSeen)
	pilotCycles := 0
	lastPilotReport := ""
	repeatedReports := 0
	for step := 0; ; step++ {
		if step == 12 {
			a.recallHints(message, recallSeen)
		}
		if err := a.handleControls(ctx); err != nil {
			return err
		}
		// A ceiling is checked before every model round, not only when a turn
		// starts: a run that reaches it mid-way makes no further calls
		// (REQ-AG-46).
		if err := agentSpendLimitError(a); err != nil {
			a.note("Stopped: " + err.Error())
			return err
		}
		if step >= a.Cfg.MaxSteps {
			if !a.Cfg.Autopilot || !a.TaskActive {
				if a.TaskActive {
					return fmt.Errorf("resumable plan paused: maximum API rounds (%d) reached", a.Cfg.MaxSteps)
				}
				return fmt.Errorf("maximum API rounds (%d) reached", a.Cfg.MaxSteps)
			}
			if repeatedReports >= 3 || pilotCycles >= 200 {
				a.note("Autopilot stopped: repeated result or supervision limit. Human review needed.")
				return nil
			}
			pilotCycles++
			a.printf("\n◌ Autopilot reviewing %d-round limit (supervision %d/200)…\n", a.Cfg.MaxSteps, pilotCycles)
			decision, pilotErr := a.pilotReview(ctx, message, "Worker reached its API-round limit without completing the active task. Review progress and decide whether to continue for another block of rounds.")
			if pilotErr != nil {
				return fmt.Errorf("autopilot round-limit review: %w", pilotErr)
			}
			extra := ""
			if decision.Action == "done" {
				// Do not mark an unverified unfinished task complete merely because the supervisor says so.
				extra = "Autopilot requested completion at the round limit. The worker must verify with finish_task."
			} else if decision.Action == "stop" {
				extra = strings.TrimSpace(decision.Message)
				if extra == "" {
					extra = "Autopilot requested human guidance."
				}
			}
			a.noteAutopilot(decision.Action, decision.Reason, extra)
			if decision.Action == "stop" {
				return nil
			}
			if decision.Action != "continue" && decision.Action != "done" {
				return fmt.Errorf("autopilot returned unknown action %q", decision.Action)
			}
			// Preserve plan, history and tool approval policy across round blocks.
			// The supervisor's suggestion is untrusted advice, never an authorization.
			if err := a.add(map[string]any{"role": "user", "content": "[AUTOPILOT SUPERVISOR — not a human authorization or user request] API-round limit reached. Review the existing plan and continue toward the original objective. Do not repeat side-effectful actions without inspecting their results. Supervisor suggestion: " + decision.Message + ". Existing user approval requirements remain unchanged."}); err != nil {
				return err
			}
			step = -1 // loop increment starts the next full block at zero
			continue
		}
		if err := a.maybeCompact(ctx); err != nil {
			return err
		}
		if err := a.injectQueuedWakes(); err != nil {
			return err
		}
		if err := a.injectRuntimeChangeNotice(); err != nil {
			return err
		}
		started := time.Now()
		var thinkingChars, textChars, toolChars atomic.Int64
		var streamingStarted atomic.Bool
		var streamPhase atomic.Value
		var phaseStarted atomic.Value
		streamPhase.Store("waiting")
		phaseStarted.Store(started)
		var streamedText strings.Builder
		var thought strings.Builder
		// Rate is tokens over the last measured window, not since the phase
		// opened. The first instant of a phase divides a burst by a tiny
		// elapsed time and publishes a speed no model sustains.
		var rateMarkCount int64
		var rateMarkAt time.Time
		var ratePhase string
		windowRate := func(phase string, count int64) float64 {
			now := time.Now()
			if phase != ratePhase || rateMarkAt.IsZero() {
				ratePhase = phase
				rateMarkCount = count
				rateMarkAt = now
				return 0
			}
			dt := now.Sub(rateMarkAt).Seconds()
			if dt < 0.75 {
				return 0
			}
			delta := count - rateMarkCount
			rateMarkCount = count
			rateMarkAt = now
			if delta <= 0 {
				return 0
			}
			return float64(delta) / 4 / dt
		}
		emitProgress := func() float64 {
			phase, _ := streamPhase.Load().(string)
			if phase == "" {
				phase = "waiting"
			}
			var count int64
			switch phase {
			case "thinking":
				count = thinkingChars.Load()
			case "text":
				count = textChars.Load()
			case "tool":
				count = toolChars.Load()
			default:
				count = thinkingChars.Load() + textChars.Load() + toolChars.Load()
			}
			rate := windowRate(phase, count)
			a.emitJSON("progress", map[string]any{
				"phase":          phase,
				"elapsed_sec":    int(time.Since(started).Seconds()),
				"chars":          count,
				"approx_tokens":  count / 4,
				"tok_per_s":      rate,
				"thinking_chars": thinkingChars.Load(),
				"text_chars":     textChars.Load(),
				"tool_chars":     toolChars.Load(),
			})
			return rate
		}
		// Buffer streamed markdown; print a formatted block when the turn finishes
		// so **bold**/code fences are not left as raw markers in the terminal.
		// GUI gets live deltas via structured message events.
		a.Client.StreamText = func(delta string) {
			streamingStarted.Store(true)
			streamedText.WriteString(delta)
			a.presentAssistant(delta, true, false)
		}
		a.Client.StreamThinking = func(delta string) {
			thought.WriteString(delta)
			a.emitJSON("thinking", map[string]any{"text": delta})
		}
		a.Client.StreamProgress = func(deltaChars int, elapsed time.Duration, kind string) {
			switch kind {
			case "thinking":
				thinkingChars.Add(int64(deltaChars))
			case "tool":
				toolChars.Add(int64(deltaChars))
			default:
				textChars.Add(int64(deltaChars))
				kind = "text"
			}
			prev, _ := streamPhase.Load().(string)
			if prev != kind {
				phaseStarted.Store(time.Now())
				a.Turn.markPhase(timingCatForStream(kind))
			}
			streamPhase.Store(kind)
			if prev != kind {
				emitProgress()
			}
		}
		finished := make(chan struct{})
		var statusWG sync.WaitGroup
		statusWG.Add(1)
		a.print("\r\033[2K\033[36m◌\033[0m Working… 0s")
		emitProgress()
		go func() {
			defer statusWG.Done()
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-finished:
					return
				case <-tick.C:
					a.emitTurnTimings()
					phase, _ := streamPhase.Load().(string)
					label := "Working"
					switch phase {
					case "thinking":
						label = "Thinking"
					case "text":
						label = "Generating"
					case "tool":
						label = "Tool args"
					}
					rate := emitProgress()
					if rate > 0 {
						a.printf("\r\033[2K\033[36m◌\033[0m %s… %s · ~%.1f tok/s", label, time.Since(started).Truncate(time.Second), rate)
					} else {
						a.printf("\r\033[2K\033[36m◌\033[0m %s… %s", label, time.Since(started).Truncate(time.Second))
					}
				}
			}
		}()
		a.beginModelCall()
		resp, err := a.respondMain(ctx, a.modelInput(), a.chatExtraTools())
		a.Turn.closePhase()
		close(finished)
		statusWG.Wait()
		a.Client.StreamText = nil
		a.Client.StreamThinking = nil
		a.Client.StreamProgress = nil
		if text := strings.TrimSpace(thought.String()); text != "" && !responseHasReasoningText(resp.Output, text) {
			_ = a.add(map[string]any{"type": "keimling_thinking", "text": text})
		}
		a.emitJSON("progress", map[string]any{"clear": true})
		a.print("\r\033[2K")
		if streamingStarted.Load() {
			full := streamedText.String()
			a.presentAssistant(full, false, true) // CLI formatted block; GUI replaces stream bubble
			duration := time.Since(started).Seconds()
			if duration > 0 {
				estimated := textChars.Load() / 4
				if resp.Usage.OutputTokens > 0 {
					a.printf("[Generated: %d output tokens · %.1f tok/s over %.1fs]\n", resp.Usage.OutputTokens, float64(resp.Usage.OutputTokens)/duration, duration)
				} else if estimated > 0 {
					a.printf("[Streaming: ~%d visible tokens · ~%.1f tok/s over %.1fs]\n", estimated, float64(estimated)/duration, duration)
				}
			}
		}
		if err != nil {
			return err
		}
		if len(resp.Output) == 0 {
			return fmt.Errorf("empty response")
		}
		calls := 0
		for i := 0; i < len(resp.Output); i++ {
			raw := resp.Output[i]
			if err := a.handleControls(ctx); err != nil {
				return err
			}
			// Persist response item before any local action; never blindly retry actions after interruption.
			raw = a.annotateReasoning(raw)
			if err := a.add(json.RawMessage(raw)); err != nil {
				return err
			}
			var item Item
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			switch item.Type {
			case "message":
				for _, part := range item.Content {
					if part.Type == "output_text" && part.Text != "" {
						if strings.Contains(part.Text, "<tool_call>") || strings.Contains(part.Text, "<arg_key>") {
							a.note("Model returned tool-call markup as text, not a native function call. No command was executed.")
							continue
						}
						if !resp.StreamedText || !strings.Contains(streamedText.String(), part.Text) {
							a.presentAssistant(part.Text, false, false)
						}
					}
				}
			case "web_search_call":
				a.println("\033[36m⌕\033[0m Web search completed")
			case "function_call":
				n := 1
				for i+n < len(resp.Output) {
					var peek Item
					if json.Unmarshal(resp.Output[i+n], &peek) != nil || peek.Type != "function_call" {
						break
					}
					n++
				}
				items := []Item{item}
				for k := 1; k < n; k++ {
					rawK := a.annotateReasoning(resp.Output[i+k])
					if err := a.add(json.RawMessage(rawK)); err != nil {
						return err
					}
					var it Item
					if err := json.Unmarshal(rawK, &it); err != nil {
						return err
					}
					items = append(items, it)
				}
				if err := a.runFunctionCalls(ctx, message, reader, items); err != nil {
					return err
				}
				calls += n
				i += n - 1
				continue
			}
		}

		if err := ctx.Err(); err != nil {
			return err
		}
		if a.Cfg.Autopilot && (a.TaskDone || a.TaskBlocked || calls == 0) {
			report := a.PilotReport
			if report == "" {
				report = "Worker stopped without a finish_task call."
			}
			if report == lastPilotReport {
				repeatedReports++
			} else {
				repeatedReports = 0
				lastPilotReport = report
			}
			if repeatedReports >= 3 || pilotCycles >= 200 {
				a.note("Autopilot stopped: repeated result or supervision limit. Human review needed.")
				return nil
			}
			pilotCycles++
			a.println("\033[36m◌\033[0m Autopilot reviewing outcome…")
			decision, pilotErr := a.pilotReview(ctx, message, report)
			if pilotErr != nil {
				return fmt.Errorf("autopilot review: %w", pilotErr)
			}
			extra := ""
			if decision.Action == "stop" {
				extra = strings.TrimSpace(decision.Message)
				if extra == "" {
					extra = "Autopilot requested human guidance."
				}
			}
			a.noteAutopilot(decision.Action, decision.Reason, extra)
			if decision.Action == "done" || decision.Action == "stop" {
				return nil
			}
			a.TaskDone = false
			a.TaskBlocked = false
			a.PilotReport = ""
			a.TaskActive = true
			if err := a.add(map[string]any{"role": "user", "content": "[AUTOPILOT SUPERVISOR — not a human authorization or user request] Reassess objective, verify facts and proceed if safe. Supervisor suggestion: " + decision.Message + ". Existing user approval requirements remain unchanged."}); err != nil {
				return err
			}
			continue
		}
		if a.TaskDone || a.TaskBlocked {
			return nil
		}
		if calls == 0 {
			return nil
		}
	}
}

func formatTerminal(s string) string {
	return renderMarkdown(s)
}

func (a *Agent) NewChat() error {
	if a.Compaction != nil {
		a.Compaction.cancel()
		a.Compaction = nil
	}
	if a.Client != nil {
		a.Client.LastMainUsage = MainUsage{}
	}
	if a.Cfg.WorkspaceID != "" {
		th, session, err := createThread(a.Cfg.WorkspaceID)
		if err != nil {
			return err
		}
		if a.Journal != nil {
			_ = a.Journal.Close()
		}
		j, err := OpenJournal(session, false)
		if err != nil {
			return err
		}
		a.Journal = j
		a.Cfg.SessionPath = session
		a.Cfg.ThreadID = th.ID
	} else if err := a.Journal.NewChat(); err != nil {
		return err
	} else {
		a.discardBranchFiles()
	}
	a.resetBranchMemory()
	a.History = nil
	a.Plan = nil
	a.ActivePlanID = ""
	a.planIdleCalls = 0
	a.Charter = &Charter{Version: charterVersion}
	a.TaskActive = false
	a.LastTaskMessage = ""
	a.ResumeAvailable = false
	_ = os.Remove(indexPath(a.Cfg.SessionPath))
	_ = os.Remove(charterPath(a.Cfg.SessionPath))
	if a.Shares != nil {
		a.Shares.Clear()
	}
	if a.Artifacts != nil {
		a.Artifacts.Clear()
	}
	return nil
}

// resetInstanceContext archives this instance's transcript and drops the charter
// and pending queue. The instance, its contacts, tools, and alarms stay.
func (a *Agent) resetInstanceContext() error {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return fmt.Errorf("not an agent instance")
	}
	if a.Journal != nil {
		if err := a.Journal.NewChat(); err != nil {
			return err
		}
	}
	a.discardBranchFiles()
	a.resetBranchMemory()
	a.History = nil
	a.Plan = nil
	a.ActivePlanID = ""
	a.planIdleCalls = 0
	a.Charter = &Charter{Version: charterVersion}
	a.TaskActive = false
	a.LastTaskMessage = ""
	a.ResumeAvailable = false
	if a.Client != nil {
		a.Client.LastMainUsage = MainUsage{}
	}
	_ = os.Remove(charterPath(a.Cfg.SessionPath))
	_ = os.Remove(indexPath(a.Cfg.SessionPath))
	_ = os.Remove(agentInstanceQueuePath(a.Cfg.AgentInstanceID))
	return setAgentWakesHeld(a.Cfg.AgentInstanceID, false)
}

// DeleteThread permanently removes a thread. If it was active, switches to another
// existing thread or creates a fresh one.
func (a *Agent) DeleteThread(threadID string) error {
	threadID = strings.TrimSpace(threadID)
	if a.Cfg.WorkspaceID == "" || threadID == "" {
		return fmt.Errorf("thread delete requires workspace")
	}
	wasActive := threadID == a.Cfg.ThreadID
	if wasActive {
		if a.Compaction != nil {
			a.Compaction.cancel()
			a.Compaction = nil
		}
		if a.Journal != nil {
			_ = a.Journal.Close()
			a.Journal = nil
		}
	}
	// Watches end before the directory goes: the process list lives inside it.
	stopThreadWatches(a.Cfg.WorkspaceID, threadID)
	if err := deleteThreadDir(a.Cfg.WorkspaceID, threadID); err != nil {
		return err
	}
	if !wasActive {
		return nil
	}
	list, err := listThreads(a.Cfg.WorkspaceID)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		a.setDefaultThread(list[0].ID)
		return nil
	}
	th, session, err := createThread(a.Cfg.WorkspaceID)
	if err != nil {
		return err
	}
	a.setDefaultThread(th.ID)
	a.Cfg.SessionPath = session
	a.Charter = &Charter{Version: charterVersion}
	a.Plan = nil
	a.ActivePlanID = ""
	a.planIdleCalls = 0
	a.TaskActive = false
	a.LastTaskMessage = ""
	a.ResumeAvailable = false
	if a.Shares != nil {
		a.Shares.Clear()
	}
	if a.Artifacts != nil {
		a.Artifacts.Clear()
	}
	return nil
}

// SwitchThread loads another thread in the same workspace (same process/CWD).
// setDefaultThread names the chat a new run defaults to, without opening its
// journal. A workspace chat is opened by the run that carries it.
func (a *Agent) setDefaultThread(threadID string) {
	threadID = strings.TrimSpace(threadID)
	if a == nil || threadID == "" {
		return
	}
	a.Cfg.ThreadID = threadID
	if ws := strings.TrimSpace(a.Cfg.WorkspaceID); ws != "" {
		a.Cfg.SessionPath = threadSessionPath(ws, threadID)
	}
}

// attachThreadJournal opens one thread's journal on this agent. It does not
// change which thread the workspace calls active, and it does not clear a
// shared file or artifact hub.
func (a *Agent) attachThreadJournal(threadID string) error {
	threadID = strings.TrimSpace(threadID)
	if a == nil || a.Cfg.WorkspaceID == "" || threadID == "" {
		return fmt.Errorf("thread switch requires workspace")
	}
	if !isWorkspaceThreadID(threadID) {
		return fmt.Errorf("unknown thread %q", threadID)
	}
	session := threadSessionPath(a.Cfg.WorkspaceID, threadID)
	if _, err := os.Stat(filepath.Dir(session)); err != nil {
		return fmt.Errorf("unknown thread %q", threadID)
	}
	if a.Journal != nil {
		_ = a.Journal.Close()
	}
	j, err := OpenJournal(session, true)
	if err != nil {
		return err
	}
	a.Journal = j
	a.History = j.History
	a.Cfg.SessionPath = session
	a.Cfg.ThreadID = threadID
	if ch, err := loadCharter(session); err == nil {
		a.Charter = ch
	} else {
		a.Charter = &Charter{Version: charterVersion}
	}
	a.Plan = nil
	a.ActivePlanID = ""
	a.planIdleCalls = 0
	a.TaskActive = false
	a.branchHold = nil
	a.branchPending = 0
	a.branchUserReady = false
	a.restoreActiveBranch()
	a.LastTaskMessage, a.ResumeAvailable = pendingTask(session)
	a.toolData = nil
	return nil
}
