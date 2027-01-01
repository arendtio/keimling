package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// delegateDefaultMaxSteps is the global default when a caller has no positive
// max_steps. A delegate uses the configured max_steps, not a smaller ceiling.
const delegateDefaultMaxSteps = 200

func delegateStepLimit(maxSteps int) int {
	if maxSteps < 1 {
		return delegateDefaultMaxSteps
	}
	return maxSteps
}

const delegateAgentRules = " You are a bounded subagent. Use the available tools to complete the task. You cannot call delegate or finish_task. Do not ask the user a question: when a tool is denied, report that and continue with what you can verify. Return one concise answer that names what you checked. For web_search, never put a guessed answer into the query: no assumed numbers, prices, dates, or candidate names. Query only with terms from the task for primary sources or data, read the results, and filter or compute locally."

func toolDefinitionName(t map[string]any) string {
	name, _ := t["name"].(string)
	return strings.TrimSpace(name)
}

// delegateToolGrant is the caller's grant without the tools a subagent must
// not use: delegate would recurse, and finish_task belongs to the parent task.
// A nil caller grant means every tool, so the result is an explicit list.
func delegateToolGrant(web, filterOutput bool, extra []map[string]any, grant []string) []string {
	skip := map[string]bool{"delegate": true, "finish_task": true}
	seen := map[string]bool{}
	out := []string{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || skip[name] || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	if grant == nil {
		for _, t := range definitions(web, filterOutput, extra) {
			add(toolDefinitionName(t))
		}
		return out
	}
	for _, name := range grant {
		add(name)
	}
	return out
}

// delegateEmit forwards only control-plane events from a subagent. Its tool
// cards and messages belong to a temporary journal and would vanish on reload.
func delegateEmit(parent func(kind, text string)) func(kind, text string) {
	if parent == nil {
		return nil
	}
	return func(kind, text string) {
		if kind == "approval" || kind == "status" {
			parent(kind, text)
		}
	}
}

// runDelegateAgent runs a nested agent loop with the caller's tools. Only the
// final answer returns to the parent; the subagent keeps a temporary journal so
// its tool results do not flood the parent transcript.
func (a *Agent) runDelegateAgent(ctx context.Context, args DelegateArgs, effort, model, providerID string) (answer, ref string, err error) {
	if a == nil || a.Client == nil {
		return "", "", errors.New("no API client")
	}
	task := strings.TrimSpace(args.Task)
	if task == "" {
		return "", "", errors.New("delegate task required")
	}
	if c := strings.TrimSpace(args.Context); c != "" {
		task = "Context:\n" + c + "\n\nTask:\n" + task
	}

	id := newStampedID("delegate")
	path := delegateJournalPath(id)
	journal, err := OpenJournal(path, false)
	if err != nil {
		return "", "", err
	}
	defer journal.Close()
	ref = "delegate:" + id

	client := a.Client
	if model != "" {
		if c := a.modelClientFor(model, providerID); c != nil {
			client = c
		}
	}
	sub := &Agent{
		Cfg:              a.Cfg,
		Client:           client,
		Journal:          journal,
		Skills:           a.Skills,
		MCP:              a.MCP,
		HostToken:        a.HostToken,
		HostURL:          a.HostURL,
		HostHandler:      a.HostHandler,
		SessionCtx:       a.SessionCtx,
		ApprovalCh:       a.ApprovalCh,
		Shares:           a.Shares,
		Artifacts:        a.Artifacts,
		Credentials:      a.Credentials,
		dirs:             a.dirTable(),
		toolData:         newDataStore(),
		skipToolFindings: true,
	}
	if a.Emit != nil {
		sub.Emit = delegateEmit(a.Emit)
	}
	sub.Cfg.SessionPath = path
	// MCP calls share the caller's cap and stdio locks.
	sub.mcpSlots = a.mcpGate()
	sub.mcpGateOnce.Do(func() {})
	if err := sub.add(map[string]any{"role": "user", "content": task}); err != nil {
		return "", "", err
	}

	extra := sub.chatExtraTools()
	grant := delegateToolGrant(sub.Cfg.Web, sub.Cfg.OutputFilter, extra, sub.instanceToolGrant())
	instructions := sharedWorkInstructions() + delegateAgentRules
	steps := delegateStepLimit(sub.Cfg.MaxSteps)
	last := ""
	for step := 0; step < steps; step++ {
		var resp Response
		var responseErr error
		if model != "" {
			resp, responseErr = sub.Client.Respond(ctx, model, effort, sub.History, sub.Cfg.Web, sub.Cfg.OutputFilter, instructions, extra, grant)
		} else {
			a.withChatEndpoint(func(model, _ string) {
				resp, responseErr = sub.Client.Respond(ctx, model, effort, sub.History, sub.Cfg.Web, sub.Cfg.OutputFilter, instructions, extra, grant)
			})
		}
		if responseErr != nil {
			return "", "", responseErr
		}
		var items []Item
		for _, raw := range resp.Output {
			if err := sub.add(json.RawMessage(raw)); err != nil {
				return "", "", err
			}
			var item Item
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			switch item.Type {
			case "message":
				if text := itemOutputText(item); text != "" {
					last = text
				}
			case "function_call":
				items = append(items, item)
			}
		}
		if len(items) == 0 {
			if strings.TrimSpace(last) == "" {
				return "", "", errors.New("delegate returned no answer")
			}
			return strings.TrimSpace(last), ref, nil
		}
		if err := sub.runFunctionCalls(ctx, "", nil, items); err != nil {
			return "", "", err
		}
	}
	return "", "", fmt.Errorf("delegate reached its step limit (%d)", steps)
}

func itemOutputText(item Item) string {
	var b strings.Builder
	for _, part := range item.Content {
		if part.Type == "output_text" && part.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(part.Text)
		}
	}
	return b.String()
}
