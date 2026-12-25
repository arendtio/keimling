"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");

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

test("watch messages collapse to their first line by default", () => {
  assert.match(app, /if \(role === "watch"\)[\s\S]*?watchText\.indexOf\("\\n"\) >= 0[\s\S]*?<details class="notice"><summary>' \+ linkChatFileText\(watchFirst, true\)/);
  assert.match(css, /\.msg\.watch details\.notice > summary/);
});