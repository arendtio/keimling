package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestCommandEnvStripsHostSecrets(t *testing.T) {
	t.Setenv("KEIMLING_SECRET", "s3cret")
	t.Setenv("KEIMLING_ACCESS_SECRET", "a3cret")
	t.Setenv("KEIMLING_AGENT_TOKEN", "tok")
	env := commandEnv([]string{"KEEP=1", "KEIMLING_SECRET=injected"}, "")
	joined := strings.Join(env, "\n")
	for _, key := range []string{"KEIMLING_SECRET=", "KEIMLING_ACCESS_SECRET=", "KEIMLING_AGENT_TOKEN="} {
		if strings.Contains("\n"+joined, "\n"+key) {
			t.Fatalf("%s leaked into child env", key)
		}
	}
	if !strings.Contains(joined, "KEEP=1") {
		t.Fatal("extra env lost")
	}
}

// An exec child started by an agent must not see the host secret or any
// per-instance token variable, even when the host process itself has them.
func TestExecChildFromAgentDoesNotSeeHostSecret(t *testing.T) {
	t.Setenv("KEIMLING_SECRET", "host-secret-value")
	t.Setenv("KEIMLING_ACCESS_SECRET", "access-secret-value")
	t.Setenv("KEIMLING_AGENT_TOKEN", "agent-token-value")
	root := t.TempDir()
	a := &Agent{Cfg: Config{WorkspaceRoot: root, Mode: "yolo"}}
	out := a.runExecWithCredentials(context.Background(), `{"command":"env","timeout_seconds":30,"interactive":false}`)
	if !strings.Contains(out, "exit_code=0") {
		t.Fatalf("env failed: %s", out)
	}
	for _, bad := range []string{"host-secret-value", "access-secret-value", "agent-token-value", "KEIMLING_SECRET=", "KEIMLING_ACCESS_SECRET=", "KEIMLING_AGENT_TOKEN="} {
		if strings.Contains(out, bad) {
			t.Fatalf("child env exposed %q: %s", bad, out)
		}
	}
}

func TestPublishLoopbackDoesNotExportSecret(t *testing.T) {
	t.Setenv("KEIMLING_SECRET", "before")
	h, err := newHost("the-host-secret", "")
	if err != nil {
		t.Fatal(err)
	}
	h.baseURL = "http://127.0.0.1:1"
	h.publishLoopback()
	if got := getenvOr("KEIMLING_HOST"); got != "http://127.0.0.1:1" {
		t.Fatalf("host url: %q", got)
	}
	if got := getenvOr("KEIMLING_SECRET"); got != "before" {
		t.Fatalf("publishLoopback must not write the host secret into the environment: %q", got)
	}
}

func getenvOr(key string) string { return os.Getenv(key) }

func newGrantedInstance(t *testing.T, tools []string) (AgentInstanceMeta, WorkspaceMeta) {
	t.Helper()
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor("").setRecipeTools(rec.ID, tools); err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(rec, ws.ID, "Worker-1")
	if err != nil {
		t.Fatal(err)
	}
	return inst, ws
}

func TestHostAgentTokenAuthorization(t *testing.T) {
	withTempAgentHomes(t)
	inst, _ := newGrantedInstance(t, []string{"create_workspace", "list_agents"})
	h, err := newHost("the-host-secret", "")
	if err != nil {
		t.Fatal(err)
	}
	token := h.issueCredential(agentWorkerKey(inst.ID), hostCredential{Kind: "agent", InstanceID: inst.ID})
	if token == "" {
		t.Fatal("no token issued")
	}
	do := func(method, path, tok string, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body == "" {
			r = httptest.NewRequest(method, path, nil)
		} else {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			r.Header.Set(agentTokenHeader, tok)
		}
		rec := httptest.NewRecorder()
		h.Handler().ServeHTTP(rec, r)
		return rec
	}
	// missing token -> 401
	if rec := do(http.MethodGet, "/api/agents/instances", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: %d", rec.Code)
	}
	// unknown / foreign token -> 401
	if rec := do(http.MethodGet, "/api/agents/instances", "foreign-token", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d", rec.Code)
	}
	// allowed route with the right grant -> 200
	if rec := do(http.MethodGet, "/api/agents/instances", token, ""); rec.Code != http.StatusOK {
		t.Fatalf("allowed list: %d %s", rec.Code, rec.Body.String())
	}
	root := t.TempDir()
	body, _ := json.Marshal(map[string]string{"root": root, "name": "AgentMade"})
	if rec := do(http.MethodPost, "/api/workspaces", token, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("allowed create: %d %s", rec.Code, rec.Body.String())
	}
	// unmapped route -> 403 even for a valid token
	if rec := do(http.MethodGet, "/api/settings", token, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("unmapped route: %d", rec.Code)
	}
	// the access secret keeps full rights
	r := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	r.Header.Set("Authorization", "Bearer the-host-secret")
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, r)
	if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
		t.Fatalf("access secret lost its rights: %d", rec.Code)
	}
	// a token for an instance without the capability -> 403
	other, _ := newGrantedInstance(t, []string{"list_agents"})
	otherToken := h.issueCredential(agentWorkerKey(other.ID), hostCredential{Kind: "agent", InstanceID: other.ID})
	if rec := do(http.MethodPost, "/api/workspaces", otherToken, string(body)); rec.Code != http.StatusForbidden {
		t.Fatalf("denied create: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/agents/instances", otherToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("granted list: %d", rec.Code)
	}
}

