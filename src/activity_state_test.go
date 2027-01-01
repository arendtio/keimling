package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// TestUnitActivityStateIsTheOneRule pins the three-way computation and its
// precedence for a chat thread and an agent instance alike.
func TestUnitActivityStateIsTheOneRule(t *testing.T) {
	if got := unitActivityState(unitActivityFacts{}); got != activityInactive {
		t.Fatalf("idle facts: %q", got)
	}
	if got := unitActivityState(unitActivityFacts{Running: true}); got != activityActive {
		t.Fatalf("running turn: %q", got)
	}
	if got := unitActivityState(unitActivityFacts{BackgroundJobs: true}); got != activityActive {
		t.Fatalf("background job: %q", got)
	}
	// Precedence active > waiting > inactive.
	if got := unitActivityState(unitActivityFacts{Running: true, Wait: "watch"}); got != activityActive {
		t.Fatalf("run beats waiting: %q", got)
	}
	if got := unitActivityState(unitActivityFacts{BackgroundJobs: true, Wait: "alarm", Paused: true}); got != activityActive {
		t.Fatalf("background job beats waiting and paused: %q", got)
	}
	for _, wait := range []string{"message", "alarm", "watch", "approval"} {
		if got := unitActivityState(unitActivityFacts{Wait: wait}); got != activityWaiting {
			t.Fatalf("waiting %q: %q", wait, got)
		}
	}
	// Paused (wakes held) is not waiting: nothing wakes it until it is resumed.
	if got := unitActivityState(unitActivityFacts{Wait: "message", Paused: true}); got != activityInactive {
		t.Fatalf("paused: %q", got)
	}

	if got := unitWaitKind(unitWaitFacts{Approval: true, Watch: true, Alarm: true, Message: true}); got != "message" {
		t.Fatalf("wait precedence: %q", got)
	}
	if got := unitWaitKind(unitWaitFacts{Approval: true, Watch: true, Alarm: true}); got != "alarm" {
		t.Fatalf("wait precedence: %q", got)
	}
	if got := unitWaitKind(unitWaitFacts{Approval: true, Watch: true}); got != "watch" {
		t.Fatalf("wait precedence: %q", got)
	}
	if got := unitWaitKind(unitWaitFacts{Approval: true}); got != "approval" {
		t.Fatalf("wait precedence: %q", got)
	}
	if got := unitWaitKind(unitWaitFacts{}); got != "" {
		t.Fatalf("no wake source: %q", got)
	}

	if got := unitWaitingReason(activityActive, "watch"); got != "" {
		t.Fatalf("active unit names a waiting reason: %q", got)
	}
	if got := unitWaitingReason(activityWaiting, "watch"); got != "watch" {
		t.Fatalf("waiting reason: %q", got)
	}
	if got := unitStateLabel(activityActive); got != "running" {
		t.Fatalf("active label: %q", got)
	}
	for _, act := range []unitActivity{activityWaiting, activityInactive, ""} {
		if got := unitStateLabel(act); got != "idle" {
			t.Fatalf("non-active label for %q: %q", act, got)
		}
	}
}

// startTestBackgroundJob starts a real background exec job attributed to the
// unit (workspace chat or agent instance) the agent config names, and stops it
// at test cleanup.
func startTestBackgroundJob(t *testing.T, cfg Config) *Agent {
	t.Helper()
	old := execForegroundGrace
	execForegroundGrace = 50 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	a := &Agent{Cfg: cfg}
	ctx := a.bindDirs(context.Background())
	got := executeTool(ctx, "exec", `{"command":"sleep 30","timeout_seconds":120,"interactive":false}`)
	if !strings.Contains(got, "background_job=job-1") || !strings.Contains(got, "state=running") {
		t.Fatalf("start background job: %s", got)
	}
	t.Cleanup(func() { a.jobStopTool(`{"job_id":"job-1"}`) })
	return a
}

