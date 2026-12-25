// node --test internal/server/action_webui.test.cjs
// 只加载插件操作相关函数，验证确认弹窗、文件上传与下拉刷新分支。
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const vm = require("node:vm");

const source = readFileSync(join(__dirname, "webui", "app.js"), "utf8").replaceAll("\r", "");
const functions = [
  "pickActionFile",
  "renderActionState",
  "startPluginAction",
  "refreshOpenPluginActions",
  "readConfigValues",
  "configPersistedValues",
  "configIsDirty",
]
  .map((name) => {
    const normalIdx = source.indexOf("\nfunction " + name + "(");
    const asyncIdx = source.indexOf("\nasync function " + name + "(");
    const start = normalIdx !== -1 ? normalIdx : asyncIdx;
    assert.notEqual(start, -1, name);
    return source.slice(start + 1, source.indexOf("\n}", start) + 2);
  })
  .join("\n");

function makeEnv(confirmAnswer) {
  const calls = { fetch: [], timers: [], confirm: 0, modalOpen: 0 };
  const el = () => ({
    textContent: "",
    classList: { add() {}, remove() { calls.modalOpen++; }, toggle() {} },
    focus() {},
  });
  const actionMessageEl = el();
  const sandbox = {
    console,
    FormData,
    encodeURIComponent,
    JSON,
    Array,
    t: (key) => key,
    askConfirm: async () => { calls.confirm++; return confirmAnswer; },
    actionTitleEl: el(),
    actionMessageEl,
    actionImageEl: { ...el(), removeAttribute() {} },
    actionModal: { classList: { remove() {}, add() {} } },
    pushModalFocus() {},
    renderMarkdown() {},
    loadSettingsPlugins() {},
    configPlugin: null,
    configActionEls: new Map(),
    configInputs: new Map(),
    configInitial: null,
    configOpenId: 0,
    pluginActionRefreshSeq: 0,
    withLang: (u) => u,
    document: {
      activeElement: null,
      createElement: () => ({ value: "", textContent: "" }),
    },
    fetch: async (url, opts) => {
      calls.fetch.push({ url, opts });
      if (opts && opts.method === "POST") {
        return { ok: true, json: async () => ({ status: "started" }) };
      }
      return { ok: true, status: 200, json: async () => ({ status: "done", message: "finished" }) };
    },
    setTimeout: (cb) => { calls.timers.push(cb); return calls.timers.length; },
    clearTimeout() {},
  };
  vm.createContext(sandbox);
  vm.runInContext(functions, sandbox);
  const flush = async () => {
    for (let i = 0; i < 10 && calls.timers.length > 0; i++) {
      const next = calls.timers.shift();
      await next();
      await Promise.resolve();
    }
  };
  return { sandbox, calls, actionMessageEl, flush };
}

test("confirm=false does not call fetch or open progress modal", async () => {
  const { sandbox, calls } = makeEnv(false);
  await sandbox.startPluginAction("bundles", { key: "uninstall", label: "Uninstall", confirm: "Sure?" }, {});
  assert.equal(calls.confirm, 1);
  assert.equal(calls.fetch.length, 0);
  assert.equal(calls.modalOpen, 0);
});

test("file action uploads multipart to /file without JSON content-type header", async () => {
  const { sandbox, calls, actionMessageEl, flush } = makeEnv(true);
  const file = { name: "a.zip" };
  await sandbox.startPluginAction("bundles", { key: "install_zip", label: "Upload", token: "tk" }, { source: "x" }, null, file);
  assert.equal(calls.fetch.length, 1);
  const post = calls.fetch[0];
  assert.equal(post.url, "/api/plugins/bundles/actions/install_zip/file");
  assert.ok(post.opts.body instanceof FormData, "body should be FormData");
  assert.equal(post.opts.headers, undefined);
  await flush();
  assert.equal(actionMessageEl.textContent, "finished");
});

test("plain action still posts JSON with config and token", async () => {
  const { sandbox, calls, flush } = makeEnv(true);
  await sandbox.startPluginAction("bundles", { key: "uninstall", label: "Uninstall", confirm: "Sure?", token: "tk2" },
    { uninstall_name: "demo" }, null);
  assert.equal(calls.fetch.length, 1);
  const post = calls.fetch[0];
  assert.equal(post.url, "/api/plugins/bundles/actions/uninstall");
  assert.equal(post.opts.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(post.opts.body), { config: { uninstall_name: "demo" }, token: "tk2" });
  await flush();
});

test("ActionOnly fields do not mark config modal dirty", () => {
  const inputs = new Map();
  const uninstallEl = { value: "" };
  const realEl = { value: "33" };
  inputs.set("uninstall_name", uninstallEl);
  inputs.set("check_hours", realEl);
  const { sandbox } = makeEnv(true);
  sandbox.configPlugin = { config_fields: [
    { key: "uninstall_name", type: "select", action_only: true },
    { key: "check_hours", type: "int" },
  ] };
  sandbox.configInputs = inputs;
  sandbox.configInitial = JSON.stringify(sandbox.configPersistedValues());
  uninstallEl.value = "some-pack";
  assert.equal(sandbox.configIsDirty(), false, "picking uninstall target must not dirty config");
  realEl.value = "24";
  assert.equal(sandbox.configIsDirty(), true, "changing real field must dirty config");
});

