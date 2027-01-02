package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// agentTool is one row in the instance tool grant.
type agentTool struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// agentToolGroup is one topic in the grant table. Read and write are separate
// choices. The names are catalog tool ids; the UI shows their labels.
type agentToolGroup struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Read  []string `json:"read"`
	Write []string `json:"write"`
}

// agentToolCatalog is the stable set a user can grant. MCP tools are one row.
func agentToolCatalog() []agentTool {
	return []agentTool{
		{Name: "exec", Label: "Run commands"},
		{Name: "read_file", Label: "Read files"},
		{Name: "edit_file", Label: "Edit files"},
		{Name: "write_file", Label: "Write files"},
		{Name: "share_file", Label: "Share a file"},
		{Name: "show_artifact", Label: "Show a preview"},
		{Name: "search_history", Label: "Search history"},
		{Name: "read_history", Label: "Read history"},
		{Name: "activate_skill", Label: "Use a skill"},
		{Name: "read_skill_file", Label: "Read a skill file"},
		{Name: "search_skills", Label: "Search skills.sh"},
		{Name: "preview_skill", Label: "Preview a skill"},
		{Name: "install_skill", Label: "Install a skill"},
		{Name: "delegate", Label: "Ask another model"},
		{Name: "replace_plan", Label: "Replace a plan"},
		{Name: "update_plan", Label: "Advance a plan"},
		{Name: "update_charter", Label: "Update the charter"},
		{Name: "finish_task", Label: "Finish a task"},
		{Name: "web_search", Label: "Search the web"},
		{Name: "list_credentials", Label: "List credentials"},
		{Name: "change_workspace", Label: "Switch workspace"},
		{Name: "create_workspace", Label: "Create workspace"},
		{Name: "remove_workspace", Label: "Remove workspace"},
		{Name: "create_watch", Label: "Create a watch"},
		{Name: "list_watches", Label: "List watches"},
		{Name: "cancel_watch", Label: "Cancel a watch"},
		{Name: "job_status", Label: "Check background jobs"},
		{Name: "job_stop", Label: "Stop a background job"},
		{Name: "list_agents", Label: "List agents"},
		{Name: "escalate", Label: "Raise an escalation"},
		{Name: "message_agent", Label: "Message an agent"},
		{Name: "stop_agent", Label: "Stop an agent"},
		{Name: "delete_agent", Label: "Delete an agent"},
		{Name: "agent_instructions", Label: "Read the starting prompt"},
		{Name: "save_agent", Label: "Save an agent"},
		{Name: "spawn_agent", Label: "Start an agent"},
		{Name: "save_team", Label: "Save a team"},
		{Name: "spawn_team", Label: "Start a team"},
		{Name: "screen_frame", Label: "See a fresh frame of the shared screen"},
		{Name: "screen_annotate", Label: "Annotate the shared screen preview"},
		{Name: "screen_click", Label: "Click the shared screen"},
		{Name: "screen_scroll", Label: "Scroll the shared screen"},
		{Name: "screen_key", Label: "Press a key on the shared screen"},
		{Name: "screen_type", Label: "Type on the shared screen"},
		{Name: "screen_actions", Label: "Run a sequence of screen actions"},
		{Name: "camera_snapshot", Label: "See the camera"},
	}
}

