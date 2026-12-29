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
    openrouter_provider: "groq",
    generates_images: true,
    generates_audio: true,
    delegate: false,
    flags_set: true,
    endpoints: ["/api/v1/chat/completions"],
  });
  assert.equal(row.openrouter_provider, "groq");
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

test("modelPayload preserves the full pricing schema", () => {
  const context = {};
  vm.createContext(context);
  vm.runInContext(codeOf("modelPayload"), context);
  const row = context.modelPayload({
    id: "m",
    prompt_price: "0.000001",
    completion_price: "0.000002",
    request_price: "0.1",
    input_cache_read_price: "0.0000001",
    input_cache_write_price: "0.0000005",
    input_cache_write_1h_price: "0.000001",
    input_audio_cache_price: "0.0000002",
    image_price: "0.000003",
    image_token_price: "0.0000001",
    image_output_price: "0.00003",
    image_request_price: "0.02",
    audio_price: "0.000004",
    audio_output_price: "0.00005",
    internal_reasoning_price: "0.000003",
    web_search_price: "0.014",
    pricing_tiers: [{ min_prompt_tokens: 200000, prompt_price: "0.000005" }],
  });
  assert.equal(row.request_price, "0.1");
  assert.equal(row.input_cache_write_1h_price, "0.000001");
  assert.equal(row.image_output_price, "0.00003");
  assert.equal(row.web_search_price, "0.014");
  assert.equal(row.pricing_tiers.length, 1);
});

test("model form exposes the full pricing controls", () => {
  const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
  for (const id of [
    "prov-model-request-price", "prov-model-cache-read-price", "prov-model-cache-write-price",
    "prov-model-cache-write-1h-price", "prov-model-audio-cache-price", "prov-model-image-price",
    "prov-model-image-token-price", "prov-model-image-output-price", "prov-model-audio-price",
    "prov-model-audio-output-price", "prov-model-reasoning-price", "prov-model-web-search-price",
    "prov-model-pricing-tiers", "prov-model-pricing-warning",
  ]) {
    assert.ok(html.includes('id="' + id + '"'), id + " missing from index.html");
  }
});

test("typing an OpenRouter routing variant keeps the suffix during catalog prefill", () => {
  const context = {
    provModelID: { value: "openai/gpt-4.1:floor" },
    catalogCache: [{ id: "openai/gpt-4.1", name: "GPT-4.1" }],
    prefilled: null,
  };
  context.applyCatalogPrefill = function (entry) {
    context.prefilled = entry;
    context.provModelID.value = entry.id || "";
  };
  vm.createContext(context);
  vm.runInContext(codeOf("modelVariantBase") + "\n" + codeOf("prefillFromCatalog"), context);
  context.prefillFromCatalog();
  assert.equal(context.prefilled && context.prefilled.id, "openai/gpt-4.1");
  assert.equal(context.provModelID.value, "openai/gpt-4.1:floor");
});
