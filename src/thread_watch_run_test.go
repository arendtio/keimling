package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// watchTestWait only bounds a hang in the watch tests below; it is generous for
// slow I/O and parallel go test load and is not a timing assumption.
const watchTestWait = 90 * time.Second

// A chat keeps the same watch kinds an agent instance does, and the pump of a
// workspace worker arms them without an agent instance.
func TestChatArmsACommandWatchLikeAnAgent(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	if got := a.createWatch(`{"when":"","message":"cmd","source":"command","command":"sleep 60"}`); !strings.Contains(got, "(command)") {
		t.Fatalf("chat could not create a command watch: %s", got)
	}
	place := threadWatchPlace(ws.ID, th.ID)
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })

	s := newAppServer(appServerOpts{Agent: &Agent{
		Cfg:  Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true},
		dirs: a.dirTable(),
	}})
	s.armThreadWatches(ws.ID, th.ID, time.Now())

	deadline := time.Now().Add(watchTestWait)
	var pid int
	for time.Now().Before(deadline) {
		for _, n := range readWatchPIDs(place) {
			if n > 0 {
				pid = n
			}
		}
		if pid > 0 && processGroupAlive(pid) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 || !processGroupAlive(pid) {
		t.Fatalf("chat command watch did not start, pid %d", pid)
	}
	stopThreadWatches(ws.ID, th.ID)
	// The killed shell stays a zombie until its reader goroutine reaps it, so
	// the group can look alive for a moment.
	deadline = time.Now().Add(watchTestWait)
	for time.Now().Before(deadline) && processGroupAlive(pid) {
		time.Sleep(20 * time.Millisecond)
	}
	if processGroupAlive(pid) {
		t.Fatalf("chat command %d still running", pid)
	}
	if _, err := os.Stat(watchPIDPath(place)); !os.IsNotExist(err) {
		t.Fatalf("pid file stayed: %v", err)
	}
}

func TestChatFileWatchWakesItsThread(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	if got := a.createWatch(`{"when":"","message":"file","source":"file","path":"` + src + `"}`); !strings.Contains(got, "(file)") {
		t.Fatalf("chat could not create a file watch: %s", got)
	}
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })

	s := newAppServer(appServerOpts{Agent: &Agent{Cfg: Config{
		WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true,
	}}})
	s.armThreadWatches(ws.ID, th.ID, time.Now())
	if err := os.WriteFile(filepath.Join(src, "note.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(watchTestWait)
	var queued []AgentQueueItem
	for time.Now().Before(deadline) {
		queued, err = peekThreadMessages(ws.ID, th.ID)
		if err == nil && len(queued) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(queued) == 0 || !strings.Contains(queued[0].Text, "note.txt") {
		t.Fatalf("chat file watch did not queue a wake: %+v %v", queued, err)
	}
	// A file watch stays armed, so its wake carries no watch id to drop.
	if left, _ := readWatches(threadWatchesPath(ws.ID, th.ID)); len(left) != 1 {
		t.Fatalf("file watch did not stay: %+v", left)
	}
}

func TestChatIntervalWatchRunsItsSteps(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	if got := a.createWatch(`{"when":"every 1s","message":"poll","steps":[{"name":"exec","arguments":"{\"command\":\"echo hi\"}","keep":false}]}`); !strings.Contains(got, "(interval)") {
		t.Fatalf("chat could not create a step watch: %s", got)
	}
	place := threadWatchPlace(ws.ID, th.ID)
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })
	// The chain needs a shell, not a model: an exec step runs on its own.
	s := newAppServer(appServerOpts{Agent: &Agent{Cfg: Config{
		WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true,
	}, dirs: a.dirTable()}})
	s.agent.Cfg.WorkspaceRoot = ws.Root
	// The watch is due at creation time plus one second.
	time.Sleep(1100 * time.Millisecond)
	s.armThreadWatches(ws.ID, th.ID, time.Now())
	deadline := time.Now().Add(watchTestWait)
	var queued []AgentQueueItem
	for time.Now().Before(deadline) {
		queued, err = peekThreadMessages(ws.ID, th.ID)
		if err == nil && len(queued) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(queued) == 0 {
		t.Fatalf("chat interval watch did not queue a wake: %v", err)
	}
	if !strings.Contains(queued[0].Text, "hi") {
		t.Fatalf("step result missing: %+v", queued[0])
	}
	if left, _ := readWatches(place.path); len(left) != 1 || left[0].Kind != "interval" {
		t.Fatalf("interval watch did not stay: %+v", left)
	}
}

// A watch command starts in the thread's directory, like exec does.
func TestChatCommandWatchRunsInTheThreadDirectory(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true, WorkspaceRoot: ws.Root}}
	a.resetThreadDir(ws.Root)
	if got := a.createWatch(`{"when":"","message":"where","source":"command","command":"pwd"}`); !strings.Contains(got, "(command)") {
		t.Fatalf("chat could not create a command watch: %s", got)
	}
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })

	s := newAppServer(appServerOpts{Agent: &Agent{Cfg: Config{
		WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true, WorkspaceRoot: ws.Root,
	}, dirs: a.dirTable()}})
	s.armThreadWatches(ws.ID, th.ID, time.Now())
	deadline := time.Now().Add(watchTestWait)
	var queued []AgentQueueItem
	for time.Now().Before(deadline) {
		queued, err = peekThreadMessages(ws.ID, th.ID)
		if err == nil && len(queued) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(queued) == 0 {
		t.Fatalf("watch command did not report: %v", err)
	}
	if !strings.Contains(queued[0].Text, ws.Root) {
		t.Fatalf("watch command ran outside the thread directory: %+v", queued[0])
	}
}
