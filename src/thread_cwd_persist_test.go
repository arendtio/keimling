package main

import (
	"path/filepath"
	"testing"
)

// A chat's working directory is durable: the next process starts its commands
// in the same place (REQ-WS-11).
func TestThreadCwdSurvivesRestart(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(ws.Root, "sub")

	first := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, SessionPath: session, WorkspaceRoot: ws.Root}}
	first.resetThreadDir(dir)
	if got := first.threadDir(); got != dir {
		t.Fatalf("first agent: %q, want %q", got, dir)
	}

	// A second agent stands in for the next process.
	second := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, SessionPath: session, WorkspaceRoot: ws.Root}}
	if got := second.threadDir(); got != dir {
		t.Fatalf("after restart: %q, want %q", got, dir)
	}

	// Another chat keeps the workspace root.
	other, otherSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	third := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: other.ID, SessionPath: otherSession, WorkspaceRoot: ws.Root}}
	if got := third.threadDir(); got != ws.Root {
		t.Fatalf("other chat: %q, want %q", got, ws.Root)
	}
}
