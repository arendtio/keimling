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
  section("  var threadListDrawn = \"\";", "  function renderThreadList("),
].join("\n");

function makeList(threads, running) {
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
  const context = {
    threadListEl: list,
    threadSearchEl: { value: "" },
    threadsCache: threads,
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
