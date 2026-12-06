package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func restartWaker(t *testing.T) AgentInstanceMeta {
	t.Helper()
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Waker", "Wake.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Waker-1")
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestDueWatchesDropsAOneShotOlderThanTheCap(t *testing.T) {
	inst := restartWaker(t)
	now := time.Now()
	fresh := now.Add(-time.Minute)
	stale := now.Add(-missedWakeMaxAge - time.Hour)
	recurring := AgentWatch{ID: "r", Kind: "time", FireAt: stale, Every: time.Hour, EveryRaw: "1h0m0s", Message: "r"}
	if err := writeAgentAlarms(inst.ID, []AgentAlarm{
		{ID: "fresh", FireAt: fresh, Message: "fresh"},
		{ID: "stale", FireAt: stale, Message: "stale"},
		recurring,
	}); err != nil {
		t.Fatal(err)
	}
	due, err := dueAgentAlarms(inst.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "fresh" {
		t.Fatalf("due: %+v", due)
	}
	left, err := readAgentAlarms(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].ID != "r" {
		t.Fatalf("left: %+v", left)
	}
	if !left[0].FireAt.After(now) {
		t.Fatalf("recurring watch did not move on: %v", left[0].FireAt)
	}
}

func TestReapStaleWatchesKillsTheWatchOfTheOldProcess(t *testing.T) {
	inst := restartWaker(t)
	cmd := exec.Command("sleep", "60")
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Skipf("no sleep: %v", err)
	}
	pid := cmd.Process.Pid
	place := watchPlace{key: inst.ID, path: agentInstanceWatchesPath(inst.ID), instance: inst.ID}
	rememberWatchPID(place, "w1", pid)

	reapStaleWatches()

	// The kill leaves a zombie until the parent reaps it, so Wait proves the
	// signal instead of asking the process group.
	if err := cmd.Wait(); err == nil {
		t.Fatal("watch process of the previous run survived")
	}
	if processGroupAlive(pid) {
		t.Fatal("watch process group of the previous run survived")
	}
	if len(readWatchPIDs(place)) != 0 {
		t.Fatalf("stored pids: %+v", readWatchPIDs(place))
	}
}

func TestPendingApprovalSurvivesRestart(t *testing.T) {
	inst := restartWaker(t)
	first := &appServer{agent: &Agent{Cfg: Config{AgentInstanceID: inst.ID}}}
	first.noteApproval("main", map[string]any{"name": "exec", "reason": "run it"})

	second := &appServer{agent: &Agent{Cfg: Config{AgentInstanceID: inst.ID}}, approvals: map[string]map[string]any{}}
	if !second.restorePending() {
		t.Fatal("a question of the previous run was not restored")
	}
	list := second.approvalList()
	if len(list) != 1 || list[0]["name"] != "exec" {
		t.Fatalf("approvals: %+v", list)
	}
	if interrupted, _ := list[0]["interrupted"].(bool); !interrupted {
		t.Fatalf("restored question is not marked interrupted: %+v", list[0])
	}

	// Answering it dismisses the notice instead of waiting for a run.
	second.agent.ApprovalCh = make(chan bool, 1)
	req := httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"allow":true,"thread_id":"main"}`))
	rec := httptest.NewRecorder()
	second.handleApprove(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: got %d body %q", rec.Code, rec.Body.String())
	}
	if len(second.approvalList()) != 0 {
		t.Fatal("the restored question stayed")
	}
	if _, err := os.Stat(second.pendingPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending file stayed: %v", err)
	}
}

func TestPendingPeerMessagesSurviveRestart(t *testing.T) {
	inst := restartWaker(t)
	const chat = "main"
	first := &appServer{agent: &Agent{Cfg: Config{AgentInstanceID: inst.ID}}}
	first.queuePendingPeer(chat, "Bea", "are you done?")
	first.mu.Lock()
	first.peerWoken = map[string]bool{chat: true}
	first.savePendingLocked()
	first.mu.Unlock()

	second := &appServer{agent: &Agent{Cfg: Config{AgentInstanceID: inst.ID}}}
	second.restorePending()
	second.mu.Lock()
	peers, woken := second.peerPending[chat], second.peerWoken[chat]
	second.mu.Unlock()
	if len(peers) != 1 || peers[0].Name != "Bea" || peers[0].Text != "are you done?" {
		t.Fatalf("peers: %+v", peers)
	}
	if !woken {
		t.Fatal("the peer brake was not restored")
	}
	if err := os.Remove(second.pendingPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(second.pendingPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestThreadWatchOfAnotherWorkspaceIsDue(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := addAgentWatch(threadWatchesPath(ws.ID, th.ID), AgentWatch{ID: "w", Kind: "time", FireAt: now.Add(-time.Minute), Message: "later"}); err != nil {
		t.Fatal(err)
	}
	if ids := threadsWithWatches(ws.ID); len(ids) != 1 || ids[0] != th.ID {
		t.Fatalf("threads with watches: %v", ids)
	}
	if !threadWakeDue(ws.ID, th.ID, now) {
		t.Fatal("a due thread watch was not seen")
	}
	if threadWakeDue(ws.ID, th.ID, now.Add(-time.Hour)) {
		t.Fatal("a future watch is not due")
	}
}
