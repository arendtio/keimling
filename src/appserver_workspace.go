package main

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (s *appServer) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := listWorkspaces()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cur := ""
	if s.agent != nil {
		cur = s.agent.Cfg.WorkspaceID
	}
	writeJSON(w, map[string]any{
		"current":    cur,
		"workspaces": list,
	})
}

func (s *appServer) handleWorkspaceOpen(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceOpenRequest(w, r, s.respondWorkspaceSwitch)
}

func (s *appServer) handleWorkspaceRename(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceRenameRequest(w, r)
}

func (s *appServer) handleWorkspaceInstructions(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		ID           string `json:"id"`
		Instructions string `json:"instructions"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	ws, err := setWorkspaceInstructions(body.ID, body.Instructions)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, ws)
}

func (s *appServer) handleWorkspaceRestore(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceRestoreRequest(w, r)
}

func (s *appServer) handleWorkspaceSwitch(w http.ResponseWriter, r *http.Request) {
	handleWorkspaceSwitchRequest(w, r, func(id string) error {
		_, err := readWorkspaceMeta(id)
		return err
	}, s.respondWorkspaceSwitch)
}

func (s *appServer) handleWorkspaceHide(w http.ResponseWriter, r *http.Request) {
	current := ""
	if s.agent != nil {
		current = s.agent.Cfg.WorkspaceID
	}
	handleWorkspaceHideRequest(w, r, current)
}

func (s *appServer) respondWorkspaceSwitch(w http.ResponseWriter, id string) {
	cfgPath := ""
	if s.agent != nil {
		cfgPath = s.agent.Cfg.ConfigPath
		if id == s.agent.Cfg.WorkspaceID {
			writeJSON(w, map[string]any{"ok": true, "id": id, "relaunch": false})
			return
		}
	}
	_ = mergeGuiPrefsWorkspace(cfgPath, id)
	writeJSON(w, map[string]any{
		"ok":       true,
		"id":       id,
		"relaunch": true,
	})
}

// workspaceMentionThread is the workspace thread a mention is recorded on.
// The agent instance's own thread id is not a workspace thread. When the
// worker is sitting on that placeholder, the mention moves to a real thread.
func (s *appServer) handleWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	query := r.URL.Query()
	preview := query.Get("preview") == "1"
	raw := query.Get("path")
	if !preview {
		raw = strings.TrimSpace(raw)
	}
	if strings.TrimSpace(raw) == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	root := strings.TrimSpace(s.agent.Cfg.WorkspaceRoot)
	if root == "" {
		http.Error(w, "no workspace", http.StatusForbidden)
		return
	}
	if preview && query.Get("workspace") != "" && query.Get("workspace") != s.agent.Cfg.WorkspaceID {
		http.Error(w, "workspace changed", http.StatusConflict)
		return
	}
	abs := raw
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	abs, err := filepath.Abs(abs)
	inside := false
	if err == nil {
		if preview {
			// Check the submitted location, not a symlink's destination.
			base, baseErr := filepath.Abs(root)
			rel, relErr := filepath.Rel(base, abs)
			inside = baseErr == nil && relErr == nil && filepath.IsLocal(rel)
		} else {
			inside = pathInside(root, abs)
		}
	}
	if !inside {
		http.Error(w, "path outside workspace", http.StatusForbidden)
		return
	}
	if preview {
		st, err := os.Stat(abs)
		if err != nil || !st.Mode().IsRegular() {
			http.Error(w, "not a readable file", http.StatusNotFound)
			return
		}
	}
	f, err := os.Open(abs)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() || (preview && !st.Mode().IsRegular()) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	name := filepath.Base(abs)
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if preview {
		ct = "text/plain; charset=utf-8"
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	disp := "inline"
	if v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("download"))); v != "" && v != "0" && v != "false" {
		disp = "attachment"
	}
	w.Header().Set("Content-Type", ct)
	if cd := mime.FormatMediaType(disp, map[string]string{"filename": name}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=0")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func (s *appServer) handleAttachment(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
			http.Error(w, "invalid path", http.StatusBadRequest)
			return
		}
		saved, err := copyDroppedChatFile(attachmentRoot(), body.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"id": saved.ID, "name": saved.Name})
		return
	}
	if err := r.ParseMultipartForm(chatUploadLimit); err != nil {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file required", http.StatusBadRequest)
		return
	}
	defer file.Close()
	saved, err := saveChatUpload(attachmentRoot(), hdr.Filename, file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"id": saved.ID, "name": saved.Name})
}

func (s *appServer) handleWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	files := searchWorkspaceFiles(s.agent.Cfg.WorkspaceRoot, r.URL.Query().Get("q"), 12)
	if files == nil {
		files = []map[string]string{}
	}
	writeJSON(w, map[string]any{"files": files})
}

func (s *appServer) workspaceMentionThread() (string, error) {
	if s.agent == nil || strings.TrimSpace(s.agent.Cfg.AgentInstanceID) != "" {
		return "", fmt.Errorf("no workspace thread")
	}
	view := s.shellThreadID()
	if isWorkspaceThreadID(view) {
		return view, nil
	}
	list, err := listThreads(s.agent.Cfg.WorkspaceID)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", fmt.Errorf("no workspace thread")
	}
	id := list[0].ID
	return id, nil
}
