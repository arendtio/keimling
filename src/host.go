package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const keimlingRoleEnv = "KEIMLING_ROLE"

func isWorkerRole() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(keimlingRoleEnv)), "worker")
}

type hostWorker struct {
	Key     string // ws:<id> or agent:<id>
	Kind    string // workspace | agent
	Ref     string // bare workspace or instance id
	Root    string
	Secret  string
	Handler http.Handler
	Agent   *Agent
	cancel  context.CancelFunc

	mu       sync.Mutex
	inUse    int
	closed   bool
	lastUsed time.Time
	busy     func() bool
}

func (h *Host) publishLoopback() {
	if base := strings.TrimSpace(h.baseURL); base != "" {
		// Only the base URL is published. The access secret stays in this
		// process (h.secret) and is never exported to the process environment:
		// exec children inherit os.Environ, and agents call the host with their
		// own per-caller credential instead of the secret.
		_ = os.Setenv("KEIMLING_HOST", base)
	}
}

func hostBaseForWorkers(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return ""
	}
	if strings.HasPrefix(listen, ":") {
		return "http://127.0.0.1" + listen
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func workspaceWorkerKey(id string) string { return "ws:" + strings.TrimSpace(id) }
func agentWorkerKey(id string) string     { return "agent:" + strings.TrimSpace(id) }

// Host runs every workspace and every agent instance in this process and serves the UI.
type Host struct {
	mu             sync.Mutex
	secret         string
	config         string
	workers        map[string]*hostWorker
	starting       map[string]chan struct{}
	waking         map[string]bool
	attached       string
	focusWorkspace string // sidebar workspace; kept when an agent instance is attached
	prefsWorkspace string // last workspace written to gui-prefs.json
	baseURL        string // http://127.0.0.1:port this process serves
	searchMu       sync.Mutex
	searchJobs     map[string]*overviewSearchJob
	// credOver is the mutex around credentials; credByToken maps an issued
	// caller token to its identity, tokenByKey keeps one token per worker.
	credMu      sync.Mutex
	credByToken map[string]hostCredential
	tokenByKey  map[string]string
	// handlerOnce caches the host mux so in-process callers (host_api) use the
	// same authorization path as network clients.
	handlerOnce sync.Once
	handler     http.Handler
	// mcp is the one MCP manager of this process. Every worker points at it;
	// StopAll closes it once at process end.
	mcp       *MCPManager
	mcpCtx    context.Context
	mcpCancel context.CancelFunc
	mcpOnce   sync.Once
}

func newHost(secret, configPath string) (*Host, error) {
	if strings.TrimSpace(secret) == "" {
		s, err := randomAccessSecret()
		if err != nil {
			return nil, err
		}
		secret = s
	}
	// Watch processes of the previous run are nobody's child now. Kill them
	// before a resumed watch starts a second copy of the same command.
	reapStaleWatches()
	mcpCtx, mcpCancel := context.WithCancel(context.Background())
	return &Host{
		secret:     secret,
		config:     configPath,
		workers:    map[string]*hostWorker{},
		searchJobs: map[string]*overviewSearchJob{},
		mcp:        NewMCPManager(),
		mcpCtx:     mcpCtx,
		mcpCancel:  mcpCancel,
	}, nil
}

// startMCP runs the start script and the initial connect pass once for the
// process. Workers opened later share the connected manager instead of
// starting the servers again.
func (h *Host) startMCP(ctx context.Context) {
	if h == nil || h.mcp == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.mcpOnce.Do(func() {
		configs, sources, names := loadMCPServers(h.config)
		h.mcp.setConfigured(configs, sources, names)
		h.mcp.setStartScript(readMCPStart(h.config))
		h.mcp.beginStart()
		go func() {
			defer h.mcp.finishStart()
			h.mcp.ConnectAll(ctx, configs)
		}()
	})
}

func (h *Host) Secret() string { return h.secret }

func (h *Host) Attached() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.attached
}

func (h *Host) EnsureWorker(ctx context.Context, workspaceID string) (*hostWorker, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return nil, fmt.Errorf("workspace id required")
	}
	if _, err := readWorkspaceMeta(workspaceID); err != nil {
		return nil, err
	}
	return h.ensure(workspaceWorkerKey(workspaceID), func() (*hostWorker, error) {
		return h.startWorkspace(workspaceID)
	})
}

