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

const watchGuidance = "Prefer condition-filtered watches: for a recurring check, run the check in steps and set a condition so the model starts only when the result matches; a non-matching run wakes nothing. Keep very few watches because every wake interrupts thinking: call list_watches and cancel_watch stale or duplicate watches before creating a new one. Multiple watches are fine only when each is condition-filtered. An unconditional recurring watch (every 30s with empty condition) wakes the model every time and is usually wrong."

func watchToolDefs() []map[string]any {
	step := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name":      map[string]any{"type": "string", "description": "Tool name"},
			"arguments": map[string]any{"type": "string", "description": "JSON object for that tool, as text"},
			"keep":      map[string]any{"type": "boolean", "description": "Deliver this step's result when the watch fires. Without keep the last step is delivered."},
		},
		"required":             []string{"name", "arguments", "keep"},
		"additionalProperties": false,
	}
	return []map[string]any{
		toolDef("create_watch", "A watch ends the wait: set it instead of sleeping or polling, then end the turn. "+watchGuidance+" Create a watch that wakes only you, and only when its condition matches. Another agent cannot create it, and it does not wake them. when: \"in 2m\", \"every 30s\", \"at 15:04\", or RFC3339. Leave when empty for a file or a long-running command. message is a reminder for yourself, shown as [Watch]. It is not sent to the user or to another agent. To wake only on a condition, add steps: they run in order without the model, a data_processing step receives the previous result as input_ref, and the last step's result is the condition's value. A data_processing step that returns true or false therefore decides the wake; its envelope value counts, so equals \"true\" matches return true. condition: empty (every run wakes), equals (wakes when the condition value equals value, including when it stays), or changed (remembers the first value and wakes only on a later difference). Mark one step keep: true to deliver that step's result instead of the last one, for a check whose payload comes from an earlier step such as getMessages. The delivered result is the full value behind its ref when that ref is still in the result store. source: empty, file, or command. path is the file or directory for source file. command is a long-running shell command for source command; each stdout line is a result, and you are told once if it exits. A relative path and the command start in the thread's working directory, like exec. A directory watch sees that directory, not its subdirectories. The watch stays until you cancel_watch it.", map[string]any{
			"when":      map[string]any{"type": "string"},
			"message":   map[string]any{"type": "string"},
			"condition": map[string]any{"type": "string", "description": "Empty string for a time such as every 30s or in 2m. equals or changed only when comparing a step result. For a recurring conditional check, use steps that return true/false plus equals and value \"true\" so only a match wakes the model."},
			"value":     map[string]any{"type": "string", "description": "Result to match when condition is equals. Empty otherwise."},
			"steps":     map[string]any{"type": "array", "items": step},
			"source":    map[string]any{"type": "string", "description": "empty, file, or command"},
			"path":      map[string]any{"type": "string"},
			"command":   map[string]any{"type": "string"},
		}, "when", "message", "condition", "value", "steps", "source", "path", "command"),
		toolDef("list_watches", "List the watches of this chat, including inactive ones. Check this before creating a new watch and cancel stale, duplicate, or no-longer-needed watches first.", map[string]any{"unused": map[string]any{"type": "string", "description": "Pass empty string"}}, "unused"),
		toolDef("cancel_watch", "Turn off a watch by id from list_watches. It does not run again. Use it to clean up watches you no longer need before creating a new one.", map[string]any{"id": map[string]any{"type": "string"}}, "id"),
	}
}

type watchRequest struct {
	When      string      `json:"when"`
	Message   string      `json:"message"`
	Condition string      `json:"condition"`
	Value     string      `json:"value"`
	Steps     []WatchStep `json:"steps"`
	Source    string      `json:"source"`
	Path      string      `json:"path"`
	Command   string      `json:"command"`
}

func (a *Agent) createWatch(argsJSON string) string {
	place, ok := a.watchPlace()
	if !ok {
		return "create_watch error: only available on agent instances and threads"
	}
	var req watchRequest
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "create_watch error: invalid arguments"
	}
	// A chat keeps the same watches an agent instance does. The only split
	// that stays is a process without a wake loop, where nothing could fire.
	if place.threadPlace() && !a.Cfg.WatchesLive {
		return "create_watch error: this process has no wake loop, so a watch would never fire"
	}
	w, err := a.prepareWatch(req, time.Now().In(a.Cfg.reportLocation()))
	if err != nil {
		return "create_watch error: " + err.Error()
	}
	if err := addAgentWatch(place.path, w); err != nil {
		return "create_watch error: " + err.Error()
	}
	return fmt.Sprintf("watch %s created (%s)", w.ID, w.Kind)
}

