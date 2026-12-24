package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// threadCwd is one thread's working directory. Commands in that thread start
// here, and a directory change is written back for the next command.
type threadCwd struct {
	mu   sync.Mutex
	dir  string
	save func(string)
}

type (
	cwdSlotKey struct{}
	wsRootKey  struct{}
	modeKey    struct{}
	// devcontainerOffKey marks a run that must keep exec on the host.
	devcontainerOffKey struct{}
)

// yolo reports whether this agent runs without any gate or path check.
func (a *Agent) yolo() bool {
	return a != nil && a.Cfg.Mode == "yolo"
}

// yoloMode reports whether this run may touch anything. yolo switches off the
// path checks in the tool bodies as well, not only the approval gate.
func yoloMode(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	s, _ := ctx.Value(modeKey{}).(string)
	return s == "yolo"
}

func (s *threadCwd) get() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

func (s *threadCwd) set(dir string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.dir = dir
	save := s.save
	s.mu.Unlock()
	if save != nil {
		save(dir)
	}
}

func (a *Agent) bindDirs(ctx context.Context) context.Context {
	if a == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	root := strings.TrimSpace(a.Cfg.WorkspaceRoot)
	ctx = context.WithValue(ctx, wsRootKey{}, root)
	ctx = context.WithValue(ctx, cwdSlotKey{}, a.cwdSlot())
	ctx = context.WithValue(ctx, modeKey{}, a.Cfg.Mode)
	ctx = context.WithValue(ctx, devcontainerOffKey{}, a.Cfg.DevcontainerOff)
	ctx = withExecJobs(ctx, a.jobStore())
	return ctx
}

// dirTable is the working directory of each thread in one workspace.
// A forked run shares the table, so a cd sticks to the thread.
type dirTable struct {
	mu   sync.Mutex
	dirs map[string]*threadCwd
}

func (a *Agent) dirTable() *dirTable {
	if a == nil {
		return nil
	}
	a.dirsMu.Lock()
	defer a.dirsMu.Unlock()
	if a.dirs == nil {
		a.dirs = &dirTable{}
	}
	return a.dirs
}

func (a *Agent) cwdSlot() *threadCwd {
	t := a.dirTable()
	if t == nil {
		return nil
	}
	key := strings.TrimSpace(a.Cfg.ThreadID)
	if key == "" {
		key = "main"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dirs == nil {
		t.dirs = map[string]*threadCwd{}
	}
	s := t.dirs[key]
	if s == nil {
		dir := strings.TrimSpace(a.Cfg.WorkspaceRoot)
		var save func(string)
		// A workspace chat keeps its directory on disk; an agent instance has
		// exactly one chat and no thread meta to write.
		if ws := strings.TrimSpace(a.Cfg.WorkspaceID); ws != "" && strings.TrimSpace(a.Cfg.AgentInstanceID) == "" {
			if m, err := readThreadMeta(ws, key); err == nil && cwdAllowed(a.Cfg.WorkspaceRoot, strings.TrimSpace(m.Cwd)) {
				dir = strings.TrimSpace(m.Cwd)
			}
			save = func(d string) { saveThreadCwd(ws, key, d) }
		}
		s = &threadCwd{dir: dir, save: save}
		t.dirs[key] = s
	}
	return s
}

func (a *Agent) threadDir() string {
	s := a.cwdSlot()
	if s == nil {
		return ""
	}
	if dir := strings.TrimSpace(s.get()); dir != "" {
		return dir
	}
	return strings.TrimSpace(a.Cfg.WorkspaceRoot)
}

func (a *Agent) resetThreadDir(dir string) {
	if s := a.cwdSlot(); s != nil {
		s.set(strings.TrimSpace(dir))
	}
}

func cwdSlotFrom(ctx context.Context) *threadCwd {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(cwdSlotKey{}).(*threadCwd)
	return s
}

func threadDirFrom(ctx context.Context) string {
	if s := cwdSlotFrom(ctx); s != nil {
		return strings.TrimSpace(s.get())
	}
	return ""
}

func workspaceRootFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(wsRootKey{}).(string)
	return strings.TrimSpace(s)
}

// commandDir is the directory the next command starts in. When the thread's
// directory is gone (a removed worktree, for example), it falls back to the
// workspace root, keeps that fallback for later commands, and returns a notice
// that the caller shows once in the reply. Nothing is created or restored.
func commandDir(ctx context.Context) (dir, notice string) {
	slot := cwdSlotFrom(ctx)
	if slot == nil {
		return "", ""
	}
	dir = strings.TrimSpace(slot.get())
	if dir == "" || dirExists(dir) {
		return dir, ""
	}
	root := workspaceRootFrom(ctx)
	if !dirExists(root) {
		return dir, ""
	}
	slot.set(root)
	return root, fmt.Sprintf("working directory fallback: %s no longer exists; commands start in the workspace root %s", dir, root)
}

