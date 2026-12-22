package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// replyServer answers every Responses API call with text and records the model
// each request named.
func replyServer(t *testing.T, text string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		models = append(models, payload.Model)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "completed",
			"output": []map[string]any{{
				"type":    "message",
				"content": []map[string]any{{"type": "output_text", "text": text}},
			}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, models...)
	}
}

// Side-task model IDs are routed to their saved provider endpoint, not the process client's.
func TestSideTasksReachTheModelsOwnEndpoint(t *testing.T) {
	hits := map[string]int{}
	var mu sync.Mutex
	count := func(name string) {
		mu.Lock()
		hits[name]++
		mu.Unlock()
	}
	responses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count("responses")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"decision\":\"approve\",\"reason\":\"ok\"}"}]}]}`))
	}))
	defer responses.Close()
	chats := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count("chat")
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			t.Errorf("chat path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"decision\\\":\\\"ask\\\",\\\"reason\\\":\\\"needs a human\\\"}\"}}]}\n\n"))
	}))
	defer chats.Close()

	path := filepath.Join(t.TempDir(), "config.json")
	fc := fileConfig{
		ModelProviders: []modelProvider{
			{ID: "p-main", Name: "main", BaseURL: responses.URL, APIKey: "k1", ActiveModelID: "main-model",
				Models: []providerModel{{ID: "main-model"}}},
			{ID: "p-go", Name: "go", BaseURL: chats.URL, APIKey: "k2", ActiveModelID: "go-model",
				Models: []providerModel{{ID: "go-model", BaseURL: chats.URL + "/chat/completions"}}},
		},
		ActiveModelProviderID: "p-main",
	}
	if err := writeFileConfigForTest(path, fc); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Cfg:    Config{ConfigPath: path, Model: "main-model", AuxiliaryModel: "go-model", ThreadID: "t1"},
		Client: NewClient("k1"),
	}
	a.Client.BaseURL = responses.URL

	verdict, err := a.approvalReview(context.Background(), "exec", `{"command":"ls"}`, "/work", "", nil)
	if err != nil || verdict.Decision != "ask" {
		t.Fatalf("review verdict=%+v err=%v", verdict, err)
	}
	if hits["chat"] != 1 || hits["responses"] != 0 {
		t.Fatalf("review hit the wrong endpoint: %v", hits)
	}

	answer, err := a.modelClient("go-model").Delegate(context.Background(), "go-model", "medium", DelegateArgs{Task: "hi"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if hits["chat"] != 2 || hits["responses"] != 0 {
		t.Fatalf("delegate hit the wrong endpoint: %v", hits)
	}
	_ = answer
}

func TestAuxiliaryModelPrecedence(t *testing.T) {
	for _, test := range []struct {
		name    string
		task    auxiliaryTask
		cfg     Config
		runChat string
		want    string
	}{
		{"decision purpose beats the auxiliary model", auxReview, Config{Model: "chat-model", AuxiliaryModel: "aux-model", DecisionModel: "decision-model"}, "", "decision-model"},
		{"decision purpose beats the review flag", auxReview, Config{Model: "chat-model", DecisionModel: "decision-model", ReviewModel: "flag-model"}, "", "flag-model"},
		{"empty decision purpose uses the auxiliary model", auxReview, Config{Model: "chat-model", AuxiliaryModel: "aux-model"}, "", "aux-model"},
		{"empty decision purpose and auxiliary model use the chat model", auxReview, Config{Model: "chat-model"}, "", "chat-model"},
		{"decision purpose does not affect other side tasks", auxFilter, Config{Model: "chat-model", AuxiliaryModel: "aux-model", DecisionModel: "decision-model"}, "", "aux-model"},
		{"review flag beats the setting", auxReview, Config{Model: "chat-model", AuxiliaryModel: "aux-model", ReviewModel: "flag-model"}, "", "flag-model"},
		{"autopilot flag beats the setting", auxPilot, Config{Model: "chat-model", AuxiliaryModel: "aux-model", PilotModel: "flag-model"}, "", "flag-model"},
		{"thread title flag beats the auxiliary model", auxThreadTitle, Config{Model: "chat-model", AuxiliaryModel: "aux-model", DelegateFast: "flag-model"}, "", "flag-model"},
		{"thread title falls back to the chat model", auxThreadTitle, Config{Model: "chat-model", AuxiliaryModel: "aux-model"}, "", "chat-model"},
		{"blank flag is not a choice", auxReview, Config{Model: "chat-model", AuxiliaryModel: "aux-model", ReviewModel: "  "}, "", "aux-model"},
		{"the setting beats the chat model", auxReview, Config{Model: "chat-model", AuxiliaryModel: "aux-model"}, "", "aux-model"},
		{"the setting beats the run chat model", auxFilter, Config{Model: "chat-model", AuxiliaryModel: "aux-model"}, "run-model", "aux-model"},
		{"empty uses the run chat model", auxPilot, Config{Model: "chat-model"}, "run-model", "run-model"},
		{"the review flag stays with the review", auxFilter, Config{Model: "chat-model", ReviewModel: "flag-model"}, "", "chat-model"},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := &Agent{Cfg: test.cfg}
			if test.runChat != "" {
				target := chatTarget{Model: test.runChat}
				a.runChat = &target
			}
			if got := a.auxiliaryModel(test.task); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestAuxiliaryModelUnknownFallsBackAndLogsOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	fc := fileConfig{
		ModelProviders: []modelProvider{{
			ID:            "p1",
			Name:          "Provider one",
			BaseURL:       "https://example.invalid/v1",
			ActiveModelID: "known-model",
			Models:        []providerModel{{ID: "known-model"}},
		}},
		ActiveModelProviderID: "p1",
	}
	if err := writeFileConfigForTest(path, fc); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var lines []string
	a := &Agent{
		Cfg:  Config{Model: "chat-model", AuxiliaryModel: "ghost-model", ConfigPath: path},
		Emit: func(kind, text string) { mu.Lock(); lines = append(lines, text); mu.Unlock() },
	}
	for i := 0; i < 3; i++ {
		if got := a.auxiliaryModel(auxFilter); got != "chat-model" {
			t.Fatalf("unknown model must fall back to the chat model, got %q", got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 1 || !strings.Contains(lines[0], "ghost-model") {
		t.Fatalf("expected one fallback notice, got %#v", lines)
	}
	a.Cfg.ReviewModel = "ghost-flag"
	if got := a.auxiliaryModel(auxReview); got != "ghost-flag" {
		t.Fatalf("an explicit flag is not validated, got %q", got)
	}
}

func TestAuxiliaryModelSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	a := &Agent{Cfg: Config{Model: "chat-model", Mode: "auto", Reasoning: "high", ConfigPath: path, ContextLimit: 128000, MaxSteps: 200}}
	s := &appServer{agent: a}
	saved := "aux-model"
	if err := s.applySettings(agentSettings{AuxiliaryModel: &saved}); err != nil {
		t.Fatal(err)
	}
	fc, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if fc.AuxiliaryModel != "aux-model" || a.Cfg.AuxiliaryModel != "aux-model" {
		t.Fatalf("saved %q, config %q", a.Cfg.AuxiliaryModel, fc.AuxiliaryModel)
	}
	if got := s.settingsSnapshot()["auxiliary_model"]; got != "aux-model" {
		t.Fatalf("snapshot %v", got)
	}
	// A payload without the field keeps the saved value.
	if err := s.applySettings(agentSettings{}); err != nil {
		t.Fatal(err)
	}
	if a.Cfg.AuxiliaryModel != "aux-model" {
		t.Fatalf("an absent field cleared the setting: %q", a.Cfg.AuxiliaryModel)
	}
	// An empty value means the chat model, and it is stored that way.
	empty := ""
	if err := s.applySettings(agentSettings{AuxiliaryModel: &empty}); err != nil {
		t.Fatal(err)
	}
	fc, err = readConfiguration(path)
	if err != nil || fc.AuxiliaryModel != "" {
		t.Fatalf("stored %q, err %v", fc.AuxiliaryModel, err)
	}
	if got := a.auxiliaryModel(auxReview); got != "chat-model" {
		t.Fatalf("cleared setting must use the chat model, got %q", got)
	}
}

func TestDecisionPurposeSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	a := &Agent{Cfg: Config{Model: "chat-model", Mode: "auto", ConfigPath: path}}
	s := &appServer{agent: a}
	saved := "decision-model"
	if err := s.applySettings(agentSettings{DecisionModel: &saved}); err != nil {
		t.Fatal(err)
	}
	fc, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if fc.DecisionModel != "decision-model" || a.Cfg.DecisionModel != "decision-model" {
		t.Fatalf("saved %q, config %q", a.Cfg.DecisionModel, fc.DecisionModel)
	}
	if got := s.settingsSnapshot()["decision_model"]; got != "decision-model" {
		t.Fatalf("snapshot %v", got)
	}
	if err := s.applySettings(agentSettings{}); err != nil {
		t.Fatal(err)
	}
	if a.Cfg.DecisionModel != "decision-model" {
		t.Fatalf("an absent field cleared the setting: %q", a.Cfg.DecisionModel)
	}
	empty := ""
	if err := s.applySettings(agentSettings{DecisionModel: &empty}); err != nil {
		t.Fatal(err)
	}
	fc, err = readConfiguration(path)
	if err != nil || fc.DecisionModel != "" {
		t.Fatalf("stored %q, err %v", fc.DecisionModel, err)
	}
	if got := a.auxiliaryModel(auxReview); got != "chat-model" {
		t.Fatalf("cleared decision purpose must fall back to the chat model, got %q", got)
	}
}

func TestSideTasksUseTheResolvedModel(t *testing.T) {
	ctx := context.Background()

	t.Run("output filter", func(t *testing.T) {
		srv, models := replyServer(t, "only the facts")
		a := &Agent{
			Cfg:    Config{Model: "chat-model", AuxiliaryModel: "aux-model", OutputFilter: true},
			Client: &Client{BaseURL: srv.URL + "/v1", HTTP: srv.Client()},
		}
		args := `{"command":"go test ./...","output_focus":"failures"}`
		result := "exit_code=0\n" + strings.Repeat("a long output line\n", 20)
		got := a.filterExecResult(ctx, "run the tests", args, result)
		if !strings.Contains(got, "only the facts") {
			t.Fatalf("filter output %q", got)
		}
		if got := models(); len(got) != 1 || got[0] != "aux-model" {
			t.Fatalf("filter models %v", got)
		}
	})

	t.Run("approval review", func(t *testing.T) {
		srv, models := replyServer(t, `{"decision":"approve","reason":"safe"}`)
		a := &Agent{
			Cfg:    Config{Model: "chat-model", AuxiliaryModel: "aux-model"},
			Client: &Client{BaseURL: srv.URL + "/v1", HTTP: srv.Client()},
		}
		if _, err := a.approvalReview(ctx, "exec", `{"command":"ls"}`, "/tmp", "", nil); err != nil {
			t.Fatal(err)
		}
		if got := models(); len(got) != 1 || got[0] != "aux-model" {
			t.Fatalf("review models %v", got)
		}
	})

	t.Run("autopilot", func(t *testing.T) {
		srv, models := replyServer(t, `{"action":"done","message":"verified","reason":"finished"}`)
		a := &Agent{
			Cfg:    Config{Model: "chat-model", AuxiliaryModel: "aux-model", PilotReasoning: "high"},
			Client: &Client{BaseURL: srv.URL + "/v1", HTTP: srv.Client()},
		}
		if _, err := a.pilotReview(ctx, "objective", "report"); err != nil {
			t.Fatal(err)
		}
		if got := models(); len(got) != 1 || got[0] != "aux-model" {
			t.Fatalf("autopilot models %v", got)
		}
	})

	t.Run("delegate profiles use the active chat model", func(t *testing.T) {
		a := &Agent{
			Cfg:     Config{Model: "settings-model", AuxiliaryModel: "aux-model", DelegateFast: "flag-model", DelegateBalanced: "balanced-model", DelegateDeep: "deep-model"},
			runChat: &chatTarget{Model: "active-chat-model"},
		}
		for _, test := range []struct{ profile, effort string }{{"fast", "low"}, {"balanced", "medium"}, {"deep", "high"}} {
			if model, effort, err := a.delegateProfile(test.profile); err != nil || model != "active-chat-model" || effort != test.effort {
				t.Fatalf("%s: %q %q %v", test.profile, model, effort, err)
			}
		}
	})

	t.Run("web search uses its own model", func(t *testing.T) {
		srv, models := replyServer(t, "Result https://example.com")
		a := &Agent{Cfg: Config{
			Model: "chat-model", AuxiliaryModel: "aux-model", Web: true,
			Search: searchConfig{Kind: "openai", URL: srv.URL, APIKey: "search-key", Model: "search-model"},
		}}
		text, err := a.searchWeb(ctx, "keimling")
		if err != nil || !strings.Contains(text, "example.com") {
			t.Fatalf("%q %v", text, err)
		}
		if got := models(); len(got) != 1 || got[0] != "search-model" {
			t.Fatalf("search models %v", got)
		}
	})

	t.Run("web search never sends the chat model", func(t *testing.T) {
		srv, models := replyServer(t, "Result https://example.com")
		a := &Agent{Cfg: Config{
			Model: "chat-model", Web: true,
			Search: searchConfig{Kind: "openai", URL: srv.URL, APIKey: "search-key"},
		}}
		if _, err := a.searchWeb(ctx, "keimling"); err != nil {
			t.Fatal(err)
		}
		if got := models(); len(got) != 1 || got[0] != openAISearchModel {
			t.Fatalf("search models %v", got)
		}
	})
}

// writeFileConfigForTest saves a configuration the way the app writes it.
func writeFileConfigForTest(path string, fc fileConfig) error {
	return updateConfiguration(path, func(target *fileConfig) {
		*target = fc
	})
}
