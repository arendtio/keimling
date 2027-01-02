package main

import (
	"strings"
	"testing"
)

func TestPlanTreeReplaceAndIncrementalUpdates(t *testing.T) {
	a := &Agent{}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"prepare","status":"pending"},{"step":"ship","status":"pending"}]}`); got != "plan replaced (revision 1)" {
		t.Fatalf("replace_plan: %q", got)
	}
	if len(a.Plan) != 2 || a.Plan[0].ID != "1" || a.Plan[1].ID != "2" {
		t.Fatalf("plan ids: %+v", a.Plan)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1","tasks":[]}`); !strings.Contains(got, "task 1 started") {
		t.Fatalf("start: %q", got)
	}
	if a.Plan[0].Status != "in_progress" || a.ActivePlanID != "1" {
		t.Fatalf("active after start: %+v active=%q", a.Plan, a.ActivePlanID)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"expand","id":"1","tasks":[{"step":"write notes","status":""},{"step":"verify notes","status":""}]}`); !strings.Contains(got, "expanded (2 subtasks)") {
		t.Fatalf("expand: %q", got)
	}
	if len(a.Plan[0].Children) != 2 || a.Plan[0].Children[0].ID != "1.1" || a.Plan[0].Children[1].ID != "1.2" {
		t.Fatalf("children: %+v", a.Plan[0].Children)
	}
	if a.ActivePlanID != "" {
		t.Fatalf("expanding the active task clears the active leaf until a subtask starts: %q", a.ActivePlanID)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1.1","tasks":[]}`); !strings.Contains(got, "task 1.1 started") {
		t.Fatalf("start child: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"2","tasks":[]}`); !strings.Contains(got, "another task is active: 1.1") {
		t.Fatalf("second active task must be refused: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1.2","tasks":[]}`); !strings.Contains(got, "start it before completing") {
		t.Fatalf("completing a pending task must be refused: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1","tasks":[]}`); !strings.Contains(got, "open subtasks") {
		t.Fatalf("parent with open subtasks must be refused: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1.1","tasks":[]}`); got != "task 1.1 done" {
		t.Fatalf("complete child: %q", got)
	}
	if a.ActivePlanID != "" {
		t.Fatalf("completing active clears it: %q", a.ActivePlanID)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1.2","tasks":[]}`); !strings.Contains(got, "started") {
		t.Fatalf("start sibling: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1.2","tasks":[]}`); got != "task 1.2 done" {
		t.Fatalf("complete sibling: %q", got)
	}
	if a.Plan[0].Status != "done" {
		t.Fatalf("parent auto-completes when all children are done: %+v", a.Plan[0])
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"2","tasks":[]}`); !strings.Contains(got, "task 2 started") {
		t.Fatalf("start second top-level task: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"2","tasks":[]}`); got != "task 2 done" {
		t.Fatalf("complete second: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"9","tasks":[]}`); !strings.Contains(got, "unknown task id") {
		t.Fatalf("unknown id: %q", got)
	}
}

func TestReplacePlanArchivesOldPlanAndRequiresReason(t *testing.T) {
	a := &Agent{}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"first","status":"pending"},{"step":"second","status":"pending"}]}`); got != "plan replaced (revision 1)" {
		t.Fatalf("initial replace: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1","tasks":[]}`); !strings.Contains(got, "started") {
		t.Fatalf("start: %q", got)
	}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"new","status":"pending"}]}`); !strings.Contains(got, "reason is required") {
		t.Fatalf("replace without reason must fail: %q", got)
	}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"same","steps":[{"step":"first","status":"in_progress"},{"step":"second","status":"pending"}]}`); !strings.Contains(got, "plan unchanged") {
		t.Fatalf("no-op replace must fail: %q", got)
	}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"scope changed","steps":[{"step":"new","status":"pending"}]}`); got != "plan replaced (revision 2)" {
		t.Fatalf("replan: %q", got)
	}
	c := a.ensureCharter()
	if c.PlanRevision != 2 || len(c.PlanHistory) != 1 {
		t.Fatalf("revision history: %d %+v", c.PlanRevision, c.PlanHistory)
	}
	prev := c.PlanHistory[0]
	if prev.Revision != 1 || prev.Reason != "scope changed" || len(prev.Plan) != 2 || prev.Plan[0].Step != "first" || prev.ActiveID != "1" {
		t.Fatalf("archived plan: %+v", prev)
	}
	md := c.RenderMarkdown()
	if !strings.Contains(md, "## Previous plan (revision 1, replaced: scope changed)") || !strings.Contains(md, "new") {
		t.Fatalf("markdown: %s", md)
	}
	// An incremental update must not create a revision or history entry.
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1","tasks":[]}`); !strings.Contains(got, "started") {
		t.Fatalf("start new task: %q", got)
	}
	if a.ensureCharter().PlanRevision != 2 || len(a.ensureCharter().PlanHistory) != 1 {
		t.Fatal("update_plan must not rewrite plan history")
	}
}

