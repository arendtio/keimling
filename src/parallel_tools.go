package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// toolCallParallel reports whether this call only reads, or is a non-interactive
// exec with no credential placeholder. Those may run beside each other.
// Anything that writes, takes the terminal, or injects a secret runs alone.
func toolCallParallel(name, args string) bool {
	switch name {
	case "read_file", "search_history", "read_history", "web_search", "search_skills", "preview_skill", "list_agents", "list_watches", "agent_instructions":
		return true
	case "exec":
		if toolNeedsTerminal(name, args) {
			return false
		}
		var x struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(args), &x) != nil {
			return false
		}
		return len(parseCredPlaceholders(x.Command)) == 0
	default:
		return false
	}
}

type toolAdmit struct {
	Allowed  bool
	Finished bool
	Deny     bool
	Reason   string
}

type toolCallPrep struct {
	gate     toolGate
	reason   string
	cwd      string
	agentRun bool
	purpose  string
	trigger  string
	sus      *SoftSuspicion
}

// beginToolCall applies the grant and approval for one call.
func (a *Agent) beginToolCall(ctx context.Context, reader *bufio.Reader, item Item) (toolAdmit, error) {
	admits, err := a.beginToolCalls(ctx, reader, []Item{item})
	if err != nil {
		return toolAdmit{}, err
	}
	return admits[0], nil
}

// beginToolCalls admits a wave of calls: the slow AI reviews run concurrently,
// while start events, human approval prompts, and go events stay in call order.
func (a *Agent) beginToolCalls(ctx context.Context, reader *bufio.Reader, items []Item) ([]toolAdmit, error) {
	admits := make([]toolAdmit, len(items))
	preps := make([]toolCallPrep, len(items))
	var reviews []int

	// New steering does not cancel a call that already started: the result arrives,
	// then the next model round re-plans with the new instruction.
	for i, item := range items {
		if item.CallID == "" {
			return nil, fmt.Errorf("function call without call_id")
		}
		if !a.instanceToolGranted(item.Name) {
			msg := "not granted to this agent"
			if item.Name != "finish_task" && item.Name != "update_plan" && item.Name != "replace_plan" {
				a.presentToolStart(item.Name, item.Arguments)
			}
			if err := a.add(map[string]any{"type": "function_call_output", "call_id": item.CallID, "output": msg, "ok": false}); err != nil {
				return nil, err
			}
			a.presentToolResult(item.Name, toolCommandLabel(item.Name, item.Arguments), item.Arguments, msg, "", false, false)
			admits[i] = toolAdmit{Finished: true}
			continue
		}
		if item.Name != "finish_task" && item.Name != "update_plan" && item.Name != "replace_plan" {
			a.presentToolStart(item.Name, item.Arguments)
		}
		a.applyDefinitionApproval()
		agentRun := strings.TrimSpace(a.Cfg.AgentInstanceID) != ""
		g := gateToolIn(agentRun, a.Cfg.Mode, item.Name, item.Arguments, mcpToolAlwaysAllowed(a.Cfg.ConfigPath, item.Name), a.Cfg.ToolAsk, a.Cfg.WorkspaceRoot, a.threadDir())
		reason := g.Reason
		if g.Review {
			cwd := a.threadDir()
			var sus *SoftSuspicion
			if hit, ok := softSuspicion(item.Name, item.Arguments); ok {
				sus = &hit
				a.println("◌ Soft rule", hit.ID, "— reviewer checking for false positive…")
			}
			if agentPurposeClears(agentRun, a.Cfg.Mode, a.reviewGrantPurpose(), item.Name, item.Arguments) {
				g = toolGate{Allow: true}
				reason = ""
			} else {
				purpose := ""
				trigger := ""
				if agentRun {
					purpose = a.reviewPurpose()
					trigger = a.reviewTrigger(item.Name, item.Arguments)
				}
				a.presentToolReview(item.Name, item.Arguments)
				preps[i] = toolCallPrep{
					gate: g, reason: reason, cwd: cwd, agentRun: agentRun, purpose: purpose, trigger: trigger, sus: sus,
				}
				reviews = append(reviews, i)
				continue
			}
		}
		preps[i] = toolCallPrep{gate: g, reason: reason, agentRun: agentRun}
	}

	if len(reviews) > 0 {
		verdicts := make([]Verdict, len(reviews))
		errs := make([]error, len(reviews))
		var wg sync.WaitGroup
		for j, idx := range reviews {
			item := items[idx]
			p := preps[idx]
			wg.Add(1)
			go func(j int, item Item, p toolCallPrep) {
				defer wg.Done()
				verdicts[j], errs[j] = a.approvalReview(ctx, item.Name, item.Arguments, p.cwd, p.purpose, p.trigger, p.sus)
			}(j, item, p)
		}
		wg.Wait()
		for j, idx := range reviews {
			p := preps[idx]
			verdict, e := verdicts[j], errs[j]
			why := verdict.Reason
			if e == nil {
				if p.sus != nil && why == "" {
					why = p.sus.Reason
				}
				if why == "" && verdict.Decision != "approve" {
					why = "review asked for approval"
				}
			}
			g := settleReview(p.agentRun, a.canAskHuman(ctx, reader), verdict.Decision, why, e)
			preps[idx].gate = g
			preps[idx].reason = g.Reason
		}
	}

	for i, item := range items {
		if admits[i].Finished {
			continue
		}
		p := preps[i]
		g, reason := p.gate, p.reason
		if g.Ask && reason != "" {
			a.println("Approval required:", truncate(reason, 240))
		}
		if g.Deny {
			if reason == "" {
				reason = "auto mode refused this call"
			}
			a.println("Approval refused:", truncate(reason, 240))
		}
		allowed := g.Allow
		if g.Ask {
			a.presentToolAsk(item.Name, item.Arguments)
			var err error
			allowed, err = a.waitApproval(ctx, reader, item.Name, toolCommandLabel(item.Name, item.Arguments), reason, renderApprovalPreview(item.Name, item.Arguments))
			if err != nil {
				return nil, err
			}
		}
		if allowed {
			// The gate is done for this call; a parallel wave starts right after.
			a.presentToolGo(item.Name, item.Arguments)
		}
		admits[i] = toolAdmit{Allowed: allowed, Deny: g.Deny, Reason: reason}
	}
	return admits, nil
}

