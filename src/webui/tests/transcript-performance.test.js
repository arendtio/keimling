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

test("settled markdown is rendered once and reused, streaming stays fresh", () => {
  const code = section("  function highlightFences(", "  function ensureDomKey(");
  let parses = 0;
  const context = {
    marked: {
      parse(raw) {
        parses++;
        return raw.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
      },
    },
    DOMPurify: { sanitize: (html) => html },
    window: { ansiToHtml: (raw) => raw },
  };
  vm.runInNewContext(code, context);
  assert.equal(context.renderAssistantHTML("say **hi**"), "say <strong>hi</strong>");
  assert.equal(context.renderAssistantHTML("say **hi**"), "say <strong>hi</strong>");
  assert.equal(parses, 1, "a settled message must not be parsed and highlighted again");
  assert.equal(context.renderAssistantHTML("say **hi**", true), "say <strong>hi</strong>");
  assert.equal(parses, 2, "a streaming render must not reuse a partial cached page");
  assert.equal(context.renderAssistantHTML("say **hi**"), "say <strong>hi</strong>");
  assert.equal(parses, 2);
});

test("streaming renders skip syntax highlighting until the message settles", () => {
  const code = section("  function highlightFences(", "  function ensureDomKey(");
  let highlights = 0;
  const document = {
    createElement() {
      return {
        _html: "",
        set innerHTML(v) { this._html = v; },
        get innerHTML() { return this._html; },
        querySelectorAll() { return [{ nodeType: 1 }]; },
      };
    },
  };
  const context = {
    marked: { parse: (raw) => raw },
    DOMPurify: { sanitize: (html) => html },
    window: { ansiToHtml: (raw) => raw },
    document,
    hljs: { highlightElement() { highlights++; } },
  };
  vm.runInNewContext(code, context);
  assert.equal(context.renderAssistantHTML("<pre><code>x</code></pre>"), "<pre><code>x</code></pre>");
  assert.equal(highlights, 1);
  assert.equal(context.renderAssistantHTML("<pre><code>x + y</code></pre>", true), "<pre><code>x + y</code></pre>");
  assert.equal(highlights, 1, "streaming must not run highlight.js per delta");
});

test("assistant and thinking streams share one patch path", () => {
  assert.match(app, /function patchStreamingBubble\(target\)[\s\S]*?patchLiveMessage\(/);
  assert.match(app, /function patchThinking\(\)[\s\S]*?patchLiveMessage\(/);
});

test("tool output patches only the pending card body", () => {
  const code = section("  function patchToolOutput(", "  function patchThinking(");
  let painted = 0;
  let scrolled = 0;
  const body = { innerHTML: "" };
  const card = {
    dataset: { toolName: "exec" },
    querySelector(sel) { return sel === ".tool-box-raw .tool-body" ? body : null; },
  };
  const context = {
    paintTranscript() { painted++; },
    messageSig: () => "sig-1",
    followWanted: () => true,
    scrollTranscript() { scrolled++; },
    window: { ansiToHtml: (raw) => "ANSI:" + raw },
    esc: (raw) => raw,
    thread: { querySelectorAll(sel) { return sel === ".tool-line.pending" ? [card] : []; } },
  };
  vm.runInNewContext(code, context);
  context.patchToolOutput({ name: "exec", result: "line\n", reviewing: false, waiting: false });
  assert.equal(body.innerHTML, "ANSI:line\n");
  assert.equal(card.dataset.sig, "sig-1");
  assert.equal(painted, 0, "output updates must not repaint the transcript");
  assert.equal(scrolled, 1);

  let fallback = 0;
  const fallbackContext = { paintTranscript() { fallback++; } };
  vm.runInNewContext(code, fallbackContext);
  fallbackContext.patchToolOutput({ name: "exec", result: "line\n" });
  assert.equal(fallback, 1, "a missing card falls back to a paint");
});

test("an output event patches the pending card instead of painting", () => {
  const code = section("  function pendingToolCard(", "  function usdPerMillionFromToken(");
  let painted = 0;
  let patched = 0;
  const sandbox = {
    messages: [{ role: "tool_group", name: "exec", pending: true, result: "" }],
    currentThreadID: "th-1",
    finishLiveThinking() {},
    paintTranscript() { painted++; },
    patchToolOutput(live) { patched++; },
    refreshSideContext() {},
  };
  vm.runInNewContext(code, sandbox);
  sandbox.handleStructuredTool({ phase: "output", name: "exec", result: "hello" });
  assert.equal(sandbox.messages[0].result, "hello");
  assert.equal(patched, 1);
  assert.equal(painted, 0, "streaming tool output must not paint the whole transcript");
});
