package main

import (
	"strings"
	"sync"
	"time"
)

// unitActivity is the one vocabulary for what a unit — a chat thread or an
// agent instance — is doing right now:
//
//	active   a run/turn executes a model or tool step for the unit, or a
//	         background job started by the unit is still running
//	waiting  nothing executes, but something will wake the unit: a queued
//	         message, a due alarm, a wake-capable watch, or a pending approval
//	         (Needs-you)
//	inactive neither
//
// Precedence: active > waiting > inactive. Every consumer (health, session,
// threads, agent instances, host worker pulse, overview, UI lamps) derives its
// busy flag, phase and label from unitActivityState instead of keeping its own
// copy of the rule.
type unitActivity string

const (
	activityActive   unitActivity = "active"
	activityWaiting  unitActivity = "waiting"
	activityInactive unitActivity = "inactive"
)

// instanceMainThreadID is the fixed thread id of an agent instance.
const instanceMainThreadID = "main"

// unitActivityFacts are the observable facts of one unit. The rule that turns
// them into active / waiting / inactive lives only in unitActivityState.
type unitActivityFacts struct {
	// Running is true while a run/turn holds the unit (model or tool step).
	Running bool
	// BackgroundJobs is true while a background job started by this unit still
	// runs. A job of another unit never counts.
	BackgroundJobs bool
	// Wait is the waiting reason from unitWaitKind, "" when nothing will wake
	// the unit.
	Wait string
	// Paused holds wakes (agent instance). It is not a fourth state: the UI
	// phase keeps "paused" distinguishable, and a paused unit counts as
	// inactive because nothing will wake it until it is resumed.
	Paused bool
}

// unitWaitFacts are the pending wake sources of one unit.
type unitWaitFacts struct {
	Message  bool // a queued message waits for its run
	Alarm    bool // a due alarm / time watch
	Watch    bool // a watch that can still wake the unit
	Approval bool // a pending approval / Needs-you
}

// unitWaitKind is the one waiting reason of a unit: message, then alarm, then
// watch, then approval; "" when nothing will wake it. The same order applies to
// a chat thread and an agent instance.
func unitWaitKind(w unitWaitFacts) string {
	switch {
	case w.Message:
		return "message"
	case w.Alarm:
		return "alarm"
	case w.Watch:
		return "watch"
	case w.Approval:
		return "approval"
	}
	return ""
}

// unitActivityState is the single computation of the three-way unit activity
// state. Precedence active > waiting > inactive: a running turn or a running
// background job of this unit is active; a unit with a pending wake source is
// waiting; otherwise inactive. Held wakes (paused) are inactive because nothing
// will wake the unit while they are held.
func unitActivityState(f unitActivityFacts) unitActivity {
	if f.Running || f.BackgroundJobs {
		return activityActive
	}
	if f.Paused {
		return activityInactive
	}
	if f.Wait != "" {
		return activityWaiting
	}
	return activityInactive
}

// valid reports whether act is one of the three defined activity values.
func (a unitActivity) valid() bool {
	return a == activityActive || a == activityWaiting || a == activityInactive
}

// instanceBoardActivity is the activity state of an agent instance for the host
// agent board and overview. A live worker reports its own shared computation in
// its health pulse; without one the host reads the same disk facts the worker
// would read (queue, watches, alarms) and the instance metadata (wakes held).
func instanceBoardActivity(m AgentInstanceMeta, pulse workerPulse, approval bool, now time.Time) (unitActivity, string) {
	if pulse.Activity.valid() {
		return pulse.Activity, pulse.Waiting
	}
	wait := unitWaitKind(instanceWaitFacts(m.ID, now, approval))
	act := unitActivityState(unitActivityFacts{Wait: wait, Paused: m.WakesHeld})
	return act, unitWaitingReason(act, wait)
}

// unitWaitingReason is the "waiting" field of a unit: only a waiting unit names
// what will wake it; an active or inactive one has none.
func unitWaitingReason(act unitActivity, wait string) string {
	if act == activityWaiting {
		return wait
	}
	return ""
}

// unitStateLabel maps the one activity state to the wire value of the older
// "state" fields of /api/health, /api/threads and /api/session: running only
// while active, idle otherwise. New consumers read the three-way value.
func unitStateLabel(act unitActivity) string {
	if act == activityActive {
		return "running"
	}
	return "idle"
}

// threadUnitKey is the unit key of a workspace chat. It matches watchPlace.key
// so a watch and a background job name the same unit.
func threadUnitKey(workspaceID, threadID string) string {
	return threadWatchPlace(workspaceID, threadID).key
}

// instanceUnitKey is the unit key of an agent instance; it matches
// watchPlace.key for an instance.
func instanceUnitKey(instanceID string) string {
	return strings.TrimSpace(instanceID)
}