func TestBackgroundJobCountsAsActiveForItsThread(t *testing.T) {
	srv, _, wsID, shellID, otherID := viewFixture(t)

	// A background job started by the shell chat keeps that chat active after
	// its turn ended: no run holds the thread.
	jobAgent := startTestBackgroundJob(t, Config{WorkspaceID: wsID, ThreadID: shellID, WorkspaceRoot: t.TempDir()})

	code, body, raw := getJSON(t, srv, "/api/session?thread="+shellID)
	if code != http.StatusOK {
		t.Fatalf("session: %d %s", code, raw)
	}
	if body["busy"] != true || body["state"] != "running" || body["activity"] != "active" || body["background_busy"] != false {
		t.Fatalf("own background job must read active: %s", raw)
	}

	// Another unit's job does not make this chat active, but it is the existing
	// background_busy signal.
	code, body, raw = getJSON(t, srv, "/api/session?thread="+otherID)
	if code != http.StatusOK {
		t.Fatalf("session other: %d %s", code, raw)
	}
	if body["busy"] != false || body["state"] != "idle" || body["activity"] != "inactive" || body["background_busy"] != true {
		t.Fatalf("other chat must stay inactive with background_busy: %s", raw)
	}

	// /api/health of the worker reports the aggregate three-way state.
	code, body, raw = getJSON(t, srv, "/api/health")
	if code != http.StatusOK || body["activity"] != "active" || body["state"] != "running" {
		t.Fatalf("health while a job runs: %d %s", code, raw)
	}
	// /api/threads keeps its shape; the running shell chat is not waiting.
	code, body, raw = getJSON(t, srv, "/api/threads")
	if code != http.StatusOK || body["state"] != "running" {
		t.Fatalf("threads while a job runs: %d %s", code, raw)
	}
	if waiting, _ := body["waiting"].(map[string]any); len(waiting) != 0 {
		t.Fatalf("active thread must not be reported waiting: %s", raw)
	}

	// A finished job no longer makes the unit active.
	jobAgent.jobStopTool(`{"job_id":"job-1"}`)
	code, body, raw = getJSON(t, srv, "/api/session?thread="+shellID)
	if code != http.StatusOK || body["busy"] != false || body["state"] != "idle" || body["activity"] != "inactive" || body["background_busy"] != false {
		t.Fatalf("session after job finished: %d %s", code, raw)
	}
	code, body, raw = getJSON(t, srv, "/api/health")
	if code != http.StatusOK || body["activity"] != "inactive" || body["state"] != "idle" {
		t.Fatalf("health after job finished: %d %s", code, raw)
	}
	code, body, raw = getJSON(t, srv, "/api/threads")
	if code != http.StatusOK || body["state"] != "idle" {
		t.Fatalf("threads after job finished: %d %s", code, raw)
	}
}

