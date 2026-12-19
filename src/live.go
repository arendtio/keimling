package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GPT-Live uses its own Live API (POST /v1/live/sessions and
// wss://.../live/sessions) instead of the classic Realtime API. The voice
// model handles the spoken conversation and delegates work to the client
// backend, which is Keimling's normal agent loop.
func isLiveModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-live")
}

func (a *Agent) liveConversationInstructions() string {
	text := "You are the voice of a desktop assistant in a live conversation. The user hears your speech; the same words can appear as captions. Keep spoken replies short and natural, in the user's language. " +
		"Never claim that you clicked, typed, opened something, or inspected the screen yourself. For any request that needs the screen, workspace files, tools, actions, or deeper reasoning, delegate it to the client backend. " +
		"The backend runs the normal Keimling agent and sees the latest shared screen frame. When its result arrives, report the useful outcome aloud. Ask a short clarifying question only when needed."
	if len(latestScreenJPEG()) > 0 {
		text += " The user's screen is currently shared with the backend; you do not see the live video yourself."
	}
	return text
}

func liveSessionInput(history []map[string]string) []map[string]any {
	out := make([]map[string]any, 0, len(history))
	for _, row := range history {
		if row == nil {
			continue
		}
		text := strings.TrimSpace(row["text"])
		if text == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(row["role"]))
		// realtimeSeedFrom flattens tool calls/results into text rows. They are
		// not part of the spoken conversation; keep them out of GPT-Live's
		// history seed so the voice model does not treat them as dialogue.
		if role == "assistant" && strings.HasPrefix(text, "Function call ") {
			continue
		}
		if role == "user" && strings.HasPrefix(text, "Tool result: ") {
			continue
		}
		switch role {
		case "user":
			out = append(out, map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"type": "input_text", "text": text}},
			})
		case "assistant":
			out = append(out, map[string]any{
				"type": "message", "role": "assistant",
				"content": []map[string]any{{"type": "output_text", "text": text}},
			})
		}
	}
	return out
}

// liveSessionConfig is sent as session.start over the primary WebSocket or as
// the session field of POST /v1/live/sessions for WebRTC. With client
// delegation GPT-Live asks this application to do backend work; Keimling runs
// its regular chat agent (with screen frame injection and all tools) and sends
// the result back with session.commentary.append.
func (a *Agent) liveSessionConfig(ep realtimeEndpoint, webrtc bool) map[string]any {
	cfg := map[string]any{
		"model":            ep.Model,
		"instructions":     a.liveConversationInstructions(),
		"speech_eagerness": "medium",
		"delegation":       map[string]any{"type": "client"},
	}
	audio := map[string]any{
		"output": map[string]any{"voice": ep.Voice},
	}
	if !webrtc {
		// WebRTC negotiates its audio format through SDP. On the primary
		// WebSocket, choose the same 24 kHz mono PCM16 format as the speaker
		// pipe.
		audio["format"] = map[string]any{"type": "audio/pcm", "rate": 24000}
	}
	cfg["audio"] = audio
	if input := liveSessionInput(realtimeSeedFrom(a.modelInput())); len(input) > 0 {
		cfg["input"] = input
	}
	return cfg
}

func liveWebSocketURL(base string) (string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = defaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("live websocket needs an http or https provider")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/live/sessions"
	u.RawQuery = ""
	return u.String(), nil
}

