package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func attachmentTestFiles() []chatFile {
	return []chatFile{
		{Name: "report.txt", Path: "/tmp/report.txt", Source: "path"},
		{Name: "shot.png", Path: "/tmp/shot.png", Source: "path"},
	}
}

func reloadUserMessages(t *testing.T, content string) []sessionMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"role": "user", "content": content})
	if err != nil {
		t.Fatal(err)
	}
	return sessionMessages([]json.RawMessage{raw}, 20)
}

// A user message with attachments must be echoed with the same visible text and
// Files as the reloaded session, never with the raw <keimling_files> block.
func TestWakeSessionMessageSplitsChatFiles(t *testing.T) {
	all := attachmentTestFiles()
	for _, n := range []int{1, 2} {
		files := all[:n]
		content := joinChatFiles("hello", files)
		wantNames := chatFileNames(files)
		wake := wakeSessionMessage(content)
		if wake.Role != "user" || wake.Text != "hello" || strings.Join(wake.Files, ",") != strings.Join(wantNames, ",") {
			t.Fatalf("%d files: wake %#v", n, wake)
		}
		if strings.Contains(wake.Text, "<keimling_files>") || strings.Contains(wake.Text, "report.txt") && wake.Text != "hello" {
			t.Fatalf("%d files: raw marker in wake text %q", n, wake.Text)
		}
		reloaded := reloadUserMessages(t, content)
		if len(reloaded) != 1 || reloaded[0].Role != "user" || reloaded[0].Text != "hello" || strings.Join(reloaded[0].Files, ",") != strings.Join(wantNames, ",") {
			t.Fatalf("%d files: reload %#v", n, reloaded)
		}
		if wake.Text != reloaded[0].Text || strings.Join(wake.Files, ",") != strings.Join(reloaded[0].Files, ",") {
			t.Fatalf("%d files: echo %#v differs from reload %#v", n, wake, reloaded[0])
		}
	}
}

// Attachments without typed text keep the same row on live echo and reload.
func TestWakeSessionMessageAttachmentOnly(t *testing.T) {
	files := attachmentTestFiles()[:1]
	content := joinChatFiles("", files)
	if !strings.HasPrefix(content, "\n\n<keimling_files>\n") {
		t.Fatalf("canonical content %q", content)
	}
	for _, variant := range []string{content, strings.TrimSpace(content)} {
		wake := wakeSessionMessage(variant)
		if wake.Role != "user" || wake.Text != "" || len(wake.Files) != 1 || wake.Files[0] != "report.txt" {
			t.Fatalf("variant %q: wake %#v", variant, wake)
		}
		reloaded := reloadUserMessages(t, variant)
		if len(reloaded) != 1 || reloaded[0].Role != "user" || reloaded[0].Text != "" || len(reloaded[0].Files) != 1 || reloaded[0].Files[0] != "report.txt" {
			t.Fatalf("variant %q: reload %#v", variant, reloaded)
		}
	}
}

// A peer wake that carries a chat-file block shows the text and files, and the
// reloaded transcript agrees with the live echo.
func TestWakeSessionMessagePeerWithAttachments(t *testing.T) {
	files := attachmentTestFiles()
	for _, body := range []string{joinChatFiles("hello", files), joinChatFiles("", files)} {
		content := formatPeerUserText("peer-1", body)
		wake := wakeSessionMessage(content)
		wantText := "hello"
		if strings.HasPrefix(body, "\n\n<keimling_files>") {
			wantText = ""
		}
		if wake.Role != "peer" || wake.Name != "From peer-1" || wake.Text != wantText || strings.Join(wake.Files, ",") != "report.txt,shot.png" {
			t.Fatalf("body %q: wake %#v", body, wake)
		}
		reloaded := reloadUserMessages(t, content)
		if len(reloaded) != 1 || reloaded[0].Role != "peer" || reloaded[0].Name != "From peer-1" || reloaded[0].Text != wantText || strings.Join(reloaded[0].Files, ",") != "report.txt,shot.png" {
			t.Fatalf("body %q: reload %#v", body, reloaded)
		}
		// The trimmed form (host/queue handlers TrimSpace text before formatting)
		// must split the same way.
		trimmedWake := wakeSessionMessage(formatPeerUserText("peer-1", strings.TrimSpace(body)))
		if trimmedWake.Role != "peer" || trimmedWake.Text != wantText || strings.Join(trimmedWake.Files, ",") != "report.txt,shot.png" {
			t.Fatalf("trimmed %q: wake %#v", body, trimmedWake)
		}
	}
}

