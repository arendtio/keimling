package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// traceFixture is an agent whose trace state is a temp directory, with the
// config path empty so traceSettings falls back to the field.
func traceFixture(t *testing.T, cfg traceConfig) *Agent {
	t.Helper()
	cfg.Dir = filepath.Join(t.TempDir(), "trace")
	return &Agent{Cfg: Config{WorkspaceID: "ws1", ThreadID: "th1", Trace: cfg}}
}

func testResponse(text string, calls ...string) Response {
	resp := Response{Status: "completed"}
	if text != "" {
		b, _ := json.Marshal(chatMessageItem(text))
		resp.Output = append(resp.Output, b)
	}
	for _, call := range calls {
		name, args, _ := strings.Cut(call, " ")
		b, _ := json.Marshal(chatCallItem("call1", name, args, ""))
		resp.Output = append(resp.Output, b)
	}
	return resp
}

func readTraceFile(t *testing.T, a *Agent) []traceRecord {
	t.Helper()
	path := tracePath(a.Cfg.Trace, traceKey(a.Cfg.WorkspaceID, a.Cfg.ThreadID, ""))
	records, err := readTraceRecords(path)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func TestTraceRecordsTheRequestBodyVerbatim(t *testing.T) {
	a := traceFixture(t, traceConfig{Enabled: true})
	body := []byte(`{"model":"m","instructions":"hello"}`)
	a.traceResponse(body, testResponse("hi"), nil)
	records := readTraceFile(t, a)
	if len(records) != 1 {
		t.Fatalf("records %d", len(records))
	}
	if string(records[0].Request) != string(body) {
		t.Fatalf("request %s", records[0].Request)
	}
	if !strings.Contains(records[0].Answer, "hi") || records[0].Thread != "th1" {
		t.Fatalf("record %+v", records[0])
	}
}

func TestTraceIsOffByDefault(t *testing.T) {
	a := traceFixture(t, traceConfig{})
	a.traceResponse([]byte(`{"model":"m"}`), testResponse("hi"), nil)
	if records := readTraceFile(t, a); len(records) != 0 {
		t.Fatalf("records %d while off", len(records))
	}
}

func TestTraceKeepsOnlyTheNewestConfiguredRecords(t *testing.T) {
	const keep = 100
	a := traceFixture(t, traceConfig{Enabled: true, Keep: keep})
	for i := 1; i <= keep+5; i++ {
		a.traceResponse([]byte(fmt.Sprintf(`{"n":%d}`, i)), testResponse("done"), nil)
	}
	records := readTraceFile(t, a)
	if len(records) != keep {
		t.Fatalf("records %d, want %d", len(records), keep)
	}
	if got := string(records[0].Request); got != `{"n":6}` {
		t.Fatalf("oldest record %s, want n=6", got)
	}
	if got := string(records[len(records)-1].Request); got != `{"n":105}` {
		t.Fatalf("newest record %s, want n=105", got)
	}
	files, err := traceRecordFiles(tracePath(a.Cfg.Trace, traceKey(a.Cfg.WorkspaceID, a.Cfg.ThreadID, "")))
	if err != nil || len(files) != keep {
		t.Fatalf("record files %d, %v", len(files), err)
	}
	if msg := a.traceLogTool(`{"entry":1}`); !strings.Contains(msg, `"n": 105`) {
		t.Fatalf("newest entry: %s", msg)
	}
	if msg := a.traceLogTool(`{"entry":100}`); !strings.Contains(msg, `"n": 6`) {
		t.Fatalf("oldest kept entry: %s", msg)
	}
}

func TestTraceKeepsAllRecordsUpToTheLimit(t *testing.T) {
	const keep = 100
	a := traceFixture(t, traceConfig{Enabled: true, Keep: keep})
	for i := 1; i <= keep; i++ {
		a.traceResponse([]byte(fmt.Sprintf(`{"n":%d}`, i)), testResponse("done"), nil)
	}
	records := readTraceFile(t, a)
	if len(records) != keep || string(records[0].Request) != `{"n":1}` {
		t.Fatalf("records %d first %s", len(records), records[0].Request)
	}
}

func TestTraceKeepZeroKeepsEveryRecord(t *testing.T) {
	a := traceFixture(t, traceConfig{Enabled: true})
	for i := 1; i <= 105; i++ {
		a.traceResponse([]byte(fmt.Sprintf(`{"n":%d}`, i)), testResponse("done"), nil)
	}
	records := readTraceFile(t, a)
	if len(records) != 105 {
		t.Fatalf("records %d, want 105", len(records))
	}
	if got := string(records[0].Request); got != `{"n":1}` {
		t.Fatalf("oldest record %s, want n=1", got)
	}
}

func TestTraceMatchAppliesToTheAnswerAndToolArguments(t *testing.T) {
	a := traceFixture(t, traceConfig{Enabled: true, Match: `"instance_id":"x"`})
	// A matching tool call is recorded.
	a.traceResponse([]byte(`{"n":1}`), testResponse("", `message_agent {"instance_id":"x","text":"x"}`), nil)
	// A non-matching answer is dropped.
	a.traceResponse([]byte(`{"n":2}`), testResponse("all good"), nil)
	// A failed call without an answer never matches.
	a.traceResponse([]byte(`{"n":3}`), Response{}, errors.New("boom"))
	records := readTraceFile(t, a)
	if len(records) != 1 || !strings.Contains(string(records[0].Request), `"n":1`) {
		t.Fatalf("records %+v", records)
	}
}

func TestTraceMatchIsAnUnanchoredSubstringMatch(t *testing.T) {
	a := traceFixture(t, traceConfig{Enabled: true, Match: "project_update"})
	a.traceResponse([]byte(`{}`), testResponse("", `mcp__Operations__project_update_status {"id":"p"}`), nil)
	if records := readTraceFile(t, a); len(records) != 1 {
		t.Fatalf("unanchored match failed: %d", len(records))
	}
	// Case-sensitive unless the expression says otherwise.
	other := traceFixture(t, traceConfig{Enabled: true, Match: "Project_Update"})
	other.traceResponse([]byte(`{}`), testResponse("", `mcp__Operations__project_update_status {}`), nil)
	if records := readTraceFile(t, other); len(records) != 0 {
		t.Fatalf("case-insensitive by accident: %d", len(records))
	}
}

func TestTraceKeyFollowsTheAgentInstance(t *testing.T) {
	if got := traceKey("ws", "th", "agent-1"); got != "agent-agent-1" {
		t.Fatalf("instance key %q", got)
	}
	if got := traceKey("", "th", ""); got != "__th" {
		t.Fatalf("thread key %q", got)
	}
	if got := traceKey("", "", ""); got != "" {
		t.Fatalf("empty key %q", got)
	}
	// A path separator in an id must not escape the directory.
	if got := traceKey("a/b", "../x", ""); strings.ContainsAny(got, `/\`) {
		t.Fatalf("unsafe key %q", got)
	}
}

func TestTraceLogListsAndReadsOneEntry(t *testing.T) {
	a := traceFixture(t, traceConfig{Enabled: true})
	for _, body := range []string{`{"n":1}`, `{"n":2}`} {
		a.traceResponse([]byte(body), testResponse("done"), nil)
	}
	list := a.traceLogTool(`{"entry":0}`)
	if !strings.Contains(list, "entries: 2") || !strings.Contains(list, "newest first") {
		t.Fatalf("list: %s", list)
	}
	newest := a.traceLogTool(`{"entry":1}`)
	if !strings.Contains(newest, `"n": 2`) {
		t.Fatalf("entry 1 is not the newest: %s", newest)
	}
	oldest := a.traceLogTool(`{"entry":2}`)
	if !strings.Contains(oldest, `"n": 1`) {
		t.Fatalf("entry 2: %s", oldest)
	}
	if msg := a.traceLogTool(`{"entry":3}`); !strings.Contains(msg, "only 2 entries") {
		t.Fatalf("past the end: %s", msg)
	}
}

func TestTraceLogNeedsARecordedRequest(t *testing.T) {
	a := traceFixture(t, traceConfig{})
	if msg := a.traceLogTool(`{}`); !strings.Contains(msg, "no recorded requests") {
		t.Fatalf("empty: %s", msg)
	}
}

func TestTraceLogResolvesAChatReference(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "trace")
	a := &Agent{Cfg: Config{Trace: traceConfig{Enabled: true, Dir: dir}}}
	path := tracePath(a.Cfg.Trace, traceKey(ws.ID, th.ID, ""))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(traceRecord{Time: "now", Thread: th.ID, Bytes: 3, Request: json.RawMessage(`{"a":1}`)})
	if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := "chat:" + ws.Name + "/" + th.Title
	if got, err := a.tracePathForChat(ref); err != nil || got != path {
		t.Fatalf("resolved %q, %v; want %q", got, err, path)
	}
	if msg := a.traceLogTool(`{"chat":"` + ref + `","entry":1}`); !strings.Contains(msg, `"a": 1`) {
		t.Fatalf("entry: %s", msg)
	}
	if msg := a.traceLogTool(`{"chat":"not-a-chat"}`); !strings.Contains(msg, "not a chat reference") {
		t.Fatalf("bad ref: %s", msg)
	}
}

func TestTraceLogResolvesAnAgentReference(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "Do work.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Worker-1")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "trace")
	a := &Agent{Cfg: Config{Trace: traceConfig{Enabled: true, Dir: dir}}}
	path := tracePath(a.Cfg.Trace, traceKey("", "", inst.ID))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(traceRecord{Time: "now", Agent: inst.ID, Bytes: 3, Request: json.RawMessage(`{"a":1}`)})
	if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := "agent:" + inst.ID
	if got, err := a.tracePathForChat(ref); err != nil || got != path {
		t.Fatalf("resolved %q, %v; want %q", got, err, path)
	}
	if msg := a.traceLogTool(`{"chat":"` + ref + `","entry":1}`); !strings.Contains(msg, `"a": 1`) {
		t.Fatalf("entry: %s", msg)
	}
	if msg := a.traceLogTool(`{"chat":"agent:"}`); !strings.Contains(msg, "agent reference needs an instance id") {
		t.Fatalf("bad agent ref: %s", msg)
	}
}

func TestTracingToolRejectsABadExpression(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	a := &Agent{Cfg: Config{ConfigPath: cfgPath}}
	if msg := a.tracingTool(`{"state":"on","match":"([unclosed"}`); !strings.Contains(msg, "tracing error: match") {
		t.Fatalf("bad expression accepted: %s", msg)
	}
	if msg := a.tracingTool(`{"state":"maybe"}`); !strings.Contains(msg, "status, on, or off") {
		t.Fatalf("bad state accepted: %s", msg)
	}
	// Nothing was written: a rejected expression must not persist.
	if _, err := os.Stat(cfgPath); err == nil {
		if fc, _ := readConfiguration(cfgPath); fc.Trace.Match != "" || fc.Trace.Enabled {
			t.Fatalf("persisted after rejection: %+v", fc.Trace)
		}
	}
}

func TestTracingToolPersistsAndReports(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{ConfigPath: cfgPath, WorkspaceID: "ws", ThreadID: "th"}}
	msg := a.tracingTool(`{"state":"on","dir":"` + filepath.Join(t.TempDir(), "d") + `","match":"(?i)project_update","keep":25}`)
	if !strings.Contains(msg, "tracing on") {
		t.Fatalf("status: %s", msg)
	}
	fc, err := readConfiguration(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fc.Trace.Enabled || fc.Trace.Match != "(?i)project_update" || fc.Trace.Dir == "" || fc.Trace.Keep != 25 {
		t.Fatalf("persisted %+v", fc.Trace)
	}
	if !strings.Contains(msg, "newest 25") {
		t.Fatalf("keep status: %s", msg)
	}
	// The live file, not the process copy, decides: a later status follows it.
	fc.Trace.Enabled = false
	if err := updateConfiguration(cfgPath, func(inner *fileConfig) { inner.Trace = fc.Trace }); err != nil {
		t.Fatal(err)
	}
	if got := a.tracingTool(`{"state":"status"}`); !strings.Contains(got, "tracing off") {
		t.Fatalf("live status: %s", got)
	}
	if got := a.tracingTool(`{"keep":-1}`); !strings.Contains(got, "keep must be 0 or a positive") {
		t.Fatalf("bad keep accepted: %s", got)
	}
	if got := a.tracingTool(`{"match_reset":true}`); !strings.Contains(got, "(none, every request is recorded)") {
		t.Fatalf("match_reset: %s", got)
	}
}

func TestTraceSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	a := &Agent{Cfg: Config{ConfigPath: path, ContextLimit: 128000, MaxSteps: 200}}
	s := &appServer{agent: a}
	on, dir, match, keep := true, filepath.Join(t.TempDir(), "d"), "(?i)message_agent", 40
	if err := s.applySettings(agentSettings{TraceEnabled: &on, TraceDir: &dir, TraceMatch: &match, TraceKeep: &keep}); err != nil {
		t.Fatal(err)
	}
	fc, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if !fc.Trace.Enabled || fc.Trace.Dir != dir || fc.Trace.Match != match || fc.Trace.Keep != keep {
		t.Fatalf("saved %+v", fc.Trace)
	}
	if got := s.settingsSnapshot()["trace_enabled"]; got != true {
		t.Fatalf("snapshot %v", got)
	}
	if got := s.settingsSnapshot()["trace_keep"]; got != keep {
		t.Fatalf("keep snapshot %v", got)
	}
	// An absent field keeps the saved value.
	if err := s.applySettings(agentSettings{}); err != nil {
		t.Fatal(err)
	}
	if a.Cfg.Trace.Match != match || !a.Cfg.Trace.Enabled || a.Cfg.Trace.Keep != keep {
		t.Fatalf("an absent field cleared the setting: %+v", a.Cfg.Trace)
	}
	// A negative keep count is refused and changes nothing.
	badKeep := -1
	if err := s.applySettings(agentSettings{TraceKeep: &badKeep}); err == nil {
		t.Fatal("negative keep accepted")
	}
	if a.Cfg.Trace.Keep != keep {
		t.Fatalf("refused keep overwrote: %+v", a.Cfg.Trace)
	}
	// Zero clears the retention limit again.
	zeroKeep := 0
	if err := s.applySettings(agentSettings{TraceKeep: &zeroKeep}); err != nil {
		t.Fatal(err)
	}
	if a.Cfg.Trace.Keep != 0 || s.settingsSnapshot()["trace_keep"] != 0 {
		t.Fatalf("zero keep: %+v snapshot %v", a.Cfg.Trace, s.settingsSnapshot()["trace_keep"])
	}
	// A bad expression is refused and changes nothing.
	bad := "([unclosed"
	if err := s.applySettings(agentSettings{TraceMatch: &bad}); err == nil {
		t.Fatal("bad expression accepted")
	}
	if a.Cfg.Trace.Match != match {
		t.Fatalf("refused expression overwrote: %+v", a.Cfg.Trace)
	}
	// The default directory is reported when none is saved.
	off, empty := false, ""
	if err := s.applySettings(agentSettings{TraceEnabled: &off, TraceDir: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := s.settingsSnapshot()["trace_dir"]; got != traceDirFor(traceConfig{}) {
		t.Fatalf("default dir %v", got)
	}
}

// The hook has to fire on the real chat path, not only when called directly: a
// record that misses the body is worth nothing.
func TestRespondMainWritesTheTrace(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ran project_update\"}]}]}}\n\n")
	}))
	defer srv.Close()
	a := &Agent{
		Cfg:    Config{WorkspaceID: ws.ID, ThreadID: th.ID, Trace: traceConfig{Enabled: true, Dir: filepath.Join(t.TempDir(), "trace")}},
		Client: &Client{BaseURL: srv.URL + "/v1", HTTP: srv.Client()},
	}
	user, _ := json.Marshal(map[string]any{"role": "user", "content": "go"})
	if _, err := a.respondMain(context.Background(), []json.RawMessage{user}, nil); err != nil {
		t.Fatal(err)
	}
	records := readTraceFile(t, a)
	if len(records) != 1 {
		t.Fatalf("records %d", len(records))
	}
	if string(records[0].Request) != got || !strings.Contains(got, `"model"`) {
		t.Fatalf("record is not the sent body:\n%s\n---\nsent:\n%s", records[0].Request, got)
	}
	if !strings.Contains(records[0].Answer, "ran project_update") {
		t.Fatalf("answer %q", records[0].Answer)
	}
}
