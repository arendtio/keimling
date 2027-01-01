"use strict";

// A server the user turned off says "off" in its line, whatever its status
// says. The source stays visible, so a plugin server reads the same way.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const start = app.indexOf("  function mcpServerNote(");
const end = app.indexOf("  function mcpToolNames(", start);
assert.ok(start >= 0 && end > start, "mcpServerNote must exist");
const context = {};
vm.runInNewContext(app.slice(start, end), context);

test("a server that is off says off", function () {
  const note = context.mcpServerNote({
    name: "docs",
    transport: "stdio",
    status: "disabled",
    disabled: true,
    source: "plugin",
    source_name: "review-kit",
  });
  assert.equal(note.line, "stdio · off · plugin review-kit");
});

test("a connected server keeps its status and tool count", function () {
  const note = context.mcpServerNote({
    name: "docs",
    transport: "streamableHttp",
    status: "connected",
    tools: ["mcp__docs__one", "mcp__docs__two"],
  });
  assert.equal(note.line, "streamableHttp · connected · 2 tools");
});

test("a server that is still starting says starting", function () {
  const note = context.mcpServerNote({
    name: "docs",
    transport: "stdio",
    status: "starting",
  });
  assert.equal(note.line, "stdio · starting…");
});
