package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// mcpParallelLimit is how many MCP calls may talk to servers at once.
// Zero and negative values use the starting cap of 10.
func mcpParallelLimit(n int) int {
	if n < 1 {
		return 10
	}
	return n
}

// mcpRunGate is the one scheduler for chat MCP calls and DataLang mcp().
// A slot is a call that is talking to a server. Waiting does not take a slot.
// A stdio server keeps its key before it takes a slot, so a queued call to a
// busy stdio server does not fill the cap.
type mcpRunGate struct {
	mu       sync.Mutex
	cond     *sync.Cond
	inflight int
	stdio    map[string]bool
	limit    func() int
}

func newMCPRunGate(limit func() int) *mcpRunGate {
	g := &mcpRunGate{stdio: map[string]bool{}, limit: limit}
	g.cond = sync.NewCond(&g.mu)
	return g
}

func (a *Agent) mcpGate() *mcpRunGate {
	a.mcpGateOnce.Do(func() {
		a.mcpSlots = newMCPRunGate(func() int { return mcpParallelLimit(a.Cfg.MCPParallel) })
	})
	return a.mcpSlots
}

func (g *mcpRunGate) acquire(ctx context.Context, server string, stdio bool) error {
	if g == nil {
		return nil
	}
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.cond.Broadcast()
			g.mu.Unlock()
		case <-stopped:
		}
	}()
	g.mu.Lock()
	defer g.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		limit := 10
		if g.limit != nil {
			limit = mcpParallelLimit(g.limit())
		}
		busy := stdio && server != "" && g.stdio[server]
		if g.inflight < limit && !busy {
			g.inflight++
			if stdio && server != "" {
				g.stdio[server] = true
			}
			return nil
		}
		g.cond.Wait()
	}
}

func (g *mcpRunGate) release(server string, stdio bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.inflight > 0 {
		g.inflight--
	}
	if stdio && server != "" {
		delete(g.stdio, server)
	}
	g.cond.Broadcast()
	g.mu.Unlock()
}

type mcpDone struct {
	display string
	kind    string
	value   any
	stored  bool
}

// callMCPTool takes a slot, calls the server, and redacts a credential.
// It does not record history. The caller does that on one goroutine.
func (a *Agent) callMCPTool(ctx context.Context, name, args string) mcpDone {
	secret := ""
	if a.Credentials != nil {
		var declared map[string]bool
		if a.MCP != nil {
			declared = a.MCP.DeclaredParams(name)
		}
		prepared, sec, err := a.Credentials.prepareToolArgs(name, args, declared)
		if err != nil {
			return mcpDone{display: "credential error: " + err.Error()}
		}
		args = prepared
		secret = sec
	}
	server, transport := "", ""
	if a.MCP != nil {
		if s, t, ok := a.MCP.callRoute(name); ok {
			server, transport = s, t
		}
	}
	if server == "" {
		if s, _, ok := parseMCPToolName(name); ok {
			server = s
		}
	}
	stdio := transport == "stdio"
	if err := a.mcpGate().acquire(ctx, server, stdio); err != nil {
		return mcpDone{display: "INTERRUPTED: " + err.Error()}
	}
	defer a.mcpGate().release(server, stdio)
	var done mcpDone
	if a.mcpInvoke != nil {
		done.display, done.kind, done.value, done.stored = a.mcpInvoke(ctx, name, args)
	} else {
		done.display, done.kind, done.value, done.stored = a.ensureMCP().callStored(ctx, name, args)
	}
	done.display = redactSecret(done.display, secret)
	if done.stored && secret != "" {
		if b, err := json.Marshal(done.value); err == nil {
			var redacted any
			if json.Unmarshal([]byte(redactSecret(string(b), secret)), &redacted) == nil {
				done.value = redacted
			}
		}
	}
	return done
}

