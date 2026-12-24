package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Overview search runs a short, ephemeral agent loop over an in-memory chat
// corpus. Nothing is written to any thread or agent journal.
// shortcut: overview search caps chats and event snippets for speed; upgrade to
// a persistent index if large histories start missing hits.
const (
	overviewSearchTimeout     = 40 * time.Second
	overviewSearchMaxChats    = 400
	overviewSearchMaxEvents   = 400
	overviewSearchMaxRounds   = 4
	overviewSearchMaxResults  = 6
	overviewSearchIndexWorker = 6
	overviewSearchTextCap     = 140000
)

type overviewSearchResult struct {
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	ThreadID      string  `json:"thread_id"`
	Title         string  `json:"title"`
	Score         float64 `json:"score"`
	Reason        string  `json:"reason,omitempty"`
	Excerpt       string  `json:"excerpt,omitempty"`
}

type overviewSearchJob struct {
	ID         string                 `json:"id"`
	Question   string                 `json:"question"`
	Status     string                 `json:"status"`
	Stage      string                 `json:"stage"`
	Steps      []string               `json:"steps,omitempty"`
	Results    []overviewSearchResult `json:"results,omitempty"`
	Error      string                 `json:"error,omitempty"`
	StartedAt  time.Time              `json:"started_at"`
	FinishedAt *time.Time             `json:"finished_at,omitempty"`
}

type overviewSearchEvent struct {
	Index int
	Text  string
}

type overviewSearchDoc struct {
	WorkspaceID   string
	WorkspaceName string
	ThreadID      string
	Title         string
	SessionPath   string
	UpdatedAt     time.Time
	events        []overviewSearchEvent
	lower         string
	titleLower    string
}

func (d *overviewSearchDoc) excerpt(terms []string, phrase string) string {
	for _, ev := range d.events {
		lower := strings.ToLower(ev.Text)
		hit := false
		if len(phrase) > 2 && strings.Contains(lower, phrase) {
			hit = true
		}
		if !hit {
			for _, t := range terms {
				if strings.Contains(lower, t) {
					hit = true
					break
				}
			}
		}
		if !hit {
			continue
		}
		return overviewSearchSnippet(ev.Text, terms, 260)
	}
	if len(d.events) > 0 {
		return overviewSearchSnippet(d.events[len(d.events)-1].Text, nil, 260)
	}
	return ""
}

func overviewSearchSnippet(text string, terms []string, max int) string {
	s := strings.Join(strings.Fields(text), " ")
	if max <= 0 {
		max = 260
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	center := 0
	lower := strings.ToLower(s)
	for _, t := range terms {
		if t == "" {
			continue
		}
		if i := strings.Index(lower, t); i >= 0 {
			center = len([]rune(s[:i]))
			break
		}
	}
	start := center - max/3
	if start < 0 {
		start = 0
	}
	if start+max > len(runes) {
		start = len(runes) - max
	}
	if start < 0 {
		start = 0
	}
	out := string(runes[start : start+max])
	if start > 0 {
		out = "…" + out
	}
	if start+max < len(runes) {
		out += "…"
	}
	return out
}

func overviewSearchTerms(query string) []string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	seen := map[string]bool{}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.Trim(f, ".,;:!?\"'()[]{}<>")
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func overviewSearchTools() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return []map[string]any{
		toolDef("search_chats",
			"Search chat titles and messages across all workspaces. Returns the most relevant chats with exact workspace_id, thread_id, title and an excerpt. Use short keywords or synonyms; call it several times in parallel with different terms if useful.",
			map[string]any{"query": str("Keywords or short phrase to search for")}, "query"),
		toolDef("read_chat",
			"Read relevant or recent messages from one chat returned by search_chats. Use it to verify a candidate before reporting it.",
			map[string]any{
				"workspace_id": str("Exact workspace_id from search_chats"),
				"thread_id":    str("Exact thread_id from search_chats"),
				"query":        str("Keywords to focus on, or an empty string for recent messages"),
			}, "workspace_id", "thread_id", "query"),
	}
}

