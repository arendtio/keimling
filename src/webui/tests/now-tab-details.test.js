"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
function section(start, end) {
  const a = app.indexOf(start);
  const b = app.indexOf(end, a);
  assert.ok(a >= 0 && b > a, `missing app section: ${start}`);
  return app.slice(a, b);
}
const code = [
  section("  function budgetLabelText(", "  function renderContextDialog("),
  section("  function agentPhaseLabel(", "  var agentBoardDrawn"),
].join("\n");
const timingsCode = section("  // Timings tab:", "  function loadSession(");

class El {
  constructor(tag) {
    this.tag = tag;
    this.children = [];
    this.style = {};
    this.className = "";
    this.dataset = {};
    this.hidden = false;
    this.textContent = "";
    this.html = "";
    const classes = new Set();
    this.classes = classes;
    this.classList = {
      add: (c) => classes.add(c),
      remove: (c) => classes.delete(c),
      contains: (c) => classes.has(c),
      toggle: (c, on) => { if (on === undefined ? !classes.has(c) : on) classes.add(c); else classes.delete(c); },
    };
  }
  set innerHTML(value) { this.html = value; this.children = []; }
  get innerHTML() { return this.html; }
  get childElementCount() { return this.children.length; }
  appendChild(child) { this.children.push(child); return child; }
  addEventListener(type, fn) { (this.listeners || (this.listeners = {}))[type] = fn; }
  click() { if (this.listeners && this.listeners.click) this.listeners.click(); }
}

function makeNow({ sideTab = "now" } = {}) {
  const nodes = new Map();
  const lookups = [];
  const attached = [];
  let clock = Date.now();
  let nextTimer = 0;
  const timers = [];
  const RealDate = Date;
  class FakeDate extends RealDate {
    constructor(...args) { if (args.length === 0) super(clock); else super(...args); }
    static now() { return clock; }
  }
  const sandbox = {
    sideTab: sideTab,
    Date: FakeDate,
    setTimeout(fn, delay) {
      const id = ++nextTimer;
      timers.push({ id, fn, delay, live: true });
      return id;
    },
    clearTimeout(id) {
      const timer = timers.find((entry) => entry.id === id);
      if (timer) timer.live = false;
    },
    attachAgent(id) { attached.push(id); },
    document: {
      getElementById(id) {
        lookups.push(id);
        return nodes.get(id) || null;
      },
      createElement(tag) { return new El(tag); },
    },
  };
  const byID = (id) => {
    if (!nodes.has(id)) nodes.set(id, new El("div"));
    return nodes.get(id);
  };
  ["budget-label", "budget-fill", "now-budget-label", "now-budget-fill", "now-agents", "now-agents-empty", "now-watches", "now-watches-empty"]
    .forEach(byID);
  vm.createContext(sandbox);
  vm.runInContext(code, sandbox);
  return {
    sandbox,
    nodes,
    lookups,
    attached,
    renderBudget(budget) {
      lookups.length = 0;
      sandbox.__budget = budget;
      vm.runInContext("renderNowBudget(__budget)", sandbox);
      return { label: nodes.get("now-budget-label").textContent, fill: nodes.get("now-budget-fill") };
    },
    renderAgents(list) {
      sandbox.__list = list;
      vm.runInContext("renderNowAgents(__list)", sandbox);
      return nodes.get("now-agents");
    },
    renderWatches(list) {
      sandbox.__watches = list;
      vm.runInContext("renderNowWatches(__watches)", sandbox);
      return nodes.get("now-watches");
    },
    setTab(tab) { sandbox.sideTab = tab; },
    clockNow() { return clock; },
    pendingTimers() { return timers.filter((entry) => entry.live); },
    advance(ms) {
      clock += ms;
      const timer = timers.find((entry) => entry.live);
      if (!timer) return;
      timer.live = false;
      timer.fn();
    },
  };
}

test("the Now budget repeats the Context tab wording from the same payload", () => {
  const now = makeNow();
  const { label, fill } = now.renderBudget({
    used: 12345, limit: 100000, used_pct: 12.345, remaining: 87655, source: "measured", warn: false,
  });
  assert.equal(label, "used 12345 / 100000 (12.3%) · remaining 87655 · measured");
  assert.equal(fill.style.width, "12.345%");
  assert.equal(fill.classes.has("warn"), false);
  assert.deepEqual(now.lookups, ["now-budget-label", "now-budget-fill"]);
});

