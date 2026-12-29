package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AgentQueueItem is one durable inbound wake for an agent instance.
type AgentQueueItem struct {
	Text      string    `json:"text"`
	From      string    `json:"from,omitempty"` // agent instance id, thread id, or label
	FromName  string    `json:"from_name,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Kind      string    `json:"kind,omitempty"` // message | alarm | peer | thread
	At        time.Time `json:"at"`
	// WatchID ties a wake to the thread watch that produced it, so the watch is
	// dropped only after its run succeeded.
	WatchID string `json:"watch_id,omitempty"`
	// Attempts counts failed runs that put this wake back in the queue.
	Attempts int `json:"attempts,omitempty"`
}

func agentInstanceQueuePath(id string) string {
	return filepath.Join(agentInstanceDir(id), "queue.jsonl")
}

var agentQueueMu sync.Mutex

func enqueueAgentMessage(instanceID, text, from, kind string) error {
	return enqueueAgentQueueItem(instanceID, AgentQueueItem{Text: text, From: from, Kind: kind})
}

func enqueueAgentQueueItem(instanceID string, item AgentQueueItem) error {
	instanceID = strings.TrimSpace(instanceID)
	item.Text = strings.TrimSpace(item.Text)
	if instanceID == "" || item.Text == "" {
		return fmt.Errorf("instance id and text required")
	}
	if _, err := readAgentInstanceMeta(instanceID); err != nil {
		return err
	}
	item.From = strings.TrimSpace(item.From)
	item.FromName = strings.TrimSpace(item.FromName)
	item.Workspace = strings.TrimSpace(item.Workspace)
	item.Kind = strings.TrimSpace(item.Kind)
	if item.Kind == "" {
		item.Kind = "message"
	}
	if item.At.IsZero() {
		item.At = time.Now().UTC()
	}
	b, err := json.Marshal(item)
	if err != nil {
		return err
	}
	agentQueueMu.Lock()
	defer agentQueueMu.Unlock()
	if err := os.MkdirAll(agentInstanceDir(instanceID), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(agentInstanceQueuePath(instanceID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

func dequeueAgentMessages(instanceID string) ([]AgentQueueItem, error) {
	agentQueueMu.Lock()
	defer agentQueueMu.Unlock()
	path := agentInstanceQueuePath(instanceID)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	items, scanErr := scanAgentQueueItems(f)
	_ = f.Close()
	_ = os.Remove(path)
	return items, scanErr
}

func scanAgentQueueItems(r io.Reader) ([]AgentQueueItem, error) {
	var items []AgentQueueItem
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var it AgentQueueItem
		if json.Unmarshal([]byte(line), &it) != nil || strings.TrimSpace(it.Text) == "" {
			continue
		}
		items = append(items, it)
	}
	return items, sc.Err()
}

func threadQueuePath(workspaceID, threadID string) string {
	return filepath.Join(threadDir(workspaceID, threadID), "queue.jsonl")
}

var threadQueueMu sync.Mutex

// queuePath is where this watch place keeps its wake queue.
func (p watchPlace) queuePath() string {
	if p.instance != "" {
		return agentInstanceQueuePath(p.instance)
	}
	if p.ws != "" && p.thread != "" {
		return threadQueuePath(p.ws, p.thread)
	}
	return ""
}

// takeWatchWakes removes the queued wakes of one watch. A cancelled watch must
// not wake anything else, and list_watches cannot show a wake that is only
// queued.
func (p watchPlace) takeWatchWakes(watchID string) []AgentQueueItem {
	if watchID == "" {
		return nil
	}
	return p.takeQueueItems(func(it AgentQueueItem) bool { return it.WatchID == watchID })
}

// takeQueueItems removes queued wakes matching match, so a newer wake can join
// them or a cancelled watch can drop them.
func (p watchPlace) takeQueueItems(match func(AgentQueueItem) bool) []AgentQueueItem {
	path := p.queuePath()
	if path == "" || match == nil {
		return nil
	}
	if p.instance != "" {
		agentQueueMu.Lock()
		defer agentQueueMu.Unlock()
	} else {
		threadQueueMu.Lock()
		defer threadQueueMu.Unlock()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var taken []AgentQueueItem
	var keep strings.Builder
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var it AgentQueueItem
		if json.Unmarshal([]byte(line), &it) != nil {
			continue
		}
		if match(it) {
			taken = append(taken, it)
			continue
		}
		keep.WriteString(line)
		keep.WriteByte('\n')
	}
	if len(taken) == 0 {
		return nil
	}
	if keep.Len() == 0 {
		_ = os.Remove(path)
		return taken
	}
	_ = os.WriteFile(path, []byte(keep.String()), 0o600)
	return taken
}

func enqueueThreadMessage(workspaceID, threadID, text, from, kind string) error {
	return enqueueThreadItem(workspaceID, threadID, AgentQueueItem{Text: text, From: from, Kind: kind})
}

// enqueueThreadWake queues one watch wake for a thread. watchID lets the run
// report back which watch it handled, and attempts bounds the retries.
func enqueueThreadWake(workspaceID, threadID, text, watchID string, attempts int) error {
	return enqueueThreadItem(workspaceID, threadID, AgentQueueItem{
		Text:     text,
		From:     "watch",
		Kind:     "watch",
		WatchID:  strings.TrimSpace(watchID),
		Attempts: attempts,
	})
}

func enqueueThreadItem(workspaceID, threadID string, item AgentQueueItem) error {
	workspaceID = strings.TrimSpace(workspaceID)
	threadID = strings.TrimSpace(threadID)
	item.Text = strings.TrimSpace(item.Text)
	if workspaceID == "" || threadID == "" || item.Text == "" {
		return fmt.Errorf("workspace, thread, and text required")
	}
	if st, err := os.Stat(threadDir(workspaceID, threadID)); err != nil || !st.IsDir() {
		return fmt.Errorf("unknown thread %q", threadID)
	}
	item.From = strings.TrimSpace(item.From)
	item.Kind = strings.TrimSpace(item.Kind)
	item.At = time.Now().UTC()
	if item.Kind == "" {
		item.Kind = "message"
	}
	b, err := json.Marshal(item)
	if err != nil {
		return err
	}
	threadQueueMu.Lock()
	defer threadQueueMu.Unlock()
	f, err := os.OpenFile(threadQueuePath(workspaceID, threadID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

func peekThreadMessages(workspaceID, threadID string) ([]AgentQueueItem, error) {
	threadQueueMu.Lock()
	defer threadQueueMu.Unlock()
	return readThreadQueueLocked(workspaceID, threadID)
}

// dequeueThreadMessages removes and returns every wake queued for a thread.
func dequeueThreadMessages(workspaceID, threadID string) ([]AgentQueueItem, error) {
	threadQueueMu.Lock()
	defer threadQueueMu.Unlock()
	items, err := readThreadQueueLocked(workspaceID, threadID)
	if err != nil || len(items) == 0 {
		return items, err
	}
	_ = os.Remove(threadQueuePath(workspaceID, threadID))
	return items, nil
}

func dequeueThreadMessage(workspaceID, threadID string) (AgentQueueItem, bool, error) {
	threadQueueMu.Lock()
	defer threadQueueMu.Unlock()
	items, err := readThreadQueueLocked(workspaceID, threadID)
	if err != nil || len(items) == 0 {
		return AgentQueueItem{}, false, err
	}
	rest := items[1:]
	path := threadQueuePath(workspaceID, threadID)
	if len(rest) == 0 {
		_ = os.Remove(path)
		return items[0], true, nil
	}
	var b strings.Builder
	for _, it := range rest {
		line, err := json.Marshal(it)
		if err != nil {
			return AgentQueueItem{}, false, err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return AgentQueueItem{}, false, err
	}
	return items[0], true, nil
}

func readThreadQueueLocked(workspaceID, threadID string) ([]AgentQueueItem, error) {
	f, err := os.Open(threadQueuePath(workspaceID, threadID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	return scanAgentQueueItems(f)
}

func formatWatchWake(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "[Watch]"
	}
	if strings.HasPrefix(text, "[Watch]") {
		return text
	}
	return "[Watch]\n" + text
}

// watchDisplayText is the result a watch shows. The reminder under the blank
// line stays in the journal for the model and is not the visible line.
func watchDisplayText(text string) (string, bool) {
	raw := strings.TrimSpace(text)
	if !strings.HasPrefix(raw, "[Watch]") {
		return "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(raw, "[Watch]"))
	if result, reminder, ok := strings.Cut(rest, "\n\n"); ok {
		result = strings.TrimSpace(result)
		if result != "" {
			return result, true
		}
		return strings.TrimSpace(reminder), true
	}
	lines := strings.Split(rest, "\n")
	if len(lines) > 1 {
		return strings.TrimSpace(strings.Join(lines[1:], "\n")), true
	}
	return rest, true
}

func formatQueueWake(it AgentQueueItem) string {
	switch it.Kind {
	case "alarm", "watch":
		return formatWatchWake(it.Text)
	case "peer":
		label := agentInstanceDisplayName(it.From)
		if id := strings.TrimSpace(it.From); id != "" && label != id {
			label = label + " instance_id=" + id
		}
		return formatPeerUserText(label+" via message_agent", it.Text)
	case "thread":
		return formatPeerUserText("thread_id="+strings.TrimSpace(it.From)+" via message_agent", it.Text)
	default:
		if it.From != "" {
			return "[" + it.From + "] " + it.Text
		}
		return it.Text
	}
}
