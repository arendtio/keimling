"use strict";

// Sending a chat message with a file attachment shows exactly one user row:
// the optimistic row and the server echo must collapse into the same text plus
// attachment list, the same shape a session reload produces.

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
function section(start, end) {
  const first = app.indexOf(`  function ${start}(`);
  const last = app.indexOf(`  function ${end}(`, first);
  assert.ok(first >= 0 && last > first, `missing section ${start}..${end}`);
  return app.slice(first, last);
}

const code = [
  section("esc", "inChapter"),
  section("chatFileRef", "ensureDomKey"),
  section("ensureDomKey", "agentBusy"),
  section("openBackendStream", "pendingToolCard"),
].join("\n");

function makeNode(tag) {
  return {
    tagName: String(tag || "div").toUpperCase(),
    dataset: {},
    className: "",
    innerHTML: "",
    textContent: "",
    style: {},
    children: [],
    appendChild(child) { this.children.push(child); return child; },
    setAttribute() {},
    addEventListener() {},
    querySelector() { return null; },
    querySelectorAll() { return []; },
  };
}

function fixture() {
  const state = { paints: 0, growth: 0, clock: 1000 };
  const context = vm.createContext({
    marked: { parse: (raw) => raw },
    window: { ansiToHtml: (raw) => raw },
    document: { createElement: makeNode, querySelectorAll: () => [] },
    AbortController,
    TextDecoder,
    URLSearchParams,
    messages: [],
    currentThreadID: "main",
    heldOpen: {},
    followThinking: false,
    followDismissedKey: "",
    applyingFollow: false,
    transcriptSeq: 0,
    lastUserEchoText: "",
    lastUserEchoAt: 0,
    noteGrowthMessage() { state.growth += 1; },
    paintTranscript() { state.paints += 1; },
    speakAssistantText() {},
    scrollTranscriptToEnd() {},
    Date: { now: () => state.clock },
  });
  vm.runInContext(code, context);
  return { context, state };
}

function rendered(ctx, row, prevRole) {
  const parent = makeNode("div");
  ctx.appendMessageNode(parent, row, prevRole || "");
  return parent.children[0];
}

test("attachment echo collapses into the optimistic user row", () => {
  const { context: c } = fixture();
  assert.equal(c.showSentUserMessage({ role: "user", text: "hello", files: ["report.txt"] }), true);
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello", files: ["report.txt"] });
  assert.equal(c.messages.length, 1);
  assert.equal(c.messages[0].text, "hello");
  assert.deepEqual(Array.from(c.messages[0].files), ["report.txt"]);
  assert.ok(!JSON.stringify(c.messages[0]).includes("keimling_files"));
  const node = rendered(c, c.messages[0], "assistant");
  assert.match(node.innerHTML, /<ul class="msg-files"><li>report\.txt<\/li><\/ul>/);
  assert.ok(!node.innerHTML.includes("keimling_files"));
});

test("attachment echo that arrives first keeps one complete row", () => {
  const { context: c } = fixture();
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello", files: ["report.txt", "shot.png"] });
  assert.equal(c.messages.length, 1);
  // The POST response lands after the echo: it must not add a second row.
  assert.equal(c.showSentUserMessage({ role: "user", text: "hello", files: ["report.txt", "shot.png"] }), false);
  assert.equal(c.messages.length, 1);
  assert.deepEqual(Array.from(c.messages[0].files), ["report.txt", "shot.png"]);
});

test("attachment-only message shows once with its file list and no marker", () => {
  const { context: c } = fixture();
  assert.equal(c.showSentUserMessage({ role: "user", text: "", files: ["report.txt"] }), true);
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "", files: ["report.txt"] });
  assert.equal(c.messages.length, 1);
  assert.equal(c.messages[0].text, "");
  assert.deepEqual(Array.from(c.messages[0].files), ["report.txt"]);
  const node = rendered(c, c.messages[0], "assistant");
  assert.match(node.innerHTML, /<span class="msg-text"><\/span><ul class="msg-files"><li>report\.txt<\/li><\/ul>/);
  const html = node.innerHTML;
  assert.ok(!html.includes("keimling_files"));
});

test("attachment-only echo arriving first also stays one row", () => {
  const { context: c } = fixture();
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "", files: ["report.txt"] });
  assert.equal(c.messages.length, 1);
  assert.equal(c.showSentUserMessage({ role: "user", text: "", files: ["report.txt"] }), false);
  assert.equal(c.messages.length, 1);
});

test("counter-case: plain text without attachment still shows one row and no file list", () => {
  const { context: c } = fixture();
  assert.equal(c.showSentUserMessage({ role: "user", text: "hello" }), true);
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello" });
  assert.equal(c.messages.length, 1);
  assert.equal(c.messages[0].text, "hello");
  const node = rendered(c, c.messages[0], "assistant");
  assert.ok(!node.innerHTML.includes("msg-files"));
});

test("counter-case: identical text sent again after the echo window is a new row", () => {
  const { context: c, state } = fixture();
  c.showSentUserMessage({ role: "user", text: "hello", files: ["report.txt"] });
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello", files: ["report.txt"] });
  assert.equal(c.messages.length, 1);
  state.clock += 6000;
  assert.equal(c.showSentUserMessage({ role: "user", text: "hello", files: ["report.txt"] }), true);
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello", files: ["report.txt"] });
  assert.equal(c.messages.length, 2);
});

test("counter-case: a cross-window echo of the same text inside the window keeps one row", () => {
  const { context: c } = fixture();
  // A window that did not send shows the broadcast once; the duplicate frame of
  // the same text within the echo window is dropped.
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello" });
  c.handleStructuredMessage({ role: "user", thread_id: "main", text: "hello" });
  assert.equal(c.messages.length, 1);
  assert.equal(c.messages[0].text, "hello");
});

test("peer echo with attachments carries its files; plain peer row is unchanged", () => {
  const { context: c } = fixture();
  c.handleStructuredMessage({
    role: "peer",
    thread_id: "main",
    name: "From thread_id=t1 via message_agent",
    text: "hello",
    files: ["report.txt"],
  });
  assert.equal(c.messages.length, 1);
  assert.equal(c.messages[0].role, "peer");
  assert.deepEqual(Array.from(c.messages[0].files), ["report.txt"]);
  const node = rendered(c, c.messages[0], "assistant");
  assert.match(node.innerHTML, /<ul class="msg-files"><li>report\.txt<\/li><\/ul>/);

  c.handleStructuredMessage({ role: "peer", thread_id: "main", name: "From friend", text: "ping" });
  assert.equal(c.messages.length, 2);
  assert.equal(c.messages[1].text, "ping");
  assert.equal(c.messages[1].files, undefined);
});

test("watch rows and collapsed system notes render as before", () => {
  const { context: c } = fixture();
  c.handleStructuredMessage({ role: "watch", thread_id: "main", name: "Watch", text: "exit_code=0\nERREICHBAR" });
  c.handleStructuredMessage({ role: "system", thread_id: "main", text: "Line one\nLine two", collapsed: true });
  assert.equal(c.messages.length, 2);
  assert.equal(c.messages[0].role, "watch");
  assert.equal(c.messages[0].files, undefined);
  assert.equal(c.messages[1].role, "system");
  assert.equal(c.messages[1].collapsed, true);
});

test("an empty system note is still dropped", () => {
  const { context: c } = fixture();
  c.handleStructuredMessage({ role: "system", thread_id: "main", text: "   " });
  c.handleStructuredMessage({ role: "peer", thread_id: "main", name: "From x", text: "" });
  assert.equal(c.messages.length, 0);
});
