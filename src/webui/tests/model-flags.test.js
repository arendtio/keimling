"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");

function codeOf(name) {
  const start = app.indexOf("function " + name + "(");
  assert.ok(start >= 0, name + " must exist in app.js");
  const end = app.indexOf("\n  }\n", start);
  assert.ok(end > start, name + " must end at the module indent");
  return app.slice(start, end + 4);
}

test("modelPayload keeps generation and delegate flags", () => {
  const context = {};
  vm.createContext(context);
  vm.runInContext(codeOf("modelPayload"), context);
  const row = context.modelPayload({
    id: "m",
    generates_images: true,
    generates_audio: true,
    delegate: false,
    flags_set: true,
    endpoints: ["/api/v1/chat/completions"],
  });
  assert.equal(row.generates_images, true);
  assert.equal(row.generates_video, false);
  assert.equal(row.generates_audio, true);
  assert.equal(row.delegate, false);
  assert.equal(row.flags_set, true);
  assert.equal(JSON.stringify(row.endpoints), JSON.stringify(["/api/v1/chat/completions"]));
  const legacy = context.modelPayload({ id: "old", delegate: true, flags_set: false });
  assert.equal(legacy.flags_set, false);
  assert.equal(legacy.delegate, true);
});
