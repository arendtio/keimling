package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const realtimeSeedBudget = 80_000

// Input transcription is off until a session asks for it. This model emits
// conversation.item.input_audio_transcription events for the user's speech.
const realtimeTranscriptionModel = "gpt-4o-mini-transcribe"

var realtimeVoices = map[string]bool{
	"alloy": true, "ash": true, "ballad": true, "coral": true, "echo": true,
	"sage": true, "shimmer": true, "verse": true, "marin": true, "cedar": true,
}

func normalizeRealtimeVoice(v string) (string, error) {
	return normalizeRealtimeVoiceFor(v, "")
}

func normalizeRealtimeVoiceFor(v, kind string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "marin", nil
	}
	if strings.EqualFold(strings.TrimSpace(kind), "openrouter") {
		if len(v) > 128 || strings.ContainsAny(v, "\r\n\t") {
			return "", fmt.Errorf("invalid realtime voice")
		}
		return v, nil
	}
	v = strings.ToLower(v)
	if !realtimeVoices[v] {
		return "", fmt.Errorf("voice must be alloy, ash, ballad, coral, echo, sage, shimmer, verse, marin, or cedar")
	}
	return v, nil
}

func parseRealtimeSecret(body []byte) (string, error) {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return "", fmt.Errorf("realtime secret response is not json")
	}
	if s := realtimeSecretField(m); s != "" {
		return s, nil
	}
	if cs, ok := m["client_secret"].(map[string]any); ok {
		if s := realtimeSecretField(cs); s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("realtime secret missing")
}

func realtimeSecretField(m map[string]any) string {
	if m == nil {
		return ""
	}
	for _, key := range []string{"value", "secret"} {
		s, _ := m[key].(string)
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// realtimeSeedFrom is the text the live call receives at the start. It is the
// model-facing history, flattened so the session can take text items only.
func realtimeSeedFrom(items []json.RawMessage) []map[string]string {
	var all []map[string]string
	for _, raw := range items {
		row, ok := realtimeSeedRow(raw)
		if ok {
			all = append(all, row)
		}
	}
	if len(all) == 0 {
		return []map[string]string{}
	}
	used := 0
	start := len(all)
	for i := len(all) - 1; i >= 0; i-- {
		n := len(all[i]["text"])
		if used > 0 && used+n > realtimeSeedBudget {
			break
		}
		used += n
		start = i
	}
	kept := append([]map[string]string{}, all[start:]...)
	return kept
}

func realtimeSeedRow(raw json.RawMessage) (map[string]string, bool) {
	var item struct {
		Type      string `json:"type"`
		Role      string `json:"role"`
		Content   any    `json:"content"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Output    string `json:"output"`
		Text      string `json:"text"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return nil, false
	}
	switch item.Type {
	case "reasoning":
		return nil, false
	case "function_call":
		return map[string]string{"role": "assistant", "text": truncate("Function call "+item.Name+" arguments "+item.Arguments, 500)}, true
	case "function_call_output":
		return map[string]string{"role": "user", "text": truncate("Tool result: "+item.Output, 1500)}, true
	case "keimling_notice":
		text := strings.TrimSpace(item.Text)
		if text == "" {
			return nil, false
		}
		return map[string]string{"role": "system", "text": truncate(text, 1500)}, true
	}
	role := strings.ToLower(strings.TrimSpace(item.Role))
	if item.Type == "message" && role == "" {
		role = "assistant"
	}
	text := strings.TrimSpace(realtimeContentText(item.Content))
	if text == "" || strings.Contains(text, "<context_budget>") {
		return nil, false
	}
	switch role {
	case "user", "assistant":
	case "developer", "system":
		role = "system"
	default:
		return nil, false
	}
	return map[string]string{"role": role, "text": truncate(text, 4000)}, true
}

func realtimeContentText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, part := range v {
			m, ok := part.(map[string]any)
			if !ok {
				continue
			}
			t, _ := m["text"].(string)
			if t == "" {
				t, _ = m["transcript"].(string)
			}
			b.WriteString(t)
		}
		return b.String()
	default:
		return ""
	}
}

type realtimeEndpoint struct {
	Model string
	Voice string
	Kind  string
	Live  bool
}

