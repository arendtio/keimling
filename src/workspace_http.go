package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func decodeWorkspaceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !requirePost(w, r) {
		return "", false
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return "", false
	}
	return strings.TrimSpace(body.ID), true
}

func handleWorkspaceOpenRequest(w http.ResponseWriter, r *http.Request, respond func(http.ResponseWriter, string)) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	ws, err := ensureWorkspaceNamed(body.Path, body.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	respond(w, ws.ID)
}

func handleWorkspaceRenameRequest(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	var body struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &body, 1<<16) {
		return
	}
	ws, err := renameWorkspace(body.ID, body.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ws)
}

func handleWorkspaceRestoreRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := decodeWorkspaceID(w, r)
	if !ok {
		return
	}
	if err := showWorkspace(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}

func handleWorkspaceSwitchRequest(w http.ResponseWriter, r *http.Request, check func(string) error, respond func(http.ResponseWriter, string)) {
	id, ok := decodeWorkspaceID(w, r)
	if !ok {
		return
	}
	if err := check(id); err != nil {
		http.Error(w, "unknown workspace", http.StatusNotFound)
		return
	}
	respond(w, id)
}

func handleWorkspaceHideRequest(w http.ResponseWriter, r *http.Request, currentWorkspaceID string) {
	id, ok := decodeWorkspaceID(w, r)
	if !ok {
		return
	}
	if id == strings.TrimSpace(currentWorkspaceID) {
		http.Error(w, "switch to another workspace before removing this one from the menu", http.StatusBadRequest)
		return
	}
	if err := hideWorkspace(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}
