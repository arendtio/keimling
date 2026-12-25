package main

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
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
			Models: []providerModel{{ID: "gpt", modelPriceFields: modelPriceFields{PromptPrice: "0.001", CompletionPrice: "0.002"}}},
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
	prevSpend := spendConfigFile
	spendConfigFile = cfgPath
	defer func() { spendConfigFile = prevSpend }()
	a.Client.BaseURL = "https://api.openai.com/v1"
	a.Client.Spend = agentSpendHook(a)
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

// The composer figure is the sum of this chat's recorded calls, not all its
// tokens multiplied by the model that happens to be selected now.
func TestSessionSpendSumsThreadCallsAcrossModels(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	write := func(active string) {
		writeModelConfig(t, cfgPath, fileConfig{
			ActiveModelProviderID: "p1",
			ModelProviders: []modelProvider{{
				ID: "p1", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", Kind: "openai",
				APIKey: "k", ActiveModelID: active,
				Models: []providerModel{
					{ID: "sonnet", modelPriceFields: modelPriceFields{PromptPrice: "0.000002", CompletionPrice: "0.000010"}},
					{ID: "cheap", modelPriceFields: modelPriceFields{PromptPrice: "0.000000018", CompletionPrice: "0.00000045"}},
				},
			}},
		})
	}
	write("cheap")
	prevSpend := spendConfigFile
	spendConfigFile = cfgPath
	defer func() { spendConfigFile = prevSpend }()

	const th = "20261222-203000-000000001"
	now := time.Now().UTC().Format(time.RFC3339)
	recordModelSpend(spendDir(), spendRecord{Time: now, Model: "sonnet", ThreadID: th, InputTokens: 1000, OutputTokens: 100})
	recordModelSpend(spendDir(), spendRecord{Time: now, Model: "cheap", ThreadID: th, InputTokens: 100000, OutputTokens: 500})

	want := 1000*0.000002 + 100*0.000010 + 100000*0.000000018 + 500*0.00000045
	s := &appServer{agent: &Agent{Cfg: Config{ConfigPath: cfgPath, ThreadID: th}}}
	for _, active := range []string{"cheap", "sonnet"} {
		write(active)
		snap := s.budgetSnapshot(context.Background(), false)
		spend := snap["session"].(sessionSpendInfo)
		if spend.InputTokens != 101000 || spend.OutputTokens != 600 {
			t.Fatalf("%s: session tokens = %d/%d", active, spend.InputTokens, spend.OutputTokens)
		}
		if !spend.Priced || spend.EstimateUSD == nil || math.Abs(*spend.EstimateUSD-want) > 1e-9 {
			t.Fatalf("%s: session spend = %+v, want %v", active, spend, want)
		}
	}
}

func TestForkedRunSpendUsesRunThread(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	writeModelConfig(t, cfgPath, fileConfig{
		ActiveModelProviderID: "p1",
		ModelProviders: []modelProvider{{
			ID: "p1", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", Kind: "openai",
			APIKey: "k", ActiveModelID: "gpt",
			Models: []providerModel{{ID: "gpt", modelPriceFields: modelPriceFields{PromptPrice: "0.001", CompletionPrice: "0.002"}}},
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
			ConfigPath: cfgPath, WorkspaceID: ws.ID, ThreadID: "shell-thread",
			Model: "gpt", Key: "k", BaseURL: "https://api.openai.com/v1",
		},
		Client: NewClient("k"),
	}
	prevSpend := spendConfigFile
	spendConfigFile = cfgPath
	defer func() { spendConfigFile = prevSpend }()
	a.Client.BaseURL = "https://api.openai.com/v1"
	a.Client.Spend = agentSpendHook(a)
	srv := newAppServer(appServerOpts{AccessSecret: "s", Agent: a})
	run, err := srv.newRunAgent(thID)
	if err != nil {
		t.Fatal(err)
	}
	run.Client.finishChatResponse("gpt", "hi", nil, 1000, 500, false)

	_, _, usd, priced := threadSpend(spendDir(), thID)
	if !priced || math.Abs(usd-2.0) > 1e-9 {
		t.Fatalf("run thread spend = %v priced=%v, want 2.0", usd, priced)
	}
	_, _, shellUSD, shellPriced := threadSpend(spendDir(), "shell-thread")
	if shellPriced || shellUSD != 0 {
		t.Fatalf("shell thread spend = %v priced=%v, want 0", shellUSD, shellPriced)
	}
}