// withFallbackNotice adds the one-time working-directory notice under the first
// line of a reply. The leading line stays first, so an exec result keeps its
// exit status and a failed command is still shown as failed.
func withFallbackNotice(result, notice string) string {
	if notice == "" {
		return result
	}
	if i := strings.IndexByte(result, '\n'); i >= 0 {
		return result[:i+1] + notice + "\n" + result[i+1:]
	}
	return result + "\n" + notice
}

func locatePath(root, cwd, path string) string {
	path = strings.TrimSpace(path)
	if strings.TrimSpace(root) == "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return path
		}
		return abs
	}
	abs := path
	if !filepath.IsAbs(path) {
		base := strings.TrimSpace(cwd)
		if base == "" {
			base = root
		}
		abs = filepath.Join(base, path)
	}
	out, err := filepath.Abs(abs)
	if err != nil {
		return abs
	}
	return out
}

// workspaceSideRoots lists directories outside the workspace that count as part
// of it: the temp directory for scratch work, and this workspace's artifact
// copies under the data home. Thread journals and meta.json stay out, so the
// artifact directory is the only side dir taken over.
func workspaceSideRoots(root string) []string {
	var out []string
	if tmp := strings.TrimSpace(os.TempDir()); tmp != "" {
		if abs, err := filepath.Abs(tmp); err == nil && abs != string(filepath.Separator) {
			out = append(out, abs)
		}
	}
	if strings.TrimSpace(root) != "" {
		out = append(out, workspaceArtifactsDir(workspaceIDForRoot(root)))
	}
	return out
}

func inWorkspace(root, cwd, path string) bool {
	abs := locatePath(root, cwd, path)
	inside := insideWorkingDir(abs)
	if strings.TrimSpace(root) != "" {
		inside = pathInside(root, abs)
	}
	if inside {
		return true
	}
	for _, extra := range workspaceSideRoots(root) {
		if pathInside(extra, abs) {
			return true
		}
	}
	return false
}

func pathInWorkspace(ctx context.Context, path string) bool {
	return inWorkspace(workspaceRootFrom(ctx), threadDirFrom(ctx), path)
}

func resolveToolPath(ctx context.Context, path string) string {
	if strings.TrimSpace(path) == "" || filepath.IsAbs(path) || chatRef(path) {
		return path
	}
	base := threadDirFrom(ctx)
	if base == "" {
		base = workspaceRootFrom(ctx)
	}
	if base == "" {
		return path
	}
	return filepath.Join(base, path)
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// wrapDirCommand runs command with dir as its starting directory and writes
// the directory it finished in to marker, including when the command exits.
func wrapDirCommand(dir, command, marker string) string {
	if runtime.GOOS == "windows" {
		return "Set-Location -LiteralPath " + psQuote(dir) + "; try { " + command + " } finally { Set-Content -LiteralPath " + psQuote(marker) + " -Value (Get-Location).Path }"
	}
	record := "pwd -P > " + shQuote(marker)
	return "trap " + shQuote(record) + " EXIT; cd " + shQuote(dir) + " || exit 126; " + command
}

func noteThreadDir(slot *threadCwd, marker, root string) {
	if slot == nil || strings.TrimSpace(marker) == "" {
		return
	}
	b, err := os.ReadFile(marker)
	_ = os.Remove(marker)
	if err != nil {
		return
	}
	dir := strings.TrimSpace(string(b))
	if dir == "" {
		return
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return
	}
	if !cwdAllowed(root, abs) {
		slot.set(strings.TrimSpace(root))
		return
	}
	slot.set(abs)
}

// cwdAllowed keeps a thread's directory inside its workspace. A command may cd
// elsewhere for its own run, but the next run must not start in another
// worktree or checkout.
func cwdAllowed(root, dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	if strings.TrimSpace(root) == "" {
		return true
	}
	return inWorkspace(root, root, dir)
}

// saveThreadCwd keeps one chat's working directory across a restart.
func saveThreadCwd(workspaceID, threadID, dir string) {
	m, err := readThreadMeta(workspaceID, threadID)
	if err != nil {
		return
	}
	if m.Cwd == dir {
		return
	}
	m.Cwd = dir
	_ = writeThreadMeta(workspaceID, m)
}
