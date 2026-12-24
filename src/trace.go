package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Model-request tracing records the exact JSON body handed to the transport, so
// a wrong request can be read after the fact instead of guessed at. It is one
// global setting: a wrong tool call is diagnosed by comparing chats, and the
// dump must exist no matter which workspace the chat lives in.
//
// The match expression is a Go (RE2) regexp tested against the text the model
// produced in that answer: visible text, reasoning text, and every tool call as
// its name followed by its raw JSON arguments, joined by newlines. It is an
// unanchored substring match, case-sensitive unless the expression says (?i),
// and '.' does not cross a newline unless (?s) is set. Empty records every
// request; with a match only matching answers are recorded, and a request that
// failed without an answer is not recorded at all.
type traceConfig struct {
	Enabled bool   `json:"enabled,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Match   string `json:"match,omitempty"`
}

// traceBodyLimit bounds one record. A request carries attachments and file
// contents; a truncated record still shows prompt and tool list, and the flag
// says the tail is gone.
const traceBodyLimit = 8 << 20

// traceMu serializes appends: a shell agent and a forked run can write the same
// chat file.
var traceMu sync.Mutex

func traceDirFor(cfg traceConfig) string {
	if d := strings.TrimSpace(cfg.Dir); d != "" {
		return d
	}
	return filepath.Join(dataHome(), "keimling", "trace")
}

// traceKey names one chat or one agent instance. It is stable across restarts,
// so the first request after a restart lands in the same file as later ones and
// the two can be compared.
func traceKey(workspaceID, threadID, agentInstanceID string) string {
	if id := strings.TrimSpace(agentInstanceID); id != "" {
		return traceSafe("agent-" + id)
	}
	ws, th := strings.TrimSpace(workspaceID), strings.TrimSpace(threadID)
	if th == "" {
		return ""
	}
	return traceSafe(ws + "__" + th)
}

func tracePath(cfg traceConfig, key string) string {
	if key == "" {
		return ""
	}
	return filepath.Join(traceDirFor(cfg), key+".jsonl")
}

func traceSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// traceSettings is the live setting, not the copy this agent started with: a
// trace switch flipped in Settings or by the tracing tool reaches every
// workspace, agent instance, and forked run on their next request.
func (a *Agent) traceSettings() traceConfig {
	if a == nil {
		return traceConfig{}
	}
	if path := strings.TrimSpace(a.Cfg.ConfigPath); path != "" {
		if fc, err := readConfiguration(path); err == nil {
			return fc.Trace
		}
	}
	return a.Cfg.Trace
}

// traceResponse records one model call. body is what Respond marshaled for this
// call, which is byte for byte what the transport received. Nothing is written
// while tracing is off, and with a match expression only a matching answer is
// written.
func (a *Agent) traceResponse(body []byte, resp Response, callErr error) {
	if a == nil || len(body) == 0 {
		return
	}
	cfg := a.traceSettings()
	if !cfg.Enabled {
		return
	}
	answer := traceAnswerText(resp)
	if m := strings.TrimSpace(cfg.Match); m != "" {
		re, err := regexp.Compile(m)
		if err != nil || !re.MatchString(answer) {
			return
		}
	}
	path := tracePath(cfg, traceKey(a.Cfg.WorkspaceID, a.Cfg.ThreadID, a.Cfg.AgentInstanceID))
	if path == "" {
		return
	}
	rec := traceRecord{
		Time:    time.Now().UTC().Format(time.RFC3339Nano),
		Thread:  strings.TrimSpace(a.Cfg.ThreadID),
		Agent:   strings.TrimSpace(a.Cfg.AgentInstanceID),
		Match:   strings.TrimSpace(cfg.Match),
		Bytes:   len(body),
		Answer:  answer,
		Request: json.RawMessage(body),
	}
	if callErr != nil {
		rec.Error = callErr.Error()
	}
	if len(body) > traceBodyLimit {
		rec.Bytes = traceBodyLimit
		rec.Truncated = true
		rec.Request = json.RawMessage(body[:traceBodyLimit])
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	traceMu.Lock()
	defer traceMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// traceRecord is one recorded request.
type traceRecord struct {
	Time      string          `json:"time"`
	Thread    string          `json:"thread,omitempty"`
	Agent     string          `json:"agent,omitempty"`
	Match     string          `json:"match,omitempty"`
	Error     string          `json:"error,omitempty"`
	Bytes     int             `json:"bytes"`
	Truncated bool            `json:"truncated,omitempty"`
	Answer    string          `json:"answer,omitempty"`
	Request   json.RawMessage `json:"request,omitempty"`
}

// traceAnswerText is the text the model produced, which is what a match
// expression is tested against.
func traceAnswerText(resp Response) string {
	var parts []string
	for _, raw := range resp.Output {
		var item struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Text string `json:"text"`
			} `json:"content"`
			Summary []struct {
				Text string `json:"text"`
			} `json:"summary"`
		}
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		for _, part := range item.Content {
			if s := strings.TrimSpace(part.Text); s != "" {
				parts = append(parts, s)
			}
		}
		for _, part := range item.Summary {
			if s := strings.TrimSpace(part.Text); s != "" {
				parts = append(parts, s)
			}
		}
		if item.Type == "function_call" {
			args := strings.TrimSpace(item.Arguments)
			if args == "" {
				parts = append(parts, item.Name+"()")
			} else {
				parts = append(parts, item.Name+"("+args+")")
			}
		}
	}
	return strings.Join(parts, "\n")
}

func traceToolDefs() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return []map[string]any{
		toolDef("tracing", "Read or change the global model-request trace. One setting for every workspace and chat, off by default. state=on records the exact JSON body sent to the model, state=off stops it, state=status only reports. dir sets where the dumps live; dir_reset restores the default ~/.local/share/keimling/trace. match sets a Go (RE2) regular expression tested against the text the model produced in the answer: the visible answer text, the reasoning text, and every tool call as its name followed by its raw JSON arguments, joined by newlines. It is an unanchored substring match, case-sensitive unless the expression says (?i), and '.' does not cross a newline unless (?s) is set. match_reset clears the filter, which then records every request. With a filter, a request is recorded only when its own answer matches; a request that failed without an answer is not recorded.", map[string]any{
			"state":       str("status, on, or off"),
			"dir":         str("Directory for the dumps; empty keeps the current one"),
			"match":       str("Regexp a recorded answer must match; empty keeps the current filter"),
			"dir_reset":   map[string]any{"type": "boolean", "description": "Set true to restore the default directory"},
			"match_reset": map[string]any{"type": "boolean", "description": "Set true to clear the filter and record every request"},
		}, "state", "dir", "match", "dir_reset", "match_reset"),
		toolDef("trace_log", "Read the recorded model requests of one chat, as written by the global tracing setting. chat is chat:workspace/thread, agent:<instance-id>, or empty for this chat. entry=0 lists the newest requests first; entry=n (1 is the newest) returns that request in full, including the exact body the provider received. limit caps the list, default 5. A long record is truncated in the reply; the reply names the file, which data_processing or read_file can scan in full. An agent instance writes agent-<instance>.jsonl into the same directory; the tracing tool lists the newest files there.", map[string]any{
			"chat":  str("chat:workspace/thread, agent:<instance-id>, or empty for this chat"),
			"entry": map[string]any{"type": "integer", "description": "0 lists entries; n returns entry n, where 1 is the newest"},
			"limit": map[string]any{"type": "integer", "description": "How many entries to list, default 5"},
		}, "chat", "entry", "limit"),
	}
}

func (a *Agent) tracingTool(argsJSON string) string {
	var x struct {
		State      string `json:"state"`
		Dir        string `json:"dir"`
		Match      string `json:"match"`
		DirReset   bool   `json:"dir_reset"`
		MatchReset bool   `json:"match_reset"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "tracing error: " + err.Error()
	}
	if a == nil {
		return "tracing error: no agent"
	}
	state := strings.ToLower(strings.TrimSpace(x.State))
	if state == "" {
		state = "status"
	}
	if state != "status" && state != "on" && state != "off" {
		return "tracing error: state must be status, on, or off"
	}
	cfg := a.traceSettings()
	changed := false
	switch state {
	case "on":
		cfg.Enabled, changed = true, true
	case "off":
		cfg.Enabled, changed = false, true
	}
	if d := strings.TrimSpace(x.Dir); d != "" {
		cfg.Dir, changed = d, true
	}
	if x.DirReset {
		cfg.Dir, changed = "", true
	}
	if x.MatchReset {
		cfg.Match, changed = "", true
	}
	if m := strings.TrimSpace(x.Match); m != "" {
		if _, err := regexp.Compile(m); err != nil {
			return "tracing error: match: " + err.Error()
		}
		cfg.Match, changed = m, true
	}
	if changed {
		a.Cfg.Trace = cfg
		if err := updateConfiguration(a.Cfg.ConfigPath, func(fc *fileConfig) { fc.Trace = cfg }); err != nil {
			return "tracing error: persist: " + err.Error()
		}
	}
	dir := traceDirFor(cfg)
	line := fmt.Sprintf("tracing %s\ndir: %s\nmatch: %s", onOff(cfg.Enabled), dir, emptyAs(traceMatchText(cfg), "(none, every request is recorded)"))
	if own := tracePath(cfg, traceKey(a.Cfg.WorkspaceID, a.Cfg.ThreadID, a.Cfg.AgentInstanceID)); own != "" {
		line += "\nthis chat: " + own
	}
	entries, _ := os.ReadDir(dir)
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	line += fmt.Sprintf("\nfiles: %d", len(files))
	if len(files) > 0 {
		if len(files) > 5 {
			files = files[len(files)-5:]
		}
		line += "\nnewest: " + strings.Join(files, ", ")
	}
	return line
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func traceMatchText(cfg traceConfig) string {
	return strings.TrimSpace(cfg.Match)
}

