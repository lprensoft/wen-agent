import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const appPath = path.resolve(here, "..", "webui", "app.js");
const src = fs.readFileSync(appPath, "utf8").replace(/\r\n/g, "\n");

function slice(start, end) {
  const i = src.indexOf(start);
  if (i < 0) throw new Error("start marker not found: " + start);
  const j = src.indexOf(end, i + start.length);
  if (j < 0) throw new Error("end marker not found: " + end);
  return src.slice(i, j);
}

// 只抽取被测的真实函数，外围 DOM/fetch 由下面的最小桩接管。
const CHUNKS = {
  session: slice("// 恢复选中项后把侧栏高亮对齐", "// ---------- 当前会话的后台同步 ----------"),
  sync: slice("function domainOf(msgs) {", "setInterval(syncCurrentSession, 5000);"),
  sending: slice("function setSending(on) {", "// ---------- 主题"),
  pluginLoad: slice("async function loadSettingsPlugins() {", "// ---------- 角色状态 ----------"),
  pluginRender: slice("function renderSettingsPlugins(list, seq) {", "function renderSettingsPluginsView() {"),
  pluginOpen: slice("function openPluginConfig(p) {", "// 操作结束后就地更新配置弹窗里那几个按钮的文案。"),
  pluginClose: slice("function closePluginConfig() {", "// configIsDirty 按 readConfigValues()"),
  pluginRequestClose: slice("async function requestClosePluginConfig() {", "// buildConfigField 按字段声明生成一行表单项，并登记其输入元素"),
  pluginSave: slice("function readConfigValues() {", '$("#btn-config-save").addEventListener'),
};

function makeClassList(initial) {
  const set = new Set(initial || []);
  return {
    add(...c) {
      for (const x of c) set.add(x);
    },
    remove(...c) {
      for (const x of c) set.delete(x);
    },
    toggle(c, on) {
      const want = on === undefined ? !set.has(c) : !!on;
      if (want) set.add(c);
      else set.delete(c);
      return want;
    },
    contains(c) {
      return set.has(c);
    },
  };
}

function makeElement(classes) {
  return {
    textContent: "",
    value: "",
    disabled: false,
    hidden: false,
    title: "",
    innerHTML: "",
    dataset: {},
    children: [],
    classList: makeClassList(classes),
    appendChild(child) {
      this.children.push(child);
      return child;
    },
    append(...children) {
      this.children.push(...children);
    },
    querySelector() {
      return null;
    },
    querySelectorAll() {
      return [];
    },
    addEventListener() {},
    setAttribute() {},
    focus() {},
  };
}

function defer() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const tick = () => new Promise((resolve) => setImmediate(resolve));
async function flush() {
  for (let i = 0; i < 6; i++) await tick();
}

function okJson(data) {
  return { ok: true, status: 200, json: async () => data };
}