func TestThreadWaitingReasonsComeFromTheUnitState(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	queued, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	alarm, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	plain, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueThreadMessage(ws.ID, queued.ID, "later", "", "message"); err != nil {
		t.Fatal(err)
	}
	if err := writeWatches(threadWatchesPath(ws.ID, alarm.ID), []AgentWatch{
		{ID: "w-due", Kind: "time", FireAt: time.Now().Add(-time.Minute).UTC(), Message: "now"},
	}); err != nil {
		t.Fatal(err)
	}

	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{WorkspaceID: ws.ID, ThreadID: plain.ID}

	code, body, raw := getJSON(t, srv, "/api/threads")
	if code != http.StatusOK {
		t.Fatalf("threads: %d %s", code, raw)
	}
	waiting, _ := body["waiting"].(map[string]any)
	if len(waiting) != 2 || waiting[queued.ID] != "message" || waiting[alarm.ID] != "alarm" {
		t.Fatalf("worker waiting map: %s", raw)
	}
	if _, ok := waiting[plain.ID]; ok {
		t.Fatalf("idle chat reported waiting: %s", raw)
	}

	// A pending approval is a wake source too (Needs-you).
	srv.noteApproval(plain.ID, map[string]any{"name": "exec"})
	code, body, raw = getJSON(t, srv, "/api/threads")
	if code != http.StatusOK {
		t.Fatalf("threads with approval: %d %s", code, raw)
	}
	waiting, _ = body["waiting"].(map[string]any)
	if waiting[plain.ID] != "approval" {
		t.Fatalf("approval waiting: %s", raw)
	}

	// The host path derives the same waiting map from the same facts.
	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/threads?workspace="+ws.ID, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("host threads: %d %s", rec.Code, rec.Body.String())
	}
	var hostBody struct {
		Waiting map[string]string `json:"waiting"`
		State   string            `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hostBody); err != nil {
		t.Fatal(err)
	}
	if hostBody.State != "idle" {
		t.Fatalf("host threads state: %q", hostBody.State)
	}
	if hostBody.Waiting[queued.ID] != "message" || hostBody.Waiting[alarm.ID] != "alarm" {
		t.Fatalf("host waiting map: %#v", hostBody.Waiting)
	}
	if _, ok := hostBody.Waiting[plain.ID]; ok {
		t.Fatalf("host reported idle chat waiting: %#v", hostBody.Waiting)
	}
}

func TestAgentInstanceActivityStates(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: instanceMainThreadID, SessionPath: agentInstanceSessionPath(inst.ID)}

	health := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("health: %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	threads := func() (string, map[string]string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/threads", nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("threads: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			State   string            `json:"state"`
			Waiting map[string]string `json:"waiting"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.State, out.Waiting
	}

	// An idle instance stays inactive.
	if got := health(); got["activity"] != "inactive" || got["state"] != "idle" || got["waiting"] != "" {
		t.Fatalf("idle health: %#v", got)
	}
	if state, waiting := threads(); state != "idle" || len(waiting) != 0 {
		t.Fatalf("idle threads: %s %#v", state, waiting)
	}

	// A queued message reads waiting, not inactive.
	if err := enqueueAgentMessage(inst.ID, "please look", "", "message"); err != nil {
		t.Fatal(err)
	}
	if got := health(); got["activity"] != "waiting" || got["waiting"] != "message" {
		t.Fatalf("queued health: %#v", got)
	}
	if state, waiting := threads(); state != "idle" || waiting[instanceMainThreadID] != "message" {
		t.Fatalf("queued threads: %s %#v", state, waiting)
	}
	_ = os.Remove(agentInstanceQueuePath(inst.ID))

	// A wake-capable watch reads waiting/watch; a due alarm reads waiting/alarm.
	if err := writeWatches(agentInstanceWatchesPath(inst.ID), []AgentWatch{
		{ID: "w-later", Kind: "time", FireAt: time.Now().Add(time.Hour).UTC(), Message: "later"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := health(); got["activity"] != "waiting" || got["waiting"] != "watch" {
		t.Fatalf("watch health: %#v", got)
	}
	if _, waiting := threads(); waiting[instanceMainThreadID] != "watch" {
		t.Fatalf("watch threads: %#v", waiting)
	}
	if err := writeWatches(agentInstanceWatchesPath(inst.ID), []AgentWatch{
		{ID: "w-due", Kind: "time", FireAt: time.Now().Add(-time.Minute).UTC(), Message: "now"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := health(); got["activity"] != "waiting" || got["waiting"] != "alarm" {
		t.Fatalf("due alarm health: %#v", got)
	}
	_ = os.Remove(agentInstanceWatchesPath(inst.ID))

	// A pending approval reads waiting/approval.
	srv.noteApproval(instanceMainThreadID, map[string]any{"name": "exec"})
	if got := health(); got["activity"] != "waiting" || got["waiting"] != "approval" {
		t.Fatalf("approval health: %#v", got)
	}
	srv.clearApproval(instanceMainThreadID)

	// A running background job of the instance reads active.
	jobAgent := startTestBackgroundJob(t, Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: instanceMainThreadID, WorkspaceRoot: t.TempDir()})
	if got := health(); got["activity"] != "active" || got["state"] != "running" || got["waiting"] != "" {
		t.Fatalf("background job health: %#v", got)
	}
	if state, waiting := threads(); state != "running" || len(waiting) != 0 {
		t.Fatalf("background job threads: %s %#v", state, waiting)
	}

	// Paused (wakes held) stays distinguishable and is not waiting, also while a
	// message is queued.
	jobAgent.jobStopTool(`{"job_id":"job-1"}`)
	m, err := readAgentInstanceMeta(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.WakesHeld = true
	if err := writeAgentInstanceMeta(m); err != nil {
		t.Fatal(err)
	}
	if err := enqueueAgentMessage(inst.ID, "held", "", "message"); err != nil {
		t.Fatal(err)
	}
	if got := health(); got["activity"] != "inactive" || got["waiting"] != "" {
		t.Fatalf("paused health: %#v", got)
	}
	if state, waiting := threads(); state != "idle" || len(waiting) != 0 {
		t.Fatalf("paused threads: %s %#v", state, waiting)
	}
}

func TestHostAgentListReportsInstanceState(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	agent := &Agent{}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: agent})
	agent.Cfg = Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: instanceMainThreadID, SessionPath: agentInstanceSessionPath(inst.ID)}

	h, err := newHost("tok", "")
	if err != nil {
		t.Fatal(err)
	}
	h.workers[agentWorkerKey(inst.ID)] = &hostWorker{
		Key: agentWorkerKey(inst.ID), Kind: "agent", Ref: inst.ID, Secret: "tok", Handler: srv.Handler(),
	}

	list := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		h.handleAgentInstances(rec, httptest.NewRequest(http.MethodGet, "/api/agents/instances?all=1", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("instances: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Instances []map[string]any `json:"instances"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Instances) != 1 || out.Instances[0]["id"] != inst.ID {
			t.Fatalf("instances: %s", rec.Body.String())
		}
		return out.Instances[0]
	}

	// An idle instance: inactive, and the old fields keep their meaning.
	row := list()
	if row["state"] != "inactive" || row["busy"] != false || row["running"] != false || row["phase"] != "idle" || row["waiting"] != "" {
		t.Fatalf("idle row: %#v", row)
	}

	// Background job of the instance: the reported bug — active, not busy=false.
	jobAgent := startTestBackgroundJob(t, Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: instanceMainThreadID, WorkspaceRoot: t.TempDir()})
	row = list()
	if row["state"] != "active" || row["busy"] != true || row["running"] != true || row["phase"] != "running" {
		t.Fatalf("background job row: %#v", row)
	}
	// The overview reads the same shared state: the instance stays listed even
	// when its last update is older than the window.
	ageAgent(t, inst.ID, time.Now().Add(-72*time.Hour))
	rec := httptest.NewRecorder()
	h.handleOverview(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("overview: %d %s", rec.Code, rec.Body.String())
	}
	var ov struct {
		Agents []overviewAgent `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.Agents) != 1 || ov.Agents[0].ID != inst.ID || ov.Agents[0].Phase != "running" {
		t.Fatalf("overview with background job: %#v", ov.Agents)
	}
	jobAgent.jobStopTool(`{"job_id":"job-1"}`)

	// A queued message reads waiting, not inactive.
	if err := enqueueAgentMessage(inst.ID, "please look", "", "message"); err != nil {
		t.Fatal(err)
	}
	row = list()
	if row["state"] != "waiting" || row["phase"] != "waiting" || row["waiting"] != "message" || row["busy"] != false {
		t.Fatalf("waiting row: %#v", row)
	}
	_ = os.Remove(agentInstanceQueuePath(inst.ID))

	// A paused instance (wakes held) stays paused.
	m, err := readAgentInstanceMeta(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.WakesHeld = true
	if err := writeAgentInstanceMeta(m); err != nil {
		t.Fatal(err)
	}
	row = list()
	if row["state"] != "inactive" || row["phase"] != "paused" || row["waiting"] != "" {
		t.Fatalf("paused row: %#v", row)
	}
}