func (a *Agent) prepareWatch(req watchRequest, now time.Time) (AgentWatch, error) {
	req.Condition = strings.ToLower(strings.TrimSpace(req.Condition))
	req.Source = strings.ToLower(strings.TrimSpace(req.Source))
	req.Path = strings.TrimSpace(req.Path)
	req.Command = strings.TrimSpace(req.Command)
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" {
		req.Message = "Watch fired."
	}
	switch req.Condition {
	case "", "equals", "changed":
	default:
		return AgentWatch{}, fmt.Errorf("condition must be empty, equals, or changed")
	}
	steps := make([]WatchStep, len(req.Steps))
	for i, step := range req.Steps {
		name := strings.TrimSpace(step.Name)
		if name == "" {
			return AgentWatch{}, fmt.Errorf("step name required")
		}
		if name == "create_watch" || name == "list_watches" || name == "cancel_watch" {
			return AgentWatch{}, fmt.Errorf("a watch cannot run %s", name)
		}
		if !a.instanceToolGranted(name) {
			return AgentWatch{}, fmt.Errorf("tool %s is not granted", name)
		}
		args := strings.TrimSpace(step.Arguments)
		if args == "" {
			args = "{}"
		}
		var obj map[string]any
		if json.Unmarshal([]byte(args), &obj) != nil {
			return AgentWatch{}, fmt.Errorf("arguments for %s must be a JSON object", name)
		}
		steps[i] = WatchStep{Name: name, Arguments: args, Keep: step.Keep}
	}
	w := AgentWatch{
		ID:        newStampedID("watch"),
		Message:   req.Message,
		Condition: req.Condition,
		Value:     req.Value,
		Steps:     steps,
		Path:      req.Path,
		Command:   req.Command,
	}
	switch req.Source {
	case "":
		if len(steps) == 0 {
			fireAt, every, err := parseAlarmWhen(req.When, now)
			if err != nil {
				return AgentWatch{}, err
			}
			w.Kind = "time"
			w.FireAt = fireAt.UTC()
			w.Every = every
			if every > 0 {
				w.EveryRaw = every.String()
			}
			return w, nil
		}
		fireAt, every, err := parseAlarmWhen(req.When, now)
		if err != nil {
			return AgentWatch{}, err
		}
		if every <= 0 {
			return AgentWatch{}, fmt.Errorf("a step watch needs every <duration>")
		}
		w.Kind = "interval"
		w.FireAt = fireAt.UTC()
		w.Every = every
		w.EveryRaw = every.String()
		return w, nil
	case "file":
		if req.Path == "" {
			return AgentWatch{}, fmt.Errorf("path required")
		}
		// A relative path means what it means to exec: the thread's directory.
		if !filepath.IsAbs(req.Path) {
			if dir := a.threadDir(); dir != "" {
				req.Path = filepath.Join(dir, req.Path)
			}
		}
		w.Path = req.Path
		if st, err := os.Stat(req.Path); err != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
			return AgentWatch{}, fmt.Errorf("path is not a file or directory")
		}
		w.Kind = "file"
		return w, nil
	case "command":
		if req.Command == "" {
			return AgentWatch{}, fmt.Errorf("command required")
		}
		if !a.instanceToolGranted("exec") {
			return AgentWatch{}, fmt.Errorf("tool exec is not granted")
		}
		w.Kind = "command"
		return w, nil
	default:
		return AgentWatch{}, fmt.Errorf("source must be empty, file, or command")
	}
}

func addAgentWatch(path string, w AgentWatch) error {
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return err
	}
	list = append(list, w)
	return writeWatches(path, list)
}

func (a *Agent) listWatchesTool(_ string) string {
	place, ok := a.watchPlace()
	if !ok {
		return "list_watches error: only available on agent instances and threads"
	}
	list, err := readWatches(place.path)
	if err != nil {
		return "list_watches error: " + err.Error()
	}
	if len(list) == 0 {
		return "no watches"
	}
	var b strings.Builder
	for _, w := range list {
		fmt.Fprintf(&b, "- %s\n", watchSummary(w, a.Cfg.reportLocation()))
	}
	return strings.TrimSpace(b.String())
}

func watchSummary(w AgentWatch, loc *time.Location) string {
	kind := w.Kind
	if kind == "" {
		kind = "time"
	}
	extra := ""
	if w.Every > 0 {
		extra = " every " + w.Every.String()
	} else if w.EveryRaw != "" {
		extra = " every " + w.EveryRaw
	}
	when := ""
	if !w.FireAt.IsZero() {
		if loc == nil {
			loc = time.Local
		}
		when = " at " + w.FireAt.In(loc).Format(time.RFC3339)
	}
	cond := ""
	if w.Condition != "" {
		cond = " " + w.Condition
		if w.Condition == "equals" {
			cond += " " + w.Value
		}
	}
	where := ""
	if w.Path != "" {
		where = " " + w.Path
	}
	if w.Command != "" {
		where = " " + w.Command
	}
	if w.JobID != "" {
		where = " " + w.JobID
	}
	ended := ""
	if w.Exited != "" {
		ended = " exited"
	}
	if w.Disabled {
		ended += " off"
	}
	return fmt.Sprintf("%s %s%s%s%s%s%s: %s", w.ID, kind, when, extra, cond, where, ended, w.Message)
}

