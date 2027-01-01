package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWorkInstructionsStateTheRulesThatChangeTheWork(t *testing.T) {
	got := sharedWorkInstructions()
	for _, want := range []string{
		"Instruction priority:",
		"then AGENTS.md",
		"smallest scope",
		"Do not refactor unrelated code",
		"Search with exec when the path is not already known",
		"When the user names a file or a chat, open that path",
		"A result that comes back as a ref is complete",
		"not a filter, a map, or a field read",
		"Read a file with read_file, not exec",
		"Change existing text with edit_file",
		"failing check first",
		"Do not weaken or delete a test",
		"only when its tool output says so",
		"without new tool output",
		"reversible default",
		"Call independent reads",
		"mcp(name, args)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q", want)
		}
	}
	for _, gone := range []string{"raw_output=true", "sudo -n", "show_artifact again", "as=view"} {
		if strings.Contains(got, gone) {
			t.Fatalf("work prompt still restates %q", gone)
		}
	}
	thread := (&Agent{}).modelInstructions()
	if !strings.HasPrefix(thread, copiedCommandRule) {
		t.Fatal("copied-command rule is not the first sentence")
	}
	if !strings.Contains(thread, "The user controls the PTY directly.") {
		t.Fatal("workspace thread lost the PTY sentence")
	}
}

func TestToolCallParallelLeavesWritesAndTerminalsAlone(t *testing.T) {
	if !toolCallParallel("read_file", `{"path":"a.go","start_line":1,"end_line":2}`) {
		t.Fatal("read_file")
	}
	if !toolCallParallel("exec", `{"command":"go test","timeout_seconds":5,"interactive":false,"raw_output":false,"output_focus":""}`) {
		t.Fatal("non-interactive exec")
	}
	if toolCallParallel("edit_file", `{"path":"a.go","old_string":"a","new_string":"b","replace_all":false}`) {
		t.Fatal("edit_file runs beside other tools")
	}
	if toolCallParallel("exec", `{"command":"ssh host","timeout_seconds":5,"interactive":true,"raw_output":false,"output_focus":""}`) {
		t.Fatal("terminal exec runs beside other tools")
	}
	if toolCallParallel("exec", `{"command":"echo {{keimling:secret}}","timeout_seconds":5,"interactive":false,"raw_output":false,"output_focus":""}`) {
		t.Fatal("credential exec runs beside other tools")
	}
}

func parallelAgent(t *testing.T) *Agent {
	t.Helper()
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{Mode: "yolo"}, Journal: j}
	a.History = j.History
	return a
}

func execItemWithTimeout(command, id string, timeoutSeconds int) Item {
	args, err := json.Marshal(map[string]any{
		"command": command, "timeout_seconds": timeoutSeconds, "interactive": false, "raw_output": true, "output_focus": "",
	})
	if err != nil {
		panic(err)
	}
	return Item{Type: "function_call", Name: "exec", CallID: id, Arguments: string(args)}
}

func sleepExec(command, id string) Item {
	return execItemWithTimeout(command, id, 5)
}

// waitForPeerMarker builds a command that creates its own marker file and then
// waits, bounded only by a generous ceiling (30 s: slow I/O and parallel test
// load), for the peer command's marker. Two of these commands can only both
// exit 0 when they run at the same time; run one after another, the first exits
// non-zero without ever seeing its peer.
func waitForPeerMarker(self, peer string) string {
	self, peer = filepath.ToSlash(self), filepath.ToSlash(peer)
	if runtime.GOOS == "windows" {
		self, peer = strings.ReplaceAll(self, "'", "''"), strings.ReplaceAll(peer, "'", "''")
		return fmt.Sprintf(`New-Item -ItemType File -Force -Path '%s' | Out-Null; $i=0; while (-not (Test-Path '%s')) { $i++; if ($i -gt 600) { exit 1 }; Start-Sleep -Milliseconds 50 }`, self, peer)
	}
	return fmt.Sprintf(`touch '%s'; i=0; while [ ! -f '%s' ]; do i=$((i+1)); if [ $i -gt 600 ]; then exit 1; fi; sleep 0.05; done`, self, peer)
}

func TestTwoCommandsInOneResponseOverlap(t *testing.T) {
	a := parallelAgent(t)
	dir := t.TempDir()
	cmdA := waitForPeerMarker(filepath.Join(dir, "a.started"), filepath.Join(dir, "b.started"))
	cmdB := waitForPeerMarker(filepath.Join(dir, "b.started"), filepath.Join(dir, "a.started"))
	// The run bound is generous (slow I/O, parallel load); the commands prove
	// overlap by seeing each other's marker, not by an upper bound on elapsed
	// time.
	err := a.runFunctionCalls(context.Background(), "check", nil, []Item{execItemWithTimeout(cmdA, "c1", 120), execItemWithTimeout(cmdB, "c2", 120)})
	if err != nil {
		t.Fatal(err)
	}
	outputs := map[string]string{}
	for _, raw := range a.History {
		var item struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
			Output string `json:"output"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Type != "function_call_output" {
			continue
		}
		outputs[item.CallID] = item.Output
	}
	for _, id := range []string{"c1", "c2"} {
		if !strings.Contains(outputs[id], "exit_code=0") {
			t.Fatalf("command %s ran without its peer in parallel: %q", id, outputs[id])
		}
	}
}

func TestAFileEditSeparatesTheCommandsAroundIt(t *testing.T) {
	a := parallelAgent(t)
	cmd := "sleep 0.5"
	if runtime.GOOS == "windows" {
		cmd = "Start-Sleep -Milliseconds 500"
	}
	edit := Item{Type: "function_call", Name: "edit_file", CallID: "e", Arguments: `{"path":"missing-file.go","old_string":"a","new_string":"b","replace_all":false}`}
	start := time.Now()
	err := a.runFunctionCalls(context.Background(), "check", nil, []Item{sleepExec(cmd, "c1"), edit, sleepExec(cmd, "c2")})
	if err != nil {
		t.Fatal(err)
	}
	// Lower bound only: the two real 0.5 s sleeps together take at least 1 s
	// when the edit keeps them apart. Slow I/O or parallel load can only make
	// elapsed larger, never smaller, so this cannot flake under load.
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("edit did not keep the commands apart: %s", elapsed)
	}
}