// agentToolGroups sorts the catalog by kind of work. A write choice covers
// every tool named on that side; edit and write are one file-writing choice.
func agentToolGroups() []agentToolGroup {
	return []agentToolGroup{
		{ID: "files", Label: "Files", Read: []string{"read_file"}, Write: []string{"edit_file", "write_file"}},
		{ID: "share", Label: "Share", Read: []string{}, Write: []string{"share_file", "show_artifact"}},
		{ID: "commands", Label: "Commands", Read: []string{"job_status"}, Write: []string{"exec", "job_stop"}},
		{ID: "history", Label: "History", Read: []string{"search_history", "read_history"}, Write: []string{}},
		{ID: "skills", Label: "Skills", Read: []string{"read_skill_file", "activate_skill", "search_skills", "preview_skill"}, Write: []string{"install_skill"}},
		{ID: "plan", Label: "Plan", Read: []string{}, Write: []string{"replace_plan", "update_plan", "update_charter", "finish_task"}},
		{ID: "web", Label: "Web", Read: []string{"web_search"}, Write: []string{}},
		{ID: "credentials", Label: "Credentials", Read: []string{"list_credentials"}, Write: []string{}},
		{ID: "workspace", Label: "Workspace", Read: []string{}, Write: []string{"change_workspace", "create_workspace", "remove_workspace"}},
		{ID: "watches", Label: "Watches", Read: []string{"list_watches"}, Write: []string{"create_watch", "cancel_watch"}},
		{ID: "agents", Label: "Agents", Read: []string{"list_agents"}, Write: []string{"message_agent", "stop_agent", "delete_agent", "escalate"}},
		{ID: "define", Label: "Define agents", Read: []string{"agent_instructions"}, Write: []string{"save_agent", "spawn_agent", "save_team", "spawn_team"}},
		{ID: "models", Label: "Models", Read: []string{}, Write: []string{"delegate"}},
		{ID: "desktop", Label: "Desktop", Read: []string{"camera_snapshot", "screen_frame", "screen_annotate"}, Write: []string{"screen_click", "screen_scroll", "screen_key", "screen_type", "screen_actions"}},
	}
}

// apiRoute is one host API route a tool grant unlocks. Method and path form
// the route key; Desc, Body and Effect feed the host_api tool description.
type apiRoute struct {
	Method string
	Path   string
	Desc   string
	Body   string
	Effect string // "read" or "write"
}

// apiCapability maps one catalog tool grant to the host API routes it unlocks.
// It is the single table behind HTTP authorization, host_api's allowlist and
// docs; the definition's tools list stays the only grant source.
type apiCapability struct {
	Tool   string
	Routes []apiRoute
}

// apiCapabilityTable is the one place that says which API routes a tool grant
// allows. Routes without an entry are not reachable with an agent credential.
func apiCapabilityTable() []apiCapability {
	post := func(path, desc, body string) apiRoute {
		return apiRoute{Method: http.MethodPost, Path: path, Desc: desc, Body: body, Effect: "write"}
	}
	get := func(path, desc string) apiRoute {
		return apiRoute{Method: http.MethodGet, Path: path, Desc: desc, Effect: "read"}
	}
	return []apiCapability{
		{Tool: "create_workspace", Routes: []apiRoute{
			post("/api/workspaces", "Register an existing folder as a workspace and optionally set its instructions", "{root, name, instructions}"),
		}},
		{Tool: "remove_workspace", Routes: []apiRoute{
			post("/api/workspaces/hide", "Take a workspace out of the menu; its agents and watches stop and every file on disk stays", "{id}"),
		}},
		{Tool: "change_workspace", Routes: []apiRoute{
			post("/api/workspaces/switch", "Switch the caller to another allowed workspace", "{id}"),
		}},
		{Tool: "list_agents", Routes: []apiRoute{
			get("/api/agents/instances", "List agent instances (query: workspace=<id> or all=1)"),
		}},
		{Tool: "message_agent", Routes: []apiRoute{
			post("/api/agents/instances/message", "Deliver text to an agent instance and wake it", "{id, text, from, from_name, workspace, kind}"),
			post("/api/threads/deliver", "Deliver text to a workspace thread", "{workspace_id, thread_id, from_name, from_id, text}"),
		}},
		{Tool: "stop_agent", Routes: []apiRoute{
			post("/api/agents/instances/stop", "Stop an agent instance; its run ends and it does not wake until messaged", "{id}"),
		}},
		{Tool: "delete_agent", Routes: []apiRoute{
			post("/api/agents/instances/delete", "Delete an agent instance; the definition stays", "{id}"),
		}},
		{Tool: "save_agent", Routes: []apiRoute{
			post("/api/agents/recipes", "Create an agent definition", "{name, instructions, tools, ...}"),
			post("/api/agents/recipes/update", "Update an agent definition", "{id, ...}"),
		}},
		{Tool: "spawn_agent", Routes: []apiRoute{
			post("/api/agents/instances", "Spawn an agent instance from a definition", "{recipe_id, name, path, workspace_id, team, spawner_id, peers}"),
		}},
		{Tool: "save_team", Routes: []apiRoute{
			post("/api/agents/teams", "Save a team of definitions", "{name, definition_ids, counts, storage}"),
		}},
		{Tool: "spawn_team", Routes: []apiRoute{
			post("/api/agents/teams/spawn", "Spawn every member of a team", "{id, path, workspace_id, spawner_id}"),
		}},
	}
}