func (a *Agent) runFunctionCalls(ctx context.Context, message string, reader *bufio.Reader, items []Item) error {
	for i := 0; i < len(items); {
		if isMCPTool(items[i].Name) {
			j := i + 1
			for j < len(items) && isMCPTool(items[j].Name) {
				j++
			}
			if err := a.runMCPWave(ctx, reader, items[i:j]); err != nil {
				return err
			}
			i = j
			continue
		}
		if !toolCallParallel(items[i].Name, items[i].Arguments) {
			if err := a.handleFunctionCall(ctx, message, reader, items[i]); err != nil {
				return err
			}
			i++
			continue
		}
		j := i + 1
		for j < len(items) && toolCallParallel(items[j].Name, items[j].Arguments) {
			j++
		}
		wave := items[i:j]
		var err error
		if len(wave) == 1 {
			err = a.handleFunctionCall(ctx, message, reader, wave[0])
		} else {
			err = a.runParallelWave(ctx, message, reader, wave)
		}
		if err != nil {
			return err
		}
		i = j
	}
	return nil
}

func (a *Agent) runParallelWave(ctx context.Context, message string, reader *bufio.Reader, items []Item) error {
	admits, err := a.beginToolCalls(ctx, reader, items)
	if err != nil {
		return err
	}
	results := make([]string, len(items))
	for i, item := range items {
		if admits[i].Allowed && item.Name == "web_search" {
			a.println("⌕ Searching web: " + webSearchQuery(item.Arguments))
		}
	}
	var wg sync.WaitGroup
	waveStart := time.Now()
	for i, item := range items {
		if !admits[i].Allowed || admits[i].Finished {
			continue
		}
		wg.Add(1)
		go func(i int, item Item) {
			defer wg.Done()
			results[i] = a.parallelToolBody(ctx, item.Name, item.Arguments)
		}(i, item)
	}
	wg.Wait()
	a.addTurn(timeToolRun, waveStart)
	posts := make([]struct {
		result  string
		raw     string
		finding *toolFinding
	}, len(items))
	var postWG sync.WaitGroup
	for i, item := range items {
		if !admits[i].Allowed || admits[i].Finished {
			continue
		}
		postWG.Add(1)
		go func(i int, item Item) {
			defer postWG.Done()
			result := results[i]
			raw := ""
			if item.Name == "exec" {
				raw = result
				result = a.filterExecResult(ctx, message, item.Arguments, result)
				result = redactAllSecrets(result, parseExecSecretsForRedact(a, item.Arguments))
			}
			var finding *toolFinding
			if !a.skipToolFindings {
				finding = a.askToolFinding(ctx, item.Name, item.Arguments, result)
			}
			posts[i].result = result
			posts[i].raw = raw
			posts[i].finding = finding
		}(i, item)
	}
	postWG.Wait()
	for i, item := range items {
		if admits[i].Finished {
			continue
		}
		result := "DENIED by user"
		raw := ""
		var finding *toolFinding
		if admits[i].Deny {
			result = autoDeniedResult(admits[i].Reason)
		}
		if admits[i].Allowed {
			result = posts[i].result
			raw = posts[i].raw
			finding = posts[i].finding
		}
		if err := a.recordToolResultWithFinding(ctx, item, result, raw, admits[i].Allowed, finding); err != nil {
			return err
		}
	}
	return nil
}