function makeCtx(names) {
  const calls = [];
  const state = {
    // 会话与后台同步状态
    currentSession: null,
    currentDomain: "",
    sessionEpoch: 0,
    busy: false,
    sending: false,
    flowEpoch: 0,
    pendingSelectId: null,
    sessionSelectSeq: 0,
    deletedSessions: new Set(),
    renderedFp: "",
    syncDirty: false,
    followStick: true,
    inputEl: {
      value: "",
      focus() {
        state.focusCount++;
      },
    },
    messagesEl: { scrollTop: 0, scrollHeight: 0, clientHeight: 0 },
    scrollLatestBtn: { classList: makeClassList() },
    sendBtn: { title: "", classList: makeClassList(), setAttribute() {} },
    sessionListEl: { querySelectorAll: () => [] },
    document: { hidden: false, hasFocus: () => true, addEventListener() {} },
    renderCount: 0,
    rendered: null,
    markReadCalls: [],
    clearMessagesCount: 0,
    loadPinnedCount: 0,
    loadSessionsCount: 0,
    toastCalls: [],
    focusCount: 0,

    // 插件配置弹窗与清单状态
    pluginsLoadSeq: 0,
    pluginsLoading: false,
    pluginsLoadError: "",
    pluginsCache: [],
    pluginsLoaded: false,
    configPlugin: null,
    configOpenSeq: 0,
    configOpenId: 0,
    configInitial: null,
    configClosePending: false,
    configInputs: new Map(),
    configActionEls: new Map(),
    configSavingPlugins: new Set(),
    viewCalls: 0,
    lastViewLoading: false,
    updateBadgeCalls: 0,
    configModal: makeElement(["hidden"]),
    configTitleEl: makeElement(),
    configFormEl: makeElement(),
    configErrorEl: makeElement(),
    configSaveBtn: makeElement(),
    resetBtn: makeElement(),
    settingsPluginsEl: makeElement(),
  };

  state.t = (k, p) => (p ? k + JSON.stringify(p) : k);
  state.errText = (e) => (e && e.message) || String(e);
  state.withLang = (u) => u;
  state.showToast = (msg, kind) => {
    state.toastCalls.push({ msg, kind });
  };
  state.renderHistory = (msgs) => {
    state.renderCount++;
    state.rendered = msgs;
  };
  state.scrollBottom = () => {};
  state.markRead = (id, mark) => {
    state.markReadCalls.push({ id, mark });
  };
  state.readMarkOf = (data) => (data && data.updated_at) || "mark";
  state.chatVisible = () => true;
  state.clearMessages = () => {
    state.clearMessagesCount++;
  };
  state.loadPinnedState = () => {
    state.loadPinnedCount++;
  };
  state.loadSessions = async () => {
    state.loadSessionsCount++;
  };

  state.renderSettingsPluginsView = () => {
    state.viewCalls++;
    state.lastViewLoading = state.pluginsLoading;
  };
  state.updatePluginsBadge = () => {
    state.updateBadgeCalls++;
  };
  state.pushModalFocus = () => {};
  state.popModalFocus = () => {};
  state.pluginCardFocusTarget = () => null;
  state.askConfirm = async () => false;
  state.configIsDirty = () => false;
  state.buildConfigField = () => makeElement();
  state.$ = (sel) => (sel === "#btn-config-reset" ? state.resetBtn : makeElement());

  state.fetchCalls = calls;
  state.fetch = (url, opts) => {
    const d = defer();
    calls.push({ url, opts: opts || {}, deferred: d });
    return d.promise;
  };

  const ctx = vm.createContext(state);
  for (const name of names) {
    vm.runInContext(CHUNKS[name], ctx, { filename: "app.js:" + name });
  }
  return {
    state,
    calls,
    run: (code) => vm.runInContext(code, ctx),
  };
}

async function makeSessionCtx() {
  return makeCtx(["session", "sync", "sending"]);
}

async function makePluginCtx() {
  return makeCtx(["pluginLoad", "pluginRender", "pluginOpen", "pluginClose", "pluginRequestClose", "pluginSave"]);
}

function pluginObj(name) {
  return {
    name,
    config_fields: [{ key: "text", type: "text", label: "文本", default: "" }],
    config: { text: "" },
    actions: [],
  };
}

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

test("P1 同一会话迟到轮询在发送开始后不覆盖流式内容，收尾强制同步可重画", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s1";
  state.currentDomain = "old-domain";
  state.sessionEpoch = 2;
  state.renderedFp = "1|t0";

  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");

  run("setSending(true)");
  assert.equal(state.busy, true);
  assert.equal(state.flowEpoch, 1);

  calls[0].deferred.resolve(okJson({ messages: [{ ts: "t1", tag: "new-domain", content: "partial" }] }));
  await poll;

  assert.equal(state.renderCount, 0, "发送中不得重画历史");
  assert.equal(state.markReadCalls.length, 0, "发送中不得推进已读");
  assert.equal(state.renderedFp, "1|t0");
  assert.equal(state.currentDomain, "old-domain");

  run("setSending(false)");
  assert.equal(state.busy, false);
  const forced = run("syncCurrentSession(true)");
  assert.equal(calls.length, 2);
  calls[1].deferred.resolve(okJson({ messages: [{ ts: "t1", tag: "done-domain", content: "done" }] }));
  await forced;

  assert.equal(state.renderCount, 1, "收尾强制同步必须重画");
  assert.equal(state.renderedFp, "1|t1");
  assert.equal(state.currentDomain, "done-domain");
  assert.equal(state.markReadCalls.length, 1);
});

