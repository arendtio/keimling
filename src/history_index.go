package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The session journal remains authoritative. This sidecar contains only a
// rebuildable navigation view. Events are numbered by their item records.
type HistorySection struct {
	ID         string `json:"id"`
	Parent     string `json:"parent,omitempty"`
	Level      string `json:"level"`
	Title      string `json:"title"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Status     string `json:"status"`
	Summary    string `json:"summary,omitempty"`
	Intro      string `json:"intro,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	// Memory: raw | keep | distill | summarize | collapse — how compaction treated this span.
	Memory string `json:"memory,omitempty"`
	// Hidden chapters are superseded (e.g. merged denser) and must not appear in the GUI.
	Hidden bool `json:"hidden,omitempty"`
}
type HistoryIndex struct {
	Version      int              `json:"version"`
	Sections     []HistorySection `json:"sections"`
	WorkingState string           `json:"working_state,omitempty"`
	// StoryBreaks are event indexes where a later user message opened a new storyline.
	StoryBreaks []int `json:"story_breaks,omitempty"`
	// Continued are user-message indexes that stay in the open storyline.
	Continued []int `json:"continued,omitempty"`
}

const historyIndexVersion = 2

func originalEvents(path string) ([]json.RawMessage, error) {
	rows, err := readJournalRows(path)
	if err != nil {
		return nil, err
	}
	events := []json.RawMessage{}
	for _, row := range rows {
		if row.Type == "item" && row.Branch == "" {
			events = append(events, row.Item)
		}
	}
	return events, nil
}
func eventLabel(raw json.RawMessage) string {
	var v struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Type      string          `json:"type"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	if v.Role == "user" {
		var s string
		if json.Unmarshal(v.Content, &s) == nil {
			return strings.TrimSpace(s)
		}
	}
	if v.Type == "function_call" && v.Name == "finish_task" {
		return "[task finished]"
	}
	return ""
}
func trimLabel(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 110 {
		s = s[:110] + "…"
	}
	return s
}
func internalUserLabel(label string) bool {
	label = strings.TrimSpace(label)
	if label == "" || label == "[task finished]" {
		return true
	}
	for _, prefix := range []string{
		"[AUTOPILOT",
		"[RECALL",
		"Continue the current plan",
		"<compacted_conversation_memory>",
		"[Watch]",
		"[User steering",
		"[From ",
	} {
		if strings.HasPrefix(label, prefix) {
			return true
		}
	}
	return false
}

func isHumanChapterTurn(label string) bool {
	return strings.TrimSpace(label) != "" && !internalUserLabel(label)
}

func strandClosed(events []json.RawMessage) bool {
	for _, raw := range events {
		var call struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		if json.Unmarshal(raw, &call) != nil || call.Type != "function_call" || call.Name != "finish_task" {
			continue
		}
		var args struct {
			Status string `json:"status"`
		}
		if json.Unmarshal([]byte(call.Arguments), &args) == nil && (args.Status == "done" || args.Status == "blocked") {
			return true
		}
	}
	return false
}

func storyBreakAt(previous HistoryIndex, index int) bool {
	for _, n := range previous.StoryBreaks {
		if n == index {
			return true
		}
	}
	return false
}

func buildHistoryIndex(events []json.RawMessage, previous HistoryIndex) HistoryIndex {
	idx := HistoryIndex{Version: historyIndexVersion, WorkingState: previous.WorkingState}
	if len(events) == 0 {
		return idx
	}
	taskStart := 0
	count := 0
	for i, e := range events {
		label := eventLabel(e)
		// A chapter stays open across follow-ups and watch reports. It splits when
		// the storyline was closed, or when this user message was judged a new one.
		if i > taskStart && isHumanChapterTurn(label) && (strandClosed(events[taskStart:i]) || storyBreakAt(previous, i)) {
			addTaskSections(&idx, events, taskStart, i, count)
			count++
			taskStart = i
		}
	}
	addTaskSections(&idx, events, taskStart, len(events), count)
	// Preserve title / summary / memory for segments with unchanged event boundaries.
	old := map[string]HistorySection{}
	for _, s := range previous.Sections {
		old[fmt.Sprintf("%s:%d:%d", s.Level, s.Start, s.End)] = s
	}
	for i := range idx.Sections {
		s := &idx.Sections[i]
		if prev, ok := old[fmt.Sprintf("%s:%d:%d", s.Level, s.Start, s.End)]; ok {
			if prev.Title != "" {
				s.Title = prev.Title
			}
			s.Summary = prev.Summary
			s.Intro = prev.Intro
			s.Conclusion = prev.Conclusion
			s.Hidden = prev.Hidden
			if prev.Memory != "" {
				s.Memory = prev.Memory
			}
		}
		if s.Level == "task" && s.Memory == "" {
			s.Memory = memoryRaw
		}
	}
	return idx
}
func addTaskSections(idx *HistoryIndex, events []json.RawMessage, start, end, id int) {
	if end <= start {
		return
	}
	taskID := fmt.Sprintf("task-%d", start+1)
	// Title is generated separately — never use the first user message as the heading.
	title := fmt.Sprintf("Chapter %d", id+1)
	status := "active"
	for _, raw := range events[start:end] {
		var call struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		if json.Unmarshal(raw, &call) == nil && call.Type == "function_call" && call.Name == "finish_task" {
			var args struct {
				Status string `json:"status"`
			}
			if json.Unmarshal([]byte(call.Arguments), &args) == nil {
				if args.Status == "blocked" {
					status = "blocked"
				} else if args.Status == "done" {
					status = "completed"
				}
			}
		}
	}
	idx.Sections = append(idx.Sections, HistorySection{
		ID: taskID, Level: "task", Title: title, Start: start + 1, End: end,
		Status: status, Memory: memoryRaw,
	})
	// Episodes and segments form a bounded hierarchical index, not a complete AST.
	episodeSize := 100
	segmentSize := 25
	for es := start; es < end; es += episodeSize {
		ee := es + episodeSize
		if ee > end {
			ee = end
		}
		epID := fmt.Sprintf("episode-%d", es+1)
		idx.Sections = append(idx.Sections, HistorySection{ID: epID, Parent: taskID, Level: "episode", Title: fmt.Sprintf("Events %d–%d", es+1, ee), Start: es + 1, End: ee, Status: status})
		for ss := es; ss < ee; ss += segmentSize {
			se := ss + segmentSize
			if se > ee {
				se = ee
			}
			idx.Sections = append(idx.Sections, HistorySection{ID: fmt.Sprintf("segment-%d", ss+1), Parent: epID, Level: "segment", Title: fmt.Sprintf("Events %d–%d", ss+1, se), Start: ss + 1, End: se, Status: status})
		}
	}
}
func indexPath(session string) string { return session + ".index.json" }
func loadHistoryIndex(session string) HistoryIndex {
	var idx HistoryIndex
	b, e := os.ReadFile(indexPath(session))
	if e == nil && json.Unmarshal(b, &idx) == nil && idx.Version == historyIndexVersion {
		return idx
	}
	return HistoryIndex{Version: historyIndexVersion}
}
func saveHistoryIndex(session string, idx HistoryIndex) error {
	b, e := json.MarshalIndent(idx, "", "  ")
	if e != nil {
		return e
	}
	p := indexPath(session)
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".index-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e != nil {
		f.Close()
		return e
	}
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), p); e != nil {
		return e
	}
	bumpSessionViewRevision()
	return nil
}
func (a *Agent) updateHistoryIndex(summary string) error {
	events, e := originalEvents(a.Cfg.SessionPath)
	if e != nil {
		return e
	}
	prev := loadHistoryIndex(a.Cfg.SessionPath)
	idx := buildHistoryIndex(events, prev)
	idx.StoryBreaks = append([]int(nil), prev.StoryBreaks...)
	idx.Continued = append([]int(nil), prev.Continued...)
	a.classifyLatestStoryline(context.Background(), &idx, events)
	if summary != "" {
		idx.WorkingState = summary
		applyMemoryFromCompaction(&idx, summary)
		applyVisibleChaptersFromCompaction(&idx, summary)
	}
	a.ensureChapterTitles(context.Background(), &idx, events)
	return saveHistoryIndex(a.Cfg.SessionPath, idx)
}

// classifyLatestStoryline asks whether the newest real user message continues
// the open chapter. A watch report is not a user message. A decision is kept
// so a later watch does not ask again.
func (a *Agent) classifyLatestStoryline(ctx context.Context, idx *HistoryIndex, events []json.RawMessage) {
	if a == nil || idx == nil {
		return
	}
	last := -1
	for i, event := range events {
		if isHumanChapterTurn(eventLabel(event)) {
			last = i
		}
	}
	if last <= 0 {
		return
	}
	for _, section := range idx.Sections {
		if section.Level == "task" && section.Start == last+1 && section.Start != 1 {
			return
		}
	}
	for _, n := range idx.Continued {
		if n == last {
			return
		}
	}
	if a.Client == nil || storylineContinues(ctx, a, idx, events, last) {
		idx.Continued = append(idx.Continued, last)
		return
	}
	idx.StoryBreaks = append(idx.StoryBreaks, last)
	rebuilt := buildHistoryIndex(events, HistoryIndex{Version: historyIndexVersion, WorkingState: idx.WorkingState, StoryBreaks: idx.StoryBreaks})
	rebuilt.StoryBreaks = idx.StoryBreaks
	rebuilt.Continued = idx.Continued
	*idx = rebuilt
}

func storylineContinues(ctx context.Context, a *Agent, idx *HistoryIndex, events []json.RawMessage, at int) bool {
	askCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	title := "the open chapter"
	if idx != nil {
		for _, section := range idx.Sections {
			if section.Level != "task" || section.Hidden || section.Start > at+1 || section.End < at+1 {
				continue
			}
			if t := strings.TrimSpace(section.Title); t != "" && !isProvisionalChapterTitle(t) {
				title = t
			}
		}
	}
	if title == "the open chapter" {
		if seed := firstUserTextInRange(events, 1, at); seed != "" {
			title = seed
		}
	}
	reply := lastAssistantTextBefore(events, at)
	answer, err := a.sideAsk(askCtx, a.compactionModel(),
		"Reply with exactly CONTINUE or NEW. CONTINUE when the new message carries the same storyline on, including a follow-up, a correction, or another check of the same job. NEW when the previous storyline is done and this message opens a different one.",
		"Current storyline:\n"+truncate(title, 400)+"\n\nLast reply:\n"+truncate(reply, 400)+"\n\nNew message:\n"+truncate(eventLabel(events[at]), 800), 16)
	if err != nil {
		return true
	}
	return !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(answer)), "NEW")
}

func lastAssistantTextBefore(events []json.RawMessage, at int) string {
	if at > len(events) {
		at = len(events)
	}
	for i := at - 1; i >= 0; i-- {
		var item struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(events[i], &item) != nil || item.Type != "message" {
			continue
		}
		var text string
		if json.Unmarshal(item.Content, &text) == nil && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
		var parts []any
		if json.Unmarshal(item.Content, &parts) == nil {
			if text = strings.TrimSpace(messageText(parts)); text != "" {
				return text
			}
		}
	}
	return ""
}

// ensureChapterTitles replaces provisional "Chapter N" labels with a short generated title.
// The first user message stays a message in the transcript — never the heading itself.
func (a *Agent) ensureChapterTitles(ctx context.Context, idx *HistoryIndex, events []json.RawMessage) {
	if a == nil || a.Client == nil || idx == nil {
		return
	}
	for i := range idx.Sections {
		s := &idx.Sections[i]
		if s.Level != "task" || s.Hidden || !isProvisionalChapterTitle(s.Title) {
			continue
		}
		seed := firstUserTextInRange(events, s.Start, s.End)
		if seed == "" {
			continue
		}
		askCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		title, err := a.sideAsk(askCtx, a.compactionModel(),
			`Write a short chapter title for this agent task (3–8 words). Do NOT copy or lightly paraphrase the user message. Prefer a topic label (e.g. "PTY deadlock fix"). Title only — no quotes, no punctuation fluff.`,
			"User request:\n"+truncate(seed, 800), 64)
		cancel()
		if err != nil {
			continue
		}
		if cleaned := cleanGeneratedTitle(title); cleaned != "" && !isProvisionalChapterTitle(cleaned) {
			s.Title = cleaned
		}
	}
}

// historyChat is one journal search_history may read.
type historyChat struct {
	label string
	path  string
}

// historyHit is one ranked section with the excerpt that points into it.
type historyHit struct {
	score   int
	s       HistorySection
	excerpt string
}

// journalHits ranks the task and episode sections of one journal.
func journalHits(sessionPath string, terms []string) []historyHit {
	events, e := originalEvents(sessionPath)
	if e != nil {
		return nil
	}
	idx := buildHistoryIndex(events, loadHistoryIndex(sessionPath))
	hits := []historyHit{}
	for _, s := range idx.Sections {
		if s.Level != "task" && s.Level != "episode" {
			continue
		}
		hay := strings.ToLower(s.Title + " " + s.Summary)
		score := 0
		for _, t := range terms {
			if strings.Contains(hay, t) {
				score += 3
			}
		}
		// The raw text is what the caller needs to see again, so always look there:
		// count matching events and keep one excerpt as the scent for the next hop.
		raw, excerpt := 0, ""
		for _, e := range events[s.Start-1 : s.End] {
			if raw >= 3 {
				break
			}
			v := strings.ToLower(string(e))
			for _, t := range terms {
				if len(t) > 2 && strings.Contains(v, t) {
					raw++
					if excerpt == "" {
						excerpt = eventExcerpt(string(e), t)
					}
					break
				}
			}
		}
		score += raw
		if score > 0 {
			hits = append(hits, historyHit{score, s, excerpt})
		}
	}
	for i := 0; i < len(hits); i++ {
		for j := i + 1; j < len(hits); j++ {
			if hits[j].score > hits[i].score {
				hits[i], hits[j] = hits[j], hits[i]
			}
		}
	}
	return hits
}

// workspaceHistoryChats lists every chat of one workspace, labelled the way
// read_file addresses them.
func workspaceHistoryChats(workspaceID string) []historyChat {
	threads, e := listThreads(workspaceID)
	if e != nil || len(threads) == 0 {
		return nil
	}
	name := workspaceID
	if m, e := readWorkspaceMeta(workspaceID); e == nil && strings.TrimSpace(m.Name) != "" {
		name = m.Name
	}
	out := make([]historyChat, 0, len(threads))
	for _, th := range threads {
		title := strings.TrimSpace(th.Title)
		if title == "" {
			title = th.ID
		}
		out = append(out, historyChat{label: "chat:" + name + "/" + title, path: threadSessionPath(workspaceID, th.ID)})
	}
	return out
}

func (a *Agent) searchHistory(args string) string {
	var q struct {
		Query string `json:"query"`
		Scope string `json:"scope"`
	}
	if e := decodeArgs(args, &q); e != nil {
		return e.Error()
	}
	terms := strings.Fields(strings.ToLower(q.Query))
	if len(terms) == 0 {
		return "Empty query; give keywords or a question."
	}
	scope := strings.ToLower(strings.TrimSpace(q.Scope))
	if scope == "" {
		scope = "chat"
	}
	chats := []historyChat{{label: "this chat", path: a.Cfg.SessionPath}}
	scanned, capped := 0, false
	switch scope {
	case "chat":
	case "workspace":
		chats = workspaceHistoryChats(a.Cfg.WorkspaceID)
		if len(chats) == 0 {
			chats = []historyChat{{label: "this chat", path: a.Cfg.SessionPath}}
		}
	case "global":
		// Every workspace of this data directory, one journal after the other.
		metas, e := listWorkspaces()
		if e != nil {
			return e.Error()
		}
		chats = nil
		for _, m := range metas {
			for _, c := range workspaceHistoryChats(m.ID) {
				if scanned >= 200 {
					capped = true
					break
				}
				chats = append(chats, c)
				scanned++
			}
			if capped {
				break
			}
		}
	default:
		return "Unknown scope; use chat, workspace, or global."
	}
	type ranked struct {
		historyHit
		chat string
	}
	all := []ranked{}
	for _, c := range chats {
		if c.path == "" {
			continue
		}
		for _, h := range journalHits(c.path, terms) {
			all = append(all, ranked{h, c.label})
		}
	}
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].score > all[i].score {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	var out strings.Builder
	if scope != "chat" {
		fmt.Fprintf(&out, "scope=%s; %d chats searched\n", scope, len(chats))
		if capped {
			out.WriteString("(stopped after 200 chats; narrow the scope for the rest)\n")
		}
	}
	if len(all) == 0 {
		out.WriteString("No matching sections; try different keywords or a wider scope.")
		return out.String()
	}
	lastChat := ""
	for i, h := range all {
		if i >= 10 {
			out.WriteString("(more hits; narrow the query)\n")
			break
		}
		if h.chat != lastChat {
			fmt.Fprintf(&out, "%s:\n", h.chat)
			lastChat = h.chat
		}
		fmt.Fprintf(&out, "  %s (%s; events %d-%d; %s): %s\n", h.s.ID, h.s.Level, h.s.Start, h.s.End, h.s.Status, h.s.Title)
		if h.s.Summary != "" {
			fmt.Fprintf(&out, "    %s\n", trimLabel(h.s.Summary))
		}
		if h.excerpt != "" {
			fmt.Fprintf(&out, "    > %s\n", h.excerpt)
		}
	}
	return out.String()
}

// recallHints adds one pointer line per matching chat of this workspace. It
// spends no model call and injects no content: the agent still decides to search.
// A note is an internal notice so it replays as a developer hint and never as a
// user turn or resumable task. Internal wakes skip it, and seen prevents repeats.
func (a *Agent) recallHints(task string, seen map[string]bool) {
	if a == nil || strings.TrimSpace(a.Cfg.WorkspaceID) == "" || internalUserLabel(task) {
		return
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	terms := []string{}
	for _, t := range strings.Fields(strings.ToLower(task)) {
		if len(t) > 3 {
			terms = append(terms, t)
		}
		if len(terms) >= 8 {
			break
		}
	}
	if len(terms) == 0 {
		return
	}
	labels := []string{}
	for _, c := range workspaceHistoryChats(a.Cfg.WorkspaceID) {
		if c.path == a.Cfg.SessionPath || seen[c.label] {
			continue
		}
		if len(journalHits(c.path, terms)) > 0 {
			labels = append(labels, c.label)
		}
		if len(labels) >= 3 {
			break
		}
	}
	if len(labels) == 0 {
		return
	}
	for _, label := range labels {
		seen[label] = true
	}
	_ = a.add(map[string]any{
		"type": "keimling_notice",
		"text": "[RECALL — background context hint, not a user message and not a wake event] Earlier chats in this workspace that mention the task: " + strings.Join(labels, ", ") + ". Do not call tools or take action because of this note alone; use search_history with scope=workspace only if the current task needs it.",
	})
}

// eventExcerpt is one readable line around the first term match, as the
// pointer the caller follows with read_history.
func eventExcerpt(raw, term string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if i := strings.Index(strings.ToLower(s), term); i > 60 {
		s = s[i-40:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}
func (a *Agent) readHistory(args string) string {
	var q struct {
		SectionID string `json:"section_id"`
		Start     int    `json:"start_event"`
		Count     int    `json:"count"`
	}
	if e := decodeArgs(args, &q); e != nil {
		return e.Error()
	}
	events, e := originalEvents(a.Cfg.SessionPath)
	if e != nil {
		return e.Error()
	}
	idx := buildHistoryIndex(events, loadHistoryIndex(a.Cfg.SessionPath))
	start, end := q.Start, len(events)
	if q.SectionID != "" {
		found := false
		for _, s := range idx.Sections {
			if s.ID == q.SectionID {
				start = s.Start
				if q.Start >= s.Start && q.Start <= s.End {
					start = q.Start
				}
				end = s.End
				found = true
				break
			}
		}
		if !found {
			return "Unknown section_id; use search_history."
		}
	}
	if q.Count <= 0 || q.Count > 20 {
		q.Count = 20
	}
	if start < 1 || start > len(events) {
		return "Invalid start_event"
	}
	if end > start+q.Count-1 {
		end = start + q.Count - 1
	}
	var out strings.Builder
	for i := start; i <= end; i++ {
		entry := string(events[i-1])
		if len(entry) > 12000 {
			entry = entry[:12000] + " [TRUNCATED]"
		}
		fmt.Fprintf(&out, "[%d] %s\n", i, entry)
		if out.Len() > 45000 {
			out.WriteString("[Read limit reached; request next range]\n")
			break
		}
	}
	return out.String()
}
func (a *Agent) compactIndexed(ctx context.Context, history []json.RawMessage, instruction string) (string, error) {
	return a.compactSemantic(ctx, history, instruction)
}

// Locate the last unfinished user task in the immutable journal. A native
// finish_task call marks a task as completed or blocked; do not replay it.
func pendingTask(session string) (string, bool) {
	events, err := originalEvents(session)
	if err != nil {
		return "", false
	}
	last := ""
	finished := true
	for _, raw := range events {
		var v struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
			Type    string          `json:"type"`
			Name    string          `json:"name"`
		}
		if json.Unmarshal(raw, &v) != nil {
			continue
		}
		if v.Role == "user" {
			var text string
			if json.Unmarshal(v.Content, &text) == nil && isHumanChapterTurn(text) {
				last = text
				finished = false
			}
		}
		if v.Type == "function_call" && v.Name == "finish_task" {
			finished = true
		}
	}
	return last, last != "" && !finished
}
