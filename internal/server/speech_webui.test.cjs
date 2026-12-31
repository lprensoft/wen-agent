// node --test internal/server/speech_webui.test.cjs
// 只加载语音设置页相关函数，验证 TTS / ASR 类型下拉分离与切换预填。
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const vm = require("node:vm");

const source = readFileSync(join(__dirname, "webui", "app.js"), "utf8").replaceAll("\r", "");
const names = ["speechTypeSelect", "isRetiringOpenAITTSModel", "speechSecretInput", "speechGroupBox", "renderSpeech"];
const functions = names.map((name) => {
  const start = source.indexOf("function " + name + "(");
  assert.notEqual(start, -1, name);
  const end = source.indexOf("\n}\n", start);
  assert.notEqual(end, -1, name);
  return source.slice(start, end + 3);
}).join("\n");

function makeCtx() {
  const element = () => ({
    children: [], value: "", textContent: "", className: "", checked: false, disabled: false,
    listeners: {},
    appendChild(c) { this.children.push(c); return c; },
    append(...cs) { this.children.push(...cs); },
    addEventListener(type, fn) { this.listeners[type] = fn; },
    setAttribute() {},
    classList: { add() {}, remove() {}, toggle() {} },
  });
  const ctx = {
    t: (key) => key,
    document: { createElement: element },
    textInput(v) {
      const el = element();
      el.value = String(v || "");
      return el;
    },
    switchInput(on) {
      const wrap = ctx.document.createElement();
      const input = ctx.document.createElement();
      input.checked = !!on;
      return { wrap, input };
    },
    fieldEl(label, input) {
      const el = element();
      el.label = label;
      el.input = input;
      return el;
    },
    testSpeechTTS() {},
    testSpeechASR() {},
    showSpeechMsg() {},
    speechStatusEl: element(),
    speechFormEl: element(),
    speechInputs: null,
  };
  vm.createContext(ctx);
  vm.runInContext(functions + "\n;globalThis.__getInputs = () => speechInputs;", ctx);
  return ctx;
}

function renderDoc(ctx, tts) {
  ctx.renderSpeech({
    types: [{ value: "should_not_be_used_for_tts" }],
    tts_types: [
      { value: "openai_compat", label: "compat" },
      { value: "openai_chat_audio", label: "chat audio" },
    ],
    asr_types: [{ value: "openai_compat", label: "compat" }],
    tts,
    asr: {},
  });
  return ctx.__getInputs();
}

function optionValues(sel) {
  return sel.children.map((c) => c.value);
}

test("TTS and ASR dropdowns use their own type lists", () => {
  const ctx = makeCtx();
  const inputs = renderDoc(ctx, { enabled: true, type: "openai_compat", base_url: "https://custom.example/v1", model: "tts-1", voice: "nova" });
  assert.deepEqual(optionValues(inputs.tts.type), ["openai_compat", "openai_chat_audio"]);
  assert.deepEqual(optionValues(inputs.asr.type), ["openai_compat"]);
});

test("switching to chat audio replaces retiring model but keeps custom URL and voice", () => {
  const ctx = makeCtx();
  const inputs = renderDoc(ctx, { enabled: true, type: "openai_compat", base_url: "https://custom.example/v1", model: "gpt-4o-mini-tts-2025-12-15", voice: "nova" });
  inputs.tts.type.value = "openai_chat_audio";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "gpt-audio-1.5");
  assert.equal(inputs.tts.base_url.value, "https://custom.example/v1");
  assert.equal(inputs.tts.voice.value, "nova");
});

test("switching with blank fields fills OpenAI defaults and does not clobber custom model on re-select", () => {
  const ctx = makeCtx();
  const inputs = renderDoc(ctx, { enabled: false, type: "openai_compat", base_url: "", model: "", voice: "" });
  inputs.tts.type.value = "openai_chat_audio";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.base_url.value, "https://api.openai.com/v1");
  assert.equal(inputs.tts.model.value, "gpt-audio-1.5");
  assert.equal(inputs.tts.voice.value, "alloy");

  // 用户改成服务方自定义的音频模型后再次触发保存/渲染或切类型，不能被硬改。
  inputs.tts.model.value = "my-provider-audio-model";
  inputs.tts.type.value = "openai_compat";
  inputs.tts.type.listeners.change();
  inputs.tts.type.value = "openai_chat_audio";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "my-provider-audio-model");
  assert.equal(inputs.tts.base_url.value, "https://api.openai.com/v1");
});

