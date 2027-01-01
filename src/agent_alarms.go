package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AgentWatch is a persisted wake for an agent instance.
// A time watch fires on the clock. An interval watch runs its steps.
// A file or command watch waits for an event.
type AgentWatch struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind,omitempty"` // time, interval, file, command; empty is time
	FireAt    time.Time     `json:"fire_at"`
	Message   string        `json:"message"`
	Every     time.Duration `json:"every_ns,omitempty"`
	EveryRaw  string        `json:"every,omitempty"`
	Condition string        `json:"condition,omitempty"` // equals, changed, or empty
	Value     string        `json:"value,omitempty"`
	Steps     []WatchStep   `json:"steps,omitempty"`
	Path      string        `json:"path,omitempty"`
	Command   string        `json:"command,omitempty"`
	// JobID is the background exec job a job watch waits for.
	JobID  string `json:"job_id,omitempty"`
	Last   string `json:"last,omitempty"`
	Seen   bool   `json:"seen,omitempty"`
	Exited string `json:"exited,omitempty"`
	// Disabled is a watch the user switched off. It stays in the file so it can
	// be switched on again, but no runner arms it.
	Disabled bool `json:"disabled,omitempty"`
	// FiredAt marks a one-shot time watch whose wake is already in the queue.
	// It keeps a restart from queuing the same wake twice.
	FiredAt time.Time `json:"fired_at,omitempty"`
}

// WatchStep is one tool call in a watch chain.
type WatchStep struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	// Keep marks the step whose result a wake delivers, so a check and its
	// payload can come from different steps. Without it the last result is sent.
	Keep bool `json:"keep,omitempty"`
}

// AgentAlarm is the old name of a time watch.
type AgentAlarm = AgentWatch

func agentInstanceWatchesPath(id string) string {
	return filepath.Join(agentInstanceDir(id), "watches.json")
}

// threadWatchesPath is where a workspace thread keeps its watches.
func threadWatchesPath(workspaceID, threadID string) string {
	return filepath.Join(threadDir(workspaceID, threadID), "watches.json")
}

// threadWatchPlace is the watch place of one workspace chat. A chat keeps the
// same watches an agent instance does.
func threadWatchPlace(workspaceID, threadID string) watchPlace {
	return watchPlace{
		key:    "thread:" + workspaceID + "/" + threadID,
		path:   threadWatchesPath(workspaceID, threadID),
		ws:     workspaceID,
		thread: threadID,
	}
}

// watchPlace is where one chat stores its watches and where a match is delivered.
type watchPlace struct {
	key      string
	path     string
	instance string
	ws       string
	thread   string
}

func (a *Agent) watchPlace() (watchPlace, bool) {
	if a == nil {
		return watchPlace{}, false
	}
	if id := strings.TrimSpace(a.Cfg.AgentInstanceID); id != "" {
		return watchPlace{key: id, path: agentInstanceWatchesPath(id), instance: id}, true
	}
	ws := strings.TrimSpace(a.Cfg.WorkspaceID)
	thread := strings.TrimSpace(a.Cfg.ThreadID)
	if ws == "" || thread == "" || !isWorkspaceThreadID(thread) {
		return watchPlace{}, false
	}
	return threadWatchPlace(ws, thread), true
}

func (p watchPlace) held() bool {
	return p.instance != "" && agentWakesHeld(p.instance)
}

// threadPlace reports a workspace thread rather than an agent instance.
func (p watchPlace) threadPlace() bool {
	return p.instance == "" && p.thread != ""
}

func (p watchPlace) enqueue(watchID, message, body string) {
	text := strings.TrimSpace(body)
	message = strings.TrimSpace(message)
	if message != "" {
		if text != "" {
			text += "\n\n"
		}
		text += message
	}
	if text == "" {
		return
	}
	// One pending wake per watch: a newer result joins the queued wake instead of
	// starting one run per output line.
	if watchID != "" {
		if old := p.takeWatchWakes(watchID); len(old) > 0 {
			if prev := strings.TrimSpace(old[len(old)-1].Text); prev != "" {
				text = prev + "\n" + text
			}
		}
	}
	if p.instance != "" {
		_ = enqueueAgentQueueItem(p.instance, AgentQueueItem{Text: text, From: "watch", Kind: "watch", WatchID: watchID})
		return
	}
	_ = enqueueThreadWake(p.ws, p.thread, text, watchID, 0)
}