func webSearchQuery(args string) string {
	var q struct {
		Query string `json:"query"`
	}
	if json.Unmarshal([]byte(args), &q) != nil {
		return ""
	}
	return strings.TrimSpace(q.Query)
}

// webSearchText runs one web_search call and keeps the exact query in the
// tool output so a smuggled guess cannot hide in the transcript.
func (a *Agent) webSearchText(ctx context.Context, query string) string {
	query = strings.TrimSpace(query)
	answer, e := a.searchWeb(ctx, query)
	if e != nil {
		return "web search error: " + e.Error()
	}
	return "Search query: " + query + "\n\n" + answer
}

func (a *Agent) parallelToolBody(ctx context.Context, name, args string) string {
	ctx = a.bindDirs(ctx)
	switch name {
	case "read_file":
		return executeTool(ctx, name, args)
	case "exec":
		return executeTool(a.streamExec(ctx), "exec", args)
	case "search_history":
		return a.searchHistory(args)
	case "read_history":
		return a.readHistory(args)
	case "list_agents":
		return a.listAgentsTool(args)
	case "list_watches":
		return a.listWatchesTool(args)
	case "agent_instructions":
		return a.runDefineAgentTool(name, args)
	case "web_search":
		var q struct {
			Query string `json:"query"`
		}
		if e := decodeArgs(args, &q); e != nil {
			return "web search error: " + e.Error()
		}
		if !a.Cfg.Web || !a.Cfg.Search.enabled() {
			return "web search is off"
		}
		return a.webSearchText(ctx, q.Query)
	case "search_skills":
		return a.searchSkillsTool(args)
	case "preview_skill":
		return a.previewSkillTool(ctx, args)
	default:
		return "unknown tool"
	}
}

func (a *Agent) handleFunctionCall(ctx context.Context, message string, reader *bufio.Reader, item Item) error {
	if a.skipToolFindings && (item.Name == "delegate" || item.Name == "finish_task") {
		return a.recordToolResult(ctx, item, "DENIED: not available to a subagent", "", false)
	}
	adm, err := a.beginToolCall(ctx, reader, item)
	if err != nil || adm.Finished {
		return err
	}
	result := "DENIED by user"
	if adm.Deny {
		result = autoDeniedResult(adm.Reason)
	}
	raw := ""
	if adm.Allowed {
		if err := a.safetyCountdown(ctx, item); err != nil {
			return a.recordToolResult(ctx, item, "INTERRUPTED: safety countdown cancelled", "", false)
		}
		pre := runPluginHooks("preToolUse", item.Name+"\n"+item.Arguments)
		if item.Name == "exec" {
			if shellNote := runPluginHooks("beforeShellExecution", item.Arguments); shellNote != "" {
				pre = strings.TrimSpace(pre + "\n" + shellNote)
			}
		}
		toolStart := time.Now()
		result, raw = a.invokeTool(ctx, reader, message, item)
		a.addTurn(timeToolRun, toolStart)
		post := runPluginHooks("postToolUse", item.Name+"\n"+result)
		if item.Name == "exec" {
			if shellNote := runPluginHooks("afterShellExecution", result); shellNote != "" {
				post = strings.TrimSpace(post + "\n" + shellNote)
			}
		}
		if extra := strings.TrimSpace(pre + "\n" + post); extra != "" {
			result = strings.TrimSpace(result + "\n" + extra)
		}
	}
	return a.recordToolResult(ctx, item, result, raw, adm.Allowed)
}

