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
  assert.match(css, /\.switch-spinner\s*\{[^}]*top:\s*50%;[^}]*transform:\s*translate\(-50%,\s*-50%\)/s);
  assert.match(css, /\.shell\.chat-switching \.thread\s*\{[^}]*visibility:\s*hidden/s);
  assert.match(app, /classList\.add\("chat-switching"\)/);
});

test("chat switch spinner centers on the chat column via CSS, not a one-shot measurement", () => {
  assert.doesNotMatch(app, /centerChatSwitchSpinner/);
  assert.doesNotMatch(app, /chatSwitchSpinner\.style\.left/);
  assert.match(css, /\.switch-spinner\s*\{[^}]*left:\s*calc\(\(var\(--sidebar\) \+ 100%\) \/ 2\)/s);
  assert.match(css, /\.shell\.artifact-open:not\(\.artifact-overlay\) \.switch-spinner\s*\{[^}]*left:\s*calc\(\(var\(--sidebar\) \+ 100% - var\(--artifact-width\)\) \/ 2\)/s);
  assert.match(css, /@media \(max-width: 840px\)\s*\{[\s\S]*?\.switch-spinner\s*\{\s*left:\s*50%;\s*\}/);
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
  assert.match(css, /\.threads-block\s*\{[^}]*--thread-row-h:\s*2\.272rem/s);
  assert.match(css, /\.threads-block \.thread-list\s*\{[^}]*max-height:\s*calc\(12\.5 \* var\(--thread-row-h\) \+ 12 \* 0\.2rem\)/s);
  assert.match(css, /\.threads-block \.thread-item\s*\{[^}]*height:\s*var\(--thread-row-h\)/s);
  assert.match(css, /\.threads-block \.thread-open\s*\{[^}]*height:\s*100%/s);
  assert.match(css, /\.thread-list\s*\{[^}]*overflow-y:\s*auto/s);
});

test("thread list controls sit outside the scrollable list", () => {
  assert.match(html, /id="thread-show-all"[\s\S]*?id="thread-list-hint"[\s\S]*?<nav id="thread-list"/);
  assert.doesNotMatch(app, /threadListEl\.appendChild\((toggle|hint|sh)\)/);
});

test("thread list rows keep their content height inside the capped list", () => {
  assert.match(css, /\.thread-list\s*\{[^}]*grid-auto-rows:\s*max-content/s);
});

test("watch messages collapse to their first line by default", () => {
  assert.match(app, /if \(role === "watch"\)[\s\S]*?var watchFirst = watchText\.split\("\\n"\)\[0\][\s\S]*?<details class="notice"><summary>' \+ linkChatFileText\(watchFirst, true\)/);
  assert.doesNotMatch(app, /if \(role === "watch"\)[\s\S]*?watchText\.indexOf\("\\n"\) >= 0/);
  assert.match(css, /\.msg\.watch details\.notice > summary/);
});