func TestPlanBlockedDroppedAndFinishGuard(t *testing.T) {
	a := &Agent{}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"work","status":"pending"},{"step":"leftover","status":"pending"}]}`); got != "plan replaced (revision 1)" {
		t.Fatalf("replace_plan: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1","tasks":[]}`); !strings.Contains(got, "started") {
		t.Fatalf("start: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"block","id":"1","tasks":[]}`); got != "task 1 blocked" {
		t.Fatalf("block: %q", got)
	}
	if a.ActivePlanID != "" {
		t.Fatalf("blocking active clears it: %q", a.ActivePlanID)
	}
	if got := runPlanTool(t, a, "finish_task", `{"status":"done","summary":"Everything is verified and documented in report.md now."}`); !strings.Contains(got, "plan steps are not done") {
		t.Fatalf("blocked task must still block finish: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1","tasks":[]}`); !strings.Contains(got, "started") {
		t.Fatalf("restart blocked task: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"drop","id":"1","tasks":[]}`); got != "task 1 dropped" {
		t.Fatalf("drop: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"drop","id":"2","tasks":[]}`); got != "task 2 dropped" {
		t.Fatalf("drop second: %q", got)
	}
	if got := runPlanTool(t, a, "finish_task", `{"status":"done","summary":"Everything is verified and documented in report.md now."}`); got != "task status recorded: done" {
		t.Fatalf("dropped tasks do not block finish: %q", got)
	}
}

func TestPlanNudgeOnFailureAndIdleStreak(t *testing.T) {
	a := &Agent{}
	if got := planNudgeFor(a, false, 1); got != "" {
		t.Fatalf("no plan needs no nudge: %q", got)
	}
	if got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"work","status":"pending"}]}`); got != "plan replaced (revision 1)" {
		t.Fatalf("replace_plan: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"start","id":"1","tasks":[]}`); !strings.Contains(got, "started") {
		t.Fatalf("start: %q", got)
	}
	if got := planNudgeFor(a, false, 1); !strings.Contains(got, "Re-read the plan") || !strings.Contains(got, `1 "work"`) {
		t.Fatalf("failure nudge: %q", got)
	}
	if got := planNudgeFor(a, true, planIdleNudgeCalls); !strings.Contains(got, "open task(s) remain") {
		t.Fatalf("idle nudge: %q", got)
	}
	if got := planNudgeFor(a, true, 1); got != "" {
		t.Fatalf("early call needs no idle nudge: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1","tasks":[]}`); got != "task 1 done" {
		t.Fatalf("complete: %q", got)
	}
	if got := planNudgeFor(a, false, 1); got != "" {
		t.Fatalf("finished plan needs no nudge: %q", got)
	}
}

// A parent that is in_progress while one subtask runs is the state update_plan
// itself produces (start activates ancestors), so replace_plan must accept it
// and the parent must complete once its subtasks are terminal.
func TestPlanParentCompleteRoundTrip(t *testing.T) {
	a := &Agent{}
	got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"parent","status":"in_progress","children":[{"step":"child","status":"in_progress","children":[]},{"step":"sibling","status":"done","children":[]}]}]}`)
	if got != "plan replaced (revision 1)" {
		t.Fatalf("replace_plan with in_progress parent: %q", got)
	}
	if a.ActivePlanID != "1.1" {
		t.Fatalf("active leaf should be the in_progress subtask: %q", a.ActivePlanID)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1.1","tasks":[]}`); got != "task 1.1 done" {
		t.Fatalf("complete subtask: %q", got)
	}
	if a.Plan[0].Status != "done" {
		t.Fatalf("parent should auto-complete once subtasks are terminal: %+v", a.Plan[0])
	}
	// Two in_progress leaves stay rejected.
	if _, err := buildPlanSteps([]PlanStep{
		{Step: "a", Status: "in_progress"},
		{Step: "b", Status: "in_progress"},
	}, "", 1, 1, new(int), new(string)); err == nil {
		t.Fatal("two in_progress leaves must be rejected")
	}
}

// A pending parent whose subtasks are all terminal can be completed directly;
// start refuses parents, so complete must not require in_progress there.
func TestPlanCompleteParentWithDoneChildren(t *testing.T) {
	a := &Agent{}
	got := runPlanTool(t, a, "replace_plan", `{"reason":"","steps":[{"step":"parent","status":"pending","children":[{"step":"child","status":"done","children":[]}]}]}`)
	if got != "plan replaced (revision 1)" {
		t.Fatalf("replace_plan: %q", got)
	}
	if got := runPlanTool(t, a, "update_plan", `{"op":"complete","id":"1","tasks":[]}`); got != "task 1 done" {
		t.Fatalf("complete parent with done children: %q", got)
	}
}