func (a *Agent) realtimeClient() (*Client, realtimeEndpoint, error) {
	var ep realtimeEndpoint
	if a == nil || a.Cfg.DisableExternal {
		return nil, ep, fmt.Errorf("live call is off")
	}
	id := strings.TrimSpace(a.Cfg.RealtimeProviderID)
	model := strings.TrimSpace(a.Cfg.RealtimeModel)
	if id == "" || model == "" {
		return nil, ep, fmt.Errorf("live call is off")
	}
	fc, err := readConfiguration(a.Cfg.ConfigPath)
	if err != nil {
		return nil, ep, err
	}
	fc.ensureModelProviders()
	p := modelProviderByID(fc.ModelProviders, id)
	if p == nil {
		return nil, ep, fmt.Errorf("realtime provider is not configured")
	}
	if strings.TrimSpace(p.BaseURL) == "" {
		return nil, ep, fmt.Errorf("realtime provider has no URL")
	}
	kind := detectProviderKind(p.BaseURL, p.Kind)
	voice, err := normalizeRealtimeVoiceFor(a.Cfg.RealtimeVoice, kind)
	if err != nil {
		return nil, ep, err
	}
	if strings.TrimSpace(p.APIKey) == "" {
		return nil, ep, fmt.Errorf("realtime provider has no API key")
	}
	c := NewClient(p.APIKey)
	c.BaseURL = p.BaseURL
	if m := providerModelByID(p.Models, model); m != nil && strings.TrimSpace(m.BaseURL) != "" {
		c.BaseURL = strings.TrimSpace(m.BaseURL)
	}
	ep = realtimeEndpoint{Model: model, Voice: voice, Kind: kind, Live: isLiveModel(model)}
	return c, ep, nil
}

func (a *Agent) realtimeInstructions() string {
	base := ""
	if a != nil {
		base = a.modelInstructions()
		if snapshot := a.runtimeSnapshot(); snapshot != "" {
			base = strings.TrimSpace(base + "\n\n" + snapshot)
		}
	}
	extra := "You are in a live voice call. The user hears your speech, and the same words are written into the chat. A typed line is the same person. Use tools the same way as in chat. Never put a guessed answer into a web_search query: no assumed numbers, prices, dates, or candidate names; query for primary sources or data and filter locally. A name that starts with mcp__ is a function. Call that function. Never pass that name to exec. Do not investigate alongside the user: use delegate for a question or task that needs tools or research; it runs in the background while you keep talking and returns one answer. delegate is the default hand-off in a live call. Use spawn_agent only when the user explicitly asks for a persistent sidebar agent or a long-running monitor; it stays available for that case. A hand-off states three things: the exact question, the context it needs, and the answer shape you expect (yes/no, a list of path:line citations, a short summary). While the work runs, call stay_silent instead of narrating progress, waiting, or partial findings; speak again when the result is there or the user asks something new. If the output says the call is still running, wait for the result and do not invent it. When a later message says background tools finished, comment on those results before you treat the topic as done. When a user message includes an image, that image is the screen or window the user is sharing at that moment. Answer from that picture. When that message says keyboard and mouse are shared, screen_click, screen_scroll, screen_key, and screen_type act on the picture. x and y are fractions of the whole shared picture, using the TOP-LEFT corner as origin: x=0 is the left edge, x=1 is the right edge, y=0 is the TOP edge, and y=1 is the BOTTOM edge; y increases downward. Never use a bottom-left origin and never invert y. If the user asks for the top area, use a small y near 0, not a large y near 1. On frames with a coordinate grid, labeled major lines are every 0.10 and thinner minor lines are every 0.05 of the whole picture. Read the labels from the image and interpolate to two decimals: a marker halfway between 0.40 and 0.50 is at 0.45, not 0.50; do not round to the nearest 0.10 line. If the image is a crop, convert local crop fractions to full-frame fractions using the crop bounds given in that message. Click, then look at the next picture. Call screen_frame when you need a fresh frame to verify where you clicked. screen_click, screen_scroll, screen_key, and screen_type finish before you continue."
	return strings.TrimSpace(base + "\n\n" + extra)
}

