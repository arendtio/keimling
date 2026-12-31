"use strict";

// Gateways tab: compact table rows, a master "All" Inspect switch and a tighter
// Waiting list. The Escalations tab shares .escalation-list / .escalation-item
// and must keep its card look and spacing.

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

const start = app.indexOf("  var gatewayAllBusy = false;");
const end = app.indexOf("  function decideGateway(", start);
assert.ok(start >= 0 && end > start, "gateway render helpers must exist");
const code = app.slice(start, end);

function rule(selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = css.match(new RegExp("(?:^|\\n)" + escaped + "\\s*\\{([^}]*)\\}"));
  assert.ok(m, `missing CSS rule: ${selector}`);
  return m[1];
}

function fakeElement(tag) {
  const el = {
    tagName: String(tag).toUpperCase(),
    className: "",
    title: "",
    type: "",
    checked: false,
    disabled: false,
    indeterminate: false,
    hidden: false,
    innerHTML: "",
    children: [],
    listeners: {},
    appendChild(child) { this.children.push(child); return child; },
    addEventListener(type, fn) { (this.listeners[type] = this.listeners[type] || []).push(fn); },
    dispatch(type) { (this.listeners[type] || []).forEach((fn) => fn()); },
  };
  let text = "";
  Object.defineProperty(el, "textContent", {
    get() { return text; },
    set(value) {
      text = String(value);
      if (value === "") el.children = [];
    },
  });
  return el;
}

function descendants(el, out) {
  out = out || [];
  el.children.forEach((child) => {
    if (child && child.tagName) out.push(child);
    if (child && child.children) descendants(child, out);
  });
  return out;
}

function byClass(el, cls) {
  return descendants(el).filter((node) => String(node.className).split(/\s+/).includes(cls));
}

function setup(options) {
  const opts = options || {};
  const mounts = {
    "gateway-edges": fakeElement("ul"),
    "gateway-pending": fakeElement("ul"),
    "gateway-pending-empty": fakeElement("p"),
    "gateway-inspect-all": fakeElement("input"),
  };
  mounts["gateway-inspect-all"].type = "checkbox";
  const tabButton = fakeElement("button");
  const live = [];
  const ctx = {
    document: {
      getElementById(id) { return mounts[id] || null; },
      querySelector(sel) { return sel.indexOf('data-side="gateways"') >= 0 ? tabButton : null; },
      createElement(tag) {
        const el = fakeElement(tag);
        if (tag === "div" || tag === "span" || tag === "strong" || tag === "button" || tag === "label" || tag === "li") return el;
        return el;
      },
      createTextNode(text) { return { nodeType: 3, textContent: text }; },
    },
    apiURL(p) { return p; },
    headers() { return { "Content-Type": "application/json" }; },
    readAPIResult(r) { return r.json().then((j) => { if (!r.ok) throw new Error((j && j.error) || r.status); return j; }); },
    renderAssistantHTML(text) { return "<p>" + text + "</p>"; },
    appendLive(text) { live.push(text); },
    decideGateway(id, allow) { ctx.decisions.push([id, allow]); },
    decisions: [],
    fetch: opts.fetch || (() => Promise.resolve({ ok: true, json: () => Promise.resolve({ ok: true }) })),
    Promise,
  };
  vm.runInNewContext(code, ctx);
  return { ctx, mounts, tabButton, live };
}

function resp(json, ok) {
  return Promise.resolve({ ok: ok !== false, status: ok === false ? 500 : 200, json: () => Promise.resolve(json) });
}

function edge(from, fromName, to, toName, inspect) {
  return { from: from, from_name: fromName, to: to, to_name: toName, inspect: !!inspect };
}

