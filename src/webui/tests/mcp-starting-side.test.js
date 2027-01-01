"use strict";

// A configured server that is still connecting says it is starting in the side
// list instead of reading as not usable.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const start = app.indexOf("  function mcpNeedsSignIn(");
const end = app.indexOf("  function mcpServerByName(", start);
assert.ok(start >= 0 && end > start, "renderSideMcp must exist");

function makeNode(tag) {
  return {
    tag,
    className: "",
    textContent: "",
    type: "",
    hidden: false,
    children: [],
    appendChild(child) { this.children.push(child); },
    addEventListener() {},
  };
}

function render(servers) {
  const nodes = {
    "side-mcp": makeNode("ul"),
    "side-mcp-empty": makeNode("p"),
    "side-mcp-status": makeNode("p"),
  };
  const context = {
    sideMcpStatus: "",
    document: {
      getElementById(id) { return nodes[id] || null; },
      createElement(tag) { return makeNode(tag); },
    },
    servers,
  };
  vm.runInNewContext(app.slice(start, end), context);
  context.renderSideMcp(servers);
  return nodes["side-mcp"].children.map((li) => li.children.map((c) => c.textContent));
}

test("a starting server says Starting… in the side list", function () {
  const rows = render([{ name: "docs", status: "starting", transport: "stdio" }]);
  assert.deepEqual(rows, [["docs", "Starting…"]]);
});

test("disabled and connected servers keep their side text", function () {
  const rows = render([
    { name: "off", status: "disabled", disabled: true },
    { name: "docs", status: "connected" },
  ]);
  assert.deepEqual(rows, [["off", "Off"], ["docs", "Usable"]]);
});