func (h *Host) liveAgentWorker(instanceID string) (*hostWorker, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.workers[agentWorkerKey(instanceID)]
	if w == nil || w.Handler == nil {
		return nil, false
	}
	return w, true
}

func (h *Host) EnsureAgentWorker(ctx context.Context, instanceID string) (*hostWorker, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return nil, fmt.Errorf("agent instance id required")
	}
	if _, err := readAgentInstanceMeta(instanceID); err != nil {
		return nil, err
	}
	return h.ensure(agentWorkerKey(instanceID), func() (*hostWorker, error) {
		return h.startAgent(instanceID)
	})
}

func (h *Host) ensure(key string, start func() (*hostWorker, error)) (*hostWorker, error) {
	for {
		h.mu.Lock()
		if w := h.workers[key]; w != nil && w.Handler != nil {
			h.mu.Unlock()
			return w, nil
		}
		if ch := h.starting[key]; ch != nil {
			h.mu.Unlock()
			<-ch
			continue
		}
		if h.starting == nil {
			h.starting = map[string]chan struct{}{}
		}
		ch := make(chan struct{})
		h.starting[key] = ch
		h.mu.Unlock()

		w, err := start()

		h.mu.Lock()
		if h.starting[key] == ch {
			delete(h.starting, key)
		}
		close(ch)
		if err != nil {
			h.mu.Unlock()
			return nil, err
		}
		if old := h.workers[key]; old != nil && old.Handler != nil {
			h.mu.Unlock()
			h.closeWorker(w)
			return old, nil
		}
		h.workers[key] = w
		h.mu.Unlock()
		go h.evictIdleWorkers()
		return w, nil
	}
}

func (h *Host) startWorkspace(workspaceID string) (*hostWorker, error) {
	meta, err := readWorkspaceMeta(workspaceID)
	if err != nil {
		return nil, err
	}
	agent, cancel, err := openRuntimeAgent(h.config, workspaceID, "", h.mcp)
	if err != nil {
		return nil, err
	}
	h.bindWorkerCredential(agent, workspaceWorkerKey(workspaceID), hostCredential{Kind: "workspace", WorkspaceID: workspaceID})
	srv := newAppServer(appServerOpts{AccessSecret: h.secret, Agent: agent})
	w := &hostWorker{
		Key: workspaceWorkerKey(workspaceID), Kind: "workspace", Ref: workspaceID, Root: meta.Root,
		Secret: h.secret, Handler: srv.Handler(), Agent: agent, cancel: cancel, lastUsed: time.Now(),
	}
	w.busy = func() bool { return srv.isBusy() || srv.realtimeCallOpen() }
	return w, nil
}

func (h *Host) startAgent(instanceID string) (*hostWorker, error) {
	meta, err := readAgentInstanceMeta(instanceID)
	if err != nil {
		return nil, err
	}
	ws, err := readWorkspaceMeta(meta.CurrentWorkspace)
	if err != nil {
		return nil, err
	}
	agent, cancel, err := openRuntimeAgent(h.config, "", instanceID, h.mcp)
	if err != nil {
		return nil, err
	}
	h.bindWorkerCredential(agent, agentWorkerKey(instanceID), hostCredential{Kind: "agent", InstanceID: instanceID})
	srv := newAppServer(appServerOpts{AccessSecret: h.secret, Agent: agent})
	w := &hostWorker{
		Key: agentWorkerKey(instanceID), Kind: "agent", Ref: instanceID, Root: ws.Root,
		Secret: h.secret, Handler: srv.Handler(), Agent: agent, cancel: cancel, lastUsed: time.Now(),
	}
	w.busy = func() bool { return srv.isBusy() || srv.realtimeCallOpen() }
	return w, nil
}

