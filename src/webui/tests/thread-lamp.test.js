"use strict";

// The sidebar lamp must be green whenever a thread runs, also when the run is
// on a thread the shell agent is not sitting on.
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
  "const THREAD_RECENT_LIMIT = 12;",
  section("  function visibleThreads(", "  function chatRefAddress("),
  section("  var threadListDrawn = \"\";", "  function loadThreads("),
].join("\n");

function makeList(threads, running, waiting) {
  class El {
    constructor(tag) {
      this.tag = tag;
      this.children = [];
      this.className = "";
      this.textContent = "";
      this.dataset = {};
      this.title = "";
      this.style = {};
    }
    appendChild(child) { this.children.push(child); return child; }
    addEventListener() {}
    set innerHTML(v) { this.html = v; this.children = []; }
    get innerHTML() { return this.html || ""; }
    get childElementCount() { return this.children.length; }
  }
  const list = new El("div");
  const showAllBtn = new El("button");
  const hint = new El("p");
  const context = {
    threadListEl: list,
    threadSearchEl: { value: "" },
    threadShowAllEl: showAllBtn,
    threadListHintEl: hint,
    threadsCache: threads,
    threadsWaiting: waiting || {},
    threadsListState: "idle",
    agentState: "idle",
    threadsShowAll: false,
    threadsSearchActive: false,
    currentThreadID: "newer",
    currentAgentInstanceID: "",
    runningThreadIDs: running,
    stoppingThreadID: "",
    callLive: false,
    renderSideChatRef() {},
    document: { createElement: (tag) => new El(tag) },
  };
  vm.runInNewContext(code, context);
  context.renderThreadListFromCache();
  list.context = context;
  list.showAllBtn = showAllBtn;
  list.hint = hint;
  return list;
}

const rows = [
  { id: "newer", title: "New thread" },
  { id: "older", title: "Running elsewhere" },
];

function lampOf(list, id) {
  const row = list.children.find((r) => r.tag === "div" && r.title === id);
  assert.ok(row, `row ${id}`);
  const open = row.children.find((c) => c.className === "thread-open");
  return open.children[0];
}

test("a thread that runs in the background gets a green lamp", () => {
  const list = makeList(rows, ["older"]);
  assert.equal(lampOf(list, "older").className, "thread-status running");
  assert.equal(lampOf(list, "newer").className, "thread-status");
});

test("every running thread shows green, not only the shell thread", () => {
  const list = makeList(rows, ["newer", "older"]);
  assert.equal(lampOf(list, "newer").className, "thread-status running");
  assert.equal(lampOf(list, "older").className, "thread-status running");
});

test("show all keeps the toggle outside the list rows", () => {
  const many = Array.from({ length: 14 }, (_, i) => ({ id: "t" + i, title: "Thread " + i }));
  const list = makeList(many, []);
  assert.equal(list.children.length, 12);
  assert.equal(list.showAllBtn.hidden, false);
  assert.equal(list.showAllBtn.textContent, "Show all (14)");
  assert.equal(list.hint.hidden, false);
  assert.ok(list.children.every((c) => c.className === "thread-item"));

  list.context.threadsShowAll = true;
  list.context.renderThreadListFromCache();
  assert.equal(list.children.length, 14);
  assert.equal(list.showAllBtn.hidden, false);
  assert.equal(list.showAllBtn.textContent, "Show recent only");
  assert.equal(list.hint.hidden, true);
});

test("few threads hide the show all controls", () => {
  const list = makeList(rows, []);
  assert.equal(list.showAllBtn.hidden, true);
  assert.equal(list.hint.hidden, true);
});

test("a chat with active watches shows the yellow waiting lamp and tooltip", () => {
  const list = makeList(rows, [], { older: "watch" });
  const lamp = lampOf(list, "older");
  assert.equal(lamp.className, "thread-status waiting");
  assert.equal(lamp.title, "Waiting for a watch");
  assert.equal(lampOf(list, "newer").className, "thread-status");
  assert.equal(lampOf(list, "newer").title, "");
});

test("the waiting tooltip names the wake source from the shared state", () => {
  const message = makeList(rows, [], { older: "message" });
  assert.equal(lampOf(message, "older").className, "thread-status waiting");
  assert.equal(lampOf(message, "older").title, "Waiting for a message");
  const alarm = makeList(rows, [], { older: "alarm" });
  assert.equal(lampOf(alarm, "older").className, "thread-status waiting");
  assert.equal(lampOf(alarm, "older").title, "Waiting for an alarm");
  const approval = makeList(rows, [], { older: "approval" });
  assert.equal(lampOf(approval, "older").className, "thread-status waiting");
  assert.equal(lampOf(approval, "older").title, "Waiting for approval");
});

test("a running chat keeps the green lamp even with active watches", () => {
  const list = makeList(rows, ["older"], { older: "watch" });
  const lamp = lampOf(list, "older");
  assert.equal(lamp.className, "thread-status running");
  assert.equal(lamp.title, "");
});

test("stopping keeps its lamp over a waiting chat", () => {
  const list = makeList(rows, [], { older: "watch" });
  list.context.stoppingThreadID = "older";
  list.context.renderThreadListFromCache();
  const lamp = lampOf(list, "older");
  assert.equal(lamp.className, "thread-status stopping");
  assert.equal(lamp.title, "Stopping");
});

test("a chat with only disabled watches has no waiting flag and stays idle", () => {
  const list = makeList(rows, [], {});
  assert.equal(lampOf(list, "older").className, "thread-status");
  assert.equal(lampOf(list, "older").title, "");
});

test("toggling the watch flag redraws the lamp", () => {
  const list = makeList(rows, [], {});
  assert.equal(lampOf(list, "older").className, "thread-status");
  list.context.threadsWaiting = { older: "watch" };
  list.context.renderThreadListFromCache();
  assert.equal(lampOf(list, "older").className, "thread-status waiting");
  assert.equal(lampOf(list, "older").title, "Waiting for a watch");
  list.context.threadsWaiting = {};
  list.context.renderThreadListFromCache();
  assert.equal(lampOf(list, "older").className, "thread-status");
  assert.equal(lampOf(list, "older").title, "");
});

test("renderThreadList stores payload.waiting and resets it on each payload", () => {
  const list = makeList(rows, [], {});
  list.context.renderThreadList({ threads: rows, current: "newer", state: "idle", waiting: { older: "watch" } });
  assert.equal(lampOf(list, "older").className, "thread-status waiting");
  list.context.renderThreadList({ threads: rows, current: "newer", state: "idle" });
  assert.equal(lampOf(list, "older").className, "thread-status");
});

test("a running chat while an agent is open stays running, not waiting", () => {
  const list = makeList(rows, ["older"], { older: "watch" });
  list.context.currentAgentInstanceID = "agent-1";
  list.context.renderThreadListFromCache();
  // The green lamp stays suppressed while an agent is open (existing behaviour),
  // but a running chat never falls back to the waiting lamp.
  assert.equal(lampOf(list, "older").className, "thread-status");
  assert.equal(lampOf(list, "older").title, "");
});
