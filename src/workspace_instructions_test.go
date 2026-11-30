package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkspaceInstructionsReachThePrompt(t *testing.T) {
	ws, err := ensureGlobalWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setWorkspaceInstructions(ws.ID, "Always answer in German."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = setWorkspaceInstructions(ws.ID, "") })

	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, WorkspaceRoot: ws.Root}}
	// The system prompt is what the model sees, not just the workspace block.
	if full := a.modelInstructions(); !strings.Contains(full, "Always answer in German.") {
		t.Fatalf("workspace instructions never reach the system prompt:\n%s", full)
	}
	text := a.workspacePrompt()
	if !strings.Contains(text, "Workspace instructions from the user:\nAlways answer in German.") {
		t.Fatalf("workspace instructions are missing from the prompt:\n%s", text)
	}
	// A model switch inside the same workspace keeps the text: it is not per thread.
	a.Cfg.ThreadID = "20260101-000000-000000001"
	if again := a.workspacePrompt(); !strings.Contains(again, "Always answer in German.") {
		t.Fatalf("another thread lost the workspace instructions:\n%s", again)
	}
}

// The host lists workspaces for the GUI. A missing field there emptied the
// form after a save, so the text looked lost while it was on disk.
func TestHostWorkspaceListCarriesInstructions(t *testing.T) {
	ws, err := ensureGlobalWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setWorkspaceInstructions(ws.ID, "Tabs, not spaces."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = setWorkspaceInstructions(ws.ID, "") })

	h, err := newHost("host-secret-token", "")
	if err != nil {
		t.Fatal(err)
	}
	defer h.StopAll()
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.Header.Set("Authorization", "Bearer host-secret-token")
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Tabs, not spaces.") {
		t.Fatalf("host list dropped the workspace instructions: %s", rec.Body.String())
	}
}

func TestWorkspaceInstructionsEndpoint(t *testing.T) {
	ws, err := ensureGlobalWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = setWorkspaceInstructions(ws.ID, "") })
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: &Agent{Cfg: Config{WorkspaceID: ws.ID}}})
	h := srv.Handler()

	body, _ := json.Marshal(map[string]string{"id": ws.ID, "instructions": "Use tabs."})
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/instructions", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "Use tabs.") {
		t.Fatalf("listing dropped the instructions: %s", rec.Body.String())
	}
}