func emptyAs(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// tracePathForChat resolves the dump file of a chat reference, or of this chat.
func (a *Agent) tracePathForChat(chat string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("no agent")
	}
	chat = strings.TrimSpace(chat)
	cfg := a.traceSettings()
	if chat == "" {
		if p := tracePath(cfg, traceKey(a.Cfg.WorkspaceID, a.Cfg.ThreadID, a.Cfg.AgentInstanceID)); p != "" {
			return p, nil
		}
		return "", fmt.Errorf("this chat has no trace file name; pass chat:workspace/thread or agent:<instance-id>")
	}
	if strings.HasPrefix(strings.TrimSpace(chat), "agent:") {
		id, ok := agentRefID(chat)
		if !ok {
			return "", fmt.Errorf("agent reference needs an instance id, like agent:<id>")
		}
		if _, err := readAgentInstanceMeta(id); err != nil {
			return "", err
		}
		return tracePath(cfg, traceKey("", "", id)), nil
	}
	if !chatRef(chat) {
		return "", fmt.Errorf("%q is not a chat reference; use chat:workspace/thread or agent:<instance-id>", chat)
	}
	ws, thread, err := traceChatParts(chat)
	if err != nil {
		return "", err
	}
	return tracePath(cfg, traceKey(ws, thread, "")), nil
}

