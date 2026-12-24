package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// watchHub keeps the processes and file watches of one watch place: an agent
// instance or a workspace chat. Both use the same rules.
type watchHub struct {
	mu       sync.Mutex
	place    watchPlace
	busy     map[string]bool
	cmds     map[string]*exec.Cmd
	files    map[string]*fsnotify.Watcher
	jobStops map[string]chan struct{}
}

var watchHubs sync.Map

func watchHubFor(key string) *watchHub {
	v, _ := watchHubs.LoadOrStore(strings.TrimSpace(key), &watchHub{})
	return v.(*watchHub)
}

func (h *watchHub) tryStart(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy == nil {
		h.busy = map[string]bool{}
	}
	if h.busy[id] {
		return false
	}
	h.busy[id] = true
	return true
}

func (h *watchHub) finish(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy != nil {
		delete(h.busy, id)
	}
}

// bind remembers where this hub runs, so a stop can forget the stored pid even
// when the caller only knows the watch id.
func (h *watchHub) bind(p watchPlace) {
	if p.path == "" {
		return
	}
	h.mu.Lock()
	if h.place.path == "" {
		h.place = p
	}
	h.mu.Unlock()
}

func (h *watchHub) stop(id string) {
	h.mu.Lock()
	cmd := h.cmds[id]
	watcher := h.files[id]
	jobStop := h.jobStops[id]
	place := h.place
	delete(h.cmds, id)
	delete(h.files, id)
	delete(h.jobStops, id)
	h.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		killProcessGroup(cmd.Process.Pid)
		forgetWatchPID(place, id)
	}
	if watcher != nil {
		_ = watcher.Close()
	}
	if jobStop != nil {
		close(jobStop)
	}
}

func (h *watchHub) stopAll() {
	h.mu.Lock()
	ids := make([]string, 0, len(h.cmds)+len(h.files)+len(h.jobStops))
	seen := map[string]bool{}
	for id := range h.cmds {
		seen[id] = true
		ids = append(ids, id)
	}
	for id := range h.files {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for id := range h.jobStops {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.stop(id)
	}
}

// stopPlaceWatches ends every watch of one place and kills its processes.
func stopPlaceWatches(p watchPlace) {
	if p.key == "" {
		return
	}
	if v, ok := watchHubs.LoadAndDelete(p.key); ok {
		v.(*watchHub).stopAll()
	}
	killStoredWatchPIDs(p)
}

func stopInstanceWatches(instanceID string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	stopPlaceWatches(watchPlace{key: instanceID, path: agentInstanceWatchesPath(instanceID), instance: instanceID})
}

// stopThreadWatches ends every watch of one workspace chat.
func stopThreadWatches(workspaceID, threadID string) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(threadID) == "" {
		return
	}
	stopPlaceWatches(threadWatchPlace(workspaceID, threadID))
}

var watchPIDMu sync.Mutex

// watchPIDPath sits beside the watches of one place, so a thread keeps its own
// process list next to its thread directory.
func watchPIDPath(place watchPlace) string {
	if place.path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(place.path), "watch-pids.json")
}

