package main

import (
	"strings"
	"testing"
	"time"
)

func threadWatchAgent(t *testing.T, wsID, threadID string) *Agent {
	t.Helper()
	withTempAgentHomes(t)
	return &Agent{Cfg: Config{WorkspaceID: wsID, ThreadID: threadID, WatchesLive: true}}
}

func TestThreadOffersWatchToolsWhenAWakeLoopRuns(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	live := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	names := map[string]bool{}
	for _, tool := range live.agentExtraTools() {
		if name, ok := tool["name"].(string); ok {
			names[name] = true
		}
	}
	for _, want := range []string{"create_watch", "list_watches", "cancel_watch"} {
		if !names[want] {
			t.Fatalf("chat is missing %s: %v", want, names)
		}
	}
	off := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID}}
	for _, tool := range off.agentExtraTools() {
		if name, _ := tool["name"].(string); strings.HasSuffix(name, "_watch") {
			t.Fatalf("process without a wake loop offered %s", name)
		}
	}
}

func TestThreadWatchPromptMatchesTheTools(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	live := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	text := live.modelInstructions()
	if strings.Contains(text, "This chat cannot do that") {
		t.Fatalf("chat still says it cannot watch:\n%s", text)
	}
	if !strings.Contains(text, "create_watch wakes this chat") {
		t.Fatalf("chat prompt does not name its watch:\n%s", text)
	}
	for _, want := range []string{"condition-filtered watches", "Keep very few watches", "every wake interrupts thinking"} {
		if !strings.Contains(text, want) {
			t.Fatalf("chat prompt missing watch guidance %q:\n%s", want, text)
		}
	}
	// A process without a wake loop keeps the tools off; the prompt is the same
	// because the split is about the running process, not about the chat.
	off := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID}}
	if !strings.Contains(off.modelInstructions(), "create_watch wakes this chat") {
		t.Fatal("prompt still splits chat and agent")
	}
}

func TestThreadWatchIsStoredInTheThread(t *testing.T) {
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
	got := a.createWatch(`{"when":"in 90s","message":"check the build"}`)
	if !strings.Contains(got, "watch ") {
		t.Fatal(got)
	}
	list, err := readWatches(threadWatchesPath(ws.ID, th.ID))
	if err != nil || len(list) != 1 || list[0].Message != "check the build" {
		t.Fatalf("%+v %v", list, err)
	}
	if !strings.Contains(a.listWatchesTool(""), "check the build") {
		t.Fatal(a.listWatchesTool(""))
	}
	// A chat keeps the same sources an agent instance does.
	file := a.createWatch(`{"when":"","message":"file","source":"file","path":"` + t.TempDir() + `"}`)
	if !strings.Contains(file, "file") {
		t.Fatal(file)
	}
	cmd := a.createWatch(`{"when":"","message":"cmd","source":"command","command":"sleep 30"}`)
	if !strings.Contains(cmd, "command") {
		t.Fatal(cmd)
	}
	if left, _ := readWatches(threadWatchesPath(ws.ID, th.ID)); len(left) != 3 {
		t.Fatalf("%+v", left)
	}
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })
}

func TestDueThreadWatchQueuesOnce(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	w := AgentWatch{
		ID:      "watch-1",
		Kind:    "time",
		FireAt:  now.Add(-2 * time.Minute),
		Message: "the update finished",
	}
	if err := addAgentWatch(threadWatchesPath(ws.ID, th.ID), w); err != nil {
		t.Fatal(err)
	}
	fired, err := fireDueThreadWatches(ws.ID, th.ID, now)
	if err != nil || fired != 1 {
		t.Fatalf("fired %d %v", fired, err)
	}
	// A restart replays the pump; the wake must not be queued a second time.
	again, err := fireDueThreadWatches(ws.ID, th.ID, now.Add(time.Second))
	if err != nil || again != 0 {
		t.Fatalf("replay fired %d %v", again, err)
	}
	items, err := peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("%+v %v", items, err)
	}
	if items[0].WatchID != "watch-1" || items[0].Kind != "watch" || !strings.Contains(items[0].Text, "the update finished") {
		t.Fatalf("%+v", items[0])
	}
	if err := dropThreadWatch(ws.ID, th.ID, "watch-1"); err != nil {
		t.Fatal(err)
	}
	if left, _ := readWatches(threadWatchesPath(ws.ID, th.ID)); len(left) != 0 {
		t.Fatalf("watch survived: %+v", left)
	}
}

func TestMissedThreadWatchOlderThanADayIsDropped(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := AgentWatch{ID: "watch-old", Kind: "time", FireAt: now.Add(-48 * time.Hour), Message: "stale"}
	if err := addAgentWatch(threadWatchesPath(ws.ID, th.ID), old); err != nil {
		t.Fatal(err)
	}
	fired, err := fireDueThreadWatches(ws.ID, th.ID, now)
	if err != nil || fired != 0 {
		t.Fatalf("stale watch fired %d %v", fired, err)
	}
	if items, _ := peekThreadMessages(ws.ID, th.ID); len(items) != 0 {
		t.Fatalf("stale wake queued: %+v", items)
	}
	if left, _ := readWatches(threadWatchesPath(ws.ID, th.ID)); len(left) != 0 {
		t.Fatalf("stale watch survived: %+v", left)
	}
}