// Counter-case: plain text and plain peer wakes keep their existing shape.
func TestWakeSessionMessagePlainUnchanged(t *testing.T) {
	plain := wakeSessionMessage("hello")
	if plain.Role != "user" || plain.Text != "hello" || len(plain.Files) != 0 {
		t.Fatalf("plain %#v", plain)
	}
	peer := wakeSessionMessage(formatPeerUserText("peer-1", "hello"))
	if peer.Role != "peer" || peer.Name != "From peer-1" || peer.Text != "hello" || len(peer.Files) != 0 {
		t.Fatalf("peer %#v", peer)
	}
}

func TestBroadcastWakeMessageCarriesAttachmentFiles(t *testing.T) {
	srv := newAppServer(appServerOpts{AccessSecret: "tok"})
	ch := srv.hub.Subscribe(nil, 8)
	defer srv.hub.Unsubscribe(ch)

	files := attachmentTestFiles()
	srv.broadcastWakeMessage(joinChatFiles("hello", files), "main")
	ev := <-ch
	payload, ok := ev.Data.(map[string]any)
	if ev.Type != "message" || !ok {
		t.Fatalf("event %#v", ev)
	}
	blob, _ := json.Marshal(payload)
	if strings.Contains(string(blob), "keimling_files") {
		t.Fatalf("echo carries raw marker: %s", blob)
	}
	if payload["role"] != "user" || payload["text"] != "hello" {
		t.Fatalf("payload %#v", payload)
	}
	names, _ := payload["files"].([]string)
	if strings.Join(names, ",") != "report.txt,shot.png" {
		t.Fatalf("files %#v", payload["files"])
	}

	// Counter-case: plain text carries no files key.
	srv.broadcastWakeMessage("hello", "main")
	ev = <-ch
	plain, _ := ev.Data.(map[string]any)
	if plain["role"] != "user" || plain["text"] != "hello" {
		t.Fatalf("plain payload %#v", plain)
	}
	if _, has := plain["files"]; has {
		t.Fatalf("plain echo carries files: %#v", plain)
	}

	// Attachment-only: empty text still carries the file names.
	srv.broadcastWakeMessage(joinChatFiles("", files[:1]), "main")
	ev = <-ch
	empty, _ := ev.Data.(map[string]any)
	if empty["text"] != "" {
		t.Fatalf("attachment-only text %#v", empty["text"])
	}
	if got, _ := empty["files"].([]string); len(got) != 1 || got[0] != "report.txt" {
		t.Fatalf("attachment-only files %#v", empty["files"])
	}
}

// Busy send: the steered text keeps a canonical chat-file block, and reloading
// the journal shows the typed text (without the internal steering label) plus
// the attachment names.
func TestSteeredAttachmentKeepsMarkerAndReloadsLikeLive(t *testing.T) {
	a := &Agent{Control: newTaskControl(func() {})}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()

	files := attachmentTestFiles()[:1]
	for _, typed := range []string{"hello", ""} {
		content := joinChatFiles(typed, files)
		queued, err := srv.acceptAgentText(content, "user", "message", "")
		if err != nil || !queued {
			t.Fatalf("steer %q: queued=%v err=%v", typed, queued, err)
		}
		ev := <-a.Control.events
		if ev.kind != "steer" || ev.text != content {
			t.Fatalf("steer event %q, want %q", ev.text, content)
		}
		steered := "[User steering during ongoing task] " + ev.text
		reloaded := reloadUserMessages(t, steered)
		if len(reloaded) != 1 || reloaded[0].Role != "user" || reloaded[0].Text != typed || len(reloaded[0].Files) != 1 || reloaded[0].Files[0] != "report.txt" {
			t.Fatalf("steer reload %q: %#v", typed, reloaded)
		}
		if strings.Contains(reloaded[0].Text, "steering") || strings.Contains(reloaded[0].Text, "keimling_files") {
			t.Fatalf("steer reload leaks internal text: %#v", reloaded[0])
		}
	}
	// Counter-case: a plain steered message also shows the typed text.
	queued, err := srv.acceptAgentText("please pivot", "user", "message", "")
	if err != nil || !queued {
		t.Fatalf("plain steer: queued=%v err=%v", queued, err)
	}
	ev := <-a.Control.events
	plain := reloadUserMessages(t, "[User steering during ongoing task] "+ev.text)
	if len(plain) != 1 || plain[0].Role != "user" || plain[0].Text != "please pivot" {
		t.Fatalf("plain steer reload %#v", plain)
	}
}

