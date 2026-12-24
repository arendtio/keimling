package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func (a *Agent) lowContextOn() bool {
	if a == nil || strings.TrimSpace(a.Cfg.WorkspaceID) == "" || strings.TrimSpace(a.Cfg.ThreadID) == "" {
		return false
	}
	meta, err := readThreadMeta(a.Cfg.WorkspaceID, a.Cfg.ThreadID)
	if err != nil {
		return false
	}
	return meta.LowContext
}

func (a *Agent) setLowContext(threadID string, on bool) error {
	if a == nil || strings.TrimSpace(a.Cfg.WorkspaceID) == "" {
		return fmt.Errorf("no thread")
	}
	if strings.TrimSpace(threadID) == "" {
		threadID = a.Cfg.ThreadID
	}
	return updateWorkspaceThreadMeta(a.Cfg.WorkspaceID, threadID, func(meta *ThreadMeta) error {
		meta.LowContext = on
		return nil
	})
}

func (a *Agent) clearBuiltinLoaded() {
	if a == nil {
		return
	}
	a.builtinMu.Lock()
	key := a.Cfg.ThreadID
	if a.builtinByThread != nil {
		delete(a.builtinByThread, key)
	}
	if a.mcpByThread != nil {
		delete(a.mcpByThread, key)
	}
	a.builtinMu.Unlock()
}

// retainBuiltinLoaded keeps the schemas whose calls still appear in the
// compacted history. A tool the history no longer mentions leaves the request,
// and a call that survived keeps its definition.
func (a *Agent) retainBuiltinLoaded(history []json.RawMessage) {
	if a == nil {
		return
	}
	used := map[string]struct{}{}
	for _, raw := range history {
		if typ, _ := itemKind(raw); typ != "function_call" {
			continue
		}
		var x struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &x) != nil {
			continue
		}
		if name := strings.TrimSpace(x.Name); name != "" {
			used[name] = struct{}{}
		}
	}
	a.builtinMu.Lock()
	defer a.builtinMu.Unlock()
	key := a.Cfg.ThreadID
	for _, all := range []map[string]map[string]struct{}{a.builtinByThread, a.mcpByThread} {
		for name := range all[key] {
			if _, ok := used[name]; !ok {
				delete(all[key], name)
			}
		}
	}
}

func (a *Agent) threadToolSet(all map[string]map[string]struct{}) map[string]struct{} {
	if a == nil || all == nil {
		return nil
	}
	return all[a.Cfg.ThreadID]
}

// rememberMCPTool keeps a loaded MCP tool in this thread's request. find_tools
// and the restart preload both fill this set; the defs alone are process wide.
func (a *Agent) rememberMCPTool(name string) {
	if a == nil || strings.TrimSpace(name) == "" {
		return
	}
	a.builtinMu.Lock()
	if a.mcpByThread == nil {
		a.mcpByThread = map[string]map[string]struct{}{}
	}
	key := a.Cfg.ThreadID
	set := a.mcpByThread[key]
	if set == nil {
		set = map[string]struct{}{}
		a.mcpByThread[key] = set
	}
	set[name] = struct{}{}
	a.builtinMu.Unlock()
}

func (a *Agent) mcpLoadedNames() []string {
	if a == nil {
		return nil
	}
	a.builtinMu.Lock()
	defer a.builtinMu.Unlock()
	set := a.threadToolSet(a.mcpByThread)
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	return names
}

func findToolsDef() map[string]any {
	return toolDef("find_tools", "Find up to 5 tools. query is words or an exact name. Searches internal tools and connected MCP servers. Then call a returned tool by its exact name. A tool whose definition was not already in the request stays loaded until the context is compacted.", map[string]any{
		"query": map[string]any{"type": "string", "description": "What the job needs, or an exact tool name"},
	}, "query")
}

func builtinToolName(tool map[string]any) string {
	name, _ := tool["name"].(string)
	return strings.TrimSpace(name)
}

func isMCPListedTool(name string) bool {
	return strings.HasPrefix(name, "mcp__")
}

func isToolSearch(name string) bool {
	return name == "find_tools" || name == "builtin_tools" || name == "mcp_tools"
}

func (a *Agent) narrowBuiltinTools(full []map[string]any) []map[string]any {
	loaded := map[string]struct{}{}
	if a != nil {
		a.builtinMu.Lock()
		for name := range a.threadToolSet(a.builtinByThread) {
			loaded[name] = struct{}{}
		}
		a.builtinMu.Unlock()
	}
	out := []map[string]any{findToolsDef()}
	for _, tool := range full {
		name := builtinToolName(tool)
		if name == "" || isToolSearch(name) {
			continue
		}
		if isMCPListedTool(name) {
			out = append(out, tool)
			continue
		}
		if _, ok := loaded[name]; ok {
			out = append(out, tool)
		}
	}
	return out
}

