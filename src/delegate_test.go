package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDelegateProfilesUseActiveChatModel(t *testing.T) {
	c := Config{Model: "settings-model", DelegateFast: "small", DelegateBalanced: "regular", DelegateDeep: "large"}
	target := chatTarget{ProviderID: "active-provider", Model: "active-chat-model"}
	agent := &Agent{Cfg: c, runChat: &target}
	for _, test := range []struct{ p, e string }{{"fast", "low"}, {"balanced", "medium"}, {"deep", "high"}} {
		m, e, err := agent.delegateProfile(test.p)
		if err != nil || m != "active-chat-model" || e != test.e {
			t.Fatalf("%s: %s %s %v", test.p, m, e, err)
		}
	}
	if _, _, err := agent.delegateProfile("unknown"); err == nil {
		t.Fatal("unknown profile accepted")
	}
}
func TestDelegateIsolatedAndCounted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var p map[string]json.RawMessage
		if json.Unmarshal(body, &p) != nil {
			t.Error("invalid JSON")
		}
		if _, ok := p["tools"]; ok {
			t.Error("delegate must not have tools")
		}
		if string(p["tool_choice"]) != "\"none\"" {
			t.Errorf("tool choice %s", p["tool_choice"])
		}
		if strings.Contains(string(body), "previous chat") {
			t.Error("history leaked")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Found two issues"}]}],"usage":{"input_tokens":120,"output_tokens":22}}`))
	}))
	defer server.Close()
	c := NewClient("test-key")
	c.HTTP = &http.Client{Transport: rewriteTransport{endpoint: server.URL, base: http.DefaultTransport}}
	answer, err := c.Delegate(context.Background(), "mock-model", "medium", DelegateArgs{Task: "Review config", Context: "unit content", Profile: "balanced"}, nil)
	if err != nil || answer != "Found two issues" {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if c.InputTokens != 120 || c.OutputTokens != 22 {
		t.Fatalf("usage %d %d", c.InputTokens, c.OutputTokens)
	}
}

