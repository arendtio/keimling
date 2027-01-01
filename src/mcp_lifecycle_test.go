package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
)

// fakeCountingMCPServer is a stdio MCP server that appends one line to
// KEIMLING_FAKE_MCP_COUNT when the process starts, so a test can count how
// often a configured server was launched. It runs inside the test binary;
// TestMain dispatches to it on KEIMLING_FAKE_MCP=count.
func fakeCountingMCPServer() {
	if path := os.Getenv("KEIMLING_FAKE_MCP_COUNT"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString("start\n")
			_ = f.Close()
		}
	}
	srv := server.NewMCPServer("count", "1.0.0", server.WithToolCapabilities(true))
	srv.AddTool(
		mcp.NewTool("ping", mcp.WithDescription("ping")),
		func(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("pong"), nil
		},
	)
	_ = server.ServeStdio(srv)
}

func countingServerConfig(countFile string) MCPServerConfig {
	return MCPServerConfig{
		Command: os.Args[0],
		Env: map[string]string{
			"KEIMLING_FAKE_MCP":       "count",
			"KEIMLING_FAKE_MCP_COUNT": countFile,
		},
	}
}

func serverStartCount(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return strings.Count(string(b), "start\n")
}

func waitMCPStatus(t *testing.T, m *MCPManager, name, status string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, st := range m.Status() {
			if st.Name == name && st.Status == status {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server %s never reached %s: %+v", name, status, m.Status())
}

func statusByName(m *MCPManager) map[string]MCPServerStatus {
	out := map[string]MCPServerStatus{}
	for _, st := range m.Status() {
		out[st.Name] = st
	}
	return out
}

func sessionClientOf(m *MCPManager, name string) any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s := m.sessions[name]; s != nil {
		return s.client
	}
	return nil
}

func retryEntry(m *MCPManager, name string) (mcpRetry, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.retry[name]
	return r, ok
}

// One MCP server process exists per Keimling process: opening a second
// workspace, an agent instance, switching and evicting workers must not start
// or close a server. StopAll closes the manager once.
func TestHostStartsMCPServersOnceForTheProcess(t *testing.T) {
	withTempAgentHomes(t)
	countFile := filepath.Join(t.TempDir(), "counter")
	countCfg := countingServerConfig(countFile)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := map[string]any{"mcpServers": map[string]MCPServerConfig{"counter": countCfg}}
	if b, err := json.Marshal(cfg); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	h, err := newHost("sekrit", cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer h.StopAll()
	h.startMCP(h.mcpCtx)
	waitMCPStatus(t, h.mcp, "counter", "connected")
	if got := serverStartCount(t, countFile); got != 1 {
		t.Fatalf("initial start count %d, want 1 (log %q)", got, h.mcp.Log("counter"))
	}
	firstClient := sessionClientOf(h.mcp, "counter")
	if firstClient == nil {
		t.Fatal("connected server has no client")
	}

	wsA, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Runner", "Run.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, wsA.ID, "Ada")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.Attach(ctx, wsA.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.Attach(ctx, wsB.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.AttachAgent(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}

	h.mu.Lock()
	wa := h.workers[workspaceWorkerKey(wsA.ID)]
	wb := h.workers[workspaceWorkerKey(wsB.ID)]
	wi := h.workers[agentWorkerKey(inst.ID)]
	h.mu.Unlock()
	for name, w := range map[string]*hostWorker{"wsA": wa, "wsB": wb, "agent": wi} {
		if w == nil || w.Agent == nil {
			t.Fatalf("%s worker missing", name)
		}
		if w.Agent.MCP != h.mcp {
			t.Fatalf("%s worker does not use the host's MCP manager", name)
		}
	}

	// Switch back and forth between the workspaces.
	if err := h.Attach(ctx, wsA.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.Attach(ctx, wsB.ID); err != nil {
		t.Fatal(err)
	}

	// Push the worker cache beyond maxCachedWorkers so eviction closes some.
	for i := 0; i < maxCachedWorkers+2; i++ {
		ws, err := ensureWorkspaceForRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.EnsureWorker(ctx, ws.ID); err != nil {
			t.Fatal(err)
		}
	}
	h.evictIdleWorkers()
	h.StopWorker(workspaceWorkerKey(wsA.ID))

	if got := serverStartCount(t, countFile); got != 1 {
		t.Fatalf("counting server started %d times after workspace/agent changes, want 1 (log %q)", got, h.mcp.Log("counter"))
	}
	if st := statusByName(h.mcp)["counter"]; st.Status != "connected" {
		t.Fatalf("counter status %+v", st)
	}
	if got := sessionClientOf(h.mcp, "counter"); got != firstClient {
		t.Fatal("the connected client was replaced by a worker lifecycle event")
	}
	if strings.Contains(h.mcp.Log("counter"), "reload") {
		t.Fatalf("unexpected reload log: %q", h.mcp.Log("counter"))
	}

	// Process end closes the shared manager once; a second call is harmless.
	h.StopAll()
	h.StopAll()
	if _, ok := h.mcp.sessionSnapshotByName("counter"); ok {
		t.Fatal("StopAll did not close the shared MCP manager")
	}
}

// The real reconcile path (plugin change, CLI add/remove) compares against the
// last reconciled baseline, so a newly added/plugin-provided server connects
// while the existing connected server stays untouched.
func TestAgentReconcileStartsOnlyTheAddedServer(t *testing.T) {
	withTempAgentHomes(t)
	dir := t.TempDir()
	keepFile := filepath.Join(dir, "keep")
	addFile := filepath.Join(dir, "add")
	cfgPath := filepath.Join(dir, "config.json")
	writeCfg := func(servers map[string]MCPServerConfig) {
		b, err := json.Marshal(map[string]any{"mcpServers": servers})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keepCfg := countingServerConfig(keepFile)
	writeCfg(map[string]MCPServerConfig{"keep": keepCfg})
	m := NewMCPManager()
	defer m.Close()
	a := &Agent{MCP: m, Cfg: Config{ConfigPath: cfgPath}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	a.reconcileMCP(ctx)
	if st := statusByName(m)["keep"]; st.Status != "connected" {
		t.Fatalf("first reconcile %+v", st)
	}
	keepClient := sessionClientOf(m, "keep")
	keepLog := m.Log("keep")
	writeCfg(map[string]MCPServerConfig{"keep": keepCfg, "add": countingServerConfig(addFile)})
	a.reconcileMCP(ctx)
	byName := statusByName(m)
	if byName["add"].Status != "connected" {
		t.Fatalf("added server %+v", byName["add"])
	}
	if sessionClientOf(m, "keep") != keepClient || m.Log("keep") != keepLog || serverStartCount(t, keepFile) != 1 {
		t.Fatal("existing server was restarted by adding another")
	}
	if serverStartCount(t, addFile) != 1 {
		t.Fatal("added server started more than once")
	}
}

// Reconcile diffs the config: unchanged servers keep their session, removed
// ones close, added or changed ones connect. Reload all still restarts all.
func TestMCPReconcileLeavesUnchangedServersUntouched(t *testing.T) {
	dir := t.TempDir()
	keepFile := filepath.Join(dir, "keep")
	dropFile := filepath.Join(dir, "drop")
	addFile := filepath.Join(dir, "add")
	keepCfg := countingServerConfig(keepFile)
	dropCfg := countingServerConfig(dropFile)
	addCfg := countingServerConfig(addFile)

	m := NewMCPManager()
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	m.ConnectAll(ctx, map[string]MCPServerConfig{"keep": keepCfg, "drop": dropCfg})
	byName := statusByName(m)
	if byName["keep"].Status != "connected" || byName["drop"].Status != "connected" {
		t.Fatalf("initial connect: %+v", byName)
	}
	keepClient := sessionClientOf(m, "keep")
	keepLog := m.Log("keep")

	// Remove one server and add another; keep stays untouched.
	next := map[string]MCPServerConfig{"keep": keepCfg, "add": addCfg}
	m.Reconcile(ctx, next)
	byName = statusByName(m)
	if byName["keep"].Status != "connected" || byName["add"].Status != "connected" {
		t.Fatalf("after reconcile: %+v", byName)
	}
	if _, ok := byName["drop"]; ok {
		t.Fatalf("removed server still listed: %+v", m.Status())
	}
	if sessionClientOf(m, "keep") != keepClient {
		t.Fatal("unchanged server got a new client")
	}
	if m.Log("keep") != keepLog || strings.Contains(m.Log("keep"), "reload") {
		t.Fatalf("unchanged server was reloaded: %q", m.Log("keep"))
	}
	if got := serverStartCount(t, keepFile); got != 1 {
		t.Fatalf("keep started %d times, want 1", got)
	}
	if got := serverStartCount(t, dropFile); got != 1 {
		t.Fatalf("drop start count %d, want 1", got)
	}
	addClient := sessionClientOf(m, "add")
	if got := serverStartCount(t, addFile); got != 1 {
		t.Fatalf("add start count %d, want 1", got)
	}

	// Changing only keep restarts keep and leaves add alone.
	changedKeep := keepCfg
	changedKeep.Note = "changed"
	next2 := map[string]MCPServerConfig{"keep": changedKeep, "add": addCfg}
	m.Reconcile(ctx, next2)
	if got := serverStartCount(t, keepFile); got != 2 {
		t.Fatalf("changed keep start count %d, want 2", got)
	}
	if sessionClientOf(m, "keep") == keepClient {
		t.Fatal("changed server kept the old client")
	}
	if sessionClientOf(m, "add") != addClient || serverStartCount(t, addFile) != 1 {
		t.Fatal("add restarted when keep changed")
	}
	if !strings.Contains(m.Log("keep"), "reload") {
		t.Fatalf("changed server has no reload line: %q", m.Log("keep"))
	}

	// Manual Reload all still replaces every server.
	m.Reload(ctx, next2)
	if got := serverStartCount(t, keepFile); got != 3 {
		t.Fatalf("reload all keep %d, want 3", got)
	}
	if got := serverStartCount(t, addFile); got != 2 {
		t.Fatalf("reload all add %d, want 2", got)
	}
}

// Settings list every configured server with a status, before the connect pass
// runs and while the start script still runs.
func TestMCPStatusListsEveryConfiguredServer(t *testing.T) {
	m := NewMCPManager()
	defer m.Close()
	m.setConfigured(
		map[string]MCPServerConfig{
			"waiting": {Command: "true"},
			"off":     {Command: "true", Disabled: true},
		},
		map[string]string{"waiting": "user", "off": "plugin"},
		map[string]string{"off": "kit"},
	)
	st := m.Status()
	if len(st) != 2 || st[0].Name != "off" || st[1].Name != "waiting" {
		t.Fatalf("status list: %+v", st)
	}
	if st[0].Status != "disabled" || !st[0].Disabled || st[0].Source != "plugin" || st[0].SourceName != "kit" {
		t.Fatalf("disabled entry: %+v", st[0])
	}
	if st[1].Status != "starting" || st[1].Source != "user" {
		t.Fatalf("starting entry: %+v", st[1])
	}

	// During a start script every configured enabled server stays listed as
	// starting, not missing.
	m2 := NewMCPManager()
	defer m2.Close()
	m2.setStartScript("sleep 2")
	configs := map[string]MCPServerConfig{"slow": {Command: "true"}, "off": {Command: "true", Disabled: true}}
	done := make(chan struct{})
	go func() {
		m2.ConnectAll(context.Background(), configs)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	seenStarting := false
	for time.Now().Before(deadline) {
		if m2.ScriptBusy() {
			byName := statusByName(m2)
			if byName["slow"].Status == "starting" && byName["off"].Status == "disabled" {
				seenStarting = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !seenStarting {
		t.Fatalf("while the start script ran: %+v", m2.Status())
	}
	<-done
}

// Only transient connect failures may be retried automatically; the rest stay
// in error until the user acts.
func TestMCPConnectErrorClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"deadline", context.DeadlineExceeded, true},
		{"eof", io.EOF, true},
		{"refused", fmt.Errorf("dial tcp 127.0.0.1:1: %w", syscall.ECONNREFUSED), true},
		{"reset", fmt.Errorf("read: %w", syscall.ECONNRESET), true},
		{"http 503", errors.New("start: request failed with status 503: busy"), true},
		{"http 429", errors.New("request failed with status 429: slow down"), true},
		{"http 400", errors.New("request failed with status 400: bad request"), false},
		{"http 401", errors.New("request failed with status 401: no"), false},
		{"auth required", transport.ErrAuthorizationRequired, false},
		{"exec not found", &exec.Error{Name: "nope", Err: exec.ErrNotFound}, false},
		{"unsupported transport", errors.New("unsupported transport"), false},
		{"permanent marker", permanentMCPError(errors.New("validate failed")), false},
		{"canceled", context.Canceled, false},
	}
	for _, tc := range cases {
		if got := mcpConnectErrorRetryable(tc.err); got != tc.want {
			t.Errorf("%s: retryable=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMCPPermanentErrorsAreNotRetried(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// A failed start script must not schedule a retry nor be run again by the
	// retry loop.
	marker := filepath.Join(t.TempDir(), "start-runs")
	m := NewMCPManager()
	defer m.Close()
	m.setStartScript("printf x >> " + marker + "; exit 1")
	m.ConnectAll(ctx, map[string]MCPServerConfig{"blocked": {Command: "true"}})
	byName := statusByName(m)
	if byName["blocked"].Status != "error" || !strings.Contains(byName["blocked"].Error, "start script") {
		t.Fatalf("blocked %+v", byName["blocked"])
	}
	if _, ok := retryEntry(m, "blocked"); ok {
		t.Fatal("failed start script scheduled a retry")
	}
	if due := m.retryDue(time.Now().Add(24 * time.Hour)); len(due) != 0 {
		t.Fatalf("failed start script is retried: %v", due)
	}
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "x" {
		t.Fatalf("start script ran %d times", len(b))
	}

	// Invalid config, missing executable and before-script failure stay error
	// without a retry entry.
	m2 := NewMCPManager()
	defer m2.Close()
	m2.ConnectAll(ctx, map[string]MCPServerConfig{
		"bad":     {Command: ""},
		"missing": {Command: "keimling-no-such-binary-xyz"},
		"before":  {Command: "true", Before: "false"},
	})
	byName = statusByName(m2)
	for name, want := range map[string]string{"bad": "need command", "missing": "", "before": "before script"} {
		if byName[name].Status != "error" {
			t.Fatalf("%s %+v", name, byName[name])
		}
		if _, ok := retryEntry(m2, name); ok {
			t.Fatalf("%s scheduled a retry: %+v", name, byName[name])
		}
		if want != "" && !strings.Contains(byName[name].Error, want) {
			t.Fatalf("%s error %q missing %q", name, byName[name].Error, want)
		}
	}
	if byName["missing"].Error == "" {
		t.Fatal("missing executable has no error message")
	}
	if due := m2.retryDue(time.Now().Add(24 * time.Hour)); len(due) != 0 {
		t.Fatalf("permanent failures were retried: %v", due)
	}
}

// A transient failure is retried with the backoff and connects once the server
// is up; a stdio server that dies during the handshake counts as transient.
func TestMCPTransientFailureIsRetriedAndConnects(t *testing.T) {
	upstream := servertest.NewTestStreamableHTTPServer(server.NewMCPServer("flaky", "1.0.0", server.WithToolCapabilities(true)))
	defer upstream.Close()
	var healthy atomic.Bool
	var rejected atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		mcpAuthProxy(upstream.URL, "", &rejected).ServeHTTP(w, r)
	}))
	defer proxy.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m := NewMCPManager()
	defer m.Close()
	cfg := MCPServerConfig{URL: proxy.URL, Type: "http"}
	m.ConnectAll(ctx, map[string]MCPServerConfig{"flaky": cfg})
	st := statusByName(m)["flaky"]
	if st.Status != "error" || !strings.Contains(st.Error, "503") {
		t.Fatalf("first attempt %+v", st)
	}
	r, ok := retryEntry(m, "flaky")
	if !ok || r.Delay != mcpRetryMin || !r.Next.After(time.Now()) {
		t.Fatalf("retry entry %+v ok=%v", r, ok)
	}

	healthy.Store(true)
	due := m.retryDue(time.Now().Add(mcpRetryMin + time.Second))
	if len(due) != 1 || due[0] != "flaky" {
		t.Fatalf("due retries %v", due)
	}
	m.ReconnectOne(ctx, "flaky", cfg)
	if st := statusByName(m)["flaky"]; st.Status != "connected" {
		t.Fatalf("after retry %+v (log %q)", st, m.Log("flaky"))
	}
	if _, ok := retryEntry(m, "flaky"); ok {
		t.Fatal("connected server kept its retry entry")
	}

	// A stdio server that exits during the handshake is a transient failure.
	m3 := NewMCPManager()
	defer m3.Close()
	m3.ConnectAll(ctx, map[string]MCPServerConfig{"dies": {Command: "sh", Args: []string{"-c", "exit 1"}}})
	if st := statusByName(m3)["dies"]; st.Status != "error" {
		t.Fatalf("dies %+v", st)
	}
	if _, ok := retryEntry(m3, "dies"); !ok {
		t.Fatalf("closed-during-handshake failure was not retried: %+v", statusByName(m3)["dies"])
	}
}
