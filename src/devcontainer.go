package main

// Devcontainer support: when the workspace root has a devcontainer config
// (`.devcontainer/devcontainer.json` or `.devcontainer.json`), the exec tool
// runs the project's commands inside that container instead of on the host.
//
// Three routes are tried in order, cheapest first:
//  1. a container that already runs for this folder (VS Code, devcontainer CLI)
//  2. the `devcontainer` CLI, which understands the whole config
//  3. docker build/run from the subset keimling reads itself
//
// If none works, commands run on the host and the tool result says why.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// dcBringUpTimeout bounds a build/start of a fresh container. It is detached
// from the exec tool's timeout, which would otherwise kill a first build.
const dcBringUpTimeout = 15 * time.Minute

type devcontainerConfig struct {
	Image             string
	BuildFile         string
	BuildContext      string
	ContainerEnv      map[string]string
	PostCreateCommand string
	WorkspaceFolder   string
	DockerComposeFile bool
	Features          map[string]any
}

type dcState struct {
	id   string
	warn string
}

var (
	dcMu     sync.Mutex
	dcByRoot = map[string]*dcState{}
)

// dcConfigPath returns the devcontainer config of root, or "".
func dcConfigPath(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	for _, p := range []string{
		filepath.Join(root, ".devcontainer", "devcontainer.json"),
		filepath.Join(root, ".devcontainer.json"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func dcRoot(ctx context.Context) string {
	if root := workspaceRootFrom(ctx); root != "" && dcConfigPath(root) != "" {
		return root
	}
	if dir := threadDirFrom(ctx); dir != "" && dcConfigPath(dir) != "" {
		return dir
	}
	return ""
}

// devcontainerCommand returns the command that runs command inside the
// workspace devcontainer, plus a notice for the tool result. A nil command
// means: run on the host. The notice then names the reason.
func devcontainerCommand(ctx context.Context, shell, command, dir string, extraEnv []string) (*exec.Cmd, string) {
	if off, _ := ctx.Value(devcontainerOffKey{}).(bool); off {
		return nil, ""
	}
	root := dcRoot(ctx)
	if root == "" {
		return nil, ""
	}
	id, warn := devcontainerContainer(root)
	if id == "" {
		return nil, warn
	}
	args := []string{"exec", "-i"}
	if dir != "" {
		args = append(args, "-w", dir)
	}
	for _, kv := range extraEnv {
		if key, _, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(key) != "" {
			args = append(args, "-e", kv)
		}
	}
	args = append(args, id, shell, "-c", command)
	return exec.Command("docker", args...), "devcontainer: " + id
}

func devcontainerContainer(root string) (string, string) {
	dcMu.Lock()
	defer dcMu.Unlock()
	if st := dcByRoot[root]; st != nil {
		return st.id, st.warn
	}
	id, warn := bringUpDevcontainer(root)
	dcByRoot[root] = &dcState{id: id, warn: warn}
	return id, warn
}

func bringUpDevcontainer(root string) (string, string) {
	if _, err := exec.LookPath("docker"); err != nil {
		return "", "devcontainer: docker not found; ran on host"
	}
	mounts := dcGitMounts(root)
	for _, id := range dcRunningContainers(root) {
		if dcContainerHasMounts(id, mounts) {
			return id, ""
		}
	}
	cfgPath := dcConfigPath(root)
	cfg, cfgErr := readDevcontainerConfig(cfgPath)
	ownStartable := cfgErr == nil && !cfg.DockerComposeFile && (cfg.Image != "" || cfg.BuildFile != "")
	ctx, cancel := context.WithTimeout(context.Background(), dcBringUpTimeout)
	defer cancel()
	if _, err := exec.LookPath("devcontainer"); err == nil {
		out, upErr := dcOutput(ctx, root, "devcontainer", "up", "--workspace-folder", root)
		id := findDevcontainer(root)
		if upErr == nil && id != "" {
			if dcContainerHasMounts(id, mounts) {
				return id, ""
			}
			// Mounts cannot be added to a running container, so a container
			// from the CLI that does not show the git worktree directory has
			// to give way to one built with the mounts.
			if ownStartable {
				ownID, w := startDevcontainer(ctx, root, cfgPath, cfg)
				if ownID != "" {
					return ownID, w
				}
				return "", w
			}
			return "", "devcontainer: git worktree metadata is not mounted in the container 'devcontainer up' started; ran on host"
		}
		if !ownStartable {
			if upErr != nil {
				return "", "devcontainer: 'devcontainer up' failed: " + dcErrLine(out, upErr) + "; ran on host"
			}
			return "", "devcontainer: 'devcontainer up' started no container; ran on host"
		}
	}
	if cfgErr != nil {
		return "", "devcontainer: " + cfgErr.Error() + "; ran on host"
	}
	if cfg.DockerComposeFile {
		return "", "devcontainer: dockerComposeFile needs the devcontainer CLI; ran on host"
	}
	if len(mounts) > 0 && len(cfg.Features) > 0 && cfg.Image == "" && cfg.BuildFile == "" {
		return "", "devcontainer: config has neither image nor build; ran on host"
	}
	return startDevcontainer(ctx, root, cfgPath, cfg)
}

// dcGitMounts returns host directories outside the workspace root that git
// needs inside the container at the same absolute path: the git common dir of
// a linked worktree or submodule, and the directory that holds the worktree
// under the main repository (so sibling worktrees and `git worktree add`
// keep working).
func dcGitMounts(root string) []string {
	common := dcGitCommonDir(root)
	if common == "" || dcPathInside(common, root) {
		return nil
	}
	mounts := []string{common}
	if filepath.Base(common) != ".git" {
		return mounts
	}
	mainRoot := filepath.Dir(common)
	rel, err := filepath.Rel(mainRoot, root)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return mounts
	}
	top := filepath.Join(mainRoot, strings.Split(filepath.ToSlash(rel), "/")[0])
	if top == root || dcPathInside(top, root) {
		return mounts
	}
	if st, err := os.Stat(top); err == nil && st.IsDir() {
		mounts = append(mounts, top)
	}
	return mounts
}

// dcGitCommonDir reads the git common dir of root from its `.git` file. An
// empty string means root is no linked worktree or submodule (`.git` is a
// directory, or there is none).
func dcGitCommonDir(root string) string {
	b, err := os.ReadFile(filepath.Join(root, ".git"))
	if err != nil {
		return ""
	}
	rest, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return ""
	}
	gitdir := strings.TrimSpace(rest)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(root, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	if b, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		if c := strings.TrimSpace(string(b)); c != "" {
			if !filepath.IsAbs(c) {
				c = filepath.Join(gitdir, c)
			}
			return filepath.Clean(c)
		}
	}
	return gitdir
}

func dcPathInside(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// dcRunningContainers lists container ids that already run for root: our own
// container first, then any container labelled for this folder (VS Code, CLI).
func dcRunningContainers(root string) []string {
	var ids []string
	seen := map[string]bool{}
	add := func(out string) {
		for _, line := range strings.Split(out, "\n") {
			if id := strings.TrimSpace(line); id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if out, err := dcOutput(ctx, root, "docker", "ps", "-q", "--filter", "name=^keimling-"+dcHash(root)+"$"); err == nil {
		add(out)
	}
	if out, err := dcOutput(ctx, root, "docker", "ps", "-q", "--filter", "label=devcontainer.local_folder="+root); err == nil {
		add(out)
	}
	return ids
}

// dcContainerHasMounts reports whether the container shows every wanted host
// path at the same path inside. Mounts of a running container cannot change.
func dcContainerHasMounts(id string, mounts []string) bool {
	if len(mounts) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := dcOutput(ctx, "", "docker", "inspect", "-f", `{{range .Mounts}}{{.Destination}}{{"\n"}}{{end}}`, id)
	if err != nil {
		return false
	}
	have := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if d := strings.TrimSpace(line); d != "" {
			have[d] = true
		}
	}
	for _, m := range mounts {
		if !have[m] {
			return false
		}
	}
	return true
}

// startDevcontainer builds and starts a container from the config subset
// keimling understands. Used when the devcontainer CLI is not installed.
func startDevcontainer(ctx context.Context, root, cfgPath string, cfg *devcontainerConfig) (string, string) {
	warn := ""
	if len(cfg.Features) > 0 {
		warn = "devcontainer: features were ignored without the devcontainer CLI"
	}
	name := "keimling-" + dcHash(root)
	if out, err := dcOutput(ctx, root, "docker", "ps", "-aq", "--filter", "name=^"+name+"$"); err == nil && strings.TrimSpace(out) != "" {
		if out, err := dcOutput(ctx, root, "docker", "start", name); err != nil {
			return "", "devcontainer: docker start failed: " + dcErrLine(out, err) + "; ran on host"
		}
		return name, warn
	}
	image := strings.TrimSpace(cfg.Image)
	if cfg.BuildFile != "" {
		buildCtx := cfg.BuildContext
		if buildCtx == "" {
			buildCtx = "."
		}
		if !filepath.IsAbs(buildCtx) {
			buildCtx = filepath.Join(filepath.Dir(cfgPath), buildCtx)
		}
		dockerfile := cfg.BuildFile
		if !filepath.IsAbs(dockerfile) {
			dockerfile = filepath.Join(filepath.Dir(cfgPath), dockerfile)
		}
		image = "keimling-dc-" + dcHash(root)
		if out, err := dcOutput(ctx, root, "docker", "build", "-t", image, "-f", dockerfile, buildCtx); err != nil {
			return "", "devcontainer: docker build failed: " + dcErrLine(out, err) + "; ran on host"
		}
	}
	if image == "" {
		return "", "devcontainer: config has neither image nor build; ran on host"
	}
	args := []string{"run", "-d", "--name", name,
		"--label", "devcontainer.local_folder=" + root,
		"-v", root + ":" + root, "-w", root}
	for _, m := range dcGitMounts(root) {
		args = append(args, "-v", m+":"+m)
	}
	for _, kv := range dcEnvPairs(cfg.ContainerEnv) {
		args = append(args, "-e", kv)
	}
	args = append(args, image, "sleep", "infinity")
	if out, err := dcOutput(ctx, root, "docker", args...); err != nil {
		return "", "devcontainer: docker run failed: " + dcErrLine(out, err) + "; ran on host"
	}
	if cmd := strings.TrimSpace(cfg.PostCreateCommand); cmd != "" {
		if out, err := dcOutput(ctx, root, "docker", "exec", "-w", root, name, "/bin/sh", "-c", cmd); err != nil {
			return name, "devcontainer: postCreateCommand failed: " + dcErrLine(out, err)
		}
	}
	return name, warn
}

// findDevcontainer returns the id of a container that already runs for root.
func findDevcontainer(root string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := dcOutput(ctx, root, "docker", "ps", "-q", "--filter", "label=devcontainer.local_folder="+root)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// stripJSONC removes what devcontainer.json allows on top of plain JSON:
// // and /* */ comments, trailing commas and a leading byte order mark.
// String literals stay untouched, so a URL such as "https://…" survives.
func stripJSONC(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	// Pass 1: drop comments, keeping string literals intact. A comma before a
	// closing brace may be followed by a comment, so trailing commas only go
	// once the comments are gone.
	clean := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			clean = append(clean, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			clean = append(clean, c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
			clean = append(clean, '\n')
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			for i += 2; i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/'); i++ {
			}
			if i+1 < len(data) {
				i++ // step onto '/', the loop increment leaves the comment
			} else {
				i = len(data) // unterminated comment ends the file
			}
			clean = append(clean, ' ')
		default:
			clean = append(clean, c)
		}
	}
	// Pass 2: drop commas that sit right before a closing brace or bracket.
	out := make([]byte, 0, len(clean))
	inString, escaped = false, false
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(clean) && (clean[j] == ' ' || clean[j] == '\t' || clean[j] == '\n' || clean[j] == '\r') {
				j++
			}
			if j < len(clean) && (clean[j] == '}' || clean[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func readDevcontainerConfig(path string) (*devcontainerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Image             string            `json:"image"`
		Build             json.RawMessage   `json:"build"`
		ContainerEnv      map[string]string `json:"containerEnv"`
		PostCreate        any               `json:"postCreateCommand"`
		WorkspaceFolder   string            `json:"workspaceFolder"`
		DockerComposeFile any               `json:"dockerComposeFile"`
		Features          map[string]any    `json:"features"`
	}
	if err := json.Unmarshal(stripJSONC(data), &raw); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	cfg := &devcontainerConfig{
		Image:             strings.TrimSpace(raw.Image),
		ContainerEnv:      raw.ContainerEnv,
		WorkspaceFolder:   strings.TrimSpace(raw.WorkspaceFolder),
		DockerComposeFile: raw.DockerComposeFile != nil,
		Features:          raw.Features,
	}
	if len(raw.Build) > 0 {
		var b struct {
			Dockerfile string         `json:"dockerfile"`
			Context    string         `json:"context"`
			Args       map[string]any `json:"args"`
		}
		if err := json.Unmarshal(raw.Build, &b); err == nil {
			cfg.BuildFile = strings.TrimSpace(b.Dockerfile)
			cfg.BuildContext = strings.TrimSpace(b.Context)
		}
	}
	switch v := raw.PostCreate.(type) {
	case string:
		cfg.PostCreateCommand = strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		cfg.PostCreateCommand = strings.Join(parts, " && ")
	case map[string]any:
		// The schema allows an object of commands that all run in order.
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		cfg.PostCreateCommand = strings.Join(parts, " && ")
	}
	return cfg, nil
}

// dcOutput runs a docker/devcontainer command in dir and returns its output.
func dcOutput(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func dcErrLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return truncate(s, 300)
		}
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Sprintf("exit %d", ee.ExitCode())
		}
		return err.Error()
	}
	return "no output"
}

func dcEnvPairs(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func dcHash(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:6])
}