// enqueueJob queues a background job's finish wake. Parallel jobs finishing in
// the same burst share one pending wake instead of starting one run each.
func (p watchPlace) enqueueJob(message, body string) {
	text := strings.TrimSpace(body)
	message = strings.TrimSpace(message)
	if message != "" {
		if text != "" {
			text += "\n\n"
		}
		text += message
	}
	if text == "" {
		return
	}
	if old := p.takeQueueItems(func(it AgentQueueItem) bool {
		return it.From == "job" && it.Kind == "watch"
	}); len(old) > 0 {
		prev := ""
		for _, it := range old {
			if s := strings.TrimSpace(it.Text); s != "" {
				if prev != "" {
					prev += "\n"
				}
				prev += s
			}
		}
		if prev != "" {
			text = prev + "\n" + text
		}
	}
	if p.instance != "" {
		_ = enqueueAgentQueueItem(p.instance, AgentQueueItem{Text: text, From: "job", Kind: "watch"})
		return
	}
	_ = enqueueThreadItem(p.ws, p.thread, AgentQueueItem{Text: text, From: "job", Kind: "watch"})
}

var agentAlarmsMu sync.Mutex

func readAgentAlarms(instanceID string) ([]AgentAlarm, error) {
	return readWatches(agentInstanceWatchesPath(instanceID))
}