// watchWaitFacts reads one watch file and reports whether a due alarm and a
// wake-capable watch are pending. Only a watch that can still wake counts: not
// switched off, not ended, and a one-shot time watch not past the replay
// window (watchActive), so the waiting map and the agent board agree with
// watchFileCanWake.
func watchWaitFacts(path string, now time.Time) (alarm, watch bool) {
	list, err := readWatches(path)
	if err != nil {
		return false, false
	}
	for _, w := range list {
		if !watchActive(w, now) {
			continue
		}
		watch = true
		if watchIsTime(w) && !w.FireAt.After(now) {
			alarm = true
		}
	}
	return alarm, watch
}

// threadWaitFacts gathers the wake sources of one workspace chat from disk: its
// queue file and its watch file. A pending approval lives in memory on the
// worker and is passed in by the caller.
func threadWaitFacts(workspaceID, threadID string, now time.Time, approval bool) unitWaitFacts {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(threadID) == "" {
		return unitWaitFacts{}
	}
	alarm, watch := watchWaitFacts(threadWatchesPath(workspaceID, threadID), now)
	return unitWaitFacts{
		Message:  threadQueueHasItems(workspaceID, threadID),
		Alarm:    alarm,
		Watch:    watch,
		Approval: approval,
	}
}

// instanceWaitFacts gathers the same wake sources for an agent instance.
func instanceWaitFacts(instanceID string, now time.Time, approval bool) unitWaitFacts {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return unitWaitFacts{}
	}
	alarm, watch := watchWaitFacts(agentInstanceWatchesPath(instanceID), now)
	return unitWaitFacts{
		Message:  agentQueuePending(instanceID),
		Alarm:    alarm,
		Watch:    watch,
		Approval: approval,
	}
}

// runningUnitJobs holds the background exec jobs that are still running per
// unit key. A workspace chat gets a fresh run agent (and job store) per run, so
// a unit's running jobs cannot be read from one agent: this registry is the one
// place the activity state asks whether a background job of the unit runs.
var runningUnitJobs = struct {
	sync.Mutex
	byUnit map[string]map[*execJob]struct{}
}{byUnit: map[string]map[*execJob]struct{}{}}

func noteUnitJobRunning(unitKey string, job *execJob, running bool) {
	if unitKey == "" || job == nil {
		return
	}
	runningUnitJobs.Lock()
	defer runningUnitJobs.Unlock()
	if !running {
		if bucket := runningUnitJobs.byUnit[unitKey]; bucket != nil {
			delete(bucket, job)
			if len(bucket) == 0 {
				delete(runningUnitJobs.byUnit, unitKey)
			}
		}
		return
	}
	bucket := runningUnitJobs.byUnit[unitKey]
	if bucket == nil {
		bucket = map[*execJob]struct{}{}
		runningUnitJobs.byUnit[unitKey] = bucket
	}
	bucket[job] = struct{}{}
}

// unitHasRunningJobs reports whether a background job of this unit is still
// running. A job of another unit never counts.
func unitHasRunningJobs(unitKey string) bool {
	if unitKey == "" {
		return false
	}
	runningUnitJobs.Lock()
	defer runningUnitJobs.Unlock()
	return len(runningUnitJobs.byUnit[unitKey]) > 0
}

