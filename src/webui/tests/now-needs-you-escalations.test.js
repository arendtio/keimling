"use strict";

// The Now tab's "Needs you" list shows pending approvals and open escalations
// together: approvals first (Allow/Deny), then open escalations with a Done
// button. The tab counter counts both; the Escalations tab keeps the full list.

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const overviewGo = fs.readFileSync(path.join(__dirname, "../../overview.go"), "utf8");

function section(start, end) {
  const a = app.indexOf(start);
  const b = app.indexOf(end, a);
  assert.ok(a >= 0 && b > a, `missing app section: ${start}`);
  return app.slice(a, b);
}

// The list rendering, Done toggle and both loaders live in one run of app.js.
const code = section(
  "  function renderEscalations(list) {",
  "  // Overview overlay: recent threads and agents across workspaces.",
);

function settle() {
  let p = Promise.resolve();
  for (let i = 0; i < 8; i++) p = p.then(() => new Promise((resolve) => setImmediate(resolve)));
  return p;
}

class El {
  constructor(tag) {
    this.tag = tag;
    this.children = [];
    this.className = "";
    this.hidden = false;
    this.title = "";
    this.type = "";
    this.html = "";
    this._text = "";
    this.listeners = {};
  }
  set textContent(value) {
    this._text = String(value);
    if (this._text === "") this.children = [];
  }
  get textContent() { return this._text; }
  set innerHTML(value) { this.html = String(value); }
  get innerHTML() { return this.html; }
  appendChild(child) { this.children.push(child); return child; }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  click() { if (this.listeners.click) this.listeners.click({ stopPropagation() {} }); }
}

function setup({ approvals = [], escalations = [] } = {}) {
  const state = { approvals: approvals.slice(), escalations: escalations.slice() };
  const fetches = [];
  const attached = [];
  const switched = [];
  const dialogInputs = [];
  const nodes = new Map();
  const tabButtons = new Map();
  ["now-approvals", "now-approvals-empty", "escalation-list"].forEach((id) => nodes.set(id, new El("div")));
  nodes.get("now-approvals-empty").textContent = "Nothing waiting.";
  tabButtons.set("now", new El("button"));
  tabButtons.set("escalations", new El("button"));

  const json = (data) => Promise.resolve({ ok: true, json: () => Promise.resolve(data) });

  const sandbox = {
    connected: true,
    currentThreadID: "th-1",
    currentAgentInstanceID: "",
    currentWorkspaceID: "ws-1",
    apiURL: (p) => p,
    headers: () => ({}),
    readAPIResult: (r) => r.json().then((j) => {
      if (!r || r.ok === false) throw new Error((j && j.error) || "failed");
      return j;
    }),
    renderAssistantHTML: (text) => "md:" + String(text || "").replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>"),
    attachAgent: (id) => attached.push(id),
    switchWorkspace: (id) => switched.push(id),
    switchThread: () => {},
    approvalForView: (list) => { dialogInputs.push(list); return null; },
    showApproval: () => {},
    hideApproval: () => {},
    appendLive: () => {},
    Date,
    fetch(url, opts) {
      opts = opts || {};
      const method = (opts.method || "GET").toUpperCase();
      const body = opts.body ? JSON.parse(opts.body) : null;
      fetches.push({ url, method, body });
      if (url === "/api/approvals" && method === "GET") return json({ approvals: state.approvals });
      if (url === "/api/escalations" && method === "GET") return json({ escalations: state.escalations });
      if (url === "/api/escalations/done" && method === "POST") {
        state.escalations = state.escalations.map((e) =>
          e.id === body.id ? { ...e, done: !!body.done, done_at: body.done ? "2027-01-01T02:00:00Z" : null } : e);
        return json({ ok: true });
      }
      if (url === "/api/approve" && method === "POST") {
        state.approvals = state.approvals.filter((a) => (a.thread_id || "") !== (body.thread_id || ""));
        return json({ ok: true });
      }
      throw new Error("unexpected fetch " + method + " " + url);
    },
    document: {
      getElementById: (id) => nodes.get(id) || null,
      createElement: (tag) => new El(tag),
      querySelector: (sel) => {
        const m = /button\[data-side="([^"]+)"\]/.exec(sel);
        return m ? tabButtons.get(m[1]) || null : null;
      },
    },
  };
  vm.createContext(sandbox);
  vm.runInContext(code, sandbox);

  const byId = (id) => nodes.get(id);
  return {
    sandbox,
    state,
    fetches,
    attached,
    switched,
    dialogInputs,
    nowRows: () => byId("now-approvals").children,
    escalationRows: () => byId("escalation-list").children,
    emptyHint: () => byId("now-approvals-empty"),
    nowButton: () => tabButtons.get("now").textContent,
    escalationsButton: () => tabButtons.get("escalations").textContent,
    async loadBoth() {
      await sandbox.loadApprovals();
      await sandbox.loadEscalations();
      await settle();
    },
    async loadEscalations() {
      await sandbox.loadEscalations();
      await settle();
    },
  };
}

