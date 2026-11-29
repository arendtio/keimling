package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rawItem(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func TestPeerReplyHintStopsAtNewUnrelatedTurn(t *testing.T) {
	peer := rawItem(map[string]any{"role": "user", "content": "[From thread_id=thread-1 via message_agent] Start the watch; report only errors."})
	watch := rawItem(map[string]any{"role": "user", "content": "[Watch]\nA new message arrived."})
	answer := rawItem(map[string]any{"type": "message", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": "Watch started."}}})
	listCall := rawItem(map[string]any{"type": "function_call", "name": "list_agents", "call_id": "list", "arguments": `{}`})
	listOut := rawItem(map[string]any{"type": "function_call_output", "call_id": "list", "output": `instance_id=agent-1 name="Helper"`})
	ask := rawItem(map[string]any{"role": "user", "content": "[From thread_id=thread-1 via message_agent] Ask Helper for a joke and tell it to me."})
	for name, items := range map[string][]json.RawMessage{
		"watch after peer":          {peer, watch},
		"finished peer turn":        {peer, answer},
		"watch after finished turn": {peer, answer, watch},
		"watch after list":          {peer, listCall, listOut, watch},
		"list during watch":         {ask, watch, listCall, listOut},
	} {
		t.Run(name, func(t *testing.T) {
			if hint := peerReplyHint(items, "self"); hint != "" {
				t.Fatalf("stale peer hint after unrelated turn: %q", hint)
			}
		})
	}

	sent := rawItem(map[string]any{"type": "function_call", "name": "message_agent", "call_id": "send", "arguments": `{"instance_id":"agent-1","text":"hello"}`})
	sentOut := rawItem(map[string]any{"type": "function_call_output", "call_id": "send", "output": "sent"})
	newPeer := rawItem(map[string]any{"role": "user", "content": "[From Helper instance_id=agent-1 via message_agent] A new request."})
	if hint := peerReplyHint([]json.RawMessage{peer, sent, sentOut, answer, newPeer}, "self"); !strings.Contains(hint, "instance_id: agent-1") || strings.Contains(hint, "answer you asked for") {
		t.Fatalf("new peer inherited a completed turn: %q", hint)
	}
	commentary := rawItem(map[string]any{"type": "message", "role": "assistant", "phase": "commentary", "content": []map[string]string{{"type": "output_text", "text": "Looking up Helper."}}})
	if hint := peerReplyHint([]json.RawMessage{peer, commentary}, "self"); !strings.Contains(hint, "instance_id: thread-1") {
		t.Fatalf("commentary lost the direct peer request: %q", hint)
	}
	if hint := peerReplyHint([]json.RawMessage{ask, commentary, listCall, listOut}, "self"); !strings.Contains(hint, "instance_id: agent-1") {
		t.Fatalf("commentary lost the active peer request: %q", hint)
	}
}

func TestResumedAgentWatchDoesNotRevivePeerReply(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Waker", "Wake.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor("").setRecipeTools(recipe.ID, []string{"exec"}); err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Waker")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	j, err := OpenJournal(path, false)
	if err != nil {
		t.Fatal(err)
	}
	peer := rawItem(map[string]any{"role": "user", "content": "[From thread_id=thread-1 via message_agent] Start the watch."})
	if err := j.AppendItem(peer); err != nil {
		t.Fatal(err)
	}
	if err := j.AppendCheckpoint(j.History, "semantic"); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = OpenJournal(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, SessionPath: path}, Journal: j, History: j.History}
	if got := a.createWatch(`{"when":"every 1s","message":"new event","steps":[{"name":"exec","arguments":"{\"command\":\"printf event\",\"interactive\":false,\"raw_output\":true,\"output_focus\":\"\",\"timeout_seconds\":5}"}]}`); !strings.Contains(got, "interval") {
		t.Fatal(got)
	}
	a.runDueIntervalWatches(context.Background(), time.Now().Add(2*time.Second))
	queued, err := dequeueAgentMessages(inst.ID)
	if err != nil || len(queued) != 1 {
		t.Fatalf("watch wake: %+v %v", queued, err)
	}
	if err := a.add(map[string]any{"role": "user", "content": formatWatchWake(queued[0].Text)}); err != nil {
		t.Fatal(err)
	}
	if len(a.History) != 2 || string(a.History[0]) != string(peer) {
		t.Fatalf("resumed history: %s", a.History)
	}
	wire := string(joinRaw(a.wireModelInput()))
	if !strings.Contains(wire, "[Watch]") || !strings.Contains(wire, "new event") {
		t.Fatalf("watch missing from model input: %s", wire)
	}
	if strings.Contains(wire, "Call message_agent. instance_id: thread-1") {
		t.Fatalf("stale peer instruction in model input: %s", wire)
	}
}

func TestPeerReplyHintNamesTheRecipient(t *testing.T) {
	const (
		thread = "20261031-225911-490222439"
		inst   = "agent-20261101-005219-472607549"
		ent    = "agent-20261101-005219-472142000"
		joke   = "Why don't scientists trust atoms? Because they make up everything!"
	)
	ask := rawItem(map[string]any{"role": "user", "content": "[From thread_id=" + thread + " via message_agent] Ask the Entertainer for a joke and tell it to me."})
	jokeReq := rawItem(map[string]any{"role": "user", "content": "[From Instructor 15 instance_id=" + inst + " via message_agent] Tell me a joke."})
	listCall := rawItem(map[string]any{"type": "function_call", "name": "list_agents", "call_id": "call_list", "arguments": `{"unused":""}`})
	listOut := rawItem(map[string]any{"type": "function_call_output", "call_id": "call_list", "output": "You are Instructor. Your instance id is " + inst + ".\n- instance_id=" + ent + " name=\"Entertainer\" peer_allowed=true shared_workspace=true\n"})
	askCall := rawItem(map[string]any{"type": "function_call", "name": "message_agent", "call_id": "call_ask", "arguments": `{"instance_id":"` + ent + `","text":"Tell me a joke."}`})
	askOut := rawItem(map[string]any{"type": "function_call_output", "call_id": "call_ask", "output": "Sent to Entertainer: Tell me a joke."})
	jokeIn := rawItem(map[string]any{"role": "user", "content": "[From Entertainer 15 instance_id=" + ent + " via message_agent] " + joke})
	backCall := rawItem(map[string]any{"type": "function_call", "name": "message_agent", "call_id": "call_back", "arguments": `{"instance_id":"` + thread + `","text":"` + joke + `"}`})
	backOut := rawItem(map[string]any{"type": "function_call_output", "call_id": "call_back", "output": "Sent to thread: " + joke})
	did := rawItem(map[string]any{"role": "user", "content": "[From thread_id=" + thread + " via message_agent] Did you tell me the joke?"})

	if hint := peerReplyHint([]json.RawMessage{ask}, inst); hint != "" {
		t.Fatalf("first ask should list agents before a reply hint, got %q", hint)
	}
	answer := peerReplyHint([]json.RawMessage{jokeReq}, ent)
	if !strings.Contains(answer, "instance_id: "+inst) || !strings.Contains(answer, "your answer to the message above") {
		t.Fatalf("direct request hint: %q", answer)
	}
	asked := peerReplyHint([]json.RawMessage{ask, listCall, listOut}, inst)
	if !strings.Contains(asked, "instance_id: "+ent) || !strings.Contains(asked, "text is: Tell me a joke.") {
		t.Fatalf("pass-on hint: %q", asked)
	}
	relay := peerReplyHint([]json.RawMessage{ask, listCall, listOut, askCall, askOut, jokeIn}, inst)
	if !strings.Contains(relay, "instance_id: "+thread) || !strings.Contains(relay, "text: "+joke) {
		t.Fatalf("relay hint: %q", relay)
	}
	follow := peerReplyHint([]json.RawMessage{ask, listCall, listOut, askCall, askOut, jokeIn, backCall, backOut, did}, inst)
	if !strings.Contains(follow, "instance_id: "+thread) || !strings.Contains(follow, "your answer to the message above") {
		t.Fatalf("follow-up hint: %q", follow)
	}
}
