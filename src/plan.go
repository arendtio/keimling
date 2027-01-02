package main

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

const (
	planMaxNodes       = 40
	planMaxDepth       = 3
	planHistoryCap     = 8
	planIdleNudgeCalls = 8
)

// PlanStep is one task in the hierarchical plan. IDs are stable across
// updates ("1", "1.1", ...), so progress is advanced incrementally instead of
// rewriting the whole list.
type PlanStep struct {
	ID       string     `json:"id,omitempty"`
	Step     string     `json:"step"`
	Status   string     `json:"status"` // pending | in_progress | done | blocked | dropped
	Children []PlanStep `json:"children,omitempty"`
}

func planStatusValid(status string) bool {
	switch status {
	case "pending", "in_progress", "done", "blocked", "dropped":
		return true
	}
	return false
}

func planNormalizeStatus(status string) string {
	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" {
		return "pending"
	}
	if !planStatusValid(st) {
		return "pending"
	}
	return st
}

func planTerminal(status string) bool {
	return status == "done" || status == "dropped"
}

func clonePlanSteps(steps []PlanStep) []PlanStep {
	if len(steps) == 0 {
		return nil
	}
	out := make([]PlanStep, len(steps))
	for i := range steps {
		out[i] = steps[i]
		out[i].Children = clonePlanSteps(steps[i].Children)
	}
	return out
}

// normalizeStoredPlan repairs plans loaded from disk, including older flat
// plans without IDs, and guarantees unique IDs for lookup.
func normalizeStoredPlan(steps []PlanStep) []PlanStep {
	seen := map[string]bool{}
	var walk func([]PlanStep, string) []PlanStep
	walk = func(nodes []PlanStep, prefix string) []PlanStep {
		if len(nodes) == 0 {
			return nil
		}
		out := make([]PlanStep, 0, len(nodes))
		for i := range nodes {
			n := nodes[i]
			n.Step = strings.TrimSpace(n.Step)
			n.Status = planNormalizeStatus(n.Status)
			id := strings.TrimSpace(n.ID)
			if id == "" || seen[id] {
				id = prefix + strconv.Itoa(i+1)
			}
			for seen[id] {
				id += "-x"
			}
			n.ID = id
			seen[id] = true
			n.Children = walk(n.Children, id+".")
			out = append(out, n)
		}
		return out
	}
	return walk(steps, "")
}

func planNodeCount(nodes []PlanStep) int {
	n := 0
	for i := range nodes {
		n++
		n += planNodeCount(nodes[i].Children)
	}
	return n
}

// buildPlanSteps validates and assigns deterministic IDs to input tasks.
// start is the first numeric suffix for the first sibling.
func buildPlanSteps(input []PlanStep, prefix string, start, depth int, total *int, active *string) ([]PlanStep, error) {
	if depth > planMaxDepth {
		return nil, fmt.Errorf("plan nesting exceeds %d levels", planMaxDepth)
	}
	out := make([]PlanStep, 0, len(input))
	for i := range input {
		id := prefix + strconv.Itoa(start+i)
		text := strings.TrimSpace(input[i].Step)
		if text == "" {
			return nil, fmt.Errorf("task %s has no text", id)
		}
		st := strings.ToLower(strings.TrimSpace(input[i].Status))
		if st == "" {
			st = "pending"
		}
		if !planStatusValid(st) {
			return nil, fmt.Errorf("task %s has invalid status %q", id, input[i].Status)
		}
		*total = *total + 1
		if *total > planMaxNodes {
			return nil, fmt.Errorf("plan has more than %d tasks", planMaxNodes)
		}
		if st == "in_progress" && len(input[i].Children) == 0 {
			// Only a leaf is the active task. An in_progress parent with
			// subtasks is the ancestor state update_plan itself produces
			// (start activates ancestors), so replace_plan must accept it.
			if *active != "" {
				return nil, fmt.Errorf("more than one task is in_progress (%s and %s)", *active, id)
			}
			*active = id
		}
		node := PlanStep{ID: id, Step: text, Status: st}
		if len(input[i].Children) > 0 {
			kids, err := buildPlanSteps(input[i].Children, id+".", 1, depth+1, total, active)
			if err != nil {
				return nil, err
			}
			node.Children = kids
		}
		out = append(out, node)
	}
	return out, nil
}

