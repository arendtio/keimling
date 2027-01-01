package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// respondGemini speaks the Google generateContent format, which the Gemini
// models require. The model name travels in the URL, not the body.
func (c *Client) respondGemini(ctx context.Context, model, instructions string, history []json.RawMessage, tools []map[string]any) (Response, error) {
	system, turns, err := historyTurns(history)
	if err != nil {
		return Response{}, err
	}
	body := map[string]any{"contents": geminiContents(turns)}
	if s := strings.TrimSpace(strings.TrimSpace(instructions) + "\n\n" + system); s != "" {
		body["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": s}}}
	}
	if len(tools) > 0 {
		body["tools"] = []map[string]any{{"functionDeclarations": geminiTools(tools)}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return Response{}, err
	}
	c.builtChatBody = append([]byte(nil), b...)
	res, err := c.openChatAPI(ctx, c.apiEndpoint(model), b, apiGemini)
	if err != nil {
		return Response{}, err
	}
	if res.StatusCode/100 == 2 && strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		defer res.Body.Close()
		out, err := c.readGeminiStream(model, res.Body)
		if err != nil && !emptyStreamAnswer(err) {
			// Text may already have streamed to the user; do not repeat the call.
			return Response{}, &nonRetryableError{err}
		}
		return out, err
	}
	data, err := chatReadAnswer(res, apiGemini)
	if err != nil {
		return Response{}, err
	}
	return c.geminiJSON(model, data)
}

// geminiTools drops schema keywords Gemini rejects. additionalProperties and
// strict come from Keimling's OpenAI tool definitions.
func geminiTools(tools []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		out = append(out, map[string]any{
			"name":        tool["name"],
			"description": tool["description"],
			"parameters":  geminiSchema(tool["parameters"]),
		})
	}
	return out
}

func geminiSchema(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		nullable := false
		for key, value := range typed {
			switch key {
			case "additionalProperties", "strict", "anyOf", "oneOf", "allOf":
				continue
			case "type":
				// JSON Schema unions such as ["array","null"] are not valid
				// Gemini schemas: one type plus nullable keeps the meaning.
				typ, isNullable := geminiType(value)
				nullable = nullable || isNullable
				out[key] = typ
			case "properties":
				props := map[string]any{}
				if m, ok := value.(map[string]any); ok {
					for name, sub := range m {
						props[name] = geminiSchema(sub)
					}
				}
				out[key] = props
			case "items":
				out[key] = geminiSchema(value)
			default:
				out[key] = value
			}
		}
		if nullable {
			out["nullable"] = true
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, geminiSchema(item))
		}
		return out
	}
	return v
}

// geminiType picks the one type Gemini accepts from a schema type value and
// reports whether null was one of the alternatives.
func geminiType(v any) (any, bool) {
	if s, ok := v.(string); ok {
		return s, false
	}
	list, ok := v.([]any)
	if !ok {
		return v, false
	}
	var first any
	nullable := false
	for _, item := range list {
		if name, _ := item.(string); name == "null" {
			nullable = true
			continue
		}
		if first == nil {
			first = item
		}
	}
	if first == nil {
		return "string", nullable
	}
	return first, nullable
}

func geminiContents(turns []chatTurn) []map[string]any {
	out := make([]map[string]any, 0, len(turns))
	for _, turn := range turns {
		switch {
		case len(turn.Results) > 0:
			parts := make([]map[string]any, 0, len(turn.Results))
			for _, res := range turn.Results {
				name := res.Name
				if name == "" {
					name = res.CallID
				}
				parts = append(parts, map[string]any{
					"functionResponse": map[string]any{"name": name, "response": map[string]any{"output": res.Output}},
				})
			}
			out = append(out, map[string]any{"role": "user", "parts": parts})
		default:
			role := "user"
			if turn.Role == "assistant" {
				role = "model"
			}
			parts := make([]map[string]any, 0, len(turn.Calls)+len(turn.Parts)+1)
			if turn.Text != "" {
				parts = append(parts, map[string]any{"text": turn.Text})
			}
			for _, p := range turn.Parts {
				if p.AudioData != "" {
					mime := "audio/mpeg"
					if p.AudioFormat == "wav" {
						mime = "audio/wav"
					}
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": p.AudioData}})
					continue
				}
				if p.ImageData != "" {
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": p.ImageMIME, "data": p.ImageData}})
				}
			}
			for _, call := range turn.Calls {
				args := map[string]any{}
				if strings.TrimSpace(call.Arguments) != "" {
					_ = json.Unmarshal([]byte(call.Arguments), &args)
				}
				part := map[string]any{"functionCall": map[string]any{"name": call.Name, "args": args}}
				// Gemini requires a thought signature per call. A call recorded
				// before signatures were kept replays with the documented
				// placeholder, which bypasses validation for that part.
				if call.Signature != "" {
					part["thoughtSignature"] = call.Signature
				} else {
					part["thoughtSignature"] = "skip_thought_signature_validator"
				}
				parts = append(parts, part)
			}
			if len(parts) == 0 {
				parts = append(parts, map[string]any{"text": ""})
			}
			out = append(out, map[string]any{"role": role, "parts": parts})
		}
	}
	return out
}

