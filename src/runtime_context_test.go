package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTurnSnapshotPrecedesUserMessageAndPersists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	j, err := OpenJournal(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Journal: j,
		History: j.History,
		Cfg:     Config{SessionPath: path, ThreadID: "t-snapshot", Timezone: "UTC"},
		Charter: &Charter{Version: charterVersion, Goal: "keep cache"},
	}
	if err := a.persistCharter(); err != nil {
		t.Fatal(err)
	}
	if err := a.addBranchableUser("first"); err != nil {
		t.Fatal(err)
	}
	if len(a.History) != 2 {
		t.Fatalf("history = %d items, want snapshot + user: %s", len(a.History), histBlob(a))
	}
	var snap struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(a.History[0], &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Role != "developer" || !strings.Contains(snap.Content, "Runtime context at this point:") || !strings.Contains(snap.Content, "Local time at this point:") {
		t.Fatalf("snapshot before user message: %#v", snap)
	}
	if strings.Contains(snap.Content, "Current local time") {
		t.Fatalf("snapshot still uses current wording: %q", snap.Content)
	}
	if !strings.Contains(string(a.History[1]), `"role":"user"`) || !strings.Contains(string(a.History[1]), "first") {
		t.Fatalf("user message not after snapshot: %s", a.History[1])
	}

	if err := a.addBranchableUser("second"); err != nil {
		t.Fatal(err)
	}
	if len(a.History) != 4 {
		t.Fatalf("history = %d items, want two snapshot/user pairs: %s", len(a.History), histBlob(a))
	}
	if !strings.Contains(string(a.History[0]), "Runtime context at this point:") || !strings.Contains(string(a.History[2]), "Runtime context at this point:") {
		t.Fatalf("old snapshot was replaced or removed: %s", histBlob(a))
	}
	msgs := sessionMessages(a.History, 20)
	if len(msgs) != 2 || msgs[0].Text != "first" || msgs[1].Text != "second" {
		t.Fatalf("visible transcript changed: %#v", msgs)
	}
}

func TestRuntimeJobNoticeChangesOnlyWhenJobsChange(t *testing.T) {
	a := &Agent{Cfg: Config{ThreadID: "t-jobs"}}
	store := a.jobStore()
	job := store.add(0, "sleep 60", "", time.Now(), time.Minute, nil, nil)
	if snap := a.runtimeSnapshot(); !strings.Contains(snap, "job-1 running") {
		t.Fatalf("job missing from turn snapshot: %q", snap)
	}
	if got := a.runtimeChangeNotice(); got != "" {
		t.Fatalf("unchanged job repeated: %q", got)
	}
	store.mu.Lock()
	job.running = false
	job.finished = time.Now()
	store.mu.Unlock()
	if got := a.runtimeChangeNotice(); !strings.Contains(got, "none still running") {
		t.Fatalf("job finish notice missing: %q", got)
	}
	if again := a.runtimeChangeNotice(); again != "" {
		t.Fatalf("finished job repeated: %q", again)
	}
}

func TestCredentialNoticeChangesOnlyWhenVaultChanges(t *testing.T) {
	b := NewCredentialBroker(filepath.Join(t.TempDir(), "config.json"))
	if err := b.Create("pw"); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Credentials: b, Cfg: Config{ThreadID: "t-cred"}}
	if snap := a.runtimeSnapshot(); !strings.Contains(snap, "Credential vault:") {
		t.Fatalf("credential status missing from turn snapshot: %q", snap)
	}
	if got := a.runtimeChangeNotice(); got != "" {
		t.Fatalf("unchanged credential repeated: %q", got)
	}
	if _, err := b.Upsert(Credential{ID: "cred-key", Name: "deploy key", Type: "ssh_key", Service: "github.com", AllowedTools: []string{"exec"}}, "PRIVATE", true); err != nil {
		t.Fatal(err)
	}
	if got := a.runtimeChangeNotice(); !strings.Contains(got, "Credential status changed:") || !strings.Contains(got, "cred-key (ssh_key)") {
		t.Fatalf("credential change notice missing: %q", got)
	}
	if again := a.runtimeChangeNotice(); again != "" {
		t.Fatalf("credential change repeated: %q", again)
	}
}