func (h *Host) closeWorker(w *hostWorker) {
	if w == nil {
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	if w.Agent != nil {
		if w.Agent.Journal != nil {
			_ = w.Agent.Journal.Close()
		}
		// Watches are keyed by the instance or workspace, not by this worker.
		// Closing a duplicate or stale worker must not stop the watches of the
		// live worker that replaced it.
		if h != nil && w.Key != "" {
			h.mu.Lock()
			other := h.workers[w.Key]
			h.mu.Unlock()
			if other != nil && other != w && other.Handler != nil {
				return
			}
		}
		// A watch of this worker has no owner once the worker is gone.
		if id := strings.TrimSpace(w.Agent.Cfg.AgentInstanceID); id != "" {
			stopInstanceWatches(id)
		} else if id := strings.TrimSpace(w.Agent.Cfg.WorkspaceID); id != "" {
			if threads, err := listThreads(id); err == nil {
				for _, th := range threads {
					stopThreadWatches(id, th.ID)
				}
			}
			watchHubs.Range(func(k, v any) bool {
				if key, _ := k.(string); strings.HasPrefix(key, "thread:"+id+"/") {
					v.(*watchHub).stopAll()
					watchHubs.Delete(k)
				}
				return true
			})
		}
	}
}

const maxCachedWorkers = 8

func workerHasActiveWatches(w *hostWorker) bool {
	if w == nil || w.Agent == nil {
		return false
	}
	if id := strings.TrimSpace(w.Agent.Cfg.AgentInstanceID); id != "" {
		_, ok := watchHubs.Load(id)
		return ok
	}
	ws := strings.TrimSpace(w.Agent.Cfg.WorkspaceID)
	if ws == "" {
		return false
	}
	active := false
	watchHubs.Range(func(k, v any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, "thread:"+ws+"/") {
			active = true
			return false
		}
		return true
	})
	return active
}

// workerHasPendingWakes reports queued wakes of a worker's instance or of any
// thread in its workspace. Evicting that worker would leave the wake without a
// consumer until the next ensure, so it counts as active.
func workerHasPendingWakes(w *hostWorker) bool {
	if w == nil || w.Agent == nil {
		return false
	}
	if id := strings.TrimSpace(w.Agent.Cfg.AgentInstanceID); id != "" {
		return agentQueuePending(id)
	}
	ws := strings.TrimSpace(w.Agent.Cfg.WorkspaceID)
	if ws == "" {
		return false
	}
	threads, err := listThreads(ws)
	if err != nil {
		return false
	}
	for _, th := range threads {
		if threadQueueHasItems(ws, th.ID) {
			return true
		}
	}
	return false
}

func (h *Host) evictIdleWorkers() {
	h.mu.Lock()
	excess := len(h.workers) - maxCachedWorkers
	if excess <= 0 {
		h.mu.Unlock()
		return
	}
	type candidate struct {
		key  string
		w    *hostWorker
		used time.Time
	}
	var candidates []candidate
	for key, w := range h.workers {
		if key == h.attached || w == nil || w.Handler == nil || workerHasActiveWatches(w) || workerHasPendingWakes(w) {
			continue
		}
		if w.busy != nil && w.busy() {
			continue
		}
		w.mu.Lock()
		if !w.closed && w.inUse == 0 {
			candidates = append(candidates, candidate{key: key, w: w, used: w.lastUsed})
		}
		w.mu.Unlock()
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].used.Before(candidates[j].used) })
	var closeList []*hostWorker
	for _, c := range candidates {
		if len(closeList) >= excess {
			break
		}
		w := c.w
		w.mu.Lock()
		if !w.closed && w.inUse == 0 {
			w.closed = true
			if h.workers[c.key] == w {
				delete(h.workers, c.key)
			}
			closeList = append(closeList, w)
		}
		w.mu.Unlock()
	}
	h.mu.Unlock()
	for _, w := range closeList {
		h.closeWorker(w)
	}
}

func (h *Host) serveWorker(w *hostWorker, rw http.ResponseWriter, req *http.Request) {
	if w == nil || w.Handler == nil {
		http.Error(rw, "workspace is not running", http.StatusServiceUnavailable)
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		http.Error(rw, "workspace is not running", http.StatusServiceUnavailable)
		return
	}
	w.inUse++
	w.lastUsed = time.Now()
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.inUse--
		w.mu.Unlock()
	}()
	req.Header.Set("Authorization", "Bearer "+w.Secret)
	w.Handler.ServeHTTP(rw, req)
}

func (h *Host) callWorker(ctx context.Context, w *hostWorker, method, path string, body string) (*http.Response, error) {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, r)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.serveWorker(w, rec, req)
	return rec.Result(), nil
}

