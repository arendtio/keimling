package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const speechMaxChunkChars = 240

var speechParagraphBreak = regexp.MustCompile(`\n{2,}`)

// splitSpeechSentences keeps version numbers and file names together and only
// treats punctuation followed by whitespace or the end of the line as a break.
func splitSpeechSentences(line string) []string {
	runes := []rune(line)
	var parts []string
	start := 0
	for i := 0; i < len(runes); {
		if !strings.ContainsRune(".!?…", runes[i]) {
			i++
			continue
		}
		end := i + 1
		for end < len(runes) && strings.ContainsRune(".!?…", runes[end]) {
			end++
		}
		if end >= len(runes) || unicode.IsSpace(runes[end]) {
			if piece := strings.TrimSpace(string(runes[start:end])); piece != "" {
				parts = append(parts, piece)
			}
			start = end
		}
		i = end
	}
	if tail := strings.TrimSpace(string(runes[start:])); tail != "" {
		parts = append(parts, tail)
	}
	if len(parts) == 0 {
		return []string{line}
	}
	return parts
}

func appendLongSpeechChunk(chunks []string, part string) []string {
	part = strings.TrimSpace(part)
	if part == "" {
		return chunks
	}
	if utf8.RuneCountInString(part) <= speechMaxChunkChars {
		return append(chunks, part)
	}
	limit := speechMaxChunkChars - 40
	line := ""
	lineLen := 0
	for _, word := range strings.Fields(part) {
		wl := utf8.RuneCountInString(word)
		if line != "" && lineLen+1+wl > limit {
			chunks = append(chunks, line)
			line, lineLen = word, wl
			continue
		}
		if line == "" {
			line, lineLen = word, wl
		} else {
			line += " " + word
			lineLen += 1 + wl
		}
	}
	if line != "" {
		chunks = append(chunks, line)
	}
	return chunks
}

// splitSpeechChunks splits the final spoken script into short complete TTS
// segments. It is used only for clients that cannot play a streamed audio file.
func splitSpeechChunks(text string) []string {
	raw := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if raw == "" {
		return nil
	}
	var chunks []string
	for _, paragraph := range speechParagraphBreak.Split(raw, -1) {
		buf := ""
		flush := func() {
			if strings.TrimSpace(buf) != "" {
				chunks = appendLongSpeechChunk(chunks, buf)
			}
			buf = ""
		}
		for _, line := range strings.Split(paragraph, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				flush()
				continue
			}
			for _, part := range splitSpeechSentences(line) {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if utf8.RuneCountInString(part) > speechMaxChunkChars {
					flush()
					chunks = appendLongSpeechChunk(chunks, part)
					continue
				}
				if buf != "" && utf8.RuneCountInString(buf)+1+utf8.RuneCountInString(part) > speechMaxChunkChars {
					flush()
				}
				if buf == "" {
					buf = part
				} else {
					buf += " " + part
				}
			}
		}
		flush()
	}
	return chunks
}

type speechStreamDone struct {
	Received  bool
	MediaType string
	Usage     json.RawMessage
}

type speechStreamEvent struct {
	Type      string          `json:"type"`
	Audio     string          `json:"audio"`
	Delta     string          `json:"delta"`
	MediaType string          `json:"media_type"`
	Usage     json.RawMessage `json:"usage"`
	Message   string          `json:"message"`
	Error     json.RawMessage `json:"error"`
}

func speechSSEErrorMessage(ev speechStreamEvent) string {
	if s := strings.TrimSpace(ev.Message); s != "" {
		return s
	}
	raw := strings.TrimSpace(string(ev.Error))
	if raw != "" {
		var s string
		if json.Unmarshal([]byte(raw), &s) == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		var obj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(raw), &obj) == nil && strings.TrimSpace(obj.Message) != "" {
			return strings.TrimSpace(obj.Message)
		}
		return truncate(raw, 240)
	}
	return "speech stream error"
}