// apiCapabilityForRoute returns the tool grants that unlock method+path. known
// is false when no capability table entry covers the route.
func apiCapabilityForRoute(method, path string) (caps []string, known bool) {
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.TrimSpace(path)
	for _, entry := range apiCapabilityTable() {
		for _, r := range entry.Routes {
			if r.Method == method && r.Path == path {
				caps = append(caps, entry.Tool)
				known = true
			}
		}
	}
	return caps, known
}

// hostAPIRoutesForGrant lists every table route whose tool grant is granted.
// The order is the table order. host_api's allowlist and description are
// generated from this list, never from a second route table.
func hostAPIRoutesForGrant(grant []string) []apiRoute {
	var out []apiRoute
	for _, entry := range apiCapabilityTable() {
		if !toolNameGranted(grant, entry.Tool) {
			continue
		}
		out = append(out, entry.Routes...)
	}
	return out
}

// chatToolGrant is the catalog tool set a plain workspace chat (no agent
// instance) is offered: every catalog tool except the instance-only ones.
func chatToolGrant() []string {
	names := allAgentToolNames()
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n == "escalate" || n == "change_workspace" {
			continue
		}
		out = append(out, n)
	}
	return out
}

// mcpServerGrantID is the stored choice for one MCP server. It grants every
// tool that server exposes. "mcp" remains the older choice that grants every server.
func mcpServerGrantID(server string) string {
	return "mcp__" + sanitizeMCPToken(server)
}

func isMCPServerGrant(name string) bool {
	name = strings.TrimSpace(name)
	if name == "mcp" {
		return true
	}
	if !strings.HasPrefix(name, "mcp__") {
		return false
	}
	rest := strings.TrimPrefix(name, "mcp__")
	return rest != "" && !strings.Contains(rest, "__") && rest == sanitizeMCPToken(rest)
}

func knownAgentTool(name string) bool {
	name = strings.TrimSpace(name)
	if isMCPServerGrant(name) {
		return true
	}
	if strings.HasPrefix(name, "mcp__") {
		return validateToolPattern(name) == nil
	}
	name = canonicalTool(name)
	for _, t := range agentToolCatalog() {
		if canonicalTool(t.Name) == name {
			return true
		}
	}
	return false
}

// definitionAllowsName reports whether a saved definition permits this tool
// name or MCP-server choice. A nil definition permits the catalog and any server.
func definitionAllowsName(def *[]string, name string) bool {
	if def == nil {
		return knownAgentTool(name)
	}
	name = canonicalTool(name)
	for _, g := range *def {
		if toolAllowed(g, name) {
			return true
		}
	}
	return false
}

// instanceToolGrant returns nil when this process is not an agent instance or
// the instance has never saved a tool choice. Nil means every tool. A non-nil
// slice, including empty, is the saved choice.
func (a *Agent) instanceToolGrant() []string {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return nil
	}
	m, err := readAgentInstanceMeta(a.Cfg.AgentInstanceID)
	if err != nil {
		return nil
	}
	return effectiveInstanceTools(m)
}

// effectiveInstanceTools is the definition's tool choice, narrowed by an
// instance override. Nil means every tool. A saved instance choice cannot
// add a tool the definition does not grant.
func effectiveInstanceTools(m AgentInstanceMeta) []string {
	// An instance of a definition never gets every tool by default. A definition
	// without a saved choice grants nothing; the instance cannot widen that.
	none := []string{}
	var def *[]string = &none
	if rec, err := recipeForInstance(m); err == nil {
		if rec.Tools != nil {
			def = rec.Tools
		}
	}
	return intersectToolGrants(def, m.Tools)
}

func intersectToolGrants(def, inst *[]string) []string {
	if def == nil && inst == nil {
		return nil
	}
	// A saved but empty choice must stay non-nil: nil means every tool.
	if inst == nil {
		out := make([]string, 0, len(*def))
		return append(out, (*def)...)
	}
	if def == nil {
		out := make([]string, 0, len(*inst))
		return append(out, (*inst)...)
	}
	out := []string{}
	for _, n := range *inst {
		if definitionAllowsName(def, n) {
			out = append(out, n)
			continue
		}
		// A whole-server choice on the instance narrows to the definition's
		// individual tools when the definition does not grant the whole server.
		if isMCPServerGrant(n) && n != "mcp" {
			prefix := n + "__"
			for _, d := range *def {
				if strings.HasPrefix(d, prefix) {
					out = appendUnique(out, d)
				}
			}
		}
	}
	return out
}