func (h *Host) dropWorkerLocked(id string) *hostWorker {
	w := h.workers[id]
	delete(h.workers, id)
	if h.attached == id {
		h.attached = ""
	}
	return w
}

func (h *Host) StopWorker(id string) {
	h.mu.Lock()
	w := h.dropWorkerLocked(id)
	h.mu.Unlock()
	h.closeWorker(w)
}

func (h *Host) StopAll() {
	h.mu.Lock()
	all := h.workers
	h.workers = map[string]*hostWorker{}
	h.attached = ""
	h.mu.Unlock()
	for _, w := range all {
		h.closeWorker(w)
	}
	// The MCP manager belongs to the process, so it closes once here, not
	// with each worker.
	if h.mcpCancel != nil {
		h.mcpCancel()
	}
	if h.mcp != nil {
		h.mcp.Close()
	}
}

var errHangUpFirst = errors.New("hang up the call first")

func (h *Host) workerCallOpen(ctx context.Context, w *hostWorker) bool {
	if w == nil {
		return false
	}
	res, err := h.callWorker(ctx, w, http.MethodGet, "/api/health", "")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var body struct {
		Call bool `json:"call"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&body)
	return body.Call
}

// refuseCallLeave keeps a live call on the worker that owns it.
func (h *Host) refuseCallLeave(ctx context.Context, nextKey string) error {
	h.mu.Lock()
	cur := h.attached
	w := h.workers[cur]
	h.mu.Unlock()
	if cur == "" || cur == nextKey || w == nil {
		return nil
	}
	if h.workerCallOpen(ctx, w) {
		return errHangUpFirst
	}
	return nil
}

func writeAttachErr(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	code := http.StatusBadGateway
	if errors.Is(err, errHangUpFirst) {
		code = http.StatusConflict
	}
	http.Error(w, err.Error(), code)
}

func (h *Host) Attach(ctx context.Context, workspaceID string) error {
	if err := h.refuseCallLeave(ctx, workspaceWorkerKey(workspaceID)); err != nil {
		return err
	}
	w, err := h.EnsureWorker(ctx, workspaceID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.attached = w.Key
	h.focusWorkspace = w.Ref
	writePrefs := h.prefsWorkspace != w.Ref
	if writePrefs {
		h.prefsWorkspace = w.Ref
	}
	h.mu.Unlock()
	if writePrefs {
		_ = mergeGuiPrefsWorkspace(h.config, w.Ref)
	}
	return nil
}

func (h *Host) AttachAgent(ctx context.Context, instanceID string) error {
	if err := h.refuseCallLeave(ctx, agentWorkerKey(instanceID)); err != nil {
		return err
	}
	meta, err := readAgentInstanceMeta(instanceID)
	if err != nil {
		return err
	}
	w, err := h.EnsureAgentWorker(ctx, instanceID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.attached = w.Key
	if ws := strings.TrimSpace(meta.CurrentWorkspace); ws != "" {
		h.focusWorkspace = ws
	}
	h.mu.Unlock()
	return nil
}

func (h *Host) focusWorkspaceID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.focusWorkspace != "" {
		return h.focusWorkspace
	}
	if strings.HasPrefix(h.attached, "ws:") {
		return strings.TrimPrefix(h.attached, "ws:")
	}
	return ""
}

type workerPulse struct {
	Busy           bool
	Activity       unitActivity
	Waiting        string
	Call           bool
	RunningThreads []string
}

// workerPulse reads the worker's own shared activity computation from
// /api/health. The worker decides its state (active / waiting / inactive) from
// its unit facts; the host does not re-derive it. An unreachable worker or one
// without an activity field counts as inactive (empty Activity).
func (h *Host) workerPulse(ctx context.Context, w *hostWorker) workerPulse {
	if w == nil {
		return workerPulse{}
	}
	res, err := h.callWorker(ctx, w, http.MethodGet, "/api/health", "")
	if err != nil {
		return workerPulse{}
	}
	defer res.Body.Close()
	var body struct {
		Activity       string   `json:"activity"`
		Waiting        string   `json:"waiting"`
		Call           bool     `json:"call"`
		RunningThreads []string `json:"running_threads"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&body)
	act := unitActivity(strings.TrimSpace(body.Activity))
	if !act.valid() {
		act = ""
	}
	return workerPulse{Busy: act == activityActive, Activity: act, Waiting: strings.TrimSpace(body.Waiting), Call: body.Call, RunningThreads: body.RunningThreads}
}

