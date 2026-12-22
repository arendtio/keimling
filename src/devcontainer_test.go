package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDocker puts a stub `docker` in PATH that logs its arguments and, for
// `exec`, runs the wrapped command for real. `running` is the container id the
// label filter returns; FAKE_PS_NAME overrides what the name filter returns,
// FAKE_MOUNTS what `docker inspect` prints.
func fakeDocker(t *testing.T, running string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "docker.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + log + `"
case "$1" in
ps)
  case "$*" in
  *label=devcontainer.local_folder=*) [ -n "` + running + `" ] && printf '%s\n' "` + running + `" ;;
  *name=^keimling-*) [ -n "$FAKE_PS_NAME" ] && printf '%s\n' "$FAKE_PS_NAME" ;;
  esac
  ;;
inspect) [ -n "$FAKE_MOUNTS" ] && printf '%s\n' "$FAKE_MOUNTS" ;;
run|start|build) ;;
exec)
  shift
  while [ $# -gt 0 ]; do
    case "$1" in
    -i|-t) shift ;;
    -w|-e) shift 2 ;;
    *) break ;;
    esac
  done
  shift
  exec "$@"
  ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_PS_NAME", "")
	t.Setenv("FAKE_MOUNTS", "")
	dcMu.Lock()
	dcByRoot = map[string]*dcState{}
	dcMu.Unlock()
	return log
}