function serverFetch(state, opts) {
  const o = opts || {};
  const calls = [];
  function fetch(url, init) {
    calls.push({ url: url, init: init || {} });
    if (url === "/api/gateways") {
      return resp({ edges: state.edges.map((e) => Object.assign({}, e)), pending: [] });
    }
    if (url === "/api/gateways/inspect") {
      const body = JSON.parse(init.body);
      if (o.failOn && o.failOn(body)) return Promise.resolve({ ok: false, status: 500, json: () => Promise.resolve({ error: "boom" }) });
      state.edges.forEach((e) => {
        if (e.from === body.from && e.to === body.to) e.inspect = body.inspect;
      });
      return resp({ ok: true, edges: state.edges.map((e) => Object.assign({}, e)), pending: [] });
    }
    throw new Error("unexpected fetch " + url);
  }
  return { fetch, calls };
}

test("gateways panel markup is a table plus a top master switch", () => {
  const panel = html.slice(html.indexOf('<div id="side-gateways"'), html.indexOf('<div id="side-escalations"'));
  assert.ok(panel.length > 0, "gateway panel must exist");
  // Master switch sits above the edge list, is a checkbox and starts disabled until state arrives.
  const masterAt = panel.indexOf('id="gateway-inspect-all"');
  const edgesAt = panel.indexOf('id="gateway-edges"');
  assert.ok(masterAt >= 0 && edgesAt > masterAt, "master switch must be above the edge list");
  assert.match(panel.slice(0, masterAt + 40), /<input[^>]*type="checkbox"[^>]*id="gateway-inspect-all"[^>]*disabled/);
  assert.match(panel, /<label class="gateway-all"[^>]*>[\s\S]*?id="gateway-inspect-all"[\s\S]*?<span>All<\/span>/);
  assert.match(panel, /<ul id="gateway-edges" class="gateway-table"><\/ul>/);
  assert.doesNotMatch(panel, /id="gateway-edges"[^>]*escalation-list/);
  assert.match(panel, /<ul id="gateway-pending" class="escalation-list gateway-pending-list"><\/ul>/);
  assert.match(panel, /<p id="gateway-pending-empty" class="hint">Nothing held\.<\/p>/);
  // Escalations tab keeps its own list untouched.
  const esc = html.slice(html.indexOf('<div id="side-escalations"'), html.indexOf('<div id="side-artifacts"'));
  assert.match(esc, /<ul id="escalation-list" class="escalation-list"><\/ul>/);
});