const approval = (over = {}) => ({
  name: "ws-1", ref: "ws-1", tool: "exec", thread_id: "th-9", reason: "run ls", kind: "workspace", ...over,
});

const escalation = (over = {}) => ({
  id: "e1",
  agent_id: "agent-a",
  agent_name: "Ada",
  text: "**blocked** on **limit**",
  created_at: "2027-01-01T01:00:00Z",
  done: false,
  ...over,
});

test("open escalations appear under Needs you after the approvals, newest first", async () => {
  const h = setup({
    approvals: [approval()],
    escalations: [
      escalation({ id: "e2", agent_id: "agent-b", agent_name: "Bea", text: "**newer**", created_at: "2027-01-01T01:30:00Z" }),
      escalation({ id: "e1", agent_id: "agent-c", agent_name: "", text: "older", created_at: "2027-01-01T01:00:00Z" }),
      escalation({ id: "e0", agent_id: "agent-d", agent_name: "Done", text: "done", done: true }),
    ],
  });
  await h.loadBoth();

  const rows = h.nowRows();
  assert.equal(rows.length, 3, "one approval plus the two open escalations, no done one");
  assert.equal(h.emptyHint().hidden, true);

  // Approval first, with its Allow/Deny actions.
  assert.deepEqual(rows[0].children[1].children.map((b) => b.textContent), ["Deny", "Allow"]);

  // Newest open escalation next: same row as the Escalations tab.
  const newer = rows[1];
  assert.equal(newer.className, "escalation-item");
  const open = newer.children[0];
  assert.equal(open.className, "escalation-open");
  assert.equal(open.title, "Open this agent");
  assert.equal(open.children[0].children[0].textContent, "Bea");
  assert.equal(open.children[0].children[1].textContent, new Date("2027-01-01T01:30:00Z").toLocaleString());
  assert.equal(open.children[1].className, "escalation-body md-body");
  assert.equal(open.children[1].innerHTML, "md:<strong>newer</strong>");
  assert.deepEqual(newer.children[1].children.map((b) => b.textContent), ["Done"]);

  // Older open escalation falls back to agent_id when the name is empty.
  const older = rows[2];
  assert.equal(older.children[0].children[0].children[0].textContent, "agent-c");

  open.click();
  assert.deepEqual(h.attached, ["agent-b"]);
});

test("only open escalations count in Now and hide the empty hint", async () => {
  const h = setup({
    approvals: [],
    escalations: [
      escalation({ id: "e2", done: false }),
      escalation({ id: "e0", done: true, agent_name: "Done" }),
    ],
  });
  await h.loadBoth();

  assert.equal(h.nowRows().length, 1);
  assert.equal(h.emptyHint().hidden, true);
  assert.equal(h.nowButton(), "Now (1)");
  assert.equal(h.escalationsButton(), "Escalations (1)");

  // The Escalations tab keeps the full list including the done entry.
  const tabRows = h.escalationRows();
  assert.equal(tabRows.length, 2);
  assert.equal(tabRows[0].className, "escalation-item");
  assert.equal(tabRows[1].className, "escalation-item escalation-done");
  assert.deepEqual(tabRows.map((r) => r.children[1].children[0].textContent), ["Done", "Reopen"]);
});

test("nothing waiting keeps the quiet hint and the plain Now label", async () => {
  const h = setup({
    approvals: [],
    escalations: [escalation({ id: "e0", done: true })],
  });
  await h.loadBoth();

  assert.equal(h.nowRows().length, 0);
  assert.equal(h.emptyHint().hidden, false);
  assert.equal(h.emptyHint().textContent, "Nothing waiting.");
  assert.equal(h.nowButton(), "Now");
  assert.equal(h.escalationsButton(), "Escalations");
});

test("counter-case: approvals only keep the old list, counter and Allow/Deny", async () => {
  const h = setup({ approvals: [approval(), approval({ name: "ws-2", ref: "ws-2", thread_id: "th-8" })] });
  await h.loadBoth();

  const rows = h.nowRows();
  assert.equal(rows.length, 2);
  assert.equal(h.emptyHint().hidden, true);
  assert.equal(h.nowButton(), "Now (2)");
  assert.equal(h.escalationsButton(), "Escalations");
  assert.equal(h.escalationRows().length, 1);
  assert.equal(h.escalationRows()[0].className, "escalation-empty");

  // The chat dialog is still fed only the approvals list.
  const last = h.dialogInputs[h.dialogInputs.length - 1];
  assert.equal(last.length, 2);
  assert.ok(last.every((item) => item.kind === "workspace"));

  // Allow still posts /api/approve for the approval it shows.
  const allow = rows[0].children[1].children[1];
  assert.equal(allow.textContent, "Allow");
  allow.click();
  await settle();
  const post = h.fetches.find((f) => f.url === "/api/approve");
  assert.deepEqual(post.body, { thread_id: "th-9", allow: true });
});

