package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// chatRef is a read-only name for a chat: chat:<workspace>/<thread> for a
// workspace thread, delegate:<id> for a delegate transcript, or
// agent:<instance-id> for an agent instance.
func chatRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	return strings.HasPrefix(ref, "chat:") || strings.HasPrefix(ref, "agent:") || strings.HasPrefix(ref, "delegate:")
}

func delegatesRoot() string {
	return filepath.Join(dataHome(), "keimling", "delegates")
}

func delegateJournalPath(id string) string {
	return filepath.Join(delegatesRoot(), id+".jsonl")
}

// delegateRefID parses delegate:<id>. Ids come from newStampedID, so anything
// with a slash or dot is refused before it becomes a file path.
func delegateRefID(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "delegate:") {
		return "", false
	}
	id := strings.TrimSpace(strings.TrimPrefix(ref, "delegate:"))
	if id == "" {
		return "", false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return "", false
		}
	}
	return id, true
}

func agentRefID(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "agent:") {
		return "", false
	}
	id := strings.TrimSpace(strings.TrimPrefix(ref, "agent:"))
	return id, id != ""
}

func resolveChatJournal(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "delegate:") {
		id, ok := delegateRefID(ref)
		if !ok {
			return "", fmt.Errorf("delegate reference needs an id, like delegate:<id>")
		}
		path := delegateJournalPath(id)
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("delegate %s has no journal", id)
		}
		return path, nil
	}
	if strings.HasPrefix(ref, "agent:") {
		id, ok := agentRefID(ref)
		if !ok {
			return "", fmt.Errorf("agent reference needs an instance id, like agent:<id>")
		}
		inst, err := readAgentInstanceMeta(id)
		if err != nil {
			return "", err
		}
		path := agentInstanceSessionPath(inst.ID)
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("agent %s has no journal", inst.ID)
		}
		return path, nil
	}
	body := strings.TrimSpace(strings.TrimPrefix(ref, "chat:"))
	wsName, threadName, ok := strings.Cut(body, "/")
	wsName, threadName = strings.TrimSpace(wsName), strings.TrimSpace(threadName)
	if !ok || wsName == "" || threadName == "" {
		return "", fmt.Errorf("chat reference needs a workspace and a thread, like chat:keimling/Review")
	}
	ws, err := matchWorkspace(wsName)
	if err != nil {
		return "", err
	}
	th, err := matchThread(ws, threadName)
	if err != nil {
		return "", err
	}
	path := threadSessionPath(ws.ID, th.ID)
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("chat %s/%s has no journal", ws.Name, th.Title)
	}
	return path, nil
}

func matchWorkspace(name string) (WorkspaceMeta, error) {
	all, err := allWorkspaceMetas()
	if err != nil {
		return WorkspaceMeta{}, err
	}
	var byID, byName []WorkspaceMeta
	for _, m := range all {
		if m.ID == name {
			byID = append(byID, m)
		}
		if strings.EqualFold(m.Name, name) {
			byName = append(byName, m)
		}
	}
	if len(byID) == 1 {
		return byID[0], nil
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		return WorkspaceMeta{}, fmt.Errorf("workspace %q matches %s", name, workspaceChoices(byName))
	}
	return WorkspaceMeta{}, fmt.Errorf("unknown workspace %q; workspaces: %s", name, workspaceChoices(all))
}

func matchThread(ws WorkspaceMeta, name string) (ThreadMeta, error) {
	list, err := listThreads(ws.ID)
	if err != nil {
		return ThreadMeta{}, err
	}
	var byID, byTitle []ThreadMeta
	for _, th := range list {
		if th.ID == name {
			byID = append(byID, th)
		}
		if strings.EqualFold(th.Title, name) {
			byTitle = append(byTitle, th)
		}
	}
	if len(byID) == 1 {
		return byID[0], nil
	}
	if len(byTitle) == 1 {
		return byTitle[0], nil
	}
	if len(byTitle) > 1 {
		return ThreadMeta{}, fmt.Errorf("thread %q in %s matches %s", name, ws.Name, threadChoices(byTitle))
	}
	return ThreadMeta{}, fmt.Errorf("unknown thread %q in %s; threads: %s", name, ws.Name, threadChoices(list))
}

func allWorkspaceMetas() ([]WorkspaceMeta, error) {
	entries, err := os.ReadDir(workspacesRoot())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no workspaces")
		}
		return nil, err
	}
	var out []WorkspaceMeta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := readWorkspaceMeta(e.Name())
		if err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func workspaceChoices(list []WorkspaceMeta) string {
	if len(list) == 0 {
		return "(none)"
	}
	parts := make([]string, 0, len(list))
	for _, m := range list {
		parts = append(parts, m.Name+" ("+m.ID+")")
	}
	return strings.Join(parts, ", ")
}

func threadChoices(list []ThreadMeta) string {
	if len(list) == 0 {
		return "(none)"
	}
	parts := make([]string, 0, len(list))
	for _, th := range list {
		parts = append(parts, th.Title+" ("+th.ID+")")
	}
	return strings.Join(parts, ", ")
}

// chatRecordPath is a file inside a workspace thread directory, including the
// journal and the files beside it.
func chatRecordPath(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(workspacesRoot()), abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	return len(parts) >= 2 && parts[1] == "threads"
}

func showChatPath(body, real, label string) string {
	if label == "" || label == real {
		return body
	}
	prefix := "path: " + real
	if strings.HasPrefix(body, prefix) {
		return "path: " + label + strings.TrimPrefix(body, prefix)
	}
	return body
}