func realtimeToolList(a *Agent) []map[string]any {
	if a == nil {
		return []map[string]any{}
	}
	tools := filterGrantedTools(definitions(a.Cfg.Web, a.Cfg.OutputFilter, a.chatExtraTools()), a.instanceToolGrant())
	if a.lowContextOn() {
		tools = a.narrowBuiltinTools(tools)
	}
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		copy := map[string]any{}
		for k, v := range tool {
			if k == "strict" {
				continue
			}
			copy[k] = v
		}
		out = append(out, copy)
	}
	return realtimeSilenceTool(realtimeSafeTools(out))
}

func realtimeSafeTools(tools []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		safe, ok := realtimeSafeTool(tool)
		if !ok {
			continue
		}
		out = append(out, safe)
	}
	return realtimeMCPFirst(out)
}

// realtimeSilenceTool adds the one tool that exists only in a live call: it ends
// a turn without speech, so the model can wait for a background result in quiet.
func realtimeSilenceTool(tools []map[string]any) []map[string]any {
	for _, tool := range tools {
		if name, _ := tool["name"].(string); name == "stay_silent" {
			return tools
		}
	}
	return append(tools, map[string]any{
		"type":        "function",
		"name":        "stay_silent",
		"description": "Stay quiet for this turn instead of speaking. Call it after you dispatched a background or delegated task and have nothing to add yet, or when the user is better served by silence. It ends the turn without audio and without a chat message.",
		"parameters":  map[string]any{"type": "object", "properties": map[string]any{"reason": map[string]any{"type": "string", "description": "Why silence is right now"}}, "required": []string{"reason"}, "additionalProperties": false},
	})
}

// realtimeSafeTool makes one function definition acceptable to a realtime session.
// A schema the session would reject is dropped so the other tools still apply.
func realtimeSafeTool(tool map[string]any) (map[string]any, bool) {
	if tool == nil {
		return nil, false
	}
	raw, err := json.Marshal(tool)
	if err != nil {
		return nil, false
	}
	clone := map[string]any{}
	if json.Unmarshal(raw, &clone) != nil {
		return nil, false
	}
	tool = clone
	name, _ := tool["name"].(string)
	name = strings.TrimSpace(name)
	if !realtimeToolNameOK(name) {
		return nil, false
	}
	desc, _ := tool["description"].(string)
	desc = strings.TrimSpace(desc)
	if desc == "" {
		desc = name
	}
	params, _ := tool["parameters"].(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	cleaned, _ := realtimeSafeSchema(params).(map[string]any)
	if cleaned == nil {
		cleaned = map[string]any{}
	}
	if _, ok := cleaned["type"]; !ok {
		cleaned["type"] = "object"
	}
	if _, ok := cleaned["properties"]; !ok {
		cleaned["properties"] = map[string]any{}
	}
	cleaned["additionalProperties"] = false
	return map[string]any{
		"type":        "function",
		"name":        name,
		"description": truncate(desc, 800),
		"parameters":  cleaned,
	}, true
}

func realtimeToolNameOK(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

func realtimeSafeSchema(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	for _, key := range []string{"$schema", "$id", "examples", "unevaluatedProperties"} {
		delete(m, key)
	}
	if types, ok := m["type"].([]any); ok {
		picked := "string"
		for _, t := range types {
			s, _ := t.(string)
			if s != "" && s != "null" {
				picked = s
				break
			}
		}
		m["type"] = picked
	}
	if _, ok := m["anyOf"]; ok {
		delete(m, "anyOf")
		if _, has := m["type"]; !has {
			m["type"] = "string"
		}
	}
	if _, ok := m["oneOf"]; ok {
		delete(m, "oneOf")
		if _, has := m["type"]; !has {
			m["type"] = "string"
		}
	}
	typ, _ := m["type"].(string)
	if typ == "array" {
		items, ok := m["items"]
		if !ok || items == nil {
			m["items"] = map[string]any{"type": "string"}
		} else {
			m["items"] = realtimeSafeSchema(items)
		}
	}
	if typ == "object" || m["properties"] != nil {
		if typ == "" {
			m["type"] = "object"
		}
		props, _ := m["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		for k, p := range props {
			props[k] = realtimeSafeSchema(p)
		}
		m["properties"] = props
		m["additionalProperties"] = false
	}
	return m
}

func realtimeMCPFirst(tools []map[string]any) []map[string]any {
	var mcp, rest []map[string]any
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		if strings.HasPrefix(name, "mcp__") {
			mcp = append(mcp, tool)
			continue
		}
		rest = append(rest, tool)
	}
	return append(mcp, rest...)
}

func mintRealtimeSecret(ctx context.Context, c *Client, ep realtimeEndpoint) (string, error) {
	if c == nil || c.HTTP == nil {
		return "", fmt.Errorf("no realtime client")
	}
	var payload any
	if ep.Kind == "litellm" {
		payload = map[string]string{"model": ep.Model}
	} else {
		payload = map[string]any{"session": map[string]any{
			"type":  "realtime",
			"model": ep.Model,
			"audio": map[string]any{
				"input":  map[string]any{"transcription": map[string]any{"model": realtimeTranscriptionModel}},
				"output": map[string]any{"voice": ep.Voice},
			},
		}}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("realtime/client_secrets"), bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return "", realtimeHTTPError("realtime secret", body)
	}
	return parseRealtimeSecret(body)
}

func realtimeHTTPError(prefix string, body []byte) error {
	var wrap struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &wrap) == nil {
		if msg := strings.TrimSpace(wrap.Error.Message); msg != "" {
			return fmt.Errorf("%s: %s", prefix, msg)
		}
		if msg := strings.TrimSpace(wrap.Message); msg != "" {
			return fmt.Errorf("%s: %s", prefix, msg)
		}
	}
	return fmt.Errorf("%s: %s", prefix, truncate(strings.TrimSpace(string(body)), 300))
}