test("Done in Needs you posts done:true, drops the row and keeps it done in Escalations", async () => {
  const h = setup({
    approvals: [approval()],
    escalations: [
      escalation({ id: "e2", agent_id: "agent-b", agent_name: "Bea", created_at: "2027-01-01T01:30:00Z" }),
      escalation({ id: "e1", agent_id: "agent-a", agent_name: "Ada", created_at: "2027-01-01T01:00:00Z" }),
    ],
  });
  await h.loadBoth();
  assert.equal(h.nowRows().length, 3);
  assert.equal(h.nowButton(), "Now (3)");
  assert.equal(h.escalationsButton(), "Escalations (2)");

  const doneBtn = h.nowRows()[1].children[1].children[0];
  assert.equal(doneBtn.textContent, "Done");
  doneBtn.click();
  await settle();

  const post = h.fetches.find((f) => f.url === "/api/escalations/done");
  assert.ok(post, "Done must call /api/escalations/done");
  assert.equal(post.method, "POST");
  assert.deepEqual(post.body, { id: "e2", done: true });

  // The row leaves Needs you, the Now counter drops by one.
  const rows = h.nowRows();
  assert.equal(rows.length, 2);
  assert.equal(h.nowButton(), "Now (2)");
  assert.equal(h.emptyHint().hidden, true);

  // It stays in the Escalations tab as done, and the Escalations counter drops.
  const tabRows = h.escalationRows();
  assert.equal(tabRows.length, 2);
  assert.equal(tabRows[0].className, "escalation-item escalation-done");
  assert.equal(tabRows[0].children[1].children[0].textContent, "Reopen");
  assert.equal(tabRows[1].children[1].children[0].textContent, "Done");
  assert.equal(h.escalationsButton(), "Escalations (1)");

  // Reopen from the Escalations tab brings it back to Needs you (counter-case).
  tabRows[0].children[1].children[0].click();
  await settle();
  const reopen = h.fetches.filter((f) => f.url === "/api/escalations/done").pop();
  assert.deepEqual(reopen.body, { id: "e2", done: false });
  assert.equal(h.nowRows().length, 3);
  assert.equal(h.nowButton(), "Now (3)");
  assert.equal(h.escalationsButton(), "Escalations (2)");
});

test("the 5 minute window filters on the server: both surfaces show the visible list; Reopen returns the entry to Needs you", async () => {
  // The API answer only contains what is still visible: an open entry and a
  // done entry inside the reopen window. Entries whose done_at is older than
  // 5 minutes are already filtered out by GET /api/escalations.
  const h = setup({
    approvals: [],
    escalations: [
      escalation({ id: "e1", agent_id: "agent-a", agent_name: "Ada" }),
      escalation({ id: "e2", agent_id: "agent-b", agent_name: "Bea", done: true, created_at: "2027-01-01T01:30:00Z" }),
    ],
  });
  await h.loadBoth();

  assert.equal(h.nowRows().length, 1, "Needs you shows only the open entry");
  assert.equal(h.nowButton(), "Now (1)");
  assert.equal(h.escalationRows().length, 2, "Escalations tab shows the done entry inside the window");
  assert.equal(h.escalationRows()[1].className, "escalation-item escalation-done");
  assert.equal(h.escalationsButton(), "Escalations (1)");

  // Reopen inside the window: the server clears done/done_at and the next
  // answer puts the entry back into Needs you.
  h.escalationRows()[1].children[1].children[0].click();
  await settle();
  const reopen = h.fetches.filter((f) => f.url === "/api/escalations/done").pop();
  assert.deepEqual(reopen.body, { id: "e2", done: false });
  assert.equal(h.nowRows().length, 2);
  assert.equal(h.nowButton(), "Now (2)");
  assert.equal(h.escalationsButton(), "Escalations (2)");

  // Once the window passes, the next poll answer no longer contains the done
  // entry and it disappears from the Escalations tab too.
  h.state.escalations = h.state.escalations.map((e) => (e.id === "e2" ? { ...e, done: true } : e)).slice(0, 1);
  await h.loadEscalations();
  assert.equal(h.escalationRows().length, 1);
  assert.equal(h.escalationRows()[0].children[0].children[0].children[0].textContent, "Ada");
  assert.equal(h.nowRows().length, 1);
  assert.equal(h.escalationsButton(), "Escalations (1)");
});

test("the Now tab fetches escalations on tab switch and on the 2 s poll", () => {
  const poll = section("  function startAgentsPoll()", "  function stopAgentsPoll(");
  assert.ok(poll.includes('if (sideTab === "now") loadEscalations();'), "the poll must refresh escalations on the Now tab");
  assert.ok(poll.includes('if (sideTab === "escalations") loadEscalations();'), "the Escalations tab poll is unchanged");

  const nowBranch = section('    if (tab === "now") {\n      renderSidePerf();', "    if (tab === \"timings\") {");
  assert.ok(nowBranch.includes("loadApprovals();"));
  assert.ok(nowBranch.includes("loadEscalations();"), "switching to Now must load escalations");
});

test("overview.go stays out of the Now tab change", () => {
  // Only the sidebar Now tab changes; the thread overview's NeedsYou mark is untouched.
  assert.ok(!overviewGo.includes("escalat"), "overview.go must not be tied to escalations");
});