func (a *Agent) cancelWatch(argsJSON string) string {
	place, ok := a.watchPlace()
	if !ok {
		return "cancel_watch error: only available on agent instances and threads"
	}
	var x struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &x); err != nil || strings.TrimSpace(x.ID) == "" {
		return "cancel_watch error: id required"
	}
	if err := cancelWatchAt(place.path, strings.TrimSpace(x.ID)); err != nil {
		return "cancel_watch error: " + err.Error()
	}
	// The watch is gone, so its queued wakes are gone too: otherwise they keep
	// waking the chat one run per line while list_watches already shows nothing.
	place.takeWatchWakes(strings.TrimSpace(x.ID))
	watchHubFor(place.key).stop(strings.TrimSpace(x.ID))
	return "watch cancelled"
}

func cancelWatchAt(path, id string) error {
	id = strings.TrimSpace(id)
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return err
	}
	out := list[:0]
	found := false
	for _, w := range list {
		if w.ID == id {
			found = true
			continue
		}
		out = append(out, w)
	}
	if !found {
		return fmt.Errorf("unknown watch %q", id)
	}
	return writeWatches(path, out)
}

// setWatchEnabled switches one watch off or on. Enabling clears an ended
// command watch so its process starts again on the next pump.
func setWatchEnabled(path, id string, enabled bool) error {
	id = strings.TrimSpace(id)
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return err
	}
	found := false
	for i := range list {
		if list[i].ID != id {
			continue
		}
		list[i].Disabled = !enabled
		if enabled {
			list[i].Exited = ""
		}
		found = true
		break
	}
	if !found {
		return fmt.Errorf("unknown watch %q", id)
	}
	return writeWatches(path, list)
}

func watchResultBody(result string) string {
	result = strings.TrimSpace(result)
	if i := strings.LastIndex(result, "\nref: "); i >= 0 {
		return strings.TrimSpace(result[:i])
	}
	return result
}

func watchRef(result string) string {
	if i := strings.LastIndex(result, "\nref: "); i >= 0 {
		return strings.TrimSpace(result[i+len("\nref: "):])
	}
	var envelope struct {
		Ref string `json:"ref"`
	}
	if json.Unmarshal([]byte(result), &envelope) == nil {
		return strings.TrimSpace(envelope.Ref)
	}
	return ""
}

// watchDecide reports whether this result wakes the agent.
// changed stores the first result and wakes only on a later difference.
// equals wakes on every equal result.
func watchDecide(w AgentWatch, body string) (match bool, last string, seen bool) {
	switch w.Condition {
	case "equals":
		return body == strings.TrimSpace(w.Value), w.Last, w.Seen
	case "changed":
		if !w.Seen {
			return false, body, true
		}
		if body != w.Last {
			return true, body, true
		}
		return false, w.Last, true
	default:
		return true, body, true
	}
}

// watchChainResult is what one run of a watch chain produced: check is the
// value the condition sees, and shown is what a wake delivers.
type watchChainResult struct {
	check string
	shown string
}