func (h *Host) workersBusy(ctx context.Context, workers map[string]*hostWorker) map[string]bool {
	pulse := h.workersPulse(ctx, workers)
	out := make(map[string]bool, len(pulse))
	for id, p := range pulse {
		out[id] = p.Busy
	}
	return out
}

func (h *Host) workersPulse(ctx context.Context, workers map[string]*hostWorker) map[string]workerPulse {
	out := make(map[string]workerPulse, len(workers))
	if len(workers) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for id, w := range workers {
		wg.Add(1)
		go func(id string, w *hostWorker) {
			defer wg.Done()
			p := h.workerPulse(ctx, w)
			mu.Lock()
			out[id] = p
			mu.Unlock()
		}(id, w)
	}
	wg.Wait()
	return out
}

// proxyToWorkspace routes a request to the focus workspace worker and attaches it
// (leaving any agent instance view). Used for human thread create/switch/delete.
func (h *Host) proxyToWorkspace() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		wsID := strings.TrimSpace(req.URL.Query().Get("workspace"))
		if wsID == "" {
			wsID = h.focusWorkspaceID()
		}
		if wsID == "" {
			http.Error(rw, "no workspace", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
		defer cancel()
		if err := h.Attach(ctx, wsID); err != nil {
			writeAttachErr(rw, err)
			return
		}
		w, err := h.EnsureWorker(ctx, wsID)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		h.serveWorker(w, rw, req)
	})
}

func (h *Host) attachedWorker() (*hostWorker, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.attached == "" {
		return nil, fmt.Errorf("no workspace attached")
	}
	w := h.workers[h.attached]
	if w == nil {
		return nil, fmt.Errorf("attached workspace worker missing")
	}
	return w, nil
}

func (h *Host) proxy() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		w, err := h.attachedWorker()
		if err != nil {
			http.Error(rw, err.Error(), http.StatusServiceUnavailable)
			return
		}
		h.serveWorker(w, rw, req)
	})
}

func (h *Host) Handler() http.Handler {
	h.handlerOnce.Do(func() { h.handler = h.buildHandler() })
	return h.handler
}