func readWatchPIDs(place watchPlace) map[string]int {
	path := watchPIDPath(place)
	if path == "" {
		return map[string]int{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return map[string]int{}
	}
	var m map[string]int
	if json.Unmarshal(b, &m) != nil || m == nil {
		return map[string]int{}
	}
	return m
}

func writeWatchPIDs(place watchPlace, m map[string]int) {
	path := watchPIDPath(place)
	if path == "" {
		return
	}
	if len(m) == 0 {
		_ = os.Remove(path)
		return
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func rememberWatchPID(place watchPlace, watchID string, pid int) {
	watchID = strings.TrimSpace(watchID)
	if watchPIDPath(place) == "" || watchID == "" || pid <= 0 {
		return
	}
	watchPIDMu.Lock()
	defer watchPIDMu.Unlock()
	m := readWatchPIDs(place)
	m[watchID] = pid
	writeWatchPIDs(place, m)
}

func forgetWatchPID(place watchPlace, watchID string) {
	watchID = strings.TrimSpace(watchID)
	if watchPIDPath(place) == "" || watchID == "" {
		return
	}
	watchPIDMu.Lock()
	defer watchPIDMu.Unlock()
	m := readWatchPIDs(place)
	if _, ok := m[watchID]; !ok {
		return
	}
	delete(m, watchID)
	writeWatchPIDs(place, m)
}

func killStoredWatchPIDs(place watchPlace) {
	watchPIDMu.Lock()
	m := readWatchPIDs(place)
	writeWatchPIDs(place, nil)
	watchPIDMu.Unlock()
	for _, pid := range m {
		if pid > 0 {
			killProcessGroup(pid)
		}
	}
}

// reapStaleWatches kills the watch processes a previous process left behind.
// Nothing else owns those process groups after a restart, and ensureCommand
// would otherwise start a second copy of every command watch.
func reapStaleWatches() {
	if isWorkerRole() {
		return
	}
	var places []watchPlace
	if all, err := listAgentInstances(); err == nil {
		for _, m := range all {
			places = append(places, watchPlace{key: m.ID, path: agentInstanceWatchesPath(m.ID), instance: m.ID})
		}
	}
	if all, err := listWorkspaces(); err == nil {
		for _, ws := range all {
			for _, th := range threadsWithWatches(ws.ID) {
				places = append(places, threadWatchPlace(ws.ID, th))
			}
		}
	}
	for _, p := range places {
		if len(readWatchPIDs(p)) > 0 {
			killStoredWatchPIDs(p)
		}
	}
}

func (a *Agent) ensureLiveWatches() {
	p, ok := a.watchPlace()
	if !ok {
		return
	}
	a.ensureLiveWatchesAt(p)
}

func (a *Agent) ensureLiveWatchesAt(p watchPlace) {
	if a == nil || p.path == "" {
		return
	}
	list, err := readWatches(p.path)
	if err != nil {
		return
	}
	hub := watchHubFor(p.key)
	hub.bind(p)
	live := map[string]bool{}
	for _, w := range list {
		if watchOff(w) {
			continue
		}
		switch w.Kind {
		case "file":
			live[w.ID] = true
			hub.ensureFile(a, p, w)
		case "command":
			live[w.ID] = true
			hub.ensureCommand(a, p, w)
		case "job":
			live[w.ID] = true
			hub.ensureJob(a, p, w)
		}
	}
	hub.stopMissing(live)
}

func (h *watchHub) stopMissing(live map[string]bool) {
	h.mu.Lock()
	var gone []string
	for id := range h.cmds {
		if !live[id] {
			gone = append(gone, id)
		}
	}
	for id := range h.files {
		if !live[id] {
			gone = append(gone, id)
		}
	}
	for id := range h.jobStops {
		if !live[id] {
			gone = append(gone, id)
		}
	}
	h.mu.Unlock()
	for _, id := range gone {
		h.stop(id)
	}
}

func (h *watchHub) ensureFile(a *Agent, p watchPlace, w AgentWatch) {
	h.mu.Lock()
	if h.files == nil {
		h.files = map[string]*fsnotify.Watcher{}
	}
	if _, ok := h.files[w.ID]; ok {
		h.mu.Unlock()
		return
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		h.mu.Unlock()
		return
	}
	if err := watcher.Add(w.Path); err != nil {
		_ = watcher.Close()
		h.mu.Unlock()
		deliverWatchResult(a, p, w.ID, watchChainResult{check: err.Error(), shown: err.Error()})
		return
	}
	h.files[w.ID] = watcher
	h.place = p
	h.mu.Unlock()
	go func() {
		for {
			select {
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				h.onSource(a, p, w.ID, ev.Op.String()+"\t"+ev.Name)
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				if err != nil {
					h.onSource(a, p, w.ID, err.Error())
				}
			}
		}
	}()
}

func (h *watchHub) ensureCommand(a *Agent, p watchPlace, w AgentWatch) {
	h.mu.Lock()
	if h.cmds == nil {
		h.cmds = map[string]*exec.Cmd{}
	}
	if _, ok := h.cmds[w.ID]; ok {
		h.mu.Unlock()
		return
	}
	cmd := shellCommand(selectedShell(), w.Command)
	// A watch command starts where exec starts: in the thread's directory.
	if dir := a.threadDir(); dir != "" {
		cmd.Dir = dir
	}
	setProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		h.mu.Unlock()
		return
	}
	if err := cmd.Start(); err != nil {
		h.mu.Unlock()
		_ = saveWatchProgress(p.path, w.ID, "", false, err.Error())
		if !p.held() {
			p.enqueue(w.ID, w.Message, "command ended: "+err.Error())
		}
		return
	}
	h.cmds[w.ID] = cmd
	h.place = p
	h.mu.Unlock()
	rememberWatchPID(p, w.ID, cmd.Process.Pid)
	go func() {
		readWatchLines(h, a, p, w.ID, stdout)
		_ = cmd.Wait()
		h.mu.Lock()
		still := h.cmds[w.ID] == cmd
		if still {
			delete(h.cmds, w.ID)
		}
		h.mu.Unlock()
		if !still {
			return
		}
		forgetWatchPID(p, w.ID)
		note := "command ended"
		_ = saveWatchProgress(p.path, w.ID, "", false, note)
		if !p.held() {
			p.enqueue(w.ID, w.Message, note)
		}
	}()
}

func readWatchLines(h *watchHub, a *Agent, p watchPlace, id string, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		h.onSource(a, p, id, sc.Text())
	}
}

func (h *watchHub) onSource(a *Agent, p watchPlace, id, text string) {
	if !h.tryStart(id) {
		return
	}
	defer h.finish(id)
	list, err := readWatches(p.path)
	if err != nil {
		return
	}
	var w AgentWatch
	found := false
	for _, item := range list {
		if item.ID == id {
			w = item
			found = true
			break
		}
	}
	if !found || watchOff(w) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, runErr := a.runWatchChain(ctx, w.Steps, text)
	if runErr != nil {
		deliverWatchResult(a, p, id, watchChainResult{check: runErr.Error(), shown: runErr.Error()})
		return
	}
	if len(w.Steps) == 0 {
		result = watchChainResult{check: text, shown: text}
	}
	deliverWatchResult(a, p, id, result)
}

// ensureJob waits for one background exec job and delivers its final status. A
// job watch fires once: the watch is removed when the job has reported or when
// the job no longer exists (a restart forgets in-memory jobs).
func (h *watchHub) ensureJob(a *Agent, p watchPlace, w AgentWatch) {
	if a == nil {
		return
	}
	store := a.jobStore()
	if store == nil {
		return
	}
	stop := make(chan struct{})
	h.mu.Lock()
	if h.jobStops == nil {
		h.jobStops = map[string]chan struct{}{}
	}
	if _, ok := h.jobStops[w.ID]; ok {
		h.mu.Unlock()
		return
	}
	h.jobStops[w.ID] = stop
	h.place = p
	h.mu.Unlock()
	store.mu.Lock()
	job := store.jobs[strings.TrimSpace(w.JobID)]
	running := job != nil && job.running
	store.mu.Unlock()
	if job == nil {
		if deliverWatchResult(a, p, w.ID, watchChainResult{check: "background job is no longer known", shown: "background job " + w.JobID + " is no longer known"}) {
			_ = cancelWatchAt(p.path, w.ID)
		}
		return
	}
	go func() {
		if running {
			select {
			case <-job.done:
			case <-stop:
				return
			}
		}
		h.mu.Lock()
		same := h.jobStops[w.ID] == stop
		if same {
			delete(h.jobStops, w.ID)
		}
		h.mu.Unlock()
		if !same {
			return
		}
		status := formatJobStatus(job, true)
		if deliverWatchResult(a, p, w.ID, watchChainResult{check: status, shown: status}) {
			_ = cancelWatchAt(p.path, w.ID)
		}
	}()
}
