"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");
const marked = require("../assets/marked.min.js");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
function section(start, end) {
  const first = app.indexOf(`  function ${start}(`);
  const last = app.indexOf(`  function ${end}(`, first);
  assert.ok(first >= 0 && last > first);
  return app.slice(first, last);
}

const code = section("esc", "inChapter") + section("chatFileRef", "ensureDomKey");
function fixture() {
  const context = vm.createContext({ marked, window: {}, AbortController, TextDecoder, URLSearchParams });
  vm.runInContext(code, context);
  return context;
}

function filesIn(html) {
  return Array.from(html.matchAll(/data-chat-file="([^"]*)"/g), ([, value]) =>
    JSON.parse(value.replaceAll("&quot;", '"').replaceAll("&lt;", "<").replaceAll("&gt;", ">").replaceAll("&amp;", "&")));
}

test("Markdown file destinations are distinct from web links and anchors", () => {
  const ctx = fixture();
  ctx.linkMarkdownFileText = (html) => html;
  const html = ctx.renderAssistantHTML("[**Code**](src/my%20file.go#L10-L20) [Other](main.go:12) [Whole](/work/src/foo.go) [Web](https://example.org/foo.go#L2) [Anchor](#top) [Shared](/files/token)");
  assert.deepEqual(filesIn(html), [
    { path: "src/my file.go", first: 10, last: 20 },
    { path: "main.go", first: 12, last: 12 },
    { path: "/work/src/foo.go" },
  ]);
  assert.match(html, /<strong>Code<\/strong><\/a>/);
  for (const url of ["https://example.org/foo.go#L2", "#top", "/files/token"]) assert.ok(html.includes(`href="${url}"`));
});

test("bare and explicit references in plain chat text preserve punctuation and escape markup", () => {
  const ctx = fixture();
  const html = ctx.linkChatFileText('See (src/main.go:12), src/main.go:12-20 and src/main.go#L9. Or [<tag>](src/a%26b.go#L3), https://foo.example/a.go:9 and and/or.', true);
  assert.deepEqual(filesIn(html), [
    { path: "src/main.go", first: 12, last: 12 },
    { path: "src/main.go", first: 12, last: 20 },
    { path: "src/main.go", first: 9, last: 9 },
    { path: "src/a&b.go", first: 3, last: 3 },
  ]);
  assert.match(html, /<\/a>\), /);
  assert.match(html, /&lt;tag&gt;/);
  for (const ref of ["src/a.go#L0", "src/a.go#L20-L10", "src/a.go#Lnope", "src/a.go:bogus", "src/a.go:9007199254740993"]) {
    assert.match(ctx.chatFileRef(ref, true).error, /Invalid line range/);
  }
});

test("file selection fetches the whole text using chat auth and marks the inclusive range", async () => {
  const ctx = fixture();
  const node = () => ({ textContent: "", hidden: true, style: {}, removeAttribute() {} });
  const calls = [];
  Object.assign(ctx, {
    filePreviewTitle: node(), filePreviewStatus: node(), filePreviewScroll: node(), filePreviewCode: node(),
    filePreviewRange: { ...node(), offsetTop: 15 }, filePreviewRequest: null,
    hljs: { getLanguage: (lang) => lang === "go", highlightElement: (el) => calls.push(el.className) },
    currentWorkspaceID: "selected", headers: () => ({ Authorization: "Bearer test" }), apiURL: (url) => url,
    selectSidebar: (tab) => calls.push(tab),
    fetch: async (url, opts) => {
      calls.push([url, opts.headers.Authorization]);
      return { ok: true, arrayBuffer: async () => Buffer.from("first\r\n<second>\r\nthird\r\nfourth\r\n") };
    },
  });
  vm.runInContext(app.slice(app.indexOf("  function resetFilePreview("), app.indexOf('  document.addEventListener("click", function (event) {\n    var link')), ctx);
  await ctx.showChatFile(ctx.chatFileRef("src/test.go#L2-L3", true));
  assert.equal(ctx.filePreviewTitle.textContent, "src/test.go");
  assert.equal(ctx.filePreviewCode.textContent, "first\n<second>\nthird\nfourth\n");
  assert.equal(ctx.filePreviewStatus.textContent, "Lines 2–3");
  assert.equal(ctx.filePreviewRange.hidden, false);
  assert.deepEqual(ctx.filePreviewRange.style, { top: "1.5em", height: "3em" });
  assert.equal(ctx.filePreviewScroll.scrollTop, 15);
  assert.deepEqual(calls, ["files", ["/api/workspace-file?path=src%2Ftest.go&preview=1&workspace=selected", "Bearer test"], "language-go"]);

  await ctx.showChatFile(ctx.chatFileRef("src/test.go", true));
  assert.equal(ctx.filePreviewRange.hidden, true);
  assert.equal(ctx.filePreviewStatus.textContent, "Entire file");
  await ctx.showChatFile(ctx.chatFileRef("src/test.go#L10", true));
  assert.equal(ctx.filePreviewScroll.hidden, true);
  assert.match(ctx.filePreviewStatus.textContent, /outside the file/);
  ctx.fetch = async () => ({ ok: false, status: 404, text: async () => "not a readable file\n" });
  await ctx.showChatFile(ctx.chatFileRef("src/missing.go", true));
  assert.match(ctx.filePreviewStatus.textContent, /Could not open file \(404\)/);
  ctx.resetFilePreview();
  assert.equal(ctx.filePreviewStatus.textContent, "Select a file link in the chat.");
});

test("timestamps and prose with slashes or trailing colons are not file links", () => {
  const ctx = fixture();
  const html = ctx.linkChatFileText("Health ok um 2026-12-26T20:01:12Z\n\nFehler/Abort:\n\nTests/Docs:", false);
  assert.deepEqual(filesIn(html), []);
  assert.equal(ctx.chatFileRef("2026-12-26T20:01:12Z", false), null);
  assert.equal(ctx.chatFileRef("Fehler/Abort:", false), null);
  assert.equal(ctx.chatFileRef("Tests/Docs:", false), null);
  const good = ctx.linkChatFileText("See src/main.go:12 and src/main.go#L9.", false);
  assert.deepEqual(filesIn(good), [
    { path: "src/main.go", first: 12, last: 12 },
    { path: "src/main.go", first: 9, last: 9 },
  ]);
});
