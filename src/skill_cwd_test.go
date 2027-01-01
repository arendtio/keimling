package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeWorkspaceSkill installs one project skill under a workspace root.
func writeWorkspaceSkill(t *testing.T, root, name string) {
	t.Helper()
	writeSkillFixture(t, filepath.Join(root, ".keimling", "skills"), name, "Does "+name+".", "# "+name)
}

// A project skill belongs to the workspace, not to the directory the process
// was started in.
func TestWorkspaceSkillsComeFromTheWorkspaceRoot(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeWorkspaceSkill(t, ws.Root, "demo")

	a := &Agent{Cfg: Config{WorkspaceRoot: ws.Root}}
	if a.ensureSkills().Get("demo") == nil {
		t.Fatalf("workspace skill not found; catalog: %v", a.ensureSkills().List())
	}
}

// Two workspaces in one process keep their skills apart.
func TestAnotherWorkspacesSkillIsNotVisible(t *testing.T) {
	withTempAgentHomes(t)
	wsA, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeWorkspaceSkill(t, wsB.Root, "other")

	a := &Agent{Cfg: Config{WorkspaceRoot: wsA.Root}}
	if a.ensureSkills().Get("other") != nil {
		t.Fatal("workspace A saw workspace B's skill")
	}
	b := &Agent{Cfg: Config{WorkspaceRoot: wsB.Root}}
	if b.ensureSkills().Get("other") == nil {
		t.Fatal("workspace B did not see its own skill")
	}
}

// The workspace agent is built with its workspace, so its catalog carries the
// project skills of that workspace.
func TestRuntimeAgentLoadsWorkspaceSkills(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeWorkspaceSkill(t, ws.Root, "demo")

	agent, cancel, err := openRuntimeAgent(cfgPath, ws.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if agent.Skills == nil || agent.Skills.Get("demo") == nil {
		t.Fatalf("runtime agent has no workspace skill: %v", agent.Skills)
	}
}

// change_workspace moves the agent, so its skills come from the new workspace.
func TestChangeWorkspaceReloadsSkills(t *testing.T) {
	withTempAgentHomes(t)
	wsA, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeWorkspaceSkill(t, wsA.Root, "skill-a")
	writeWorkspaceSkill(t, wsB.Root, "skill-b")

	recipe, err := createAgentRecipe("Rover", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, wsA.ID, "Rover-1")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := readAgentInstanceMeta(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	meta.Workspaces = []string{wsA.ID, wsB.ID}
	if err := writeAgentInstanceMeta(meta); err != nil {
		t.Fatal(err)
	}

	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID, WorkspaceID: wsA.ID, WorkspaceRoot: wsA.Root}}
	if a.ensureSkills().Get("skill-a") == nil {
		t.Fatal("first workspace's skill missing")
	}
	out := a.changeWorkspace(`{"workspace_id":"` + wsB.ID + `"}`)
	if !strings.Contains(out, "changed workspace") {
		t.Fatalf("change: %s", out)
	}
	if a.ensureSkills().Get("skill-b") == nil {
		t.Fatal("skill of the new workspace missing after change_workspace")
	}
	if a.ensureSkills().Get("skill-a") != nil {
		t.Fatal("skill of the old workspace still visible")
	}
}