func (h *Host) buildHandler() http.Handler {
	mux := http.NewServeMux()
	ui, err := fsSubWebUI()
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(ui))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			writeWebUIPage(w, "login.html")
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/assets/") {
			http.NotFound(w, r)
			return
		}
		fileServer.ServeHTTP(w, r)
	})

	auth := func(next http.HandlerFunc) http.Handler {
		return h.requireHostAuth(next)
	}
	mux.Handle("/ui", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeWebUIPage(w, "index.html")
	}))
	mux.HandleFunc("/calibration", serveCalibrationPage)
	mux.Handle("/api/calibration/click", h.proxy())
	mux.Handle("/api/calibration/state", h.proxy())
	mux.Handle("/api/workspaces", auth(h.handleWorkspaces))
	mux.Handle("/api/workspaces/open", auth(h.handleWorkspaceOpen))
	mux.Handle("/api/workspaces/switch", auth(h.handleWorkspaceSwitch))
	mux.Handle("/api/workspaces/hide", auth(h.handleWorkspaceHide))
	mux.Handle("/api/workspaces/rename", auth(h.handleWorkspaceRename))
	mux.Handle("/api/workspaces/restore", auth(h.handleWorkspaceRestore))
	mux.Handle("/api/workspaces/prune", auth(h.handleWorkspacePrune))
	mux.Handle("/api/agents/recipes", auth(h.handleAgentRecipes))
	mux.Handle("/api/agents/recipes/update", auth(h.handleAgentRecipeUpdate))
	mux.Handle("/api/agents/recipes/delete", auth(h.handleAgentRecipeDelete))
	mux.Handle("/api/agents/recipes/tests", auth(h.handleDefinitionTests))
	mux.Handle("/api/agents/recipes/tests/delete", auth(h.handleDefinitionTestDelete))
	mux.Handle("/api/agents/recipes/tests/run", auth(h.handleDefinitionTestRun))
	mux.Handle("/api/agents/instances", auth(h.handleAgentInstances))
	mux.Handle("/api/overview", auth(h.handleOverview))
	mux.Handle("/api/overview/search", auth(h.handleOverviewSearch))
	mux.Handle("/api/agents/instances/attach", auth(h.handleAgentAttach))
	mux.Handle("/api/agents/instances/stop", auth(h.handleAgentStop))
	mux.Handle("/api/agents/instances/reset", auth(h.handleAgentReset))
	mux.Handle("/api/agents/instances/delete", auth(h.handleAgentDelete))
	mux.Handle("/api/agents/instances/message", auth(h.handleAgentInstanceMessage))
	mux.Handle("/api/agents/instances/access", auth(h.handleAgentInstanceAccess))
	mux.Handle("/api/agents/teams", auth(h.handleAgentTeams))
	mux.Handle("/api/agents/teams/spawn", auth(h.handleAgentTeamSpawn))
	mux.Handle("/api/agents/teams/delete", auth(h.handleAgentTeamDelete))
	mux.Handle("/api/escalations", auth(h.handleEscalations))
	mux.Handle("/api/escalations/done", auth(h.handleEscalationDone))
	mux.Handle("/api/approvals", auth(h.handleApprovals))
	mux.Handle("/api/approvals/decide", auth(h.handleApprovalDecide))
	mux.Handle("/api/gateways", auth(h.handleGateways))
	mux.Handle("/api/gateways/inspect", auth(h.handleGatewayInspect))
	mux.Handle("/api/gateways/decide", auth(h.handleGatewayDecide))
	// Workspace threads stay host-owned so attaching an agent does not replace the sidebar list.
	mux.Handle("/api/threads", auth(h.handleHostThreads))
	mux.Handle("/api/threads/switch", auth(h.proxyToWorkspace().ServeHTTP))
	mux.Handle("/api/threads/view", auth(h.handleThreadView))
	mux.Handle("/api/threads/deliver", auth(h.handleThreadDeliver))
	mux.Handle("/api/threads/delete", auth(h.proxyToWorkspace().ServeHTTP))
	mux.Handle("/api/", auth(h.proxy().ServeHTTP))
	mux.Handle("/events", auth(h.proxy().ServeHTTP))
	mux.Handle("/files/", h.proxy()) // capability URLs; worker validates token
	mux.Handle(mcpOAuthCallbackPath, h.proxy())
	mux.Handle(mcpOAuthMetaPath, h.proxy())

	return mux
}

func fsSubWebUI() (fs.FS, error) {
	return fs.Sub(webuiFS, "webui")
}

func (h *Host) requireSecret(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.secretMatchesRequest(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	})
}

// secretMatchesRequest reports whether r carries the human/UI access secret
// in one of its accepted places.
func (h *Host) secretMatchesRequest(r *http.Request) bool {
	got := accessSecretFromRequest(r)
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(h.secret)) == 1
}

func (h *Host) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		h.handleWorkspaceCreate(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := listWorkspaces()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cur := h.focusWorkspaceID()
	h.mu.Lock()
	running := map[string]bool{}
	for key := range h.workers {
		if strings.HasPrefix(key, "ws:") {
			running[strings.TrimPrefix(key, "ws:")] = true
		}
	}
	h.mu.Unlock()
	out := make([]map[string]any, 0, len(list))
	for _, m := range list {
		out = append(out, map[string]any{
			"id":           m.ID,
			"name":         m.Name,
			"root":         m.Root,
			"builtin":      m.Builtin,
			"running":      running[m.ID],
			"updated_at":   m.UpdatedAt,
			"instructions": m.Instructions,
		})
	}
	writeJSON(w, map[string]any{"current": cur, "workspaces": out})
}