const overviewSearchInstructions = `You search the user's past Keimling chats across all workspaces to answer which chats are relevant to their question.

Rules:
- Be fast and focused. Use at most 4 tool rounds. Prefer short, specific keywords and synonyms; independent search_chats calls can be made in parallel.
- search_chats returns exact workspace_id and thread_id. Report only chats returned by search_chats and never invent ids or titles.
- Use read_chat on the 1-3 most promising chats to verify the match before answering.
- Judge how likely each chat answers the user's question.

Return ONLY valid JSON, with no markdown and no prose:
{"results":[{"workspace_id":"...","thread_id":"...","score":0.0,"reason":"short explanation","excerpt":"short verbatim clue"}]}

score is between 0 and 1 (1 means certainly the right chat). Order best first, at most 6 results. If nothing fits, return {"results":[]}.`

func overviewSearchUserItem(question string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_text", "text": question}},
	})
	return b
}

func overviewSearchCallOutput(callID, output string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type": "function_call_output", "call_id": callID, "output": output,
	})
	return b
}

type overviewSearchRunner struct {
	ctx      context.Context
	base     *Agent
	once     sync.Once
	loaded   chan struct{}
	docs     []*overviewSearchDoc
	byKey    map[string]*overviewSearchDoc
	byThread map[string][]*overviewSearchDoc
}

func newOverviewSearchRunner(ctx context.Context, base *Agent) *overviewSearchRunner {
	return &overviewSearchRunner{
		ctx:      ctx,
		base:     base,
		loaded:   make(chan struct{}),
		byKey:    map[string]*overviewSearchDoc{},
		byThread: map[string][]*overviewSearchDoc{},
	}
}

func (r *overviewSearchRunner) start() {
	go r.ensureLoaded()
}

func (r *overviewSearchRunner) ensureLoaded() {
	r.once.Do(func() {
		r.load()
		close(r.loaded)
	})
	select {
	case <-r.loaded:
	case <-r.ctx.Done():
	}
}

func (r *overviewSearchRunner) load() {
	list, err := listWorkspaces()
	if err != nil {
		return
	}
	docs := []*overviewSearchDoc{}
	for _, ws := range list {
		threads, err := listThreads(ws.ID)
		if err != nil {
			continue
		}
		name := ws.Name
		if name == "" {
			name = ws.ID
		}
		for _, th := range threads {
			title := strings.TrimSpace(th.Title)
			if title == "" {
				title = th.ID
			}
			docs = append(docs, &overviewSearchDoc{
				WorkspaceID:   ws.ID,
				WorkspaceName: name,
				ThreadID:      th.ID,
				Title:         title,
				SessionPath:   threadSessionPath(ws.ID, th.ID),
				UpdatedAt:     th.UpdatedAt,
				titleLower:    strings.ToLower(title),
			})
		}
	}
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].UpdatedAt.After(docs[j].UpdatedAt) })
	if len(docs) > overviewSearchMaxChats {
		docs = docs[:overviewSearchMaxChats]
	}
	for _, d := range docs {
		key := d.WorkspaceID + "/" + d.ThreadID
		r.byKey[key] = d
		r.byThread[d.ThreadID] = append(r.byThread[d.ThreadID], d)
	}
	jobs := make(chan *overviewSearchDoc)
	var wg sync.WaitGroup
	for i := 0; i < overviewSearchIndexWorker; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range jobs {
				if r.ctx.Err() != nil {
					continue
				}
				loadOverviewSearchDoc(d)
			}
		}()
	}
	for _, d := range docs {
		jobs <- d
	}
	close(jobs)
	wg.Wait()
	if r.ctx.Err() != nil {
		return
	}
	r.docs = docs
}

