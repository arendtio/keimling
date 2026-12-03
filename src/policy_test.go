package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApprovalFloors(t *testing.T) {
	cases := []struct {
		name, args string
		forced     bool
	}{
		{"exec", `{"command":"ls -la","interactive":false}`, false},
		{"exec", `{"command":"ip -brief address show 2>/dev/null || ip address show 2>/dev/null","interactive":false}`, false},
		{"exec", `{"command":"cat /etc/os-release","interactive":false}`, false},
		{"exec", `{"command":"systemctl status sshd","interactive":false}`, false}, // soft, not hard
		{"exec", `{"command":"cat /etc/shadow","interactive":false}`, true},
		{"exec", `{"command":"sudo pacman -S foo","interactive":false}`, true},
		{"exec", `{"command":"git reset --hard HEAD~1","interactive":false}`, true},
		{"exec", `{"command":"scp file remote:/tmp","interactive":true}`, true},
		{"edit_file", `{"path":"local-new.txt"}`, false},
		{"write_file", `{"path":"local-new.txt"}`, false},
	}
	for _, c := range cases {
		got, _ := forceApproval(c.name, c.args)
		if got != c.forced {
			t.Errorf("%s %s: forced=%v want %v", c.name, c.args, got, c.forced)
		}
	}
}

func TestSoftSuspicion(t *testing.T) {
	hit, ok := softSuspicion("exec", `{"command":"systemctl status sshd"}`)
	if !ok || hit.ID != "host_service_ctl" {
		t.Fatalf("systemctl: %+v ok=%v", hit, ok)
	}
	hit, ok = softSuspicion("exec", `{"command":"grep foo /var/log/syslog"}`)
	if !ok || hit.ID != "system_paths" {
		t.Fatalf("system_paths: %+v ok=%v", hit, ok)
	}
	// /dev/null scrubbed → no soft hit from empty leftovers for ip-only command
	if _, ok := softSuspicion("exec", `{"command":"ip addr show 2>/dev/null"}`); ok {
		t.Fatal("ip with /dev/null should not soft-hit after scrub")
	}
	if _, ok := softSuspicion("exec", `{"command":"ls /dev/sda"}`); !ok {
		t.Fatal("expected soft or hard path — /dev/sda should soft-hit if not hard")
	}
	// Hard floor still owns secrets; soft may also match /etc/ but force wins first.
	if forced, _ := forceApproval("exec", `{"command":"cat /etc/shadow"}`); !forced {
		t.Fatal("shadow must stay hard")
	}
}

func TestToolAskOverride(t *testing.T) {
	ask := map[string]bool{"search_history": true, "exec": false}
	if g := gateTool(false, "ask", "search_history", "{}", false, ask); !g.Ask {
		t.Fatalf("search_history should ask: %+v", g)
	}
	if g := gateTool(false, "ask", "exec", `{"command":"ls"}`, false, ask); !g.Allow {
		t.Fatalf("plain exec should be allowed: %+v", g)
	}
	if g := gateTool(false, "ask", "exec", `{"command":"sudo ls"}`, false, ask); !g.Ask {
		t.Fatalf("sudo still asks: %+v", g)
	}
	if g := gateTool(false, "yolo", "search_history", "{}", false, ask); !g.Allow {
		t.Fatalf("yolo still allows: %+v", g)
	}
}

// A protected path must not be reachable through exec while read_file refuses
// it, and ask mode must not approve a read that forceApprovalIn rejects.
func TestExecIsHeldToThePrivatePathRule(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	secret := filepath.Join(home, ".ssh", "id_ed25519")

	for _, cmd := range []string{
		"cat " + secret,
		"cat ~/.ssh/id_ed25519",
		"grep -r key ~/.aws/",
		"ls -la ~/.ssh",
	} {
		if cmdTouch := commandTouchesPrivatePath(cmd); !cmdTouch {
			t.Errorf("%q should touch a protected path", cmd)
		}
		args := `{"command":` + jsonQuote(cmd) + `}`
		if forced, why := forceApproval("exec", args); !forced {
			t.Errorf("%q: must force approval, got why=%q", cmd, why)
		}
		if autoApproved("exec", args) {
			t.Errorf("%q must not be auto-approved", cmd)
		}
	}
	for _, cmd := range []string{"ls -la", "cat README.md", "go test ./...", "grep -n foo src/policy.go"} {
		if commandTouchesPrivatePath(cmd) {
			t.Errorf("%q is an ordinary command, not a protected path", cmd)
		}
	}
}

// ask mode used to approve read_file before the forced check ran, so the same
// file was reachable through read_file but not through exec.
func TestAskModeStillAsksForProtectedPaths(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	args := `{"path":` + jsonQuote(filepath.Join(home, ".ssh", "id_ed25519")) + `}`
	if g := gateToolCall(false, "ask", "read_file", args, false); !g.Ask {
		t.Fatalf("ask mode must ask for a protected path: %+v", g)
	}
	if g := gateToolCall(false, "ask", "read_file", `{"path":"README.md"}`, false); !g.Allow {
		t.Fatalf("an ordinary read stays allowed: %+v", g)
	}
}

// yolo is the mode that may do everything: the tool bodies must not refuse
// what the gate allows.
func TestYoloToolBodiesDoNotRefuse(t *testing.T) {
	dir := t.TempDir()
	// t.TempDir() lives under os.TempDir(), which counts as a workspace side
	// root; a sibling of it would still be allowed. Use a base outside it.
	outsideDir, err := os.MkdirTemp("/var/tmp", "yolo-probe-")
	if err != nil {
		t.Skip("no writable base outside the temp root: ", err)
	}
	defer os.RemoveAll(outsideDir)

	ctx := context.WithValue(context.Background(), modeKey{}, "yolo")
	ctx = context.WithValue(ctx, wsRootKey{}, dir)

	outside := filepath.Join(outsideDir, "yolo-outside.txt")
	if _, err := writeFileIn(ctx, outside, "x"); err != nil {
		t.Fatalf("yolo write outside the workspace: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("yolo write did not land: %v", err)
	}
	if _, err := writeFileIn(ctx, filepath.Join(dir, "inside.txt"), "x"); err != nil {
		t.Fatalf("yolo write inside: %v", err)
	}

	home, _ := os.UserHomeDir()
	prot := filepath.Join(home, ".ssh", "id_ed25519")
	if got := executeToolWithEnv(ctx, "read_file", `{"path":`+jsonQuote(prot)+`}`, nil); strings.HasPrefix(got, "access denied") {
		t.Fatalf("yolo read of a protected path: %s", got)
	}

	if _, err := editFileIn(ctx, filepath.Join(dir, "inside.txt"), "x", "y", false); err != nil {
		t.Fatalf("yolo edit: %v", err)
	}

	// without yolo the same calls stay refused
	plain := context.WithValue(context.Background(), wsRootKey{}, dir)
	if _, err := writeFileIn(plain, outside, "x"); err == nil {
		t.Fatal("write outside the workspace must fail outside yolo")
	}
	if got := executeToolWithEnv(plain, "read_file", `{"path":`+jsonQuote(prot)+`}`, nil); !strings.HasPrefix(got, "access denied") {
		t.Fatalf("protected read must still be refused: %s", got)
	}
}