func TestDelegateImageUsesTheSeeingModelOnce(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	pixels := []byte("pixel-unique-vision-bytes")
	if err := os.WriteFile(img, pixels, 0o644); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pixels)
	var hits int
	var lastAuth string
	var lastBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		body, _ := io.ReadAll(r.Body)
		lastAuth = r.Header.Get("Authorization")
		lastBody = string(body)
		var p map[string]json.RawMessage
		if json.Unmarshal(body, &p) != nil {
			t.Error("invalid JSON")
		}
		if _, ok := p["tools"]; ok {
			t.Error("delegate must not have tools")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"A green sprout"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`))
	}))
	defer server.Close()
	a := &Agent{
		Client: NewClient("settings-key"),
		Cfg:    Config{DelegateFast: "text-model", DelegateBalanced: "balanced-model", DelegateDeep: "deep-model"},
	}
	a.Client.BaseURL = "http://127.0.0.1:1/v1"
	a.runChat = &chatTarget{ProviderID: "chat", Model: "see-model", BaseURL: server.URL, APIKey: "chat-key", Reasoning: "low", SeeImages: true}

	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "What is shown?", Context: "none", Profile: "fast", Image: img})
	if err != nil || answer != "A green sprout" {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if hits != 1 || !strings.Contains(lastBody, encoded) || !strings.Contains(lastBody, "input_image") || !strings.Contains(lastBody, "What is shown?") {
		t.Fatalf("hits %d body %s", hits, lastBody)
	}
	if strings.Contains(lastBody, "text-model") || lastAuth != "Bearer chat-key" || strings.Contains(lastBody, "old conversation") {
		t.Fatalf("auth %s body %s", lastAuth, lastBody)
	}
	if strings.Contains(answer, encoded) {
		t.Fatal("the text answer contains the image")
	}
	if a.Client.APIKey != "settings-key" || a.Client.BaseURL != "http://127.0.0.1:1/v1" {
		t.Fatalf("client endpoint not restored: %s %s", a.Client.BaseURL, a.Client.APIKey)
	}

	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "read this", Profile: "fast", Image: note}); err == nil || hits != 1 {
		t.Fatalf("text file err %v hits %d", err, hits)
	}
	a.runChat.SeeImages = false
	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "What is shown?", Profile: "fast", Image: img}); err == nil || hits != 1 {
		t.Fatalf("seeing off err %v hits %d", err, hits)
	}

	text, err := a.runDelegate(context.Background(), DelegateArgs{Task: "Add one and one", Context: "digits", Profile: "fast"})
	if err != nil || text != "A green sprout" || hits != 2 {
		t.Fatalf("text delegate %q err %v hits %d", text, err, hits)
	}
	if strings.Contains(lastBody, "input_image") || strings.Contains(lastBody, encoded) || !strings.Contains(lastBody, "see-model") || lastAuth != "Bearer chat-key" {
		t.Fatalf("auth %s body %s", lastAuth, lastBody)
	}
	if a.Client.APIKey != "settings-key" || a.Client.BaseURL != "http://127.0.0.1:1/v1" {
		t.Fatalf("client endpoint not restored after text delegate: %s %s", a.Client.BaseURL, a.Client.APIKey)
	}

	raw, _ := json.Marshal(map[string]any{"role": "user", "content": joinChatFiles("look", []chatFile{{Name: "shot.png", Path: img, Source: "temp"}})})
	// The delegate setting keeps the bytes out of the chat even when the chat model can see.
	main := expandChatFiles([]json.RawMessage{raw}, true, false, false)
	mainText := string(main[0])
	if strings.Contains(mainText, encoded) || strings.Contains(mainText, "input_image") || !strings.Contains(mainText, img) || !strings.Contains(mainText, imageDelegateHint) {
		t.Fatalf("main input: %s", mainText)
	}
	label := delegateLabel(`{"task":"What is shown?","image":"` + img + `","context":"","profile":"fast"}`)
	if !strings.Contains(label, "image="+img) || !strings.Contains(label, "What is shown?") {
		t.Fatal(label)
	}
}

func TestDelegateImageKeepsTheUserQuestion(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("pixel-unique-vision-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Ein Ladebildschirm"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()
	ask := "Wieviele Sachen in meiner Lieblingsfarbe siehst Du?"
	a := &Agent{Client: NewClient("settings-key")}
	a.runChat = &chatTarget{ProviderID: "chat", Model: "see-model", BaseURL: server.URL, APIKey: "chat-key", Reasoning: "low", SeeImages: true}
	a.History = []json.RawMessage{
		mustMessage("user", "Meine Lieblingsfarbe ist blau."),
		mustMessage("assistant", "Verstanden."),
		mustMessage("user", joinChatFiles(ask, []chatFile{{Name: "shot.png", Path: img, Source: "temp"}})),
	}
	rewritten := "Describe everything visible in this image in detail, including any text, UI elements, subjects, numbers, and layout."
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: rewritten, Context: "the title is DRG", Profile: "fast", Image: img})
	if err != nil || answer != "Ein Ladebildschirm" {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if !strings.Contains(body, ask) || !strings.Contains(body, "Meine Lieblingsfarbe ist blau.") || !strings.Contains(body, "the title is DRG") {
		t.Fatalf("delegate missed the question or the context: %s", body)
	}
	if strings.Contains(body, rewritten) {
		t.Fatal("the rewritten description replaced the user question")
	}
	if !strings.Contains(body, "at the level it was asked") {
		t.Fatal("delegate was not told to keep the question's scope")
	}
}

func mustMessage(role, content string) json.RawMessage {
	raw, err := json.Marshal(map[string]string{"role": role, "content": content})
	if err != nil {
		panic(err)
	}
	return raw
}

func TestDelegateToolRequiresAnImageArgument(t *testing.T) {
	var found bool
	for _, tool := range definitions(false, false) {
		if tool["name"] != "delegate" {
			continue
		}
		found = true
		params, _ := tool["parameters"].(map[string]any)
		props, _ := params["properties"].(map[string]any)
		if _, ok := props["image"]; !ok {
			t.Fatal("image argument missing")
		}
		required, _ := params["required"].([]string)
		got := map[string]bool{}
		for _, name := range required {
			got[name] = true
		}
		if !got["image"] || !got["task"] || !got["source"] {
			t.Fatalf("required %#v", required)
		}
		desc, _ := tool["description"].(string)
		if !strings.Contains(desc, "user's words") || !strings.Contains(desc, "Do not rewrite") {
			t.Fatal(desc)
		}
	}
	if !found {
		t.Fatal("delegate tool missing")
	}
	if !strings.Contains(sharedWorkInstructions(), "Each picture says whether its bytes are in this request") {
		t.Fatal("work prompt does not state clearly whether picture bytes are in the request")
	}
}

type rewriteTransport struct {
	endpoint string
	base     http.RoundTripper
}

func TestDelegateSourceSendsTheFileOnlyOnTheCall(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("UNIQUE-FILE-SENTENCE in the note."), 0o600); err != nil {
		t.Fatal(err)
	}
	var body string
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"the sentence is there"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()
	a := &Agent{
		Client:  NewClient("settings-key"),
		Cfg:     Config{Model: "settings-model", DelegateFast: "old-model", ContextLimit: 8000},
		runChat: &chatTarget{ProviderID: "active", Model: "active-chat-model", BaseURL: server.URL, APIKey: "chat-key"},
	}
	a.Client.BaseURL = "http://127.0.0.1:1/v1"
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "What sentence is in the file?", Profile: "fast", Source: path})
	if err != nil || answer != "the sentence is there" {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if !strings.Contains(body, "UNIQUE-FILE-SENTENCE") || strings.Contains(body, `"source"`) || !strings.Contains(body, "active-chat-model") || auth != "Bearer chat-key" {
		t.Fatalf("auth %s body %s", auth, body)
	}
	if a.Client.APIKey != "settings-key" || a.Client.BaseURL != "http://127.0.0.1:1/v1" {
		t.Fatalf("client endpoint not restored: %s %s", a.Client.BaseURL, a.Client.APIKey)
	}
	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "both", Profile: "fast", Source: path, Image: path}); err == nil {
		t.Fatal("picture and source accepted together")
	}
	label := delegateLabel(`{"task":"What sentence is in the file?","source":"` + path + `","image":"","context":"","profile":"fast"}`)
	if !strings.Contains(label, "source="+path) {
		t.Fatal(label)
	}
}

func TestDelegateSourceSplitsALargeList(t *testing.T) {
	dir := t.TempDir()
	var records []string
	for i, mark := range []string{"MARKER-A", "MARKER-B", "MARKER-C"} {
		records = append(records, `{"n":`+string(rune('0'+i))+`,"body":"`+strings.Repeat("x", 2400)+mark+`"}`)
	}
	path := filepath.Join(dir, "rows.json")
	if err := os.WriteFile(path, []byte("["+strings.Join(records, ",")+"]"), 0o600); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		text := "part"
		if strings.Contains(string(raw), "Combine these partial answers") {
			text = "combined"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"` + text + `"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()
	a := &Agent{
		Client:  NewClient("settings-key"),
		Cfg:     Config{Model: "settings-model", DelegateFast: "old-model", ContextLimit: 1000},
		runChat: &chatTarget{ProviderID: "active", Model: "active-chat-model", BaseURL: server.URL, APIKey: "chat-key", ContextLimit: 1000},
	}
	a.Client.BaseURL = "http://127.0.0.1:1/v1"
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "Name the markers.", Profile: "fast", Source: path})
	if err != nil || answer != "combined" {
		t.Fatalf("answer %q err %v calls %d", answer, err, len(bodies))
	}
	if len(bodies) < 2 {
		t.Fatalf("calls %d", len(bodies))
	}
	budget := delegateSourceBudget(1000)
	seen := map[string]int{}
	for _, body := range bodies {
		if len(body) > budget+4000 {
			t.Fatalf("body %d over budget %d", len(body), budget)
		}
		if !strings.Contains(body, "active-chat-model") {
			t.Fatalf("body used the wrong model: %s", body)
		}
		for _, mark := range []string{"MARKER-A", "MARKER-B", "MARKER-C"} {
			if strings.Contains(body, mark) {
				seen[mark]++
			}
		}
	}
	if seen["MARKER-A"] != 1 || seen["MARKER-B"] != 1 || seen["MARKER-C"] != 1 {
		t.Fatalf("markers %#v calls %d", seen, len(bodies))
	}
}

func TestDelegateSourceBudgetFollowsTheModelWindow(t *testing.T) {
	if got, want := delegateSourceBudget(1_000_000), 1_000_000*4*8/10; got != want || got <= 400_000 {
		t.Fatalf("million-token budget %d", got)
	}
	if got, want := delegateSourceBudget(128_000), 128_000*4*8/10; got != want {
		t.Fatalf("smaller window %d", got)
	}
}

func TestDelegateSourceUsesTheWholeModelWindow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wide.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(bytes.Repeat([]byte("x"), 8<<20)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("TAIL-MARKER")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	var hits int
	var sawTail bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		hits++
		sawTail = strings.Contains(string(raw), "TAIL-MARKER")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"read it"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()
	a := &Agent{
		Client:  NewClient("settings-key"),
		Cfg:     Config{Model: "settings-model", DelegateFast: "old-model", ContextLimit: 3_000_000},
		runChat: &chatTarget{ProviderID: "active", Model: "active-chat-model", BaseURL: server.URL, APIKey: "chat-key", ContextLimit: 3_000_000},
	}
	a.Client.BaseURL = "http://127.0.0.1:1/v1"
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "Is the tail there?", Profile: "fast", Source: path})
	if err != nil || answer != "read it" || hits != 1 || !sawTail {
		t.Fatalf("answer %q err %v hits %d tail %v", answer, err, hits, sawTail)
	}
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	u, _ := copy.URL.Parse(r.endpoint)
	copy.URL = u
	return r.base.RoundTrip(copy)
}

func TestDelegateToolGrantDropsRecursionAndFinish(t *testing.T) {
	got := delegateToolGrant(true, false, nil, nil)
	joined := " " + strings.Join(got, " ") + " "
	for _, want := range []string{" exec ", " read_file ", " data_processing "} {
		if !strings.Contains(joined, want) {
			t.Fatalf("grant misses %s: %v", want, got)
		}
	}
	for _, no := range []string{" delegate ", " finish_task "} {
		if strings.Contains(joined, no) {
			t.Fatalf("grant keeps %s: %v", no, got)
		}
	}
	got = delegateToolGrant(true, false, nil, []string{"exec", "delegate", "finish_task"})
	if len(got) != 1 || got[0] != "exec" {
		t.Fatalf("explicit grant = %v", got)
	}
}

func TestDelegateRejectsUnknownToolsAndSourceWithTools(t *testing.T) {
	a := &Agent{Client: &Client{}}
	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "x", Profile: "fast", Tools: "bogus"}); err == nil || !strings.Contains(err.Error(), "none or all") {
		t.Fatalf("unknown tools: %v", err)
	}
	if _, err := a.runDelegate(context.Background(), DelegateArgs{Task: "x", Profile: "fast", Tools: "all", Source: "notes.txt"}); err == nil || !strings.Contains(err.Error(), "not a source") {
		t.Fatalf("source with tools: %v", err)
	}
}

func TestDelegateAgentUsesToolsAndReturnsOnlyTheAnswer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	calls := 0
	var lastBody string
	var lastAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		lastBody = string(raw)
		lastAuth = r.Header.Get("Authorization")
		if calls == 1 {
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","name":"read_file","call_id":"c1","arguments":"{\"path\":\"note.txt\",\"start_line\":0,\"end_line\":0}"}],"usage":{"input_tokens":10,"output_tokens":3}}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER: hello"}]}],"usage":{"input_tokens":12,"output_tokens":4}}`)
	}))
	defer srv.Close()
	c := NewClient("settings-key")
	c.BaseURL = "http://127.0.0.1:1/v1"
	c.HTTP = srv.Client()
	a := &Agent{
		Client:  c,
		Cfg:     Config{Mode: "yolo", Model: "settings-model", DelegateFast: "legacy-title-model", WorkspaceRoot: dir, ThreadID: "test"},
		runChat: &chatTarget{ProviderID: "active", Model: "active-chat-model", BaseURL: srv.URL, APIKey: "chat-key"},
	}
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "read note.txt", Profile: "fast", Tools: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "ANSWER: hello" || calls != 2 {
		t.Fatalf("answer=%q calls=%d", answer, calls)
	}
	if !strings.Contains(lastBody, "active-chat-model") || lastAuth != "Bearer chat-key" {
		t.Fatalf("auth %s body %s", lastAuth, lastBody)
	}
	if a.Client.APIKey != "settings-key" || a.Client.BaseURL != "http://127.0.0.1:1/v1" {
		t.Fatalf("client endpoint not restored: %s %s", a.Client.BaseURL, a.Client.APIKey)
	}
}

func TestDelegateAgentUsesSelectedModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	calls := 0
	var lastBody string
	var lastAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		lastBody = string(raw)
		lastAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","name":"read_file","call_id":"c1","arguments":"{\"path\":\"note.txt\",\"start_line\":0,\"end_line\":0}"}],"usage":{"input_tokens":10,"output_tokens":3}}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER: hello"}]}],"usage":{"input_tokens":12,"output_tokens":4}}`)
	}))
	defer srv.Close()
	providers := []modelProvider{
		{ID: "p-main", Name: "main", BaseURL: "http://127.0.0.1:1/v1", APIKey: "main-key", ActiveModelID: "chat-model",
			Models: []providerModel{{ID: "chat-model"}}},
		{ID: "p-other", Name: "other", BaseURL: srv.URL + "/v1", APIKey: "other-key", ActiveModelID: "other-model",
			Models: []providerModel{{ID: "other-model", Delegate: boolPtr(true)}}},
	}
	a := delegateAgentForTest(t, srv, providers)
	a.Cfg.Mode = "yolo"
	a.Cfg.WorkspaceRoot = dir
	a.Client.BaseURL = "http://127.0.0.1:1/v1"
	a.Client.APIKey = "settings-key"
	a.runChat = &chatTarget{ProviderID: "p-main", Model: "chat-model", BaseURL: "http://127.0.0.1:1/v1", APIKey: "main-key"}
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "read note.txt", Profile: "fast", Tools: "all", Model: "other-model"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "ANSWER: hello" || calls != 2 {
		t.Fatalf("answer=%q calls=%d", answer, calls)
	}
	if !strings.Contains(lastBody, `"model":"other-model"`) || lastAuth != "Bearer other-key" {
		t.Fatalf("auth %s body %s", lastAuth, lastBody)
	}
	if a.Client.APIKey != "settings-key" || a.Client.BaseURL != "http://127.0.0.1:1/v1" {
		t.Fatalf("client endpoint not restored: %s %s", a.Client.BaseURL, a.Client.APIKey)
	}
}