test("P1 发送很快结束时，发送前发出的轮询仍按代际丢弃", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s1";
  state.currentDomain = "old-domain";
  state.sessionEpoch = 2;
  state.renderedFp = "1|t0";

  const poll = run("syncCurrentSession()");
  run("setSending(true)");
  run("setSending(false)");

  calls[0].deferred.resolve(okJson({ messages: [{ ts: "t1", tag: "stale", content: "old" }] }));
  await poll;

  assert.equal(state.renderCount, 0);
  assert.equal(state.markReadCalls.length, 0);
  assert.equal(state.renderedFp, "1|t0");
  assert.equal(state.currentDomain, "old-domain");
});

test("P1 refreshFp 在发送中不执行，发送开始后到达的旧响应也不写指纹", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s1";
  state.currentDomain = "old-domain";
  state.sessionEpoch = 2;
  state.renderedFp = "1|t0";

  run("setSending(true)");
  run("refreshFp()");
  assert.equal(calls.length, 0, "busy 时 refreshFp 不应发请求");

  run("setSending(false)");
  const stale = run("refreshFp()");
  assert.equal(calls.length, 1);
  run("setSending(true)");
  calls[0].deferred.resolve(okJson({ messages: [{ ts: "t9", tag: "stale", content: "partial" }] }));
  await stale;

  assert.equal(state.currentDomain, "old-domain");
  assert.equal(state.renderedFp, "1|t0");
  assert.equal(state.markReadCalls.length, 0);

  run("setSending(false)");
  const fresh = run("refreshFp()");
  assert.equal(calls.length, 2);
  calls[1].deferred.resolve(okJson({ messages: [{ ts: "t9", tag: "final", content: "done" }] }));
  await fresh;

  assert.equal(state.currentDomain, "final");
  assert.equal(state.renderedFp, "1|t9");
  assert.equal(state.markReadCalls.length, 1);
});

test("P2 发送期间丢弃的轮询在收尾强制重同步，补回后台消息且已读不超前", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const allMsgs = [
    { ts: "t1", content: "一" },
    { ts: "t2", content: "二" },
    { ts: "t3", content: "三" },
    { ts: "t4", content: "后台新消息" },
  ];
  state.currentSession = "s1";
  state.currentDomain = "old-domain";
  state.sessionEpoch = 2;
  state.renderedFp = "3|t3";

  // 后台产生新消息，轮询带着服务端完整历史发出。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");

  // 用户开始发送：旧轮询被 busy/flowEpoch 丢弃，但必须留下待补同步标记。
  run("setSending(true)");
  calls[0].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await poll;
  assert.equal(state.renderCount, 0, "发送中不能渲染历史");
  assert.equal(state.markReadCalls.length, 0, "发送中不能推进已读");
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.syncDirty, true, "被丢弃的同步必须留下脏标记");

  // 发送成功收尾：先强制重同步完整历史，而不是只调用 refreshFp 对齐指纹。
  run("setSending(false)");
  const after = run("syncAfterTurn()");
  await tick();
  assert.equal(calls.length, 2, "收尾应重新向服务端取完整历史");
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await after;

  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 4, "renderHistory 必须收到 4 条完整历史");
  assert.equal(state.rendered[3].content, "后台新消息");
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.syncDirty, false);
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-4", "已读只在完整历史渲染后才推进");
});

test("P2 收尾强制同步失败时 renderedFp 失效，下一次普通轮询会重画", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "3|t3";

  // busy 期间直接跳过的轮询也要标记。
  run("setSending(true)");
  await run("syncCurrentSession()");
  assert.equal(calls.length, 0);
  assert.equal(state.syncDirty, true);

  run("setSending(false)");
  const after = run("syncAfterTurn()");
  await tick();
  assert.equal(calls.length, 1);
  calls[0].deferred.reject(new Error("offline"));
  await after;

  assert.equal(state.syncDirty, false);
  assert.equal(state.renderedFp, "", "强制同步失败后指纹必须失效");
  assert.equal(state.renderCount, 0);

  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 2);
  calls[1].deferred.resolve(okJson({
    messages: [{ ts: "t1" }, { ts: "t2" }, { ts: "t3" }],
    updated_at: "r3",
  }));
  await poll;
  assert.equal(state.renderCount, 1, "下一次普通轮询必须重画");
  assert.equal(state.rendered.length, 3);
});