func devcontainerProject(t *testing.T, config string) string {
	t.Helper()
	root := resolvedTempDir(t)
	if config != "" {
		if err := os.MkdirAll(filepath.Join(root, ".devcontainer"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".devcontainer", "devcontainer.json"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A container that already runs for the folder is reused: no build, no run.
func TestExecRunsInRunningDevcontainer(t *testing.T) {
	log := fakeDocker(t, "fake-id")
	root := devcontainerProject(t, `{"image":"alpine"}`)
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") {
		t.Fatalf("command output missing: %q", got)
	}
	if !strings.Contains(got, "devcontainer: fake-id") {
		t.Fatalf("notice missing: %q", got)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(b)
	if !strings.Contains(calls, "exec -i -w "+root+" fake-id /bin/bash -c echo hi") {
		t.Fatalf("docker exec args: %q", calls)
	}
	if strings.Contains(calls, "run ") {
		t.Fatalf("unexpected container start: %q", calls)
	}
}

// Without a running container the config's image is started once, then reused.
func TestExecStartsContainerFromConfig(t *testing.T) {
	log := fakeDocker(t, "")
	root := devcontainerProject(t, `{"image":"alpine","containerEnv":{"A":"b"},"postCreateCommand":"echo created"}`)
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") {
		t.Fatalf("command output missing: %q", got)
	}
	b, _ := os.ReadFile(log)
	calls := string(b)
	for _, want := range []string{
		"run -d --name keimling-",
		"-v " + root + ":" + root,
		"-e A=b",
		"alpine sleep infinity",
		"exec -w " + root + " keimling-",
		"echo created",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("docker calls missing %q: %q", want, calls)
		}
	}
}

// A project without a devcontainer config keeps running on the host.
func TestExecWithoutDevcontainerStaysOnHost(t *testing.T) {
	log := fakeDocker(t, "")
	root := devcontainerProject(t, "")
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || strings.Contains(got, "devcontainer") {
		t.Fatalf("unexpected result: %q", got)
	}
	if b, err := os.ReadFile(log); err == nil && strings.TrimSpace(string(b)) != "" {
		t.Fatalf("docker was called: %q", string(b))
	}
}

// Without docker the command still runs on the host, and the result says why.
func TestExecWithoutDockerFallsBackToHost(t *testing.T) {
	fakeDocker(t, "")
	root := devcontainerProject(t, `{"image":"alpine"}`)
	t.Setenv("PATH", t.TempDir())
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || !strings.Contains(got, "docker not found") {
		t.Fatalf("unexpected result: %q", got)
	}
}

// The settings switch keeps exec on the host even when a config exists.
func TestExecStaysOnHostWhenDevcontainerDisabled(t *testing.T) {
	log := fakeDocker(t, "fake-id")
	root := devcontainerProject(t, `{"image":"alpine"}`)
	ctx, _ := cwdContext(root, root)
	ctx = context.WithValue(ctx, devcontainerOffKey{}, true)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || strings.Contains(got, "devcontainer") {
		t.Fatalf("unexpected result: %q", got)
	}
	if b, err := os.ReadFile(log); err == nil && strings.TrimSpace(string(b)) != "" {
		t.Fatalf("docker was called: %q", string(b))
	}
}

// The setting is on by default and survives a round trip through the config file.
func TestDevcontainerSettingDefaultsOn(t *testing.T) {
	fc := fileConfig{}
	if fc.Features.Devcontainer != nil {
		t.Fatalf("unexpected default: %v", *fc.Features.Devcontainer)
	}
	off := false
	fc.Features.Devcontainer = &off
	cfg := Config{DevcontainerOff: fc.Features.Devcontainer != nil && !*fc.Features.Devcontainer}
	if !cfg.DevcontainerOff {
		t.Fatal("disabled setting not applied")
	}
	on := true
	fc.Features.Devcontainer = &on
	cfg.DevcontainerOff = fc.Features.Devcontainer != nil && !*fc.Features.Devcontainer
	if cfg.DevcontainerOff {
		t.Fatal("enabled setting not applied")
	}
}

// devcontainer.json allows comments and trailing commas on top of JSON.
func TestReadDevcontainerConfigAcceptsJSONC(t *testing.T) {
	root := devcontainerProject(t, "")
	path := filepath.Join(root, "devcontainer.json")
	text := "\xef\xbb\xbf// leading comment\n" + `{
  /* block
     comment */
  "name": "demo",
  "image": "alpine", // trailing comment
  "containerEnv": {
    "URL": "https://example.com/a//b", // the // inside the string stays
  },
  "postCreateCommand": ["echo one", "echo two",],
}`
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := readDevcontainerConfig(path)
	if err != nil {
		t.Fatalf("config with comments failed: %v", err)
	}
	if cfg.Image != "alpine" {
		t.Fatalf("image = %q", cfg.Image)
	}
	if cfg.ContainerEnv["URL"] != "https://example.com/a//b" {
		t.Fatalf("string literal damaged: %q", cfg.ContainerEnv["URL"])
	}
	if cfg.PostCreateCommand != "echo one && echo two" {
		t.Fatalf("postCreateCommand = %q", cfg.PostCreateCommand)
	}
}

// postCreateCommand may be an object of commands, per the schema.
func TestReadDevcontainerConfigPostCreateObject(t *testing.T) {
	root := devcontainerProject(t, "")
	path := filepath.Join(root, "devcontainer.json")
	text := `{"image":"alpine","postCreateCommand":{"b":"echo b","a":"echo a"}}`
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := readDevcontainerConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PostCreateCommand != "echo a && echo b" {
		t.Fatalf("postCreateCommand = %q", cfg.PostCreateCommand)
	}
}

// worktreeProject nests a linked git worktree under main/worktrees/wt, the way
// a worktree checkout lives inside the main repository.
func worktreeProject(t *testing.T, config string) (root, mainRoot string) {
	t.Helper()
	mainRoot = resolvedTempDir(t)
	root = filepath.Join(mainRoot, "worktrees", "wt")
	if err := os.MkdirAll(filepath.Join(mainRoot, ".git", "worktrees", "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainRoot, ".git", "worktrees", "wt", "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".devcontainer"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitdir := filepath.Join(mainRoot, ".git", "worktrees", "wt")
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if config != "" {
		if err := os.WriteFile(filepath.Join(root, ".devcontainer", "devcontainer.json"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, mainRoot
}

func TestGitWorktreeMountsDetected(t *testing.T) {
	root, mainRoot := worktreeProject(t, `{"image":"alpine"}`)
	got := dcGitMounts(root)
	want := []string{filepath.Join(mainRoot, ".git"), filepath.Join(mainRoot, "worktrees")}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("mounts = %v, want %v", got, want)
	}
	plain := devcontainerProject(t, `{"image":"alpine"}`)
	if m := dcGitMounts(plain); len(m) != 0 {
		t.Fatalf("plain project mounts = %v", m)
	}
}

// Starting a container for a linked worktree mounts the git common dir and the
// directory holding the worktree.
func TestExecStartsContainerWithWorktreeMounts(t *testing.T) {
	log := fakeDocker(t, "")
	root, mainRoot := worktreeProject(t, `{"image":"alpine"}`)
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || !strings.Contains(got, "devcontainer: keimling-") {
		t.Fatalf("unexpected result: %q", got)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(b)
	for _, want := range []string{
		"-v " + filepath.Join(mainRoot, ".git") + ":" + filepath.Join(mainRoot, ".git"),
		"-v " + filepath.Join(mainRoot, "worktrees") + ":" + filepath.Join(mainRoot, "worktrees"),
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("docker calls missing %q: %q", want, calls)
		}
	}
}

// A running container is reused for a worktree only when it shows the git
// directories; otherwise keimling starts its own container with the mounts.
func TestExecReusesContainerOnlyWithGitMounts(t *testing.T) {
	log := fakeDocker(t, "fake-id")
	root, mainRoot := worktreeProject(t, `{"image":"alpine"}`)
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || !strings.Contains(got, "devcontainer: keimling-") {
		t.Fatalf("unexpected result without mounts: %q", got)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "run -d --name keimling-") {
		t.Fatalf("expected own container start: %q", string(b))
	}

	log = fakeDocker(t, "fake-id")
	t.Setenv("FAKE_MOUNTS", filepath.Join(mainRoot, ".git")+"\n"+filepath.Join(mainRoot, "worktrees"))
	got = executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || !strings.Contains(got, "devcontainer: fake-id") {
		t.Fatalf("unexpected result with mounts: %q", got)
	}
	b, _ = os.ReadFile(log)
	if strings.Contains(string(b), "run -d") {
		t.Fatalf("expected reuse: %q", string(b))
	}
}

// When the devcontainer CLI starts a container that lacks the git mounts,
// keimling starts its own container from the config instead.
func TestExecStartsOwnContainerWhenCLILacksGitMounts(t *testing.T) {
	log := fakeDocker(t, "fake-id")
	dir := filepath.Dir(log)
	cli := "#!/bin/sh\nprintf 'devcontainer %s\\n' \"$*\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(dir, "devcontainer"), []byte(cli), 0o755); err != nil {
		t.Fatal(err)
	}
	root, mainRoot := worktreeProject(t, `{"image":"alpine"}`)
	ctx, _ := cwdContext(root, root)
	got := executeTool(ctx, "exec", `{"command":"echo hi"}`)
	if !strings.Contains(got, "hi") || !strings.Contains(got, "devcontainer: keimling-") {
		t.Fatalf("unexpected result: %q", got)
	}
	b, _ := os.ReadFile(log)
	calls := string(b)
	if !strings.Contains(calls, "devcontainer up --workspace-folder "+root) {
		t.Fatalf("CLI not called: %q", calls)
	}
	if !strings.Contains(calls, "-v "+filepath.Join(mainRoot, ".git")+":") {
		t.Fatalf("own container lacks git mount: %q", calls)
	}
}