func TestCapabilityTableMatchesCatalogAndHostAPI(t *testing.T) {
	withTempAgentHomes(t)
	seen := map[string]bool{}
	for _, entry := range apiCapabilityTable() {
		if !knownAgentTool(entry.Tool) {
			t.Fatalf("capability table names %q which is not in the catalog", entry.Tool)
		}
		if len(entry.Routes) == 0 {
			t.Fatalf("capability %q has no routes", entry.Tool)
		}
		for _, r := range entry.Routes {
			key := r.Method + " " + r.Path
			if seen[key] {
				t.Fatalf("route %s appears twice in the table", key)
			}
			seen[key] = true
			caps, known := apiCapabilityForRoute(r.Method, r.Path)
			if !known || !containsGrantString(caps, entry.Tool) {
				t.Fatalf("route %s does not resolve to %q: %v", key, entry.Tool, caps)
			}
		}
	}
	// the host_api allowlist is grokked from the same table
	all := allAgentToolNames()
	allRoutes := hostAPIRoutesForGrant(all)
	if len(allRoutes) != len(seen) {
		t.Fatalf("allowlist has %d routes, table has %d", len(allRoutes), len(seen))
	}
	for _, r := range allRoutes {
		if !seen[r.Method+" "+r.Path] {
			t.Fatalf("allowlist route %s %s not in table", r.Method, r.Path)
		}
	}
	// a narrow grant yields only its own routes
	one := hostAPIRoutesForGrant([]string{"remove_workspace"})
	if len(one) != 1 || one[0].Path != "/api/workspaces/hide" {
		t.Fatalf("narrow allowlist: %+v", one)
	}
	// host_api docs for a grant-less caller list nothing
	a := &Agent{Cfg: Config{AgentInstanceID: instForNoGrant(t)}}
	def := a.hostAPIToolDef()
	if desc, _ := def["description"].(string); strings.Contains(desc, "/api/") {
		t.Fatalf("grant-less tool description lists routes: %s", desc)
	}
}

func containsGrantString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func instForNoGrant(t *testing.T) string {
	t.Helper()
	inst, _ := newGrantedInstance(t, []string{})
	return inst.ID
}

func TestWorkspaceToolsForAgents(t *testing.T) {
	withTempAgentHomes(t)
	if !knownAgentTool("create_workspace") || !knownAgentTool("remove_workspace") {
		t.Fatal("workspace tools must be in the catalog")
	}
	found := false
	for _, g := range agentToolGroups() {
		if g.ID != "workspace" {
			continue
		}
		for _, n := range g.Write {
			if n == "create_workspace" || n == "remove_workspace" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("create_workspace/remove_workspace missing from the workspace group")
	}
	// offered to an agent instance, not only to a chat
	inst, _ := newGrantedInstance(t, []string{"create_workspace", "remove_workspace"})
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID, WorkspaceID: inst.CurrentWorkspace, Mode: "yolo", OverrideAgentMode: true}}
	names := map[string]bool{}
	for _, def := range a.chatExtraTools() {
		if n, _ := def["name"].(string); n != "" {
			names[n] = true
		}
	}
	if !names["create_workspace"] || !names["remove_workspace"] || !names["host_api"] {
		t.Fatalf("extra tools for an instance: %v", names)
	}
	// grant-less instance: in-process dispatch refuses create_workspace
	bare, _ := newGrantedInstance(t, []string{"list_agents"})
	b := &Agent{Cfg: Config{AgentInstanceID: bare.ID, WorkspaceID: bare.CurrentWorkspace, Mode: "yolo", OverrideAgentMode: true}}
	adm, err := b.beginToolCall(context.Background(), nil, Item{Name: "create_workspace", CallID: "c1", Arguments: `{"root":"/tmp/x"}`})
	if err != nil {
		t.Fatal(err)
	}
	if adm.Allowed {
		t.Fatal("grant-less instance was admitted create_workspace")
	}
	adm, err = a.beginToolCall(context.Background(), nil, Item{Name: "create_workspace", CallID: "c2", Arguments: `{"root":"` + t.TempDir() + `"}`})
	if err != nil {
		t.Fatal(err)
	}
	if !adm.Allowed {
		t.Fatalf("granted instance was not admitted: %+v", adm)
	}
}

