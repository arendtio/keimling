package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Wire formats Keimling can speak. The configured base URL decides, so a
// provider profile only pastes the endpoint its vendor documents: an
// ".../anthropic/v1" URL talks Messages, ".../google/v1beta" talks Gemini, a
// URL ending in "/chat/completions" talks Chat Completions, a URL ending in
// "/decisions" or "/systemone" talks a decision model (approval review only),
// anything else is the OpenAI Responses API Keimling was built on.
const (
	apiResponses       = "responses"
	apiChatCompletions = "chat-completions"
	apiMessages        = "messages"
	apiGemini          = "gemini"
	apiDecisions       = "decisions"
	apiSystemOne       = "systemone"
)

// A side task names a model, and that model may sit on any wire format. Its
// caller resolves the client with modelClient and then reaches the family
// through respondFamily or oneShot, never by posting a Responses request at the
// process base URL. transcription is the one exception: the vendor's own
// /audio/transcriptions endpoint, chosen by the voice provider profile.
func apiFamily(baseURL string) string {
	u := strings.ToLower(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	switch {
	case strings.Contains(u, "anthropic"), strings.HasSuffix(u, "/messages"):
		return apiMessages
	case strings.Contains(u, "google"), strings.Contains(u, "generativelanguage"):
		return apiGemini
	case strings.HasSuffix(u, "/decisions"):
		return apiDecisions
	case strings.HasSuffix(u, "/systemone"):
		return apiSystemOne
	case strings.HasSuffix(u, "/chat/completions"), strings.HasSuffix(u, "/completions"):
		return apiChatCompletions
	}
	return apiResponses
}

// isDecisionFamily reports whether a base URL selects a decision route.
func isDecisionFamily(baseURL string) bool {
	f := apiFamily(baseURL)
	return f == apiDecisions || f == apiSystemOne
}

// decisionEndpoint is the full URL for a decision request. A base URL that
// already names the route keeps it; a plain provider root gets LiteLLM's
// unified /decisions route appended.
func decisionEndpoint(baseURL string) (string, string) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	family := apiFamily(base)
	if family == apiDecisions || family == apiSystemOne {
		return base, family
	}
	if base == "" {
		base = defaultBaseURL
	}
	return base + "/decisions", apiDecisions
}

// apiEndpoint is the full request URL for one model.
func (c *Client) apiEndpoint(model string) string {
	switch apiFamily(c.BaseURL) {
	case apiMessages:
		if strings.HasSuffix(strings.TrimRight(c.BaseURL, "/"), "/messages") {
			return strings.TrimRight(c.BaseURL, "/")
		}
		return c.endpoint("messages")
	case apiGemini:
		base := strings.TrimRight(c.BaseURL, "/")
		if i := strings.LastIndex(base, "/models/"); i >= 0 {
			base = base[:i]
		}
		return base + "/models/" + model + ":streamGenerateContent?alt=sse"
	case apiChatCompletions:
		if strings.HasSuffix(strings.TrimRight(c.BaseURL, "/"), "/chat/completions") {
			return strings.TrimRight(c.BaseURL, "/")
		}
		return c.endpoint("chat/completions")
	case apiDecisions:
		if strings.HasSuffix(strings.TrimRight(c.BaseURL, "/"), "/decisions") {
			return strings.TrimRight(c.BaseURL, "/")
		}
		return c.endpoint("decisions")
	case apiSystemOne:
		if strings.HasSuffix(strings.TrimRight(c.BaseURL, "/"), "/systemone") {
			return strings.TrimRight(c.BaseURL, "/")
		}
		return c.endpoint("systemone")
	}
	return c.endpoint("responses")
}

// apiAuth sets the headers the family's vendor expects. Every family takes the
// same bearer token; Anthropic's own API also wants its version header.
func (c *Client) apiAuth(req *http.Request, family string) {
	c.authorize(req)
	req.Header.Set("Content-Type", "application/json")
	if family == apiMessages {
		req.Header.Set("anthropic-version", "2023-06-01")
		if strings.HasSuffix(strings.ToLower(req.URL.Hostname()), "anthropic.com") {
			req.Header.Set("x-api-key", c.APIKey)
		}
	}
}