func (m *MCPManager) callRoute(exposed string) (server, transport string, ok bool) {
	if m == nil {
		return "", "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	route, found := m.routes[exposed]
	if !found {
		return "", "", false
	}
	sess := m.sessions[route.Server]
	if sess == nil {
		return route.Server, "", true
	}
	return route.Server, sess.cfg.transportKind(), true
}

// runMCPWave approves each MCP call, then runs the allowed ones through the
// shared scheduler. Results are recorded after the wave, in call order, so the
// next model step sees every result. Stop cancels a call that is waiting or running.
func (a *Agent) runMCPWave(ctx context.Context, reader *bufio.Reader, items []Item) error {
	admits, err := a.beginToolCalls(ctx, reader, items)
	if err != nil {
		return err
	}
	type held struct {
		pre  string
		done mcpDone
	}
	rows := make([]held, len(items))
	var wg sync.WaitGroup
	mcpStart := time.Now()
	for i, item := range items {
		if admits[i].Finished || !admits[i].Allowed {
			continue
		}
		rows[i].pre = runPluginHooks("preToolUse", item.Name+"\n"+item.Arguments)
		wg.Add(1)
		go func(i int, item Item) {
			defer wg.Done()
			rows[i].done = a.callMCPTool(ctx, item.Name, item.Arguments)
		}(i, item)
	}
	wg.Wait()
	a.addTurn(timeToolRun, mcpStart)
	final := make([]string, len(items))
	for i, item := range items {
		if admits[i].Finished {
			continue
		}
		result := "DENIED by user"
		if admits[i].Deny {
			result = autoDeniedResult(admits[i].Reason)
		}
		if admits[i].Allowed {
			done := rows[i].done
			result = done.display
			post := runPluginHooks("postToolUse", item.Name+"\n"+result)
			if extra := strings.TrimSpace(rows[i].pre + "\n" + post); extra != "" {
				result = strings.TrimSpace(result + "\n" + extra)
			}
		}
		final[i] = result
	}
	findings := make([]*toolFinding, len(items))
	var postWG sync.WaitGroup
	for i, item := range items {
		if admits[i].Finished || !admits[i].Allowed || a.skipToolFindings {
			continue
		}
		postWG.Add(1)
		go func(i int, item Item) {
			defer postWG.Done()
			findings[i] = a.askToolFinding(ctx, item.Name, item.Arguments, final[i])
		}(i, item)
	}
	postWG.Wait()
	for i, item := range items {
		if admits[i].Finished {
			continue
		}
		if admits[i].Allowed {
			done := rows[i].done
			if done.stored {
				a.toolDataPending = &dataPending{kind: done.kind, value: done.value}
			} else {
				a.toolDataPending = nil
			}
			a.println("\033[35m⬡ MCP\033[0m " + truncate(final[i], 240))
		}
		if err := a.recordToolResultWithFinding(ctx, item, final[i], "", admits[i].Allowed, findings[i]); err != nil {
			return err
		}
	}
	return nil
}

// dataToolUse is one tool call written inside a DataLang program. The argument
// is the exact JSON handed to the normal tool gate.
type dataToolUse struct {
	Name string
	Args string
}

// allowMCPProgram is the MCP-only form of allowDataProgram.
func (a *Agent) allowMCPProgram(ctx context.Context, reader *bufio.Reader, names []string) (bool, string, error) {
	uses := make([]dataToolUse, 0, len(names))
	for _, name := range names {
		uses = append(uses, dataToolUse{Name: name, Args: "{}"})
	}
	return a.allowDataProgram(ctx, reader, uses)
}

// allowDataProgram gates every tool that a DataLang program will call before
// the program starts. A plain transform has no uses and needs no approval.
// The second result is set when the auto gate itself refused, so the caller can
// name the reason instead of reporting a human denial.
func (a *Agent) allowDataProgram(ctx context.Context, reader *bufio.Reader, uses []dataToolUse) (bool, string, error) {
	if len(uses) == 0 {
		return true, "", nil
	}
	agentRun := strings.TrimSpace(a.Cfg.AgentInstanceID) != ""
	ask := false
	review := false
	var listed []string
	for _, use := range uses {
		whitelisted := false
		if isMCPTool(use.Name) {
			whitelisted = mcpToolAlwaysAllowed(a.Cfg.ConfigPath, use.Name)
		}
		g := gateToolIn(agentRun, a.Cfg.Mode, use.Name, use.Args, whitelisted, a.Cfg.ToolAsk, a.Cfg.WorkspaceRoot, a.threadDir())
		if g.Deny {
			why := g.Reason
			if why == "" {
				why = "auto mode refused this call"
			}
			a.println("Approval refused:", truncate(why, 240))
			return false, why, nil
		}
		if g.Allow && !g.Ask && !g.Review {
			continue
		}
		listed = append(listed, use.Name+": "+truncate(use.Args, 120))
		if g.Ask {
			ask = true
		}
		if g.Review {
			review = true
		}
	}
	if len(listed) == 0 {
		return true, "", nil
	}
	reason := "DataLang program calls " + strings.Join(listed, ", ")
	if review && !ask && a.Client != nil {
		cwd, _ := os.Getwd()
		raw, _ := json.Marshal(map[string]any{"tools": listed})
		purpose := ""
		trigger := ""
		if agentRun {
			purpose = a.reviewPurpose()
			trigger = a.reviewTrigger("data_processing", string(raw))
		}
		a.presentToolReview("data_processing", string(raw))
		verdict, e := a.approvalReview(ctx, "data_processing", string(raw), cwd, purpose, trigger, nil)
		g := settleReview(agentRun, a.canAskHuman(ctx, reader), verdict.Decision, verdict.Reason, e)
		if g.Allow {
			return true, "", nil
		}
		if g.Deny {
			why := g.Reason
			if why == "" {
				why = "auto mode refused this call"
			}
			a.println("Approval refused:", truncate(why, 240))
			return false, why, nil
		}
		if g.Reason != "" {
			reason = g.Reason
		}
	}
	a.println("Approval required:", truncate(reason, 240))
	ok, err := a.waitApproval(ctx, reader, "data_processing", reason, reason, "")
	if err != nil {
		return false, "", err
	}
	if !ok {
		return false, "", nil
	}
	return true, "", nil
}

// canAskHuman reports whether an approval question can reach a human right now:
// the app shows it in the thread, an attached terminal asks, or the CLI reads
// stdin. In a live realtime call the user is on voice, and a run without any of
// those has nobody to ask, so a failed reviewer must not wait on a question.
func (a *Agent) canAskHuman(ctx context.Context, reader *bufio.Reader) bool {
	if a == nil || inRealtimeCall(ctx) {
		return false
	}
	if a.ApprovalCh != nil || reader != nil {
		return true
	}
	return a.Control != nil && isTerminal(0)
}

// waitApproval is the one question for a tool or for a whole MCP program.
func (a *Agent) waitApproval(ctx context.Context, reader *bufio.Reader, name, command, reason, preview string) (bool, error) {
	since := time.Now()
	defer a.addTurn(timeApproval, since)
	a.emitTurnTimings()
	if preview != "" {
		a.print(preview)
	}
	if a.ApprovalCh != nil {
		a.emitJSON("approval", map[string]any{
			"name":    name,
			"command": command,
			"reason":  reason,
			"preview": preview,
		})
		a.emit("status", "awaiting_approval")
		var allowed bool
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case allowed = <-a.ApprovalCh:
		}
		a.emitJSON("approval", map[string]any{"clear": true})
		a.emit("status", "running")
		return allowed, nil
	}
	if a.Control != nil && isTerminal(0) {
		return a.Control.requestApproval(ctx)
	}
	a.print("Approve? [Y/n] ")
	if reader == nil {
		return false, fmt.Errorf("approval requires a terminal reader")
	}
	answer, err := reader.ReadString('\n')
	if err != nil {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "" || answer == "y" || answer == "yes" || answer == "j" || answer == "ja", nil
}