func readWatches(path string) ([]AgentWatch, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []AgentWatch
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func writeAgentAlarms(instanceID string, list []AgentAlarm) error {
	return writeWatches(agentInstanceWatchesPath(instanceID), list)
}

// watchPlaceAlive reports a directory that still owns its watches: an agent
// instance keeps meta.json, a workspace thread keeps thread.json.
func watchPlaceAlive(dir string) error {
	for _, name := range []string{"meta.json", "thread.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return nil
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return fmt.Errorf("watch place is gone")
}

func writeWatches(path string, list []AgentWatch) error {
	dir := filepath.Dir(path)
	if err := watchPlaceAlive(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if list == nil {
		list = []AgentWatch{}
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func addAgentAlarm(instanceID string, fireAt time.Time, message string, every time.Duration) (AgentAlarm, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Alarm fired."
	}
	if fireAt.Before(time.Now().Add(-time.Second)) {
		return AgentAlarm{}, fmt.Errorf("fire time is in the past")
	}
	if every < 0 {
		every = 0
	}
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readAgentAlarms(instanceID)
	if err != nil {
		return AgentAlarm{}, err
	}
	al := AgentAlarm{
		ID:      newStampedID("watch"),
		Kind:    "time",
		FireAt:  fireAt.UTC(),
		Message: message,
		Every:   every,
	}
	if every > 0 {
		al.EveryRaw = every.String()
	}
	list = append(list, al)
	if err := writeAgentAlarms(instanceID, list); err != nil {
		return AgentAlarm{}, err
	}
	return al, nil
}

func cancelAgentAlarm(instanceID, alarmID string) error {
	alarmID = strings.TrimSpace(alarmID)
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readAgentAlarms(instanceID)
	if err != nil {
		return err
	}
	out := list[:0]
	found := false
	for _, a := range list {
		if a.ID == alarmID {
			found = true
			continue
		}
		out = append(out, a)
	}
	if !found {
		return fmt.Errorf("unknown alarm %q", alarmID)
	}
	return writeAgentAlarms(instanceID, out)
}

// agentAlarmDue reports a wake time that has arrived. It does not change the file.
func agentAlarmDue(instanceID string, now time.Time) bool {
	list, err := readAgentAlarms(instanceID)
	if err != nil {
		return false
	}
	for _, a := range list {
		if watchIsTime(a) && !a.FireAt.After(now) {
			return true
		}
	}
	return false
}

func dueAgentAlarms(instanceID string, now time.Time) ([]AgentAlarm, error) {
	return dueWatches(agentInstanceWatchesPath(instanceID), now)
}

func dueWatches(path string, now time.Time) ([]AgentWatch, error) {
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return nil, err
	}
	var due []AgentAlarm
	remain := make([]AgentAlarm, 0, len(list))
	changed := false
	for _, a := range list {
		if !watchIsTime(a) || a.FireAt.After(now) || watchOff(a) {
			remain = append(remain, a)
			continue
		}
		expired := now.Sub(a.FireAt) > missedWakeMaxAge
		every := a.Every
		if every <= 0 && a.EveryRaw != "" {
			every, _ = time.ParseDuration(a.EveryRaw)
		}
		if every > 0 {
			next := a
			next.FireAt = now.Add(every).UTC()
			next.Every = every
			remain = append(remain, next)
			changed = true
			if !expired {
				due = append(due, a)
			}
			continue
		}
		// A one-shot wake older than missedWakeMaxAge is dropped like a thread
		// watch, instead of starting a run for work that is long past.
		changed = true
		if !expired {
			due = append(due, a)
		}
	}
	if changed {
		if err := writeWatches(path, remain); err != nil {
			return nil, err
		}
	}
	return due, nil
}

func watchIsTime(w AgentWatch) bool {
	return w.Kind == "" || w.Kind == "time"
}

// watchOff reports a watch that no runner arms: switched off by the user or
// ended. It stays in the file so it can be switched on again.
func watchOff(w AgentWatch) bool {
	return w.Disabled || w.Exited != ""
}

// watchActive reports a watch that will still fire: not switched off, not
// ended, and not a one-shot whose moment lies past the replay window.
func watchActive(w AgentWatch, now time.Time) bool {
	if watchOff(w) {
		return false
	}
	if !watchIsTime(w) || w.Every > 0 || w.EveryRaw != "" {
		return true
	}
	// A queued wake is handled by its run even when its moment is long past.
	return !w.FiredAt.IsZero() || !w.FireAt.Add(missedWakeMaxAge).Before(now)
}

// watchListCanWake reports whether a chat's watch list holds at least one
// watch that can still wake it. The rule is watchActive over every watch kind,
// so a pending time watch counts as well as a running process watch.
func watchListCanWake(list []AgentWatch, now time.Time) bool {
	for _, w := range list {
		if watchActive(w, now) {
			return true
		}
	}
	return false
}

// watchFileCanWake reads one chat's watch file and reports whether it holds a
// watch that can still wake the chat. A missing file means no watches; an
// unreadable or malformed file counts as none too, the same way threadWakeDue
// and agentWatchNeedsProcess treat a read error.
func watchFileCanWake(path string, now time.Time) bool {
	list, err := readWatches(path)
	if err != nil {
		return false
	}
	return watchListCanWake(list, now)
}

// threadWaitingMap is the response-only "waiting" field of GET /api/threads:
// thread id → "watch" for every thread whose watches can still wake it. It is
// derived from the thread watch files on each request and never stored in
// ThreadMeta or thread.json.
func threadWaitingMap(workspaceID string, list []ThreadMeta, now time.Time) map[string]string {
	waiting := map[string]string{}
	for _, th := range list {
		if watchFileCanWake(threadWatchesPath(workspaceID, th.ID), now) {
			waiting[th.ID] = "watch"
		}
	}
	return waiting
}

// instanceWaitingMap is the same response-only "waiting" field for an agent
// instance's fixed main thread, read from the agent instance's watch file.
func instanceWaitingMap(instanceID string, now time.Time) map[string]string {
	waiting := map[string]string{}
	if watchFileCanWake(agentInstanceWatchesPath(instanceID), now) {
		waiting["main"] = "watch"
	}
	return waiting
}

// threadWakeDue reports a due time watch of one thread without touching it.
func threadWakeDue(workspaceID, threadID string, now time.Time) bool {
	list, err := readWatches(threadWatchesPath(workspaceID, threadID))
	if err != nil {
		return false
	}
	for _, w := range list {
		if watchIsTime(w) && !w.Disabled && w.Exited == "" && !w.FireAt.After(now) {
			return true
		}
	}
	return false
}

// missedWakeMaxAge bounds a startup replay: a wake older than this is dropped
// instead of starting a run for work that is long past.
const missedWakeMaxAge = 24 * time.Hour

// fireDueThreadWatches queues the time watches of one thread that are due.
// A one-shot watch stays in the file with FiredAt set until its run succeeds,
// so a restart replays a wake instead of forgetting it. A wake older than
// missedWakeMaxAge is dropped rather than queued.
func fireDueThreadWatches(workspaceID, threadID string, now time.Time) (int, error) {
	path := threadWatchesPath(workspaceID, threadID)
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return 0, err
	}
	if len(list) == 0 {
		return 0, nil
	}
	remain := make([]AgentWatch, 0, len(list))
	fired := 0
	changed := false
	for _, w := range list {
		if !watchIsTime(w) || w.FireAt.After(now) || watchOff(w) {
			remain = append(remain, w)
			continue
		}
		expired := now.Sub(w.FireAt) > missedWakeMaxAge
		every := w.Every
		if every <= 0 && w.EveryRaw != "" {
			every, _ = time.ParseDuration(w.EveryRaw)
		}
		if every > 0 {
			// A recurring watch moves on even when one occurrence is missed.
			next := now.Add(every).UTC()
			if expired {
				w.FireAt = next
				w.Every = every
				w.FiredAt = time.Time{}
				changed = true
				remain = append(remain, w)
				continue
			}
			if err := enqueueThreadWake(workspaceID, threadID, w.Message, w.ID, 0); err == nil {
				w.FireAt = next
				w.Every = every
				w.FiredAt = time.Time{}
				changed = true
				fired++
			}
			remain = append(remain, w)
			continue
		}
		if !w.FiredAt.IsZero() {
			// Already queued once. Keep it while its run is pending, and let it
			// go once the wake is too old to matter.
			if expired {
				changed = true
				continue
			}
			remain = append(remain, w)
			continue
		}
		if expired {
			changed = true
			continue
		}
		if err := enqueueThreadWake(workspaceID, threadID, w.Message, w.ID, 0); err != nil {
			remain = append(remain, w)
			continue
		}
		w.FiredAt = now.UTC()
		changed = true
		remain = append(remain, w)
		fired++
	}
	if changed {
		if err := writeWatches(path, remain); err != nil {
			return fired, err
		}
	}
	return fired, nil
}

// dropThreadWatch removes a watch from a thread after its wake was handled.
func dropThreadWatch(workspaceID, threadID, watchID string) error {
	watchID = strings.TrimSpace(watchID)
	if watchID == "" {
		return nil
	}
	path := threadWatchesPath(workspaceID, threadID)
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil || len(list) == 0 {
		return err
	}
	out := make([]AgentWatch, 0, len(list))
	removed := false
	for _, w := range list {
		if w.ID == watchID && !w.FiredAt.IsZero() && w.Every <= 0 {
			removed = true
			continue
		}
		out = append(out, w)
	}
	if !removed {
		return nil
	}
	return writeWatches(path, out)
}

// agentWatchNeedsProcess reports a watch that runs only while this worker is up.
func agentWatchNeedsProcess(instanceID string) bool {
	list, err := readAgentAlarms(instanceID)
	if err != nil {
		return false
	}
	for _, w := range list {
		switch w.Kind {
		case "interval", "file", "command":
			if !watchOff(w) {
				return true
			}
		}
	}
	return false
}

// parseAlarmWhen accepts:
//   - relative: "in 2m", "in 1h30m", or bare Go duration "2m"
//   - repeating: "every 30s" (first fire after one interval, then repeats)
//   - absolute clock today/tomorrow local: "at 15:04", "at 3:04pm"
//   - RFC3339 timestamp
//
// every is non-zero for repeating alarms.
func parseAlarmWhen(raw string, now time.Time) (fireAt time.Time, every time.Duration, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, 0, fmt.Errorf("when required")
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "every ") {
		d, e := time.ParseDuration(strings.TrimSpace(raw[6:]))
		if e != nil {
			return time.Time{}, 0, fmt.Errorf("every duration: %w", e)
		}
		if d <= 0 {
			return time.Time{}, 0, fmt.Errorf("duration must be positive")
		}
		return now.Add(d), d, nil
	}
	if strings.HasPrefix(lower, "in ") {
		d, e := time.ParseDuration(strings.TrimSpace(raw[3:]))
		if e != nil {
			return time.Time{}, 0, fmt.Errorf("relative duration: %w", e)
		}
		if d <= 0 {
			return time.Time{}, 0, fmt.Errorf("duration must be positive")
		}
		return now.Add(d), 0, nil
	}
	if strings.HasPrefix(lower, "at ") {
		clock := strings.TrimSpace(raw[3:])
		for _, layout := range []string{"15:04", "15:04:05", "3:04pm", "3:04:05pm", "3:04PM", "3:04:05PM"} {
			t, e := time.ParseInLocation(layout, clock, now.Location())
			if e != nil {
				continue
			}
			cand := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), t.Second(), 0, now.Location())
			if !cand.After(now) {
				cand = cand.Add(24 * time.Hour)
			}
			return cand, 0, nil
		}
		return time.Time{}, 0, fmt.Errorf("absolute time: use HH:MM")
	}
	if t, e := time.Parse(time.RFC3339, raw); e == nil {
		return t, 0, nil
	}
	if d, e := time.ParseDuration(raw); e == nil && d > 0 {
		return now.Add(d), 0, nil
	}
	return time.Time{}, 0, fmt.Errorf("when: use \"in 2m\", \"every 30s\", \"at 15:04\", duration, or RFC3339")
}