func builtinNameList(full []map[string]any) string {
	var names []string
	for _, tool := range full {
		name := builtinToolName(tool)
		if name == "" || isToolSearch(name) || isMCPListedTool(name) {
			continue
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func (a *Agent) withBuiltinList(base string) string {
	if a == nil || !a.lowContextOn() {
		return base
	}
	full := filterGrantedTools(definitions(a.Cfg.Web, a.Cfg.OutputFilter, a.chatExtraTools()), a.instanceToolGrant())
	names := builtinNameList(full)
	if names == "" {
		return base
	}
	line := "Internal tools, names only: " + names + ". Call find_tools only when a needed tool is missing from the tool list. Loaded tools stay until the context is compacted."
	return strings.TrimSpace(base) + "\n\n" + line
}

type toolHit struct {
	name  string
	score int
	desc  string
	mcp   bool
}

func (a *Agent) findTools(query string) string {
	if a == nil {
		return "No tools."
	}
	full := filterGrantedTools(definitions(a.Cfg.Web, a.Cfg.OutputFilter, a.chatExtraTools()), a.instanceToolGrant())
	var hits []toolHit
	q := strings.TrimSpace(query)
	for _, tool := range full {
		name := builtinToolName(tool)
		if name == "" || isToolSearch(name) || isMCPListedTool(name) {
			continue
		}
		desc, _ := tool["description"].(string)
		score := mcpSearchScore(name, desc, q)
		if strings.EqualFold(name, q) {
			score += 100
		}
		hits = append(hits, toolHit{name: name, score: score, desc: desc})
	}
	if a.MCP != nil {
		for _, h := range a.MCP.search(q, func(name string) bool { return a.instanceToolGranted(name) }) {
			desc, _ := h.def["description"].(string)
			score := h.score
			if strings.EqualFold(h.exposed, q) {
				score += 100
			}
			hits = append(hits, toolHit{name: h.exposed, score: score, desc: desc, mcp: true})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].name < hits[j].name
	})
	if q == "" {
		names := make([]string, 0, mcpNameHint)
		for _, h := range hits {
			names = append(names, h.name)
			if len(names) == mcpNameHint {
				break
			}
		}
		return "Say what the job needs, or name a tool. Names: " + strings.Join(names, ", ") + "."
	}
	var picked []toolHit
	for _, h := range hits {
		if h.score > 0 {
			picked = append(picked, h)
		}
	}
	if len(picked) == 0 {
		return "No tool matched."
	}
	if len(picked) > mcpLoadLimit {
		picked = picked[:mcpLoadLimit]
	}
	reduce := a.lowContextOn()
	a.builtinMu.Lock()
	key := a.Cfg.ThreadID
	if a.builtinByThread == nil {
		a.builtinByThread = map[string]map[string]struct{}{}
	}
	if a.mcpByThread == nil {
		a.mcpByThread = map[string]map[string]struct{}{}
	}
	already := map[string]bool{}
	for _, h := range picked {
		if h.mcp {
			set := a.mcpByThread[key]
			if set == nil {
				set = map[string]struct{}{}
				a.mcpByThread[key] = set
			}
			if _, ok := set[h.name]; ok {
				already[h.name] = true
			}
			set[h.name] = struct{}{}
			continue
		}
		if reduce {
			set := a.builtinByThread[key]
			if set == nil {
				set = map[string]struct{}{}
				a.builtinByThread[key] = set
			}
			if _, ok := set[h.name]; ok {
				already[h.name] = true
			}
			set[h.name] = struct{}{}
		}
	}
	a.builtinMu.Unlock()
	if len(picked) > 0 && len(already) == len(picked) {
		names := make([]string, 0, len(picked))
		for _, h := range picked {
			names = append(names, h.name)
		}
		return "Already loaded: " + strings.Join(names, ", ") + ". Call directly; do not call find_tools again."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d tool", len(picked))
	if len(picked) != 1 {
		b.WriteString("s")
	}
	b.WriteString(". Call one by its exact name.\n")
	for _, h := range picked {
		state := ""
		if already[h.name] {
			state = " (already loaded)"
		}
		fmt.Fprintf(&b, "- %s%s: %s\n", h.name, state, mcpClip(h.desc, mcpPurposeLimit))
	}
	return strings.TrimSpace(b.String())
}