func planFind(nodes []PlanStep, id string) *PlanStep {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	for i := range nodes {
		if nodes[i].ID == id {
			return &nodes[i]
		}
		if n := planFind(nodes[i].Children, id); n != nil {
			return n
		}
	}
	return nil
}

func planFindParent(nodes []PlanStep, id string, parent *PlanStep) (*PlanStep, bool) {
	for i := range nodes {
		if nodes[i].ID == id {
			return parent, true
		}
		if p, ok := planFindParent(nodes[i].Children, id, &nodes[i]); ok {
			return p, true
		}
	}
	return nil, false
}

func planSubtreeHas(n *PlanStep, id string) bool {
	if n == nil {
		return false
	}
	if n.ID == id {
		return true
	}
	for i := range n.Children {
		if planSubtreeHas(&n.Children[i], id) {
			return true
		}
	}
	return false
}

func planIsDescendant(plan []PlanStep, ancestorID, targetID string) bool {
	if ancestorID == "" || targetID == "" || ancestorID == targetID {
		return false
	}
	return planSubtreeHas(planFind(plan, ancestorID), targetID)
}

func planNodeDepth(nodes []PlanStep, id string, depth int) int {
	for i := range nodes {
		if nodes[i].ID == id {
			return depth
		}
		if d := planNodeDepth(nodes[i].Children, id, depth+1); d > 0 {
			return d
		}
	}
	return 0
}

func planOpenNodes(nodes []PlanStep) []string {
	var out []string
	var walk func([]PlanStep)
	walk = func(ns []PlanStep) {
		for i := range ns {
			n := &ns[i]
			if !planTerminal(n.Status) {
				out = append(out, n.ID+" "+n.Step)
			}
			walk(n.Children)
		}
	}
	walk(nodes)
	return out
}

func planAllTerminal(nodes []PlanStep) bool {
	for i := range nodes {
		if !planTerminal(nodes[i].Status) {
			return false
		}
		if !planAllTerminal(nodes[i].Children) {
			return false
		}
	}
	return true
}

func planMarkDone(nodes []PlanStep, id string) bool {
	for i := range nodes {
		if nodes[i].ID == id {
			nodes[i].Status = "done"
			return true
		}
		if planMarkDone(nodes[i].Children, id) {
			return true
		}
	}
	return false
}

func planActivateAncestors(nodes []PlanStep, id string) bool {
	for i := range nodes {
		if nodes[i].ID == id {
			return true
		}
		if planActivateAncestors(nodes[i].Children, id) {
			if nodes[i].Status == "pending" {
				nodes[i].Status = "in_progress"
			}
			return true
		}
	}
	return false
}

// planAutoCompleteAncestors marks a parent done once all its children are
// terminal (done or dropped). A blocked parent stays blocked until resolved.
func planAutoCompleteAncestors(nodes []PlanStep, id string) bool {
	for i := range nodes {
		if nodes[i].ID == id {
			return true
		}
		if planAutoCompleteAncestors(nodes[i].Children, id) {
			if len(nodes[i].Children) > 0 && (nodes[i].Status == "pending" || nodes[i].Status == "in_progress") && planAllTerminal(nodes[i].Children) {
				nodes[i].Status = "done"
			}
			return true
		}
	}
	return false
}

func planMarkSubtreeDropped(n *PlanStep) {
	if n == nil {
		return
	}
	n.Status = "dropped"
	for i := range n.Children {
		planMarkSubtreeDropped(&n.Children[i])
	}
}

func planDefaultActiveID(nodes []PlanStep) string {
	for i := range nodes {
		if len(nodes[i].Children) == 0 && nodes[i].Status == "in_progress" {
			return nodes[i].ID
		}
		if id := planDefaultActiveID(nodes[i].Children); id != "" {
			return id
		}
	}
	return ""
}

func planStats(nodes []PlanStep) (done, total int) {
	for i := range nodes {
		total++
		if nodes[i].Status == "done" {
			done++
		}
		d, t := planStats(nodes[i].Children)
		done += d
		total += t
	}
	return done, total
}

