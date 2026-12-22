package main

import (
	"context"
	"path/filepath"
	"testing"
)

// A workspace server runs each chat on a fresh newRunAgent client. Its token
// usage must still reach the session spend shown beside the composer.
func TestSessionSpendUsesForkedRunClientUsage(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "gpt",
			Models: []providerModel{{ID: "gpt", PromptPrice: "0.001", CompletionPrice: "0.002"}},
		}},
	})
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	thMeta, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	thID := thMeta.ID
	a := &Agent{
		Cfg: Config{
			ConfigPath: cfgPath, WorkspaceID: ws.ID, ThreadID: thID,
			Model: "gpt", Key: "k", BaseURL: "https://api.openai.com/v1",
		},
		Client: NewClient("k"),
	}
	a.Client.BaseURL = "https://api.openai.com/v1"
	srv := newAppServer(appServerOpts{AccessSecret: "s", Agent: a})
	run, err := srv.newRunAgent(thID)
	if err != nil {
		t.Fatal(err)
	}
	run.Client.finishChatResponse("gpt", "hi", nil, 1000, 500, false)

	snap := srv.budgetSnapshot(context.Background(), false)
	spend := snap["session"].(sessionSpendInfo)
	if spend.InputTokens != 1000 || spend.OutputTokens != 500 {
		t.Fatalf("session tokens = %d/%d, want 1000/500", spend.InputTokens, spend.OutputTokens)
	}
	if !spend.Priced || spend.EstimateUSD == nil || *spend.EstimateUSD != 2.0 {
		t.Fatalf("session spend = %+v, want priced $2.00", spend)
	}
}
