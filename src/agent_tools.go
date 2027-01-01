package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func (a *Agent) credentialToolDefs() []map[string]any {
	return []map[string]any{
		toolDef("list_credentials", "List Keimling vault credentials allowed for a tool. Returns metadata only (never secrets). Pass the exact tool name (e.g. exec or mcp__server__tool). For exec, use placeholders {{keimling:<id>}} in the command; inject_env names come from the vault; type ssh_key uses an ephemeral ssh-agent.", map[string]any{"tool": map[string]any{"type": "string", "description": "Tool name to list credentials for"}}, "tool"),
	}
}

func (a *Agent) listCredentialsTool(argsJSON string) string {
	var x struct {
		Tool string `json:"tool"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "list_credentials error: " + err.Error()
	}
	if a == nil || a.Credentials == nil {
		return "list_credentials error: vault unavailable"
	}
	list, err := a.Credentials.ListForTool(x.Tool)
	if err != nil {
		return "list_credentials error: " + err.Error()
	}
	b, err := json.Marshal(map[string]any{"credentials": list})
	if err != nil {
		return "list_credentials error: " + err.Error()
	}
	return string(b)
}

// chatExtraTools is the extra tool list on a chat request: loaded MCP tools,
// the credential tool, and agent tools. The context view uses the same list.
// Workspace tools (create_workspace, remove_workspace) are offered to every
// caller; the instance grant decides whether an agent may run them.
func (a *Agent) chatExtraTools() []map[string]any {
	if a == nil {
		return nil
	}
	extra := append(a.mcpToolDefs(), a.credentialToolDefs()...)
	extra = append(extra, traceToolDefs()...)
	extra = append(extra, a.agentExtraTools()...)
	extra = append(extra, workspaceToolDefs()...)
	extra = append(extra, a.hostAPIToolDef())
	if !a.Cfg.SkillsOff {
		extra = append(extra, skillMarketToolDefs()...)
	}
	return append(extra, findToolsDef())
}

func (a *Agent) agentExtraTools() []map[string]any {
	if a == nil {
		return nil
	}
	var tools []map[string]any
	if strings.TrimSpace(a.Cfg.AgentInstanceID) != "" {
		tools = append(tools, escalationToolDefs()...)
		tools = append(tools, toolDef("change_workspace", "Switch this agent instance to another allowed workspace (like cd). workspace_id must be in the instance ACL.", map[string]any{"workspace_id": map[string]any{"type": "string", "description": "Workspace id from the instance ACL"}}, "workspace_id"))
	}
	if place, ok := a.watchPlace(); ok && (!place.threadPlace() || a.Cfg.WatchesLive) {
		tools = append(tools, watchToolDefs()...)
	}
	if strings.TrimSpace(a.Cfg.AgentInstanceID) != "" {
		tools = append(tools,
			toolDef("list_agents", "List other agent instances you can address: those in your workspaces, your team members, the ones you started, and the instance that started you. Pass one of those instance_id values to message_agent. Never pass your own id. You cannot add contacts yourself. A thread_id from an incoming message is also a valid message_agent target.", map[string]any{"unused": map[string]any{"type": "string", "description": "Pass empty string"}}, "unused"),
			toolDef("message_agent", "Send a text message to one recipient. instance_id is another agent's instance id from list_agents, or the thread_id copied exactly from an incoming line that arrived via message_agent. Do not add a prefix such as agent-. Never pass your own id. Never write a line that starts with a square bracket in this chat; that shape is only a message you receive. text must stand alone: the recipient does not see your chat, watches, or recent events. Writing in this chat does not deliver it. A line marked via message_agent is answered with this tool, not with assistant text. If another agent asked you for something, the answer goes back to that agent. Do not tell them to deliver it to the user. The user sets which agents may contact each other. A thread in a workspace this agent may use can be addressed without that contact list.", map[string]any{"instance_id": map[string]any{"type": "string", "description": "The other agent's instance id, or a thread_id copied exactly. Not your own id. Do not add a prefix."}, "text": map[string]any{"type": "string", "description": "Only the message for that recipient. When answering, this is your answer, not a copy of what they sent. Not a sender line. A reply goes back to the sender, not to the user."}}, "instance_id", "text"),
		)
	} else if strings.TrimSpace(a.Cfg.WorkspaceID) != "" {
		tools = append(tools, threadAgentTools()...)
	}
	return tools
}

func threadAgentTools() []map[string]any {
	return []map[string]any{
		toolDef("list_agents", "List the agent instances you can address: those in your workspaces and the ones you started and the instance that started you. Items you started carry relation=child, your spawner carries relation=parent. Pass an instance_id to message_agent, stop_agent, or delete_agent.", map[string]any{"unused": map[string]any{"type": "string", "description": "Pass empty string"}}, "unused"),
		toolDef("message_agent", "Send text to an agent instance in this workspace. instance_id is an id or a unique name from list_agents. The instance is woken and can reply to this thread.", map[string]any{"instance_id": map[string]any{"type": "string", "description": "Instance id or unique name from list_agents."}, "text": map[string]any{"type": "string", "description": "The message for that instance."}}, "instance_id", "text"),
		toolDef("stop_agent", "Stop an agent instance you control: one you started or one in your workspace. Its run ends and it does not wake again until it is messaged. The instance and its watches stay.", map[string]any{"instance_id": map[string]any{"type": "string", "description": "Instance id or unique name from list_agents."}}, "instance_id"),
		toolDef("delete_agent", "Delete an agent instance you control: one you started or one in your workspace. The definition stays. The user confirms this.", map[string]any{"instance_id": map[string]any{"type": "string", "description": "Instance id or unique name from list_agents."}}, "instance_id"),
	}
}

func (a *Agent) changeWorkspace(argsJSON string) string {
	if strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return "change_workspace error: only available on agent instances"
	}
	var x struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &x); err != nil || strings.TrimSpace(x.WorkspaceID) == "" {
		return "change_workspace error: workspace_id required"
	}
	id := strings.TrimSpace(x.WorkspaceID)
	self, err := readAgentInstanceMeta(a.Cfg.AgentInstanceID)
	if err != nil {
		return "change_workspace error: " + err.Error()
	}
	a.Cfg.AllowedWorkspaces = append([]string(nil), self.Workspaces...)
	if !agentInstanceAllowsWorkspace(self, id) {
		return "change_workspace error: workspace not in ACL"
	}
	meta, err := readOpenWorkspaceMeta(id)
	if err != nil {
		return "change_workspace error: " + err.Error()
	}
	if err := setAgentInstanceWorkspace(a.Cfg.AgentInstanceID, id); err != nil {
		return "change_workspace error: " + err.Error()
	}
	a.Cfg.WorkspaceID = id
	a.Cfg.WorkspaceRoot = meta.Root
	// Project skills belong to the workspace, so the catalog follows the move.
	a.refreshSkills()
	a.resetThreadDir(meta.Root)
	a.println("\033[36m▣ Workspace\033[0m " + meta.Name + " → " + meta.Root)
	return fmt.Sprintf("changed workspace to %s (%s)", id, meta.Root)
}

func (a *Agent) listAgentsTool(_ string) string {
	if strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return a.listWorkspaceAgents()
	}
	self, err := readAgentInstanceMeta(a.Cfg.AgentInstanceID)
	if err != nil {
		return "list_agents error: " + err.Error()
	}
	all, err := listAgentInstances()
	if err != nil {
		return "list_agents error: " + err.Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s. Your instance id is %s. Do not pass your own id to message_agent.\n", self.Name, self.ID)
	fmt.Fprintf(&b, "Pass one of these instance_id values:\n")
	for _, m := range all {
		if m.ID == self.ID {
			continue
		}
		share := false
		for _, w := range m.Workspaces {
			if agentInstanceAllowsWorkspace(self, w) {
				share = true
				break
			}
		}
		peer := agentsMayContact(self, m)
		if !share && !peer {
			continue
		}
		team := ""
		if strings.TrimSpace(m.TeamID) != "" {
			team = " team_id=" + strings.TrimSpace(m.TeamID)
		}
		fmt.Fprintf(&b, "- instance_id=%s name=%q peer_allowed=%v shared_workspace=%v%s\n", m.ID, m.Name, peer, share, team)
	}
	return strings.TrimSpace(b.String())
}

func (a *Agent) allowPeer(string) string {
	if strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return "allow_peer error: only available on agent instances"
	}
	return "allow_peer error: the user sets contacts in Manage agents"
}

func (a *Agent) messageAgent(argsJSON string) string {
	return a.messageAgentCtx(context.Background(), argsJSON)
}

func (a *Agent) messageAgentCtx(ctx context.Context, argsJSON string) string {
	if strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
		return a.messageAgentFromThread(argsJSON)
	}
	var x struct {
		InstanceID string `json:"instance_id"`
		Text       string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &x); err != nil {
		return "message_agent error: invalid arguments"
	}
	target := strings.TrimSpace(x.InstanceID)
	text := strings.TrimSpace(x.Text)
	if target == "" || text == "" {
		return "message_agent error: instance_id and text required"
	}
	self, err := readAgentInstanceMeta(a.Cfg.AgentInstanceID)
	if err != nil {
		return "message_agent error: " + err.Error()
	}
	if wsID, threadID, title, ok := resolveThreadAddress(self, target); ok {
		return a.deliverThreadMessage(self, wsID, threadID, title, text)
	}
	targetMeta, err := resolveAgentInstance(target)
	if err != nil && strings.HasPrefix(target, "agent-") {
		if wsID, threadID, title, ok := resolveThreadAddress(self, strings.TrimPrefix(target, "agent-")); ok {
			return a.deliverThreadMessage(self, wsID, threadID, title, text)
		}
	}
	if err != nil {
		return "message_agent error: unknown agent or thread"
	}
	if targetMeta.ID == self.ID {
		return "message_agent error: instance_id is this agent (" + self.Name + "). Pass the other agent's instance_id from list_agents, or a thread_id."
	}
	if !agentsMayContact(self, targetMeta) {
		return "message_agent error: the user has not allowed contact with " + targetMeta.Name + " (" + targetMeta.ID + ")"
	}
	target = targetMeta.ID
	name := agentInstanceDisplayName(target)
	if gatewayInspect(self.ID, target) {
		id, ch, err := holdGatewayMessage(self.ID, self.Name, target, name, text)
		if err != nil {
			return "message_agent error: " + err.Error()
		}
		status, err := waitGatewayDecision(ctx, id, ch)
		if err != nil {
			return "message_agent error: " + err.Error()
		}
		if status != "approved" {
			return "message_agent error: the user blocked this message to " + name
		}
		a.recordPeerSent(name, text)
		return fmt.Sprintf("Sent to %s: %s", name, text)
	}
	if err := enqueueAgentMessage(target, text, a.Cfg.AgentInstanceID, "peer"); err != nil {
		return "message_agent error: " + err.Error()
	}
	a.recordPeerSent(name, text)
	return fmt.Sprintf("Sent to %s: %s", name, text)
}

// agentChildren returns the instances this one spawned, in any workspace.
func agentChildren(selfID string) []AgentInstanceMeta {
	selfID = strings.TrimSpace(selfID)
	if selfID == "" {
		return nil
	}
	all, err := listAgentInstances()
	if err != nil {
		return nil
	}
	out := make([]AgentInstanceMeta, 0, 2)
	for _, m := range all {
		if m.Spawner == selfID {
			out = append(out, m)
		}
	}
	return out
}

func hasWorkspace(m AgentInstanceMeta, ws string) bool {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return false
	}
	for _, one := range m.Workspaces {
		if one == ws {
			return true
		}
	}
	return false
}

func sharesAWorkspace(a, b AgentInstanceMeta) bool {
	for _, ws := range a.Workspaces {
		if hasWorkspace(b, ws) {
			return true
		}
	}
	return false
}

// agentPool is what this caller may address: the instances of its workspaces,
// the instances it started, and (unless only control targets are wanted) the
// instance that started it.
func (a *Agent) agentPool(self AgentInstanceMeta, withParent bool) ([]AgentInstanceMeta, error) {
	seen := map[string]bool{}
	pool := make([]AgentInstanceMeta, 0, 8)
	add := func(m AgentInstanceMeta) {
		if m.ID == "" || seen[m.ID] {
			return
		}
		seen[m.ID] = true
		pool = append(pool, m)
	}
	for _, ws := range self.Workspaces {
		all, err := listAgentInstancesForWorkspace(ws)
		if err != nil {
			return nil, err
		}
		for _, m := range all {
			add(m)
		}
	}
	for _, m := range agentChildren(self.ID) {
		add(m)
	}
	if all, err := listAgentInstances(); err == nil {
		for _, m := range all {
			if sameAgentTeam(self, m) {
				add(m)
			}
		}
	}
	if withParent && strings.TrimSpace(self.Spawner) != "" {
		if parent, err := readAgentInstanceMeta(self.Spawner); err == nil {
			add(parent)
		}
	}
	return pool, nil
}

// listWorkspaceAgents lists the instances this caller can address. A spawner
// also sees what it started, even when that instance works elsewhere.
func (a *Agent) listWorkspaceAgents() string {
	if a == nil {
		return "list_agents error: no workspace"
	}
	selfID := strings.TrimSpace(a.Cfg.AgentInstanceID)
	var pool []AgentInstanceMeta
	relation := map[string]string{}
	if selfID != "" {
		self, err := readAgentInstanceMeta(selfID)
		if err != nil {
			return "list_agents error: " + err.Error()
		}
		pool, err = a.agentPool(self, true)
		if err != nil {
			return "list_agents error: " + err.Error()
		}
		for _, m := range pool {
			switch {
			case m.Spawner == selfID:
				relation[m.ID] = "child"
			case m.ID == self.Spawner:
				relation[m.ID] = "parent"
			}
		}
	} else {
		ws := strings.TrimSpace(a.Cfg.WorkspaceID)
		if ws == "" {
			return "list_agents error: no workspace"
		}
		all, err := listAgentInstancesForWorkspace(ws)
		if err != nil {
			return "list_agents error: " + err.Error()
		}
		pool = all
	}
	if len(pool) == 0 {
		return "no agent instances reachable from here"
	}
	var b strings.Builder
	b.WriteString("Pass one of these instance_id values:\n")
	for _, m := range pool {
		line := fmt.Sprintf("- instance_id=%s name=%q", m.ID, m.Name)
		if rel := relation[m.ID]; rel != "" {
			line += " relation=" + rel
		}
		if tid := strings.TrimSpace(m.TeamID); tid != "" {
			line += " team_id=" + tid
		}
		fmt.Fprintln(&b, line)
	}
	return strings.TrimSpace(b.String())
}

// resolveAgentRef finds one instance the caller may address, by id or unique
// name. The pool covers the caller's workspaces, the instances it started and
// its own spawner.
func (a *Agent) resolveAgentRef(ref string) (AgentInstanceMeta, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AgentInstanceMeta{}, fmt.Errorf("instance_id required")
	}
	selfID := strings.TrimSpace(a.Cfg.AgentInstanceID)
	var pool []AgentInstanceMeta
	if selfID != "" {
		self, err := readAgentInstanceMeta(selfID)
		if err != nil {
			return AgentInstanceMeta{}, err
		}
		if pool, err = a.agentPool(self, true); err != nil {
			return AgentInstanceMeta{}, err
		}
	} else {
		ws := strings.TrimSpace(a.Cfg.WorkspaceID)
		if ws == "" {
			return AgentInstanceMeta{}, fmt.Errorf("no workspace")
		}
		all, err := listAgentInstancesForWorkspace(ws)
		if err != nil {
			return AgentInstanceMeta{}, err
		}
		pool = all
	}
	var byName []AgentInstanceMeta
	for _, m := range pool {
		if m.ID == ref {
			return m, nil
		}
		if strings.EqualFold(m.Name, ref) {
			byName = append(byName, m)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		return AgentInstanceMeta{}, fmt.Errorf("agent %q matches more than one instance", ref)
	}
	return AgentInstanceMeta{}, fmt.Errorf("unknown agent %q", ref)
}

func (a *Agent) messageAgentFromThread(argsJSON string) string {
	if a == nil || strings.TrimSpace(a.Cfg.WorkspaceID) == "" || !isWorkspaceThreadID(a.Cfg.ThreadID) {
		return "message_agent error: only available in a workspace thread"
	}
	var x struct {
		InstanceID string `json:"instance_id"`
		Text       string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &x); err != nil {
		return "message_agent error: invalid arguments"
	}
	text := strings.TrimSpace(x.Text)
	if text == "" {
		return "message_agent error: instance_id and text required"
	}
	meta, err := a.resolveAgentRef(x.InstanceID)
	if err != nil {
		return "message_agent error: " + err.Error()
	}
	return a.deliverThreadToAgent(meta, text)
}

func (a *Agent) deliverThreadToAgent(meta AgentInstanceMeta, text string) string {
	thread := strings.TrimSpace(a.Cfg.ThreadID)
	ws := strings.TrimSpace(a.Cfg.WorkspaceID)
	fromName := thread
	if tm, err := readThreadMeta(ws, thread); err == nil && strings.TrimSpace(tm.Title) != "" {
		fromName = strings.TrimSpace(tm.Title)
	}
	payload := map[string]string{"id": meta.ID, "text": text, "from": thread, "from_name": fromName, "workspace": ws, "kind": "thread"}
	if _, _, err := a.postHostJSON("/api/agents/instances/message", payload); err == nil {
		return fmt.Sprintf("Sent to %s: %s", meta.Name, text)
	} else if !errors.Is(err, errNoHost) {
		return "message_agent error: " + err.Error()
	}
	_ = setAgentWakesHeld(meta.ID, false)
	if err := enqueueAgentQueueItem(meta.ID, AgentQueueItem{Text: text, From: thread, FromName: fromName, Workspace: ws, Kind: "thread"}); err != nil {
		return "message_agent error: " + err.Error()
	}
	return fmt.Sprintf("Sent to %s: %s", meta.Name, text)
}

func (a *Agent) stopAgentTool(argsJSON string) string {
	meta, err := a.controllableAgentArg(argsJSON, "stop_agent")
	if err != nil {
		return err.Error()
	}
	if _, _, err := a.postHostJSON("/api/agents/instances/stop", map[string]string{"id": meta.ID}); err == nil {
		return "stopped " + meta.Name
	} else if !errors.Is(err, errNoHost) {
		return "stop_agent error: " + err.Error()
	}
	if err := setAgentWakesHeld(meta.ID, true); err != nil {
		return "stop_agent error: " + err.Error()
	}
	return "stopped " + meta.Name
}

func (a *Agent) deleteAgentTool(argsJSON string) string {
	meta, err := a.controllableAgentArg(argsJSON, "delete_agent")
	if err != nil {
		return err.Error()
	}
	if _, _, err := a.postHostJSON("/api/agents/instances/delete", map[string]string{"id": meta.ID}); err == nil {
		return "deleted " + meta.Name
	} else if !errors.Is(err, errNoHost) {
		return "delete_agent error: " + err.Error()
	}
	if err := deleteAgentInstance(meta.ID); err != nil {
		return "delete_agent error: " + err.Error()
	}
	pruneMissingWorkspaces(nil)
	return "deleted " + meta.Name
}

// controllableAgentArg resolves an instance this caller may stop or delete:
// one it started, or one that shares a workspace with it. A workspace thread
// controls what its workspace lists.
func (a *Agent) controllableAgentArg(argsJSON, tool string) (AgentInstanceMeta, error) {
	if a == nil {
		return AgentInstanceMeta{}, fmt.Errorf("%s error: not available here", tool)
	}
	var x struct {
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &x); err != nil {
		return AgentInstanceMeta{}, fmt.Errorf("%s error: invalid arguments", tool)
	}
	selfID := strings.TrimSpace(a.Cfg.AgentInstanceID)
	if selfID == "" && !isWorkspaceThreadID(a.Cfg.ThreadID) {
		return AgentInstanceMeta{}, fmt.Errorf("%s error: only available in a workspace thread or on an agent instance", tool)
	}
	meta, err := a.resolveAgentRef(x.InstanceID)
	if err != nil {
		return AgentInstanceMeta{}, fmt.Errorf("%s error: %s", tool, err.Error())
	}
	if selfID == "" {
		return meta, nil
	}
	self, err := readAgentInstanceMeta(selfID)
	if err != nil {
		return AgentInstanceMeta{}, fmt.Errorf("%s error: %s", tool, err.Error())
	}
	// Everyone who may talk to an instance (including a team member), or work
	// beside it in the same workspace, may stop and delete it. In the team that
	// means the dispatcher creates the developers and the optimizer removes them
	// after reading their chats; both reach them, so both may.
	if meta.Spawner == selfID || meta.ID == self.Spawner || agentsMayContact(self, meta) || sharesAWorkspace(self, meta) {
		return meta, nil
	}
	return AgentInstanceMeta{}, fmt.Errorf("%s error: %s is out of reach: not a contact, not a team member, and not in your workspace", tool, meta.Name)
}

func (a *Agent) deliverThreadMessage(self AgentInstanceMeta, workspaceID, threadID, title, text string) string {
	if err := a.deliverAgentTextToThread(self, workspaceID, threadID, text); err != nil {
		return "message_agent error: " + err.Error()
	}
	a.recordPeerSent(title, text)
	return fmt.Sprintf("Sent to thread %s: %s", title, text)
}

func resolveThreadAddress(self AgentInstanceMeta, ref string) (workspaceID, threadID, title string, ok bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", "", false
	}
	seen := map[string]bool{}
	workspaces := append([]string{}, self.Workspaces...)
	if cur := strings.TrimSpace(self.CurrentWorkspace); cur != "" {
		workspaces = append(workspaces, cur)
	}
	for _, ws := range workspaces {
		ws = strings.TrimSpace(ws)
		if ws == "" || seen[ws] {
			continue
		}
		seen[ws] = true
		st, err := os.Stat(threadDir(ws, ref))
		if err != nil || !st.IsDir() {
			continue
		}
		title = ref
		if meta, err := readThreadMeta(ws, ref); err == nil && strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		return ws, ref, title, true
	}
	return "", "", "", false
}

func (a *Agent) deliverAgentTextToThread(from AgentInstanceMeta, workspaceID, threadID, text string) error {
	name := strings.TrimSpace(from.Name)
	if name == "" {
		name = from.ID
	}
	if a.postThreadDeliver(workspaceID, threadID, name, from.ID, text) == nil {
		return nil
	}
	return appendSessionItem(threadSessionPath(workspaceID, threadID), map[string]any{
		"type":      "keimling_peer",
		"direction": "received",
		"peer":      name,
		"text":      text,
	})
}

// postThreadDeliver delivers a message to a workspace thread through the host.
// It authenticates with this caller's own credential, not the host secret.
func (a *Agent) postThreadDeliver(workspaceID, threadID, fromName, fromID, text string) error {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("KEIMLING_HOST")), "/")
	var token string
	if a != nil {
		if base == "" {
			base = strings.TrimRight(strings.TrimSpace(a.HostURL), "/")
		}
		token = strings.TrimSpace(a.HostToken)
	}
	if base == "" || token == "" {
		return fmt.Errorf("no host")
	}
	body, err := json.Marshal(map[string]string{
		"workspace_id": workspaceID,
		"thread_id":    threadID,
		"from_name":    fromName,
		"from_id":      fromID,
		"text":         text,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/threads/deliver", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(agentTokenHeader, token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("deliver HTTP %d", res.StatusCode)
	}
	return nil
}
