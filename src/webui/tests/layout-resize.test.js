"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

test("left navigation has a resize handle like the right sidebar", () => {
  assert.match(html, /id="nav-resize"[^>]*role="separator"/);
  assert.match(css, /\.nav-resize\s*\{[^}]*right:\s*0;[^}]*cursor:\s*col-resize/s);
  assert.match(app, /navResize\.addEventListener\("pointerdown"/);
  assert.match(app, /nav_width:\s*px/);
});

test("chat switches show a delayed spinner only after 100ms", () => {
  assert.match(html, /id="chat-switch-spinner"/);
  assert.match(css, /\.switch-spinner-ring\s*\{/);
  assert.match(app, /window\.setTimeout\(function \(\) \{[\s\S]*?chatSwitchSpinner\.hidden = false;\s*\}, 100\);/);
  assert.match(app, /beginChatSwitch\(\)/);
  assert.match(app, /endChatSwitch\(switchSeq\)/);
  assert.match(css, /\.switch-spinner\s*\{[^}]*top:\s*50%;[^}]*left:\s*50%;[^}]*transform:\s*translate\(-50%,\s*-50%\)/s);
  assert.match(css, /\.shell\.chat-switching \.thread\s*\{[^}]*visibility:\s*hidden/s);
  assert.match(app, /classList\.add\("chat-switching"\)/);
});

test("chat switch spinner centers on the chat column, not the viewport", () => {
  const start = app.indexOf("  function centerChatSwitchSpinner()");
  const end = app.indexOf("  function beginChatSwitch()", start);
  assert.ok(start >= 0 && end > start, "centerChatSwitchSpinner must exist");
  const spinner = { style: {}, hidden: true };
  const context = {
    chatSwitchSpinner: spinner,
    document: {
      getElementById(id) { return id === "thread" ? { getBoundingClientRect() { return { left: 336, width: 800 }; } } : null; },
      querySelector() { return null; },
    },
  };
  vm.runInNewContext(app.slice(start, end) + "\ncenterChatSwitchSpinner();", context);
  assert.equal(spinner.style.left, "736px");
  assert.match(app, /centerChatSwitchSpinner\(\);\s*\n\s*chatSwitchSpinner\.hidden = false;/);
});

test("sidebar logo stops growing at its default size", () => {
  assert.match(css, /--sidebar-default:\s*336px;/);
  assert.match(css, /\.brand-sidebar \.brand-mark\s*\{[^}]*width:\s*100%;[^}]*max-width:\s*calc\(var\(--sidebar-default\) - 2\.2rem\);[^}]*height:\s*auto;/s);
});

test("the overview logo button has no button background", () => {
  assert.match(css, /button\.brand-logo-btn\s*\{[^}]*background:\s*transparent;[^}]*-webkit-appearance:\s*none;[^}]*appearance:\s*none;/s);
  assert.match(css, /button\.brand-logo-btn:hover,[\s\S]*?button\.brand-logo-btn:active\s*\{[^}]*background:\s*transparent;/);
});

test("thread list caps at twelve and a half rows and scrolls inline", () => {
  assert.match(css, /\.threads-block \.thread-list\s*\{[^}]*max-height:\s*calc\(12\.5 \* 2\.272rem \+ 12 \* 0\.2rem\)/s);
  assert.match(css, /\.thread-list\s*\{[^}]*overflow-y:\s*auto/s);
});

test("watch messages collapse to their first line by default", () => {
  assert.match(app, /if \(role === "watch"\)[\s\S]*?watchText\.indexOf\("\\n"\) >= 0[\s\S]*?<details class="notice"><summary>' \+ linkChatFileText\(watchFirst, true\)/);
  assert.match(css, /\.msg\.watch details\.notice > summary/);
});