func (a *Agent) invokeTool(ctx context.Context, reader *bufio.Reader, message string, item Item) (result, rawExec string) {
	ctx = a.bindDirs(ctx)
	switch item.Name {
	case "replace_plan":
		return a.runReplacePlanTool(item.Arguments), ""
	case "update_plan":
		return a.runUpdatePlanTool(item.Arguments), ""
	case "update_charter":
		return a.runUpdateCharterTool(item.Arguments), ""
	case "finish_task":
		var f struct {
			Status  string `json:"status"`
			Summary string `json:"summary"`
		}
		if e := decodeArgs(item.Arguments, &f); e != nil {
			return e.Error(), ""
		} else if f.Status != "done" && f.Status != "blocked" {
			return "invalid status", ""
		}
		if f.Status == "done" {
			// A plan is not finished because one step is. Refuse the end while
			// any task is open, so the plan stays the truth.
			open := planOpenNodes(a.currentPlan())
			if len(open) > 0 {
				return "finish_task error: " + strconv.Itoa(len(open)) + " plan steps are not done (" + strings.Join(open, "; ") + "). Finish them, update the plan, or report blocked", ""
			}
			// A done without a report is a claim without evidence.
			if len([]rune(strings.TrimSpace(f.Summary))) < 30 {
				return "finish_task error: a done needs a closing report in summary that answers the user's original request first, then what changed, the artifact (path or commit), what you verified, and what stays open", ""
			}
		}
		a.TaskDone = f.Status == "done"
		a.TaskBlocked = f.Status == "blocked"
		a.TaskActive = false
		a.PilotReport = f.Status + ": " + f.Summary
		a.presentFinish(f.Status, f.Summary)
		return "task status recorded: " + f.Status, ""
	case "web_search":
		var args struct {
			Query string `json:"query"`
		}
		if e := decodeArgs(item.Arguments, &args); e != nil {
			return "web search error: " + e.Error(), ""
		} else if !a.Cfg.Web || !a.Cfg.Search.enabled() {
			return "web search is off", ""
		}
		a.println("⌕ Searching web: " + strings.TrimSpace(args.Query))
		return a.webSearchText(ctx, args.Query), ""
	case "search_skills":
		return a.searchSkillsTool(item.Arguments), ""
	case "preview_skill":
		return a.previewSkillTool(ctx, item.Arguments), ""
	case "install_skill":
		return a.installSkillTool(ctx, item.Arguments), ""
	case "share_file":
		result = a.shareFile(item.Arguments)
		a.println("\033[35m📎 Share\033[0m " + truncate(result, 240))
		return result, ""
	case "change_workspace":
		return a.changeWorkspace(item.Arguments), ""
	case "create_workspace":
		return a.createWorkspaceTool(item.Arguments), ""
	case "remove_workspace":
		return a.removeWorkspaceTool(item.Arguments), ""
	case "host_api":
		return a.hostAPITool(item.Arguments), ""
	case "create_watch":
		return a.createWatch(item.Arguments), ""
	case "list_watches":
		return a.listWatchesTool(item.Arguments), ""
	case "cancel_watch":
		return a.cancelWatch(item.Arguments), ""
	case "job_status":
		return a.jobStatusTool(item.Arguments), ""
	case "job_stop":
		return a.jobStopTool(item.Arguments), ""
	case "list_agents":
		return a.listAgentsTool(item.Arguments), ""
	case "allow_peer":
		return a.allowPeer(item.Arguments), ""
	case "message_agent":
		return a.messageAgentCtx(ctx, item.Arguments), ""
	case "stop_agent":
		return a.stopAgentTool(item.Arguments), ""
	case "delete_agent":
		return a.deleteAgentTool(item.Arguments), ""
	case "escalate":
		return a.escalateTool(item.Arguments), ""
	case "list_credentials":
		return a.listCredentialsTool(item.Arguments), ""
	case "tracing":
		return a.tracingTool(item.Arguments), ""
	case "trace_log":
		return a.traceLogTool(item.Arguments), ""
	case "generate_image", "generate_video", "generate_audio":
		modality := strings.TrimPrefix(item.Name, "generate_")
		a.printf("\033[35m◇ Generate\033[0m · %s\n", modality)
		answer, e := a.runGenerateTool(ctx, modality, item.Arguments)
		if e != nil {
			return item.Name + " error: " + e.Error(), ""
		}
		return answer, ""
	default:
		if defineAgentTool(item.Name) {
			return a.runDefineAgentTool(item.Name, item.Arguments), ""
		}
		if item.Name == "show_artifact" {
			return a.showArtifact(item.Arguments), ""
		}
		if item.Name == "search_history" {
			return a.searchHistory(item.Arguments), ""
		}
		if item.Name == "read_history" {
			return a.readHistory(item.Arguments), ""
		}
		if item.Name == "activate_skill" {
			var args struct {
				Name string `json:"name"`
			}
			if e := decodeArgs(item.Arguments, &args); e != nil {
				return e.Error(), ""
			} else if !a.skillEnabled(args.Name) {
				return "activate_skill: skill " + args.Name + " is turned off", ""
			}
			text, e := a.ensureSkills().Activate(args.Name)
			if e != nil {
				return "activate_skill: " + e.Error(), ""
			}
			a.println("\033[35m◇ Skill\033[0m " + args.Name)
			return text, ""
		}
		if item.Name == "read_skill_file" {
			var args struct {
				Name string `json:"name"`
				Path string `json:"path"`
			}
			if e := decodeArgs(item.Arguments, &args); e != nil {
				return e.Error(), ""
			} else if !a.skillEnabled(args.Name) {
				return "read_skill_file: skill " + args.Name + " is turned off", ""
			}
			text, e := a.ensureSkills().ReadFile(args.Name, args.Path)
			if e != nil {
				return "read_skill_file: " + e.Error(), ""
			}
			return text, ""
		}
		if item.Name == "delegate" {
			var args DelegateArgs
			if e := decodeArgs(item.Arguments, &args); e != nil {
				return "delegate error: " + e.Error(), ""
			}
			label := args.Profile
			if strings.TrimSpace(args.Image) != "" {
				label = "image"
			} else if strings.TrimSpace(args.Source) != "" {
				label = "source"
			}
			a.printf("\033[35m◇ Delegate\033[0m · %s · %s\n", label, truncate(args.Task, 160))
			answer, ref, e := a.runDelegateRef(ctx, args)
			if e != nil {
				return "delegate error: " + e.Error(), ""
			}
			if ref != "" {
				answer = strings.TrimSpace(answer) + "\n\nDelegate transcript: " + ref + " (read-only; pass it as a source or read it like a chat)"
			}
			return answer, ""
		}
		if item.Name == "data_processing" {
			return a.runDataProgram(ctx, reader, item.Arguments), ""
		}
		if item.Name == "data_processing_help" {
			return dataHelp(item.Arguments), ""
		}
		if item.Name == "find_tools" || item.Name == "builtin_tools" || item.Name == "mcp_tools" {
			var p struct {
				Query  string `json:"query"`
				Server string `json:"server"`
			}
			if e := decodeArgs(item.Arguments, &p); e != nil {
				return e.Error(), ""
			}
			q := strings.TrimSpace(p.Query)
			if q == "" {
				q = strings.TrimSpace(p.Server)
			}
			return a.findTools(q), ""
		}
		if isMCPTool(item.Name) {
			done := a.callMCPTool(ctx, item.Name, item.Arguments)
			if done.stored {
				a.toolDataPending = &dataPending{kind: done.kind, value: done.value}
			}
			a.println("\033[35m⬡ MCP\033[0m " + truncate(done.display, 240))
			return done.display, ""
		}
		run := func() string {
			if item.Name == "exec" {
				return a.runExecWithCredentials(a.streamExec(ctx), item.Arguments)
			}
			return executeTool(ctx, item.Name, item.Arguments)
		}
		if a.Control != nil && toolNeedsTerminal(item.Name, item.Arguments) {
			a.Control.takeTerminal()
			result = run()
			a.Control.releaseTerminal()
		} else {
			result = run()
		}
		if item.Name == "exec" {
			rawExec = result
			result = a.filterExecResult(ctx, message, item.Arguments, result)
			result = redactAllSecrets(result, parseExecSecretsForRedact(a, item.Arguments))
		}
		return result, rawExec
	}
}

