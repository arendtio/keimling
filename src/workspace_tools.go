package main

import (
	"fmt"
	"strings"
)

// workspaceToolDefs registers and removes workspaces from the chat. Creating is
// git-free on purpose: no init, no worktree, the folder must already exist.
func workspaceToolDefs() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return []map[string]any{
		toolDef("create_workspace", "Register an existing folder as a workspace and set its instructions. No git, no worktree: the folder must already exist.", map[string]any{
			"root":         str("Absolute path of an existing folder"),
			"name":         str("Name shown in the menu; empty keeps the folder name"),
			"instructions": str("Text for every thread in this workspace; empty leaves it unchanged"),
		}, "root", "name", "instructions"),
		toolDef("remove_workspace", "Take a workspace out of Keimling: it leaves the menu, its agents and watches stop, and every file on disk stays. Opening the folder again restores it.", map[string]any{
			"id": str("Workspace id"),
		}, "id"),
	}
}

func (a *Agent) createWorkspaceTool(argsJSON string) string {
	var x struct {
		Root         string `json:"root"`
		Name         string `json:"name"`
		Instructions string `json:"instructions"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "create_workspace error: " + err.Error()
	}
	ws, err := ensureWorkspaceNamed(x.Root, x.Name)
	if err != nil {
		return "create_workspace error: " + err.Error()
	}
	if strings.TrimSpace(x.Instructions) != "" {
		if ws, err = setWorkspaceInstructions(ws.ID, x.Instructions); err != nil {
			return "create_workspace error: " + err.Error()
		}
	}
	return fmt.Sprintf("workspace %s (%s) at %s", ws.Name, ws.ID, ws.Root)
}

func (a *Agent) removeWorkspaceTool(argsJSON string) string {
	var x struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "remove_workspace error: " + err.Error()
	}
	id := strings.TrimSpace(x.ID)
	if a != nil && id != "" && id == strings.TrimSpace(a.Cfg.WorkspaceID) {
		return "remove_workspace error: switch to another workspace before removing this one"
	}
	if err := hideWorkspace(id); err != nil {
		return "remove_workspace error: " + err.Error()
	}
	stopped := stopWorkspaceActivity(id)
	if len(stopped) == 0 {
		return "removed " + id + " from the menu; files stay"
	}
	return "removed " + id + " from the menu; files stay; stopped " + strings.Join(stopped, ", ")
}

// stopWorkspaceActivity ends every watch of the workspace chats, moves the
// agents that work there to another allowed workspace, and holds their wakes.
// Files and journals stay.
func stopWorkspaceActivity(workspaceID string) []string {
	for _, th := range threadsWithWatches(workspaceID) {
		stopThreadWatches(workspaceID, th)
	}
	var stopped []string
	all, err := listAgentInstances()
	if err != nil {
		return stopped
	}
	for _, m := range all {
		if !agentInstanceAllowsWorkspace(m, workspaceID) && m.CurrentWorkspace != workspaceID {
			continue
		}
		stopInstanceWatches(m.ID)
		if m.CurrentWorkspace == workspaceID {
			m.CurrentWorkspace = ""
			for _, id := range m.Workspaces {
				if id != workspaceID {
					m.CurrentWorkspace = id
					break
				}
			}
			_ = writeAgentInstanceMeta(m)
		}
		if err := setAgentWakesHeld(m.ID, true); err != nil {
			continue
		}
		stopped = append(stopped, m.Name)
	}
	return stopped
}
