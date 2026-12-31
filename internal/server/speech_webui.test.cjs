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
