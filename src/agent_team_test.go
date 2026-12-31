package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpawnTeamHonorsInitialCounts(t *testing.T) {
	withTempAgentHomes(t)
	noHostEnv(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID}}
	for _, name := range []string{"Reader", "Writer"} {
		if saved := a.runDefineAgentTool("save_agent", `{"id":"","name":"`+name+`","instructions":"Do.","tools":["exec","read_file","read_file","list_agents","message_agent"]}`); strings.Contains(saved, "error") {
			t.Fatal(saved)
		}
	}
	reader, err := resolveAgentRecipe("Reader")
	if err != nil {
		t.Fatal(err)
	}
	made := a.runDefineAgentTool("save_team", `{"id":"","name":"Crew","definitions":["Reader","Writer"],"counts":[{"definition":"Reader","count":2},{"definition":"Writer","count":0}]}`)
	if strings.Contains(made, "error") || !strings.Contains(made, reader.ID+" x2") || !strings.Contains(made, "x0") {
		t.Fatalf("save_team with counts: %s", made)
	}
	if spawned := a.runDefineAgentTool("spawn_team", `{"team":"Crew"}`); strings.Contains(spawned, "error") {
		t.Fatal(spawned)
	}
	list, err := listAgentInstances()
	if err != nil || len(list) != 2 {
		t.Fatalf("instances: %v %v", instanceIDs(list), err)
	}
	for _, inst := range list {
		if inst.RecipeID != reader.ID {
			t.Fatalf("expected only Reader instances, got %s", inst.RecipeID)
		}
	}
	if !peersContain(list[0].Peers, list[1].ID) || !peersContain(list[1].Peers, list[0].ID) {
		t.Fatalf("members of one spawn should list each other: %v %v", list[0].Peers, list[1].Peers)
	}
	team, err := resolveAgentTeam("Crew")
	if err != nil {
		t.Fatal(err)
	}
	if len(team.DefinitionIDs) != 2 || team.initialCount(reader.ID) != 2 {
		t.Fatalf("stored team: %#v", team)
	}
}

func TestSaveTeamValidatesAndUpdatesCounts(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID}}
	for _, name := range []string{"Reader", "Writer"} {
		if saved := a.runDefineAgentTool("save_agent", `{"id":"","name":"`+name+`","instructions":"Do.","tools":["exec","read_file"]}`); strings.Contains(saved, "error") {
			t.Fatal(saved)
		}
	}
	if made := a.runDefineAgentTool("save_team", `{"id":"","name":"Crew","definitions":["Reader"],"counts":[{"definition":"Reader","count":-1}]}`); !strings.Contains(made, "save_team error") {
		t.Fatalf("negative count should fail: %s", made)
	}
	if made := a.runDefineAgentTool("save_team", `{"id":"","name":"Crew","definitions":["Reader"],"counts":[{"definition":"Writer","count":2}]}`); !strings.Contains(made, "save_team error") {
		t.Fatalf("count for a definition outside the team should fail: %s", made)
	}
	made := a.runDefineAgentTool("save_team", `{"id":"","name":"Crew","definitions":["Reader","Writer"],"counts":[{"definition":"Reader","count":2}]}`)
	if strings.Contains(made, "error") {
		t.Fatal(made)
	}
	team, err := resolveAgentTeam("Crew")
	if err != nil {
		t.Fatal(err)
	}
	// An update with an empty counts list keeps the saved counts.
	if updated := a.runDefineAgentTool("save_team", `{"id":"`+team.ID+`","name":"Crew 2","definitions":[],"counts":[]}`); strings.Contains(updated, "error") {
		t.Fatal(updated)
	}
	team, err = resolveAgentTeam(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := resolveAgentRecipe("Reader")
	if err != nil {
		t.Fatal(err)
	}
	if team.Name != "Crew 2" || team.initialCount(reader.ID) != 2 {
		t.Fatalf("update should keep counts: %#v", team)
	}
	// Replacing definitions drops counts that no longer name a member.
	writer, err := resolveAgentRecipe("Writer")
	if err != nil {
		t.Fatal(err)
	}
	if updated := a.runDefineAgentTool("save_team", `{"id":"`+team.ID+`","name":"","definitions":["Writer"],"counts":[]}`); strings.Contains(updated, "error") {
		t.Fatal(updated)
	}
	team, err = resolveAgentTeam(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(team.DefinitionIDs) != 1 || team.DefinitionIDs[0] != writer.ID || len(team.Counts) != 0 {
		t.Fatalf("stale count should be dropped: %#v", team)
	}
}

func TestProjectTeamStoresInitialCounts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	ws, err := ensureWorkspaceForRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	scope := scopeFor(ws.ID)
	for _, name := range []string{"Reader", "Writer"} {
		if _, err := scope.saveRecipe(AgentRecipe{Name: name, Instructions: "x", Mode: "auto", Storage: storageRepo}); err != nil {
			t.Fatal(err)
		}
	}
	team, err := scope.createTeam("Crew", []string{"Reader", "Writer"}, map[string]int{"Reader": 2, "Writer": 0}, storageRepo)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, ".agents", team.ID, projectTeamFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "counts:") || !strings.Contains(string(b), "reader: 2") || !strings.Contains(string(b), "writer: 0") {
		t.Fatalf("TEAM.md should keep counts:\n%s", b)
	}
	loaded, err := scope.loadTeam(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.initialCount("reader") != 2 || loaded.initialCount("writer") != 0 {
		t.Fatalf("loaded counts: %#v", loaded.Counts)
	}
	if _, err := scope.createTeam("Bad", []string{"Reader"}, map[string]int{"Writer": 2}, storageRepo); err == nil {
		t.Fatal("count for a definition outside the team should fail")
	}
}

func TestHostTeamSpawnHonorsInitialCounts(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reader, err := createAgentRecipe("Reader", "Read.")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := createAgentRecipe("Writer", "Write.")
	if err != nil {
		t.Fatal(err)
	}
	team, err := createAgentTeam("Crew", []string{reader.ID, writer.ID}, map[string]int{reader.ID: 2, writer.ID: 0})
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{}
	rec := httptest.NewRecorder()
	h.handleAgentTeamSpawn(rec, httptest.NewRequest(http.MethodPost, "/api/agents/teams/spawn", strings.NewReader(`{"id":"`+team.ID+`","workspace_id":"`+ws.ID+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("team spawn: %d %s", rec.Code, rec.Body.String())
	}
	list, err := listAgentInstances()
	if err != nil || len(list) != 2 {
		t.Fatalf("instances: %v %v", instanceIDs(list), err)
	}
	for _, inst := range list {
		if inst.RecipeID != reader.ID {
			t.Fatalf("expected only Reader instances, got %s", inst.RecipeID)
		}
	}
	allZero, err := createAgentTeam("Idle", []string{reader.ID}, map[string]int{reader.ID: 0})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.handleAgentTeamSpawn(rec, httptest.NewRequest(http.MethodPost, "/api/agents/teams/spawn", strings.NewReader(`{"id":"`+allZero.ID+`","workspace_id":"`+ws.ID+`"}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no initially spawned instances") {
		t.Fatalf("all-zero team spawn should fail: %d %s", rec.Code, rec.Body.String())
	}
	if after, err := listAgentInstances(); err != nil || len(after) != 2 {
		t.Fatalf("failed spawn left instances behind: %v %v", instanceIDs(after), err)
	}
}