test("legacy openai_compat keeps retiring model untouched until user switches type", () => {
  const ctx = makeCtx();
  const inputs = renderDoc(ctx, { enabled: true, type: "openai_compat", base_url: "https://local.example/v1", model: "tts-1", voice: "custom" });
  assert.equal(inputs.tts.model.value, "tts-1");
  assert.equal(inputs.tts.voice.value, "custom");
});

test("retiring model matcher only matches exact official IDs and dated snapshots", () => {
  const ctx = makeCtx();
  assert.equal(ctx.isRetiringOpenAITTSModel("tts-1"), true);
  assert.equal(ctx.isRetiringOpenAITTSModel("tts-1-hd"), true);
  assert.equal(ctx.isRetiringOpenAITTSModel("gpt-4o-mini-tts"), true);
  assert.equal(ctx.isRetiringOpenAITTSModel("gpt-4o-mini-tts-2025-03-20"), true);
  assert.equal(ctx.isRetiringOpenAITTSModel("GPT-4O-MINI-TTS-2025-12-15"), true);
  assert.equal(ctx.isRetiringOpenAITTSModel("tts-1-local"), false);
  assert.equal(ctx.isRetiringOpenAITTSModel("tts-1-custom"), false);
  assert.equal(ctx.isRetiringOpenAITTSModel("gpt-4o-mini-tts-custom"), false);
});

test("custom model names are never replaced when switching types", () => {
  for (const customModel of ["tts-1-local", "gpt-4o-mini-tts-custom"]) {
    const ctx = makeCtx();
    const inputs = renderDoc(ctx, { enabled: true, type: "openai_compat", base_url: "https://third.example/v1", model: customModel, voice: "nova" });
    inputs.tts.type.value = "openai_chat_audio";
    inputs.tts.type.listeners.change();
    assert.equal(inputs.tts.model.value, customModel);
    inputs.tts.type.value = "openai_compat";
    inputs.tts.type.listeners.change();
    assert.equal(inputs.tts.model.value, customModel);
  }
});

test("switching back restores per-type drafts including typed keys and custom edits", () => {
  const ctx = makeCtx();
  const inputs = renderDoc(ctx, { enabled: true, type: "openai_compat", base_url: "https://third.example/v1", model: "tts-1", voice: "nova" });
  inputs.tts.api_key.value = "compat-draft-key";

  // 第一次切到 chat audio：退役型号替换、空位预填，但保留当前地址。
  inputs.tts.type.value = "openai_chat_audio";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "gpt-audio-1.5");
  assert.equal(inputs.tts.base_url.value, "https://third.example/v1");

  // 用户在 chat audio 草稿上改自定义地址与模型，再切回 compat：compat 草稿完整恢复。
  inputs.tts.base_url.value = "https://audio.example/v1";
  inputs.tts.api_key.value = "chat-draft-key";
  inputs.tts.model.value = "gpt-audio-1.5-snapshot";
  inputs.tts.voice.value = "marin";

  inputs.tts.type.value = "openai_compat";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "tts-1");
  assert.equal(inputs.tts.base_url.value, "https://third.example/v1");
  assert.equal(inputs.tts.api_key.value, "compat-draft-key");
  assert.equal(inputs.tts.voice.value, "nova");

  // 再切回 chat audio：刚才改过的 chat audio 草稿也应恢复，而不是重置成默认。
  inputs.tts.type.value = "openai_chat_audio";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "gpt-audio-1.5-snapshot");
  assert.equal(inputs.tts.base_url.value, "https://audio.example/v1");
  assert.equal(inputs.tts.api_key.value, "chat-draft-key");
  assert.equal(inputs.tts.voice.value, "marin");
});

test("official dated snapshots still get prefilled on first chat audio visit and restored on switch back", () => {
  const ctx = makeCtx();
  const inputs = renderDoc(ctx, { enabled: true, type: "openai_compat", base_url: "https://api.openai.com/v1", model: "gpt-4o-mini-tts-2025-12-15", voice: "alloy" });
  inputs.tts.type.value = "openai_chat_audio";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "gpt-audio-1.5");
  inputs.tts.type.value = "openai_compat";
  inputs.tts.type.listeners.change();
  assert.equal(inputs.tts.model.value, "gpt-4o-mini-tts-2025-12-15");
});