// mcpGrantParts splits the MCP choices in a saved tool list. all is true when
// every server is granted (nil list, or the legacy "mcp" choice); servers holds
// whole-server grants and tools holds individual tool names and patterns.
func mcpGrantParts(tools *[]string) (all bool, servers, other []string) {
	if tools == nil {
		return true, []string{}, []string{}
	}
	servers = []string{}
	other = []string{}
	for _, n := range *tools {
		n = strings.TrimSpace(n)
		if n == "mcp" {
			return true, []string{}, []string{}
		}
		if isMCPServerGrant(n) {
			servers = append(servers, n)
		} else if strings.HasPrefix(n, "mcp__") {
			other = append(other, n)
		}
	}
	return false, servers, other
}

// effectiveMCPGrants combines definition grants with an instance choice.
// follows uses the definition; otherwise the instance can only narrow it.
func effectiveMCPGrants(def, inst *[]string, follows bool) (all bool, servers, other []string) {
	if follows {
		return mcpGrantParts(def)
	}
	defAll, defServers, defTools := mcpGrantParts(def)
	instAll, instServers, instTools := mcpGrantParts(inst)
	if instAll {
		if defAll {
			return true, []string{}, []string{}
		}
		return false, defServers, defTools
	}
	if defAll {
		return false, instServers, instTools
	}
	outServers := []string{}
	outTools := []string{}
	seen := map[string]bool{}
	addTool := func(n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			outTools = append(outTools, n)
		}
	}
	for _, s := range instServers {
		if definitionAllowsName(def, s) {
			outServers = append(outServers, s)
			continue
		}
		prefix := s + "__"
		for _, d := range defTools {
			if strings.HasPrefix(d, prefix) {
				addTool(d)
			}
		}
	}
	for _, t := range instTools {
		if definitionAllowsName(def, t) {
			addTool(t)
		}
	}
	return false, outServers, outTools
}

func recipeToolNames(r AgentRecipe) []string {
	if r.Tools == nil {
		// A definition without a saved tool choice grants nothing.
		return []string{}
	}
	return append([]string(nil), (*r.Tools)...)
}

// allAgentToolNames lists the catalog. Used where a caller explicitly wants
// every tool, for example a migration or a test.
func allAgentToolNames() []string {
	names := make([]string, 0, len(agentToolCatalog()))
	for _, t := range agentToolCatalog() {
		names = append(names, t.Name)
	}
	return names
}

func cleanToolNames(tools []string) ([]string, error) {
	next := make([]string, 0, len(tools))
	got := map[string]bool{}
	for _, name := range tools {
		name = strings.TrimSpace(name)
		if name == "" || got[name] {
			continue
		}
		if !knownAgentTool(name) {
			return nil, fmt.Errorf("unknown tool %q", name)
		}
		got[name] = true
		next = append(next, name)
	}
	return next, nil
}

func sameToolSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	got := map[string]bool{}
	for _, n := range a {
		got[canonicalTool(n)] = true
	}
	for _, n := range b {
		if !got[canonicalTool(n)] {
			return false
		}
	}
	return true
}

func (a *Agent) instanceToolGranted(name string) bool {
	return toolNameGranted(a.instanceToolGrant(), name)
}

func canonicalTool(name string) string {
	switch strings.TrimSpace(name) {
	case "set_alarm", "create_watch":
		return "create_watch"
	case "list_alarms", "list_watches":
		return "list_watches"
	case "cancel_alarm", "cancel_watch":
		return "cancel_watch"
	default:
		return strings.TrimSpace(name)
	}
}

func toolNameGranted(grant []string, name string) bool {
	// Changing a spend ceiling is part of editing an agent, the same grant as save_agent.
	if name == "set_agent_limit" {
		name = "save_agent"
	}
	if name == "data_processing" || name == "data_processing_help" || name == "find_tools" || name == "host_api" {
		return true
	}
	if name == "mcp_tools" {
		if grant == nil {
			return true
		}
		for _, g := range grant {
			if strings.HasPrefix(g, "mcp__") {
				return true
			}
		}
		return false
	}
	if grant == nil {
		return true
	}
	name = canonicalTool(name)
	for _, g := range grant {
		if toolAllowed(g, name) {
			return true
		}
	}
	return false
}

