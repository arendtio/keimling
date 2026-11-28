"use strict";

// Markdown is not only for assistant replies: Thinking, agent-to-agent lines,
// gateway holds, escalations and chapter notes render the same way.

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

function section(start, end) {
  const a = app.indexOf(start);
  const b = app.indexOf(end, a);
  assert.ok(a >= 0 && b > a, `missing app section: ${start}`);
  return app.slice(a, b);
}

// No DOM is needed while the output has no table: wrapChatTables and
// highlightFences both return the string untouched.
const code = [
  section("  function esc(s) {", "  function inChapter("),
  section("  function highlightFences(", "  function ensureDomKey("),
].join("\n");

function render(markup) {
  const context = {
    marked: {
      parse: (raw) => raw.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>"),
    },
    DOMPurify: { sanitize: (html) => html.replace(/<script>/g, "") },
    window: { ansiToHtml: (raw) => raw },
  };
  vm.runInNewContext(code, context);
  return context.renderAssistantHTML(markup);
}

test("markdown text becomes HTML and sanitizing runs on the result", () => {
  assert.equal(render("say **hi**"), "say <strong>hi</strong>");
  assert.equal(render("<script>x"), "x");
});

test("a page without the markdown parser keeps the plain text", () => {
  const context = { window: { ansiToHtml: (raw) => `plain:${raw}` } };
  vm.runInNewContext(code, context);
  assert.equal(context.renderAssistantHTML("**hi**"), "plain:**hi**");
});

test("Thinking, peer, gateway and escalation rows render markdown", () => {
  assert.match(app, /body\.className = "thinking-body md-body";/);
  assert.match(app, /"thinking-body md-body";[\s\S]{0,120}renderAssistantHTML\(m\.text/);
  assert.match(app, /class="body md-body">' \+ renderAssistantHTML\(m\.text \|\| ""\)/);
  assert.equal((app.match(/escalation-body md-body/g) || []).length, 2);
  assert.match(app, /chapter-overview-summary md-body/);
});

test("a rendered Markdown body is never pre-wrapped and keeps its own layout", () => {
  const thinking = css.slice(
    css.indexOf(".msg.thinking .thinking-body {"),
    css.indexOf("}", css.indexOf(".msg.thinking .thinking-body {")),
  );
  assert.doesNotMatch(thinking, /pre-wrap|font-mono/);
  assert.match(css, /\.md-body \{[^}]*white-space: normal;/);
  assert.match(css, /\.msg \.body\.md-body \{ white-space: normal; \}/);
});
