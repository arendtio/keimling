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

function picker() {
  const sandbox = {};
  vm.runInNewContext(section("  function approvalForView(", "  function showApproval("), sandbox);
  return sandbox.approvalForView;
}

// The sidebar list and the composer dialog must agree on which question belongs
// to the chat on screen; otherwise the dialog waits for an event that names it.
test("the approval of the open chat is picked from the shared list", () => {
  const approvalForView = picker();
  const list = [
    { thread_id: "other", tool: "exec" },
    { thread_id: "mine", tool: "write_file" },
  ];
  assert.equal(approvalForView(list, "mine", "").tool, "write_file");
  assert.equal(approvalForView(list, "missing", ""), null);
  assert.equal(approvalForView([], "mine", ""), null);
});

test("an agent view matches by instance, not by thread id", () => {
  const approvalForView = picker();
  const list = [
    { thread_id: "mine", agent_instance_id: "other-agent" },
    { thread_id: "main", agent_instance_id: "this-agent" },
  ];
  assert.equal(approvalForView(list, "mine", "this-agent").agent_instance_id, "this-agent");
  assert.equal(approvalForView(list, "mine", "gone-agent"), null);
});

// The button used to post {allow} without a chat, so the server answered the
// wrong run and the dialog stayed. It must name the approval it shows.
test("the dialog decides with the approval it shows", () => {
  assert.ok(app.includes("decideApproval(shownApproval"), "decide() must use the shown approval");
  assert.ok(!app.includes("body: JSON.stringify({ allow: allow })"), "a decision without a chat id is back");
});

test("the buttons follow the visible dialog, not a lagging state event", () => {
  assert.ok(app.includes("var canDecide = !!shownApproval || waiting;"));
});

// Both views paint from one answer, so the chat cannot lag behind the sidebar.
test("one list feeds the sidebar and the dialog", () => {
  const load = section("  function loadApprovals()", "  function renderGateways(");
  assert.ok(load.includes("renderApprovals(list)"), "the sidebar list is missing");
  assert.ok(load.includes("approvalForView(list, currentThreadID, currentAgentInstanceID)"), "the dialog is not fed from the same answer");
});