func filterGrantedTools(tools []map[string]any, grant []string) []map[string]any {
	if grant == nil {
		return tools
	}
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		name, _ := t["name"].(string)
		if toolNameGranted(grant, name) {
			out = append(out, t)
		}
	}
	return out
}

func (a *Agent) threadIdentityPrompt() string {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) != "" || strings.TrimSpace(a.Cfg.WorkspaceID) == "" {
		return ""
	}
	line := "You can list_agents for instances in this workspace, message_agent one of them, stop_agent to halt one, and delete_agent to remove one."
	id := strings.TrimSpace(a.Cfg.ThreadID)
	if !isWorkspaceThreadID(id) {
		return line
	}
	return line + " This thread's id is " + id + ". When an agent should message this thread, pass that id unchanged to message_agent."
}

func (a *Agent) agentIdentityPrompt() string {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return ""
	}
	meta, err := readAgentInstanceMeta(a.Cfg.AgentInstanceID)
	name := strings.TrimSpace(a.Cfg.AgentInstanceID)
	id := name
	if err == nil {
		if strings.TrimSpace(meta.Name) != "" {
			name = strings.TrimSpace(meta.Name)
		}
		id = meta.ID
	}
	return fmt.Sprintf("You are an agent instance named %q.\nYour instance id is %s.\nYou are this agent. You are not the workspace assistant.", name, id)
}

// agentReplyRules is the reply policy that the local ling model followed.
// A worked example made it copy the sample instead of calling the tool.
func agentReplyRules(listAgents bool) string {
	s := `The last message arrived via message_agent. It is not the human. Do not write a chat reply.
Call message_agent.
If the last message asks you for a joke, instance_id is the id on that message and text is a joke you invent. text is not the request sentence.
If the last message is the answer you asked another agent for, instance_id is the thread_id from the first message, not the id on the last message. text is that answer.
`
	if listAgents {
		s += "If the first message says to ask someone, and you have not asked yet, call list_agents.\n"
	}
	return s
}

func (a *Agent) agentToolPrompt() string {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("You work in your own context. Another agent or a workspace thread does not see this chat, your watches, your tool results, or what just happened to you. They have their own context. When you message one, name the thing, the fact, and what you want, so they can act without your context.\n")
	b.WriteString("A received line that names a thread_id or an instance_id and says via message_agent was delivered by message_agent. You never write that line. It is not the user.\n")
	if a.instanceToolGranted("message_agent") {
		b.WriteString("You do not have to answer. Reasoning may stay in your thinking. An assistant message in this chat does not deliver a reply.\n")
	}
	if a.instanceToolGranted("create_watch") {
		b.WriteString("create_watch wakes only you. When the user asks you to do something later, again, or when a command or file matches, call create_watch yourself. Do not ask another agent to create that watch, and do not create a watch because another agent asked you to wake them. A line [Watch] is a reminder you wrote for yourself, not a new instruction from the user.\n")
		b.WriteString(watchGuidance + "\n")
	}
	grant := a.instanceToolGrant()
	var names []string
	if grant == nil {
		names = make([]string, 0, len(agentToolCatalog()))
		for _, t := range agentToolCatalog() {
			names = append(names, t.Name)
		}
	} else {
		names = make([]string, len(grant))
		for i, n := range grant {
			names[i] = canonicalTool(n)
		}
	}
	list := "(none)"
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	fmt.Fprintf(&b, "Tools this agent instance may use: %s. Other tools are not available. When the user asks which tools you have, answer in text with these names. For a later or repeating wake, call create_watch when it is in the list. Do not invent a shell script or a file for that.", list)
	// The reply rules describe the turn in front of the model. A watch wake or a
	// human line must not be read as a message from another agent.
	if a.instanceToolGranted("message_agent") && a.lastUserTurnFromPeer() {
		b.WriteString("\n")
		b.WriteString(agentReplyRules(a.instanceToolGranted("list_agents")))
	}
	return b.String()
}

