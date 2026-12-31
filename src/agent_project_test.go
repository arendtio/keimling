package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRole(t *testing.T, root, role, file string) {
	t.Helper()
	dir := filepath.Join(root, ".agents", role)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, projectAgentFile), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProjectAgentRecipeReadsFrontmatterAndBody(t *testing.T) {
	root := t.TempDir()
	writeRole(t, root, "developer", "---\nname: Developer\nmodel: m-1\nmode: yolo\ntools:\n  - exec\n  - read_file\npeers:\n  - refiner\n---\n\nYou write the code.\nSecond line.\n")

	r, err := readProjectAgentRecipe(root, "developer")
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "developer" || r.Name != "Developer" || r.Model != "m-1" || r.Mode != "yolo" {
		t.Fatalf("%#v", r)
	}
	if r.Tools == nil || len(*r.Tools) != 2 || (*r.Tools)[0] != "exec" {
		t.Fatalf("tools %#v", r.Tools)
	}
	if !strings.Contains(r.Instructions, "You write the code.") || strings.Contains(r.Instructions, "---") {
		t.Fatalf("body %q", r.Instructions)
	}
	if len(r.Peers) != 1 || r.Peers[0] != "refiner" {
		t.Fatalf("peers %#v", r.Peers)
	}
}

func TestProjectAgentRecipeRejectsBadMode(t *testing.T) {
	root := t.TempDir()
	writeRole(t, root, "r", "---\nmode: cowboy\n---\nbody\n")
	if _, err := readProjectAgentRecipe(root, "r"); err == nil || !strings.Contains(err.Error(), "mode must be") {
		t.Fatalf("want mode error, got %v", err)
	}
}

func TestProjectAgentRecipeReadsTests(t *testing.T) {
	root := t.TempDir()
	writeRole(t, root, "r", "---\nname: R\n---\nbody\n")
	dir := filepath.Join(root, ".agents", "r")
	tests, _ := json.Marshal([]DefinitionTest{{ID: "one", Name: "One"}})
	if err := os.WriteFile(filepath.Join(dir, "tests.json"), tests, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := readProjectAgentRecipe(root, "r")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Tests) != 1 || r.Tests[0].ID != "one" {
		t.Fatalf("%#v", r.Tests)
	}
}

func TestProjectDefinitionWinsOverTheConfigScope(t *testing.T) {
	root := t.TempDir()
	writeRole(t, root, "developer", "---\nname: FromRepo\n---\nrepo body\n")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := writeAgentRecipe(AgentRecipe{ID: "developer", Name: "FromConfig", Instructions: "cfg"}); err != nil {
		t.Fatal(err)
	}
	if err := writeAgentRecipe(AgentRecipe{ID: "recipe-1", Name: "OnlyConfig", Instructions: "cfg"}); err != nil {
		t.Fatal(err)
	}
	list, err := storeScope{root: root}.listRecipes()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]AgentRecipe{}
	for _, r := range list {
		byID[r.ID] = r
	}
	if byID["developer"].Name != "FromRepo" {
		t.Fatalf("repository must win: %#v", byID["developer"])
	}
	if _, ok := byID["recipe-1"]; !ok {
		t.Fatal("config scope must stay visible")
	}
	got, err := storeScope{root: root}.loadRecipe("FromRepo")
	if err != nil || got.ID != "developer" {
		t.Fatalf("%v %#v", err, got)
	}
	got, err = storeScope{root: root}.loadRecipe("developer")
	if err != nil || got.Name != "FromRepo" {
		t.Fatalf("%v %#v", err, got)
	}
}

func TestOverrideAgentModeKeepsTheUserMode(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeRole(t, root, "wild", "---\nmode: yolo\n---\nbody\n")
	if err := writeAgentRecipe(AgentRecipe{ID: "wild", Name: "Wild", Mode: "yolo", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := readProjectAgentRecipe(root, "wild")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(rec, ws.ID, "wild-one")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID, Mode: "ask", OverrideAgentMode: true}}
	a.applyDefinitionApproval()
	if a.Cfg.Mode != "ask" {
		t.Fatalf("the override must keep the user mode, got %q", a.Cfg.Mode)
	}
	b := &Agent{Cfg: Config{AgentInstanceID: inst.ID, Mode: "ask"}}
	b.applyDefinitionApproval()
	if b.Cfg.Mode != "yolo" {
		t.Fatalf("without the override the definition mode wins, got %q", b.Cfg.Mode)
	}
}