// Mention a peer with an attachment: the recorded peer item and the response
// carry the visible text plus the attachment names, and no marker text leaks.
func TestMentionWithAttachmentKeepsTextAndFiles(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Pair", "Talk.")
	if err != nil {
		t.Fatal(err)
	}
	ada, err := createAgentInstance(recipe, ws.ID, "Entertainer 4")
	if err != nil {
		t.Fatal(err)
	}
	th, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", WorkspaceID: ws.ID, ThreadID: th.ID, SessionPath: session},
		Journal: j,
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	upload, err := saveChatUpload(attachmentRoot(), "report.txt", strings.NewReader("hello file"))
	if err != nil {
		t.Fatal(err)
	}
	post := func(text string) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"text": text, "thread_id": th.ID, "attachments": []string{upload.ID}})
		req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("mention %q: %d %s", text, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	withText := post("@Entertainer 4 look at this")
	if withText["text"] != "look at this" {
		t.Fatalf("text %#v", withText["text"])
	}
	if names, _ := withText["files"].([]any); len(names) != 1 || names[0] != "report.txt" {
		t.Fatalf("files %#v", withText["files"])
	}
	wake, _ := withText["wake"].(string)
	if !strings.Contains(wake, "<keimling_files>") {
		t.Fatalf("wake lost the chat-file block: %q", wake)
	}
	if names, _ := withText["delivered"].([]any); len(names) != 1 || !strings.Contains(wake, "look at this") {
		t.Fatalf("delivered %#v wake %q", withText["delivered"], wake)
	}

	// Attachment-only mention: no typed text, still recorded with its file.
	onlyFile := post("@Entertainer 4")
	if onlyFile["text"] != "" {
		t.Fatalf("attachment-only text %#v", onlyFile["text"])
	}
	if names, _ := onlyFile["files"].([]any); len(names) != 1 || names[0] != "report.txt" {
		t.Fatalf("attachment-only files %#v", onlyFile["files"])
	}

	events, err := originalEvents(session)
	if err != nil || len(events) != 2 {
		t.Fatalf("thread records: %v %v", events, err)
	}
	for i, want := range []string{"look at this", ""} {
		var item struct {
			Type      string `json:"type"`
			Direction string `json:"direction"`
			Peer      string `json:"peer"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(events[i], &item); err != nil {
			t.Fatal(err)
		}
		if item.Type != "keimling_peer" || item.Direction != "sent" || item.Peer != "Entertainer 4" {
			t.Fatalf("event %d %#v", i, item)
		}
		body, files := splitChatFiles(item.Text)
		if strings.TrimSpace(body) != want || strings.Join(chatFileNames(files), ",") != "report.txt" {
			t.Fatalf("event %d text=%q files=%v", i, body, chatFileNames(files))
		}
	}
	// Neither mention waited in the agent's run queue: the client wakes it.
	if queued, err := dequeueAgentMessages(ada.ID); err != nil || len(queued) != 0 {
		t.Fatalf("record must not enqueue: %+v %v", queued, err)
	}
}

// Sending an attachment-only message through /api/message while the agent is
// busy steers the canonical text (not a trimmed marker block) and reload shows
// the same row as the live optimistic one.
func TestHandleMessageAttachmentOnlySteersCanonical(t *testing.T) {
	withTempAgentHomes(t)
	a := &Agent{
		Cfg:     Config{Model: "m", Mode: "ask", ThreadID: "main", HasModelProvider: true},
		Control: newTaskControl(func() {}),
	}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})
	srv.mu.Lock()
	srv.testSetRunLocked(nil)
	srv.mu.Unlock()

	for _, typed := range []string{"hello", ""} {
		upload, err := saveChatUpload(attachmentRoot(), "report.txt", strings.NewReader("hi"))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]any{"text": typed, "attachments": []string{upload.ID}})
		req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"queued":true`) {
			t.Fatalf("send %q: %d %s", typed, rec.Code, rec.Body.String())
		}
		ev := <-a.Control.events
		if ev.kind != "steer" {
			t.Fatalf("event %#v", ev)
		}
		wake := wakeSessionMessage(ev.text)
		if wake.Role != "user" || wake.Text != typed || len(wake.Files) != 1 || wake.Files[0] != "report.txt" {
			t.Fatalf("typed %q: wake from steer %#v (text %q)", typed, wake, ev.text)
		}
		reloaded := reloadUserMessages(t, "[User steering during ongoing task] "+ev.text)
		if len(reloaded) != 1 || reloaded[0].Role != "user" || reloaded[0].Text != typed || strings.Join(reloaded[0].Files, ",") != "report.txt" {
			t.Fatalf("typed %q: reload %#v", typed, reloaded)
		}
	}
}