// lastUserTurnFromPeer reports whether the newest user turn was delivered by
// message_agent. A [Watch] wake and a human line are not.
func (a *Agent) lastUserTurnFromPeer() bool {
	if a == nil {
		return false
	}
	for i := len(a.History) - 1; i >= 0; i-- {
		var item struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		}
		if json.Unmarshal(a.History[i], &item) != nil || !strings.EqualFold(item.Role, "user") {
			continue
		}
		text, _ := item.Content.(string)
		_, _, ok := parsePeerUserText(text)
		return ok
	}
	return false
}

// workspacePrompt tells the model which workspace it is in and the directory
// commands start in. It is rebuilt on each request, including after a workspace change.
func (a *Agent) workspacePrompt() string {
	if a == nil {
		return ""
	}
	id := strings.TrimSpace(a.Cfg.WorkspaceID)
	root := strings.TrimSpace(a.Cfg.WorkspaceRoot)
	name, instructions := "", ""
	if id != "" {
		if meta, err := readWorkspaceMeta(id); err == nil {
			name = strings.TrimSpace(meta.Name)
			instructions = strings.TrimSpace(meta.Instructions)
			if root == "" {
				root = strings.TrimSpace(meta.Root)
			}
		}
	}
	if dir := strings.TrimSpace(a.threadDir()); dir != "" {
		root = dir
	} else if cwd, err := os.Getwd(); err == nil && strings.TrimSpace(root) == "" && cwd != "" {
		root = cwd
	}
	if id == "" && root == "" {
		return ""
	}
	var b strings.Builder
	switch {
	case name != "" && id != "":
		fmt.Fprintf(&b, "Workspace %s (%s).\n", name, id)
	case id != "":
		fmt.Fprintf(&b, "Workspace %s.\n", id)
	}
	if root != "" {
		fmt.Fprintf(&b, "Working directory: %s.\n", root)
	}
	b.WriteString("Commands start in this directory.")
	if instructions != "" {
		b.WriteString("\n\nWorkspace instructions from the user:\n" + instructions)
	}
	return b.String()
}

// modelInstructions is the system prompt for one request.
// A workspace thread keeps the Keimling assistant prompt.
// An agent instance gets its own prompt: who it is, its task, where it works, then how tools work.
func (a *Agent) modelInstructions() string {
	if a == nil || strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		base := keimlingBaseInstructions()
		if a == nil {
			return base
		}
		if line := strings.TrimSpace(a.threadIdentityPrompt()); line != "" {
			base += "\n\n" + line
		}
		if cat := strings.TrimSpace(a.skillsCatalogBlock()); cat != "" {
			base += "\n\n" + cat
		}
		return a.withModelNote(a.withMCPCatalog(a.withBuiltinList(base)))
	}
	return a.withModelNote(a.withMCPCatalog(a.withBuiltinList(a.agentInstanceInstructions())))
}

func (a *Agent) withMCPCatalog(base string) string {
	if a == nil || a.MCP == nil {
		return base
	}
	cat := strings.TrimSpace(a.MCP.serverCatalog())
	if cat == "" {
		return base
	}
	return strings.TrimSpace(base) + "\n\n" + cat
}

// timePrompt gives the model the configured local time and how to report times:
// localized wall-clock time with its numeric offset, never UTC plus an offset.
// The wording is point-in-time because snapshots remain in the transcript.
func (a *Agent) timePrompt() string {
	if a == nil {
		return ""
	}
	loc := a.Cfg.reportLocation()
	now := time.Now().In(loc)
	name := strings.TrimSpace(a.Cfg.Timezone)
	if name == "" {
		if loc != time.Local {
			name = loc.String()
		} else if abbr, _ := now.Zone(); abbr != "" {
			name = abbr
		}
	}
	zone := name
	if abbr, _ := now.Zone(); abbr != "" && !strings.Contains(zone, abbr) {
		if zone == "" {
			zone = abbr
		} else {
			zone += ", " + abbr
		}
	}
	stamp := now.Format(time.RFC3339)
	return fmt.Sprintf("Local time at this point: %s (%s). Report every time as local wall-clock time in this timezone with its numeric offset, for example %s; do not report UTC plus an offset. Name the timezone or UTC offset whenever you state a time.", stamp, zone, stamp)
}