func createLiveWebRTCSession(ctx context.Context, c *Client, session map[string]any, offer string) (string, string, error) {
	if c == nil || c.HTTP == nil {
		return "", "", fmt.Errorf("no live client")
	}
	payload := map[string]any{
		"session": session,
		"transport": map[string]any{
			"type": "webrtc",
			"sdp":  offer,
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("live/sessions"), bytes.NewReader(b))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return "", "", realtimeHTTPError("live session", body)
	}
	var out struct {
		SDP     string `json:"sdp"`
		Answer  string `json:"answer"`
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
		Transport struct {
			SDP    string `json:"sdp"`
			Answer string `json:"answer"`
		} `json:"transport"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", "", fmt.Errorf("live session response is not json")
	}
	answer := out.Transport.SDP
	if strings.TrimSpace(answer) == "" {
		answer = out.Transport.Answer
	}
	if strings.TrimSpace(answer) == "" {
		answer = out.SDP
	}
	if strings.TrimSpace(answer) == "" {
		answer = out.Answer
	}
	if strings.TrimSpace(answer) == "" {
		return "", "", fmt.Errorf("live session returned an empty answer")
	}
	return answer, strings.TrimSpace(out.Session.ID), nil
}

func liveHistoryLen(a *Agent) int {
	if a == nil {
		return 0
	}
	if a.Journal != nil {
		return len(a.Journal.History)
	}
	return len(a.History)
}

func liveHistoryItems(a *Agent) []json.RawMessage {
	if a == nil {
		return nil
	}
	if a.Journal != nil {
		return a.Journal.History
	}
	return a.History
}

// liveAssistantAfter returns the last assistant text message added during a
// run. Tool calls and notices are skipped.
func liveAssistantAfter(a *Agent, before int) string {
	hist := liveHistoryItems(a)
	if before < 0 || before > len(hist) {
		before = 0
	}
	for i := len(hist) - 1; i >= before; i-- {
		var item struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(hist[i], &item) != nil {
			continue
		}
		if item.Type != "message" || strings.ToLower(strings.TrimSpace(item.Role)) != "assistant" {
			continue
		}
		var b strings.Builder
		for _, part := range item.Content {
			if strings.TrimSpace(part.Text) != "" {
				b.WriteString(part.Text)
			}
		}
		if text := strings.TrimSpace(b.String()); text != "" {
			return text
		}
	}
	return ""
}

// liveSpeechSummary keeps a commentary append well inside the 500-token
// limit. The full reply stays in the chat journal; GPT-Live paraphrases what
// it receives here for speech.
func liveSpeechSummary(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	const limit = 1400 // runes; safe under the 500-token cap for common languages
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	cut := string(r[:limit])
	if i := strings.LastIndexAny(cut, ".!?。！？\n"); i > limit/2 {
		return strings.TrimSpace(cut[:i+1]) + " …"
	}
	return strings.TrimSpace(cut) + " …"
}

func (s *appServer) handleLiveDelegate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
		DelegationID string `json:"delegation_id"`
		Text         string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(body.Text)
	agent := s.realtimeCallAgent()
	if agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}
	if text == "" {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	c, ep, err := agent.realtimeClient()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	_ = c
	if !ep.Live {
		http.Error(w, "live delegation is only for GPT-Live models", http.StatusConflict)
		return
	}

	s.liveDelegateMu.Lock()
	defer s.liveDelegateMu.Unlock()
	if !s.realtimeCallOpen() {
		http.Error(w, "no live call", http.StatusConflict)
		return
	}
	// Re-fetch the call agent after waiting: a hang-up may have changed it.
	agent = s.realtimeCallAgent()
	if agent == nil {
		http.Error(w, "no agent", http.StatusServiceUnavailable)
		return
	}

	// The backend agent's journal already carries earlier turns. Keeping the
	// spoken context out of the user message avoids huge duplicated user
	// bubbles in the chat transcript while normal agent streaming stays in
	// order.
	if threadID := strings.TrimSpace(agent.Cfg.ThreadID); threadID != "" {
		s.hub.Broadcast("message", map[string]any{"role": "user", "text": text, "thread_id": threadID})
	}
	message := text

	s.mu.Lock()
	callCtx := s.realtimeCtx
	s.mu.Unlock()
	base := r.Context()
	if callCtx != nil {
		var cancel context.CancelFunc
		base, cancel = context.WithCancel(base)
		defer cancel()
		go func() {
			select {
			case <-callCtx.Done():
				cancel()
			case <-base.Done():
			}
		}()
	}
	ctx, cancel := context.WithTimeout(withRealtimeCall(base), 15*time.Minute)
	defer cancel()

	before := liveHistoryLen(agent)
	runErr := agent.Run(ctx, message, nil)
	output := liveAssistantAfter(agent, before)
	if runErr != nil && output == "" {
		if ctx.Err() != nil {
			output = "The task was cancelled before it finished."
		} else {
			output = "The task failed: " + truncate(runErr.Error(), 500)
		}
	}
	if strings.TrimSpace(output) == "" {
		output = "Done."
	}
	output = liveSpeechSummary(output)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"delegation_id": strings.TrimSpace(body.DelegationID),
		"output":        output,
	})
}