func TestExportAgentRecipesWritesRoles(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	limit := 3.5
	tools := []string{"exec"}
	if err := writeAgentRecipe(AgentRecipe{
		ID: "recipe-x", Name: "Product Manager", Instructions: "Plan the work.", Mode: "auto",
		Tools: &tools, SpendLimitUSD: &limit, Peers: []string{"developer"},
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), ".agents")
	n, err := exportAgentRecipes(dir)
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "product-manager", projectAgentFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name: Product Manager", "mode: auto", "spend_limit_usd: 3.5", "- exec", "Plan the work."} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %q in\n%s", want, b)
		}
	}
	// A second export must not overwrite the edited file.
	if err := os.WriteFile(filepath.Join(dir, "product-manager", projectAgentFile), []byte("---\nname: Edited\n---\nnew\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := exportAgentRecipes(dir); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(filepath.Join(dir, "product-manager", projectAgentFile))
	if !strings.Contains(string(again), "Edited") {
		t.Fatalf("export overwrote an edited role:\n%s", again)
	}
}

func TestWorkspaceDefinitionStaysInItsWorkspace(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home, other := t.TempDir(), t.TempDir()
	ws, err := ensureWorkspaceForRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	otherWS, err := ensureWorkspaceForRoot(other)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := scopeFor(ws.ID).saveRecipe(AgentRecipe{Name: "Local", Instructions: "x", Mode: "auto", Storage: storageWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	if rec.WorkspaceID != ws.ID || rec.Storage != storageWorkspace {
		t.Fatalf("%#v", rec)
	}
	mine, err := scopeFor(ws.ID).listRecipes()
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 1 || mine[0].ID != rec.ID {
		t.Fatalf("own workspace must see it: %#v", mine)
	}
	theirs, err := scopeFor(otherWS.ID).listRecipes()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range theirs {
		if r.ID == rec.ID {
			t.Fatal("another workspace must not see a workspace definition")
		}
	}
	if _, err := scopeFor(otherWS.ID).loadRecipe(rec.ID); err == nil {
		t.Fatal("loading it from another workspace must fail")
	}
}

func TestMovingADefinitionBetweenStorages(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	ws, err := ensureWorkspaceForRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	scope := scopeFor(ws.ID)
	rec, err := scope.saveRecipe(AgentRecipe{Name: "Refiner", Instructions: "polish", Mode: "auto", Storage: storageGlobal})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := scope.saveRecipe(withStorage(rec, storageRepo))
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != "refiner" || moved.Storage != storageRepo {
		t.Fatalf("%#v", moved)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "refiner", projectAgentFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agentRecipePath(rec.ID)); !os.IsNotExist(err) {
		t.Fatal("the config copy must be gone after the move")
	}
	back, err := scope.saveRecipe(withStorage(moved, storageWorkspace))
	if err != nil {
		t.Fatal(err)
	}
	if back.Storage != storageWorkspace || back.WorkspaceID != ws.ID {
		t.Fatalf("%#v", back)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "refiner")); !os.IsNotExist(err) {
		t.Fatal("the repository copy must be gone after the move back")
	}
	if got, err := scope.loadRecipe("refiner"); err != nil || got.Instructions != "polish" {
		t.Fatalf("%v %#v", err, got)
	}
}

func withStorage(r AgentRecipe, storage string) AgentRecipe {
	r.Storage = storage
	return r
}

func TestTeamStorageFollowsTheDropdown(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	ws, err := ensureWorkspaceForRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	scope := scopeFor(ws.ID)
	if _, err := scope.saveRecipe(AgentRecipe{Name: "Reader", Instructions: "x", Mode: "auto", Storage: storageRepo}); err != nil {
		t.Fatal(err)
	}
	team, err := scope.createTeam("Crew", []string{"Reader"}, nil, storageRepo)
	if err != nil {
		t.Fatal(err)
	}
	if team.ID != "crew" || team.Storage != storageRepo {
		t.Fatalf("%#v", team)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "crew", projectTeamFile)); err != nil {
		t.Fatal(err)
	}
	// A team in the config scope is invisible in another workspace.
	other, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	global, err := scope.createTeam("Global Crew", []string{"Reader"}, nil, storageGlobal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor(other.ID).loadTeam(global.ID); err != nil {
		t.Fatalf("a global team must be visible everywhere: %v", err)
	}
	local, err := scope.createTeam("Local Crew", []string{"Reader"}, nil, storageWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor(other.ID).loadTeam(local.ID); err == nil {
		t.Fatal("a workspace team must stay in its workspace")
	}
}

func TestRoleSlugKeepsUmlauts(t *testing.T) {
	if got := roleSlug("Nextcloud-Updateprüfung 16 Uhr"); got != "nextcloud-updateprüfung-16-uhr" {
		t.Fatalf("%q", got)
	}
}

// The GUI moves a definition by sending the other storage in the update call.
func TestDefinitionUpdateMovesTheFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	ws, err := ensureWorkspaceForRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	scope := scopeFor(ws.ID)
	rec, err := scope.saveRecipe(AgentRecipe{Name: "Supervisor", Instructions: "watch", Mode: "auto", Storage: storageGlobal})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := scope.saveRecipe(withStorage(rec, storageRepo))
	if err != nil {
		t.Fatal(err)
	}
	if moved.Storage != storageRepo || moved.ID != "supervisor" {
		t.Fatalf("%#v", moved)
	}
	list, err := scope.listRecipes()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Storage != storageRepo {
		t.Fatalf("after the move only the repository copy counts: %#v", list)
	}
	if got, err := scope.loadRecipe("Supervisor"); err != nil || got.Storage != storageRepo {
		t.Fatalf("%v %#v", err, got)
	}
}