test("refreshOpenPluginActions updates select options and preserves valid draft value", async () => {
  const makeSelect = (pairs, cur) => ({
    value: cur,
    _opts: pairs.map(([v, l]) => ({ value: v, textContent: l })),
    get options() { return this._opts; },
    replaceChildren() { this._opts = []; },
    appendChild(o) { this._opts.push(o); },
  });
  const pickSel = makeSelect([["", "Pick"], ["gone", "gone"]], "gone");
  const otherSel = makeSelect([["", "All"], ["keep", "keep"], ["old", "old"]], "keep");

  const { sandbox } = makeEnv(true);
  sandbox.configPlugin = {
    name: "bundles",
    actions: [],
    config_fields: [
      { key: "uninstall_name", type: "select", default: "", options: [] },
      { key: "mode", type: "select", default: "", options: [] },
    ],
  };
  sandbox.configActionEls = new Map();
  sandbox.configInputs = new Map([["uninstall_name", pickSel], ["mode", otherSel]]);

  const realFetch = sandbox.fetch;
  sandbox.fetch = async (url, opts) => {
    if (String(url).endsWith("/api/plugins")) {
      return { json: async () => [{
        name: "bundles",
        actions: [],
        config_fields: [
          { key: "uninstall_name", type: "select", default: "", options: [{ value: "", label: "Pick" }, { value: "new", label: "new" }] },
          { key: "mode", type: "select", default: "", options: [{ value: "", label: "All" }, { value: "keep", label: "keep" }, { value: "fresh", label: "fresh" }] },
        ],
      }] };
    }
    return realFetch(url, opts);
  };

  await sandbox.refreshOpenPluginActions("bundles");
  assert.deepEqual(pickSel.options.map((o) => o.value), ["", "new"]);
  assert.equal(pickSel.value, "");
  assert.deepEqual(otherSel.options.map((o) => o.value), ["", "keep", "fresh"]);
  assert.equal(otherSel.value, "keep");
});

function pluginListResponse(options) {
  return {
    json: async () => [{
      name: "bundles",
      actions: [],
      config_fields: [{ key: "uninstall_name", type: "select", default: "", options }],
    }],
  };
}

test("overlapping refreshes ignore older response arriving late", async () => {
  const { sandbox } = makeEnv(true);
  const select = (() => {
    const sel = {
      value: "",
      _opts: [{ value: "", textContent: "Pick" }],
      get options() { return this._opts; },
      replaceChildren() { this._opts = []; },
      appendChild(o) { this._opts.push(o); },
    };
    return sel;
  })();
  sandbox.configOpenId = 10;
  sandbox.configPlugin = {
    name: "bundles", actions: [],
    config_fields: [{ key: "uninstall_name", type: "select", default: "", options: [] }],
  };
  sandbox.configActionEls = new Map();
  sandbox.configInputs = new Map([["uninstall_name", select]]);

  const resolvers = [];
  sandbox.fetch = () => new Promise((resolve) => { resolvers.push(resolve); });

  const p1 = sandbox.refreshOpenPluginActions("bundles");
  const p2 = sandbox.refreshOpenPluginActions("bundles");
  assert.equal(resolvers.length, 2);

  // 后发的 p2 先回来：应用最新候选 fresh
  resolvers[1](pluginListResponse([{ value: "", label: "Pick" }, { value: "fresh", label: "fresh" }]));
  await p2;
  assert.deepEqual(select.options.map((o) => o.value), ["", "fresh"]);

  // 早发的 p1 晚回来（带着已卸载的 demo）：必须被丢弃，不能覆盖 fresh
  resolvers[0](pluginListResponse([{ value: "", label: "Pick" }, { value: "demo", label: "demo" }]));
  await p1;
  assert.deepEqual(select.options.map((o) => o.value), ["", "fresh"]);
});

test("in-flight refresh from previous modal instance cannot write into reopened modal", async () => {
  const makeSel = (opts, val) => ({
    value: val,
    _opts: opts.map(([v, l]) => ({ value: v, textContent: l })),
    get options() { return this._opts; },
    replaceChildren() { this._opts = []; },
    appendChild(o) { this._opts.push(o); },
  });
  const oldSel = makeSel([["", "Pick"]], "");
  const { sandbox } = makeEnv(true);
  sandbox.configOpenId = 10;
  sandbox.configPlugin = {
    name: "bundles", actions: [],
    config_fields: [{ key: "uninstall_name", type: "select", default: "", options: [] }],
  };
  sandbox.configActionEls = new Map();
  sandbox.configInputs = new Map([["uninstall_name", oldSel]]);

  const resolvers = [];
  sandbox.fetch = () => new Promise((resolve) => { resolvers.push(resolve); });
  const p1 = sandbox.refreshOpenPluginActions("bundles");

  // 关掉旧弹窗再重开同一个插件：configOpenId 变成 11，表单换成新实例
  const newSel = makeSel([["", "Pick"], ["reopened", "reopened"]], "reopened");
  sandbox.configOpenId = 11;
  sandbox.configPlugin = {
    name: "bundles", actions: [],
    config_fields: [{ key: "uninstall_name", type: "select", default: "", options: [{ value: "", label: "Pick" }, { value: "reopened", label: "reopened" }] }],
  };
  sandbox.configInputs = new Map([["uninstall_name", newSel]]);

  resolvers[0](pluginListResponse([{ value: "", label: "Pick" }, { value: "demo", label: "demo" }]));
  await p1;
  assert.deepEqual(newSel.options.map((o) => o.value), ["", "reopened"]);
  assert.equal(newSel.value, "reopened");
  assert.deepEqual(oldSel.options.map((o) => o.value), [""], "旧弹窗输入框也不应被写入");
});