// watchEnvelope is a dataModelLimit answer such as {"ref":"r2","type":"bool","value":true}.
type watchEnvelope struct {
	Ref   string          `json:"ref"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// watchCheckBody is the text a condition compares. A DataLang answer has its
// value pulled out of the envelope, so equals "true" matches a program that
// returns true instead of the whole JSON line.
func watchCheckBody(result string) string {
	var env watchEnvelope
	if json.Unmarshal([]byte(strings.TrimSpace(result)), &env) == nil && env.Ref != "" && env.Value != nil {
		var s string
		if json.Unmarshal(env.Value, &s) == nil {
			return s
		}
		return strings.TrimSpace(string(env.Value))
	}
	return watchResultBody(result)
}

// deliverBody is the text a wake carries: the full value when the ref is still
// in the result store, otherwise the held envelope, so the agent still has a ref.
func (a *Agent) deliverBody(result string) string {
	result = strings.TrimSpace(result)
	if strings.HasPrefix(result, "{") {
		var env watchEnvelope
		if json.Unmarshal([]byte(result), &env) == nil && env.Ref != "" {
			if a != nil {
				if it, err := a.toolResults().get(env.Ref); err == nil {
					if s, ok := it.value.(string); ok {
						return s
					}
					if b, err := json.Marshal(it.value); err == nil {
						return string(b)
					}
				}
			}
			return result
		}
	}
	return watchResultBody(result)
}

func (a *Agent) runWatchChain(ctx context.Context, steps []WatchStep, input string) (watchChainResult, error) {
	if len(steps) == 0 {
		return watchChainResult{check: input, shown: input}, nil
	}
	ref := ""
	if strings.TrimSpace(input) != "" {
		held, err := a.toolResults().hold("text", input, input)
		if err != nil {
			return watchChainResult{}, err
		}
		ref = watchRef(held)
	}
	var last, kept string
	for _, step := range steps {
		name := strings.TrimSpace(step.Name)
		args := step.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		if name == "data_processing" && ref != "" {
			args = withWatchInputRef(args, ref)
		}
		if !a.instanceToolGranted(name) {
			return watchChainResult{}, fmt.Errorf("tool %s is not granted", name)
		}
		var result string
		if name == "exec" {
			result = a.runExecWithCredentials(ctx, args)
		} else {
			result, _ = a.invokeTool(ctx, nil, "", Item{Type: "function_call", Name: name, Arguments: args})
		}
		result = a.attachDataRef(name, result)
		last = result
		if step.Keep {
			kept = result
		}
		if next := watchRef(result); next != "" {
			ref = next
		}
	}
	chosen := last
	if kept != "" {
		chosen = kept
	}
	return watchChainResult{check: watchCheckBody(last), shown: a.deliverBody(chosen)}, nil
}

func withWatchInputRef(args, ref string) string {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return args
	}
	cur, _ := m["input_ref"].(string)
	if strings.TrimSpace(cur) == "" {
		m["input_ref"] = ref
	}
	b, err := json.Marshal(m)
	if err != nil {
		return args
	}
	return string(b)
}

func saveWatchProgress(path, id, last string, seen bool, exited string) error {
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return err
	}
	found := false
	for i := range list {
		if list[i].ID != id {
			continue
		}
		list[i].Last = last
		list[i].Seen = seen
		if exited != "" {
			list[i].Exited = exited
		}
		found = true
		break
	}
	if !found {
		return nil
	}
	return writeWatches(path, list)
}

func scheduleIntervalWatch(path, id string, next time.Time) error {
	agentAlarmsMu.Lock()
	defer agentAlarmsMu.Unlock()
	list, err := readWatches(path)
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].ID == id {
			list[i].FireAt = next.UTC()
			break
		}
	}
	return writeWatches(path, list)
}

func findWatch(list []AgentWatch, id string) (AgentWatch, bool) {
	for _, item := range list {
		if item.ID == id {
			return item, true
		}
	}
	return AgentWatch{}, false
}

func deliverWatchResult(a *Agent, p watchPlace, id string, res watchChainResult) bool {
	if a == nil || p.path == "" {
		return false
	}
	list, err := readWatches(p.path)
	if err != nil {
		return false
	}
	w, found := findWatch(list, id)
	if !found || watchOff(w) {
		return false
	}
	match, last, seen := watchDecide(w, res.check)
	_ = saveWatchProgress(p.path, id, last, seen, "")
	if !match || p.held() {
		return false
	}
	if w.Kind == "job" {
		p.enqueueJob(w.Message, res.shown)
		return true
	}
	p.enqueue(w.ID, w.Message, res.shown)
	return true
}

func (a *Agent) runDueIntervalWatches(ctx context.Context, now time.Time) {
	p, ok := a.watchPlace()
	if !ok {
		return
	}
	a.runDueIntervalWatchesAt(ctx, now, p)
}

func (a *Agent) runDueIntervalWatchesAt(ctx context.Context, now time.Time, p watchPlace) {
	if a == nil || p.path == "" {
		return
	}
	list, err := readWatches(p.path)
	if err != nil {
		return
	}
	hub := watchHubFor(p.key)
	for _, w := range list {
		if w.Kind != "interval" || watchOff(w) || w.FireAt.After(now) {
			continue
		}
		if !hub.tryStart(w.ID) {
			continue
		}
		every := w.Every
		if every <= 0 && w.EveryRaw != "" {
			every, _ = time.ParseDuration(w.EveryRaw)
		}
		if every <= 0 {
			every = time.Second
		}
		_ = scheduleIntervalWatch(p.path, w.ID, now.Add(every))
		result, runErr := a.runWatchChain(ctx, w.Steps, "")
		hub.finish(w.ID)
		if runErr != nil {
			deliverWatchResult(a, p, w.ID, watchChainResult{check: runErr.Error(), shown: runErr.Error()})
			continue
		}
		deliverWatchResult(a, p, w.ID, result)
	}
}
