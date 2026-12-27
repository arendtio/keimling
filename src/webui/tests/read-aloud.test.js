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

test("speech streaming capability is detected from MSE audio/mpeg", () => {
  const vm = require("node:vm");
  function codeOf(name) {
    const start = app.indexOf("function " + name + "(");
    assert.ok(start >= 0, name + " must exist in app.js");
    const end = app.indexOf("\n  }\n", start);
    assert.ok(end > start, name + " must end at the module indent");
    return app.slice(start, end + 4);
  }
  function capable(extra) {
    const context = Object.assign({}, extra);
    vm.createContext(context);
    vm.runInContext(codeOf("speechCanStreamMp3"), context);
    return context.speechCanStreamMp3();
  }
  assert.equal(capable({
    MediaSource: { isTypeSupported: (type) => type === "audio/mpeg" },
    ReadableStream: function () {},
    TextDecoder: function () {},
  }), true);
  assert.equal(capable({
    MediaSource: { isTypeSupported: () => false },
    ReadableStream: function () {},
    TextDecoder: function () {},
  }), false);
  assert.equal(capable({}), false);
});

test("speech frames are read incrementally across read boundaries", async () => {
  const vm = require("node:vm");
  function codeOf(name) {
    const start = app.indexOf("function " + name + "(");
    assert.ok(start >= 0, name + " must exist in app.js");
    const end = app.indexOf("\n  }\n", start);
    assert.ok(end > start, name + " must end at the module indent");
    return app.slice(start, end + 4);
  }
  const context = { TextDecoder };
  vm.createContext(context);
  vm.runInContext(codeOf("readSpeechFrames"), context);
  const encoder = new TextEncoder();
  const chunks = [
    encoder.encode('{"type":"audio","data":"QUJD"}\n{"type":"do'),
    encoder.encode('ne"}\n'),
  ];
  const response = {
    body: {
      getReader() {
        let index = 0;
        return {
          read() {
            if (index < chunks.length) return Promise.resolve({ done: false, value: chunks[index++] });
            return Promise.resolve({ done: true });
          },
        };
      },
    },
  };
  const frames = [];
  await context.readSpeechFrames(response, (frame) => frames.push(frame));
  assert.equal(JSON.stringify(frames), JSON.stringify([{ type: "audio", data: "QUJD" }, { type: "done" }]));
});

test("read aloud uses streaming with a server chunk fallback", () => {
  assert.match(app, /function speechCanStreamMp3\(\)/);
  assert.match(app, /body: JSON\.stringify\(\{ text: spoken, stream: stream \}\)/);
  assert.match(app, /function playReadAloudStream\(response, gen\)/);
  assert.match(app, /addSourceBuffer\("audio\/mpeg"\)/);
  assert.match(app, /function playReadAloudChunks\(response, gen\)/);
  assert.doesNotMatch(app, /function speechChunks\(/);
  assert.match(app, /pending\.abort\(\)/);
});

test("text to speech speed is a client playback rate with pitch preserved", () => {
  assert.match(html, /id="set-speech-speed"[^>]*type="number"/);
  assert.match(app, /speech_speed: speechSpeed/);
  assert.match(app, /function applySpeechPlaybackRate\(audio\)/);
  assert.match(app, /audio\.preservesPitch = true/);
  assert.match(app, /audio\.playbackRate = rate/);
  assert.match(app, /applySpeechPlaybackRate\(audio\)/);
});