func handleSpeechStreamEvent(data string, onAudio func([]byte) error, done *speechStreamDone, audioSeen *bool) error {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil
	}
	var ev speechStreamEvent
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		return fmt.Errorf("invalid speech stream event: %w", err)
	}
	switch strings.TrimSpace(ev.Type) {
	case "speech.audio.delta":
		b64 := strings.TrimSpace(ev.Audio)
		if b64 == "" {
			b64 = strings.TrimSpace(ev.Delta)
		}
		if b64 == "" {
			return nil
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return fmt.Errorf("speech audio chunk decode: %w", err)
		}
		if len(raw) == 0 {
			return nil
		}
		*audioSeen = true
		if onAudio != nil {
			if err := onAudio(raw); err != nil {
				return err
			}
		}
	case "speech.audio.done":
		done.Received = true
		done.MediaType = strings.TrimSpace(ev.MediaType)
		done.Usage = ev.Usage
	case "error":
		return fmt.Errorf("speech stream: %s", speechSSEErrorMessage(ev))
	default:
		// Timestamp and other metadata events are not needed for playback.
	}
	return nil
}

// StreamSpeech asks the provider for an SSE speech stream and forwards decoded
// audio chunks to onAudio as they arrive. It fails clearly when the provider
// does not answer with an event stream instead of silently falling back.
func (c *Client) StreamSpeech(ctx context.Context, model, voice, text string, onAudio func([]byte) error) (speechStreamDone, error) {
	text = strings.TrimSpace(text)
	var done speechStreamDone
	if text == "" {
		return done, fmt.Errorf("speech text is empty")
	}
	if c == nil {
		return done, fmt.Errorf("no client")
	}
	if strings.TrimSpace(voice) == "" {
		voice = defaultSpeechVoice(model)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	body := map[string]any{
		"model":           model,
		"input":           text,
		"voice":           voice,
		"response_format": "mp3",
		"stream_format":   "sse",
		"output_delivery": "stream",
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return done, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, generationURL(generationBaseURL(c.BaseURL), "/audio/speech"), bytes.NewReader(encoded))
	if err != nil {
		return done, err
	}
	c.authorize(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	httpClient := generationHTTP(c)
	streamClient := *httpClient
	streamClient.Timeout = 0
	res, err := streamClient.Do(req)
	if err != nil {
		return done, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return done, fmt.Errorf("speech stream HTTP %d: %s", res.StatusCode, truncate(string(b), 500))
	}
	ct := strings.ToLower(strings.TrimSpace(res.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "text/event-stream") {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return done, fmt.Errorf("speech provider did not return an event stream (Content-Type %q): %s", ct, truncate(string(b), 300))
	}
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var dataLines []string
	audioSeen := false
	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		return handleSpeechStreamEvent(payload, onAudio, &done, &audioSeen)
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return done, err
			}
			if done.Received {
				break
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			val := strings.TrimPrefix(line, "data:")
			val = strings.TrimPrefix(val, " ")
			dataLines = append(dataLines, val)
		}
	}
	if err := scanner.Err(); err != nil {
		return done, err
	}
	if !done.Received && len(dataLines) > 0 {
		if err := flush(); err != nil {
			return done, err
		}
	}
	if !done.Received {
		return done, fmt.Errorf("speech stream ended before speech.audio.done")
	}
	if !audioSeen {
		return done, fmt.Errorf("speech stream returned no audio")
	}
	return done, nil
}

func speechStreamUsage(raw json.RawMessage, chars int64) usageInfo {
	u := usageInfo{Requests: 1, InputTokens: chars}
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return u
	}
	wrapped, err := json.Marshal(map[string]json.RawMessage{"usage": raw})
	if err != nil {
		return u
	}
	parsed := generationUsageFromJSON(wrapped)
	if parsed.ProviderCostUSD != nil {
		u.ProviderCostUSD = parsed.ProviderCostUSD
	}
	return u
}

func writeSpeechFrame(w http.ResponseWriter, started *bool, frame any) error {
	if !*started {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Accel-Buffering", "no")
		*started = true
	}
	line, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return err
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}