test("P3 创建响应回来前已被删除的新会话不会被选中", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s-old";
  state.sessionEpoch = 3;
  state.deletedSessions.add("s-new");

  const created = run("newSession()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions");
  assert.equal(calls[0].opts.method, "POST");
  calls[0].deferred.resolve(okJson({ id: "s-new" }));
  const id = await created;

  assert.equal(id, "", "已删除的新会话应返回空串中止发送");
  assert.equal(state.currentSession, "s-old");
  assert.equal(state.sessionEpoch, 3);
  assert.equal(state.clearMessagesCount, 0);
  assert.equal(state.focusCount, 0);
  assert.equal(state.loadSessionsCount, 1);
});

test("P3 新会话正常创建仍会提交并聚焦", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s-old";
  state.sessionEpoch = 3;

  const created = run("newSession()");
  calls[0].deferred.resolve(okJson({ id: "s-fresh" }));
  const id = await created;

  assert.equal(id, "s-fresh");
  assert.equal(state.currentSession, "s-fresh");
  assert.equal(state.sessionEpoch, 4);
  assert.equal(state.clearMessagesCount, 1);
  assert.equal(state.focusCount, 1);
  assert.equal(state.loadSessionsCount, 1);
});

test("P3 迟到选择响应指向已删除会话时不提交", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s-old";
  state.sessionEpoch = 3;
  state.deletedSessions.add("s-gone");

  const opening = run('selectSession("s-gone")');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s-gone");
  calls[0].deferred.resolve(okJson({ messages: [{ ts: "t1", tag: "x" }] }));
  await opening;

  assert.equal(state.currentSession, "s-old");
  assert.equal(state.sessionEpoch, 3);
  assert.equal(state.renderCount, 0);
  assert.equal(state.loadSessionsCount, 1);
  assert.equal(state.pendingSelectId, null);
});

test("P3 当前显示的会话已被删除时，迟到选择响应只清空不提交", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s-gone";
  state.sessionEpoch = 3;
  state.deletedSessions.add("s-gone");

  const opening = run('selectSession("s-gone")');
  calls[0].deferred.resolve(okJson({ messages: [{ ts: "t1" }] }));
  await opening;

  assert.equal(state.currentSession, null);
  assert.equal(state.sessionEpoch, 4);
  assert.equal(state.clearMessagesCount, 1);
  assert.equal(state.renderCount, 0);
  assert.equal(state.loadSessionsCount, 1);
});

test("P2 插件配置保存失败后清单加载态必须收尾且保留弹窗错误", async () => {
  const { state, calls, run } = await makePluginCtx();
  state.pluginsLoaded = true;
  state.pluginsCache = [{ name: "a", enabled: true }];

  // 在途的清单 GET 先把界面置为 loading。
  const staleLoad = run("loadSettingsPlugins()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/plugins");
  assert.equal(state.pluginsLoading, true);

  run("openPluginConfig(" + JSON.stringify(pluginObj("a")) + ")");
  assert.equal(state.configPlugin.name, "a");
  assert.equal(state.configSaveBtn.disabled, false);

  const saving = run("savePluginConfig()");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/plugins/a/config");
  assert.equal(calls[1].opts.method, "PUT");
  assert.equal(state.configSaveBtn.disabled, true);

  calls[1].deferred.reject(new Error("boom"));
  await saving;
  await flush();

  assert.equal(calls.length, 3, "保存失败应重拉权威清单");
  assert.equal(calls[2].url, "/api/plugins");
  assert.match(state.configErrorEl.textContent, /saveFailed.*boom/);
  assert.equal(state.configErrorEl.classList.contains("hidden"), false);
  assert.equal(state.configModal.classList.contains("hidden"), false);
  assert.equal(state.pluginsLoading, true);

  calls[2].deferred.resolve(okJson([{ name: "a", enabled: false }]));
  await flush();

  assert.equal(state.pluginsLoading, false, "清单加载态必须收尾");
  assert.equal(state.pluginsCache.length, 1);
  assert.equal(state.pluginsCache[0].enabled, false);
  assert.equal(state.pluginsLoadError, "");
  assert.equal(state.configModal.classList.contains("hidden"), false, "失败后弹窗应保留");
  assert.match(state.configErrorEl.textContent, /saveFailed.*boom/, "重载清单不得冲掉弹窗错误");
  assert.equal(state.configSaveBtn.disabled, false);

  // 更早的在途 GET 现在才回来：序号已过期，不能覆盖新清单。
  calls[0].deferred.resolve(okJson([{ name: "stale" }]));
  await staleLoad;
  assert.equal(state.pluginsCache[0].name, "a");
});