// openChatAPI sends one request and hands back the open response so streaming
// answers stay live. The body is never mutated between retries.
func (c *Client) openChatAPI(ctx context.Context, url string, body []byte, family string) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt <= 3; attempt++ {
		request, e := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(body)))
		if e != nil {
			return nil, e
		}
		c.apiAuth(request, family)
		streamHTTP := *c.HTTP
		streamHTTP.Timeout = 0
		fireSendHook(ctx)
		res, e := streamHTTP.Do(request)
		if e == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = e
		if !retryableNetworkError(e) || attempt == 3 {
			return nil, lastErr
		}
		delay := time.Second * time.Duration(1<<attempt)
		fmt.Printf("\nAPI: transient error; retry %d/3 in %s\n", attempt+1, delay)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, lastErr
}

// sseEvents walks a text/event-stream body and hands each event's joined data
// lines to consume.
func sseEvents(r io.Reader, consume func(event, payload string) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16<<20)
	var eventName string
	var dataLines []string
	flush := func() error {
		defer func() { eventName = "" }()
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = nil
		return consume(eventName, payload)
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}

// chatReadAnswer drains a non-streaming answer or the error text.
func chatReadAnswer(res *http.Response, family string) ([]byte, error) {
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		return data, chatStatusError(family, res.StatusCode, data)
	}
	return data, nil
}

// chatPart is one content part, stripped to what the non-Responses formats need.
type chatPart struct {
	Text        string
	ImageMIME   string
	ImageData   string
	ImageURL    string
	AudioFormat string
	AudioData   string
}

type chatCall struct {
	ID        string
	Name      string
	Arguments string
	// Signature is the provider's opaque continuation token for this call
	// (Gemini's thoughtSignature). It is replayed with the call.
	Signature string
}

type chatResult struct {
	CallID string
	Name   string
	Output string
}

// chatTurn is one message. Tool calls stay on the assistant turn that produced
// them and tool results travel as their own user turn, which is what Messages
// and Gemini require.
type chatTurn struct {
	Role    string // user | assistant
	Text    string
	Parts   []chatPart
	Calls   []chatCall
	Results []chatResult
	IsTool  bool
}

// historyTurns converts normalized history into a system prompt plus turns.
// Consecutive assistant items share a turn, so text plus tool calls stay in one
// message.
func historyTurns(history []json.RawMessage) (string, []chatTurn, error) {
	signatures := callSignatures(history)
	input, err := normalizeResponseInput(history)
	if err != nil {
		return "", nil, err
	}
	var system []string
	var turns []chatTurn
	callNames := map[string]string{}
	open := func(role string) *chatTurn {
		if n := len(turns); n > 0 && turns[n-1].Role == role && !turns[n-1].IsTool {
			return &turns[n-1]
		}
		turns = append(turns, chatTurn{Role: role})
		return &turns[len(turns)-1]
	}
	for _, raw := range input {
		var item struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
			Name    string          `json:"name"`
			CallID  string          `json:"call_id"`
			Args    string          `json:"arguments"`
			Output  json.RawMessage `json:"output"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return "", nil, fmt.Errorf("history item: %w", err)
		}
		switch item.Type {
		case "", "message":
			parts, text, err := chatParts(item.Content)
			if err != nil {
				return "", nil, err
			}
			if role := strings.ToLower(strings.TrimSpace(item.Role)); role == "developer" || role == "system" {
				if text != "" {
					system = append(system, text)
				}
				continue
			}
			role := "user"
			if strings.EqualFold(item.Role, "assistant") {
				role = "assistant"
			}
			t := open(role)
			t.Parts = append(t.Parts, parts...)
			if text != "" {
				if t.Text != "" {
					t.Text += "\n"
				}
				t.Text += text
			}
		case "function_call":
			t := open("assistant")
			callNames[item.CallID] = item.Name
			t.Calls = append(t.Calls, chatCall{ID: item.CallID, Name: item.Name, Arguments: item.Args, Signature: signatures[item.CallID]})
		case "function_call_output":
			var out string
			if json.Unmarshal(item.Output, &out) != nil {
				out = string(item.Output)
			}
			turns = append(turns, chatTurn{Role: "user", IsTool: true, Results: []chatResult{{CallID: item.CallID, Name: callNames[item.CallID], Output: out}}})
		}
	}
	kept := turns[:0]
	for _, turn := range turns {
		if turn.Text == "" && len(turn.Parts) == 0 && len(turn.Calls) == 0 && len(turn.Results) == 0 {
			continue
		}
		kept = append(kept, turn)
	}
	return strings.Join(system, "\n\n"), kept, nil
}

// callSignatures reads the opaque per-call tokens stored beside a history
// function call. Normalization strips them from the wire body, so Gemini reads
// them from the journal item instead.
func callSignatures(history []json.RawMessage) map[string]string {
	out := map[string]string{}
	for _, raw := range history {
		var item struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Signature string `json:"thought_signature"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Type != "function_call" || item.CallID == "" || item.Signature == "" {
			continue
		}
		out[item.CallID] = item.Signature
	}
	return out
}