func planStepSchema(depth int) map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	props := map[string]any{
		"step":   str("Task text"),
		"status": str("pending, in_progress, done, blocked, or dropped; use empty string for pending"),
	}
	required := []string{"step", "status"}
	if depth > 1 {
		props["children"] = map[string]any{
			"type":        "array",
			"description": "Subtasks; use an empty array when none. Tasks can also be broken down later with update_plan op=expand.",
			"items":       planStepSchema(depth - 1),
		}
		required = append(required, "children")
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

func (a *Agent) currentPlan() []PlanStep {
	if a == nil {
		return nil
	}
	if len(a.Plan) == 0 {
		if a.Charter == nil && strings.TrimSpace(a.Cfg.SessionPath) == "" {
			return nil
		}
		if c := a.ensureCharter(); len(c.Plan) > 0 {
			a.Plan = clonePlanSteps(c.Plan)
			a.ActivePlanID = c.ActiveID
		}
	}
	return a.Plan
}

func (a *Agent) currentActivePlanID(plan []PlanStep) string {
	id := strings.TrimSpace(a.ActivePlanID)
	if id != "" {
		if n := planFind(plan, id); n != nil && len(n.Children) == 0 && n.Status == "in_progress" {
			return id
		}
	}
	return planDefaultActiveID(plan)
}

func (a *Agent) commitPlan(plan []PlanStep, activeID string) {
	a.Plan = plan
	a.ActivePlanID = activeID
	a.TaskActive = true
	a.planIdleCalls = 0
	c := a.ensureCharter()
	c.Plan = clonePlanSteps(plan)
	c.ActiveID = activeID
	_ = a.persistCharter()
	a.print(renderPlan(a.Plan, a.ActivePlanID))
}

func (a *Agent) runReplacePlanTool(args string) string {
	var p struct {
		Reason string     `json:"reason"`
		Steps  []PlanStep `json:"steps"`
	}
	if e := decodeArgs(args, &p); e != nil {
		return e.Error()
	}
	if len(p.Steps) == 0 {
		return "replace_plan error: steps must contain at least one task"
	}
	total := 0
	active := ""
	newPlan, err := buildPlanSteps(p.Steps, "", 1, 1, &total, &active)
	if err != nil {
		return "replace_plan error: " + err.Error()
	}
	reason := strings.TrimSpace(p.Reason)
	old := normalizeStoredPlan(clonePlanSteps(a.currentPlan()))
	if len(old) > 0 {
		if reason == "" {
			return "replace_plan error: reason is required when replacing an existing plan"
		}
		if reflect.DeepEqual(old, newPlan) {
			return "replace_plan error: plan unchanged; use update_plan to advance tasks"
		}
	}
	c := a.ensureCharter()
	c.Plan = clonePlanSteps(old)
	c.ActiveID = a.currentActivePlanID(old)
	rev := c.ReplacePlan(newPlan, active, reason)
	a.Plan = newPlan
	a.ActivePlanID = c.ActiveID
	a.TaskActive = true
	a.planIdleCalls = 0
	_ = a.persistCharter()
	a.print(renderPlan(a.Plan, a.ActivePlanID))
	return fmt.Sprintf("plan replaced (revision %d)", rev)
}

func (a *Agent) runUpdatePlanTool(args string) string {
	var p struct {
		Op    string     `json:"op"`
		ID    string     `json:"id"`
		Tasks []PlanStep `json:"tasks"`
	}
	if e := decodeArgs(args, &p); e != nil {
		return e.Error()
	}
	plan := clonePlanSteps(a.currentPlan())
	if len(plan) == 0 {
		return "update_plan error: no plan yet; call replace_plan first"
	}
	op := strings.ToLower(strings.TrimSpace(p.Op))
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return "update_plan error: id is required"
	}
	node := planFind(plan, id)
	if node == nil {
		return fmt.Sprintf("update_plan error: unknown task id %q", id)
	}
	active := a.currentActivePlanID(plan)
	msg := ""
	switch op {
	case "expand":
		if len(p.Tasks) == 0 {
			return "update_plan error: expand needs tasks"
		}
		if planTerminal(node.Status) {
			return fmt.Sprintf("update_plan error: task %s is %s", id, node.Status)
		}
		total := planNodeCount(plan)
		kidActive := ""
		kids, err := buildPlanSteps(p.Tasks, node.ID+".", len(node.Children)+1, planNodeDepth(plan, id, 1)+1, &total, &kidActive)
		if err != nil {
			return "update_plan error: " + err.Error()
		}
		if kidActive != "" && active != "" && active != node.ID {
			return fmt.Sprintf("update_plan error: another task is active (%s); cannot expand with an in_progress subtask", active)
		}
		node.Children = append(node.Children, kids...)
		if active == node.ID {
			active = ""
		}
		if kidActive != "" {
			active = kidActive
		}
		msg = fmt.Sprintf("task %s expanded (%d subtasks)", id, len(kids))
	case "start":
		if planTerminal(node.Status) {
			return fmt.Sprintf("update_plan error: task %s is %s", id, node.Status)
		}
		if len(node.Children) > 0 {
			return fmt.Sprintf("update_plan error: task %s has subtasks; start one of its subtasks", id)
		}
		if active != "" && active != id && !planIsDescendant(plan, active, id) {
			if an := planFind(plan, active); an != nil {
				return fmt.Sprintf("update_plan error: another task is active: %s %q; complete, block, or drop it first", active, an.Step)
			}
			return fmt.Sprintf("update_plan error: another task is active: %s", active)
		}
		planActivateAncestors(plan, id)
		node = planFind(plan, id)
		node.Status = "in_progress"
		active = id
		msg = fmt.Sprintf("task %s started: %s", id, node.Step)
		if len(node.Children) == 0 {
			msg += " (expand it into subtasks while working if it needs more than one move)"
		}
	case "complete":
		if node.Status == "done" {
			return fmt.Sprintf("update_plan error: task %s is already done", id)
		}
		if node.Status == "dropped" {
			return fmt.Sprintf("update_plan error: task %s is dropped", id)
		}
		// A parent whose subtasks are all terminal is complete by its
		// subtasks; start refuses parents, so complete must not demand
		// in_progress from it.
		kidsDone := len(node.Children) > 0 && planAllTerminal(node.Children)
		if node.Status != "in_progress" && !(node.Status == "pending" && kidsDone) {
			return fmt.Sprintf("update_plan error: task %s is %s; start it before completing", id, node.Status)
		}
		if len(node.Children) > 0 && !planAllTerminal(node.Children) {
			open := planOpenNodes(node.Children)
			return fmt.Sprintf("update_plan error: task %s has open subtasks (%s)", id, strings.Join(open, "; "))
		}
		inside := active == id || planIsDescendant(plan, id, active)
		planMarkDone(plan, id)
		planAutoCompleteAncestors(plan, id)
		if inside {
			active = ""
		}
		msg = fmt.Sprintf("task %s done", id)
	case "block":
		if planTerminal(node.Status) {
			return fmt.Sprintf("update_plan error: task %s is %s", id, node.Status)
		}
		inside := active == id || planIsDescendant(plan, id, active)
		node.Status = "blocked"
		if inside {
			active = ""
		}
		msg = fmt.Sprintf("task %s blocked", id)
	case "drop":
		if node.Status == "done" {
			return fmt.Sprintf("update_plan error: task %s is already done", id)
		}
		inside := active == id || planIsDescendant(plan, id, active)
		planMarkSubtreeDropped(node)
		planAutoCompleteAncestors(plan, id)
		if inside {
			active = ""
		}
		msg = fmt.Sprintf("task %s dropped", id)
	default:
		return "update_plan error: op must be start, complete, block, drop, or expand"
	}
	a.commitPlan(plan, a.currentActivePlanID(plan))
	return msg
}

func planNudgeFor(a *Agent, toolOK bool, idleCalls int) string {
	if a == nil {
		return ""
	}
	plan := a.currentPlan()
	if len(plan) == 0 {
		return ""
	}
	open := planOpenNodes(plan)
	if len(open) == 0 {
		return ""
	}
	activeID := a.currentActivePlanID(plan)
	activeText := ""
	if n := planFind(plan, activeID); n != nil {
		activeText = fmt.Sprintf("%s %q", n.ID, n.Step)
	}
	if !toolOK {
		return fmt.Sprintf("[plan check] A tool failed. Re-read the plan before changing course: goal, active task %s, %d open task(s) remain. Continue, adjust subtasks with update_plan, or replace_plan with a reason.", activeText, len(open))
	}
	if idleCalls >= planIdleNudgeCalls {
		return fmt.Sprintf("[plan check] Active task %s; %d open task(s) remain. Update the plan as work advances with update_plan; expand the active task if its steps are unclear.", activeText, len(open))
	}
	return ""
}