test("P2 旧弹窗保存成功的迟到响应不关闭新开的弹窗", async () => {
  const { state, calls, run } = await makePluginCtx();
  run("openPluginConfig(" + JSON.stringify(pluginObj("a")) + ")");
  const savingA = run("savePluginConfig()");
  const putA = calls[0];
  assert.equal(putA.url, "/api/plugins/a/config");

  run("closePluginConfig()");
  assert.equal(state.configModal.classList.contains("hidden"), true);
  assert.equal(state.configOpenId, 0);

  run("openPluginConfig(" + JSON.stringify(pluginObj("b")) + ")");
  assert.equal(state.configModal.classList.contains("hidden"), false);
  assert.equal(state.configPlugin.name, "b");

  // 模拟新弹窗自己的保存进行中：旧响应不得改它的按钮与状态。
  state.configSaveBtn.disabled = true;
  state.configErrorEl.textContent = "B-keep";
  state.configErrorEl.classList.remove("hidden");

  putA.deferred.resolve(okJson([{ name: "a" }, { name: "b" }]));
  await savingA;
  await flush();

  assert.equal(state.configModal.classList.contains("hidden"), false, "旧保存响应不得关闭新弹窗");
  assert.equal(state.configPlugin.name, "b");
  assert.equal(state.configErrorEl.textContent, "B-keep");
  assert.equal(state.configSaveBtn.disabled, true, "旧保存响应不得改新弹窗按钮状态");
});

test("P2 旧弹窗保存失败的迟到响应不污染新开的弹窗", async () => {
  const { state, calls, run } = await makePluginCtx();
  run("openPluginConfig(" + JSON.stringify(pluginObj("a")) + ")");
  const savingA = run("savePluginConfig()");
  const putA = calls[0];

  run("closePluginConfig()");
  run("openPluginConfig(" + JSON.stringify(pluginObj("b")) + ")");
  state.configSaveBtn.disabled = true;
  state.configErrorEl.textContent = "B-keep-failure";
  state.configErrorEl.classList.remove("hidden");

  putA.deferred.reject(new Error("old fail"));
  await savingA;
  await flush();

  assert.equal(state.configModal.classList.contains("hidden"), false);
  assert.equal(state.configPlugin.name, "b");
  assert.equal(state.configErrorEl.textContent, "B-keep-failure", "旧失败不得写进新弹窗");
  assert.equal(state.configSaveBtn.disabled, true, "旧失败不得恢复新弹窗按钮");
  assert.equal(state.toastCalls.length >= 1, true);

  // 失败仍要收尾全局加载态：重拉清单并完成它。
  const reload = calls[calls.length - 1];
  assert.equal(reload.url, "/api/plugins");
  reload.deferred.resolve(okJson([{ name: "b" }]));
  await flush();
  assert.equal(state.pluginsLoading, false);
  assert.equal(state.configModal.classList.contains("hidden"), false);
  assert.equal(state.configErrorEl.textContent, "B-keep-failure");
});

test("P2 同一弹窗的过期保存成功仍触发重拉并关闭自己", async () => {
  const { state, calls, run } = await makePluginCtx();
  run("openPluginConfig(" + JSON.stringify(pluginObj("a")) + ")");
  const savingA = run("savePluginConfig()");
  const putA = calls[0];

  // 后发的清单 GET 占住序号，让保存响应变成过期成功。
  run("loadSettingsPlugins()");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/plugins");

  putA.deferred.resolve(okJson([{ name: "a", enabled: true }]));
  await savingA;
  await flush();

  assert.equal(state.configModal.classList.contains("hidden"), true, "原弹窗仍按成功关闭");
  assert.equal(state.configPlugin, null);
  assert.equal(calls.length, 3, "过期成功应再拉一次权威清单");
  assert.equal(calls[2].url, "/api/plugins");

  calls[1].deferred.resolve(okJson([{ name: "stale" }]));
  calls[2].deferred.resolve(okJson([{ name: "a", enabled: true }]));
  await flush();
  assert.equal(state.pluginsCache.length, 1);
  assert.equal(state.pluginsCache[0].name, "a");
  assert.equal(state.pluginsLoading, false);
});