test("the Now budget shows the warn fill when the limit is passed", () => {
  const now = makeNow();
  const { label, fill } = now.renderBudget({ used: 120000, limit: 100000, used_pct: 120, remaining: -20000, warn: true });
  assert.equal(label, "used 120000 / 100000 (120.0%) · remaining -20000 · estimate");
  assert.equal(fill.style.width, "100%");
  assert.equal(fill.classes.has("warn"), true);
});

test("the Now budget clamps a negative fill to zero width", () => {
  const now = makeNow();
  const { fill } = now.renderBudget({ used: 10, limit: 100, used_pct: -5 });
  assert.equal(fill.style.width, "0%");
});

test("the Now tab lists running and waiting agents and hides idle ones", () => {
  const now = makeNow();
  const list = now.renderAgents([
    { id: "idle", name: "Ada", recipe_name: "Analyst", phase: "idle" },
    { id: "run", name: "Bo", recipe_name: "Builder", phase: "running" },
    { id: "call", name: "Cy", recipe_id: "ops", phase: "idle", call: true },
    { id: "wait", name: "Di", phase: "waiting", waiting: "watch" },
    { id: "paused", name: "El", phase: "paused" },
  ]);
  assert.deepEqual(list.children.map((row) => row.children[1].textContent),
    ["Running", "On a call", "Waiting for a watch"]);
  assert.deepEqual(list.children.map((row) => row.children[0].children[0].textContent), ["Bo", "Cy", "Di"]);
  assert.deepEqual(list.children.map((row) => row.children[0].children[1].textContent), ["Builder", "ops", "Definition"]);
  assert.equal(now.nodes.get("now-agents-empty").hidden, true);
});

test("a Now row is the same card the Agents view draws", () => {
  const now = makeNow();
  const list = now.renderAgents([{ id: "run", name: "Bo", recipe_name: "Builder", phase: "running" }]);
  const row = list.children[0];
  assert.equal(row.className, "agent-board-row");
  assert.equal(row.children[0].className, "agent-board-open");
  assert.equal(row.children[1].className, "agent-phase running");
});

test("an empty Now list keeps the quiet hint", () => {
  const now = makeNow();
  const list = now.renderAgents([{ id: "idle", name: "Ada", phase: "idle" }]);
  assert.equal(list.children.length, 0);
  assert.equal(now.nodes.get("now-agents-empty").hidden, false);
});

test("a Now row opens the same agent as the board", () => {
  const now = makeNow();
  const list = now.renderAgents([{ id: "run", name: "Bo", phase: "running" }]);
  list.children[0].children[0].click();
  assert.deepEqual(now.attached, ["run"]);
});

test("the Now agent list is left alone while another tab is shown", () => {
  const now = makeNow({ sideTab: "agents" });
  const list = now.renderAgents([{ id: "run", name: "Bo", phase: "running" }]);
  assert.equal(list.children.length, 0);
  assert.deepEqual(now.attached, []);
});

test("the Now tab lists this chat's watches with their waking side", () => {
  const now = makeNow();
  const list = now.renderWatches([
    { id: "watch-1", kind: "time", fire_at: new Date(Date.now() + 90 * 60000).toISOString(), message: "check the build" },
    { id: "watch-2", kind: "file", path: "/tmp/log", message: "watch the log" },
  ]);
  assert.deepEqual(list.children.map((row) => row.children[0].textContent), ["in 2h", "on /tmp/log"]);
  assert.deepEqual(list.children.map((row) => row.children[1].textContent), ["check the build", "watch the log"]);
  assert.equal(now.nodes.get("now-watches-empty").hidden, true);
});

test("a recurring watch shows its interval next to the next fire time", () => {
  const now = makeNow();
  const list = now.renderWatches([
    { id: "watch-3", kind: "interval", every: "30m", fire_at: new Date(Date.now() + 60000).toISOString(), message: "poll the queue" },
  ]);
  assert.equal(list.children[0].children[0].textContent, "every 30m · in 1m");
});

test("a timed watch shows a live countdown right before its Off button", () => {
  const now = makeNow();
  const base = now.clockNow();
  const list = now.renderWatches([
    { id: "watch-c", kind: "time", fire_at: new Date(base + 62000).toISOString(), message: "check" },
  ]);
  const row = list.children[0];
  assert.equal(row.children.length, 4);
  assert.equal(row.children[2].className, "now-watch-count");
  assert.equal(row.children[2].textContent, "1m 02s");
  assert.equal(row.children[3].textContent, "Off");
  assert.equal(now.pendingTimers().length, 1);
  assert.equal(now.pendingTimers()[0].delay, 1000);
  now.advance(1000);
  assert.equal(row.children[2].textContent, "1m 01s");
  assert.equal(now.pendingTimers()[0].delay, 1000);
});