func loadOverviewSearchDoc(d *overviewSearchDoc) {
	events, err := originalEvents(d.SessionPath)
	if err != nil {
		return
	}
	var out []overviewSearchEvent
	var lower strings.Builder
	for i, raw := range events {
		text := strings.Join(strings.Fields(threadSearchText(raw)), " ")
		if text == "" {
			continue
		}
		if len([]rune(text)) > 4000 {
			text = string([]rune(text)[:4000]) + "…"
		}
		out = append(out, overviewSearchEvent{Index: i + 1, Text: text})
		if lower.Len() < overviewSearchTextCap {
			lower.WriteString(strings.ToLower(text))
			lower.WriteByte('\n')
		}
	}
	if len(out) > overviewSearchMaxEvents {
		out = out[len(out)-overviewSearchMaxEvents:]
	}
	d.events = out
	d.lower = lower.String()
}

func (r *overviewSearchRunner) searchChats(args string) string {
	var q struct {
		Query string `json:"query"`
	}
	if err := decodeArgs(args, &q); err != nil {
		return err.Error()
	}
	query := strings.TrimSpace(q.Query)
	if query == "" {
		return "query required"
	}
	r.ensureLoaded()
	if len(r.docs) == 0 {
		return "No chats found in any workspace."
	}
	terms := overviewSearchTerms(query)
	phrase := strings.ToLower(query)
	type hit struct {
		doc     *overviewSearchDoc
		score   int
		excerpt string
	}
	hits := []hit{}
	for _, d := range r.docs {
		score := 0
		for _, t := range terms {
			if strings.Contains(d.titleLower, t) {
				score += 6
			}
			n := strings.Count(d.lower, t)
			if n > 4 {
				n = 4
			}
			score += n
		}
		if len(terms) > 1 && strings.Contains(d.lower, phrase) {
			score += 4
		}
		if score == 0 {
			continue
		}
		hits = append(hits, hit{doc: d, score: score, excerpt: d.excerpt(terms, phrase)})
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No chats matched %q (searched %d chats). Try different keywords or synonyms.", query, len(r.docs))
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].doc.UpdatedAt.After(hits[j].doc.UpdatedAt)
	})
	if len(hits) > 10 {
		hits = hits[:10]
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Searched %d chats. Top matches for %q:\n", len(r.docs), query)
	for _, h := range hits {
		fmt.Fprintf(&out, "- workspace_id=%s thread_id=%s title=%q workspace=%q score=%d\n",
			h.doc.WorkspaceID, h.doc.ThreadID, h.doc.Title, h.doc.WorkspaceName, h.score)
		if h.excerpt != "" {
			fmt.Fprintf(&out, "  excerpt: %s\n", h.excerpt)
		}
	}
	return out.String()
}

func (r *overviewSearchRunner) findDoc(workspaceID, threadID string) *overviewSearchDoc {
	if d := r.byKey[workspaceID+"/"+threadID]; d != nil {
		return d
	}
	if workspaceID == "" {
		if list := r.byThread[threadID]; len(list) == 1 {
			return list[0]
		}
	}
	return nil
}

func (r *overviewSearchRunner) readChat(args string) string {
	var q struct {
		WorkspaceID string `json:"workspace_id"`
		ThreadID    string `json:"thread_id"`
		Query       string `json:"query"`
	}
	if err := decodeArgs(args, &q); err != nil {
		return err.Error()
	}
	r.ensureLoaded()
	d := r.findDoc(strings.TrimSpace(q.WorkspaceID), strings.TrimSpace(q.ThreadID))
	if d == nil {
		return "Unknown chat. Use workspace_id and thread_id exactly as returned by search_chats."
	}
	terms := overviewSearchTerms(q.Query)
	selected := []overviewSearchEvent{}
	if len(terms) > 0 {
		for _, ev := range d.events {
			lower := strings.ToLower(ev.Text)
			for _, t := range terms {
				if strings.Contains(lower, t) {
					selected = append(selected, ev)
					break
				}
			}
			if len(selected) >= 10 {
				break
			}
		}
	}
	note := ""
	if len(selected) == 0 {
		if len(terms) > 0 {
			note = " (no messages matched the terms; showing recent messages)"
		}
		start := len(d.events) - 10
		if start < 0 {
			start = 0
		}
		selected = d.events[start:]
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Chat: workspace_id=%s thread_id=%s title=%q workspace=%q%s\n",
		d.WorkspaceID, d.ThreadID, d.Title, d.WorkspaceName, note)
	for _, ev := range selected {
		snippet := overviewSearchSnippet(ev.Text, terms, 700)
		fmt.Fprintf(&out, "[%d] %s\n", ev.Index, snippet)
		if out.Len() > 9000 {
			out.WriteString("[Read limit reached]\n")
			break
		}
	}
	return out.String()
}

