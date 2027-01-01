"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
function section(start, end) {
  const a = app.indexOf(start);
  const b = app.indexOf(end, a);
  assert.ok(a >= 0 && b > a, `missing app section: ${start}`);
  return app.slice(a, b);
}
const code = [
  section("  function agentPhaseLabel(", "  // The same fields"),
  section("  // Overview overlay:", "  function renderOverview("),
].join("\n");
const sandbox = {};
vm.runInNewContext(code, sandbox);

test("overview groups threads and agents by workspace, newest first", () => {
  const groups = sandbox.overviewGroups({
    threads: [
      { id: "t1", title: "Chat A", workspace_id: "w1", workspace_name: "Alpha", updated_at: "2026-12-24T09:00:00Z", running: true },
      { id: "t2", title: "Chat B", workspace_id: "w2", workspace_name: "Beta", updated_at: "2026-12-24T08:00:00Z" },
    ],
    agents: [
      { id: "a1", name: "Ada", recipe_name: "Reviewer", workspace_id: "w1", workspace_name: "Alpha", updated_at: "2026-12-24T10:00:00Z", phase: "waiting", waiting: "alarm" },
    ],
  });
  assert.equal(groups.length, 2);
  assert.equal(groups[0].workspace_name, "Alpha");
  assert.equal(JSON.stringify(groups[0].items.map((i) => [i.kind, i.id])), JSON.stringify([["agent", "a1"], ["thread", "t1"]]));
  assert.equal(JSON.stringify(groups[1].items.map((i) => i.id)), JSON.stringify(["t2"]));
});

test("overview status names what is running, waiting, or needs you", () => {
  assert.equal(sandbox.overviewStatus({ kind: "thread", running: true }).label, "Running");
  assert.equal(sandbox.overviewStatus({ kind: "thread" }).label, "Idle");
  const need = sandbox.overviewStatus({ kind: "thread", needs_you: true, approval_tool: "exec" });
  assert.equal(need.label, "Needs you · exec");
  assert.equal(need.cls, "awaiting_approval");
  assert.equal(sandbox.overviewStatus({ kind: "agent", phase: "waiting", waiting: "alarm" }).label, "Waiting for an alarm");
  assert.equal(sandbox.overviewStatus({ kind: "agent", phase: "running" }).cls, "running");
});

test("agent phase label names every waiting reason", () => {
  assert.equal(sandbox.agentPhaseLabel({ phase: "running" }), "Running");
  assert.equal(sandbox.agentPhaseLabel({ phase: "paused" }), "Paused");
  assert.equal(sandbox.agentPhaseLabel({ phase: "idle" }), "Idle");
  assert.equal(sandbox.agentPhaseLabel({ phase: "waiting", waiting: "message" }), "Waiting for a message");
  assert.equal(sandbox.agentPhaseLabel({ phase: "waiting", waiting: "alarm" }), "Waiting for an alarm");
  assert.equal(sandbox.agentPhaseLabel({ phase: "waiting", waiting: "watch" }), "Waiting for a watch");
  assert.equal(sandbox.agentPhaseLabel({ phase: "waiting", waiting: "approval" }), "Waiting for approval");
});

test("overview order stays frozen while open until reset", () => {
  const stable = { groups: [], items: [] };
  const first = sandbox.overviewGroups({
    threads: [
      { id: "t1", title: "A", workspace_id: "w1", workspace_name: "Alpha", updated_at: "2026-12-24T09:00:00Z" },
      { id: "t2", title: "B", workspace_id: "w2", workspace_name: "Beta", updated_at: "2026-12-24T08:00:00Z" },
    ],
    agents: [
      { id: "a1", name: "Ada", workspace_id: "w1", workspace_name: "Alpha", updated_at: "2026-12-24T10:00:00Z", phase: "idle" },
    ],
  }, stable);
  assert.equal(JSON.stringify(first[0].items.map((i) => i.id)), JSON.stringify(["a1", "t1"]));
  // t1 becomes active and would sort above a1; the open overlay keeps the first order.
  const second = sandbox.overviewGroups({
    threads: [
      { id: "t1", title: "A", workspace_id: "w1", workspace_name: "Alpha", updated_at: "2026-12-24T11:00:00Z", running: true },
      { id: "t2", title: "B", workspace_id: "w2", workspace_name: "Beta", updated_at: "2026-12-24T11:00:00Z" },
    ],
    agents: [
      { id: "a1", name: "Ada", workspace_id: "w1", workspace_name: "Alpha", updated_at: "2026-12-24T10:00:00Z", phase: "idle" },
    ],
  }, stable);
  assert.equal(second[0].workspace_name, "Alpha");
  assert.equal(JSON.stringify(second[0].items.map((i) => i.id)), JSON.stringify(["a1", "t1"]));
  assert.equal(second[1].workspace_name, "Beta");
});

test("overview search score clamps into a percentage", () => {
  assert.equal(sandbox.overviewScorePct(0.876), 88);
  assert.equal(sandbox.overviewScorePct(0), 0);
  assert.equal(sandbox.overviewScorePct(2), 100);
  assert.equal(sandbox.overviewScorePct(-1), 0);
  assert.equal(sandbox.overviewScorePct(NaN), 0);
});

test("overview slider spans 1 minute to a week and lands on 48h by default", () => {
  assert.equal(sandbox.overviewMinutesFromSlider(0), 1);
  assert.equal(sandbox.overviewMinutesFromSlider(1000), 7 * 24 * 60);
  const pos = sandbox.overviewSliderFromMinutes(48 * 60);
  const back = sandbox.overviewMinutesFromSlider(pos);
  assert.ok(back >= 47 * 60 && back <= 49 * 60, `roundtrip got ${back}`);
  assert.equal(sandbox.overviewRangeLabel(48 * 60), "48 h");
  assert.equal(sandbox.overviewRangeLabel(1), "1 min");
  assert.equal(sandbox.overviewRangeLabel(7 * 24 * 60), "7 d");
});
