package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	dataModelLimit = 4 << 10
	// A ref or a filtered summary still carries the head of the replaced text,
	// so the model can often answer without a second call. Whichever cap is
	// reached first ends the head: previewLines lines or previewBytes bytes.
	previewLines = 40
	previewBytes = 1000
	// A stored result stays for the life of the thread. Count and byte caps
	// of zero mean there is no cap. Tests set a cap when they need eviction.
	dataStoreByteLimit = 0
	dataStoreMaxItems  = 0
	dataDefaultTimeout = 30 * time.Second
)

// dataTimeout turns a requested millisecond count into a deadline.
// Zero and negative values use the default. A count past the clock type waits as long as that type allows.
func dataTimeout(ms int64) time.Duration {
	if ms <= 0 {
		return dataDefaultTimeout
	}
	maxMS := int64(math.MaxInt64 / int64(time.Millisecond))
	if ms > maxMS {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}

// dataError is a failure the model can correct.
type dataError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
	Example    string `json:"example,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Line       int    `json:"line,omitempty"`
	Column     int    `json:"column,omitempty"`
	Expected   string `json:"expected,omitempty"`
	Ref        string `json:"ref,omitempty"`
}

func (e *dataError) Error() string { return e.Message }

func dataErr(code, msg string) *dataError { return &dataError{Code: code, Message: msg} }

func dataErrorJSON(err error) string {
	de, ok := err.(*dataError)
	if !ok {
		de = dataErr("ERROR", err.Error())
	}
	b, _ := json.Marshal(map[string]any{"error": de})
	return string(b)
}

type dataItem struct {
	id      string
	kind    string
	value   any
	preview string
	schema  string
	count   int
	bytes   int
	// trunc marks a preview that is only the beginning of the value: without it
	// a clipped head looks like a complete, tiny result.
	trunc bool
}

func (it *dataItem) envelope(inline bool) map[string]any {
	m := map[string]any{"ref": it.id, "type": it.kind}
	if inline {
		m["value"] = it.value
		return m
	}
	m["preview"] = it.preview
	if it.trunc {
		m["truncated"] = true
		m["bytes"] = it.bytes
	}
	if it.schema != "" {
		m["schema_hint"] = it.schema
	}
	if it.count != 0 {
		m["count"] = it.count
	}
	return m
}

// dataStore keeps tool results for one agent. Refs are not paths.
type dataStore struct {
	mu       sync.Mutex
	n        int
	order    []string
	items    map[string]*dataItem
	used     int
	maxItems int
	maxBytes int
}

func newDataStore() *dataStore {
	return &dataStore{items: map[string]*dataItem{}, maxItems: dataStoreMaxItems, maxBytes: dataStoreByteLimit}
}

func (s *dataStore) put(kind string, value any) (*dataItem, error) {
	canon, n, err := canonValue(value)
	if err != nil {
		return nil, dataErr("TYPE_ERROR", err.Error())
	}
	if kind == "" {
		kind = kindOf(canon)
	}
	preview, schema, count := describeValue(canon)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]*dataItem{}
	}
	s.n++
	// describeValue cuts a string preview short; say so, or the model reads the
	// head as the whole result.
	trunc := false
	if text, ok := canon.(string); ok && len(text) > len(preview) {
		trunc = true
	}
	it := &dataItem{id: fmt.Sprintf("r%d", s.n), kind: kind, value: canon, preview: preview, schema: schema, count: count, bytes: n, trunc: trunc}
	s.items[it.id] = it
	s.order = append(s.order, it.id)
	s.used += n
	s.evict()
	if _, ok := s.items[it.id]; !ok {
		return nil, dataErr("RESULT_TOO_LARGE", "result does not fit in the result store")
	}
	return it, nil
}

func (s *dataStore) evict() {
	for {
		overCount := s.maxItems > 0 && len(s.order) > s.maxItems
		overBytes := s.maxBytes > 0 && s.used > s.maxBytes && len(s.order) > 1
		if !overCount && !overBytes || len(s.order) == 0 {
			return
		}
		id := s.order[0]
		s.order = s.order[1:]
		if it := s.items[id]; it != nil {
			s.used -= it.bytes
			delete(s.items, id)
		}
	}
}

func (s *dataStore) get(id string) (*dataItem, error) {
	id = strings.TrimSpace(id)
	if id == "" || !strings.HasPrefix(id, "r") {
		return nil, dataErr("INVALID_REF", "missing result reference")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	it := s.items[id]
	if it == nil {
		return nil, &dataError{Code: "INVALID_REF", Message: "unknown or expired result reference " + id, Suggestion: "Use a ref from a tool result in this conversation."}
	}
	return it, nil
}

// headText returns the leading part of s and how many bytes it left out.
// It stops at maxBytes or after maxLines lines, whichever comes first, and
// never splits a UTF-8 sequence.
func headText(s string, maxBytes, maxLines int) (string, int) {
	if maxBytes <= 0 || maxLines <= 0 || len(s) <= 0 {
		return "", len(s)
	}
	cut := len(s)
	lines := 0
	for i := 0; i < len(s); i++ {
		if i >= maxBytes {
			cut = i
			break
		}
		if s[i] == '\n' {
			lines++
			if lines >= maxLines {
				cut = i + 1
				break
			}
		}
	}
	for cut > 0 && cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut <= 0 {
		return "", len(s)
	}
	return s[:cut], len(s) - cut
}

// withRawHead appends the bounded head of raw to text, so a filtered result
// still shows what the command printed.
func withRawHead(text, raw string) string {
	head, omitted := headText(raw, previewBytes, previewLines)
	if strings.TrimSpace(head) == "" {
		return text
	}
	out := strings.TrimRight(text, "\n") + "\n--- raw head ---\n" + head
	if omitted > 0 {
		out += fmt.Sprintf("\n… %d more bytes", omitted)
	}
	return out
}

// hold stores a tool result. Large displays become a reference preview.
// Small displays keep their text and name the reference.
func (s *dataStore) hold(kind string, value any, display string) (string, error) {
	return s.holdText(kind, value, display, false)
}

// holdSource is hold for a result whose own bytes are the answer, such as exec
// stdout: the preview then carries the head of the text instead of a shape.
func (s *dataStore) holdSource(kind string, value any, display string) (string, error) {
	return s.holdText(kind, value, display, true)
}

func (s *dataStore) holdText(kind string, value any, display string, source bool) (string, error) {
	it, err := s.put(kind, value)
	if err != nil {
		return "", err
	}
	if len(display) > dataModelLimit {
		m := it.envelope(false)
		if head, omitted := headText(display, previewBytes, previewLines); source && head != "" {
			m["preview"] = head
			if omitted > 0 {
				m["preview_omitted"] = omitted
			}
		}
		b, _ := json.Marshal(m)
		return string(b), nil
	}
	if strings.TrimSpace(display) == "" {
		b, _ := json.Marshal(it.envelope(true))
		return string(b), nil
	}
	return display + "\nref: " + it.id, nil
}

func (s *dataStore) present(value any, mode string, inlineRoom int) (string, error) {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "inline" && mode != "ref" {
		return "", dataErr("TYPE_ERROR", "output_mode must be auto, inline, or ref")
	}
	if inlineRoom < dataModelLimit {
		inlineRoom = dataModelLimit
	}
	it, err := s.put(kindOf(value), value)
	if err != nil {
		return "", err
	}
	if mode == "inline" && it.bytes > inlineRoom {
		return "", &dataError{
			Code:       "RESULT_TOO_LARGE",
			Message:    fmt.Sprintf("result is %d bytes and the remaining context holds %d", it.bytes, inlineRoom),
			Ref:        it.id,
			Suggestion: "The ref holds the full result. Narrow it to the fields the reply needs and inline that once.",
		}
	}
	inline := mode == "inline" || (mode == "auto" && it.bytes <= dataModelLimit)
	if mode == "ref" {
		inline = false
	}
	b, err := json.Marshal(it.envelope(inline))
	if err != nil {
		return "", dataErr("TYPE_ERROR", err.Error())
	}
	return string(b), nil
}

// inlineByteRoom is how many bytes an explicit inline may place in the context.
// The small limit always applies. A known window raises it to the remaining tokens,
// at four bytes per token, the same measure as a delegate source.
func (a *Agent) inlineByteRoom() int {
	room := dataModelLimit
	if a == nil {
		return room
	}
	b := a.contextBudget()
	if b.Limit < 1000 {
		return room
	}
	n := b.Remaining * 4
	if n > room {
		return n
	}
	return room
}

func canonValue(v any) (any, int, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, 0, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, 0, err
	}
	return foldJSON(out), len(b), nil
}

func foldJSON(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return f
	case map[string]any:
		for k, val := range x {
			x[k] = foldJSON(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = foldJSON(val)
		}
		return x
	default:
		return v
	}
}

func kindOf(v any) string {
	switch v.(type) {
	case map[string]any, []any:
		return "json"
	case string:
		return "text"
	default:
		return "json"
	}
}

func describeValue(v any) (preview, schema string, count int) {
	switch x := v.(type) {
	case map[string]any:
		schema = schemaHint(x)
		var arrayKey string
		arrays := 0
		n := 0
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if a, ok := x[k].([]any); ok {
				arrays++
				arrayKey = k
				n = len(a)
			}
		}
		if arrays == 1 {
			return fmt.Sprintf("%d %s", n, arrayKey), schema, n
		}
		return fmt.Sprintf("%d fields", len(x)), schema, len(x)
	case []any:
		return fmt.Sprintf("%d records", len(x)), "array", len(x)
	case string:
		s := x
		if len(s) > 80 {
			s = s[:80]
		}
		return s, "string", 1
	default:
		return fmt.Sprint(v), kindOf(v), 1
	}
}

func schemaHint(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+typeName(m[k]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func typeName(v any) string {
	switch v.(type) {
	case []any:
		return "array"
	case map[string]any:
		return "object"
	case string:
		return "string"
	case bool:
		return "bool"
	case int, int64, float64, json.Number:
		return "number"
	case nil:
		return "null"
	default:
		return "value"
	}
}

func normalizeExec(result string) any {
	code := 0
	body := result
	if strings.HasPrefix(result, "exit_code=") {
		line, rest, found := strings.Cut(result, "\n")
		fmt.Sscanf(strings.TrimPrefix(line, "exit_code="), "%d", &code)
		if found {
			body = rest
		} else {
			body = ""
		}
	}
	return map[string]any{"stdout": body, "stderr": "", "exit_code": code}
}

func locAt(s string, off int) (line, col int) {
	if off < 0 {
		off = 0
	}
	if off > len(s) {
		off = len(s)
	}
	line, col = 1, 1
	for i := 0; i < off; i++ {
		if s[i] == '\n' {
			line++
			col = 1
			continue
		}
		col++
	}
	return line, col
}