// handleWorkspaceCreate registers an existing folder as a workspace. It is the
// route behind the create_workspace tool grant (POST /api/workspaces).
func (h *Host) handleWorkspaceCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Root         string `json:"root"`
		Name         string `json:"name"`
		Instructions string `json:"instructions"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	ws, err := ensureWorkspaceNamed(body.Root, body.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Instructions) != "" {
		if ws, err = setWorkspaceInstructions(ws.ID, body.Instructions); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	writeJSON(w, map[string]any{"ok": true, "id": ws.ID, "name": ws.Name, "root": ws.Root, "instructions": ws.Instructions})
}

func (h *Host) handleHostThreads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		wsID := strings.TrimSpace(r.URL.Query().Get("workspace"))
		if wsID == "" {
			wsID = h.focusWorkspaceID()
		}
		if wsID == "" {
			http.Error(w, "no workspace", http.StatusServiceUnavailable)
			return
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		var (
			list []ThreadMeta
			err  error
		)
		if q != "" {
			list, err = searchThreads(wsID, q)
		} else {
			list, err = listThreads(wsID)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		current := ""
		h.mu.Lock()
		attachedAgent := strings.HasPrefix(h.attached, "agent:")
		h.mu.Unlock()
		if !attachedAgent && len(list) > 0 {
			// The newest chat is the default one; no file records it.
			current = list[0].ID
		}
		for i := range list {
			list[i].Active = current != "" && list[i].ID == current
		}
		now := time.Now()
		// The host serves the thread list from disk and holds no run of its
		// threads, so the shared computation sees no active thread here and the
		// state is idle. The waiting map lists every thread with a pending wake
		// source (message, alarm, watch, approval) from the same computation.
		state := unitStateLabel(unitActivityState(unitActivityFacts{}))
		writeJSON(w, map[string]any{
			"workspace_id": wsID,
			"current":      current,
			"state":        state,
			"query":        q,
			"threads":      list,
			"waiting":      threadDiskWaitingMap(wsID, list, now, h.threadApprovalFunc(r.Context(), wsID)),
		})
	case http.MethodPost:
		// Create thread on the workspace worker (not an attached agent).
		h.proxyToWorkspace().ServeHTTP(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleThreadView reads a workspace thread from disk. It does not switch the
// worker, so a running thread keeps its journal.
func (h *Host) handleThreadView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	wsID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if wsID == "" {
		wsID = h.focusWorkspaceID()
	}
	if id == "" || wsID == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	path := threadSessionPath(wsID, id)
	if st, err := os.Stat(threadDir(wsID, id)); err != nil || !st.IsDir() {
		http.Error(w, "unknown thread", http.StatusNotFound)
		return
	}
	events, lines, err := visibleJournal(path)
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(events) == 0 {
		if fallback, ferr := originalEvents(path); ferr == nil {
			events = fallback
			lines = nil
		}
	}
	msgs := sessionMessages(events, 120)
	annotateBranchMessages(path, msgs, lines)
	writeJSON(w, map[string]any{
		"thread_id":    id,
		"workspace_id": wsID,
		"preview":      true,
		"messages":     msgs,
		"chapters":     sessionChaptersFor(path),
	})
}

func (h *Host) handleThreadDeliver(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		WorkspaceID string `json:"workspace_id"`
		ThreadID    string `json:"thread_id"`
		FromName    string `json:"from_name"`
		FromID      string `json:"from_id"`
		Text        string `json:"text"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || json.Unmarshal(raw, &body) != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	wsID := strings.TrimSpace(body.WorkspaceID)
	if wsID == "" {
		http.Error(w, "workspace_id required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	worker, err := h.EnsureWorker(ctx, wsID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	res, err := h.callWorker(ctx, worker, http.MethodPost, "/api/threads/deliver", string(raw))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

func (h *Host) handleWorkspaceOpen(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceOpenRequest(w, r, h.respondAttach)
}

func (h *Host) handleWorkspaceRename(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceRenameRequest(w, r)
}

func (h *Host) handleWorkspaceRestore(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceRestoreRequest(w, r)
}

func (h *Host) handleWorkspaceSwitch(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceSwitchRequest(w, r, func(id string) error {
		_, err := readOpenWorkspaceMeta(id)
		return err
	}, h.respondAttach)
}

func (h *Host) handleWorkspaceHide(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceHideRequest(w, r, h.focusWorkspaceID())
}

func (h *Host) respondAttach(w http.ResponseWriter, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.Attach(ctx, id); err != nil {
		writeAttachErr(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"ok":       true,
		"id":       id,
		"relaunch": false,
		"attached": true,
	})
}