func exchangeRealtimeSDP(ctx context.Context, c *Client, secret, offer string) (string, error) {
	if c == nil || c.HTTP == nil {
		return "", fmt.Errorf("no realtime client")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("realtime/calls"), strings.NewReader(offer))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(secret))
	req.Header.Set("Content-Type", "application/sdp")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return "", realtimeHTTPError("realtime call", body)
	}
	answer := string(body)
	if strings.TrimSpace(answer) == "" {
		return "", fmt.Errorf("realtime call returned an empty answer")
	}
	return answer, nil
}

func (s *appServer) realtimeCallOpen() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.realtimeOn
}

// realtimeTargetLocked names the chat a new call belongs to. An empty result
// means this worker has no workspace thread (an agent instance or a test), so
// the shell agent is the only target. The call must not follow whichever run
// happens to own the shell agent.
func (s *appServer) realtimeTargetLocked() string {
	if s.agent == nil || strings.TrimSpace(s.agent.Cfg.WorkspaceID) == "" {
		return ""
	}
	if t := strings.TrimSpace(s.realtimeThread); t != "" {
		return t
	}
	return strings.TrimSpace(s.agent.Cfg.ThreadID)
}

// realtimeTargetBusyLocked reports a run in the chat the call would join. A
// run in another chat does not block the call.
func (s *appServer) realtimeTargetBusyLocked(target string) bool {
	if target == "" {
		return len(s.runs) > 0
	}
	_, busy := s.runs[target]
	return busy
}

// realtimeCallAgent is the agent that reads and writes the live call's chat.
func (s *appServer) realtimeCallAgent() *Agent {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.realtimeAgent != nil {
		return s.realtimeAgent
	}
	return s.agent
}

// openRealtimeCallAgent gives the call its own journal for the visible chat.
// It opens a second agent only while another chat owns the shell agent.
func (s *appServer) openRealtimeCallAgent(target string) (*Agent, error) {
	src := s.agent
	if src == nil {
		return nil, fmt.Errorf("no agent")
	}
	if target == "" || target == strings.TrimSpace(src.Cfg.ThreadID) {
		return src, nil
	}
	if src.Client == nil {
		return nil, fmt.Errorf("no model client")
	}
	b := &Agent{
		Cfg:    src.Cfg,
		Client: &Client{APIKey: src.Client.APIKey, BaseURL: src.Client.BaseURL, HTTP: src.Client.HTTP, Parallel: src.Client.Parallel, Spend: src.Client.Spend, SessionID: src.Client.SessionID},
		Skills: src.Skills, MCP: src.MCP, Credentials: src.Credentials,
		SessionCtx: src.SessionCtx, Shares: src.Shares, Artifacts: src.Artifacts,
		ApprovalCh: make(chan bool, 1), dirs: src.dirTable(),
	}
	if err := b.attachThreadJournal(target); err != nil {
		return nil, err
	}
	if b.Client.Spend != nil {
		b.Client.Spend = agentSpendHook(b)
	}
	b.Emit = func(kind, text string) { s.emitFork(b, kind, text) }
	return b, nil
}

