"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");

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
