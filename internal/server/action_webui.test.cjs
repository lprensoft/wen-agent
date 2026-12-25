// node --test internal/server/action_webui.test.cjs
// 只加载插件操作相关函数，验证确认弹窗与文件上传分支。
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const vm = require("node:vm");

const source = readFileSync(join(__dirname, "webui", "app.js"), "utf8").replaceAll("\r", "");
const functions = ["pickActionFile", "renderActionState", "startPluginAction"]
  .map((name) => {
    const start = source.indexOf("function " + name + "(");
    assert.notEqual(start, -1, name);
    return source.slice(source.lastIndexOf("\n", start) + 1, source.indexOf("\n}", start) + 2);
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
    t: (key) => key,
    askConfirm: async () => { calls.confirm++; return confirmAnswer; },
    actionTitleEl: el(),
    actionMessageEl,
    actionImageEl: { ...el(), removeAttribute() {} },
    actionModal: { classList: { remove() {}, add() {} } },
    pushModalFocus() {},
    renderMarkdown() {},
    loadSettingsPlugins() {},
    refreshOpenPluginActions() {},
    document: { activeElement: null },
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
