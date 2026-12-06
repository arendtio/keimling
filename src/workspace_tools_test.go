package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCreateWorkspaceToolGitFree(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root := t.TempDir()
	a := &Agent{}
	got := a.createWorkspaceTool(`{"root":` + strconv.Quote(root) + `,"name":"Demo","instructions":"be brief"}`)
	if !strings.Contains(got, "Demo") {
		t.Fatalf("create: %q", got)
	}
	ws, err := ensureWorkspaceForRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Name != "Demo" || ws.Instructions != "be brief" {
		t.Fatalf("meta %#v", ws)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !os.IsNotExist(err) {
		t.Fatal("create must not touch git")
	}
	missing := `{"root":` + strconv.Quote(filepath.Join(root, "missing")) + `}`
	if got := a.createWorkspaceTool(missing); !strings.Contains(got, "error") {
		t.Fatalf("missing folder must fail: %q", got)
	}
}

func TestRemoveWorkspaceToolHidesAndStops(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root := t.TempDir()
	marker := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := ensureWorkspaceNamed(root, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	other, err := ensureWorkspaceNamed(t.TempDir(), "Other")
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "does the work")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Worker-1")
	if err != nil {
		t.Fatal(err)
	}
	inst.Workspaces = append(inst.Workspaces, other.ID)
	if err := writeAgentInstanceMeta(inst); err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	a.Cfg.WorkspaceID = ws.ID
	args := `{"id":` + strconv.Quote(ws.ID) + `}`
	if got := a.removeWorkspaceTool(args); !strings.Contains(got, "switch to another workspace") {
		t.Fatalf("own workspace must be refused: %q", got)
	}
	a.Cfg.WorkspaceID = workspaceGlobalID
	if got := a.removeWorkspaceTool(args); !strings.Contains(got, "Worker-1") {
		t.Fatalf("remove: %q", got)
	}
	if m, err := readWorkspaceMeta(ws.ID); err != nil || !m.Hidden {
		t.Fatalf("workspace not hidden: %#v %v", m, err)
	}
	if !agentWakesHeld(inst.ID) {
		t.Fatal("agent in the workspace still wakes")
	}
	if m, err := readAgentInstanceMeta(inst.ID); err != nil || m.CurrentWorkspace != other.ID {
		t.Fatalf("agent stayed in the hidden workspace: %#v %v", m, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("files must stay: %v", err)
	}
	// Hidden means gone until the folder is opened again.
	worker := &Agent{Cfg: Config{AgentInstanceID: inst.ID}}
	if got := worker.changeWorkspace(`{"workspace_id":` + strconv.Quote(ws.ID) + `}`); !strings.Contains(got, "unknown workspace") {
		t.Fatalf("change_workspace must not enter a hidden workspace: %q", got)
	}
	if _, err := createAgentInstance(recipe, ws.ID, "Worker-2"); err == nil {
		t.Fatal("an agent must not start in a hidden workspace")
	}
	if _, err := ensureWorkspaceForRoot(root); err != nil {
		t.Fatal(err)
	}
	if got := worker.changeWorkspace(`{"workspace_id":` + strconv.Quote(ws.ID) + `}`); !strings.Contains(got, "Workspace") {
		t.Fatalf("re-opened workspace must be reachable again: %q", got)
	}
}