// unitHasRunningJobsIn reports whether any unit whose key starts with prefix has
// a background job still running (used for the workspace worker aggregate).
func unitHasRunningJobsIn(prefix string) bool {
	if prefix == "" {
		return false
	}
	runningUnitJobs.Lock()
	defer runningUnitJobs.Unlock()
	for key, bucket := range runningUnitJobs.byUnit {
		if len(bucket) > 0 && strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// unitActivityKeyForAgent is the unit key of the thread or agent instance an
// agent works for; "" when the agent has no unit (a bare test agent).
func unitActivityKeyForAgent(a *Agent) string {
	if a == nil {
		return ""
	}
	if p, ok := a.watchPlace(); ok {
		return p.key
	}
	return ""
}

// unitApprovalLocked reports a pending approval of one chat of this worker.
// Callers hold s.mu.
func (s *appServer) unitApprovalLocked(threadID string) bool {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return false
	}
	if run := s.runs[threadID]; run != nil && run.Approval != nil {
		return true
	}
	if p := s.approvals[threadID]; p != nil {
		if clear, _ := p["clear"].(bool); clear {
			return false
		}
		return true
	}
	return false
}

// unitActivityOf computes the one activity state of one unit of this worker: the
// agent instance when instanceID is set, otherwise the workspace chat thread
// threadID. The rule itself is unitActivityState; this only gathers the facts
// the running worker knows. The second result is the waiting reason, "" unless
// the unit waits.
func (s *appServer) unitActivityOf(workspaceID, threadID, instanceID string, now time.Time) (unitActivity, string) {
	workspaceID = strings.TrimSpace(workspaceID)
	threadID = strings.TrimSpace(threadID)
	instanceID = strings.TrimSpace(instanceID)

	s.mu.Lock()
	running := threadID != "" && s.runs[threadID] != nil
	approval := s.unitApprovalLocked(threadID)
	s.mu.Unlock()

	var (
		unitKey string
		wait    unitWaitFacts
		paused  bool
	)
	if instanceID != "" {
		unitKey = instanceUnitKey(instanceID)
		wait = instanceWaitFacts(instanceID, now, approval)
		paused = agentWakesHeld(instanceID)
	} else if workspaceID != "" && threadID != "" {
		unitKey = threadUnitKey(workspaceID, threadID)
		wait = threadWaitFacts(workspaceID, threadID, now, approval)
	}
	act := unitActivityState(unitActivityFacts{
		Running:        running,
		BackgroundJobs: unitHasRunningJobs(unitKey),
		Wait:           unitWaitKind(wait),
		Paused:         paused,
	})
	return act, unitWaitingReason(act, unitWaitKind(wait))
}

// workerActivity aggregates the activity of every unit a worker serves. An
// agent-instance worker has exactly one unit; a workspace worker has its chat
// threads. active > waiting > inactive, like a single unit.
func (s *appServer) workerActivity(now time.Time) (unitActivity, string) {
	if s == nil || s.agent == nil {
		return activityInactive, ""
	}
	ws := strings.TrimSpace(s.agent.Cfg.WorkspaceID)
	if id := strings.TrimSpace(s.agent.Cfg.AgentInstanceID); id != "" {
		return s.unitActivityOf(ws, instanceMainThreadID, id, now)
	}
	if ws == "" {
		return activityInactive, ""
	}
	// A run or a background job needs no disk scan. A read error on the thread
	// list counts as no waiting thread, the same way the watch readers treat a
	// read error as no watch.
	if len(s.threadIDsRunning()) > 0 || unitHasRunningJobsIn("thread:"+ws+"/") {
		return activityActive, ""
	}
	threads, err := listThreads(ws)
	if err != nil {
		return activityInactive, ""
	}
	for _, th := range threads {
		act, wait := s.unitActivityOf(ws, th.ID, "", now)
		if act == activityWaiting {
			return activityWaiting, wait
		}
		if act == activityActive {
			return activityActive, ""
		}
	}
	return activityInactive, ""
}

// otherUnitActive reports whether another chat thread of this workspace is
// active: a run holds it or a background job of it still runs. It is the
// existing "background_busy" meaning of GET /api/session, derived from the same
// facts as the unit activity state instead of the run map alone.
func (s *appServer) otherUnitActive(threadID string) bool {
	if s == nil || s.agent == nil || strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		return false
	}
	ws := strings.TrimSpace(s.agent.Cfg.WorkspaceID)
	if ws == "" {
		return false
	}
	threadID = strings.TrimSpace(threadID)
	s.mu.Lock()
	for tid := range s.runs {
		if tid != threadID {
			s.mu.Unlock()
			return true
		}
	}
	s.mu.Unlock()
	prefix := "thread:" + ws + "/"
	runningUnitJobs.Lock()
	defer runningUnitJobs.Unlock()
	for key, bucket := range runningUnitJobs.byUnit {
		if len(bucket) > 0 && strings.HasPrefix(key, prefix) && strings.TrimPrefix(key, prefix) != threadID {
			return true
		}
	}
	return false
}

// threadWaitingReasons is the response-only "waiting" map of GET /api/threads on
// the worker: thread id → why the chat will wake (message, alarm, watch,
// approval), derived from the one unit computation. A chat that runs, waits for
// nothing, or has its wakes held is not in the map.
func (s *appServer) threadWaitingReasons(workspaceID string, list []ThreadMeta, now time.Time) map[string]string {
	waiting := map[string]string{}
	for _, th := range list {
		act, wait := s.unitActivityOf(workspaceID, th.ID, "", now)
		if act == activityWaiting && wait != "" {
			waiting[th.ID] = wait
		}
	}
	return waiting
}

// threadDiskWaitingMap is the same waiting map for the host path, which reads
// threads from disk and holds no run of them. A pending approval is passed by
// the caller when it knows one for the chat.
func threadDiskWaitingMap(workspaceID string, list []ThreadMeta, now time.Time, approval func(threadID string) bool) map[string]string {
	waiting := map[string]string{}
	for _, th := range list {
		approved := approval != nil && approval(th.ID)
		wait := unitWaitKind(threadWaitFacts(workspaceID, th.ID, now, approved))
		if unitActivityState(unitActivityFacts{Wait: wait}) == activityWaiting {
			waiting[th.ID] = wait
		}
	}
	return waiting
}