test("gateway edge table CSS is compact: hairline rows inside one container, no per-row cards", () => {
  const table = rule(".gateway-table");
  assert.match(table, /border:\s*1px solid var\(--line\);/);
  assert.match(table, /border-radius:\s*6px;/);
  assert.doesNotMatch(table, /\bgap:/);
  const row = rule(".gateway-table .gateway-edge");
  assert.match(row, /display:\s*grid;/);
  assert.match(row, /grid-template-columns:\s*minmax\(0,\s*1fr\)\s+auto;/);
  assert.match(row, /padding:\s*0\.2rem 0\.45rem;/);
  assert.match(row, /border:\s*0;/);
  assert.match(row, /border-bottom:\s*1px solid var\(--line\);/);
  assert.match(row, /border-radius:\s*0;/);
  const direction = rule(".gateway-edge .gateway-direction");
  assert.match(direction, /min-width:\s*0;/);
  assert.match(direction, /overflow:\s*hidden;/);
  assert.match(direction, /text-overflow:\s*ellipsis;/);
  assert.match(direction, /white-space:\s*nowrap;/);
  assert.match(rule(".gateway-edge label"), /white-space:\s*nowrap;/);
  // Row height: padding + border only, far below the old 0.45rem card padding + 0.5rem gap.
  assert.match(rule(".gateway-table .gateway-edge:last-child"), /border-bottom:\s*0;/);
  assert.doesNotMatch(css, /(?:^|\n)\.gateway-edge\s*\{/);

  // Waiting list is tighter than the shared escalation defaults.
  assert.match(rule("#side-gateways .gateway-pending-list"), /gap:\s*0\.25rem;/);
  const pendingItem = rule("#side-gateways .gateway-pending-list > .escalation-item");
  assert.match(pendingItem, /padding:\s*0\.35rem 0\.45rem;/);
  assert.match(pendingItem, /gap:\s*0\.15rem;/);
});

test("counter-case: Escalations tab and shared card styles keep their spacing", () => {
  assert.match(rule(".escalation-list"), /gap:\s*0\.5rem;/);
  const item = rule(".escalation-item");
  assert.match(item, /padding:\s*0\.6rem 0\.7rem;/);
  assert.match(item, /border-radius:\s*10px;/);
  const head = rule(".escalation-head");
  assert.match(head, /display:\s*flex;/);
  assert.match(app, /function renderEscalations\(list\)[\s\S]*?li\.className = "escalation-item" \+ \(e\.done \? " escalation-done" : ""\)/);
  assert.match(app, /function renderEscalations\(list\)[\s\S]*?body\.className = "escalation-body md-body";/);
  // The shared markdown-body class count stays the same (Escalations + Waiting rows).
  assert.equal((app.match(/escalation-body md-body/g) || []).length, 2);
});

test("renderGateways builds compact edge rows, master state and the Waiting list", () => {
  const { ctx, mounts, tabButton } = setup();
  ctx.renderGateways({
    edges: [
      edge("a", "Ada", "b", "Bea", false),
      edge("b", "Bea", "a", "Ada", true),
    ],
    pending: [
      { id: "h1", from: "a", from_name: "Ada", to: "b", to_name: "Bea", text: "**hi**", created_at: "2026-12-31T10:00:00Z" },
    ],
  });
  const rows = mounts["gateway-edges"].children;
  assert.equal(rows.length, 2);
  assert.equal(rows[0].className, "gateway-edge");
  const who = rows[0].children[0];
  assert.equal(who.className, "gateway-direction");
  assert.equal(who.textContent, "Ada → Bea");
  assert.equal(who.title, "Ada → Bea");
  const label = rows[0].children[1];
  assert.equal(label.tagName, "LABEL");
  assert.equal(label.children[0].type, "checkbox");
  assert.equal(label.children[0].checked, false);
  assert.equal(label.children[1].textContent, "Inspect");
  assert.equal(rows[1].children[1].children[0].checked, true);

  // Mixed edges: master is indeterminate, not checked, clickable.
  const master = mounts["gateway-inspect-all"];
  assert.equal(master.checked, false);
  assert.equal(master.indeterminate, true);
  assert.equal(master.disabled, false);
  assert.equal(typeof master.onchange, "function");

  // Waiting rows keep head/body/actions, use markdown rendering and call decideGateway.
  const waiting = mounts["gateway-pending"].children;
  assert.equal(waiting.length, 1);
  assert.equal(waiting[0].className, "escalation-item");
  assert.equal(byClass(waiting[0], "escalation-body")[0].innerHTML, "<p>**hi**</p>");
  assert.equal(mounts["gateway-pending-empty"].hidden, true);
  assert.equal(tabButton.textContent, "Gateways (1)");
  const buttons = byClass(waiting[0], "escalation-actions")[0].children;
  assert.equal(buttons[0].textContent, "Block");
  assert.equal(buttons[1].textContent, "Allow");
  buttons[0].dispatch("click");
  buttons[1].dispatch("click");
  assert.deepEqual(ctx.decisions, [["h1", false], ["h1", true]]);
});

test("master switch: all on, all off, mixed, empty", () => {
  const { ctx, mounts } = setup();
  const master = mounts["gateway-inspect-all"];
  const allOn = [edge("a", "Ada", "b", "Bea", true), edge("b", "Bea", "a", "Ada", true)];
  const allOff = [edge("a", "Ada", "b", "Bea", false), edge("b", "Bea", "a", "Ada", false)];
  const mixed = [edge("a", "Ada", "b", "Bea", true), edge("b", "Bea", "a", "Ada", false)];

  ctx.renderGateways({ edges: allOn, pending: [] });
  assert.equal(master.checked, true);
  assert.equal(master.indeterminate, false);
  assert.equal(master.disabled, false);

  ctx.renderGateways({ edges: allOff, pending: [] });
  assert.equal(master.checked, false);
  assert.equal(master.indeterminate, false);
  assert.equal(master.disabled, false);

  ctx.renderGateways({ edges: mixed, pending: [] });
  assert.equal(master.checked, false);
  assert.equal(master.indeterminate, true);
  assert.equal(master.disabled, false);

  ctx.renderGateways({ edges: [], pending: [] });
  assert.equal(master.disabled, true);
  assert.equal(master.checked, false);
  assert.equal(master.indeterminate, false);
  assert.equal(mounts["gateway-edges"].children[0].textContent, "No contacts yet.");
  assert.equal(mounts["gateway-pending-empty"].hidden, false);
});

test("toggling All on and off sends one inspect request per edge and shows the server result", async () => {
  const state = {
    edges: [edge("a", "Ada", "b", "Bea", false), edge("b", "Bea", "a", "Ada", false)],
  };
  const server = serverFetch(state);
  const { ctx, mounts } = setup({ fetch: server.fetch });
  const master = mounts["gateway-inspect-all"];
  ctx.renderGateways({ edges: state.edges, pending: [] });
  assert.equal(master.checked, false);

  master.checked = true;
  master.onchange();
  assert.equal(master.disabled, true, "the master switch is disabled while requests run");
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(master.disabled, false);
  assert.equal(master.checked, true);
  assert.equal(master.indeterminate, false);
  assert.equal(state.edges.every((e) => e.inspect), true, "every edge is turned on");
  const posts = server.calls.filter((c) => c.url === "/api/gateways/inspect");
  assert.equal(posts.length, 2);
  assert.deepEqual(posts.map((c) => JSON.parse(c.init.body)), [
    { from: "a", to: "b", inspect: true },
    { from: "b", to: "a", inspect: true },
  ]);
  const rows = mounts["gateway-edges"].children;
  assert.equal(rows[0].children[1].children[0].checked, true);
  assert.equal(rows[1].children[1].children[0].checked, true);

  server.calls.length = 0;
  master.checked = false;
  master.onchange();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(state.edges.some((e) => e.inspect), false, "every edge is turned off");
  assert.equal(master.checked, false);
  assert.equal(master.indeterminate, false);
  assert.equal(server.calls.filter((c) => c.url === "/api/gateways/inspect").length, 2);
});

test("a failing All request is reported and the switch shows the real server state", async () => {
  const state = {
    edges: [edge("a", "Ada", "b", "Bea", false), edge("b", "Bea", "a", "Ada", false)],
  };
  const server = serverFetch(state, { failOn: (body) => body.from === "b" });
  const { ctx, mounts, live } = setup({ fetch: server.fetch });
  const master = mounts["gateway-inspect-all"];
  ctx.renderGateways({ edges: state.edges, pending: [] });

  master.checked = true;
  master.onchange();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(live.length, 1);
  assert.match(live[0], /^\[gateways\]|\n\[gateways\] .*boom/);
  // One edge went through, one failed: the master must say mixed, not "all on".
  assert.equal(master.disabled, false);
  assert.equal(master.checked, false);
  assert.equal(master.indeterminate, true);
  assert.equal(state.edges.find((e) => e.from === "a").inspect, true);
  assert.equal(state.edges.find((e) => e.from === "b").inspect, false);
});

test("an edge toggle still persists through the single-edge endpoint", async () => {
  const state = { edges: [edge("a", "Ada", "b", "Bea", false)] };
  const server = serverFetch(state);
  const { ctx, mounts } = setup({ fetch: server.fetch });
  ctx.renderGateways({ edges: state.edges, pending: [] });
  const box = mounts["gateway-edges"].children[0].children[1].children[0];
  box.checked = true;
  box.dispatch("change");
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.deepEqual(JSON.parse(server.calls[0].init.body), { from: "a", to: "b", inspect: true });
  assert.equal(mounts["gateway-edges"].children[0].children[1].children[0].checked, true);
  assert.equal(mounts["gateway-inspect-all"].checked, true);
});