// chatParts reads a content value that is either a string or a part array.
// Images arrive as data URLs, which every family can embed as base64.
func chatParts(raw json.RawMessage) ([]chatPart, string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, "", nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, "", err
		}
		return nil, s, nil
	}
	var rows []struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		ImageURL   string `json:"image_url"`
		InputAudio *struct {
			Data   string `json:"data"`
			Format string `json:"format"`
		} `json:"input_audio"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, "", err
	}
	var parts []chatPart
	var texts []string
	for _, row := range rows {
		switch row.Type {
		case "input_text", "output_text", "text":
			if row.Text != "" {
				texts = append(texts, row.Text)
			}
		case "input_audio":
			if row.InputAudio != nil && row.InputAudio.Data != "" {
				parts = append(parts, chatPart{AudioFormat: row.InputAudio.Format, AudioData: row.InputAudio.Data})
			}
		case "input_image":
			p := chatPart{ImageURL: row.ImageURL}
			if mime, data, ok := splitDataURL(row.ImageURL); ok {
				p.ImageMIME, p.ImageData, p.ImageURL = mime, data, ""
			}
			if p.ImageData != "" || p.ImageURL != "" {
				parts = append(parts, p)
			}
		}
	}
	return parts, strings.Join(texts, "\n"), nil
}

func splitDataURL(u string) (mime, data string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(u, "data:")
	i := strings.Index(rest, ";base64,")
	if i < 0 {
		return "", "", false
	}
	return rest[:i], rest[i+len(";base64,"):], true
}

func chatMessageItem(text string) map[string]any {
	return map[string]any{
		"type":    "message",
		"role":    "assistant",
		"content": []map[string]any{{"type": "output_text", "text": text}},
	}
}

func chatCallItem(callID, name, args, signature string) map[string]any {
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	item := map[string]any{"type": "function_call", "call_id": callID, "name": name, "arguments": args}
	if signature != "" {
		item["thought_signature"] = signature
	}
	return item
}

func newCallID() string {
	return newStampedID("call")
}

// streamProgress reports streamed rune counts for the GUI throughput meter.
func (c *Client) streamProgress(start time.Time, s, kind string) {
	if n := len([]rune(s)); n > 0 && c.StreamProgress != nil {
		c.StreamProgress(n, time.Since(start), kind)
	}
}

// finishChatResponse assembles the Response the agent commits for transports
// that only know input/output token counts.
func (c *Client) finishChatResponse(model, text string, calls []chatCall, inTokens, outTokens int64, streamed bool) Response {
	return c.finishChatResponseWithUsage(model, text, calls, usageInfo{
		Requests: 1, InputTokens: inTokens, OutputTokens: outTokens,
	}, streamed)
}

// finishChatResponseWithUsage assembles the Response and accounts the detailed
// usage of one completed response.
func (c *Client) finishChatResponseWithUsage(model, text string, calls []chatCall, u usageInfo, streamed bool) Response {
	out := Response{Status: "completed", StreamedText: streamed}
	if strings.TrimSpace(text) != "" {
		b, _ := json.Marshal(chatMessageItem(text))
		out.Output = append(out.Output, b)
	}
	for _, call := range calls {
		id := call.ID
		if id == "" {
			id = newCallID()
		}
		b, _ := json.Marshal(chatCallItem(id, call.Name, call.Arguments, call.Signature))
		out.Output = append(out.Output, b)
	}
	if u.Requests == 0 {
		u.Requests = 1
	}
	out.Usage.InputTokens = u.InputTokens
	out.Usage.OutputTokens = u.OutputTokens
	out.Usage.InputDetails.CachedTokens = u.CachedReadTokens
	out.Usage.InputDetails.CacheWriteTokens = u.CacheWriteTokens + u.CacheWrite1hTokens
	out.Usage.InputDetails.AudioTokens = u.AudioInputTokens
	out.Usage.InputDetails.ImageTokens = u.ImageInputTokens
	out.Usage.OutputDetails.ReasoningTokens = u.ReasoningTokens
	out.Usage.OutputDetails.AudioTokens = u.AudioOutputTokens
	out.Usage.OutputDetails.ImageTokens = u.ImageOutputTokens
	out.Usage.ServerToolUseDetails.WebSearchRequests = u.WebSearchRequests
	if u.ProviderCostUSD != nil {
		cost := *u.ProviderCostUSD
		out.Usage.Cost = &cost
	}
	c.accountUsage("chat", model, u)
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		c.LastMainUsage = MainUsage{Available: true, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CachedReadTokens, ReasoningTokens: u.ReasoningTokens}
	}
	return out
}

// responseText is the visible text of a finished answer.
func responseText(resp Response) string {
	var parts []string
	for _, raw := range resp.Output {
		var item Item
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" && part.Text != "" {
				parts = append(parts, part.Text)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// respondFamily sends one request in the wire format the endpoint documents,
// and asks once more when the stream closes before any delta: nothing reached
// the caller, so the same request is safe to repeat.
func (c *Client) respondFamily(ctx context.Context, model, instructions string, history []json.RawMessage, tools []map[string]any) (Response, error) {
	family := apiFamily(c.BaseURL)
	call := func() (Response, error) {
		switch family {
		case apiChatCompletions:
			return c.respondChatCompletions(ctx, model, instructions, history, tools)
		case apiMessages:
			return c.respondMessages(ctx, model, instructions, history, tools)
		case apiGemini:
			return c.respondGemini(ctx, model, instructions, history, tools)
		}
		return Response{}, fmt.Errorf("unsupported endpoint for this request")
	}
	out, err := call()
	if emptyStreamAnswer(err) {
		fmt.Printf("\nAPI: %s stream ended without content; retrying once\n", family)
		out, err = call()
	}
	return out, err
}

// oneShot asks one model one instruction on whichever wire format its endpoint
// speaks, so side tasks work off the chat path. content is a string, or content
// parts such as text plus an image.
// shortcut: a foreign endpoint sees the instruction and content only; no token
// ceiling, reasoning effort, or strict JSON response format is passed, because
// the three formats spell those differently; upgrade by giving each format a
// structured-answer field when a side task needs one.
func (c *Client) oneShot(ctx context.Context, model, instructions string, content any) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		// The family transports clear the HTTP timeout for long streams, so a
		// side task needs its own bound.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
	}
	history := []json.RawMessage{mustRaw(map[string]any{"type": "message", "role": "user", "content": content})}
	resp, err := c.respondFamily(ctx, model, instructions, history, nil)
	if err != nil {
		return "", err
	}
	text := responseText(resp)
	if text == "" {
		return "", fmt.Errorf("no text in the answer")
	}
	return text, nil
}

func mustRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// emptyStreamAnswer reports a provider stream that closed before any delta.
// No text and no tool call reached the caller, so the same request may be sent
// once more.
func emptyStreamAnswer(err error) bool {
	return err != nil && strings.HasSuffix(err.Error(), "stream ended without content")
}

// jsonObjectText cuts a model answer down to the JSON object it contains, so a
// chat model that wraps its answer in prose or a code fence still parses.
func jsonObjectText(s string) string {
	s = strings.TrimSpace(s)
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
}

func chatStatusError(family string, status int, data []byte) error {
	return fmt.Errorf("%s API HTTP %d: %s", family, status, truncate(string(data), 1000))
}
