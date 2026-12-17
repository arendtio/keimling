"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const start = app.indexOf("  function chatRefAddress(");
const end = app.indexOf("  function copyChatRef(", start);
assert.ok(start >= 0 && end > start, "chat ref helpers must exist");
const code = app.slice(start, end);

function setup(ctx) {
  const label = { textContent: "", title: "" };
  const foot = { hidden: false };
  ctx.document = {
    getElementById(id) {
      if (id === "side-chat-ref") return foot;
      if (id === "side-chat-ref-label") return label;
      return null;
    },
  };
  vm.runInNewContext(code, ctx);
  ctx.renderSideChatRef();
  return { foot, label };
}

test("a workspace thread copies its chat reference", () => {
  const ctx = {
    currentWorkspaceID: "ws1",
    currentAgentInstanceID: "",
    currentThreadID: "th1",
    workspacesCache: [{ id: "ws1", name: "Alpha" }],
    threadsCache: [{ id: "th1", title: "Notes" }],
    agentsCache: [],
  };
  const { foot, label } = setup(ctx);
  assert.equal(ctx.chatRefAddress(), "chat:ws1/th1");
  assert.equal(foot.hidden, false);
  assert.equal(label.title, "chat:ws1/th1");
  assert.equal(label.textContent, "Alpha / Notes");
});

test("an agent instance copies its agent reference", () => {
  const ctx = {
    currentWorkspaceID: "ws1",
    currentAgentInstanceID: "agent-1",
    currentThreadID: "main",
    workspacesCache: [{ id: "ws1", name: "Alpha" }],
    threadsCache: [],
    agentsCache: [{ id: "agent-1", name: "Worker 1" }],
  };
  const { foot, label } = setup(ctx);
  assert.equal(ctx.chatRefAddress(), "agent:agent-1");
  assert.equal(foot.hidden, false);
  assert.equal(label.title, "agent:agent-1");
  assert.equal(label.textContent, "Alpha / Worker 1");
});
