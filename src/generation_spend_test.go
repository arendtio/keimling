package main

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func generationTestServer(t *testing.T, cost float64) *httptest.Server {
	t.Helper()
	videoBytes := []byte("\x00\x00\x00\x18ftypmp42fake-video")
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/videos":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job1","status":"queued"}`))
		case "/api/v1/videos/job1":
			writeJSON(w, map[string]any{
				"id":     "job1",
				"status": "completed",
				"usage":  map[string]any{"cost": cost},
			})
		case "/api/v1/videos/job1/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(videoBytes)
		default:
			http.NotFound(w, r)
		}
	}))
}

func generationSpendAgent(t *testing.T, srv *httptest.Server, kind string) *Agent {
	t.Helper()
	providers := []modelProvider{{
		ID: "or", Name: "OpenRouter", BaseURL: srv.URL + "/api/v1", Kind: kind, ActiveModelID: "chat-model",
		Models: []providerModel{
			{ID: "chat-model"},
			{ID: "video-model", GeneratesVideo: true, Delegate: boolPtr(true)},
		},
	}}
	a := delegateAgentForTest(t, srv, providers)
	a.Cfg.ThreadID = "20261224-120000-000000001"
	a.Cfg.VideoGenerationModel = "video-model"
	a.Cfg.VideoGenerationProviderID = "or"
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = a.Cfg.ConfigPath
	t.Cleanup(func() { spendConfigFile = prevSpend })
	return a
}

func TestGenerationSpendShowsInChatCost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := generationTestServer(t, 0.75)
	defer srv.Close()
	a := generationSpendAgent(t, srv, "openrouter")

	out, err := a.runGenerateTool(context.Background(), "video", `{"prompt":"a clip","image":"","audio":""}`)
	if err != nil {
		t.Fatal(err)
	}
	if out == "" {
		t.Fatal("generation returned no result")
	}
	_, _, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || math.Abs(usd-0.75) > 1e-9 {
		t.Fatalf("chat spend = %v priced=%v, want 0.75", usd, priced)
	}
}

func TestDelegateGenerationSpendShowsInChatCost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := generationTestServer(t, 0.5)
	defer srv.Close()
	a := generationSpendAgent(t, srv, "openrouter")

	if _, err := a.runDelegate(context.Background(), DelegateArgs{Model: "video-model", Task: "a clip", Profile: "fast"}); err != nil {
		t.Fatal(err)
	}
	_, _, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || math.Abs(usd-0.5) > 1e-9 {
		t.Fatalf("chat spend = %v priced=%v, want 0.5", usd, priced)
	}
}

func TestDelegateTextSpendShowsInChatCost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":5,"cost":0.03}}`))
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai", ActiveModelID: "chat-model",
		Models: []providerModel{{ID: "chat-model", Delegate: boolPtr(true)}},
	}}
	a := delegateAgentForTest(t, srv, providers)
	a.Cfg.ThreadID = "20261224-120000-000000001"
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = a.Cfg.ConfigPath
	t.Cleanup(func() { spendConfigFile = prevSpend })

	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "hello", Profile: "fast"}); err != nil {
		t.Fatal(err)
	}
	_, _, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || math.Abs(usd-0.03) > 1e-9 {
		t.Fatalf("chat spend = %v priced=%v, want 0.03", usd, priced)
	}
}

func TestReviewModelSpendShowsInChatCost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"{\"decision\":\"ask\",\"reason\":\"outside working directory\"}"}]}],"usage":{"input_tokens":10,"output_tokens":5,"cost":0.04}}`))
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai", ActiveModelID: "chat-model",
		Models: []providerModel{{ID: "chat-model"}, {ID: "decision-model"}},
	}}
	a := delegateAgentForTest(t, srv, providers)
	a.Cfg.ThreadID = "20261224-120000-000000002"
	a.Cfg.DecisionModel = "decision-model"
	a.Client.BaseURL = srv.URL + "/v1"
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = a.Cfg.ConfigPath
	t.Cleanup(func() { spendConfigFile = prevSpend })

	verdict, err := a.approvalReview(context.Background(), "exec", `{"command":"echo asd > /test.txt"}`, a.threadDir(), "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if verdict.Decision != "ask" {
		t.Fatalf("verdict = %+v, want ask", verdict)
	}
	_, _, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || math.Abs(usd-0.04) > 1e-9 {
		t.Fatalf("chat spend = %v priced=%v, want 0.04", usd, priced)
	}
	recs := readSpendRecords(spendDir())
	for _, rec := range recs {
		if rec.ThreadID == a.Cfg.ThreadID && rec.Call == "review" {
			return
		}
	}
	t.Fatal("review call was not recorded in the spend ledger")
}

func TestSubagentDelegateSpendShowsInChatCost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":5,"cost":0.05}}`))
	}))
	defer srv.Close()
	providers := []modelProvider{{
		ID: "p1", Name: "P1", BaseURL: srv.URL + "/v1", Kind: "openai", ActiveModelID: "chat-model",
		Models: []providerModel{{ID: "chat-model"}},
	}}
	a := delegateAgentForTest(t, srv, providers)
	a.Cfg.ThreadID = "20261224-120000-000000003"
	a.Client.Spend = agentSpendHook(a)
	prevSpend := spendConfigFile
	spendConfigFile = a.Cfg.ConfigPath
	t.Cleanup(func() { spendConfigFile = prevSpend })

	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "hello", Profile: "fast", Tools: "all"}); err != nil {
		t.Fatal(err)
	}
	_, _, usd, priced := threadSpend(spendDir(), a.Cfg.ThreadID)
	if !priced || math.Abs(usd-0.05) > 1e-9 {
		t.Fatalf("chat spend = %v priced=%v, want 0.05", usd, priced)
	}
}
