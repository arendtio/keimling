package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A watch wake starts a fresh run agent. Its MCP tools must be preloaded from
// the chat history into that run agent, or the request lacks the tools the
// thread already used.
func TestRunStartPreloadsMCPToolsIntoRunAgent(t *testing.T) {
	// A fresh run builds the full instruction set and reaches the model over
	// HTTP. This ceiling only bounds a hang: it is generous for slow I/O and
	// parallel go test load, not a timing assumption.
	const runRequestWait = 90 * time.Second
	cases := []struct {
		name  string
		start func(*appServer, string, string) error
	}{
		{
			name: "wake",
			start: func(srv *appServer, ws, th string) error {
				if !srv.startAgentRunWake("check status", ws, th, AgentQueueItem{}) {
					return fmt.Errorf("start refused")
				}
				return nil
			},
		},
		{
			name: "forked",
			start: func(srv *appServer, ws, th string) error {
				return srv.startForkedRunWake(th, "check status", ws, AgentQueueItem{})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempAgentHomes(t)
			ws, err := ensureWorkspaceForRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			th, session, err := createThread(ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := appendSessionItem(session, map[string]any{
				"type": "function_call", "name": "mcp__Operations__project_update_status",
				"arguments": "{}", "call_id": "c1",
			}); err != nil {
				t.Fatal(err)
			}
			toolsCh := make(chan []string, 1)
			finishedCh := make(chan string, 1)
			httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
				}
				_ = json.NewDecoder(r.Body).Decode(&payload)
				names := make([]string, 0, len(payload.Tools))
				for _, tool := range payload.Tools {
					names = append(names, tool.Name)
				}
				if len(names) > 0 {
					select {
					case toolsCh <- names:
					default:
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n"))
			}))
			defer httpSrv.Close()

			a := &Agent{
				Cfg:    Config{WorkspaceID: ws.ID, ThreadID: th.ID, Model: "m", MaxSteps: 4},
				Client: NewClient("k"),
				MCP:    testMCPServer("Operations", "Ops.", mcpToolsNamed("project_update_status")),
			}
			a.Client.BaseURL = httpSrv.URL + "/v1"
			srv := newAppServer(appServerOpts{AccessSecret: "s", Agent: a})
			srv.testRunFinished = func(string) { finishedCh <- th.ID }
			if err := tc.start(srv, ws.ID, th.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case names := <-toolsCh:
				found := false
				for _, name := range names {
					if name == "mcp__Operations__project_update_status" {
						found = true
					}
				}
				if !found {
					t.Fatalf("run request lacked preloaded MCP tool: %s", strings.Join(names, ", "))
				}
			case <-time.After(runRequestWait):
				t.Fatal("run did not send a model request")
			}
			srv.mu.Lock()
			if run := srv.runs[th.ID]; run != nil {
				run.Cancel()
			}
			srv.mu.Unlock()
			// Wait for the run goroutine to finish before the server closes and
			// the subtest restores its temp homes. Otherwise the goroutine can
			// still write into the data home after the test (and even during a
			// later test's TempDir cleanup), which failed the test with
			// "TempDir RemoveAll cleanup: directory not empty".
			select {
			case <-finishedCh:
			case <-time.After(runRequestWait):
				t.Fatal("cancelled run did not finish")
			}
		})
	}
}
