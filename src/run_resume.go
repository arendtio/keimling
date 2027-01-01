package main

import (
	"os"
	"path/filepath"
	"strings"
)

// A run that a restart kills leaves its thread stuck at "running" in the
// journal's view. The marker file records that a run owned the thread, so the
// next process can hand the thread a wake instead of waiting for the human.
func threadRunMarkerPath(workspaceID, threadID string) string {
	return filepath.Join(threadDir(strings.TrimSpace(workspaceID), strings.TrimSpace(threadID)), "running.json")
}

// runMarkerPlace fills in the attached thread when a caller names neither.
func (s *appServer) runMarkerPlace(workspaceID, threadID string, a *Agent) (string, string) {
	if strings.TrimSpace(workspaceID) == "" && a != nil {
		workspaceID = a.Cfg.WorkspaceID
	}
	if strings.TrimSpace(threadID) == "" && a != nil {
		threadID = a.Cfg.ThreadID
	}
	workspaceID, threadID = strings.TrimSpace(workspaceID), strings.TrimSpace(threadID)
	if workspaceID == "" || threadID == "" || !isWorkspaceThreadID(threadID) {
		return "", ""
	}
	return workspaceID, threadID
}

func markThreadRun(workspaceID, threadID string) {
	if workspaceID == "" || threadID == "" {
		return
	}
	path := threadRunMarkerPath(workspaceID, threadID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(path, []byte("running\n"), 0o600)
}

func clearThreadRun(workspaceID, threadID string) {
	if workspaceID == "" || threadID == "" {
		return
	}
	_ = os.Remove(threadRunMarkerPath(workspaceID, threadID))
}

// interruptedRunText is the wake a restarted process gives to a thread whose
// run it lost. It asks for inspection instead of a blind retry.
const interruptedRunText = "The process restarted while your previous turn was running. If a tool call was cut off, its result is marked INTERRUPTED. Inspect the live state before repeating anything with side effects, then continue the task."

// resumeInterruptedRuns queues that wake for every thread that still carries a
// run marker. A marker whose journal shows no unfinished task is stale and only
// gets deleted, so a finished chat does not wake up again.
func resumeInterruptedRuns(workspaceID string) []string {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return nil
	}
	threads, err := listThreads(workspaceID)
	if err != nil {
		return nil
	}
	var woken []string
	for _, th := range threads {
		if _, err := os.Stat(threadRunMarkerPath(workspaceID, th.ID)); err != nil {
			continue
		}
		if _, pending := pendingTask(threadSessionPath(workspaceID, th.ID)); !pending {
			clearThreadRun(workspaceID, th.ID)
			continue
		}
		if err := enqueueThreadItem(workspaceID, th.ID, AgentQueueItem{Text: interruptedRunText, From: "restart", Kind: "restart"}); err != nil {
			continue
		}
		clearThreadRun(workspaceID, th.ID)
		woken = append(woken, th.ID)
	}
	return woken
}