// geminiChunk is one streamed GenerateContentResponse.
type geminiChunk struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text         string `json:"text"`
				Thought      bool   `json:"thought"`
				FunctionCall *struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
				ThoughtSignature string `json:"thoughtSignature"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *geminiUsageMetadata `json:"usageMetadata"`
	Error         *struct {
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

func (c *Client) readGeminiStream(model string, r io.Reader) (Response, error) {
	start := time.Now()
	var text, thinking strings.Builder
	var calls []chatCall
	var usage usageInfo
	visible := false
	err := sseEvents(r, func(event, payload string) error {
		if strings.TrimSpace(payload) == "" {
			return nil
		}
		var chunk geminiChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return fmt.Errorf("invalid Gemini SSE event: %w", err)
		}
		if err := c.consumeGeminiChunkWithUsage(&chunk, &text, &thinking, &calls, &usage, &visible, start); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return Response{}, err
	}
	if text.Len() == 0 && len(calls) == 0 {
		return Response{}, fmt.Errorf("Gemini stream ended without content")
	}
	return c.finishChatResponseWithUsage(model, text.String(), calls, usage, visible), nil
}

func (c *Client) consumeGeminiChunkWithUsage(chunk *geminiChunk, text, thinking *strings.Builder, calls *[]chatCall, usage *usageInfo, visible *bool, start time.Time) error {
	if chunk.Error != nil {
		return fmt.Errorf("Gemini API error: %s", truncate(chunk.Error.Status+": "+chunk.Error.Message, 800))
	}
	if chunk.UsageMetadata != nil {
		*usage = geminiUsageToUsage(*chunk.UsageMetadata)
	}
	for _, cand := range chunk.Candidates {
		for _, part := range cand.Content.Parts {
			if part.FunctionCall != nil {
				args := "{}"
				if len(part.FunctionCall.Args) > 0 {
					args = string(part.FunctionCall.Args)
				}
				*calls = append(*calls, chatCall{Name: part.FunctionCall.Name, Arguments: args, Signature: part.ThoughtSignature})
				c.streamProgress(start, args, "tool")
				continue
			}
			if part.Text == "" {
				continue
			}
			if part.Thought {
				thinking.WriteString(part.Text)
				if c.StreamThinking != nil {
					c.StreamThinking(part.Text)
				}
				c.streamProgress(start, part.Text, "thinking")
				continue
			}
			*visible = true
			text.WriteString(part.Text)
			if c.StreamText != nil {
				c.StreamText(part.Text)
			}
			c.streamProgress(start, part.Text, "text")
		}
	}
	return nil
}

// consumeGeminiChunk is the token-only compatibility entry point.
func (c *Client) consumeGeminiChunk(chunk *geminiChunk, text, thinking *strings.Builder, calls *[]chatCall, inTokens, outTokens *int64, visible *bool, start time.Time) error {
	var u usageInfo
	if err := c.consumeGeminiChunkWithUsage(chunk, text, thinking, calls, &u, visible, start); err != nil {
		return err
	}
	if inTokens != nil {
		*inTokens = u.InputTokens
	}
	if outTokens != nil {
		*outTokens = u.OutputTokens
	}
	return nil
}

func (c *Client) geminiJSON(model string, data []byte) (Response, error) {
	// Without ?alt=sse Gemini answers a stream as a JSON array of chunks.
	if trimmed := strings.TrimSpace(string(data)); strings.HasPrefix(trimmed, "[") {
		var chunks []geminiChunk
		if err := json.Unmarshal([]byte(trimmed), &chunks); err != nil {
			return Response{}, fmt.Errorf("invalid Gemini answer: %w", err)
		}
		var text, thinking strings.Builder
		var calls []chatCall
		var usage usageInfo
		visible := false
		for i := range chunks {
			if err := c.consumeGeminiChunkWithUsage(&chunks[i], &text, &thinking, &calls, &usage, &visible, time.Now()); err != nil {
				return Response{}, err
			}
		}
		return c.finishChatResponseWithUsage(model, text.String(), calls, usage, false), nil
	}
	var chunk geminiChunk
	if err := json.Unmarshal(data, &chunk); err != nil {
		return Response{}, fmt.Errorf("invalid Gemini answer: %w", err)
	}
	var text, thinking strings.Builder
	var calls []chatCall
	var usage usageInfo
	visible := false
	if err := c.consumeGeminiChunkWithUsage(&chunk, &text, &thinking, &calls, &usage, &visible, time.Now()); err != nil {
		return Response{}, err
	}
	return c.finishChatResponseWithUsage(model, text.String(), calls, usage, false), nil
}