func (a *Agent) recordToolResult(ctx context.Context, item Item, result, rawExec string, allowed bool) error {
	return a.recordToolResultWithFinding(ctx, item, result, rawExec, allowed, nil)
}

// recordToolResultWithFinding records one result; finding may be precomputed by
// a parallel wave, else it is retained synchronously here.
func (a *Agent) recordToolResultWithFinding(ctx context.Context, item Item, result, rawExec string, allowed bool, finding *toolFinding) error {
	toolCmd := toolCommandLabel(item.Name, item.Arguments)
	toolOK := markToolOK(item.Name, result, rawExec)
	filteredExec := false
	if item.Name == "exec" {
		code := "?"
		displayedResult := result
		if rawExec != "" {
			displayedResult = rawExec
		}
		if i := strings.Index(displayedResult, "exit_code="); i >= 0 {
			fields := strings.Fields(displayedResult[i+len("exit_code="):])
			if len(fields) > 0 {
				code = fields[0]
			}
		}
		output := strings.TrimPrefix(displayedResult, "exit_code="+code+"\n")
		if !toolOK {
			a.cliWrite(fmt.Sprintf("\033[31mFAIL: Return Value %s\033[0m\n", code))
		}
		if strings.TrimSpace(output) != "" {
			a.cliWrite(output)
			if !strings.HasSuffix(output, "\n") {
				a.cliWrite("\n")
			}
		}
		filteredExec = rawExec != "" && rawExec != result
		if filteredExec {
			modelVisible := truncate(result, 32<<10)
			a.cliWrite(fmt.Sprintf("\033[36m◈ Filtered output → model\033[0m (%d → %d bytes):\n%s\n", len(rawExec), len(modelVisible), modelVisible))
			a.presentToolResult(item.Name, toolCmd, item.Arguments, strings.TrimSpace(result), strings.TrimSpace(rawExec), toolOK, true)
		} else {
			a.presentToolResult(item.Name, toolCmd, item.Arguments, strings.TrimSpace(output), "", toolOK, false)
		}
		if filteredExec {
			result = withRawHead(result, rawExec)
		}
		visible := a.attachDataRef(item.Name, result)
		if visible != result {
			result = visible
		}
	} else {
		visible := a.attachDataRef(item.Name, result)
		if visible != result {
			result = visible
		}
		if !toolOK {
			a.cliWrite(fmt.Sprintf("\033[31m✗\033[0m %s\n", truncate(result, 1800)))
		} else {
			a.cliWrite(fmt.Sprintf("\033[32m✓\033[0m %s\n", truncate(result, 1800)))
		}
		a.presentToolResult(item.Name, toolCmd, item.Arguments, result, "", toolOK, false)
	}
	modelOut := truncate(result, 32<<10)
	if item.Name == "replace_plan" || item.Name == "update_plan" {
		a.planIdleCalls = 0
	} else if allowed && item.Name != "finish_task" {
		a.planIdleCalls++
		if nudge := planNudgeFor(a, toolOK, a.planIdleCalls); nudge != "" {
			if strings.TrimSpace(modelOut) != "" {
				modelOut += "\n\n"
			}
			modelOut += nudge
			a.planIdleCalls = 0
		}
	}
	outItem := map[string]any{"type": "function_call_output", "call_id": item.CallID, "output": modelOut, "ok": toolOK}
	if result != modelOut {
		outItem["display"] = result
	}
	if filteredExec && !strings.Contains(result, `"ref"`) {
		rawModel := truncate(rawExec, 32<<10)
		outItem["raw_output"] = rawModel
		if rawExec != rawModel {
			outItem["display_raw"] = rawExec
		}
	}
	if err := a.add(outItem); err != nil {
		return err
	}
	if allowed && toolOK && screenTool(item.Name) {
		if screenKeepFrames.Load() {
			want := item.Name == "screen_frame" || (screenAutoFrame.Load() && screenActionTool(item.Name) && screenInputShared())
			if want {
				if err := a.addScreenFrameItem(); err != nil {
					return err
				}
			}
		}
		a.emitScreenOverlay(item)
	}
	if allowed && !a.skipToolFindings {
		if finding != nil {
			a.applyToolFinding(finding)
		} else {
			a.retainToolFinding(ctx, item.Name, item.Arguments, result)
		}
	}
	return nil
}