func TestHostAPIToolRunsUnderCallerIdentity(t *testing.T) {
	withTempAgentHomes(t)
	inst, _ := newGrantedInstance(t, []string{"create_workspace"})
	h, err := newHost("the-host-secret", "")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID, WorkspaceID: inst.CurrentWorkspace}}
	h.bindWorkerCredential(a, agentWorkerKey(inst.ID), hostCredential{Kind: "agent", InstanceID: inst.ID})
	def := a.hostAPIToolDef()
	desc, _ := def["description"].(string)
	if !strings.Contains(desc, "POST /api/workspaces") || strings.Contains(desc, "/api/workspaces/hide") {
		t.Fatalf("host_api description not filtered to the grants: %s", desc)
	}
	root := t.TempDir()
	body, _ := json.Marshal(map[string]string{"root": root, "name": "ViaHostAPI"})
	args, _ := json.Marshal(map[string]string{"method": "POST", "path": "/api/workspaces", "body": string(body)})
	out := a.hostAPITool(string(args))
	if !strings.Contains(out, "HTTP 200") || !strings.Contains(out, "ViaHostAPI") {
		t.Fatalf("allowed host_api call: %s", out)
	}
	// a route the caller has no grant for fails the same way as the direct route
	denied, _ := json.Marshal(map[string]string{"method": "POST", "path": "/api/workspaces/hide", "body": `{"id":"x"}`})
	if out := a.hostAPITool(string(denied)); !strings.Contains(out, "HTTP 403") {
		t.Fatalf("denied host_api call: %s", out)
	}
	bare, _ := newGrantedInstance(t, []string{"list_agents"})
	b := &Agent{Cfg: Config{AgentInstanceID: bare.ID, WorkspaceID: bare.CurrentWorkspace, Mode: "yolo", OverrideAgentMode: true}}
	h.bindWorkerCredential(b, agentWorkerKey(bare.ID), hostCredential{Kind: "agent", InstanceID: bare.ID})
	if out := b.hostAPITool(string(args)); !strings.Contains(out, "HTTP 403") {
		t.Fatalf("grant-less host_api call: %s", out)
	}
	// chat identity: workspace-scoped tool grant, not the host secret
	chat := &Agent{Cfg: Config{WorkspaceID: inst.CurrentWorkspace}}
	h.bindWorkerCredential(chat, workspaceWorkerKey(inst.CurrentWorkspace), hostCredential{Kind: "workspace", WorkspaceID: inst.CurrentWorkspace})
	chatArgs, _ := json.Marshal(map[string]string{"method": "GET", "path": "/api/agents/instances", "body": ""})
	if out := chat.hostAPITool(string(chatArgs)); !strings.Contains(out, "HTTP 200") {
		t.Fatalf("workspace host_api call: %s", out)
	}
}

func TestHostAPIAutoModeOnlyNamedRoute(t *testing.T) {
	args := `{"method":"POST","path":"/api/workspaces/hide","body":"{\"id\":\"w\"}"}`
	cmds := callCommands("host_api", args)
	if len(cmds) != 1 || cmds[0] != "POST /api/workspaces/hide" {
		t.Fatalf("callCommands: %v", cmds)
	}
	purpose := "hide the workspace with POST /api/workspaces/hide when done"
	if !purposeAllowsCall(purpose, "host_api", args) {
		t.Fatal("named route must clear auto mode")
	}
	other := `{"method":"POST","path":"/api/agents/instances/delete","body":"{}"}`
	if purposeAllowsCall(purpose, "host_api", other) {
		t.Fatal("a different route must not clear auto mode")
	}
	if purposeAllowsCall("handle workspace stuff", "host_api", args) {
		t.Fatal("a vague job must not clear auto mode")
	}
	if got := callCommands("exec", `{"command":"go test ./..."}`); len(got) != 1 || got[0] != "go test ./..." {
		t.Fatalf("exec callCommands changed: %v", got)
	}
}

func TestHostAPIWorkspaceHiddenNotReachableWithoutGrant(t *testing.T) {
	// Sanity: the hide route is only mapped to remove_workspace in the table.
	caps, known := apiCapabilityForRoute(http.MethodPost, "/api/workspaces/hide")
	if !known || len(caps) != 1 || caps[0] != "remove_workspace" {
		t.Fatalf("hide route caps: %v", caps)
	}
	if _, known := apiCapabilityForRoute(http.MethodPost, "/api/workspaces/rename"); known {
		t.Fatal("rename must not be capability-mapped")
	}
}