func TestDelegateUsesConfiguredStepLimit(t *testing.T) {
	if delegateStepLimit(0) != 200 || delegateStepLimit(7) != 7 {
		t.Fatalf("limit 0=%d 7=%d", delegateStepLimit(0), delegateStepLimit(7))
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","name":"read_file","call_id":"c1","arguments":"{\"path\":\"note.txt\",\"start_line\":0,\"end_line\":0}"}],"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	a := &Agent{Client: c, Cfg: Config{Mode: "yolo", Model: "mock-model", WorkspaceRoot: dir, ThreadID: "test", MaxSteps: 2}}
	_, err = a.runDelegate(context.Background(), DelegateArgs{Task: "read note.txt", Profile: "fast", Tools: "all"})
	if err == nil || !strings.Contains(err.Error(), "step limit (2)") {
		t.Fatalf("step limit: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestDelegateEmitForwardsOnlyApprovalAndStatus(t *testing.T) {
	var kinds []string
	emit := delegateEmit(func(kind, text string) { kinds = append(kinds, kind) })
	for _, kind := range []string{"tool", "message", "timings", "approval", "status"} {
		emit(kind, "{}")
	}
	if len(kinds) != 2 || kinds[0] != "approval" || kinds[1] != "status" {
		t.Fatalf("kinds=%v", kinds)
	}
	if delegateEmit(nil) != nil {
		t.Fatal("nil parent must give nil emit")
	}
}

func TestDelegateAgentDoesNotEmitSubagentToolCards(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","name":"read_file","call_id":"c1","arguments":"{\"path\":\"note.txt\",\"start_line\":0,\"end_line\":0}"}],"usage":{"input_tokens":10,"output_tokens":3}}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER: hello"}]}],"usage":{"input_tokens":12,"output_tokens":4}}`)
	}))
	defer srv.Close()
	c := NewClient("settings-key")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	var emitted []string
	a := &Agent{
		Client: c,
		Cfg:    Config{Mode: "yolo", Model: "settings-model", WorkspaceRoot: dir, ThreadID: "test"},
		Emit:   func(kind, text string) { emitted = append(emitted, kind) },
	}
	answer, err := a.runDelegate(context.Background(), DelegateArgs{Task: "read note.txt", Profile: "fast", Tools: "all"})
	if err != nil || answer != "ANSWER: hello" {
		t.Fatalf("answer=%q err=%v", answer, err)
	}
	for _, kind := range emitted {
		if kind != "approval" && kind != "status" {
			t.Fatalf("subagent leaked %q event into the parent chat: %v", kind, emitted)
		}
	}
}

