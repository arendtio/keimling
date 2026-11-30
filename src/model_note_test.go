package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeProviderFixture writes a config where only provider p1 curates the model
// "shared" and gives it a note of its own.
func writeProviderFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	var fc fileConfig
	fc.ModelProviders = []modelProvider{
		{ID: "p1", BaseURL: "https://a.example/v1", Models: []providerModel{{ID: "shared", Instructions: "NOTE-A"}}},
		{ID: "p2", BaseURL: "https://b.example/v1", Models: []providerModel{{ID: "m-b", Instructions: "NOTE-B"}}},
	}
	fc.ActiveModelProviderID = "p1"
	b, err := json.MarshalIndent(fc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The model note belongs to the provider that answers this request.
func TestModelNoteFollowsTheAnsweringModel(t *testing.T) {
	path := writeProviderFixture(t)
	a := &Agent{Cfg: Config{ConfigPath: path, WorkspaceID: "ws", ThreadID: "th"}}
	a.runChat = &chatTarget{ProviderID: "p2", Model: "m-b"}
	text := a.modelInstructions()
	if !strings.Contains(text, "NOTE-B") {
		t.Fatalf("answering model's note is missing:\n%s", text)
	}
	if strings.Contains(text, "NOTE-A") {
		t.Fatalf("another model's note leaked into the prompt:\n%s", text)
	}
}

// A model id curated on another provider must not lend its note to this call.
func TestModelNoteDoesNotComeFromAnotherProvider(t *testing.T) {
	path := writeProviderFixture(t)
	a := &Agent{Cfg: Config{ConfigPath: path, WorkspaceID: "ws", ThreadID: "th"}}
	a.runChat = &chatTarget{ProviderID: "p2", Model: "shared"}
	text := a.modelInstructions()
	if strings.Contains(text, "NOTE-A") {
		t.Fatalf("p1's note reached a request that p2 answers:\n%s", text)
	}
}
