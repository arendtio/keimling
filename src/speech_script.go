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

// speechScriptInstructions guides the rewrite that runs before text-to-speech
// synthesis. The rewrite makes technical text speakable without changing facts.
const speechScriptInstructions = `You prepare an assistant message for text-to-speech playback. Rewrite the user-provided text into natural, smoothly spoken sentences in the same language as the input. Keep every fact, number, name, path, and instruction. Do not answer the message, summarize it, or add commentary.

Make technical speech easy to listen to:
- Read model and product names naturally. For example, "DeepSeek V4.1 Flash 1214:floor" becomes "DeepSeek Version 4.1 Flash 1214 Floor".
- Say slash alternatives as words. For example, "Workspace/Worktree" becomes "Workspace oder Worktree" in German or "Workspace or Worktree" in English.
- Replace file paths, URLs, code identifiers, hashes, and punctuation-heavy tokens with short, clear spoken phrasing. For example, "src/speech.go" becomes "die Datei speech Punkt go im Ordner src" in German, and "foo_bar" becomes "foo Unterstrich bar".
- Name symbols such as colon, slash, underscore, dot, brackets, or a version suffix where they matter for understanding; never read raw symbol noise.
- Expand abbreviations or units only when that helps pronunciation. Read numbers naturally.
- Remove markdown markers, bullet points, links, backticks, and code fences. Turn lists into natural sentences.
- Match the message's language; do not translate it into another language unless the message itself mixes languages.

Return only the rewritten text, with no preface, quotes, markdown, or explanation.`

// speechScript returns the text that should go to the speech synthesis model.
// With SpeechRewrite off the original text is used unchanged.
func (a *Agent) speechScript(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("speech text is empty")
	}
	if a == nil {
		return "", fmt.Errorf("no agent")
	}
	if !a.Cfg.SpeechRewrite {
		return text, nil
	}
	model := strings.TrimSpace(a.auxiliaryModel(auxSpeechScript))
	if model == "" {
		return "", fmt.Errorf("speech rewrite model is not configured")
	}
	c := a.sideClient(model)
	if c == nil {
		return "", fmt.Errorf("speech rewrite model client is not configured")
	}
	rewritten, err := c.speechScriptAsk(ctx, model, text)
	if err != nil {
		return "", fmt.Errorf("speech rewrite: %w", err)
	}
	rewritten = strings.TrimSpace(rewritten)
	if rewritten == "" {
		return "", fmt.Errorf("speech rewrite returned no text")
	}
	return rewritten, nil
}

// speechScriptAsk asks one text model to prepare a speech-friendly script.
// Responses have their own one-shot path; the other wire formats use oneShot
// and relabel its ledger record as speech_rewrite.
func (c *Client) speechScriptAsk(ctx context.Context, model, input string) (string, error) {
	if c == nil {
		return "", fmt.Errorf("no client")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
	}
	if apiFamily(c.BaseURL) != apiResponses {
		if orig := c.Spend; orig != nil {
			c.Spend = func(rec spendRecord) {
				if rec.Call == "chat" {
					rec.Call = "speech_rewrite"
				}
				orig(rec)
			}
		}
		return c.oneShot(ctx, model, speechScriptInstructions, input)
	}
	payload, _ := json.Marshal(map[string]any{
		"model":             model,
		"store":             false,
		"instructions":      speechScriptInstructions,
		"input":             []map[string]any{{"role": "user", "content": input}},
		"max_output_tokens": compactionOutputCeiling(input, 16384),
	})
	return withModelRetry(ctx, func(attempt int) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("responses"), bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		c.authorize(req)
		req.Header.Set("Content-Type", "application/json")
		res, err := c.HTTP.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if err != nil {
			return "", &nonRetryableError{err}
		}
		if res.StatusCode/100 != 2 {
			msg := fmt.Sprintf("speech rewrite HTTP %d: %s", res.StatusCode, truncate(string(data), 300))
			return "", newModelHTTPError(msg, res.StatusCode, res.Header)
		}
		var parsed Response
		if err := json.Unmarshal(data, &parsed); err != nil {
			return "", err
		}
		if parsed.Status != "completed" {
			return "", fmt.Errorf("speech rewrite status %s", parsed.Status)
		}
		text := strings.TrimSpace(responseText(parsed))
		if text == "" {
			return "", fmt.Errorf("speech rewrite returned no text")
		}
		c.accountUsage("speech_rewrite", model, responseUsageToUsage(parsed.Usage))
		return text, nil
	})
}