test("a file watch has no countdown", () => {
  const now = makeNow();
  const list = now.renderWatches([
    { id: "watch-f", kind: "file", path: "/tmp/log", message: "watch the log" },
  ]);
  assert.equal(list.children[0].children.length, 3);
  assert.equal(list.children[0].children[0].textContent, "on /tmp/log");
});

test("watch countdown precision and update rate follow the remaining time", () => {
  const now = makeNow();
  const base = now.clockNow();
  const label = (ms) => vm.runInContext("watchCountdownLabel(" + ms + ")", now.sandbox);
  assert.equal(label(45000), "45s");
  assert.equal(label(62000), "1m 02s");
  assert.equal(label(3599000), "59m 59s");
  assert.equal(label(3600000), "1h 00m");
  assert.equal(label(2 * 86400000 + 3 * 3600000), "2d 03h");
  let list = now.renderWatches([
    { id: "watch-h", kind: "time", fire_at: new Date(base + 90 * 60000).toISOString(), message: "hour" },
  ]);
  assert.equal(list.children[0].children[2].textContent, "1h 30m");
  assert.equal(now.pendingTimers()[0].delay, 15000);
  list = now.renderWatches([
    { id: "watch-d", kind: "time", fire_at: new Date(base + 2 * 86400000 + 3 * 3600000).toISOString(), message: "day" },
  ]);
  assert.equal(list.children[0].children[2].textContent, "2d 03h");
  assert.equal(now.pendingTimers()[0].delay, 60000);
});

test("an empty watch list keeps the quiet hint", () => {
  const now = makeNow();
  const list = now.renderWatches([]);
  assert.equal(list.children.length, 0);
  assert.equal(now.nodes.get("now-watches-empty").hidden, false);
});

test("the Now watch list is left alone while another tab is shown", () => {
  const now = makeNow({ sideTab: "agents" });
  const list = now.renderWatches([{ id: "watch-1", message: "check the build" }]);
  assert.equal(list.children.length, 0);
});

test("the Now timing block renders only the global chart while Timings keeps per-turn charts", () => {
  const nodes = new Map();
  const sandbox = {
    document: {
      getElementById(id) { return nodes.get(id) || null; },
      createElement(tag) { return new El(tag); },
    },
  };
  ["now-timings", "timings-total", "timings-turns"].forEach((id) => nodes.set(id, new El("div")));
  vm.createContext(sandbox);
  vm.runInContext(timingsCode, sandbox);
  sandbox.timingsTurns = [{ started: "2026-01-01T00:00:00.000Z", ms: { waiting: 100, answer: 300 } }];
  vm.runInContext("renderTimingsView()", sandbox);

  for (const id of ["now-timings", "timings-total"]) {
    const children = nodes.get(id).children;
    assert.deepEqual(children.map((child) => child.className), ["timing-head", "timing-bar", "timing-rows"]);
    assert.equal(children.some((child) => child.className === "timing-turn"), false);
  }
  assert.deepEqual(nodes.get("timings-turns").children.map((child) => child.className), ["timing-turn"]);
});

test("the Now blocks keep their own ids and follow the Performance block", () => {
  const ids = ["now-budget-label", "now-budget-fill", "now-approvals", "now-timings", "now-watches", "now-watches-empty", "now-agents", "now-agents-empty"];
  ids.forEach((id) => {
    const count = (html.match(new RegExp('id="' + id + '"', "g")) || []).length;
    assert.equal(count, 1, `expected one #${id}`);
  });
  assert.equal((html.match(/id="budget-fill"/g) || []).length, 1);
  const perf = html.indexOf('id="side-perf"');
  const budget = html.indexOf('id="now-budget-label"');
  const plan = html.indexOf('id="side-plan"');
  const approvals = html.indexOf('id="now-approvals"');
  const timings = html.indexOf('id="now-timings"');
  const watches = html.indexOf('id="now-watches"');
  const agents = html.indexOf('id="now-agents"');
  assert.ok(perf > 0 && budget > perf && plan > budget && approvals > plan && timings > approvals && watches > timings && agents > watches);
});