// mcpStatusNotice reports how the connected MCP servers or their tools changed
// since this thread's last snapshot or change check. The first call sets the
// snapshot silently.
func (a *Agent) mcpStatusNotice() string {
	if a == nil || a.MCP == nil {
		return ""
	}
	servers := a.MCP.connectedServers()
	prev := map[string]string{}
	cur := map[string]string{}
	var sig strings.Builder
	for _, s := range servers {
		joined := strings.Join(s.Tools, ",")
		cur[s.Name] = joined
		fmt.Fprintf(&sig, "%s=%s;", s.Name, joined)
	}
	key := strings.TrimSpace(a.Cfg.ThreadID)
	if key == "" {
		key = "main"
	}
	a.mcpSeenMu.Lock()
	if a.mcpSeen == nil {
		a.mcpSeen = map[string]string{}
	}
	old, had := a.mcpSeen[key]
	if !had {
		a.mcpSeen[key] = sig.String()
		a.mcpSeenMu.Unlock()
		return ""
	}
	if old == sig.String() {
		a.mcpSeenMu.Unlock()
		return ""
	}
	a.mcpSeen[key] = sig.String()
	a.mcpSeenMu.Unlock()
	for _, part := range strings.Split(strings.TrimSuffix(old, ";"), ";") {
		if part == "" {
			continue
		}
		name, tools, _ := strings.Cut(part, "=")
		prev[name] = tools
	}
	var lines []string
	for _, s := range servers {
		joined := cur[s.Name]
		before, had := prev[s.Name]
		switch {
		case !had:
			lines = append(lines, fmt.Sprintf("MCP server %s is now connected (tools: %s). Call find_tools to load them.", s.Name, joined))
		case before != joined:
			lines = append(lines, fmt.Sprintf("MCP server %s now offers different tools: %s.", s.Name, joined))
		}
	}
	for name := range prev {
		if _, ok := cur[name]; !ok {
			lines = append(lines, fmt.Sprintf("MCP server %s is no longer connected.", name))
		}
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return ""
	}
	return "MCP status changed:\n- " + strings.Join(lines, "\n- ")
}

// withModelNote appends the answering model's own instructions. An empty note adds nothing.
func (a *Agent) withModelNote(base string) string {
	note := ""
	if a != nil {
		t := a.callChatTarget()
		providers, active, ok := a.liveProviders()
		if ok {
			// The note belongs to the answering model. A model id that another
			// provider also lists must not lend its note to this call.
			m := (*providerModel)(nil)
			if p := modelProviderByID(providers, t.ProviderID); p != nil {
				p.ensureProviderModels()
				m = providerModelByID(p.Models, t.Model)
			} else if _, found := findProviderModel(providers, t.Model, active); found != nil {
				m = found
			}
			if m != nil {
				note = strings.TrimSpace(m.Instructions)
			}
		}
	}
	if note == "" {
		return base
	}
	return base + "\n\nModel note:\n" + note
}

func (a *Agent) agentInstanceInstructions() string {
	var parts []string
	if id := strings.TrimSpace(a.agentIdentityPrompt()); id != "" {
		parts = append(parts, id)
	}
	if task := strings.TrimSpace(a.Cfg.AgentInstructions); task != "" {
		parts = append(parts, "Your task:\n"+task)
	}
	if where := strings.TrimSpace(a.workspacePrompt()); where != "" {
		parts = append(parts, where)
	}
	if ch := strings.TrimSpace(a.agentToolPrompt()); ch != "" {
		parts = append(parts, ch)
	}
	if agents := strings.TrimSpace(a.agentsMarkdownBlock()); agents != "" {
		parts = append(parts, agents)
	}
	if rules := strings.TrimSpace(pluginRulesText()); rules != "" {
		parts = append(parts, rules)
	}
	if cat := strings.TrimSpace(a.enabledSkillsCatalog()); cat != "" {
		parts = append(parts, cat)
	}
	work := strings.TrimSuffix(sharedWorkInstructions(), "The user controls the PTY directly. ")
	parts = append(parts, "How to use tools:\n"+strings.TrimSpace(work))
	return copiedCommandRule + strings.Join(parts, "\n\n")
}

