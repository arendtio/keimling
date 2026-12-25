"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

function codeOf(name) {
  const start = app.indexOf("function " + name + "(");
  assert.ok(start >= 0, name + " must exist in app.js");
  const end = app.indexOf("\n  }\n", start);
  assert.ok(end > start, name + " must end at the module indent");
  return app.slice(start, end + 4);
}

test("generated media paths are parsed from delegate results", () => {
  const context = {};
  vm.createContext(context);
  vm.runInContext(codeOf("generatedMediaFiles"), context);
  const files = context.generatedMediaFiles({
    role: "tool_group",
    result: "Generated image saved to /data/generated/image-1.jpg\nnote",
  });
  assert.equal(JSON.stringify(files), JSON.stringify([{ kind: "image", path: "/data/generated/image-1.jpg" }]));
  assert.equal(
    JSON.stringify(context.generatedMediaFiles({ role: "tool_group", result: "Generated audio saved to /tmp/a b.mp3" })),
    JSON.stringify([{ kind: "audio", path: "/tmp/a b.mp3" }])
  );
  assert.equal(
    JSON.stringify(context.generatedMediaFiles({ role: "tool_group", result: "Generated video saved to /tmp/v.mp4" })),
    JSON.stringify([{ kind: "video", path: "/tmp/v.mp4" }])
  );
  assert.equal(JSON.stringify(context.generatedMediaFiles({ role: "tool_group", result: "normal output" })), "[]");
});

test("chat transcript renders media previews with focus overlay and download", () => {
  assert.match(html, /id="media-overlay"/);
  assert.match(html, /id="media-overlay-image"/);
  assert.match(html, /id="media-overlay-download"/);
  assert.match(html, /id="media-overlay-close"/);
  assert.match(app, /appendGeneratedMedia\(parent, m\)/);
  assert.match(app, /openMediaOverlay\(f\.path\)/);
  assert.match(app, /document\.body\.classList\.add\("media-overlay-open"\)/);
  assert.match(app, /apiURL\("\/api\/workspace-file"\)/);
  assert.match(css, /\.msg-media\b/);
  assert.match(css, /\.msg-audio\b/);
  assert.match(css, /\.msg-video\b/);
  assert.match(css, /\.media-overlay-actions\b/);
});