// detachRealtimeAgentLocked drops the call binding and returns the agent whose
// journal must be closed outside the lock. The shell agent keeps its journal.
func (s *appServer) detachRealtimeAgentLocked() *Agent {
	a := s.realtimeAgent
	s.realtimeAgent = nil
	s.realtimeThread = ""
	if a != nil && a != s.agent {
		return a
	}
	return nil
}

func (s *appServer) closeCallAgent(a *Agent) {
	if a != nil && a.Journal != nil {
		_ = a.Journal.Close()
	}
}

func (s *appServer) realtimeReady() bool {
	if s == nil || s.agent == nil {
		return false
	}
	_, _, err := s.agent.realtimeClient()
	return err == nil
}

// realtimeTranscriptionConfig selects the caller-transcription shape for the
// provider. OpenRouter forwards the GA object to providers with different
// rules: OpenAI wants gpt-transcribe, ElevenLabs and others want {}, and some
// models refuse non-null transcription.
func realtimeTranscriptionConfig(ep realtimeEndpoint) (mode, model string) {
	if ep.Kind != "openrouter" {
		return "model", realtimeTranscriptionModel
	}
	id := strings.ToLower(strings.TrimSpace(ep.Model))
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	switch {
	case strings.HasPrefix(id, "gpt-realtime"):
		return "model", "gpt-transcribe"
	case strings.HasPrefix(id, "realtime-v1"), strings.HasPrefix(id, "grok-voice"),
		strings.HasPrefix(id, "gemini-live"), strings.HasPrefix(id, "muse"):
		return "builtin", ""
	case strings.HasPrefix(id, "qwen"), strings.HasPrefix(id, "azure"),
		strings.HasPrefix(id, "fish"), strings.HasPrefix(id, "voxtral"):
		return "off", ""
	default:
		return "builtin", ""
	}
}

func realtimeTransport(ep realtimeEndpoint) string {
	if ep.Kind == "openrouter" {
		return "websocket"
	}
	return "webrtc"
}