func TestDelegateTranscriptRefIsReadable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER: ok"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`))
	}))
	defer srv.Close()
	c := NewClient("settings-key")
	c.BaseURL = "http://127.0.0.1:1/v1"
	c.HTTP = srv.Client()
	a := &Agent{
		Client:  c,
		Cfg:     Config{Mode: "yolo", Model: "chat-model", WorkspaceRoot: t.TempDir(), ThreadID: "test"},
		runChat: &chatTarget{ProviderID: "active", Model: "active-chat-model", BaseURL: srv.URL, APIKey: "chat-key"},
	}
	answer, ref, err := a.runDelegateRef(context.Background(), DelegateArgs{Task: "say ok", Profile: "fast", Tools: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "ANSWER: ok" {
		t.Fatalf("answer: %q", answer)
	}
	if !strings.HasPrefix(ref, "delegate:") {
		t.Fatalf("ref: %q", ref)
	}
	path, err := resolveChatJournal(ref)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "ANSWER: ok") {
		t.Fatalf("journal %q err %v", data, err)
	}
	if !chatRef(ref) {
		t.Fatal("delegate ref not recognized")
	}
	if _, err := resolveChatJournal("delegate:../escape"); err == nil {
		t.Fatal("bad delegate ref accepted")
	}
	if _, err := resolveChatJournal("delegate:missing-id"); err == nil {
		t.Fatal("missing delegate journal accepted")
	}
	plain, plainRef, err := a.runDelegateRef(context.Background(), DelegateArgs{Task: "say ok", Profile: "fast"})
	if err != nil || plain != "ANSWER: ok" || plainRef != "" {
		t.Fatalf("plain delegate answer=%q ref=%q err=%v", plain, plainRef, err)
	}
}