// syncInstanceWorkspace reloads the saved workspace grant into the running worker.
func (a *Agent) syncInstanceWorkspace() {
	if a == nil {
		return
	}
	id := strings.TrimSpace(a.Cfg.AgentInstanceID)
	if id == "" {
		return
	}
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		return
	}
	a.Cfg.AllowedWorkspaces = append([]string(nil), m.Workspaces...)
	cur := strings.TrimSpace(m.CurrentWorkspace)
	if cur == "" || !agentInstanceAllowsWorkspace(m, cur) {
		if len(m.Workspaces) == 0 {
			return
		}
		cur = m.Workspaces[0]
		m.CurrentWorkspace = cur
		_ = writeAgentInstanceMeta(m)
	}
	if cur == a.Cfg.WorkspaceID {
		return
	}
	meta, err := readWorkspaceMeta(cur)
	if err != nil {
		return
	}
	a.Cfg.WorkspaceID = cur
	a.Cfg.WorkspaceRoot = meta.Root
	a.resetThreadDir(meta.Root)
}

// setAgentInstanceAccess saves workspaces and an optional narrower tool set.
// A nil tools pointer means the instance follows the definition.
// A set equal to the definition is stored as follow. A tool the definition
// does not grant is rejected.
func setAgentInstanceAccess(id string, workspaces []string, tools *[]string) (AgentInstanceMeta, error) {
	m, err := readAgentInstanceMeta(id)
	if err != nil {
		return AgentInstanceMeta{}, err
	}
	clean := make([]string, 0, len(workspaces))
	seen := map[string]bool{}
	for _, w := range workspaces {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] {
			continue
		}
		if _, err := readWorkspaceMeta(w); err != nil {
			return AgentInstanceMeta{}, fmt.Errorf("unknown workspace %q", w)
		}
		seen[w] = true
		clean = append(clean, w)
	}
	if len(clean) == 0 {
		return AgentInstanceMeta{}, fmt.Errorf("choose at least one workspace")
	}
	if tools != nil {
		rec, err := recipeForInstance(m)
		if err != nil {
			return AgentInstanceMeta{}, err
		}
		next, err := cleanToolNames(*tools)
		if err != nil {
			return AgentInstanceMeta{}, err
		}
		allowed := recipeToolNames(rec)
		defTools := rec.Tools
		if rec.ID == "" {
			defTools = nil
		}
		for _, n := range next {
			if !definitionAllowsName(defTools, n) {
				return AgentInstanceMeta{}, fmt.Errorf("tool %q is not on the definition", n)
			}
		}
		if sameToolSet(next, allowed) {
			m.Tools = nil
		} else {
			m.Tools = &next
		}
	} else {
		m.Tools = nil
	}
	m.Workspaces = clean
	if !agentInstanceAllowsWorkspace(m, m.CurrentWorkspace) {
		m.CurrentWorkspace = clean[0]
	}
	if err := writeAgentInstanceMeta(m); err != nil {
		return AgentInstanceMeta{}, err
	}
	return m, nil
}

func agentInstanceDisplayName(id string) string {
	id = strings.TrimSpace(id)
	m, err := readAgentInstanceMeta(id)
	if err != nil || strings.TrimSpace(m.Name) == "" {
		if id == "" {
			return "agent"
		}
		return id
	}
	return strings.TrimSpace(m.Name)
}

func formatPeerUserText(name, text string) string {
	return "[From " + strings.TrimSpace(name) + "] " + trimChatText(text)
}

func parsePeerUserText(s string) (name, body string, ok bool) {
	const prefix = "[From "
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(s, prefix)
	i := strings.Index(rest, "] ")
	if i <= 0 {
		return "", "", false
	}
	name = strings.TrimSuffix(strings.TrimSpace(rest[:i]), " via message_agent")
	body = strings.TrimSpace(rest[i+2:])
	if name == "" || body == "" {
		return "", "", false
	}
	return name, body, true
}

func peerSentItem(peerName, text string) map[string]any {
	return map[string]any{
		"type":      "keimling_peer",
		"direction": "sent",
		"peer":      peerName,
		"text":      text,
	}
}

func (a *Agent) recordPeerSent(peerName, text string) {
	peerName = strings.TrimSpace(peerName)
	text = trimChatText(text)
	if a == nil || peerName == "" || text == "" {
		return
	}
	shown, files := splitChatFiles(text)
	sentOut := map[string]any{
		"role": "peer",
		"name": "To " + peerName,
		"text": strings.TrimSpace(shown),
	}
	if names := chatFileNames(files); len(names) > 0 {
		sentOut["files"] = names
	}
	a.emitJSON("message", sentOut)
	if a.Journal == nil {
		return
	}
	_ = a.add(peerSentItem(peerName, text))
}
