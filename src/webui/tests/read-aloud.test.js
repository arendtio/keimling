"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

test("plus menu exposes Read aloud", () => {
  assert.match(html, /id="composer-more-menu"/);
  assert.match(html, /id="read-aloud"[^>]*role="menuitemcheckbox"[^>]*aria-checked="false"/);
  assert.match(html, /id="read-aloud"[\s\S]*?Read aloud[\s\S]*?id="read-aloud-state"/);
});

test("read aloud is persisted and plays assistant messages", () => {
  assert.match(app, /localStorage\.getItem\("keimling\.read_aloud"\)/);
  assert.match(app, /function applyReadAloud\(on\)/);
  assert.match(app, /function speakAssistantText\(text\)/);
  assert.match(app, /fetch\(apiURL\("\/api\/speech"\)/);
  assert.match(app, /if \(role === "assistant"\) speakAssistantText\(text\)/);
});

test("text to speech exposes catalog voices and a default voice", () => {
  assert.match(html, /id="set-speech-model"/);
  assert.match(html, /id="set-speech-voice"/);
  assert.match(html, /id="prov-model-default-voice"[^>]*list="prov-model-voice-list"/);
  assert.match(html, /id="prov-model-voice-list"/);
  assert.match(app, /function fillSpeechVoices\(wanted\)/);
  assert.match(app, /speech_voice: setSpeechVoice/);
  assert.match(app, /default_voice: provModelDefaultVoice/);
});

test("Read aloud state lines up with the other menu checkboxes", () => {
  assert.match(css, /#low-context,\s*#follow-thinking,\s*#read-aloud\s*\{\s*justify-content:\s*space-between;/);
  assert.match(css, /#read-aloud \.menu-state/);
});

test("speech rewrite is a settings choice", () => {
  assert.match(html, /id="set-speech-rewrite"[^>]*type="checkbox"|id="set-speech-rewrite"[^>]*checked/);
  assert.match(app, /setSpeechRewrite\.checked = j\.speech_rewrite !== false/);
  assert.match(app, /speech_rewrite: !!\(setSpeechRewrite && setSpeechRewrite\.checked\)/);
});

test("speech is synthesized in speakable chunks and prefetched", () => {
  const vm = require("node:vm");
  function codeOf(name) {
    const start = app.indexOf("function " + name + "(");
    assert.ok(start >= 0, name + " must exist in app.js");
    const end = app.indexOf("\n  }\n", start);
    assert.ok(end > start, name + " must end at the module indent");
    return app.slice(start, end + 4);
  }
  const context = {};
  vm.createContext(context);
  vm.runInContext(codeOf("speechChunks"), context);
  const text = "DeepSeek V4.1 Flash 1214:floor\n\n" + "Workspace/Worktree ".repeat(20) + ". Final sentence here.";
  const chunks = context.speechChunks(text);
  assert.ok(chunks.length > 1, "long text should split into chunks: " + JSON.stringify(chunks));
  assert.equal(chunks[0], "DeepSeek V4.1 Flash 1214:floor");
  assert.ok(chunks.every((c) => c.length <= 260), "chunks must stay small: " + JSON.stringify(chunks));
  assert.ok(chunks.join(" ").includes("Final sentence here."));
  assert.match(app, /function fetchReadAloudChunk\(text, gen\)/);
  assert.match(app, /fetchReadAloudChunk\(chunks\[index \+ 1\], gen\)/);
  assert.match(app, /pending\.abort\(\)/);
});