func TestRecurringThreadWatchMovesOnAndQueuesOnce(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	w := AgentWatch{ID: "watch-every", Kind: "time", FireAt: now.Add(-time.Minute), Every: 5 * time.Minute, Message: "poll"}
	if err := addAgentWatch(threadWatchesPath(ws.ID, th.ID), w); err != nil {
		t.Fatal(err)
	}
	if fired, err := fireDueThreadWatches(ws.ID, th.ID, now); err != nil || fired != 1 {
		t.Fatalf("fired %d %v", fired, err)
	}
	if fired, err := fireDueThreadWatches(ws.ID, th.ID, now); err != nil || fired != 0 {
		t.Fatalf("second tick fired %d %v", fired, err)
	}
	list, err := readWatches(threadWatchesPath(ws.ID, th.ID))
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	if !list[0].FireAt.After(now) || !list[0].FiredAt.IsZero() {
		t.Fatalf("recurring watch not advanced: %+v", list[0])
	}
}

func TestThreadWatchKeepsOneQueuedWakeAndCancelDropsIt(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })
	p := threadWatchPlace(ws.ID, th.ID)
	if err := addAgentWatch(threadWatchesPath(ws.ID, th.ID), AgentWatch{ID: "watch-cmd", Kind: "command", Command: "sleep 30", Message: "note"}); err != nil {
		t.Fatal(err)
	}
	// A command prints many lines; each one used to become its own wake.
	p.enqueue("watch-cmd", "note", "line 1")
	p.enqueue("watch-cmd", "note", "line 2")
	items, err := peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 || items[0].WatchID != "watch-cmd" || !strings.Contains(items[0].Text, "line 2") {
		t.Fatalf("%+v %v", items, err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	if got := a.cancelWatch(`{"id":"watch-cmd"}`); got != "watch cancelled" {
		t.Fatal(got)
	}
	if items, _ := peekThreadMessages(ws.ID, th.ID); len(items) != 0 {
		t.Fatalf("a cancelled watch still wakes: %+v", items)
	}
	// Stopping the chat keeps its watches; only a cancel drops the wake.
	p.enqueue("watch-cmd2", "note", "line 3")
	stopThreadWatches(ws.ID, th.ID)
	if items, _ := peekThreadMessages(ws.ID, th.ID); len(items) != 1 {
		t.Fatalf("a stop should keep one pending wake: %+v", items)
	}
}

func TestThreadWakeIsRequeuedWhenNoRunStarts(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueThreadWake(ws.ID, th.ID, "wake up", "watch-9", 0); err != nil {
		t.Fatal(err)
	}
	// Built without a workspace so the wake loop does not race this test.
	s := newAppServer(appServerOpts{Agent: &Agent{Cfg: Config{ThreadID: other.ID, WatchesLive: true}}})
	s.agent.Cfg.WorkspaceID = ws.ID
	// The shell agent sits on another thread and has no model client, so the
	// forked run cannot start and the wake has to stay queued.
	if s.drainThreadQueueFor(ws.ID, th.ID, time.Now()) {
		t.Fatal("run started without a model client")
	}
	items, err := peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("%+v %v", items, err)
	}
	if items[0].Attempts != 1 || items[0].WatchID != "watch-9" {
		t.Fatalf("%+v", items[0])
	}
}

func TestThreadWakeGivesUpAfterRepeatedFailures(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	w := AgentWatch{ID: "watch-give-up", Kind: "time", FireAt: now.Add(-time.Minute), Message: "try me"}
	if err := addAgentWatch(threadWatchesPath(ws.ID, th.ID), w); err != nil {
		t.Fatal(err)
	}
	if _, err := fireDueThreadWatches(ws.ID, th.ID, now); err != nil {
		t.Fatal(err)
	}
	s := &appServer{}
	item, ok, err := dequeueThreadMessage(ws.ID, th.ID)
	if err != nil || !ok {
		t.Fatalf("%+v %v", item, err)
	}
	s.requeueThreadItem(ws.ID, th.ID, item)
	item, ok, err = dequeueThreadMessage(ws.ID, th.ID)
	if err != nil || !ok || item.Attempts != 1 {
		t.Fatalf("first retry: %+v %v %v", item, ok, err)
	}
	// One more failure reaches wakeThreadRetryLimit: the wake and its watch go.
	s.requeueThreadItem(ws.ID, th.ID, item)
	if items, _ := peekThreadMessages(ws.ID, th.ID); len(items) != 0 {
		t.Fatalf("wake kept retrying: %+v", items)
	}
	if left, _ := readWatches(threadWatchesPath(ws.ID, th.ID)); len(left) != 0 {
		t.Fatalf("watch kept retrying: %+v", left)
	}
}