func (s *appServer) handleRealtimeSession(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	s.mu.Lock()
	if s.realtimeOn {
		s.mu.Unlock()
		http.Error(w, "a call is already open", http.StatusConflict)
		return
	}
	target := s.realtimeTargetLocked()
	busy := s.realtimeTargetBusyLocked(target)
	old := s.detachRealtimeAgentLocked()
	s.mu.Unlock()
	s.closeCallAgent(old)
	if busy {
		http.Error(w, "finish the current run in this chat before calling", http.StatusConflict)
		return
	}
	callAgent, err := s.openRealtimeCallAgent(target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	_, ep, err := callAgent.realtimeClient()
	if err != nil {
		if callAgent != s.agent {
			s.closeCallAgent(callAgent)
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.mu.Lock()
	s.realtimeThread = target
	if callAgent != s.agent {
		s.realtimeAgent = callAgent
	}
	s.mu.Unlock()
	tools := realtimeToolList(callAgent)
	history := realtimeSeedFrom(callAgent.modelInput())
	transcriptionMode, transcriptionModel := realtimeTranscriptionConfig(ep)
	resp := map[string]any{
		"model":               ep.Model,
		"voice":               ep.Voice,
		"transcription":       transcriptionMode,
		"transcription_model": transcriptionModel,
		"transport":           realtimeTransport(ep),
		"instructions":        callAgent.realtimeInstructions(),
		"tools":               tools,
		"history":             history,
		"live":                ep.Live,
	}
	if ep.Kind == "openrouter" {
		// ElevenLabs maps server_vad to its semantic turn detection; OpenAI's
		// endpoint accepts it too. Direct OpenAI keeps semantic_vad below.
		resp["turn_detection"] = map[string]any{"type": "server_vad"}
	}
	if ep.Live {
		// GPT-Live uses client delegation: the live model handles speech and
		// asks this backend to run normal Keimling turns. It must receive the
		// Live session shape (session.start), not Realtime session.update.
		resp["instructions"] = callAgent.liveConversationInstructions()
		resp["tools"] = []map[string]any{}
		resp["history"] = []map[string]string{}
		resp["live_session"] = callAgent.liveSessionConfig(ep, false)
	}
	writeJSON(w, resp)
}

func (s *appServer) handleRealtimeSDP(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		SDP string `json:"sdp"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || strings.TrimSpace(body.SDP) == "" {
		http.Error(w, "sdp required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	target := s.realtimeThread
	if target == "" {
		target = s.realtimeTargetLocked()
	}
	busy := s.realtimeTargetBusyLocked(target)
	s.mu.Unlock()
	if busy {
		http.Error(w, "finish the current run in this chat before calling", http.StatusConflict)
		return
	}
	callAgent := s.realtimeCallAgent()
	if callAgent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	c, ep, err := callAgent.realtimeClient()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if ep.Kind == "openrouter" {
		http.Error(w, "OpenRouter realtime uses WebSocket", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var answer, liveSessionID string
	if ep.Live {
		answer, liveSessionID, err = createLiveWebRTCSession(ctx, c, callAgent.liveSessionConfig(ep, true), body.SDP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	} else {
		var secret string
		secret, err = mintRealtimeSecret(ctx, c, ep)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		answer, err = exchangeRealtimeSDP(ctx, c, secret, body.SDP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	s.mu.Lock()
	if s.realtimeCancel != nil {
		s.realtimeCancel()
	}
	callCtx, callCancel := context.WithCancel(context.Background())
	s.realtimeOn = true
	s.realtimeCtx = callCtx
	s.realtimeCancel = callCancel
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	out := map[string]any{"sdp": answer}
	if liveSessionID != "" {
		out["session_id"] = liveSessionID
	}
	if ep.Live {
		out["live"] = true
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (s *appServer) handleRealtimeEnd(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	s.endRealtimeCall()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *appServer) beginRealtimeCall() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.realtimeCancel != nil {
		s.realtimeCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.realtimeGen++
	s.realtimeOn = true
	s.realtimeCtx = ctx
	s.realtimeCancel = cancel
	return s.realtimeGen
}

// endRealtimeCallGen clears the call only when gen is still the active one.
func (s *appServer) endRealtimeCallGen(gen uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.realtimeGen != gen {
		s.mu.Unlock()
		return
	}
	cancel := s.realtimeCancel
	old := s.detachRealtimeAgentLocked()
	s.realtimeOn = false
	s.realtimeCtx = nil
	s.realtimeCancel = nil
	s.realtimeGen++
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.closeCallAgent(old)
}

func (s *appServer) endRealtimeCall() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.realtimeCancel
	old := s.detachRealtimeAgentLocked()
	s.realtimeOn = false
	s.realtimeCtx = nil
	s.realtimeCancel = nil
	s.realtimeGen++
	var closeOld *Agent
	if old != nil {
		if s.realtimeToolActive > 0 {
			// A background tool still writes its result into this journal.
			s.realtimeCloseAgents = append(s.realtimeCloseAgents, old)
		} else {
			closeOld = old
		}
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if closeOld != nil {
		s.closeCallAgent(closeOld)
	}
}

// realtimeToolContextLocked is the context for tool work started from a live
// call. Ending the call leaves it alone so a running delegate can still finish
// and record its answer; handleStop cancels and replaces it explicitly.
func (s *appServer) realtimeToolContextLocked() context.Context {
	if s.realtimeToolCtx == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.realtimeToolCtx = ctx
		s.realtimeToolCancel = cancel
	}
	return s.realtimeToolCtx
}

func (s *appServer) handleRealtimeLine(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	role := strings.ToLower(strings.TrimSpace(body.Role))
	text := strings.TrimSpace(body.Text)
	if text == "" || (role != "user" && role != "assistant") {
		http.Error(w, "role and text required", http.StatusBadRequest)
		return
	}
	var item any
	if role == "user" {
		item = map[string]any{"role": "user", "content": text}
	} else {
		item = map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}
	}
	if err := s.realtimeCallAgent().add(item); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.noteCallThreadTitle()
	writeJSON(w, map[string]bool{"ok": true})
}

func realtimeArgs(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "{}"
	}
	if strings.HasPrefix(s, "\"") {
		var inner string
		if json.Unmarshal(raw, &inner) == nil && strings.TrimSpace(inner) != "" {
			return inner
		}
	}
	return s
}

func toolOutputFor(history []json.RawMessage, callID string) string {
	for i := len(history) - 1; i >= 0; i-- {
		var item struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
			Output string `json:"output"`
		}
		if json.Unmarshal(history[i], &item) != nil {
			continue
		}
		if item.Type == "function_call_output" && item.CallID == callID {
			return item.Output
		}
	}
	return ""
}

// realtimeCallKey marks the context of a tool call that came out of a live
// realtime session. The user is on voice there, so a tool that needs a human
// decision must not wait for an approval prompt.
type realtimeCallKey struct{}

func withRealtimeCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, realtimeCallKey{}, true)
}

func inRealtimeCall(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	on, _ := ctx.Value(realtimeCallKey{}).(bool)
	return on
}

func (a *Agent) runRealtimeTool(ctx context.Context, name, callID, args string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("no agent")
	}
	ctx = withRealtimeCall(ctx)
	name = strings.TrimSpace(name)
	callID = strings.TrimSpace(callID)
	if name == "" || callID == "" {
		return "", fmt.Errorf("name and call_id required")
	}
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	if name == "stay_silent" {
		if err := a.add(map[string]any{"type": "function_call", "name": name, "call_id": callID, "arguments": args}); err != nil {
			return "", err
		}
		if err := a.add(map[string]any{"type": "function_call_output", "call_id": callID, "output": "silent: stay quiet this turn. Say nothing until a background result arrives."}); err != nil {
			return "", err
		}
		return "silent", nil
	}
	item := Item{Type: "function_call", Name: name, CallID: callID, Arguments: args}
	if err := a.add(map[string]any{"type": "function_call", "name": name, "call_id": callID, "arguments": args}); err != nil {
		return "", err
	}
	err := a.handleFunctionCall(ctx, "", nil, item)
	if out := toolOutputFor(a.History, callID); out != "" {
		return out, err
	}
	if err != nil {
		_ = a.add(map[string]any{"type": "function_call_output", "call_id": callID, "output": "INTERRUPTED: " + err.Error(), "ok": false})
		return "", err
	}
	return "", fmt.Errorf("tool returned no output")
}

func (s *appServer) handleRealtimeTool(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	if s.agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	if !s.realtimeCallOpen() {
		http.Error(w, "no live call", http.StatusConflict)
		return
	}
	var body struct {
		Name      string          `json:"name"`
		CallID    string          `json:"call_id"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if !decodeJSONBody(w, r, &body, 1<<20) {
		return
	}
	agent := s.realtimeCallAgent()
	s.mu.Lock()
	ctx := s.realtimeToolContextLocked()
	s.realtimeToolActive++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.realtimeToolActive--
		var closing []*Agent
		if s.realtimeToolActive == 0 && len(s.realtimeCloseAgents) > 0 {
			closing = s.realtimeCloseAgents
			s.realtimeCloseAgents = nil
		}
		s.mu.Unlock()
		for _, a := range closing {
			s.closeCallAgent(a)
		}
	}()
	out, err := agent.runRealtimeTool(ctx, body.Name, body.CallID, realtimeArgs(body.Arguments))
	if err != nil && out == "" {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"output": out})
}

func (s *appServer) injectRealtimeWake(text, threadID string) bool {
	if s == nil || s.agent == nil || strings.TrimSpace(text) == "" {
		return false
	}
	s.mu.Lock()
	callThread := s.realtimeThread
	s.mu.Unlock()
	if callThread != "" && threadID != "" && callThread != threadID {
		return false
	}
	agent := s.realtimeCallAgent()
	if agent == nil {
		return false
	}
	if err := agent.addRuntimeSnapshot(); err != nil {
		return false
	}
	if err := agent.add(map[string]any{"role": "user", "content": text}); err != nil {
		return false
	}
	threadID = agent.Cfg.ThreadID
	s.broadcastWakeMessage(text, threadID)
	s.hub.Broadcast("realtime_inject", map[string]string{"text": text, "thread_id": threadID})
	return true
}
