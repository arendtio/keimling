"use strict";

// An edit form shows stored secret names without their values. An empty value
// must keep the stored secret, so the read-back keeps the key.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const start = app.indexOf("  function mcpReadPairs(");
const end = app.indexOf("  function syncMcpAuthUI(", start);
assert.ok(start >= 0 && end > start, "mcp pair helpers must exist");
const code = app.slice(start, end);

function rows(pairs) {
  return {
    querySelectorAll() {
      return pairs.map(([k, v]) => ({
        querySelectorAll: () => [{ value: k }, { value: v }],
      }));
    },
  };
}

function read(pairs, keepEmpty) {
  const context = {};
  vm.runInNewContext(code, context);
  return context.mcpReadPairs(rows(pairs), keepEmpty);
}

test("a filled value is sent", () => {
  assert.deepEqual({ ...read([["TOKEN", "secret"]], true) }, { TOKEN: "secret" });
});

test("an empty value keeps the stored secret when the form asks to", () => {
  assert.deepEqual({ ...read([["TOKEN", ""]], true) }, { TOKEN: "" });
});

test("create drops an empty value", () => {
  assert.deepEqual({ ...read([["TOKEN", ""]], false) }, {});
});

test("a name without a value is not sent", () => {
  assert.deepEqual({ ...read([["", "secret"], ["TOKEN", "x"]], true) }, { TOKEN: "x" });
});
