package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxArtifacts = 32

// Artifact is an HTML (or other viewable) file shown in the GUI panel.
type Artifact struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Path    string    `json:"path"`
	URL     string    `json:"url"`
	Token   string    `json:"token"`
	Created time.Time `json:"created"`
}

type artifactHub struct {
	mu    sync.Mutex
	items []Artifact
}

func newArtifactHub() *artifactHub {
	return &artifactHub{}
}

func (h *artifactHub) Clear() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.items = nil
	h.mu.Unlock()
}

func (h *artifactHub) List() []Artifact {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Artifact, len(h.items))
	copy(out, h.items)
	return out
}

func (h *artifactHub) Add(a Artifact) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.items = append([]Artifact{a}, h.items...)
	if len(h.items) > maxArtifacts {
		h.items = h.items[:maxArtifacts]
	}
}

func (a *Agent) ensureArtifacts() *artifactHub {
	if a.Artifacts == nil {
		a.Artifacts = newArtifactHub()
	}
	return a.Artifacts
}

func (a *Agent) showArtifact(argsJSON string) string {
	var x struct {
		Path  string `json:"path"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &x); err != nil || strings.TrimSpace(x.Path) == "" {
		return "show_artifact error: path required"
	}
	if a.Shares == nil {
		a.Shares = newFileShareHub()
	}
	if base := strings.TrimSpace(a.Cfg.PublicURL); base != "" {
		a.Shares.SetPublicBase(base)
	}
	ctx := a.bindDirs(context.Background())
	x.Path = resolveToolPath(ctx, x.Path)
	if !a.yolo() && !pathInWorkspace(ctx, x.Path) {
		return "show_artifact error: path outside working directory"
	}
	// Snapshot into workspace side data, then serve that copy.
	// The copy is outside the working directory; Register still accepts it
	// because it sits in this workspace's artifacts directory.
	servePath := strings.TrimSpace(x.Path)
	var extra []string
	if id := strings.TrimSpace(a.Cfg.WorkspaceID); id != "" {
		if copied, err := persistWorkspaceArtifact(id, x.Path); err == nil {
			servePath = copied
			extra = []string{workspaceArtifactsDir(id)}
		}
	}
	token, url, err := a.Shares.register(servePath, "view", extra, a.yolo())
	if err != nil {
		return "show_artifact error: " + err.Error()
	}
	title := strings.TrimSpace(x.Title)
	if title == "" {
		title = filepath.Base(x.Path)
	}
	art := Artifact{
		ID:      token,
		Title:   title,
		Path:    servePath,
		URL:     url,
		Token:   token,
		Created: time.Now().UTC(),
	}
	a.ensureArtifacts().Add(art)
	a.emitJSON("artifact", art)
	a.println("\033[35m▣ Artifact\033[0m " + title + " → " + url)
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		return fmt.Sprintf("artifact shown: %s\nurl: %s\nThe GUI opens this in the artifact panel (sandboxed iframe). Prefer self-contained HTML/CSS/JS. Call show_artifact again after a later edit; this preview does not update by itself.", title, url)
	}
	return fmt.Sprintf("artifact shown: %s\npath: %s\nGUI clients open /files/%s in the artifact panel. Prefer self-contained HTML. Call show_artifact again after a later edit; this preview does not update by itself.", title, url, token)
}

func persistWorkspaceArtifact(workspaceID, src string) (string, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return "", fmt.Errorf("empty path")
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		return "", err
	}
	in, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer in.Close()
	dir := workspaceArtifactsDir(workspaceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	base := filepath.Base(abs)
	dst := filepath.Join(dir, fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102-150405"), base))
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return "", err
	}
	return dst, nil
}
