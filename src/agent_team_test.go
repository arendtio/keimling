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
	team, err := resolveAgentTeam("Crew")
	if err != nil {
		t.Fatal(err)
	}
	list, err := listAgentInstances()
	if err != nil || len(list) != 2 {
		t.Fatalf("instances: %v %v", instanceIDs(list), err)
	}
	for _, inst := range list {
		if inst.RecipeID != reader.ID || inst.TeamID != team.ID {
			t.Fatalf("expected Reader instance in %s, got %s in %q", team.ID, inst.RecipeID, inst.TeamID)
		}
	}
	if !peersContain(list[0].Peers, list[1].ID) || !peersContain(list[1].Peers, list[0].ID) {
		t.Fatalf("members of one spawn should list each other: %v %v", list[0].Peers, list[1].Peers)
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
		if inst.RecipeID != reader.ID || inst.TeamID != team.ID {
			t.Fatalf("expected only Reader instances in %s, got %s in %q", team.ID, inst.RecipeID, inst.TeamID)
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

func TestSpawnAgentTeamInheritanceAndOverrides(t *testing.T) {
	withTempAgentHomes(t)
	noHostEnv(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	leadRecipe, err := createAgentRecipe("Lead", "Lead.")
	if err != nil {
		t.Fatal(err)
	}
	workerRecipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	team, err := createAgentTeam("Crew", []string{leadRecipe.ID, workerRecipe.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := createAgentTeam("Other", []string{leadRecipe.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lead, err := createAgentInstanceForPath(leadRecipe, ws.ID, "", "Lead", "", team.ID)
	if err != nil {
		t.Fatal(err)
	}
	leadAgent := &Agent{Cfg: Config{AgentInstanceID: lead.ID, WorkspaceID: ws.ID}}
	spawn := func(name, teamRef string) AgentInstanceMeta {
		t.Helper()
		out := leadAgent.runDefineAgentTool("spawn_agent", `{"definition":"`+workerRecipe.ID+`","name":"`+name+`","team":"`+teamRef+`"}`)
		if strings.Contains(out, "error") {
			t.Fatalf("spawn %s: %s", name, out)
		}
		return instanceNamed(t, name)
	}
	if got := spawn("Child", ""); got.TeamID != team.ID {
		t.Fatalf("default spawn should inherit %s, got %q", team.ID, got.TeamID)
	}
	if got := spawn("OtherChild", other.ID); got.TeamID != other.ID {
		t.Fatalf("spawn in another team: got %q", got.TeamID)
	}
	if got := spawn("Solo", "none"); got.TeamID != "" {
		t.Fatalf("spawn without team: got %q", got.TeamID)
	}
	if out := leadAgent.runDefineAgentTool("spawn_agent", `{"definition":"`+workerRecipe.ID+`","name":"Bad","team":"missing-team"}`); !strings.Contains(out, "spawn_agent error") {
		t.Fatalf("unknown team should fail: %s", out)
	}
	soloParent, err := createAgentInstanceForPath(workerRecipe, ws.ID, "", "SoloParent", "", "")
	if err != nil {
		t.Fatal(err)
	}
	soloAgent := &Agent{Cfg: Config{AgentInstanceID: soloParent.ID, WorkspaceID: ws.ID}}
	if out := soloAgent.runDefineAgentTool("spawn_agent", `{"definition":"`+workerRecipe.ID+`","name":"NoTeamChild","team":""}`); strings.Contains(out, "error") {
		t.Fatal(out)
	}
	if got := instanceNamed(t, "NoTeamChild"); got.TeamID != "" {
		t.Fatalf("a spawner without a team should spawn without one, got %q", got.TeamID)
	}
}

func TestHostSpawnInheritsAndOverridesTeam(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	leadRecipe, err := createAgentRecipe("Lead", "Lead.")
	if err != nil {
		t.Fatal(err)
	}
	workerRecipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	team, err := createAgentTeam("Crew", []string{leadRecipe.ID, workerRecipe.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := createAgentTeam("Other", []string{leadRecipe.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lead, err := createAgentInstanceForPath(leadRecipe, ws.ID, "", "Lead", "", team.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{}
	post := func(name, teamRef string) AgentInstanceMeta {
		t.Helper()
		body := `{"recipe_id":"` + workerRecipe.ID + `","name":"` + name + `","workspace_id":"` + ws.ID + `","spawner_id":"` + lead.ID + `","team":"` + teamRef + `"}`
		rec := httptest.NewRecorder()
		h.handleAgentInstances(rec, httptest.NewRequest(http.MethodPost, "/api/agents/instances", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("host spawn %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return instanceNamed(t, name)
	}
	if got := post("HostChild", ""); got.TeamID != team.ID {
		t.Fatalf("host default spawn should inherit %s, got %q", team.ID, got.TeamID)
	}
	if got := post("HostOther", other.ID); got.TeamID != other.ID {
		t.Fatalf("host spawn in another team: got %q", got.TeamID)
	}
	if got := post("HostSolo", "none"); got.TeamID != "" {
		t.Fatalf("host spawn without team: got %q", got.TeamID)
	}
}

func TestTeamMembersReachAndControlAcrossWorkspaces(t *testing.T) {
	withTempAgentHomes(t)
	noHostEnv(t)
	ws1, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	team, err := createAgentTeam("Crew", []string{recipe.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lead, err := createAgentInstanceForPath(recipe, ws1.ID, "", "Lead", "", team.ID)
	if err != nil {
		t.Fatal(err)
	}
	member, err := createAgentInstanceForPath(recipe, ws2.ID, "", "Member", "", team.ID)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := createAgentInstance(recipe, ws2.ID, "Stranger")
	if err != nil {
		t.Fatal(err)
	}
	if !agentsMayContact(lead, member) || !agentsMayContact(member, lead) {
		t.Fatal("team members should reach each other")
	}
	if agentsMayContact(lead, stranger) {
		t.Fatal("an instance outside the team and workspace must stay out of reach")
	}
	a := &Agent{Cfg: Config{AgentInstanceID: lead.ID}}
	listed := a.listWorkspaceAgents()
	if !strings.Contains(listed, member.ID) || !strings.Contains(listed, "team_id="+team.ID) {
		t.Fatalf("team member in another workspace should be listed:\n%s", listed)
	}
	listed = a.listAgentsTool("")
	if !strings.Contains(listed, member.ID) || strings.Contains(listed, stranger.ID) {
		t.Fatalf("list_agents should include the team member only:\n%s", listed)
	}
	if got := a.stopAgentTool(`{"instance_id":"` + member.ID + `"}`); !strings.Contains(got, "stopped") {
		t.Fatalf("a team member should stop another team member: %q", got)
	}
	if got := a.stopAgentTool(`{"instance_id":"` + stranger.ID + `"}`); !strings.Contains(got, "unknown agent") {
		t.Fatalf("an instance outside the team should stay out of reach: %q", got)
	}
	if got := a.deleteAgentTool(`{"instance_id":"` + member.ID + `"}`); !strings.Contains(got, "deleted") {
		t.Fatalf("a team member should delete another team member: %q", got)
	}
}