test("P2 同插件保存中禁止重开、不同插件可并行，完成后用新配置打开", async () => {
  const { state, calls, run } = await makePluginCtx();
  const aOld = pluginObj("a");
  run("openPluginConfig(" + JSON.stringify(aOld) + ")");
  const savingA = run("savePluginConfig()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/plugins/a/config");
  assert.equal(state.configSavingPlugins.has("a"), true);

  run("closePluginConfig()");
  // 同一插件保存未返回：重新打开被阻止并提示，不会发出第二份 PUT。
  run("openPluginConfig(" + JSON.stringify(aOld) + ")");
  assert.equal(state.configModal.classList.contains("hidden"), true, "保存中不得打开旧配置弹窗");
  assert.equal(state.configPlugin, null);
  assert.equal(calls.length, 1, "不得发出第二份并发 PUT");
  const blockToast = state.toastCalls[state.toastCalls.length - 1];
  assert.match(blockToast.msg, /settings\.plugins\.saveInProgress/);
  assert.match(blockToast.msg, /"a"/);

  // 不同插件不受影响，仍可打开并保存。
  const b = pluginObj("b");
  run("openPluginConfig(" + JSON.stringify(b) + ")");
  assert.equal(state.configPlugin.name, "b");
  const savingB = run("savePluginConfig()");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/plugins/b/config");
  calls[1].deferred.resolve(okJson([
    { ...aOld, config: { text: "old-a" } },
    { ...b, config: { text: "new-b" } },
  ]));
  await savingB;
  assert.equal(state.configModal.classList.contains("hidden"), true);
  assert.equal(state.configSavingPlugins.has("a"), true);
  assert.equal(state.configSavingPlugins.has("b"), false);

  // A 的旧请求最后返回：不能覆盖 B 刷新的权威清单，应触发重拉。
  calls[0].deferred.resolve(okJson([{ ...aOld, config: { text: "stale-a" } }]));
  await savingA;
  await flush();
  assert.equal(calls.length, 3, "过期保存响应应重拉权威清单");
  assert.equal(calls[2].url, "/api/plugins");
  assert.equal(state.configSavingPlugins.has("a"), false);

  const freshA = { ...aOld, config: { text: "fresh-a" } };
  calls[2].deferred.resolve(okJson([freshA, { ...b, config: { text: "new-b" } }]));
  await flush();
  assert.equal(state.pluginsCache[0].config.text, "fresh-a");

  run("openPluginConfig(" + JSON.stringify(state.pluginsCache[0]) + ")");
  assert.equal(state.configModal.classList.contains("hidden"), false, "保存完成且清单刷新后可重新打开");
  assert.equal(state.configPlugin.name, "a");
  assert.equal(state.configPlugin.config.text, "fresh-a");
});

test("P2 插件保存中提示的 i18n 中英对齐且两处都带 {name}", async () => {
  const i18nPath = path.resolve(here, "..", "webui", "i18n.js");
  const i18nSrc = fs.readFileSync(i18nPath, "utf8");
  const lines = i18nSrc.split(String.fromCharCode(10))
    .filter((l) => l.includes('"settings.plugins.saveInProgress":'));
  assert.equal(lines.length, 2, "中英各需一条 settings.plugins.saveInProgress");
  assert.equal(lines.every((l) => l.includes("{name}")), true);
});

let failed = 0;
for (const t of tests) {
  try {
    await t.fn();
    console.log("ok - " + t.name);
  } catch (err) {
    failed++;
    console.error("not ok - " + t.name);
    console.error((err && err.stack) || err);
  }
}
if (failed) {
  console.error(failed + " test(s) failed");
  process.exit(1);
}
console.log(tests.length + " tests passed");
