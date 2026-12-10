"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

// A session snapshot replaces every transcript node. That swap is what the
// reader sees as the page jumping to the top of the conversation.
const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
function section(start, end) {
  const a = app.indexOf(start);
  const b = app.indexOf(end, a);
  assert.ok(a >= 0 && b > a, `missing app section: ${start}`);
  return app.slice(a, b);
}
const code = [
  section("  // Within this many pixels of the bottom", "  function chapterBlockSig()"),
  section("  function renderThread()", "  function renderThreadContents("),
].join("\n");

function makeRebuild({ position = 9400 } = {}) {
  const page = { scrollHeight: 10000, clientHeight: 600, scrollTop: position };
  const frames = [];
  const calls = [];
  const listeners = {};
  const context = {
    Promise, document: { scrollingElement: page, documentElement: page },
    window: {
      addEventListener(type, listener) { (listeners[type] ||= []).push(listener); },
      scrollTo(x, y) {
        calls.push({ x, y });
        page.scrollTop = Math.max(0, Math.min(y, page.scrollHeight - page.clientHeight));
      },
    },
    requestAnimationFrame(callback) { frames.push(callback); },
    heldOpen: {},
    openMapFrom() { return {}; },
    renderThreadContents() {},
    thread: {
      dataset: { rebuild: "1" },
      // Replacing the children collapses the document: the browser clamps the
      // offset to the top and dispatches a scroll event, as a WebView does.
      replaceChildren() {
        page.scrollTop = 0;
        (listeners["scroll"] || []).forEach(fn => fn({}));
      },
    },
  };
  context.document.createElement = () => ({ firstChild: null });
  context.document.createDocumentFragment = () => ({});
  vm.runInNewContext(code, context);
  return {
    page, calls, context,
    frame() { while (frames.length) frames.shift()(); },
  };
}

test("a rebuild keeps a reader who was at the bottom at the bottom", () => {
  const chat = makeRebuild();
  chat.context.renderThread();
  chat.frame();
  assert.equal(chat.page.scrollTop, 9400, "the rebuilt transcript must end at its bottom");
});

test("a rebuild puts a reader who was higher up back where they were", () => {
  const chat = makeRebuild({ position: 2000 });
  chat.context.renderThread();
  chat.frame();
  assert.equal(chat.page.scrollTop, 2000);
});

// The invariant only holds while renderThread is the single painter. Painting
// the live node empties it, and the browser clamps the page to the top.
test("nothing but renderThread paints the transcript", () => {
  const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
  const calls = app.match(/renderThreadContents\(/g) || [];
  if (calls.length !== 2) {
    throw new Error("renderThreadContents must have one definition and one call, found " + calls.length);
  }
  if (app.includes("renderThreadContents(thread)")) {
    throw new Error("the live transcript node must never be painted in place");
  }
});