// traceChatParts splits chat:workspace/thread into ids.
func traceChatParts(ref string) (string, string, error) {
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "chat:"))
	wsName, threadName, ok := strings.Cut(body, "/")
	wsName, threadName = strings.TrimSpace(wsName), strings.TrimSpace(threadName)
	if !ok || wsName == "" || threadName == "" {
		return "", "", fmt.Errorf("chat reference needs a workspace and a thread, like chat:keimling/Review")
	}
	ws, err := matchWorkspace(wsName)
	if err != nil {
		return "", "", err
	}
	th, err := matchThread(ws, threadName)
	if err != nil {
		return "", "", err
	}
	return ws.ID, th.ID, nil
}

func (a *Agent) traceLogTool(argsJSON string) string {
	var x struct {
		Chat  string `json:"chat"`
		Entry int    `json:"entry"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(argsJSON, &x); err != nil {
		return "trace_log error: " + err.Error()
	}
	path, err := a.tracePathForChat(x.Chat)
	if err != nil {
		return "trace_log error: " + err.Error()
	}
	records, err := readTraceRecords(path)
	if err != nil {
		return "trace_log error: " + err.Error()
	}
	if len(records) == 0 {
		return "trace_log: no recorded requests in " + path
	}
	if x.Entry > 0 {
		if x.Entry > len(records) {
			return fmt.Sprintf("trace_log error: only %d entries in %s", len(records), path)
		}
		return "path: " + path + "\n" + renderTraceRecord(records[len(records)-x.Entry])
	}
	limit := x.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}
	var b strings.Builder
	fmt.Fprintf(&b, "path: %s\nentries: %d (newest first)\n", path, len(records))
	for i := 0; i < limit && i < len(records); i++ {
		rec := records[len(records)-1-i]
		fmt.Fprintf(&b, "\n%d. %s bytes=%d thread=%s", i+1, rec.Time, rec.Bytes, rec.Thread)
		if rec.Agent != "" {
			b.WriteString(" agent=" + rec.Agent)
		}
		if rec.Truncated {
			b.WriteString(" truncated")
		}
		if rec.Error != "" {
			b.WriteString("\n   error: " + truncate(rec.Error, 300))
		}
		if ans := strings.TrimSpace(rec.Answer); ans != "" {
			b.WriteString("\n   answer: " + truncate(ans, 300))
		}
	}
	b.WriteString("\n\nCall trace_log with entry=1 for the newest request in full.")
	return b.String()
}

func readTraceRecords(path string) ([]traceRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []traceRecord
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec traceRecord
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func renderTraceRecord(rec traceRecord) string {
	var b strings.Builder
	fmt.Fprintf(&b, "time: %s\nbytes: %d\nmatch: %s\n", rec.Time, rec.Bytes, emptyAs(rec.Match, "(none)"))
	if rec.Error != "" {
		b.WriteString("error: " + rec.Error + "\n")
	}
	if rec.Truncated {
		b.WriteString("truncated: yes, the tail of the stored body is not in this file\n")
	}
	if ans := strings.TrimSpace(rec.Answer); ans != "" {
		b.WriteString("\nanswer:\n" + truncate(ans, 4000) + "\n")
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, rec.Request, "", "  "); err == nil {
		b.WriteString("\nrequest (as sent):\n" + pretty.String())
	} else {
		b.WriteString("\nrequest (as sent):\n" + string(rec.Request))
	}
	return b.String()
}