func extractJSONObject(text string) string {
	s := strings.TrimSpace(text)
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if j := strings.LastIndex(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end < start {
		return ""
	}
	return s[start : end+1]
}

func (r *overviewSearchRunner) resolveResults(text string) ([]overviewSearchResult, error) {
	r.ensureLoaded()
	raw := extractJSONObject(text)
	if raw == "" {
		return nil, errors.New("search returned no JSON result")
	}
	var parsed struct {
		Results []struct {
			WorkspaceID string  `json:"workspace_id"`
			ThreadID    string  `json:"thread_id"`
			Score       float64 `json:"score"`
			Reason      string  `json:"reason"`
			Excerpt     string  `json:"excerpt"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("search returned invalid JSON: %v", err)
	}
	out := make([]overviewSearchResult, 0, len(parsed.Results))
	seen := map[string]bool{}
	for _, item := range parsed.Results {
		wsID := strings.TrimSpace(item.WorkspaceID)
		threadID := strings.TrimSpace(item.ThreadID)
		d := r.findDoc(wsID, threadID)
		if d == nil {
			continue
		}
		key := d.WorkspaceID + "/" + d.ThreadID
		if seen[key] {
			continue
		}
		seen[key] = true
		score := item.Score
		if score < 0 {
			score = 0
		}
		if score > 1 {
			score = 1
		}
		reason := strings.TrimSpace(item.Reason)
		if len([]rune(reason)) > 300 {
			reason = string([]rune(reason)[:300]) + "…"
		}
		excerpt := strings.TrimSpace(item.Excerpt)
		if excerpt == "" {
			excerpt = d.excerpt(overviewSearchTerms(reason), "")
		}
		if len([]rune(excerpt)) > 300 {
			excerpt = string([]rune(excerpt)[:300]) + "…"
		}
		out = append(out, overviewSearchResult{
			WorkspaceID:   d.WorkspaceID,
			WorkspaceName: d.WorkspaceName,
			ThreadID:      d.ThreadID,
			Title:         d.Title,
			Score:         score,
			Reason:        reason,
			Excerpt:       excerpt,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > overviewSearchMaxResults {
		out = out[:overviewSearchMaxResults]
	}
	return out, nil
}

func (h *Host) updateOverviewSearch(id string, fn func(*overviewSearchJob)) {
	h.searchMu.Lock()
	defer h.searchMu.Unlock()
	if j := h.searchJobs[id]; j != nil {
		fn(j)
	}
}

func (h *Host) setOverviewSearchStage(id, stage string) {
	h.updateOverviewSearch(id, func(j *overviewSearchJob) {
		if j.Stage == stage {
			return
		}
		j.Stage = stage
		if len(j.Steps) == 0 || j.Steps[len(j.Steps)-1] != stage {
			j.Steps = append(j.Steps, stage)
			if len(j.Steps) > 8 {
				j.Steps = j.Steps[len(j.Steps)-8:]
			}
		}
	})
}

func (h *Host) snapshotOverviewSearch(id string) (overviewSearchJob, bool) {
	h.searchMu.Lock()
	defer h.searchMu.Unlock()
	j := h.searchJobs[id]
	if j == nil {
		return overviewSearchJob{}, false
	}
	cp := *j
	if j.Steps != nil {
		cp.Steps = append([]string(nil), j.Steps...)
	}
	if j.Results != nil {
		cp.Results = append([]overviewSearchResult(nil), j.Results...)
	}
	return cp, true
}

func (h *Host) cleanupOverviewSearches(now time.Time) {
	h.searchMu.Lock()
	defer h.searchMu.Unlock()
	for id, j := range h.searchJobs {
		if j.FinishedAt != nil && now.Sub(*j.FinishedAt) > 10*time.Minute {
			delete(h.searchJobs, id)
		}
	}
}

func (h *Host) overviewSearchBaseAgent() *Agent {
	h.mu.Lock()
	defer h.mu.Unlock()
	if w := h.workers[h.attached]; w != nil && w.Agent != nil && w.Agent.Client != nil {
		return w.Agent
	}
	for _, w := range h.workers {
		if w != nil && w.Agent != nil && w.Agent.Client != nil {
			return w.Agent
		}
	}
	return nil
}

func (h *Host) handleOverviewSearch(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.startOverviewSearch(w, r)
	case http.MethodGet:
		h.overviewSearchStatus(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) startOverviewSearch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Question string `json:"question"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	question := strings.TrimSpace(body.Question)
	if question == "" {
		http.Error(w, "question required", http.StatusBadRequest)
		return
	}
	if len([]rune(question)) > 2000 {
		http.Error(w, "question is too long", http.StatusBadRequest)
		return
	}
	base := h.overviewSearchBaseAgent()
	if base == nil {
		http.Error(w, "no workspace is running", http.StatusServiceUnavailable)
		return
	}
	model := strings.TrimSpace(base.auxiliaryModel(auxFilter))
	if model == "" {
		model = strings.TrimSpace(base.Cfg.Model)
	}
	client := base.modelClientFor(model, "")
	if client == nil {
		http.Error(w, "no model client", http.StatusServiceUnavailable)
		return
	}
	// Search calls must not write into the open chat's stream or UI.
	client.StreamText = nil
	client.StreamThinking = nil
	client.StreamProgress = nil
	client.chatTools = nil
	reasoning := strings.TrimSpace(base.callChatTarget().Reasoning)
	if reasoning == "" {
		reasoning = strings.TrimSpace(base.Cfg.Reasoning)
	}
	now := time.Now().UTC()
	h.cleanupOverviewSearches(now)
	id := newStampedID("search")
	job := &overviewSearchJob{
		ID:        id,
		Question:  question,
		Status:    "running",
		Stage:     "Preparing chats…",
		StartedAt: now,
	}
	if h.searchJobs == nil {
		h.searchJobs = map[string]*overviewSearchJob{}
	}
	h.searchMu.Lock()
	h.searchJobs[id] = job
	h.searchMu.Unlock()
	snap, _ := h.snapshotOverviewSearch(id)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snap)
	go h.runOverviewSearch(id, base, client, model, reasoning)
}

func (h *Host) overviewSearchStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	snap, ok := h.snapshotOverviewSearch(id)
	if !ok {
		http.Error(w, "unknown search", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snap)
}

func (h *Host) finishOverviewSearchError(id, message string) {
	now := time.Now().UTC()
	h.updateOverviewSearch(id, func(j *overviewSearchJob) {
		j.Status = "error"
		j.Stage = "Search failed"
		j.Error = message
		j.FinishedAt = &now
	})
}

func (h *Host) runOverviewSearch(id string, base *Agent, client *Client, model, reasoning string) {
	ctx, cancel := context.WithTimeout(context.Background(), overviewSearchTimeout)
	defer cancel()
	question := ""
	if snap, ok := h.snapshotOverviewSearch(id); ok {
		question = snap.Question
	}
	if question == "" {
		h.finishOverviewSearchError(id, "search question missing")
		return
	}
	runner := newOverviewSearchRunner(ctx, base)
	runner.start()
	extra := overviewSearchTools()
	grant := []string{"search_chats", "read_chat"}
	history := []json.RawMessage{overviewSearchUserItem(question)}
	lastText := ""

	runModel := func(withTools bool) (Response, error) {
		h.setOverviewSearchStage(id, "Thinking…")
		var tools []map[string]any
		var allowed []string
		if withTools {
			tools = extra
			allowed = grant
		} else {
			allowed = []string{}
		}
		return client.Respond(ctx, model, reasoning, history, false, false, overviewSearchInstructions, tools, allowed)
	}

	for round := 0; round <= overviewSearchMaxRounds; round++ {
		withTools := round < overviewSearchMaxRounds
		resp, err := runModel(withTools)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				h.finishOverviewSearchError(id, "Search timed out. Try a shorter question.")
			} else {
				h.finishOverviewSearchError(id, err.Error())
			}
			return
		}
		var calls []Item
		for _, raw := range resp.Output {
			var item Item
			if json.Unmarshal(raw, &item) != nil {
				history = append(history, json.RawMessage(raw))
				continue
			}
			if item.Type == "function_call" && item.CallID == "" {
				item.CallID = newCallID()
				var m map[string]any
				if json.Unmarshal(raw, &m) == nil {
					m["call_id"] = item.CallID
					if b, err := json.Marshal(m); err == nil {
						raw = b
					}
				}
			}
			history = append(history, json.RawMessage(raw))
			switch item.Type {
			case "message":
				if text := itemOutputText(item); text != "" {
					lastText = text
				}
			case "function_call":
				calls = append(calls, item)
			}
		}
		if len(calls) == 0 || !withTools {
			break
		}
		for _, call := range calls {
			if ctx.Err() != nil {
				h.finishOverviewSearchError(id, "Search timed out. Try a shorter question.")
				return
			}
			var out string
			switch call.Name {
			case "search_chats":
				var a struct {
					Query string `json:"query"`
				}
				_ = json.Unmarshal([]byte(call.Arguments), &a)
				h.setOverviewSearchStage(id, "Searching: "+overviewSearchStageQuery(a.Query))
				out = runner.searchChats(call.Arguments)
			case "read_chat":
				var a struct {
					WorkspaceID string `json:"workspace_id"`
					ThreadID    string `json:"thread_id"`
					Query       string `json:"query"`
				}
				_ = json.Unmarshal([]byte(call.Arguments), &a)
				runner.ensureLoaded()
				label := strings.TrimSpace(a.ThreadID)
				if d := runner.findDoc(strings.TrimSpace(a.WorkspaceID), strings.TrimSpace(a.ThreadID)); d != nil {
					label = d.Title
				}
				h.setOverviewSearchStage(id, "Reading: "+overviewSearchStageQuery(label))
				out = runner.readChat(call.Arguments)
			default:
				out = "Unknown tool; use search_chats or read_chat."
			}
			history = append(history, overviewSearchCallOutput(call.CallID, out))
		}
		if round == overviewSearchMaxRounds-1 {
			// One final turn without tools asks for the ranked JSON.
		}
	}

	h.setOverviewSearchStage(id, "Ranking results…")
	runner.ensureLoaded()
	results, err := runner.resolveResults(lastText)
	if err != nil {
		h.finishOverviewSearchError(id, err.Error())
		return
	}
	h.setOverviewSearchStage(id, "Done")
	now := time.Now().UTC()
	h.updateOverviewSearch(id, func(j *overviewSearchJob) {
		j.Status = "done"
		j.Stage = "Done"
		j.Results = results
		j.FinishedAt = &now
	})
}

func overviewSearchStageQuery(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > 60 {
		s = string([]rune(s)[:60]) + "…"
	}
	if s == "" {
		return "…"
	}
	return s
}
