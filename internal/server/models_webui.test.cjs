// node --test internal/server/models_webui.test.cjs
// 只加载模型设置相关函数，避免启动聊天界面、计时器和实时连接。
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const vm = require("node:vm");

const source = readFileSync(join(__dirname, "webui", "app.js"), "utf8").replaceAll("\r", "");
const functions = [
  "withLang", "requestModels", "putModels", "payloadFromDoc", "mapModelReferences",
  "openProviderModal", "openModelModal", "saveModel", "closeModelModal", "deleteProvider",
  "promptCacheValue", "invalidateProviderTest", "closeProviderModal", "saveProvider", "testProvider",
].map((name) => {
  const start = source.indexOf("function " + name + "(");
  assert.notEqual(start, -1, name);
  return source.slice(source.lastIndexOf("\n", start) + 1, source.indexOf("\n}", start) + 2);
}).join("\n");

function editor() {
  const button = { disabled: false };
  const requests = [];
  const element = () => ({
    classList: { add() {}, remove() {}, toggle() {} },
    focus() {}, append() {}, appendChild() {}, addEventListener() {},
  });
  const input = (value) => ({ ...element(), value: String(value ?? "") });
  const ctx = {
    I18N: { lang: "en" },
    t: (key, args) => args?.msg || key,
    errText: (e) => e?.message || String(e),
    pushModalFocus() {}, popModalFocus() {}, showToast() {}, providerCardFocusTarget() {},
    askConfirm: async () => true,
    $: () => button,
    document: { createElement: element },
    textInput: input, numberInput: input, fieldEl: element, switchInput: () => ({}),
    providerModal: element(), providerForm: element(), providerTitleEl: element(),
    modelModal: element(), modelForm: element(), modelTitleEl: element(),
    modelsDoc: {
      revision: "v1", current: { provider: "local", model: "m" },
      providers: [{ name: "local", base_url: "http://localhost", type: "openai_compat", models: [{ id: "m" }] }],
    },
    providerTestSeq: 0, confirm: () => true,
    showModelsError(msg) { ctx.message = msg; },
    showModelError(msg) { ctx.message = msg; },
    modelsWriting: false, modelsSynced: true, modelsReadSeq: 0, modelRoles: ["helper", "background"],
    showProviderError(msg) { ctx.message = msg; },
    renderModels(doc) { ctx.modelsDoc = doc; },
    lockModelControls() {},
    fetch(url, options) {
      return new Promise((resolve) => requests.push({
        url, options,
        finish(status, data) { resolve({ ok: status === 200, status, json: async () => data }); },
      }));
    },
  };
  vm.runInNewContext(functions, ctx);
  ctx.openProviderModal("local");
  return { ctx, requests, button };
}

test("a late probe cannot overwrite the save conflict after reloading", async () => {
  const { ctx, requests, button } = editor();
  const probe = ctx.testProvider();
  const save = ctx.saveProvider();
  assert.equal(requests[1].url, "/api/models?lang=en");
  assert.equal(JSON.parse(requests[1].options.body).base_revision, "v1");
  requests[1].finish(409, { error: "conflict" });
  await new Promise(setImmediate);
  assert.equal(requests[2].url, "/api/models?lang=en");
  const helper = { provider: "local", model: "m" };
  requests[2].finish(200, { ...ctx.modelsDoc, revision: "v2", helper });
  await save;
  assert.equal(ctx.payloadFromDoc().base_revision, "v2");
  assert.deepEqual(ctx.payloadFromDoc().helper, helper);
  requests[0].finish(200, {});
  await probe;
  assert.equal(ctx.message, "conflict");
  assert.equal(button.disabled, false);
});

test("closing the editor invalidates a pending probe and its cleanup", async () => {
  const { ctx, requests, button } = editor();
  const old = ctx.testProvider();
  ctx.closeProviderModal();
  assert.equal(button.disabled, false);
  ctx.providerEditing = "local";
  const current = ctx.testProvider();
  requests[0].finish(400, { error: "late failure" });
  await old;
  assert.equal(ctx.message, "provider.testing");
  assert.equal(button.disabled, true);
  requests[1].finish(200, {});
  await current;
  assert.equal(ctx.message, "provider.testOk");
  assert.equal(button.disabled, false);
});

for (const kind of ["provider", "model"]) {
  test(kind + " editor keeps its original revision after a conflict until reopened", async () => {
    const { ctx, requests } = editor();
    const open = () => kind === "provider" ? ctx.openProviderModal("local") : ctx.openModelModal("local", "m");
    const save = () => kind === "provider" ? ctx.saveProvider() : ctx.saveModel();
    open();
    const latest = {
      ...ctx.modelsDoc,
      revision: "v2",
      providers: [{ ...ctx.modelsDoc.providers[0], base_url: "http://localhost:9000", models: [{ id: "m", name: "updated" }] }],
    };
    for (let i = 0; i < 2; i++) {
      const pending = save();
      const put = requests[2 * i];
      const body = JSON.parse(put.options.body);
      assert.equal(body.base_revision, "v1");
      if (kind === "provider") assert.equal(body.providers[0].base_url, "http://localhost");
      else assert.equal(body.providers[0].models[0].name, undefined);
      put.finish(409, { error: "conflict" });
      await new Promise(setImmediate);
      requests[2 * i + 1].finish(200, latest);
      await pending;
      assert.equal(ctx.message, "conflict");
      assert.equal(ctx.modelsDoc.providers[0].base_url, "http://localhost:9000");
      assert.equal(ctx.modelsDoc.providers[0].models[0].name, "updated");
    }
    open();
    const pending = save();
    const body = JSON.parse(requests[4].options.body);
    assert.equal(body.base_revision, "v2");
    assert.equal(body.providers[0].base_url, "http://localhost:9000");
    requests[4].finish(200, { ...latest, revision: "v3" });
    await pending;
  });
}

test("deleting the current provider is blocked before sending a request", async () => {
  const { ctx, requests } = editor();
  const first = { name: "Ζευς", ref: "first", models: [{ id: "m" }] };
  const second = { name: "ΖΕΥΣ", ref: "second", models: [{ id: "m" }] };
  ctx.modelsDoc.providers = [first, second];
  ctx.modelsDoc.current = { provider: first.name, model: "m" };
  await ctx.deleteProvider(first.name);
  assert.equal(ctx.message, "models.providerInUse");
  assert.equal(requests.length, 0);

  const pending = ctx.deleteProvider(second.name);
  const body = JSON.parse(requests[0].options.body);
  assert.deepEqual(body.providers.map((p) => p.ref), ["first"]);
  requests[0].finish(200, { ...ctx.modelsDoc, providers: [first], revision: "v2" });
  await pending;
});
