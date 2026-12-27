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
  pluginClose: slice("function closePluginConfig() {", "// configPersistedValues 只取会落盘的字段"),
  pluginDirty: slice("function configPersistedValues() {", "// 用户主动关闭"),
  pluginRequestClose: slice("async function requestClosePluginConfig() {", "// buildConfigField 按字段声明生成一行表单项，并登记其输入元素"),
  pluginSave: slice("function readConfigValues() {", '$("#btn-config-save").addEventListener'),
  sendNow: slice("async function sendMessageNow(targetSession, retry = null) {", "// ---------- 命令菜单"),
  renderHistory: slice("function renderHistory(messages) {", "// ---------- 发送消息 + SSE 流"),
  addError: slice("function addError(text, onRetry) {", "// ---------- 失败草稿（按会话保存） ----------"),
  sessionNotice: slice("// ---------- 会话级临时提示（按会话保存） ----------", "// addConfirmBlock 渲染一次操作确认请求。"),
  promptBlock: slice("function addPromptBlock(payload, before = null) {", "function formatArgs(args) {"),
  handleTurn: slice("function handleTurn(n) {", "// notifyTurn 弹一条桌面通知"),
  runCompact: slice("async function runCompact() {", "// ---------- 设置页"),
  failedDraft: slice("function renderFailedDraft() {", "// 释放草稿附件 URL 前，先把界面上仍引用它的本地文件卡片"),
  releaseFailedDraftFn: slice("function releaseFailedDraft(sessionId) {", "// 等待当前排队的附件读取全部落地"),
  formatArgs: slice("function formatArgs(args) {", "function addError(text, onRetry) {"),
  addImages: slice("function addImages(container, images, before = null) {", "// openImageViewer 打开一张原图"),
  bubbleParts: slice("function ensureBubbleMedia(bubble) {", "function addImages(container, images, before = null) {"),
  noticeDedupe: slice("// ---------- 会话注记去重 ----------", "function renderHistory(messages) {"),
  scroll: slice("// 距底部多少像素内算「贴着底」：用户上翻阅读时不再把人拽回底部。", "function addBubble(role, text, images = [], files = [], audios = []) {"),
  confirmBlock: slice("// addConfirmBlock 渲染一次操作确认请求。", "// ---------- 会话注记去重 ----------"),
  emptyHint: slice("function fillEmptyHint(hint) {", "function clearMessages() {"),
  tabTitle: slice("// updateTabTitle 把未读会话数写进标签页标题", "function renderSessions() {"),
  unread: slice("// computeUnread 用同一份已读记录一次性算出未读情况", "// readMarkOf 取这次拉回来的快照应该把已读推到哪。"),
  attachQueue: slice("function readFileDataURL(file) {", "attachBtn.addEventListener(\"click\""),
  attachSettle: slice("async function settleAttachmentReads() {", "// 把失败草稿放回输入框与待发送列表。"),
};

// makeVmTimers 为每个测试上下文提供确定性定时器：不依赖真实时钟，超时由测试
// 调用 vmTimers.fire() 手工触发，避免 CI 慢机抖动；句柄带 no-op unref，防止
// 顶层 await 被 Node 判定为无活跃句柄而提前退出。clearTimeout 按 id 清理登记。
function makeVmTimers() {
  const pending = new Map();
  let seq = 0;
  return {
    pending,
    setTimeout(fn, ms) {
      const id = ++seq;
      pending.set(id, { fn, ms });
      return { id, unref() {} };
    },
    clearTimeout(t) {
      if (!t) return;
      const id = typeof t === "object" ? t.id : t;
      pending.delete(id);
    },
    fire(id) {
      let key = id;
      if (key === undefined) {
        const first = pending.keys().next();
        if (first.done) return false;
        key = first.value;
      }
      const entry = pending.get(key);
      if (!entry) return false;
      pending.delete(key);
      entry.fn();
      return true;
    },
  };
}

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

// makeRichElement 是组合回归用的最小 DOM 节点：支持 class/textContent 的清理语义、
// 子节点顺序、nextSibling、insertBefore/remove 与事件触发（点击重试按钮用）。
function makeRichElement(tag) {
  const el = {
    tagName: String(tag || "div").toUpperCase(),
    nodeType: 1,
    children: [],
    parentNode: null,
    parentElement: null,
    dataset: {},
    style: {},
    listeners: new Map(),
    _textContent: "",
    disabled: false,
    open: false,
    title: "",
    type: "",
    id: "",
    value: "",
    src: "",
    scrollTop: 0,
    scrollHeight: 0,
    clientHeight: 0,
    _rawText: "",
  };
  let classes = new Set();
  Object.defineProperty(el, "className", {
    get() {
      return [...classes].join(" ");
    },
    set(v) {
      classes = new Set(String(v || "").split(/\s+/).filter(Boolean));
    },
    enumerable: true,
  });
  Object.defineProperty(el, "textContent", {
    get() {
      return el._textContent;
    },
    set(v) {
      el._textContent = v === undefined || v === null ? "" : String(v);
      for (const c of el.children) {
        c.parentNode = null;
        c.parentElement = null;
      }
      el.children = [];
    },
    enumerable: true,
  });
  Object.defineProperty(el, "nextSibling", {
    get() {
      if (!el.parentNode) return null;
      const i = el.parentNode.children.indexOf(el);
      return i >= 0 && i + 1 < el.parentNode.children.length ? el.parentNode.children[i + 1] : null;
    },
  });
  Object.defineProperty(el, "firstChild", {
    get() {
      return el.children[0] || null;
    },
  });
  el.classList = {
    add(...cs) {
      for (const c of cs) if (c) classes.add(c);
    },
    remove(...cs) {
      for (const c of cs) classes.delete(c);
    },
    toggle(c, on) {
      const want = on === undefined ? !classes.has(c) : !!on;
      if (want) classes.add(c);
      else classes.delete(c);
      return want;
    },
    contains(c) {
      return classes.has(c);
    },
  };
  el.appendChild = (child) => {
    if (!child) return child;
    if (child.tagName === "#FRAGMENT") {
      for (const c of [...child.children]) el.appendChild(c);
      child.children = [];
      return child;
    }
    if (el.children.includes(child)) return child;
    if (child.parentNode) child.parentNode.removeChild(child);
    el.children.push(child);
    child.parentNode = el;
    child.parentElement = el;
    return child;
  };
  el.append = (...cs) => {
    for (const c of cs) {
      if (typeof c === "string") {
        // 与真实 DOM 一致：append 字符串时创建文本节点
        const t = makeRichElement("#TEXT");
        t._textContent = c;
        el.appendChild(t);
      } else {
        el.appendChild(c);
      }
    }
  };
  el.insertBefore = (child, ref) => {
    if (!child) return child;
    if (child.tagName === "#FRAGMENT") {
      for (const c of [...child.children]) el.insertBefore(c, ref);
      child.children = [];
      return child;
    }
    if (child.parentNode) child.parentNode.removeChild(child);
    const idx = ref ? el.children.indexOf(ref) : -1;
    if (idx >= 0) el.children.splice(idx, 0, child);
    else el.children.push(child);
    child.parentNode = el;
    child.parentElement = el;
    return child;
  };
  el.removeChild = (child) => {
    const idx = el.children.indexOf(child);
    if (idx >= 0) el.children.splice(idx, 1);
    if (child) {
      child.parentNode = null;
      child.parentElement = null;
    }
    return child;
  };
  el.remove = () => {
    if (el.parentNode) el.parentNode.removeChild(el);
  };
  el.matches = (sel) => {
    const parts = String(sel || "").split(",").map((s) => s.trim()).filter(Boolean);
    return parts.some((part) => {
      const need = part.split(".").filter(Boolean);
      return need.length > 0 && need.every((c) => classes.has(c));
    });
  };
  el.querySelectorAll = (sel) => {
    const found = [];
    const walk = (node) => {
      for (const c of node.children) {
        if (c.matches && c.matches(sel)) found.push(c);
        walk(c);
      }
    };
    walk(el);
    return found;
  };
  el.querySelector = (sel) => el.querySelectorAll(sel)[0] || null;
  el.addEventListener = (type, fn) => {
    if (!el.listeners.has(type)) el.listeners.set(type, []);
    el.listeners.get(type).push(fn);
  };
  el.dispatch = (type, ev) => {
    for (const fn of el.listeners.get(type) || []) {
      fn(ev || { type, target: el, preventDefault() {}, stopPropagation() {} });
    }
  };
  el.click = () => el.dispatch("click", { type: "click", target: el, preventDefault() {}, stopPropagation() {} });
  el.setAttribute = () => {};
  el.focus = () => {};
  return el;
}

function domText(node) {
  if (!node) return "";
  let out = node._textContent || "";
  for (const c of node.children || []) {
    const t = domText(c);
    if (t) out += (out ? " " : "") + t;
  }
  return out;
}

// seedSyncBubbles 在纯同步测试上下文里模拟「已经上屏的气泡」：按 renderHistory 的
// 结构创建 .msg.user/.msg.assistant 节点，用户气泡带历史来源标记，用于 refreshFp
// 的气泡一致性比对测试。
function seedSyncBubbles(messagesEl, specs) {
  messagesEl.textContent = "";
  for (const spec of specs) {
    const wrap = makeRichElement("div");
    wrap.className = "msg " + spec.role;
    const bubble = makeRichElement("div");
    bubble.className = "bubble" + (spec.role === "assistant" ? " md" : "");
    if (spec.role === "assistant") {
      bubble._rawText = spec.text || "";
      if (spec.text) bubble.textContent = spec.text;
    } else {
      wrap.dataset.fromHistory = "1";
      if (spec.text) {
        const line = makeRichElement("div");
        line.textContent = spec.text;
        bubble.appendChild(line);
      }
    }
    for (let i = 0; i < (spec.images || 0); i++) {
      const img = makeRichElement("img");
      img.className = "chat-image";
      bubble.appendChild(img);
    }
    for (const name of spec.files || []) {
      const card = makeRichElement("div");
      card.className = "chat-file";
      const label = makeRichElement("span");
      label.className = "chat-file-name";
      label.textContent = name;
      card.appendChild(label);
      bubble.appendChild(card);
    }
    wrap.appendChild(bubble);
    messagesEl.appendChild(wrap);
  }
}

// assertPromptAfterUser 断言提示词块紧跟指定用户消息之后（多个块按给定顺序连续排列），
// 且排在对应助手回复之前。
function assertPromptAfterUser(dom, userText, promptNodes, assistantText) {
  const kids = dom.children;
  const userIdx = kids.findIndex(
    (n) => n.classList && n.classList.contains("user") && domText(n).includes(userText),
  );
  assert.equal(userIdx >= 0, true, "页面应渲染目标用户消息: " + userText);
  let expect = userIdx;
  for (const p of promptNodes) {
    const idx = kids.indexOf(p);
    assert.equal(idx, expect + 1, "提示词块必须紧跟目标用户消息，且多块保持原顺序");
    expect = idx;
  }
  if (assistantText) {
    const aIdx = kids.findIndex(
      (n) => n.classList && n.classList.contains("assistant")
        && domText(n).includes(assistantText),
    );
    assert.equal(aIdx > expect, true, "提示词块必须排在对应的助手回复之前");
  }
  return { userIdx, endIdx: expect };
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
async function until(cond, tries = 50) {
  for (let i = 0; i < tries; i++) {
    if (cond()) return;
    await tick();
  }
  throw new Error("condition not met before timeout");
}

function okJson(data) {
  return { ok: true, status: 200, json: async () => data };
}

// formatArgsLikeApp 与 app.js 的 formatArgs 保持一致，供组合上下文里的 setToolDetail
// 桩使用（桩定义在测试侧宿主作用域，拿不到 VM 里的同名函数）。
function formatArgsLikeApp(args) {
  if (args == null) return "{}";
  try {
    return JSON.stringify(typeof args === "string" ? JSON.parse(args) : args);
  } catch {
    return String(args);
  }
}

function makeCtx(names) {
  const calls = [];
  const timers = makeVmTimers();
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
    fpEpoch: 0,
    forceSyncActive: 0,
    syncReqSeq: 0,
    syncDirty: false,
    redrawPending: false,
    activeSyncReqs: new Map(),
    syncQueued: false,
    syncTimeoutMs: 25000,
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
    vmTimers: timers,
    abortControllers: [],
    promptTurnId: 0,
    followStick: true,
    inputEl: {
      value: "",
      focus() {
        state.focusCount++;
      },
    },
    messagesEl: makeRichElement("div"),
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
  state.AbortController = class {
    constructor() {
      this.signal = { aborted: false };
      this.abortCount = 0;
      state.abortControllers.push(this);
    }
    abort() {
      this.abortCount++;
      this.signal.aborted = true;
    }
  };

  const ctx = vm.createContext(state);
  for (const name of names) {
    vm.runInContext(CHUNKS[name], ctx, { filename: "app.js:" + name });
  }
  if (names.includes("session")) {
    // 会话新建/清空会重置注记去重作用域，补齐对应的真实函数与状态。
    vm.runInContext(CHUNKS.noticeDedupe, ctx, { filename: "app.js:noticeDedupe" });
  }
  vm.runInContext(CHUNKS.formatArgs, ctx, { filename: "app.js:formatArgs" });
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
  return makeCtx(["pluginLoad", "pluginRender", "pluginOpen", "pluginClose", "pluginDirty", "pluginRequestClose", "pluginSave"]);
}

function pluginObj(name) {
  return {
    name,
    config_fields: [{ key: "text", type: "text", label: "文本", default: "" }],
    config: { text: "" },
    actions: [],
  };
}

// makeComboCtx 用真实 sendMessageNow / renderHistory / addPromptBlock / addError /
// handleTurn 与同步函数跑组合路径，只把外围渲染与网络换成可控桩。
// realDraft=true 时额外加载真实的 renderFailedDraft/saveFailedDraft/clearFailedDraft/
// releaseFailedDraft，用于验证失败草稿与空态提示的 DOM 顺序和恢复。
async function makeComboCtx(realDraft = false) {
  const calls = [];
  const timers = makeVmTimers();
  const doc = {
    hidden: false,
    hasFocus: () => true,
    addEventListener() {},
    removeEventListener() {},
    querySelector() {
      return null;
    },
    querySelectorAll() {
      return [];
    },
    createElement(tag) {
      return makeRichElement(tag);
    },
    createTextNode(text) {
      const el = makeRichElement("#text");
      el._textContent = String(text);
      return el;
    },
    createDocumentFragment() {
      return makeRichElement("#fragment");
    },
  };
  const state = {
    currentSession: null,
    currentDomain: "",
    sessionEpoch: 0,
    busy: false,
    sending: false,
    flowEpoch: 0,
    promptTurnId: 0,
    fpEpoch: 0,
    forceSyncActive: 0,
    syncReqSeq: 0,
    syncDirty: false,
    redrawPending: false,
    activeSyncReqs: new Map(),
    syncQueued: false,
    syncTimeoutMs: 25000,
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
    vmTimers: timers,
    abortControllers: [],
    pendingSelectId: null,
    sessionSelectSeq: 0,
    deletedSessions: new Set(),
    renderedFp: "",
    followStick: true,
    activeSendSession: "",
    chatAbort: null,
    filters: { prompt: false },
    pendingImages: [],
    pendingFiles: [],
    document: doc,
    messagesEl: makeRichElement("div"),
    inputEl: makeRichElement("input"),
    scrollLatestBtn: makeRichElement("button"),
    sendBtn: makeRichElement("button"),
    clearCount: 0,
    loadSessionsCount: 0,
    markReadCalls: [],
    toastCalls: [],
    runSendCalls: [],
    notifyCalls: [],
    savedDrafts: [],
    releasedDrafts: [],
    releasedFileURLs: [],
    sseQueue: [],
    failedDrafts: new Map(),
  };
  state.inputEl.focus = () => {};
  state.t = (k, p) => (p ? k + ":" + JSON.stringify(p) : k);
  state.errText = (e) => (e && e.message) || String(e);
  state.parseTS = (s) => {
    if (!s) return 0;
    const ms = Date.parse(String(s).replace(/(\.\d{3})\d+/, "$1"));
    return ms > 0 ? ms : 0;
  };
  state.withLang = (u) => u;
  state.showToast = (msg, kind) => {
    state.toastCalls.push({ msg, kind });
  };
  state.chatVisible = () => true;
  state.hideScrollLatest = () => {};
  state.followBottom = () => {};
  state.scrollBottom = () => {
    state.followStick = true;
  };
  state.markRead = (id, mark) => {
    state.markReadCalls.push({ id, mark });
  };
  state.readMarkOf = (data) => (data && data.updated_at) || "mark";
  state.loadPinnedState = () => {};
  state.loadSessions = () => {
    state.loadSessionsCount++;
  };
  state.notifyTurn = (n) => {
    state.notifyCalls.push(n);
  };
  state.clearMessages = () => {
    state.clearCount++;
    state.messagesEl.textContent = "";
    state.followStick = true;
    const hint = doc.createElement("div");
    hint.className = "empty-hint";
    hint.id = "empty-hint";
    hint.textContent = "empty";
    state.messagesEl.appendChild(hint);
  };
  state.hideHint = () => {
    const hint = state.messagesEl.querySelector(".empty-hint");
    if (hint) hint.remove();
  };
  if (!realDraft) state.renderFailedDraft = () => {};
  state.imageSrc = (name) => "/img/" + encodeURIComponent(name);
  state.fileAudioSrc = (key) => "/file/" + encodeURIComponent(key) + "?inline=1";
  state.addSummaryBlock = (text, files, images, audios) => {
    const el = doc.createElement("details");
    el.className = "thinking-block";
    const summary = doc.createElement("summary");
    summary.textContent = state.t("block.summary");
    el.appendChild(summary);
    const div = doc.createElement("div");
    div.className = "thinking-content";
    div.textContent = text || "";
    for (const src of images || []) {
      const img = doc.createElement("img");
      img.className = "chat-image";
      img.src = src;
      div.appendChild(img);
    }
    for (const src of audios || []) {
      const audio = doc.createElement("audio");
      audio.className = "chat-audio";
      audio.src = src;
      audio.controls = true;
      audio.preload = "none";
      div.appendChild(audio);
    }
    for (const f of files || []) {
      const card = doc.createElement("div");
      card.className = "chat-file";
      const name = doc.createElement("span");
      name.className = "chat-file-name";
      name.textContent = f.name || state.t("chat.fileFallback");
      card.appendChild(name);
      div.appendChild(card);
    }
    el.appendChild(div);
    state.messagesEl.appendChild(el);
    return el;
  };
  state.addSysBlock = (text, kind, ts) => {
    const el = doc.createElement("div");
    el.className = "sys-block";
    if (kind) el.dataset.kind = kind;
    if (ts) el.dataset.ts = String(ts);
    el.textContent = text;
    state.messagesEl.appendChild(el);
    return el;
  };
  state.addThinkingBlock = (text, open, before) => {
    const el = doc.createElement("details");
    el.className = "thinking-block";
    el.dataset.kind = "thinking";
    if (open) el.open = true;
    const summary = doc.createElement("summary");
    summary.textContent = state.t("block.thinking");
    el.appendChild(summary);
    const div = doc.createElement("div");
    div.className = "thinking-content";
    div.textContent = text || "";
    el.appendChild(div);
    if (before && before.parentNode === state.messagesEl) state.messagesEl.insertBefore(el, before);
    else state.messagesEl.appendChild(el);
    return el;
  };
  state.setToolDetail = (detailEl, args, result) => {
    detailEl.textContent = "";
    const argsLabel = doc.createElement("span");
    argsLabel.className = "label";
    argsLabel.textContent = state.t("block.toolArgs");
    detailEl.appendChild(argsLabel);
    detailEl.appendChild(doc.createTextNode(formatArgsLikeApp(args) + "\n"));
    if (result !== undefined && result !== null) {
      const resLabel = doc.createElement("span");
      resLabel.className = "label";
      resLabel.textContent = state.t("block.toolResult");
      detailEl.appendChild(resLabel);
      detailEl.appendChild(doc.createTextNode(result));
    } else {
      const running = doc.createElement("span");
      running.className = "label";
      running.textContent = state.t("block.toolRunning");
      detailEl.appendChild(running);
    }
  };
  state.addToolBlock = (name, args, result, before) => {
    const el = doc.createElement("details");
    el.className = "tool-block";
    el.dataset.kind = "tool";
    const summary = doc.createElement("summary");
    summary.append(state.t("block.tool") + " ");
    const toolName = doc.createElement("span");
    toolName.className = "tool-name";
    toolName.textContent = name || "";
    summary.appendChild(toolName);
    el.appendChild(summary);
    const detail = doc.createElement("div");
    detail.className = "tool-detail";
    state.setToolDetail(detail, args, result);
    el.appendChild(detail);
    if (before && before.parentNode === state.messagesEl) state.messagesEl.insertBefore(el, before);
    else state.messagesEl.appendChild(el);
    return el;
  };
  state.addConfirmBlock = (ev, before) => {
    const box = doc.createElement("div");
    box.className = "confirm-block";
    box.textContent = (ev && ev.title) || "";
    const settle = () => {};
    if (before && before.parentNode === state.messagesEl) state.messagesEl.insertBefore(box, before);
    else state.messagesEl.appendChild(box);
    return { el: box, settle };
  };
  state.addBubble = (role, text, images, files, audios) => {
    state.hideHint();
    const wrap = doc.createElement("div");
    wrap.className = "msg " + role;
    const bubble = doc.createElement("div");
    bubble.className = role === "assistant" ? "bubble md" : "bubble";
    if (role === "assistant") {
      bubble._rawText = text || "";
      // 与生产的 addBubble 一致：媒体容器在前、Markdown 正文容器在后。
      if ((images && images.length) || (audios && audios.length)) {
        const media = doc.createElement("div");
        media.className = "bubble-media";
        for (const src of images || []) {
          const img = doc.createElement("img");
          img.className = "chat-image";
          img.src = src;
          media.appendChild(img);
        }
        for (const src of audios || []) {
          const audio = doc.createElement("audio");
          audio.className = "chat-audio";
          audio.src = src;
          media.appendChild(audio);
        }
        bubble.appendChild(media);
      }
      const body = doc.createElement("div");
      body.className = "bubble-body md-body";
      state.renderMarkdown(body, text || "");
      bubble.appendChild(body);
    } else {
      for (const src of images || []) {
        const img = doc.createElement("img");
        img.className = "chat-image";
        img.src = src;
        bubble.appendChild(img);
      }
      for (const f of files || []) {
        const card = doc.createElement("div");
        card.className = "chat-file";
        const name = doc.createElement("span");
        name.className = "chat-file-name";
        name.textContent = f.name || "";
        card.appendChild(name);
        if (f.url) card.dataset.url = f.url;
        if (f.stored) card.dataset.stored = f.stored;
        bubble.appendChild(card);
      }
      if (text) {
        const line = doc.createElement("div");
        line.textContent = text;
        bubble.appendChild(line);
      }
    }
    wrap.appendChild(bubble);
    if (role === "assistant") {
      const actions = doc.createElement("div");
      actions.className = "msg-actions";
      wrap.appendChild(actions);
    }
    state.messagesEl.appendChild(wrap);
    return bubble;
  };
  state.renderMarkdown = (bubble, raw) => {
    bubble._rawText = raw;
    bubble.textContent = raw;
  };
  if (!realDraft) {
    state.releaseFailedDraft = (id) => {
      state.releasedDrafts.push(id);
    };
  }
  state.releaseFileURL = (url) => {
    state.releasedFileURLs.push(url);
  };
  if (!realDraft) {
    state.saveFailedDraft = (id, draft) => {
      state.savedDrafts.push({ id, draft });
    };
  }
  state.autoGrow = () => {};
  state.renderPendingImages = () => {};
  state.renderPendingFiles = () => {};
  state.handleCommand = async () => {};
  state.newSession = async () => "";
  state.selectSession = async () => {};
  state.runSend = (target, retry, waitPending) => {
    state.runSendCalls.push({ target, retry, waitPending });
  };
  state.AbortController = class {
    constructor() {
      this.signal = { aborted: false };
      this.abortCount = 0;
      state.abortControllers.push(this);
    }
    abort() {
      this.abortCount++;
      this.signal.aborted = true;
    }
  };
  state.sseEvents = async function* () {
    const events = state.sseQueue.shift() || [];
    for (const ev of events) yield ev;
  };
  state.fetchCalls = calls;
  state.fetch = (url, opts) => {
    const d = defer();
    calls.push({ url, opts: opts || {}, deferred: d });
    return d.promise;
  };
  const ctx = vm.createContext(state);
  const names = ["sync", "sending", "noticeDedupe", "bubbleParts", "scroll", "confirmBlock", "sendNow", "renderHistory", "addError", "sessionNotice", "promptBlock", "handleTurn", "runCompact", "formatArgs", "addImages"];
  if (realDraft) names.push("failedDraft", "releaseFailedDraftFn");
  for (const name of names) {
    vm.runInContext(CHUNKS[name], ctx, { filename: "app.js:" + name });
  }
  return {
    state,
    calls,
    run: (code) => vm.runInContext(code, ctx),
  };
}

// installStreamMediaProbe 捕获流式媒体气泡的初始图片节点与包装节点，并记录任何
// 含图片节点的 removeChild 与对媒体包装节点本身的 insertBefore：用于验证后续块
// 是通过插入到媒体气泡之前来排序，而不是搬动媒体气泡（图片节点不脱离/重挂）。
function installStreamMediaProbe(state) {
  const probe = { img: null, wrap: null, removed: [], movedWrap: 0 };
  const baseAddBubble = state.addBubble;
  state.addBubble = (role, text, images, files, audios) => {
    const bubble = baseAddBubble(role, text, images, files, audios);
    if (role === "assistant" && images && images.length && !probe.img) {
      probe.img = state.messagesEl.querySelectorAll(".chat-image")[0] || null;
      probe.wrap = bubble.parentElement || null;
    }
    return bubble;
  };
  const baseRemoveChild = state.messagesEl.removeChild;
  state.messagesEl.removeChild = (child) => {
    if (child && typeof child.querySelectorAll === "function"
        && child.querySelectorAll(".chat-image").length > 0) {
      probe.removed.push(child);
    }
    return baseRemoveChild(child);
  };
  const baseInsertBefore = state.messagesEl.insertBefore;
  state.messagesEl.insertBefore = (child, ref) => {
    if (probe.wrap && child === probe.wrap) probe.movedWrap++;
    return baseInsertBefore(child, ref);
  };
  return probe;
}

// installSimpleMessagesLayout 为组合测试模拟一套简单纵向布局：
// messagesEl 是固定高度视口，子节点按内容估算高度依次排布；scrollTop 写入按
// 浏览器语义夹在 [0, scrollHeight - clientHeight]。节点通过 getBoundingClientRect /
// offsetTop / offsetHeight 暴露相对滚动容器的位置，用于验证确认卡片可见性。
// 高度约定：每张 chat-image 为 imageHeight（默认 260，两张即 520）、确认卡片
// 固定 confirmHeight（默认 150）、其余有文字的叶子节点按 textHeight 计。
function installSimpleMessagesLayout(state, opts = {}) {
  const cfg = {
    viewport: 600,
    imageHeight: 260,
    confirmHeight: 150,
    confirmActionsHeight: 48,
    textHeight: 40,
    composerHeight: 0,
    ...opts,
  };
  // 真实样式里 .messages 底部留出 composer 高度 + 16px；模拟布局默认按同样规则
  // 留出底部空白，否则卡片在最大滚动位置也无法完全滚到输入框上方。
  if (opts.bottomPadding === undefined) {
    cfg.bottomPadding = cfg.composerHeight ? cfg.composerHeight + 16 : 0;
  }
  const messagesEl = state.messagesEl;
  const doc = state.document;
  function heightOf(node) {
    if (!node) return 0;
    if (node.classList) {
      if (node.classList.contains("chat-image")) return cfg.imageHeight;
      if (node.classList.contains("confirm-block")) return cfg.confirmHeight;
      if (node.classList.contains("confirm-actions")) return cfg.confirmActionsHeight;
    }
    let sum = 0;
    for (const c of node.children || []) sum += heightOf(c);
    if (sum > 0) return sum;
    if (node._rawText || node._textContent || node.textContent) return cfg.textHeight;
    return 0;
  }
  function offsetInMessages(node) {
    if (!node || node === messagesEl) return 0;
    // 超高确认卡片以固定高度模拟，操作区贴在卡片底部
    if (node.classList && node.classList.contains("confirm-actions")) {
      let p = node.parentNode;
      while (p && p !== messagesEl) {
        if (p.classList && p.classList.contains("confirm-block")) {
          return offsetInMessages(p)
            + Math.max(0, cfg.confirmHeight - Math.max(0, cfg.confirmActionsHeight));
        }
        p = p.parentNode;
      }
    }
    const parent = node.parentNode;
    if (!parent) return 0;
    let top = offsetInMessages(parent);
    for (const c of parent.children) {
      if (c === node) break;
      top += heightOf(c);
    }
    return top;
  }
  function rectOf(node) {
    const h = node === messagesEl ? messagesEl.clientHeight : heightOf(node);
    const top = node === messagesEl ? 0 : offsetInMessages(node) - messagesEl.scrollTop;
    return { top, left: 0, right: 320, bottom: top + h, height: h, width: 320, x: 0, y: top };
  }
  let scrollTop = 0;
  Object.defineProperty(messagesEl, "clientHeight", {
    get: () => cfg.viewport,
    configurable: true,
  });
  Object.defineProperty(messagesEl, "scrollHeight", {
    get: () => {
      let total = cfg.bottomPadding || 0;
      for (const c of messagesEl.children) total += heightOf(c);
      return Math.max(cfg.viewport, total);
    },
    configurable: true,
  });
  Object.defineProperty(messagesEl, "scrollTop", {
    get: () => scrollTop,
    set: (v) => {
      const max = Math.max(0, messagesEl.scrollHeight - cfg.viewport);
      const n = Number(v) || 0;
      scrollTop = Math.max(0, Math.min(max, n));
    },
    configurable: true,
  });
  messagesEl.getBoundingClientRect = () => rectOf(messagesEl);
  Object.defineProperty(messagesEl, "offsetHeight", { get: () => cfg.viewport, configurable: true });
  Object.defineProperty(messagesEl, "offsetTop", { get: () => 0, configurable: true });
  if (cfg.composerHeight) {
    const composer = doc.createElement("div");
    composer.className = "composer-box";
    const top = cfg.viewport - cfg.composerHeight;
    composer.getBoundingClientRect = () => ({
      top, left: 0, right: 320, bottom: cfg.viewport,
      height: cfg.composerHeight, width: 320, x: 0, y: top,
    });
    Object.defineProperty(composer, "offsetHeight", { get: () => cfg.composerHeight, configurable: true });
    Object.defineProperty(composer, "offsetTop", { get: () => top, configurable: true });
    state.composerBox = composer;
  }
  const baseCreate = doc.createElement;
  doc.createElement = (tag) => {
    const el = baseCreate(tag);
    Object.defineProperty(el, "offsetHeight", { get: () => heightOf(el), configurable: true });
    Object.defineProperty(el, "offsetTop", { get: () => offsetInMessages(el), configurable: true });
    el.getBoundingClientRect = () => rectOf(el);
    return el;
  };
  return {
    cfg,
    scrollTop: () => scrollTop,
  };
}

// assertConfirmCardVisible 断言确认卡片（含底部操作按钮区）完整落在消息区有效
// 可见区内：有悬浮输入框时有效下界取消息区底边与输入框顶边的较小值。
function assertConfirmCardVisible(state, label) {
  const card = state.messagesEl.querySelector(".confirm-block");
  assert.ok(card, label + "：确认卡片存在");
  assert.ok(card.querySelector(".confirm-actions"), label + "：操作按钮区存在");
  const viewRect = state.messagesEl.getBoundingClientRect();
  let visibleHeight = state.messagesEl.clientHeight;
  const composer = state.composerBox;
  if (composer && typeof composer.getBoundingClientRect === "function") {
    const composerRect = composer.getBoundingClientRect();
    const effective = Math.min(viewRect.bottom, composerRect.top) - viewRect.top;
    if (effective > 0) visibleHeight = Math.min(visibleHeight, effective);
  }
  const top = card.offsetTop;
  const bottom = top + card.offsetHeight;
  const scrollTop = state.messagesEl.scrollTop;
  const viewBottom = scrollTop + visibleHeight;
  assert.equal(top >= scrollTop, true, label + "：卡片顶部可见 (" + top + " >= " + scrollTop + ")");
  assert.equal(bottom <= viewBottom, true, label + "：卡片底部可见 (" + bottom + " <= " + viewBottom + ")");
  return { card, top, bottom, visibleHeight };
}

// assertConfirmActionsVisible 断言确认卡片底部 .confirm-actions 操作区（按钮所在）
// 完整落在有效可见区内；超高卡片应保证整个操作区而不是仅卡片底边可见。
function assertConfirmActionsVisible(state, label) {
  const card = state.messagesEl.querySelector(".confirm-block");
  assert.ok(card, label + "：确认卡片存在");
  const actions = card.querySelector(".confirm-actions");
  assert.ok(actions, label + "：操作按钮区存在");
  const viewRect = state.messagesEl.getBoundingClientRect();
  let visibleHeight = state.messagesEl.clientHeight;
  const composer = state.composerBox;
  if (composer && typeof composer.getBoundingClientRect === "function") {
    const composerRect = composer.getBoundingClientRect();
    const effective = Math.min(viewRect.bottom, composerRect.top) - viewRect.top;
    if (effective > 0) visibleHeight = Math.min(visibleHeight, effective);
  }
  const top = actions.offsetTop;
  const bottom = top + actions.offsetHeight;
  const scrollTop = state.messagesEl.scrollTop;
  const viewBottom = scrollTop + visibleHeight;
  assert.equal(actions.offsetHeight > 0, true, label + "：操作区有高度");
  assert.equal(top >= scrollTop, true, label + "：操作区顶部可见 (" + top + " >= " + scrollTop + ")");
  assert.equal(bottom <= viewBottom, true, label + "：操作区底部可见 (" + bottom + " <= " + viewBottom + ")");
  return { actions, top, bottom, visibleHeight };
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

test("P2 refreshFp 被丢弃留下的 dirty 由下一次普通轮询强制重画", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const msgs = [
    { ts: "t1" },
    { ts: "t2" },
    { ts: "t3" },
    { ts: "t4" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "4|t4";

  const stale = run("refreshFp()");
  assert.equal(calls.length, 1);
  run("setSending(true)");
  calls[0].deferred.resolve(okJson({ messages: msgs, updated_at: "r4" }));
  await stale;
  assert.equal(state.syncDirty, true, "被丢弃的 refreshFp 必须留下 dirty");
  assert.equal(state.renderCount, 0);

  run("setSending(false)");
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 2, "普通轮询必须消费 dirty 重新拉取");
  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "r4" }));
  await poll;
  assert.equal(state.syncDirty, false);
  assert.equal(state.renderCount, 1, "指纹相同也必须按 dirty 强制重画");
  assert.equal(state.rendered.length, 4);
});

test("P2 旧轮询在发送收尾后才返回，迟到的 dirty 由下一次普通轮询重画 4 条", async () => {
  const { state, calls, run } = await makeComboCtx();
  const allMsgs = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "回复", ts: "t2" },
    { role: "user", content: "后台消息", ts: "t3" },
    { role: "assistant", content: "后台回复", ts: "t4" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "3|t3";
  state.inputEl.value = "hi";
  state.sseQueue.push([{ type: "delta", content: "回复" }, { type: "done" }]);

  const oldPoll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/chat");
  assert.equal(calls[1].opts.method, "POST");
  calls[1].deferred.resolve(okJson({ messages: [] }));
  await sendP;
  await flush();
  assert.equal(calls.length, 3, "发送收尾应调用 refreshFp");
  assert.equal(calls[2].url, "/api/sessions/s1");
  // refreshFp 只能校准当前已上屏的两条（后台两条尚未显示，不能提前标成已读）。
  const shownMsgs = allMsgs.slice(0, 2);
  calls[2].deferred.resolve(okJson({ messages: shownMsgs, updated_at: "read-2" }));
  await flush();
  assert.equal(state.renderedFp, "2|t2", "refreshFp 只对齐已上屏的历史指纹");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-2");
  assert.equal(state.clearCount, 0, "流式内容尚未被历史替换");

  // 旧轮询这时才回来：flowEpoch 已变，响应丢弃并留下 dirty。
  calls[0].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await oldPoll;
  assert.equal(state.syncDirty, true, "迟到旧轮询必须留下 dirty");
  assert.equal(state.clearCount, 0, "旧轮询本身不得重画");

  // 下一次普通轮询即使指纹相同，也必须消费 dirty 强制重画 4 条。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  assert.equal(calls[3].url, "/api/sessions/s1");
  calls[3].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await poll;
  assert.equal(state.syncDirty, false);
  assert.equal(state.clearCount, 1);
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 4);
  const text = domText(state.messagesEl);
  assert.equal(text.includes("后台消息"), true);
  assert.equal(text.includes("后台回复"), true);
});

test("P2 handleTurn 在 busy 时登记 dirty，发送收尾补回后台消息", async () => {
  const { state, calls, run } = await makeComboCtx();
  const allMsgs = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "回复", ts: "t2" },
    { role: "assistant", content: "后台消息一", ts: "t3" },
    { role: "assistant", content: "后台消息二", ts: "t4" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.inputEl.value = "hi";
  state.sseQueue.push([{ type: "delta", content: "回复" }, { type: "done" }]);

  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  assert.equal(state.busy, true);
  run('handleTurn({ session_id: "s1", preview: "后台" })');
  assert.equal(state.syncDirty, true, "busy 时 handleTurn 必须登记待补同步");
  assert.equal(calls.length, 1, "busy 时 handleTurn 不得立刻发 GET");
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await sendP;
  assert.equal(state.syncDirty, false);
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 4);
  assert.equal(domText(state.messagesEl).includes("后台消息二"), true);
  assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-4");

  // 非 busy 的 handleTurn 仍直接拉取当前会话。
  run('handleTurn({ session_id: "s1", preview: "再来" })');
  assert.equal(calls.length, 3);
  assert.equal(calls[2].url, "/api/sessions/s1");
  calls[2].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await flush();
});

test("P2 可重试 SSE 错误在强制重画后仍保留错误与重试按钮，重试携带原 retry_of", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "hello", ts: "t1" },
    { role: "assistant", content: "旧回复", ts: "t2" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.inputEl.value = "hello";
  state.sseQueue.push([{ type: "error", retryable: true, error: "boom-retry", retry_of: "user-7" }]);

  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  assert.equal(calls.length, 1);

  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await sendP;

  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2);
  const errNodes = state.messagesEl.querySelectorAll(".msg-error");
  assert.equal(errNodes.length, 1, "强制重画后错误提示必须保留");
  assert.equal(domText(errNodes[0]).includes("boom-retry"), true);
  const retryBtns = state.messagesEl.querySelectorAll(".msg-retry");
  assert.equal(retryBtns.length, 1, "重试按钮必须仍在");
  assert.equal(errNodes[0], state.messagesEl.children[state.messagesEl.children.length - 1], "错误提示挂在历史之后");

  retryBtns[0].click();
  assert.equal(state.runSendCalls.length, 1, "点击重试应重新发起发送");
  const req = state.runSendCalls[0];
  assert.equal(req.target, "s1");
  assert.equal(req.retry.sessionId, "s1");
  assert.equal(req.retry.retryOf, "user-7", "必须携带原 retry_of");
  assert.equal(req.retry.text, "hello");
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 0, "重试按钮随错误提示一起移除");
});

test("P2 调试提示词块在强制重绘后保留不重复，同时显示后台消息", async () => {
  const { state, calls, run } = await makeComboCtx();
  const allMsgs = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "回复", ts: "t2" },
    { role: "user", content: "后台触发", origin: "heartbeat", ts: "t3" },
    { role: "assistant", content: "后台新消息", ts: "t4" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "1|t0";
  state.inputEl.value = "hi";
  state.filters.prompt = true;
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "hi" }] } },
    { type: "delta", content: "回复" },
    { type: "done" },
  ]);

  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].opts.body.includes('"debug_prompt":true'), true, "调试提示词开关进入请求体");
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");

  const beforeSync = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(beforeSync.length, 1, "SSE prompt 事件应创建提示词块");
  const promptNode = beforeSync[0];

  calls[1].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await sendP;

  const after = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(after.length, 1, "强制重绘后提示词块仍保留且不重复");
  assert.equal(after[0], promptNode, "保留的是同一块，不重新创建");
  assert.equal(domText(state.messagesEl).includes("后台新消息"), true, "后台新消息必须同时显示");
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1);
  const children = state.messagesEl.children;
  const userIdx = children.findIndex((n) => n.classList && n.classList.contains("msg") && n.classList.contains("user"));
  const promptIdx = children.indexOf(promptNode);
  const assistantIdx = children.findIndex((n) => n.classList.contains("msg") && n.classList.contains("assistant"));
  assert.equal(promptIdx, userIdx + 1, "提示词块应紧跟用户消息");
  assert.equal(assistantIdx > promptIdx, true, "提示词块应排在回复之前");

  // 再次强制重绘也不能重复挂出同一个提示词块。
  const again = run("syncCurrentSession(true)");
  await until(() => calls.length >= 3);
  calls[2].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await again;
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1);
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block")[0], promptNode);
});

test("P2 迟到旧轮询触发的强制重绘后仍保留可重试错误与重试按钮", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "hello", ts: "t1" },
    { role: "assistant", content: "旧回复", ts: "t2" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.inputEl.value = "hello";
  state.sseQueue.push([{ type: "error", retryable: true, error: "boom-late", retry_of: "user-9" }]);

  // 发送开始前已有一个普通轮询在途。
  const oldPoll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/chat");
  calls[1].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 3);
  assert.equal(calls[2].url, "/api/sessions/s1", "收尾时 syncDirty 为 false，走 refreshFp");
  // refreshFp 只校准已上屏的用户消息（旧回复尚未显示，不能只对齐到它上面）。
  calls[2].deferred.resolve(okJson({
    messages: [{ role: "user", content: "hello", ts: "t1" }],
    updated_at: "read-1",
  }));
  await flush();
  await sendP;
  assert.equal(state.syncDirty, false);
  assert.equal(state.messagesEl.querySelectorAll(".msg-error").length, 1);
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1);

  // 收尾之后旧轮询才返回：留下 dirty。
  calls[0].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await oldPoll;
  assert.equal(state.syncDirty, true);
  assert.equal(state.messagesEl.querySelectorAll(".msg-error").length, 1);

  // 下一次普通轮询消费 dirty 强制重绘：错误与重试按钮必须重新挂出。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  calls[3].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await poll;
  assert.equal(state.syncDirty, false);
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2);
  const errs = state.messagesEl.querySelectorAll(".msg-error");
  assert.equal(errs.length, 1, "强制重绘后错误提示仍在");
  assert.equal(domText(errs[0]).includes("boom-late"), true);
  const retry = state.messagesEl.querySelectorAll(".msg-retry");
  assert.equal(retry.length, 1, "强制重绘后重试按钮仍在");
  assert.equal(errs[0], state.messagesEl.children[state.messagesEl.children.length - 1]);

  retry[0].click();
  assert.equal(state.runSendCalls.length, 1);
  assert.equal(state.runSendCalls[0].target, "s1");
  assert.equal(state.runSendCalls[0].retry.retryOf, "user-9", "重试仍携带原 retry_of");
  assert.equal(state.messagesEl.querySelectorAll(".msg-error").length, 0, "点击重试后提示清除");
});

test("P2 无正文 done 的提示在迟到旧轮询触发的强制重绘后仍在", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "hello", ts: "t1" },
    { role: "assistant", content: "旧回复", ts: "t2" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.inputEl.value = "hello";
  state.sseQueue.push([{ type: "done" }]);

  const oldPoll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const sendP = run('sendMessageNow("s1")');
  calls[1].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 3);
  // 无正文成功轮次只产生了已上屏的用户消息；未显示的旧回复不能靠 refreshFp 校准。
  calls[2].deferred.resolve(okJson({
    messages: [{ role: "user", content: "hello", ts: "t1" }],
    updated_at: "read-1",
  }));
  await flush();
  await sendP;
  let notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1);
  assert.equal(domText(notes[0]).includes("chat.noText"), true);

  calls[0].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await oldPoll;
  assert.equal(state.syncDirty, true);
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  calls[3].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await poll;

  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1, "无正文提示在强制重绘后仍在");
  assert.equal(domText(notes[0]).includes("chat.noText"), true);
});

test("P2 开始新发送清除旧提示且重复设置不重复挂载", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [{ role: "user", content: "next", ts: "t1" }];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "1|t1";

  run('setSessionNotice("s1", { kind: "error", text: "old-error" })');
  assert.equal(state.messagesEl.querySelectorAll(".msg-error.session-notice").length, 1);
  run('setSessionNotice("s1", { kind: "error", text: "old-error" })');
  assert.equal(state.messagesEl.querySelectorAll(".msg-error.session-notice").length, 1, "重复设置不得重复挂载");

  // 开始新发送：旧提示立刻清除，新发送期间的强制重绘也不会让它回来。
  state.inputEl.value = "next";
  state.sseQueue.push([{ type: "delta", content: "新的回复" }, { type: "done" }]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/chat");
  assert.equal(state.messagesEl.querySelectorAll(".session-notice").length, 0, "开始新发送必须清除旧提示");
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-1" }));
  await sendP;
  assert.equal(state.messagesEl.querySelectorAll(".session-notice").length, 0);
});

test("P2 空历史强制重绘 + 提示词块时空态提示被隐藏", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "1|t0";

  run('addPromptBlock({ messages: [{ role: "user", content: "hi" }] })');
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1);
  const syncing = run("syncCurrentSession(true)");
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await syncing;

  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1, "提示词块仍应保留");
  assert.equal(state.messagesEl.querySelectorAll(".empty-hint").length, 0, "空态提示必须隐藏");
  assert.equal(
    state.messagesEl.children.some((n) => n.classList.contains("empty-hint")),
    false,
  );
});

test("P2 流内自动压缩失败与无正文提示在收尾强制重绘后都保留", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "hello", ts: "t1" },
    { role: "assistant", content: "旧回复", ts: "t2" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.inputEl.value = "hello";
  state.sseQueue.push([
    { type: "compact_done", error: "boom-compact" },
    { type: "done" },
  ]);

  // 发送开始前已有一个普通轮询在途；发送期间又有一次轮询被跳过，留下 dirty。
  const oldPoll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 2);
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  assert.equal(calls.length, 2, "发送期间轮询被跳过，不发请求");
  calls[1].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 3);
  assert.equal(calls[2].url, "/api/sessions/s1", "收尾按 dirty 强制重同步完整历史");
  calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await sendP;

  assert.equal(state.syncDirty, false);
  let errs = state.messagesEl.querySelectorAll(".msg-error.session-notice");
  assert.equal(errs.length, 1, "压缩失败提示在强制重绘后保留");
  assert.equal(domText(errs[0]).includes("chat.compactFailed"), true);
  assert.equal(domText(errs[0]).includes("boom-compact"), true);
  let notes = state.messagesEl.querySelectorAll(".sys-block.session-notice");
  assert.equal(notes.length, 1, "无正文提示与压缩失败提示并存");
  assert.equal(domText(notes[0]).includes("chat.noText"), true);

  // 迟到旧轮询再留下 dirty，下一次普通轮询强制重绘后两条提示仍然都在。
  calls[0].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await oldPoll;
  assert.equal(state.syncDirty, true);
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  calls[3].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await poll;
  errs = state.messagesEl.querySelectorAll(".msg-error.session-notice");
  notes = state.messagesEl.querySelectorAll(".sys-block.session-notice");
  assert.equal(errs.length, 1);
  assert.equal(domText(errs[0]).includes("boom-compact"), true);
  assert.equal(notes.length, 1);
  assert.equal(domText(notes[0]).includes("chat.noText"), true);
});

test("P2 自动压缩失败在 settleError 强制重绘后仍保留", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "hello", ts: "t1" },
    { role: "assistant", content: "旧回复", ts: "t2" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.inputEl.value = "hello";
  state.sseQueue.push([
    { type: "compact_done", error: "boom-settle" },
    { type: "error", retryable: false, error: "fatal-turn" },
  ]);

  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "settleError 收尾强制同步完整历史");
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await sendP;

  assert.equal(state.savedDrafts.length, 1);
  assert.equal(state.savedDrafts[0].id, "s1");
  assert.equal(String(state.savedDrafts[0].draft.error).includes("fatal-turn"), true);
  let errs = state.messagesEl.querySelectorAll(".msg-error.session-notice");
  assert.equal(errs.length, 1, "同轮压缩失败提示在 settleError 强制重绘后仍保留");
  assert.equal(domText(errs[0]).includes("boom-settle"), true);

  // 后续普通强制重绘也不能把压缩失败提示冲掉。
  const poll = run("syncCurrentSession(true)");
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await poll;
  errs = state.messagesEl.querySelectorAll(".msg-error.session-notice");
  assert.equal(errs.length, 1);
  assert.equal(domText(errs[0]).includes("boom-settle"), true);
});

test("P2 可重试错误存在时成功 runCompact 清掉旧重试入口", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  run('setSessionNotice("s1", { kind: "error", text: "old-retry", retry: () => {} })');
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1);

  const compactP = run("runCompact()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1/compact");
  assert.equal(calls[0].opts.method, "POST");
  calls[0].deferred.resolve(okJson({}));
  await compactP;
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 0, "压缩成功后旧 retry_of 提示必须清掉");
  assert.equal(state.messagesEl.querySelectorAll(".msg-error.session-notice").length, 0);
  assert.equal(domText(state.messagesEl).includes("compact.done"), true);
});

test("P2 可重试错误存在时失败 runCompact 保留旧重试入口并追加压缩错误", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  run('setSessionNotice("s1", { kind: "error", text: "old-retry", retry: () => {} })');
  state.sseQueue.push([{ type: "error", error: "boom-manual" }]);

  const compactP = run("runCompact()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1/compact");
  calls[0].deferred.resolve(okJson({}));
  await compactP;

  const errs = state.messagesEl.querySelectorAll(".msg-error.session-notice");
  assert.equal(errs.length, 2, "旧重试提示与压缩失败提示并存，不能互相覆盖");
  assert.equal(domText(errs[0]).includes("old-retry"), true);
  assert.equal(domText(errs[1]).includes("compact.failed"), true);
  assert.equal(domText(errs[1]).includes("boom-manual"), true);
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1, "旧重试入口必须保留");
});

test("P3 空历史清除提示后恢复空态提示，非空历史不误插", async () => {
  const { state, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;

  run("renderHistory([])");
  assert.equal(state.messagesEl.querySelectorAll(".empty-hint").length, 1);
  run('setSessionNotice("s1", { kind: "error", text: "retry-me" })');
  assert.equal(state.messagesEl.querySelectorAll(".empty-hint").length, 0, "有提示时隐藏空态提示");
  assert.equal(state.messagesEl.querySelectorAll(".session-notice").length, 1);
  run('clearSessionNotice("s1")');
  assert.equal(state.messagesEl.querySelectorAll(".session-notice").length, 0);
  assert.equal(state.messagesEl.querySelectorAll(".empty-hint").length, 1, "空历史清除提示后恢复空态提示");

  run('renderHistory([{ role: "user", content: "hi", ts: "t1" }, { role: "assistant", content: "yo", ts: "t2" }])');
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2);
  assert.equal(state.messagesEl.querySelectorAll(".empty-hint").length, 0);
  run('setSessionNotice("s1", { kind: "error", text: "again" })');
  assert.equal(state.messagesEl.querySelectorAll(".session-notice").length, 1);
  const clearsBefore = state.clearCount;
  run('clearSessionNotice("s1")');
  assert.equal(state.messagesEl.querySelectorAll(".session-notice").length, 0);
  assert.equal(state.messagesEl.querySelectorAll(".empty-hint").length, 0, "非空历史清除提示不得误插空态提示");
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2);
  assert.equal(state.clearCount, clearsBefore, "非空历史无需重建消息区");
});

test("P3 settleError 同轮压缩失败的当场顺序与重绘后一致", async () => {
  // A. canRestoreDraft=true：失败草稿在前，压缩失败提示在后。
  {
    const { state, calls, run } = await makeComboCtx(true);
    const historyMsgs = [
      { role: "user", content: "hello", ts: "t1" },
      { role: "assistant", content: "旧回复", ts: "t2" },
    ];
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.inputEl.value = "hello";
    state.sseQueue.push([
      { type: "compact_done", error: "boom-order" },
      { type: "error", retryable: false, error: "fatal-order" },
    ]);

    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1");
    calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
    await sendP;

    const orderOf = () => {
      const kids = state.messagesEl.children;
      const draftIdx = kids.findIndex((n) => n.classList && n.classList.contains("draft-recovery"));
      const compactIdx = kids.findIndex((n) => n.classList && n.classList.contains("session-notice"));
      return { draftIdx, compactIdx, total: kids.length };
    };
    const before = orderOf();
    assert.equal(before.draftIdx >= 0, true, "失败草稿块存在");
    assert.equal(before.compactIdx >= 0, true, "压缩失败提示存在");
    assert.equal(before.draftIdx < before.compactIdx, true, "当场顺序必须是失败草稿在前、压缩失败提示在后，与 renderHistory 一致");
    assert.equal(domText(state.messagesEl.children[before.draftIdx]).includes("fatal-order"), true);
    assert.equal(domText(state.messagesEl.children[before.compactIdx]).includes("boom-order"), true);

    // 下一次强制重绘顺序不能翻转。
    const poll = run("syncCurrentSession(true)");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
    await poll;
    const after = orderOf();
    assert.equal(after.draftIdx >= 0, true);
    assert.equal(after.compactIdx >= 0, true);
    assert.equal(after.draftIdx < after.compactIdx, true, "重绘后顺序保持失败草稿在前、压缩失败提示在后");
    assert.equal(after.total - after.compactIdx, before.total - before.compactIdx, "草稿与提示的相对尾部布局一致");
  }

  // B. canRestoreDraft=false：settleError 提示在前，压缩失败提示在后。
  {
    const { state, calls, run } = await makeComboCtx(true);
    const historyMsgs = [
      { role: "user", content: "hello", ts: "t1" },
      { role: "assistant", content: "旧回复", ts: "t2" },
    ];
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.sseQueue.push([
      { type: "compact_done", error: "boom-order" },
      { type: "error", retryable: false, error: "fatal-order" },
    ]);

    const sendP = run('sendMessageNow("s1", { sessionId: "s1", retryOf: "user-1", text: "hello", images: [], files: [] })');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1");
    calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
    await sendP;

    const noticesOf = () => state.messagesEl.querySelectorAll(".session-notice");
    let notes = noticesOf();
    assert.equal(notes.length, 2, "settleError 提示与压缩失败提示都保留且不生成失败草稿");
    assert.equal(state.messagesEl.querySelectorAll(".draft-recovery").length, 0);
    assert.equal(domText(notes[0]).includes("fatal-order"), true, "settleError 提示在前");
    assert.equal(domText(notes[1]).includes("boom-order"), true, "压缩失败提示在后");

    const poll = run("syncCurrentSession(true)");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
    await poll;
    notes = noticesOf();
    assert.equal(notes.length, 2);
    assert.equal(domText(notes[0]).includes("fatal-order"), true, "重绘后 settleError 提示仍在先");
    assert.equal(domText(notes[1]).includes("boom-order"), true, "重绘后压缩失败提示仍在后");
  }
});

test("P3 空历史放弃/清除失败草稿后恢复空态提示且不误清并存提示", async () => {
  // A. 只有失败草稿的空历史：清除草稿后恢复空态提示。
  const a = await makeComboCtx(true);
  a.state.currentSession = "s1";
  a.state.sessionEpoch = 2;
  a.state.failedDrafts.set("s1", { text: "hi", images: [], files: [], error: "boom-draft" });
  a.run("renderHistory([])");
  assert.equal(a.state.messagesEl.querySelectorAll(".draft-recovery").length, 1);
  assert.equal(a.state.messagesEl.querySelectorAll(".empty-hint").length, 0, "有失败草稿时隐藏空态提示");
  a.run('clearFailedDraft("s1")');
  assert.equal(a.state.messagesEl.querySelectorAll(".draft-recovery").length, 0);
  assert.equal(a.state.messagesEl.querySelectorAll(".empty-hint").length, 1, "清掉最后一条失败草稿后必须恢复空态提示");

  // B. releaseFailedDraft 后同样恢复空态提示并释放附件 URL。
  const b = await makeComboCtx(true);
  b.state.currentSession = "s1";
  b.state.sessionEpoch = 2;
  b.state.failedDrafts.set("s1", { text: "hi", images: [], files: [{ url: "blob:draft-x" }], error: "boom-release" });
  b.run("renderHistory([])");
  assert.equal(b.state.messagesEl.querySelectorAll(".draft-recovery").length, 1);
  b.run('releaseFailedDraft("s1")');
  assert.equal(b.state.messagesEl.querySelectorAll(".draft-recovery").length, 0);
  assert.equal(b.state.messagesEl.querySelectorAll(".empty-hint").length, 1, "放弃失败草稿后空历史恢复空态提示");
  assert.equal(b.state.releasedFileURLs.includes("blob:draft-x"), true, "草稿附件 URL 仍应释放");

  // C. 空历史里还有会话提示时放弃失败草稿：不误插空态提示，也不清掉提示。
  const c = await makeComboCtx(true);
  c.state.currentSession = "s1";
  c.state.sessionEpoch = 2;
  c.state.failedDrafts.set("s1", { text: "hi", images: [], files: [], error: "boom-draft" });
  c.run('setSessionNotice("s1", { kind: "error", text: "keep-notice" })');
  c.run("renderHistory([])");
  assert.equal(c.state.messagesEl.querySelectorAll(".draft-recovery").length, 1);
  assert.equal(c.state.messagesEl.querySelectorAll(".session-notice").length, 1);
  c.run('clearFailedDraft("s1")');
  assert.equal(c.state.messagesEl.querySelectorAll(".draft-recovery").length, 0);
  assert.equal(c.state.messagesEl.querySelectorAll(".empty-hint").length, 0, "仍有会话提示时不得误插空态提示");
  assert.equal(c.state.messagesEl.querySelectorAll(".session-notice").length, 1, "放弃草稿不得误清会话提示");
  c.run('clearSessionNotice("s1")');
  assert.equal(c.state.messagesEl.querySelectorAll(".empty-hint").length, 1, "提示也清掉后恢复空态提示");
});

test("P2 未落盘重试成功后补回用户气泡与附件且不靠 refreshFp 漏显", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.inputEl.value = "hello";
  state.pendingImages = [{
    dataUrl: "data:image/png;base64,AAA",
    mediaType: "image/png",
    dataBase64: "AAA",
    size: 3,
  }];
  state.pendingFiles = [{
    name: "note.txt",
    size: 5,
    url: "blob:note",
    mediaType: "text/plain",
    dataBase64: "aGVsbG8=",
  }];
  state.sseQueue.push([{ type: "error", retryable: true, error: "boom-empty", retry_of: "" }]);

  // 第一次发送：可重试错误且 retry_of 为空（原用户消息未落盘）。
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/chat");
  // 发送期间轮询被跳过，收尾强制重绘会清掉未落盘的用户气泡。
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: [], updated_at: "" }));
  await sendP;

  assert.equal(state.syncDirty, false);
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 0, "强制重绘清掉未落盘的用户气泡");
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1);
  assert.equal(state.releasedFileURLs.length, 0, "重发成功前不得释放附件 URL");

  // 点击重试走真实 sendMessageNow：runSend 桩负责发送态并调用真实 sendMessageNow。
  state.sseQueue.push([{ type: "delta", content: "重试回复" }, { type: "done" }]);
  state.runSendPromises = [];
  const sendMessageNow = run("sendMessageNow");
  state.__testRunSend = async (target, retry, waitPending) => {
    state.runSendCalls.push({ target, retry, waitPending });
    state.sending = true;
    state.activeSendSession = target || (retry && retry.sessionId) || "";
    const p = (async () => {
      try {
        await sendMessageNow(target, retry);
      } finally {
        state.activeSendSession = "";
        state.sending = false;
      }
    })();
    state.runSendPromises.push(p);
    return p;
  };
  run("runSend = __testRunSend");

  state.messagesEl.querySelectorAll(".msg-retry")[0].click();
  assert.equal(calls.length, 3, "点击重试应发起真实发送请求");
  assert.equal(calls[2].url, "/api/chat");
  const retryBody = JSON.parse(calls[2].opts.body);
  assert.equal(retryBody.message, "hello");
  assert.equal(retryBody.retry_of, undefined, "retry_of 为空按原内容重发");
  let users = state.messagesEl.querySelectorAll(".msg.user");
  assert.equal(users.length, 1, "原用户气泡缺失时重试必须补挂且不重复");
  assert.equal(domText(users[0]).includes("hello"), true);
  assert.equal(domText(users[0]).includes("note.txt"), true);
  assert.equal(users[0].querySelectorAll(".chat-image").length, 1, "用户图片随重试气泡补回");
  const fileCards = users[0].querySelectorAll(".chat-file");
  assert.equal(fileCards.length, 1, "附件卡片随重试气泡补回");
  assert.equal(fileCards[0].dataset.url, "blob:note");
  assert.equal(state.releasedFileURLs.includes("blob:note"), false, "重发时附件 URL 仍有效");
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 0);

  // 重试成功，走 refreshFp 对齐含用户消息的新指纹。
  calls[2].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 4);
  assert.equal(calls[3].url, "/api/sessions/s1", "无脏标记时收尾走 refreshFp");
  const persisted = [
    {
      role: "user",
      content: "hello",
      ts: "t1",
      images: [{ name: "pic.png" }],
      files: [{ name: "note.txt", stored: "stored-note" }],
    },
    { role: "assistant", content: "重试回复", ts: "t2" },
  ];
  calls[3].deferred.resolve(okJson({ messages: persisted, updated_at: "read-2" }));
  await state.runSendPromises[0];
  await flush();

  assert.equal(state.renderedFp, "2|t2", "refreshFp 把含用户消息的新指纹对齐");
  users = state.messagesEl.querySelectorAll(".msg.user");
  assert.equal(users.length, 1, "重试成功后不重复插用户气泡");
  assert.equal(domText(users[0]).includes("hello"), true);
  assert.equal(users[0].querySelectorAll(".chat-image").length, 1);
  assert.equal(state.messagesEl.querySelectorAll(".msg.assistant").length, 1);
  assert.equal(domText(state.messagesEl).includes("重试回复"), true);

  // 指纹相同的后续普通轮询不会让用户消息消失。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 5);
  calls[4].deferred.resolve(okJson({ messages: persisted, updated_at: "read-2" }));
  await poll;
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1);
  assert.equal(domText(state.messagesEl).includes("重试回复"), true);

  // 强制重绘按服务端历史渲染后仍只有一条用户消息和一条助手回复。
  const forced = run("syncCurrentSession(true)");
  assert.equal(calls.length, 6);
  calls[5].deferred.resolve(okJson({ messages: persisted, updated_at: "read-2" }));
  await forced;
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1);
  assert.equal(domText(state.messagesEl).includes("重试回复"), true);
});

test("P2 retry_of 为空且原用户气泡仍在时重试复用不重复插气泡", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.inputEl.value = "keep-me";
  state.sseQueue.push([{ type: "error", retryable: true, error: "boom-retry", retry_of: "" }]);

  const first = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: [], updated_at: "" }));
  await first;
  await flush();
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1, "无脏标记时未落盘用户气泡仍在");
  const existingUser = state.messagesEl.querySelectorAll(".msg.user")[0];

  state.sseQueue.push([{ type: "delta", content: "ok" }, { type: "done" }]);
  state.runSendPromises = [];
  const sendMessageNow = run("sendMessageNow");
  state.__testRunSend = async (target, retry, waitPending) => {
    state.runSendCalls.push({ target, retry, waitPending });
    state.sending = true;
    const p = (async () => {
      try {
        await sendMessageNow(target, retry);
      } finally {
        state.sending = false;
      }
    })();
    state.runSendPromises.push(p);
    return p;
  };
  run("runSend = __testRunSend");

  state.messagesEl.querySelectorAll(".msg-retry")[0].click();
  assert.equal(calls.length, 3);
  assert.equal(calls[2].url, "/api/chat");
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1, "原气泡尚在时重试不得重复插气泡");
  assert.equal(state.messagesEl.querySelectorAll(".msg.user")[0], existingUser, "复用原用户气泡节点");

  calls[2].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 4);
  assert.equal(calls[3].url, "/api/sessions/s1");
  calls[3].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "keep-me", ts: "t1" },
      { role: "assistant", content: "ok", ts: "t2" },
    ],
    updated_at: "read-2",
  }));
  await state.runSendPromises[0];
  await flush();
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1);
  assert.equal(domText(state.messagesEl).includes("ok"), true);
});

test("P2 强制同步失败后迟到的 refreshFp 不得覆盖指纹与已读，后续轮询必须重画", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const allMsgs = [
    { role: "user", content: "一", ts: "t1" },
    { role: "assistant", content: "二", ts: "t2" },
    { role: "user", content: "三", ts: "t3" },
    { role: "user", content: "后台新消息", ts: "t4", tag: "new-domain" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "3|t3";
  state.currentDomain = "old-domain";

  // 1) 发送收尾发起 refreshFp（在途）；2) 更早的旧轮询迟到留下 dirty。
  const oldPoll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  run("setSending(true)");
  run("setSending(false)");
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 2);
  calls[0].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await oldPoll;
  assert.equal(state.syncDirty, true, "迟到的旧轮询必须留下 dirty");
  assert.equal(state.renderCount, 0);
  assert.equal(state.markReadCalls.length, 0);
  assert.equal(state.renderedFp, "3|t3");

  // 3) 下一次普通轮询消费 dirty 强制同步，但请求失败。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 3);
  assert.equal(calls[2].url, "/api/sessions/s1");
  calls[2].deferred.reject(new Error("offline"));
  await poll;
  assert.equal(state.syncDirty, true, "失败强制同步必须恢复待同步标记");
  assert.equal(state.renderedFp, "", "失败强制同步后指纹必须失效");
  assert.equal(state.markReadCalls.length, 0);
  assert.equal(state.currentDomain, "old-domain");

  // 4) 第一步的 refreshFp 此时才返回：不能写回指纹/已读/域，也不得额外制造 dirty。
  calls[1].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await refresh;
  assert.equal(state.renderedFp, "", "迟到 refreshFp 不得覆盖失效指纹");
  assert.equal(state.markReadCalls.length, 0, "迟到 refreshFp 不得提前推进已读");
  assert.equal(state.currentDomain, "old-domain");
  assert.equal(state.renderCount, 0);
  assert.equal(state.syncDirty, true, "迟到 refreshFp 不得改变待同步状态");

  // 5) 后续轮询必须重画后台消息，已读与指纹在完整渲染后才推进。
  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  calls[3].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await next;
  assert.equal(state.syncDirty, false);
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 4);
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-4");
});

test("P2 强制同步成功后更早的在途 refreshFp 不覆盖结果，正常轮询不重复重画", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const allMsgs = [
    { role: "user", content: "一", ts: "t1" },
    { role: "assistant", content: "二", ts: "t2" },
    { role: "user", content: "三", ts: "t3" },
    { role: "user", content: "后台新消息", ts: "t4", tag: "new-domain" },
  ];
  const staleMsgs = allMsgs.slice(0, 3);
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.flowEpoch = 1;
  state.renderedFp = "3|t3";
  state.currentDomain = "old-domain";

  const refresh = run("refreshFp()");
  assert.equal(calls.length, 1);
  run("noteSyncDiscarded('s1', 2, 0)");
  assert.equal(state.syncDirty, true);

  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 2);
  calls[1].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await poll;
  assert.equal(state.syncDirty, false);
  assert.equal(state.renderCount, 1);
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-4");

  // 更早的 refreshFp 带着旧快照迟到：不得覆盖已渲染的完整历史结果。
  calls[0].deferred.resolve(okJson({ messages: staleMsgs, updated_at: "read-3" }));
  await refresh;
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.renderCount, 1);

  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({ messages: allMsgs, updated_at: "read-4" }));
  await next;
  assert.equal(state.renderCount, 1, "指纹相同正常轮询不重复重画");
  assert.equal(state.renderedFp, "4|t4");
});

test("P3 调试提示词块锚定本轮 Web 用户消息，不跟到后续 IM 消息下", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "web-question", ts: "t1" },
    { role: "assistant", content: "web-answer", ts: "t2" },
    { role: "user", content: "im-question", ts: "t3" },
    { role: "assistant", content: "im-answer", ts: "t4" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.inputEl.value = "web-question";
  state.filters.prompt = true;
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-question" }] } },
    { type: "delta", content: "web-answer" },
    { type: "done" },
  ]);

  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  const promptNode = state.messagesEl.querySelectorAll(".prompt-block")[0];
  assert.ok(promptNode, "SSE prompt 事件应创建提示词块");
  const liveKids = state.messagesEl.children;
  const liveUserIdx = liveKids.findIndex((n) => n.classList && n.classList.contains("user"));
  assert.equal(liveKids.indexOf(promptNode), liveUserIdx + 1, "提示词块实时紧跟本轮用户气泡");
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-4" }));
  await sendP;

  const assertAnchored = (dom) => {
    const children = dom.children;
    const idxOf = (cls, text) => children.findIndex(
      (n) => n.classList && n.classList.contains(cls) && (!text || domText(n).includes(text)),
    );
    const webUserIdx = idxOf("user", "web-question");
    const promptIdx = children.indexOf(promptNode);
    const webAssistantIdx = idxOf("assistant", "web-answer");
    const imUserIdx = idxOf("user", "im-question");
    const imAssistantIdx = idxOf("assistant", "im-answer");
    assert.equal(webUserIdx >= 0 && webAssistantIdx >= 0 && imUserIdx >= 0 && imAssistantIdx >= 0, true);
    assert.equal(promptIdx, webUserIdx + 1, "提示词块必须紧跟本轮 Web 用户消息");
    assert.equal(promptIdx < webAssistantIdx, true, "提示词块必须排在 Web 助手回复之前");
    assert.equal(promptIdx < imUserIdx, true, "提示词块不得挂到后续 IM 用户消息下");
  };
  assertAnchored(state.messagesEl);

  // 再次强制重绘仍锚定同一条用户消息且不重复。
  const again = run("syncCurrentSession(true)");
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-4" }));
  await again;
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1);
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block")[0], promptNode);
  assertAnchored(state.messagesEl);

  // 已落盘重试（retry_of 非空）：本轮不新建用户气泡，提示词块仍锚定原用户消息。
  const b = await makeComboCtx();
  b.state.currentSession = "s1";
  b.state.sessionEpoch = 2;
  b.state.renderedFp = "2|t2";
  b.state.filters.prompt = true;
  b.run('renderHistory([{ role: "user", content: "old-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
  assert.equal(b.state.messagesEl.querySelectorAll(".msg.user").length, 1);
  b.state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "old-q" }] } },
    { type: "delta", content: "retry-answer" },
    { type: "done" },
  ]);
  const retryP = b.run('sendMessageNow("s1", { sessionId: "s1", retryOf: "user-1", text: "old-q", images: [], files: [] })');
  assert.equal(b.calls.length, 1);
  assert.equal(b.calls[0].url, "/api/chat");
  await b.run("syncCurrentSession()");
  assert.equal(b.state.syncDirty, true);
  b.calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => b.calls.length >= 2);
  assert.equal(b.calls[1].url, "/api/sessions/s1");
  const retryPrompt = b.state.messagesEl.querySelectorAll(".prompt-block")[0];
  assert.ok(retryPrompt);
  b.calls[1].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "old-q", ts: "t1" },
      { role: "assistant", content: "retry-answer", ts: "t2" },
    ],
    updated_at: "read-2",
  }));
  await retryP;
  assert.equal(b.state.messagesEl.querySelectorAll(".msg.user").length, 1, "retry_of 非空不新建用户气泡");
  const bChildren = b.state.messagesEl.children;
  const bUserIdx = bChildren.findIndex((n) => n.classList && n.classList.contains("user"));
  const bPromptIdx = bChildren.indexOf(retryPrompt);
  const bAssistantIdx = bChildren.findIndex((n) => n.classList && n.classList.contains("assistant"));
  assert.equal(bPromptIdx, bUserIdx + 1, "重试后的提示词块仍紧跟原用户消息");
  assert.equal(bPromptIdx < bAssistantIdx, true);

  // 历史里没有任何用户消息：提示词块兜底挂到末尾。
  const c = await makeComboCtx();
  c.state.currentSession = "s1";
  c.state.sessionEpoch = 2;
  c.state.renderedFp = "0|";
  c.state.inputEl.value = "orphan";
  c.state.filters.prompt = true;
  c.state.sseQueue.push([
    { type: "prompt", prompt: { messages: [] } },
    { type: "delta", content: "only-reply" },
    { type: "done" },
  ]);
  const orphanP = c.run('sendMessageNow("s1")');
  await c.run("syncCurrentSession()");
  assert.equal(c.state.syncDirty, true);
  c.calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => c.calls.length >= 2);
  c.calls[1].deferred.resolve(okJson({
    messages: [{ role: "assistant", content: "only-reply", ts: "t1" }],
    updated_at: "read-1",
  }));
  await orphanP;
  const orphanPrompts = c.state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(orphanPrompts.length, 1, "无用户消息时提示词块仍保留");
  assert.equal(
    c.state.messagesEl.children[c.state.messagesEl.children.length - 1],
    orphanPrompts[0],
    "无用户消息兜底挂到末尾",
  );
});

test("P3 命令气泡不污染锚点：强制重绘后提示词块仍紧跟本轮 Web 用户消息", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|old";
  state.filters.prompt = true;
  run('renderHistory([{ role: "user", content: "old-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
  // 本地命令（如 /status）也会在消息区留下一个没有服务端历史来源的用户气泡。
  state.addBubble("user", "/status");
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 2);

  state.inputEl.value = "web-question";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-question" }] } },
    { type: "delta", content: "web-answer" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  const promptNode = state.messagesEl.querySelectorAll(".prompt-block")[0];
  assert.ok(promptNode, "SSE prompt 事件应创建提示词块");

  calls[1].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "old-q", ts: "t1" },
      { role: "assistant", content: "old-a", ts: "t2" },
      { role: "user", content: "web-question", ts: "t3" },
      { role: "assistant", content: "web-answer", ts: "t4" },
      { role: "user", content: "im-question", ts: "t5" },
      { role: "assistant", content: "im-answer", ts: "t6" },
    ],
    updated_at: "read-6",
  }));
  await sendP;
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 3, "命令气泡随历史重绘清掉");
  assertPromptAfterUser(state.messagesEl, "web-question", [promptNode], "web-answer");
  const kids = state.messagesEl.children;
  const imIdx = kids.findIndex(
    (n) => n.classList && n.classList.contains("user") && domText(n).includes("im-question"),
  );
  assert.equal(kids.indexOf(promptNode) < imIdx, true, "不得挂到后续 IM 用户消息下");
});

test("P3 发送后 IM 先落盘：强制重绘后提示词块仍锚定本轮 Web 用户消息且多块有序", async () => {
  const { state, calls, run } = await makeComboCtx();
  const historyMsgs = [
    { role: "user", content: "old-q", ts: "t1" },
    { role: "user", content: "im-q", ts: "t2" },
    { role: "user", content: "web-q", ts: "t3" },
    { role: "assistant", content: "web-a", ts: "t4" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|old";
  state.filters.prompt = true;
  run('renderHistory([{ role: "user", content: "old-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
  state.inputEl.value = "web-q";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-q" }], n: 1 } },
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-q" }], n: 2 } },
    { type: "delta", content: "web-a" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  const prompts = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(prompts.length, 2, "同一轮多个提示词块都保留");

  // 发送时历史里还没有 IM 消息；收尾强制重绘取回「IM 先于本轮 Web 消息落盘」的历史。
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-4" }));
  await sendP;
  assertPromptAfterUser(state.messagesEl, "web-q", prompts, "web-a");
  const kids = state.messagesEl.children;
  const imIdx = kids.findIndex(
    (n) => n.classList && n.classList.contains("user") && domText(n).includes("im-q"),
  );
  assert.equal(kids.indexOf(prompts[0]) > imIdx, true, "提示词块不得挂到先落盘的 IM 用户消息下");

  // 再次强制重绘仍锚定同一条用户消息并保持多块顺序。
  const again = run("syncCurrentSession(true)");
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-4" }));
  await again;
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 2);
  assertPromptAfterUser(state.messagesEl, "web-q", prompts, "web-a");
});

test("P3 未落盘重试复用旧气泡时，提示词块仍锚定本轮 Web 用户消息", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|old";
  state.filters.prompt = true;
  run('renderHistory([{ role: "user", content: "old-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
  state.inputEl.value = "web-q";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-q" }] } },
    { type: "error", retryable: true, error: "boom-h2", retry_of: "" },
  ]);

  const first = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  // 失败收尾走 refreshFp：只校准界面上已显示的旧两条（未上屏的新消息留给重绘）。
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "old-q", ts: "t1" },
      { role: "assistant", content: "old-a", ts: "t2" },
    ],
    updated_at: "read-2",
  }));
  await first;
  await flush();
  let users = state.messagesEl.querySelectorAll(".msg.user");
  assert.equal(users.length, 2, "旧历史用户 + 未落盘乐观用户气泡");
  const webBubble = users[users.length - 1];
  assert.equal(domText(webBubble).includes("web-q"), true);
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1);

  // 点击重试：复用旧气泡并按原内容重发（retry_of 为空）。
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-q" }], n: 2 } },
    { type: "delta", content: "web-a" },
    { type: "done" },
  ]);
  state.runSendPromises = [];
  const sendMessageNow = run("sendMessageNow");
  state.__testRunSend = async (target, retry, waitPending) => {
    state.runSendCalls.push({ target, retry, waitPending });
    state.sending = true;
    state.activeSendSession = target || (retry && retry.sessionId) || "";
    const p = (async () => {
      try {
        await sendMessageNow(target, retry);
      } finally {
        state.activeSendSession = "";
        state.sending = false;
      }
    })();
    state.runSendPromises.push(p);
    return p;
  };
  run("runSend = __testRunSend");

  state.messagesEl.querySelectorAll(".msg-retry")[0].click();
  assert.equal(calls.length, 3);
  assert.equal(calls[2].url, "/api/chat");
  users = state.messagesEl.querySelectorAll(".msg.user");
  assert.equal(users.length, 2, "重试复用原乐观气泡，不重复插");
  assert.equal(users[users.length - 1], webBubble, "复用同一个用户气泡节点");

  // 重试期间轮询被跳过，成功后触发收尾强制重绘。
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[2].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 4);
  assert.equal(calls[3].url, "/api/sessions/s1");
  const beforeForce = state.messagesEl.querySelectorAll(".prompt-block");
  const retryPrompt = beforeForce[beforeForce.length - 1];
  assert.ok(retryPrompt, "重试 SSE 的提示词块已创建");

  calls[3].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "old-q", ts: "t1" },
      { role: "user", content: "im-q", ts: "t2" },
      { role: "user", content: "web-q", ts: "t3" },
      { role: "assistant", content: "web-a", ts: "t4" },
    ],
    updated_at: "read-4",
  }));
  await state.runSendPromises[0];
  const afterPrompts = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(afterPrompts.length, 1, "重绘后只保留本轮提示词块");
  assert.equal(afterPrompts[0], retryPrompt, "保留的是重试轮的同一块");
  assertPromptAfterUser(state.messagesEl, "web-q", [retryPrompt], "web-a");
  const kids = state.messagesEl.children;
  const imIdx = kids.findIndex(
    (n) => n.classList && n.classList.contains("user") && domText(n).includes("im-q"),
  );
  assert.equal(kids.indexOf(retryPrompt) > imIdx, true, "不得挂到先落盘的 IM 用户消息下");
});

test("P2 两个强制同步重叠时，迟到的旧响应不得回退新渲染、指纹、已读与域", async () => {
  {
    const { state, calls, run } = await makeSessionCtx();
    const oldMsgs = [
      { role: "user", content: "一", ts: "t1", tag: "old-domain" },
      { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
      { role: "user", content: "三", ts: "t3", tag: "old-domain" },
    ];
    const newMsgs = oldMsgs.concat([
      { role: "user", content: "后台新消息", ts: "t4", tag: "new-domain" },
    ]);
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "3|t3";
    state.currentDomain = "old-domain";

    // 1) 旧普通轮询 Q 先发出。
    const oldPoll = run("syncCurrentSession()");
    assert.equal(calls.length, 1);
    // 2) 发送期间轮询被跳过留下 dirty，收尾 resync 发起慢的强制同步 F1。
    run("setSending(true)");
    await run("syncCurrentSession()");
    assert.equal(state.syncDirty, true);
    run("setSending(false)");
    const resync = run("resyncIfDirty()");
    assert.equal(calls.length, 2);
    assert.equal(state.syncDirty, false, "resync 先清 dirty 再发起强制同步");
    assert.equal(calls[1].url, "/api/sessions/s1");

    // 3) Q 晚到：flowEpoch 已变被丢弃，但必须留下 dirty。
    calls[0].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-3" }));
    await oldPoll;
    assert.equal(state.syncDirty, true);
    assert.equal(state.renderCount, 0);

    // 4) 显式强制同步 F2 与 F1 重叠（普通轮询在强制在途时改为合并等待，不再
    //    另起请求作废旧请求），F2 先返回 4 条新消息。
    const poll = run("syncCurrentSession(true)");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-4" }));
    await poll;
    assert.equal(state.syncDirty, false);
    assert.equal(state.renderCount, 1);
    assert.equal(state.rendered.length, 4);
    assert.equal(state.renderedFp, "4|t4");
    assert.equal(state.currentDomain, "new-domain");
    assert.equal(state.markReadCalls.length, 1);
    assert.equal(state.markReadCalls[0].mark, "read-4");

    // 5) F1 迟到返回旧快照（3 条）：不得回退 F2 的渲染/指纹/已读/域。
    calls[1].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-3" }));
    await resync;
    await flush();
    assert.equal(state.renderCount, 1, "迟到旧强制同步不得重画");
    assert.equal(state.rendered.length, 4);
    assert.equal(state.renderedFp, "4|t4");
    assert.equal(state.currentDomain, "new-domain");
    assert.equal(state.markReadCalls.length, 1, "迟到旧强制同步不得写已读");
    assert.equal(state.markReadCalls.some((c) => c.mark === "read-3"), false);
    assert.equal(state.syncDirty, false);

    // 6) 下一次普通轮询按完整历史对齐，不重复重画也不回退已读。
    const next = run("syncCurrentSession()");
    assert.equal(calls.length, 4);
    calls[3].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-4" }));
    await next;
    assert.equal(state.renderCount, 1, "指纹相同不重复重画");
    assert.equal(state.renderedFp, "4|t4");
    assert.equal(state.currentDomain, "new-domain");
    assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-4");
    assert.equal(state.markReadCalls.some((c) => c.mark === "read-3"), false);
  }

  // 反向顺序：较早发起的旧强制同步先返回，也不得取代后发起的强制同步。
  {
    const { state, calls, run } = await makeSessionCtx();
    const oldMsgs = [
      { role: "user", content: "一", ts: "t1", tag: "old-domain" },
      { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
    ];
    const newMsgs = oldMsgs.concat([
      { role: "user", content: "后台新消息", ts: "t4", tag: "new-domain" },
    ]);
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.currentDomain = "old-domain";

    const f1 = run("syncCurrentSession(true)");
    const f2 = run("syncCurrentSession(true)");
    assert.equal(calls.length, 2);
    calls[0].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-2" }));
    await f1;
    assert.equal(state.renderCount, 0, "旧强制同步先返回也被后发起的强制同步取代");
    assert.equal(state.markReadCalls.length, 0);
    calls[1].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-4" }));
    await f2;
    assert.equal(state.renderCount, 1);
    assert.equal(state.rendered.length, 3);
    assert.equal(state.renderedFp, "3|t4");
    assert.equal(state.currentDomain, "new-domain");
    assert.equal(state.markReadCalls.length, 1);
    assert.equal(state.markReadCalls[0].mark, "read-4");
  }
});

test("P3 本轮用户消息尚未落盘时提示词块不挂到其他用户下，落盘后重绘重新锚定", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|old";
  state.filters.prompt = true;
  run('renderHistory([{ role: "user", content: "old-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
  state.inputEl.value = "web-late";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "web-late" }] } },
    { type: "delta", content: "web-a" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  const promptNode = state.messagesEl.querySelectorAll(".prompt-block")[0];
  assert.ok(promptNode);

  // 第一次强制重绘：本轮 Web 用户消息尚未落盘，历史里只有旧消息。
  calls[1].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "old-q", ts: "t1" },
      { role: "assistant", content: "old-a", ts: "t2" },
    ],
    updated_at: "read-2",
  }));
  await sendP;
  let kids = state.messagesEl.children;
  const oldIdx = kids.findIndex(
    (n) => n.classList && n.classList.contains("user") && domText(n).includes("old-q"),
  );
  assert.equal(kids.indexOf(promptNode) === oldIdx + 1, false, "未落盘时不得盲目挂到旧用户消息下");
  assert.equal(kids[kids.length - 1], promptNode, "找不到匹配时兜底放到末尾");

  // 本轮用户消息随后落盘：下一次强制重绘按首次记录的签名重新匹配，不沿用兜底位置。
  const again = run("syncCurrentSession(true)");
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "old-q", ts: "t1" },
      { role: "assistant", content: "old-a", ts: "t2" },
      { role: "user", content: "web-late", ts: "t3" },
      { role: "assistant", content: "web-a", ts: "t4" },
    ],
    updated_at: "read-4",
  }));
  await again;
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1);
  assertPromptAfterUser(state.messagesEl, "web-late", [promptNode], "web-a");
});

test("P2 收尾强制同步被更新轮询作废后重画意图保留，成功收尾必须真实重画后台消息", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
  ];
  const msgsWithBg = oldMsgs.concat([
    { role: "assistant", content: "后台 t3", ts: "t3", tag: "new-domain" },
  ]);
  const msgsAfterTurn = msgsWithBg.concat([
    { role: "user", content: "新轮", ts: "t4", tag: "new-domain" },
    { role: "assistant", content: "新回复", ts: "t5", tag: "new-domain" },
  ]);
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  // 1) 发送期间轮询被跳过，登记 dirty。
  run("setSending(true)");
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  run("setSending(false)");
  assert.equal(calls.length, 0);

  // 2) 收尾 syncAfterTurn → resyncIfDirty → 慢的强制同步 A。
  const resync = run("syncAfterTurn()");
  await tick();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");
  assert.equal(state.redrawPending, true, "强制同步开始即保留重画意图");
  assert.equal(state.renderedFp, "");

  // 3) A 在途时显式强制同步 B 发起并失败（普通轮询此时会合并等待、不再作废 A；
  //    这里用显式 force 验证被更新请求作废后重画意图仍保留）。
  const pollB = run("syncCurrentSession(true)");
  assert.equal(calls.length, 2);
  calls[1].deferred.reject(new Error("offline"));
  await pollB;
  assert.equal(state.renderCount, 0);
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, true);

  // 4) A 迟到返回完整历史：被更新请求作废不得回写，但重画意图不能丢。
  calls[0].deferred.resolve(okJson({ messages: msgsWithBg, updated_at: "read-3" }));
  await resync;
  assert.equal(state.renderCount, 0, "被作废的旧强制同步不得回写渲染");
  assert.equal(state.renderedFp, "", "重画失败/被作废后指纹保持失效");
  assert.equal(state.redrawPending, true, "重画意图必须保留到真正渲染");
  assert.equal(state.currentDomain, "old-domain");
  assert.equal(state.markReadCalls.length, 0);

  // 5) 紧接成功轮次收尾：必须真实强制重画，不能只 refreshFp 校准掉后台消息。
  const afterTurn = run("syncAfterTurn()");
  await tick();
  assert.equal(calls.length, 3, "待重画时必须重新拉取完整历史");
  assert.equal(calls[2].url, "/api/sessions/s1");
  calls[2].deferred.resolve(okJson({ messages: msgsAfterTurn, updated_at: "read-5" }));
  await afterTurn;
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 5);
  assert.equal(state.rendered[2].content, "后台 t3", "后台消息必须在真实重画中显示");
  assert.equal(state.renderedFp, "5|t5");
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-5");

  // 6) 下一次普通轮询指纹相同，不重复重画。
  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  calls[3].deferred.resolve(okJson({ messages: msgsAfterTurn, updated_at: "read-5" }));
  await next;
  assert.equal(state.renderCount, 1, "指纹一致不重复重画");
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, false);
});

test("P2 消费 dirty 的强制同步被更新轮询作废后，后续收尾仍能重画后台消息", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
  ];
  const msgsWithBg = oldMsgs.concat([
    { role: "assistant", content: "后台 t3", ts: "t3", tag: "new-domain" },
  ]);
  const msgsAfterTurn = msgsWithBg.concat([
    { role: "user", content: "新轮", ts: "t4", tag: "new-domain" },
    { role: "assistant", content: "新回复", ts: "t5", tag: "new-domain" },
  ]);
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";
  state.syncDirty = true; // 发送期间被跳过/丢弃的轮询留下的待同步标记

  // A 消费 dirty 的强制同步先发出。
  const forceA = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(state.syncDirty, false, "A 开始时清掉 dirty");
  assert.equal(state.redrawPending, true);

  // B 显式强制同步较新但失败（普通轮询会合并等待，不会作废旧请求）。
  const pollB = run("syncCurrentSession(true)");
  assert.equal(calls.length, 2);
  calls[1].deferred.reject(new Error("offline"));
  await pollB;
  assert.equal(state.renderCount, 0);

  // A 迟到成功被作废：不得回写，重画意图保留。
  calls[0].deferred.resolve(okJson({ messages: msgsWithBg, updated_at: "read-3" }));
  await forceA;
  assert.equal(state.renderCount, 0, "被作废的旧强制同步不得回写");
  assert.equal(state.renderedFp, "");
  assert.equal(state.redrawPending, true, "消费 dirty 的请求被作废后重画意图保留");
  assert.equal(state.syncDirty, false);
  assert.equal(state.markReadCalls.length, 0);

  // 紧接成功轮次收尾：必须真实重画，后台消息不能漏显。
  const afterTurn = run("syncAfterTurn()");
  await tick();
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({ messages: msgsAfterTurn, updated_at: "read-5" }));
  await afterTurn;
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 5);
  assert.equal(state.rendered[2].content, "后台 t3");
  assert.equal(state.renderedFp, "5|t5");
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);
  assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-5");
});

test("P2 强制同步失败指纹失效时 refreshFp 不得校准，成功收尾必须真实重画", async () => {
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
  ];
  const msgsWithBg = oldMsgs.concat([
    { role: "assistant", content: "后台 t3", ts: "t3", tag: "new-domain" },
  ]);

  // A. 强制同步失败后，直接 refreshFp 也不能把未渲染的历史校准成已显示。
  {
    const { state, calls, run } = await makeSessionCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.currentDomain = "old-domain";

    run("setSending(true)");
    await run("syncCurrentSession()");
    assert.equal(state.syncDirty, true);
    run("setSending(false)");
    const after = run("syncAfterTurn()");
    await tick();
    assert.equal(calls.length, 1);
    calls[0].deferred.reject(new Error("offline"));
    await after;
    assert.equal(state.renderedFp, "", "强制同步失败后指纹失效");
    assert.equal(state.syncDirty, false);
    assert.equal(state.redrawPending, true);
    assert.equal(state.renderCount, 0);

    const refresh = run("refreshFp()");
    assert.equal(calls.length, 2);
    calls[1].deferred.resolve(okJson({ messages: msgsWithBg, updated_at: "read-3" }));
    await refresh;
    assert.equal(state.renderedFp, "", "失效指纹不得被 refreshFp 校准");
    assert.equal(state.renderCount, 0, "refreshFp 不得代替渲染");
    assert.equal(state.markReadCalls.length, 0, "未渲染不得推进已读");
    assert.equal(state.currentDomain, "old-domain");
    assert.equal(state.syncDirty, true, "refreshFp 必须留下待重画标记");
    assert.equal(state.redrawPending, true);

    const poll = run("syncCurrentSession()");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({ messages: msgsWithBg, updated_at: "read-3" }));
    await poll;
    assert.equal(state.renderCount, 1);
    assert.equal(state.rendered.length, 3);
    assert.equal(state.rendered[2].content, "后台 t3");
    assert.equal(state.renderedFp, "3|t3");
    assert.equal(state.syncDirty, false);
    assert.equal(state.redrawPending, false);
    assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-3");
  }

  // B. 强制同步失败后紧接成功轮次收尾：syncAfterTurn 走强制重画而不是 refreshFp。
  {
    const { state, calls, run } = await makeSessionCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.currentDomain = "old-domain";

    const failForce = run("syncCurrentSession(true)");
    assert.equal(calls.length, 1);
    calls[0].deferred.reject(new Error("offline"));
    await failForce;
    assert.equal(state.renderedFp, "");
    assert.equal(state.redrawPending, true);
    assert.equal(state.syncDirty, false);

    const afterTurn = run("syncAfterTurn()");
    await tick();
    assert.equal(calls.length, 2, "待重画时收尾不得只发 refreshFp");
    assert.equal(calls[1].url, "/api/sessions/s1");
    calls[1].deferred.resolve(okJson({ messages: msgsWithBg, updated_at: "read-3" }));
    await afterTurn;
    assert.equal(state.renderCount, 1);
    assert.equal(state.rendered.length, 3);
    assert.equal(state.rendered[2].content, "后台 t3", "后台消息不能漏显");
    assert.equal(state.renderedFp, "3|t3");
    assert.equal(state.redrawPending, false);
  }
});

test("P2 强制同步重叠作废旧请求后不残留脏标记或重复重画", async () => {
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1" },
    { role: "assistant", content: "二", ts: "t2" },
  ];
  const newMsgs = oldMsgs.concat([{ role: "user", content: "三", ts: "t3" }]);

  // A. 较旧请求先返回被作废，较新请求成功后不再产生额外重画。
  {
    const { state, calls, run } = await makeSessionCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.syncDirty = true;

    const a = run("syncCurrentSession()"); // 消费 dirty 的旧 force A
    const b = run("syncCurrentSession(true)"); // 更新的 force B
    assert.equal(calls.length, 2);
    calls[0].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
    await a;
    assert.equal(state.renderCount, 0, "旧 force 被作废不得回写");
    assert.equal(state.redrawPending, true, "更新请求完成前重画意图保留");
    calls[1].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
    await b;
    assert.equal(state.renderCount, 1);
    assert.equal(state.renderedFp, "3|t3");
    assert.equal(state.syncDirty, false, "较新请求成功后脏标记不得残留");
    assert.equal(state.redrawPending, false, "较新请求成功后重画意图清除");

    const next = run("syncCurrentSession()");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
    await next;
    assert.equal(state.renderCount, 1, "不产生无限重复重画");
    assert.equal(state.syncDirty, false);
    assert.equal(state.redrawPending, false);
  }

  // B. 较新请求先成功，较旧请求迟到被作废，也不重新制造待重画/脏标记。
  {
    const { state, calls, run } = await makeSessionCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|t2";
    state.syncDirty = true;

    const a = run("syncCurrentSession()"); // 消费 dirty 的旧 force A
    const b = run("syncCurrentSession(true)"); // 更新的 force B
    assert.equal(calls.length, 2);
    calls[1].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
    await b;
    assert.equal(state.renderCount, 1);
    assert.equal(state.renderedFp, "3|t3");
    assert.equal(state.syncDirty, false);
    assert.equal(state.redrawPending, false);
    assert.equal(state.markReadCalls.length, 1);

    calls[0].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-2" }));
    await a;
    assert.equal(state.renderCount, 1, "迟到旧请求不得回退渲染");
    assert.equal(state.renderedFp, "3|t3");
    assert.equal(state.syncDirty, false, "已成功渲染后不得再制造脏标记");
    assert.equal(state.redrawPending, false, "已成功渲染后不得再制造待重画");
    assert.equal(state.markReadCalls.length, 1);

    const next = run("syncCurrentSession()");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
    await next;
    assert.equal(state.renderCount, 1, "不产生无限重复重画");
    assert.equal(state.syncDirty, false);
    assert.equal(state.redrawPending, false);
  }
});

test("P3 重复文本气泡按捕获时同签名数量消歧，未落盘或混入同文 IM 时回退末尾", async () => {
  // A/B. 历史已有同文 old-q；本轮又发 old-q：未落盘时歧义回退末尾；落盘后重绘重新锚定到第二条。
  {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|old";
    state.filters.prompt = true;
    run('renderHistory([{ role: "user", content: "old-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
    state.inputEl.value = "old-q";
    state.sseQueue.push([
      { type: "prompt", prompt: { messages: [{ role: "user", content: "old-q" }] } },
      { type: "delta", content: "new-a" },
      { type: "done" },
    ]);
    const sendP = run('sendMessageNow("s1")');
    await run("syncCurrentSession()");
    assert.equal(state.syncDirty, true);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1");
    const promptNode = state.messagesEl.querySelectorAll(".prompt-block")[0];
    assert.ok(promptNode);

    // 新消息尚未落盘：历史里只有旧 old-q，同签名条数与捕获时（2 条）不一致。
    calls[1].deferred.resolve(okJson({
      messages: [
        { role: "user", content: "old-q", ts: "t1" },
        { role: "assistant", content: "old-a", ts: "t2" },
      ],
      updated_at: "read-2",
    }));
    await sendP;
    let kids = state.messagesEl.children;
    const oldIdx = kids.findIndex(
      (n) => n.classList && n.classList.contains("user") && domText(n).includes("old-q"),
    );
    assert.equal(kids.indexOf(promptNode) === oldIdx + 1, false, "未落盘不得挂到旧同文用户消息下");
    assert.equal(kids[kids.length - 1], promptNode, "同文未落盘歧义回退末尾");

    // 新 old-q 随后落盘：下一次强制重绘按首次记录的 beforeSame 定位到第二条 old-q。
    const again = run("syncCurrentSession(true)");
    assert.equal(calls.length, 3);
    calls[2].deferred.resolve(okJson({
      messages: [
        { role: "user", content: "old-q", ts: "t1" },
        { role: "assistant", content: "old-a", ts: "t2" },
        { role: "user", content: "old-q", ts: "t3" },
        { role: "assistant", content: "new-a", ts: "t4" },
      ],
      updated_at: "read-4",
    }));
    await again;
    kids = state.messagesEl.children;
    const sameUsers = state.messagesEl.querySelectorAll(".msg.user")
      .filter((u) => domText(u).includes("old-q"));
    assert.equal(sameUsers.length, 2);
    const newUserIdx = kids.indexOf(sameUsers[1]);
    const newAssistantIdx = kids.findIndex(
      (n) => n.classList && n.classList.contains("assistant") && domText(n).includes("new-a"),
    );
    assert.equal(kids.indexOf(promptNode), newUserIdx + 1, "落盘后应锚定到本轮（第二条）old-q 之后");
    assert.equal(kids.indexOf(promptNode) < newAssistantIdx, true);
  }

  // C. 本轮 same 落盘后 IM 又发同文 same：同签名条数多于捕获预期，歧义回退末尾且不挂 IM 下。
  {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "2|old";
    state.filters.prompt = true;
    run('renderHistory([{ role: "user", content: "other-q", ts: "t1" }, { role: "assistant", content: "old-a", ts: "t2" }])');
    state.inputEl.value = "same";
    state.sseQueue.push([
      { type: "prompt", prompt: { messages: [{ role: "user", content: "same" }] } },
      { type: "delta", content: "a1" },
      { type: "done" },
    ]);
    const sendP = run('sendMessageNow("s1")');
    await run("syncCurrentSession()");
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    const promptNode = state.messagesEl.querySelectorAll(".prompt-block")[0];
    assert.ok(promptNode);
    calls[1].deferred.resolve(okJson({
      messages: [
        { role: "user", content: "same", ts: "t3" },
        { role: "assistant", content: "a1", ts: "t4" },
        { role: "user", content: "same", ts: "t5" },
        { role: "assistant", content: "a2", ts: "t6" },
      ],
      updated_at: "read-6",
    }));
    await sendP;
    const kids = state.messagesEl.children;
    const sameUserIdxs = [];
    for (let i = 0; i < kids.length; i++) {
      const n = kids[i];
      if (n.classList && n.classList.contains("user") && domText(n).includes("same")) {
        sameUserIdxs.push(i);
      }
    }
    assert.equal(sameUserIdxs.length, 2);
    const promptIdx = kids.indexOf(promptNode);
    assert.equal(promptIdx === sameUserIdxs[0] + 1, false, "不得挂到第一条同文消息下");
    assert.equal(promptIdx === sameUserIdxs[1] + 1, false, "不得挂到后续 IM 同文用户消息下");
    assert.equal(kids[kids.length - 1], promptNode, "同签名条数超出捕获预期时歧义回退末尾");
  }
});

test("P3 失败残留乐观气泡不计入 beforeSame，重发同文后提示词块仍紧跟本轮消息", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.filters.prompt = true;

  // 首轮：可重试错误 retry_of=""，refreshFp 不重绘，DOM 留下乐观 dup 气泡与旧提示词块。
  state.inputEl.value = "dup";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "dup" }], n: 1 } },
    { type: "error", retryable: true, error: "boom-first", retry_of: "" },
  ]);
  const first = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: [], updated_at: "" }));
  await first;
  await flush();
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 1, "首轮失败后乐观气泡仍在");
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1, "首轮旧提示词块仍在");
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1);

  // 用户忽略重试，直接再次发送同文本 dup。
  state.inputEl.value = "dup";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "dup" }], n: 2 } },
    { type: "delta", content: "new-a" },
    { type: "done" },
  ]);
  const second = run('sendMessageNow("s1")');
  assert.equal(calls.length, 3, "第二次发送发起 /api/chat");
  assert.equal(calls[2].url, "/api/chat");
  assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 0, "开始新发送清除旧重试入口");
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 2, "上一轮残留的乐观气泡仍在 DOM");

  calls[2].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 4);
  assert.equal(calls[3].url, "/api/sessions/s1");
  const beforeRedrawPrompts = state.messagesEl.querySelectorAll(".prompt-block");
  const promptNode = beforeRedrawPrompts[beforeRedrawPrompts.length - 1];
  assert.ok(promptNode, "第二轮提示词块已创建");

  calls[3].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "dup", ts: "t1" },
      { role: "assistant", content: "new-a", ts: "t2" },
    ],
    updated_at: "read-2",
  }));
  await second;
  const prompts = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(prompts.length, 1, "重绘后只保留本轮提示词块");
  assert.equal(prompts[0], promptNode);
  assertPromptAfterUser(state.messagesEl, "dup", [promptNode], "new-a");
  const kids = state.messagesEl.children;
  assert.equal(kids.indexOf(promptNode) === kids.length - 1, false, "提示词块不得退化到末尾");
});

test("P2 普通轮询单请求在途并合并后续刷新，慢请求完成后真实渲染且不重复重画", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const newMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
    { role: "user", content: "后台新消息", ts: "t3", tag: "new-domain" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  // 慢轮询 A 在途：期间连续到达的 5 秒轮询只能合并，不得新开请求把 A 作废。
  const slow = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const seqAfterFirst = state.syncReqSeq;
  await run("syncCurrentSession()");
  await run("syncCurrentSession()");
  assert.equal(calls.length, 1, "在途期间普通轮询不得新开请求");
  assert.equal(state.syncReqSeq, seqAfterFirst, "合并等待不得推进请求代际");
  assert.equal(state.syncQueued, true, "合并的刷新必须被记下");

  // A 超过 5 秒才返回：仍必须真实渲染，不能被后续轮询反复作废而饿死。
  calls[0].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
  await slow;
  assert.equal(state.renderCount, 1, "慢普通轮询必须真实渲染");
  assert.equal(state.rendered.length, 3);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");

  // 合并的刷新在 A 结束后自动补发一次。
  assert.equal(calls.length, 2, "在途结束后应补发一次合并刷新");
  assert.equal(calls[1].url, "/api/sessions/s1");
  assert.equal(state.syncQueued, false);
  calls[1].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
  await flush();
  assert.equal(state.renderCount, 1, "指纹相同补发刷新不重复重画");
  assert.equal(calls.length, 2, "补发后不得无限续发");
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.syncQueued, false);
});

test("P2 强制同步在途时普通轮询合并等待，不重复发请求且结束后只补发一次", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const msgs = [
    { role: "user", content: "一", ts: "t1" },
    { role: "assistant", content: "二", ts: "t2" },
    { role: "assistant", content: "后台", ts: "t3", tag: "new-domain" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";
  state.syncDirty = true;

  // 收尾强制同步 A 消费 dirty 发出。
  const forceA = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, true);

  // A 在途时普通轮询到达：合并等待，不再新开请求作废 A。
  await run("syncCurrentSession()");
  await run("syncCurrentSession()");
  assert.equal(calls.length, 1, "强制在途时普通轮询只合并，不新开请求");
  assert.equal(state.syncQueued, true);

  calls[0].deferred.resolve(okJson({ messages: msgs, updated_at: "read-3" }));
  await forceA;
  assert.equal(state.renderCount, 1, "强制同步必须真实渲染");
  assert.equal(state.rendered.length, 3);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.redrawPending, false);
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(calls.length, 2, "合并的刷新在强制结束后补发一次");
  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "read-3" }));
  await flush();
  assert.equal(state.renderCount, 1, "补发刷新指纹相同不重复重画");
  assert.equal(state.syncQueued, false);
  assert.equal(state.syncDirty, false);
  assert.equal(calls.length, 2);
});

test("P2 显式强制同步优先：可作废在途普通轮询，迟到旧快照不回退新渲染", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
  ];
  const newMsgs = oldMsgs.concat([
    { role: "user", content: "三", ts: "t3", tag: "new-domain" },
  ]);
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const forced = run("syncCurrentSession(true)");
  assert.equal(calls.length, 2, "显式强制同步可与在途普通轮询并发并作废它");

  calls[1].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
  await forced;
  assert.equal(state.renderCount, 1);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");

  calls[0].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-2" }));
  await poll;
  assert.equal(state.renderCount, 1, "迟到旧普通轮询不得回退渲染");
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, false);
  assert.equal(calls.length, 2, "作废旧请求后不得补发多余请求");
});

test("P2 切会话后旧会话在途请求不阻挡新会话同步也不串状态", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const s1Msgs = [{ role: "user", content: "old", ts: "o1", tag: "old-domain" }];
  const s2Msgs = [{ role: "user", content: "s2", ts: "u1", tag: "s2-domain" }];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "1|o1";
  state.currentDomain = "old-domain";

  const oldSync = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");

  // 切到 s2（selectSession 提交时清空合并意图并推进 sessionEpoch）。
  state.currentSession = "s2";
  state.sessionEpoch = 3;
  state.renderedFp = "";
  state.currentDomain = "";
  state.syncQueued = false;
  const newSync = run("syncCurrentSession()");
  assert.equal(calls.length, 2, "旧会话在途请求不得阻挡新会话同步");
  assert.equal(calls[1].url, "/api/sessions/s2");

  calls[1].deferred.resolve(okJson({ messages: s2Msgs, updated_at: "read-s2" }));
  await newSync;
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 1);
  assert.equal(state.renderedFp, "1|u1");
  assert.equal(state.currentDomain, "s2-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-s2");

  // 旧会话请求迟到：不得覆盖 s2 的渲染/指纹/已读，也不得补发刷新。
  calls[0].deferred.resolve(okJson({ messages: s1Msgs, updated_at: "read-old" }));
  await oldSync;
  await flush();
  assert.equal(state.renderCount, 1, "旧会话迟到响应不得重画");
  assert.equal(state.renderedFp, "1|u1");
  assert.equal(state.currentDomain, "s2-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls.some((c) => c.mark === "read-old"), false);
  assert.equal(state.syncDirty, false);
  assert.equal(calls.length, 2, "旧会话请求结束不得给新会话补发刷新");
});

test("P2 refreshFp 与普通同步竞争：refreshFp 先返回不得抢先校准，普通同步必须真实渲染 4 条", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const msgs = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "a1", ts: "t2" },
    { role: "user", content: "bg", ts: "t3" },
    { role: "assistant", content: "a2", ts: "t4", tag: "new-domain" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  // 发送成功收尾先发 refreshFp（calls[0]），随后 handleTurn 发起普通同步（calls[1]）。
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 1);
  const sync = run("syncCurrentSession()");
  assert.equal(calls.length, 2, "普通同步不得被在途 refreshFp 阻断");
  assert.equal(calls[1].url, "/api/sessions/s1");

  // refreshFp 先返回含 4 条历史的快照：必须被丢弃，不得校准指纹/已读/域。
  calls[0].deferred.resolve(okJson({ messages: msgs, updated_at: "read-4" }));
  await refresh;
  assert.equal(state.renderedFp, "2|t2", "refreshFp 不得抢先校准指纹");
  assert.equal(state.renderCount, 0, "refreshFp 不得代替渲染");
  assert.equal(state.markReadCalls.length, 0, "refreshFp 不得提前推进已读");
  assert.equal(state.currentDomain, "old-domain");

  // 普通同步返回：必须真实渲染 4 条并把已读推到最后。
  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "read-4" }));
  await sync;
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 4);
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-4");

  // 之后普通轮询指纹一致，不重复重画。
  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 3);
  calls[2].deferred.resolve(okJson({ messages: msgs, updated_at: "read-4" }));
  await next;
  assert.equal(state.renderCount, 1, "指纹一致不重复重画");
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-4");
});

test("P2 普通同步在途时后发的 refreshFp 先返回不得抢先校准，同步返回后真实渲染 4 条", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const msgs = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "a1", ts: "t2" },
    { role: "user", content: "bg", ts: "t3" },
    { role: "assistant", content: "a2", ts: "t4", tag: "new-domain" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  const sync = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 2);

  // refreshFp 后发却先返回：此时仍有有效同步在途，不得抢先写回。
  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "read-4" }));
  await refresh;
  assert.equal(state.renderedFp, "2|t2", "在途同步期间 refreshFp 不得校准指纹");
  assert.equal(state.renderCount, 0);
  assert.equal(state.markReadCalls.length, 0, "已读不得提前推进");
  assert.equal(state.currentDomain, "old-domain");

  calls[0].deferred.resolve(okJson({ messages: msgs, updated_at: "read-4" }));
  await sync;
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 4);
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-4");
  assert.equal(calls.length, 2, "同步结束后不产生额外请求");
});

test("P3 连续两轮成功发送相同文本，第一轮乐观气泡补历史标记后提示词块仍紧跟第二轮消息", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.filters.prompt = true;
  run("renderHistory([])");
  const clearsBefore = state.clearCount;

  // 第一轮：成功走 refreshFp 轻量校准，不重画，乐观气泡留在 DOM。
  state.inputEl.value = "again";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "again" }], n: 1 } },
    { type: "delta", content: "answer1" },
    { type: "done" },
  ]);
  const send1 = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "again", ts: "t1" },
      { role: "assistant", content: "answer1", ts: "t2" },
    ],
    updated_at: "read-2",
  }));
  await flush();
  await send1;

  let users = state.messagesEl.querySelectorAll(".msg.user");
  assert.equal(users.length, 1, "第一轮只剩乐观气泡");
  assert.equal(state.clearCount, clearsBefore, "第一轮未触发历史重绘");
  assert.equal(users[0].dataset.fromHistory, "1", "落盘确认后乐观气泡必须补上历史来源标记");
  assert.equal(state.renderedFp, "2|t2");

  // 第二轮：发送同文本且期间轮询登记 dirty，收尾强制重绘完整历史。
  state.inputEl.value = "again";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "again" }], n: 2 } },
    { type: "delta", content: "answer2" },
    { type: "done" },
  ]);
  const send2 = run('sendMessageNow("s1")');
  assert.equal(calls.length, 3, "第二轮发送发起 /api/chat");
  assert.equal(calls[2].url, "/api/chat");
  await run("syncCurrentSession()");
  assert.equal(state.syncDirty, true);

  calls[2].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 4);
  assert.equal(calls[3].url, "/api/sessions/s1");
  const beforePrompts = state.messagesEl.querySelectorAll(".prompt-block");
  const promptNode = beforePrompts[beforePrompts.length - 1];
  assert.ok(promptNode, "第二轮提示词块已创建");
  assert.equal(promptNode.dataset.turn, "2");

  calls[3].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "again", ts: "t1" },
      { role: "assistant", content: "answer1", ts: "t2" },
      { role: "user", content: "again", ts: "t3" },
      { role: "assistant", content: "answer2", ts: "t4" },
    ],
    updated_at: "read-4",
  }));
  await send2;

  users = state.messagesEl.querySelectorAll(".msg.user");
  assert.equal(users.length, 2, "重绘后两轮同文用户气泡都在");
  assert.equal(users.every((u) => u.dataset && u.dataset.fromHistory === "1"), true,
    "历史重绘出的用户气泡都带来源标记");
  const prompts = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(prompts.length, 1, "重绘后只保留本轮提示词块");
  assert.equal(prompts[0], promptNode);
  const kids = state.messagesEl.children;
  const userIdx = kids
    .map((n, i) => (n.classList && n.classList.contains("user") ? i : -1))
    .filter((i) => i >= 0);
  const assistantIdx = kids
    .map((n, i) => (n.classList && n.classList.contains("assistant") ? i : -1))
    .filter((i) => i >= 0);
  assert.equal(userIdx.length, 2);
  assert.equal(assistantIdx.length, 2);
  const promptIdx = kids.indexOf(promptNode);
  assert.equal(promptIdx, userIdx[1] + 1, "提示词块必须紧跟第二轮同文用户消息");
  assert.equal(promptIdx < assistantIdx[1], true, "提示词块必须排在第二轮回复之前");
  assert.equal(promptIdx === kids.length - 1, false, "提示词块不得退化到末尾");
  assert.equal(state.syncDirty, false);
  assert.equal(state.renderedFp, "4|t4");
});

test("P3 被取代的陈旧在途请求不阻塞后续普通轮询，F2 完成后仍正常合并与补发", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
  ];
  const midMsgs = oldMsgs.concat([
    { role: "assistant", content: "后台 t3", ts: "t3", tag: "mid-domain" },
  ]);
  const finalMsgs = midMsgs.concat([
    { role: "user", content: "后台 t4", ts: "t4", tag: "new-domain" },
  ]);
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  // F1 慢普通轮询在途；F2 显式强制同步取代它并先完成渲染。
  const f1 = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const f2 = run("syncCurrentSession(true)");
  assert.equal(calls.length, 2);
  calls[1].deferred.resolve(okJson({ messages: midMsgs, updated_at: "read-3" }));
  await f2;
  assert.equal(state.renderCount, 1);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "mid-domain");

  // F1 仍挂起（未返回），但它已被取代：后续普通轮询必须能立刻发起新请求，
  // 不得被陈旧在途请求合并阻塞，更不能让轮询永久停摆。
  const p3 = run("syncCurrentSession()");
  assert.equal(calls.length, 3, "陈旧在途请求不得阻塞新的普通轮询");
  assert.equal(calls[2].url, "/api/sessions/s1");
  assert.equal(state.syncQueued, false, "新请求直接发出而非合并等待");
  // 在途期间的下一次普通轮询仍按新语义合并一次。
  await run("syncCurrentSession()");
  assert.equal(calls.length, 3);
  assert.equal(state.syncQueued, true);

  calls[2].deferred.resolve(okJson({ messages: finalMsgs, updated_at: "read-4" }));
  await p3;
  assert.equal(state.renderCount, 2);
  assert.equal(state.rendered.length, 4);
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls[state.markReadCalls.length - 1].mark, "read-4");
  // 合并的刷新在最新请求结束后补发一次。
  assert.equal(calls.length, 4, "合并的刷新应补发一次");
  calls[3].deferred.resolve(okJson({ messages: finalMsgs, updated_at: "read-4" }));
  await flush();
  assert.equal(state.renderCount, 2, "补发刷新指纹相同不重复重画");
  assert.equal(state.syncQueued, false);

  // F1 这时才返回旧快照：不得回退当前渲染，也不得额外补发/制造脏标记。
  calls[0].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-2" }));
  await f1;
  await flush();
  assert.equal(state.renderCount, 2, "迟到旧请求不得重画");
  assert.equal(state.renderedFp, "4|t4");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.some((c) => c.mark === "read-2"), false);
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, false);
  assert.equal(calls.length, 4, "迟到旧请求结束不得触发多余请求");
});

test("P3 切会话后旧会话在途请求返回不得作废新会话 refreshFp，迟到响应不写回", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "1|o1";
  state.filters.prompt = true;

  // s1 普通轮询在途。
  const oldSync = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");

  // 切到空会话 s2（selectSession 提交后的状态）。
  state.currentSession = "s2";
  state.sessionEpoch = 3;
  state.renderedFp = "0|";
  state.currentDomain = "";
  state.syncQueued = false;
  run("renderHistory([])");
  const clearsBefore = state.clearCount;

  // s2 发送成功且期间没有 dirty：收尾走 refreshFp 轻量校准。
  state.inputEl.value = "hi";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "hi" }], n: 1 } },
    { type: "delta", content: "reply" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s2")');
  assert.equal(calls.length, 2, "s2 发送发起 /api/chat");
  calls[1].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 3);
  assert.equal(calls[2].url, "/api/sessions/s2", "发送收尾走 refreshFp");

  // 旧会话请求这时迟到：丢弃且 finally 不得推进 fpEpoch 作废 s2 的 refreshFp。
  calls[0].deferred.resolve(okJson({
    messages: [{ role: "user", content: "old", ts: "o1", tag: "old-domain" }],
    updated_at: "read-old",
  }));
  await oldSync;
  await flush();
  assert.equal(state.syncDirty, false, "旧会话迟到请求不得制造脏标记");
  assert.equal(state.currentDomain, "", "旧会话迟到响应不得写回域");
  assert.equal(state.markReadCalls.length, 0, "旧会话迟到响应不得推进已读");

  // s2 的 refreshFp 此时返回：必须正常校准指纹与已读，否则下一次轮询会整区重绘。
  calls[2].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "hi", ts: "t1", tag: "s2-domain" },
      { role: "assistant", content: "reply", ts: "t2", tag: "s2-domain" },
    ],
    updated_at: "read-s2",
  }));
  await flush();
  await sendP;
  assert.equal(state.renderedFp, "2|t2", "新会话 refreshFp 必须正常校准指纹");
  assert.equal(state.currentDomain, "s2-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-s2");
  assert.equal(state.clearCount, clearsBefore, "refreshFp 轻量校准不得触发整区重绘");
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1,
    "调试提示词块必须保留");

  // 下一次普通轮询指纹一致，不重绘也不丢提示词块。
  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  assert.equal(calls[3].url, "/api/sessions/s2");
  calls[3].deferred.resolve(okJson({
    messages: [
      { role: "user", content: "hi", ts: "t1", tag: "s2-domain" },
      { role: "assistant", content: "reply", ts: "t2", tag: "s2-domain" },
    ],
    updated_at: "read-s2",
  }));
  await next;
  assert.equal(state.clearCount, clearsBefore, "指纹一致不得触发整区重绘");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1,
    "提示词块在后续轮询后仍在");
  assert.equal(state.markReadCalls.some((c) => c.mark === "read-old"), false);
});

test("P3 旧会话挂起的强制同步不得阻断新会话 refreshFp，迟到返回不写回也不推进 fpEpoch", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const s1Msgs = [
    { role: "user", content: "old", ts: "o1", tag: "old-domain" },
    { role: "assistant", content: "old-a", ts: "o2", tag: "old-domain" },
  ];
  const s2Msgs = [
    { role: "user", content: "hi", ts: "t1", tag: "s2-domain" },
    { role: "assistant", content: "reply", ts: "t2", tag: "s2-domain" },
  ];
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|o2";
  state.currentDomain = "old-domain";

  // 旧会话 s1 发出强制同步并一直挂起（forceSyncActive=1）。
  const oldForce = run("syncCurrentSession(true)");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");
  assert.equal(state.forceSyncActive, 1);
  assert.equal(state.renderedFp, "");

  // 切到新会话 s2（selectSession 提交后的状态）。
  state.currentSession = "s2";
  state.sessionEpoch = 3;
  state.renderedFp = "0|";
  state.currentDomain = "";
  state.syncDirty = false;
  state.syncQueued = false;
  state.redrawPending = false;
  // s2 已上屏的气泡与 refreshFp 将返回的历史一致。
  seedSyncBubbles(state.messagesEl, [
    { role: "user", text: "hi" },
    { role: "assistant", text: "reply" },
  ]);

  // 新会话发送收尾走 refreshFp，且它在旧会话强制请求仍挂起时就先返回：
  // 不能被陈旧请求的 forceSyncActive 阻断，否则指纹/已读停在旧值。
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/sessions/s2");
  calls[1].deferred.resolve(okJson({ messages: s2Msgs, updated_at: "read-s2" }));
  await refresh;
  await flush();
  assert.equal(state.renderedFp, "2|t2", "陈旧强制请求不得阻断新会话 refreshFp 校准指纹");
  assert.equal(state.currentDomain, "s2-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-s2");
  assert.equal(state.renderCount, 0, "refreshFp 轻量校准不得触发整区重绘");

  // 旧会话强制请求这时才迟到返回：不得写回新会话状态，也不得推进 fpEpoch。
  const epochAfterRefresh = state.fpEpoch;
  calls[0].deferred.resolve(okJson({ messages: s1Msgs, updated_at: "read-old" }));
  await oldForce;
  await flush();
  assert.equal(state.forceSyncActive, 0);
  assert.equal(state.fpEpoch, epochAfterRefresh, "迟到旧会话请求不得推进 fpEpoch");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.currentDomain, "s2-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls.some((c) => c.mark === "read-old"), false);
  assert.equal(state.renderCount, 0);
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, false);
});

test("P3 被取代的旧强制请求迟到完成不得推进 fpEpoch 作废 refreshFp 或触发额外重绘", async () => {
  const { state, calls, run } = await makeSessionCtx();
  const oldMsgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
  ];
  const newMsgs = oldMsgs.concat([
    { role: "assistant", content: "后台 t3", ts: "t3", tag: "new-domain" },
  ]);
  const calMsgs = newMsgs.map((m, i) => (i === newMsgs.length - 1
    ? { ...m, ts: "t3-cal", tag: "cal-domain" }
    : m));
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  // 同会话 F1、F2 均为强制同步，F2 较新且先成功渲染。
  const f1 = run("syncCurrentSession(true)");
  const f2 = run("syncCurrentSession(true)");
  assert.equal(calls.length, 2);
  assert.equal(calls[0].url, "/api/sessions/s1");
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: newMsgs, updated_at: "read-3" }));
  await f2;
  assert.equal(state.renderCount, 1);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  // F2 强制渲染出的三条气泡已上屏，后续 refreshFp 只做与之一致快照的校准。
  seedSyncBubbles(state.messagesEl, [
    { role: "user", text: "一" },
    { role: "assistant", text: "二" },
    { role: "assistant", text: "后台 t3" },
  ]);

  // 随后启动 refreshFp；它在 F1 迟到完成之后才返回。
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 3);
  assert.equal(calls[2].url, "/api/sessions/s1");
  const epochBeforeF1 = state.fpEpoch;

  // F1 迟到完成：reqGen 已被 F2 取代，不得推进 fpEpoch 作废在途的 refreshFp。
  calls[0].deferred.resolve(okJson({ messages: oldMsgs, updated_at: "read-2" }));
  await f1;
  await flush();
  assert.equal(state.fpEpoch, epochBeforeF1, "被取代的旧请求不得推进 fpEpoch");
  assert.equal(state.renderCount, 1, "迟到旧请求不得重画");
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);

  // refreshFp 此时返回：必须正常完成指纹/已读/域校准。
  calls[2].deferred.resolve(okJson({ messages: calMsgs, updated_at: "read-cal" }));
  await refresh;
  await flush();
  assert.equal(state.renderedFp, "3|t3-cal", "refreshFp 必须正常校准指纹");
  assert.equal(state.currentDomain, "cal-domain", "refreshFp 必须正常更新域");
  assert.equal(state.markReadCalls.length, 2);
  assert.equal(state.markReadCalls[1].mark, "read-cal");
  assert.equal(state.renderCount, 1, "refreshFp 不得触发整区重绘");

  // 下一次普通轮询指纹一致：不得因被作废的旧请求触发额外整区重绘。
  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  assert.equal(calls[3].url, "/api/sessions/s1");
  calls[3].deferred.resolve(okJson({ messages: calMsgs, updated_at: "read-cal" }));
  await next;
  assert.equal(state.renderCount, 1, "指纹一致不得触发额外整区重绘");
  assert.equal(state.renderedFp, "3|t3-cal");
  assert.equal(state.syncDirty, false);
});

test("P2 后台消息先落盘时 refreshFp 不得把未上屏历史校准为已读，必须强制重画补齐", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "hi";
  state.sseQueue.push([{ type: "delta", content: "回复" }, { type: "done" }]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  await sendP;
  await flush();
  assert.equal(calls.length, 2);
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2, "DOM 只显示本地两条");

  const history4 = [
    { role: "user", content: "bg-q", ts: "b1" },
    { role: "assistant", content: "bg-a", ts: "b2" },
    { role: "user", content: "hi", ts: "t3" },
    { role: "assistant", content: "回复", ts: "t4" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history4, updated_at: "read-4" }));
  await flush();
  // 历史含两条未上屏消息：refreshFp 不得推进已读/指纹，改为立即触发强制重画。
  assert.equal(state.markReadCalls.length, 0, "未渲染的后台消息不得提前推进已读");
  assert.notEqual(state.renderedFp, "4|t4", "不得把未展示快照当成已显示指纹");
  assert.equal(calls.length, 3, "不一致时必须立刻触发强制重画");
  assert.equal(calls[2].url, "/api/sessions/s1");
  assert.equal(state.redrawPending, true);
  assert.equal(state.renderedFp, "");
  assert.equal(state.clearCount, clearsBefore, "请求返回前不得先整区重画");
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2);

  calls[2].deferred.resolve(okJson({ messages: history4, updated_at: "read-4" }));
  await until(() => state.renderedFp === "4|t4");
  assert.equal(state.redrawPending, false);
  assert.equal(state.clearCount, clearsBefore + 1, "强制重画一次补齐后台消息");
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 4);
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 2);
  assert.equal(domText(state.messagesEl).includes("bg-q"), true);
  assert.equal(domText(state.messagesEl).includes("bg-a"), true);
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-4");

  // 后台通知迟到触发普通同步：指纹一致不得再重画，也不能漏掉后台消息。
  run('handleTurn({ session_id: "s1", ts: "t4" })');
  assert.equal(calls.length, 4, "后台通知应触发普通同步");
  assert.equal(calls[3].url, "/api/sessions/s1");
  calls[3].deferred.resolve(okJson({ messages: history4, updated_at: "read-4" }));
  await flush();
  await flush();
  assert.equal(state.clearCount, clearsBefore + 1, "指纹一致不再整区重绘");
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 4, "后台消息不得永久漏显");
  assert.equal(state.messagesEl.querySelectorAll(".msg.user").length, 2);
  assert.equal(domText(state.messagesEl).includes("bg-q"), true);
  assert.equal(domText(state.messagesEl).includes("bg-a"), true);
  assert.equal(state.renderedFp, "4|t4");
});

test("P2 refreshFp 可见块一致性比对按顺序对齐多段助手气泡并忽略纯 UI 节点", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.filters.prompt = true;
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "ask";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "ask" }] } },
    { type: "thinking", content: "想一想" },
    { type: "delta", content: "第一段" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "read_file", tool_args: {} },
    { type: "tool_result", tool_call_id: "t1", tool_result: "ok" },
    { type: "delta", content: "第二段" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  await sendP;
  await flush();
  assert.equal(calls.length, 2);

  const historyMsgs = [
    { role: "user", content: "ask", ts: "t1" },
    {
      role: "assistant",
      content: "第一段",
      reasoning_content: "想一想",
      tool_calls: [{ id: "t1", name: "read_file", arguments: "{}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "ok", ts: "t2a" },
    { role: "assistant", content: "第二段", ts: "t3" },
  ];
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-3" }));
  await until(() => state.renderedFp === "4|t3");
  assert.equal(state.clearCount, clearsBefore, "可见块按顺序一致且纯 UI 提示词块被忽略，不应误判为不一致");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  assert.equal(state.messagesEl.querySelectorAll(".prompt-block").length, 1, "提示词块保留");
  assert.equal(state.messagesEl.querySelectorAll(".msg.assistant").length, 2, "多段助手气泡按顺序保留");
  assert.equal(calls.length, 2, "不得触发额外强制重画");
});

test("P2 sameBubbleSig 逐字段区分块类型、文本、图片数、附件名与顺序及工具字段", async () => {
  const { run } = await makeSessionCtx();
  const same = (a, b) => run(`sameBubbleSig(${JSON.stringify(a)}, ${JSON.stringify(b)})`);
  const base = {
    kind: "user",
    text: "x",
    images: 1,
    files: ["a.txt", "b.txt"],
    toolName: "",
    toolArgs: "",
    toolResult: null,
  };
  assert.equal(same(base, { ...base }), true, "完全一致应判相同");
  assert.equal(same(base, { ...base, kind: "assistant" }), false, "块类型不同");
  assert.equal(same(base, { ...base, text: "y" }), false, "文本不同");
  assert.equal(same(base, { ...base, images: 2 }), false, "图片数不同");
  assert.equal(same(base, { ...base, files: ["a.txt", "c.txt"] }), false, "附件名不同");
  assert.equal(same(base, { ...base, files: ["b.txt", "a.txt"] }), false, "附件顺序不同");
  assert.equal(same(base, { ...base, files: ["a.txt"] }), false, "附件数量不同");
  const tool = {
    kind: "tool",
    text: "",
    images: 0,
    files: [],
    toolName: "read_file",
    toolArgs: "{\"a\":1}",
    toolResult: "ok",
  };
  assert.equal(same(tool, { ...tool }), true);
  assert.equal(same(tool, { ...tool, toolName: "write_file" }), false, "工具名不同");
  assert.equal(same(tool, { ...tool, toolArgs: "{\"a\":2}" }), false, "工具参数不同");
  assert.equal(same(tool, { ...tool, toolResult: "fail" }), false, "工具结果不同");
  assert.equal(same(tool, { ...tool, toolResult: null }), false, "运行中与已返回必须区分");
  assert.equal(same(tool, { ...tool, toolResult: "" }), false, "空结果与运行中必须区分");
});

test("P2 historyMatchesDom 对可见块数量相同但文本、图片、附件或顺序不同判不一致", async () => {
  const { state, run } = await makeComboCtx();
  state.currentSession = "s1";
  const base = [
    {
      role: "user",
      content: "问",
      images: [{ name: "u1.png" }],
      files: [{ name: "a.txt" }, { name: "b.txt" }],
      ts: "t1",
    },
    { role: "assistant", content: "一", ts: "t2" },
    { role: "assistant", content: "二", ts: "t3" },
  ];
  run(`renderHistory(${JSON.stringify(base)})`);
  assert.equal(run(`historyMatchesDom(${JSON.stringify(base)})`), true, "同内容同顺序应判一致");
  // 逐项构造同数量的变体：必须靠字段/顺序比较识别，而不是只看长度。
  const textDiff = JSON.parse(JSON.stringify(base));
  textDiff[1].content = "改";
  assert.equal(run(`historyMatchesDom(${JSON.stringify(textDiff)})`), false, "气泡文本不同");
  const imgDiff = JSON.parse(JSON.stringify(base));
  imgDiff[1].media = [{ name: "m.png" }];
  assert.equal(run(`historyMatchesDom(${JSON.stringify(imgDiff)})`), false, "助手图片数不同");
  const userImgDiff = JSON.parse(JSON.stringify(base));
  userImgDiff[0].images = [];
  assert.equal(run(`historyMatchesDom(${JSON.stringify(userImgDiff)})`), false, "用户图片数不同");
  const fileDiff = JSON.parse(JSON.stringify(base));
  fileDiff[0].files = [{ name: "a.txt" }, { name: "c.txt" }];
  assert.equal(run(`historyMatchesDom(${JSON.stringify(fileDiff)})`), false, "附件名不同");
  const orderDiff = [base[0], base[2], base[1]];
  assert.equal(run(`historyMatchesDom(${JSON.stringify(orderDiff)})`), false, "气泡顺序不同");
});

test("P2 非气泡可见历史块变化触发强制重画，完全一致时轻量校准", async () => {
  const baseline = [
    { kind: "summary", content: "摘要", media: [{ name: "sum.png" }], audio: [{ name: "v.mp3", stored: "sum-v.mp3" }], files: [{ name: "sum.txt" }], ts: "t0" },
    { kind: "notice", role: "system", content: "注记", ts: "t0a" },
    { kind: "ephemeral", role: "user", content: "后台唤醒", origin: "cron", ts: "t0b" },
    { role: "user", content: "心跳", origin: "heartbeat", ts: "t0c" },
    {
      role: "user",
      content: "问",
      images: [{ name: "u.png" }],
      files: [{ name: "a.txt" }, { name: "b.txt" }],
      ts: "t1",
    },
    {
      role: "assistant",
      content: "答",
      reasoning_content: "想",
      media: [{ name: "m.png" }],
      tool_calls: [{ id: "c1", name: "read_file", arguments: "{\"a\":1}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "c1", content: "ok", ts: "t2a" },
    { role: "assistant", content: "后续", ts: "t3" },
  ];
  const fp = "8|t3";
  const make = async (mutate) => {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.currentDomain = "old-domain";
    run(`renderHistory(${JSON.stringify(baseline)})`);
    assert.equal(run(`historyMatchesDom(${JSON.stringify(baseline)})`), true, "基准历史应与重绘出的 DOM 逐块一致");
    state.renderedFp = fp;
    state.redrawPending = false;
    const clearsBefore = state.clearCount;
    const p = run("refreshFp()");
    assert.equal(calls.length, 1);
    assert.equal(calls[0].url, "/api/sessions/s1");
    const next = mutate ? mutate(baseline) : baseline;
    calls[0].deferred.resolve(okJson({ messages: next, updated_at: "read-8" }));
    await p;
    await flush();
    return { state, calls, run, clearsBefore, next };
  };

  // 完全一致：只校准指纹/已读/域，不重画。
  {
    const { state, calls, clearsBefore } = await make(null);
    assert.equal(calls.length, 1, "一致时不得追加强制同步请求");
    assert.equal(state.clearCount, clearsBefore, "一致时不得整区重画");
    assert.equal(state.messagesEl.querySelectorAll(".chat-audio").length, 1, "摘要上的语音播放器应已渲染在摘要块里");
    assert.equal(state.renderedFp, fp);
    assert.equal(state.redrawPending, false);
    assert.equal(state.markReadCalls.length, 1);
    assert.equal(state.markReadCalls[0].mark, "read-8");
    assert.equal(state.currentDomain, "");
  }

  const cases = [
    ["摘要内容", (msgs) => msgs.map((m, i) => (i === 0 ? { ...m, content: "新摘要" } : m))],
    ["摘要图片", (msgs) => msgs.map((m, i) => (i === 0 ? { ...m, media: [] } : m))],
    ["摘要语音", (msgs) => msgs.map((m, i) => (i === 0 ? { ...m, audio: [] } : m))],
    ["摘要附件", (msgs) => msgs.map((m, i) => (i === 0 ? { ...m, files: [{ name: "x.txt" }] } : m))],
    ["notice 文本", (msgs) => msgs.map((m, i) => (i === 1 ? { ...m, content: "新注记" } : m))],
    ["ephemeral 来源行", (msgs) => msgs.map((m, i) => (i === 2 ? { ...m, origin: "other" } : m))],
    ["heartbeat 来源行", (msgs) => msgs.filter((m, i) => i !== 3)],
    ["思考块", (msgs) => msgs.map((m, i) => (i === 5 ? { ...m, reasoning_content: "新想法" } : m))],
    ["助手图片", (msgs) => msgs.map((m, i) => (i === 5 ? { ...m, media: [] } : m))],
    ["工具参数", (msgs) => msgs.map((m, i) => (i === 5
      ? { ...m, tool_calls: [{ id: "c1", name: "read_file", arguments: "{\"a\":2}" }] } : m))],
    ["工具结果", (msgs) => msgs.map((m, i) => (i === 6 ? { ...m, content: "fail" } : m))],
    ["用户附件", (msgs) => msgs.map((m, i) => (i === 4 ? { ...m, files: [{ name: "a.txt" }, { name: "c.txt" }] } : m))],
    ["末尾追加 notice", (msgs) => msgs.concat([{ kind: "notice", role: "system", content: "追加", ts: "t4" }])],
  ];
  for (const [name, mutate] of cases) {
    const { state, calls, clearsBefore, next, run } = await make(mutate);
    assert.equal(state.markReadCalls.length, 0, name + ": 未上屏变化不得提前标成已读");
    assert.notEqual(state.renderedFp, fp, name + ": 不得校准成已显示指纹");
    assert.equal(calls.length, 2, name + ": 必须触发强制重画");
    assert.equal(calls[1].url, "/api/sessions/s1");
    assert.equal(state.redrawPending, true, name + ": 保留重画意图");
    assert.equal(state.renderedFp, "", name + ": 强制同步使指纹失效");
    assert.equal(state.currentDomain, "old-domain", name + ": 不一致不得提前写回域");
    assert.equal(state.clearCount, clearsBefore, name + ": 响应前不得重画");
    // 补齐强制重画：变化真正上屏后才推进已读与指纹。
    calls[1].deferred.resolve(okJson({ messages: next, updated_at: "read-8" }));
    await until(() => state.redrawPending === false && state.renderedFp !== "");
    assert.equal(state.clearCount, clearsBefore + 1, name + ": 强制重画一次");
    assert.equal(state.markReadCalls.length, 1, name + ": 渲染后才推进已读");
    assert.equal(state.markReadCalls[0].mark, "read-8");
    assert.equal(run(`historyMatchesDom(${JSON.stringify(next)})`), true, name + ": 重画后 DOM 应与历史一致");
  }
});

test("P2 发送收尾 refreshFp 遇历史末尾新增 notice 不得推进指纹与已读，必须强制重画补齐", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.currentDomain = "old-domain";
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "hi";
  state.sseQueue.push([{ type: "delta", content: "回复" }, { type: "done" }]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  await sendP;
  await flush();
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2);

  const history = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "回复", ts: "t2" },
    { kind: "notice", role: "system", content: "后台注记", ts: "t3" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await flush();
  assert.equal(state.markReadCalls.length, 0, "未上屏的 notice 不得提前标成已读");
  assert.notEqual(state.renderedFp, "3|t3", "不得把未展示快照当成已显示指纹");
  assert.equal(calls.length, 3, "存在未上屏可见块必须立刻触发强制重画");
  assert.equal(calls[2].url, "/api/sessions/s1");
  assert.equal(state.redrawPending, true);
  assert.equal(state.renderedFp, "");
  assert.equal(state.currentDomain, "old-domain", "不一致不得提前写回域");
  assert.equal(state.clearCount, clearsBefore, "响应返回前不得先整区重画");
  assert.equal(state.messagesEl.querySelectorAll(".msg").length, 2, "此时 DOM 尚未出现注记");

  calls[2].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await until(() => state.renderedFp === "3|t3");
  assert.equal(state.redrawPending, false);
  assert.equal(state.clearCount, clearsBefore + 1, "强制重画一次补齐注记");
  const sys = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(sys.length, 1);
  assert.equal(sys[0].dataset.kind, "notice");
  assert.equal(domText(sys[0]).includes("后台注记"), true, "后台注记必须显示在 DOM");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");

  // 后续普通轮询指纹一致不得重画，注记仍在。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 4);
  calls[3].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await poll;
  assert.equal(state.clearCount, clearsBefore + 1);
  assert.equal(domText(state.messagesEl).includes("后台注记"), true);
});

test("P3 流式媒体与后续正文归并为一个助手气泡，成功收尾走轻量 refreshFp 不整区重画", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "发张图";
  state.sseQueue.push([
    { type: "delta", content: "这就发" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
    { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
    { type: "media", media: [{ name: "pic.png" }] },
    { type: "delta", content: "给你了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "发张图", ts: "t1" },
    {
      role: "assistant",
      content: "这就发",
      tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
    { role: "assistant", content: "给你了", media: [{ name: "pic.png" }], ts: "t3" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "媒体+正文成功轮次不得追加强制同步请求");
  assert.equal(state.clearCount, clearsBefore, "媒体+正文成功轮次不得触发整区重画");
  assert.equal(state.renderedFp, "4|t3");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.equal(assistants.length, 2, "前段文本一条 + 媒体正文归并一条，不得拆成三条气泡");
  assert.equal(assistants[0].querySelectorAll(".chat-image").length, 0);
  assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1, "媒体图与后续正文在同一气泡");
  assert.equal(assistants[1].querySelector(".bubble")._rawText, "给你了");
  assert.equal(domText(assistants[1]).includes("给你了"), true);
});

test("P3 流式仅媒体轮次收尾落出图片气泡并轻量校准，不整区重画", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "画图";
  state.sseQueue.push([
    { type: "delta", content: "这就画" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
    { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
    { type: "media", media: [{ name: "only.png" }] },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "画图", ts: "t1" },
    {
      role: "assistant",
      content: "这就画",
      tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
    { role: "assistant", content: "", media: [{ name: "only.png" }], ts: "t3" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "仅媒体成功轮次不得追加强制同步请求");
  assert.equal(state.clearCount, clearsBefore, "仅媒体成功轮次不得触发整区重画");
  assert.equal(state.renderedFp, "4|t3");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.equal(assistants.length, 2);
  assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1);
  assert.equal(assistants[1].querySelector(".bubble")._rawText, "");
});

test("P2 同步响应体挂起时超时中止请求、释放在途并补发排队刷新，不永久停止轮询", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.syncTimeoutMs = 50;
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";
  state.syncDirty = true;
  const msgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
    { role: "assistant", content: "后台 t3", ts: "t3", tag: "new-domain" },
  ];
  const slow = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const ctrl = state.abortControllers[state.abortControllers.length - 1];
  assert.equal(calls[0].opts.signal, ctrl.signal, "同步请求必须携带可中止 signal");
  assert.equal(ctrl.signal.aborted, false);
  assert.equal(ctrl.abortCount, 0);
  assert.equal(state.vmTimers.pending.size, 1, "请求头阶段登记超时定时器");
  assert.equal(state.syncDirty, false);
  assert.equal(state.redrawPending, true);
  assert.equal(state.forceSyncActive, 1);
  // 挂起期间普通轮询只能合并排队，不再新开请求。
  await run("syncCurrentSession()");
  await run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  assert.equal(state.syncQueued, true);

  // 响应头到达但响应体永不返回：超时必须覆盖 res.json() 阶段。
  calls[0].deferred.resolve({ ok: true, status: 200, json: () => new Promise(() => {}) });
  await flush();
  assert.equal(state.vmTimers.pending.size, 1, "响应头阶段定时器结束后为响应体阶段登记新定时器");
  assert.equal(state.vmTimers.fire(), true, "手工触发超时回调");
  await slow;
  assert.equal(ctrl.signal.aborted, true, "超时必须中止底层请求");
  assert.equal(ctrl.abortCount, 1);
  assert.equal(state.syncReqSeq, 2, "超时后自动补发一次合并的刷新");
  assert.equal(state.syncQueued, false);
  assert.equal(state.forceSyncActive, 1, "在途计数只属于补发的新请求");
  assert.equal(state.activeSyncReqs.size, 1, "挂起请求的在途登记必须释放");
  assert.equal(state.vmTimers.pending.size, 1, "补发请求登记自己的超时定时器");
  const ctrl2 = state.abortControllers[state.abortControllers.length - 1];
  assert.notEqual(ctrl2, ctrl);
  assert.equal(calls[1].opts.signal, ctrl2.signal);
  assert.equal(state.redrawPending, true, "失败后重画意图保留");
  assert.equal(state.syncDirty, false, "恢复的待同步已被补发请求消费");
  assert.equal(calls.length, 2, "只补发一次，不产生请求风暴");
  assert.equal(calls[1].url, "/api/sessions/s1");

  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "read-3" }));
  await until(() => state.renderCount === 1);
  assert.equal(state.rendered.length, 3);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);
  assert.equal(state.forceSyncActive, 0);
  assert.equal(state.vmTimers.pending.size, 0, "渲染完成后定时器全部清理");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  assert.equal(calls.length, 2, "渲染后不再续发请求");
});

test("P2 同步请求头挂起时超时中止请求并释放在途，后续普通轮询可继续刷新", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.syncTimeoutMs = 50;
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  const slow = run("syncCurrentSession()");
  assert.equal(calls.length, 1);
  const ctrl = state.abortControllers[state.abortControllers.length - 1];
  assert.equal(calls[0].opts.signal, ctrl.signal, "同步请求必须携带可中止 signal");
  assert.equal(ctrl.signal.aborted, false);
  assert.equal(state.vmTimers.pending.size, 1);
  assert.equal(state.vmTimers.fire(), true);
  // fetch 本身一直不返回：超时后必须按失败收束并释放登记。
  await slow;
  assert.equal(ctrl.signal.aborted, true, "超时必须中止底层请求");
  assert.equal(ctrl.abortCount, 1);
  assert.equal(state.vmTimers.pending.size, 0, "超时定时器已清理");
  assert.equal(state.forceSyncActive, 0);
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);
  assert.equal(state.activeSyncReqs.size, 0, "超时后必须释放在途登记");
  assert.equal(state.renderedFp, "2|t2", "普通同步超时不得破坏已对齐指纹");

  // 后续普通轮询不能再被合并阻塞，必须真正发请求并渲染新历史。
  const next = run("syncCurrentSession()");
  assert.equal(calls.length, 2, "后续普通轮询必须发新请求");
  assert.equal(state.syncQueued, false);
  const ctrl2 = state.abortControllers[state.abortControllers.length - 1];
  assert.notEqual(ctrl2, ctrl);
  assert.equal(calls[1].opts.signal, ctrl2.signal);
  const msgs = [
    { role: "user", content: "一", ts: "t1", tag: "old-domain" },
    { role: "assistant", content: "二", ts: "t2", tag: "old-domain" },
    { role: "assistant", content: "后台", ts: "t3", tag: "new-domain" },
  ];
  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "read-3" }));
  await next;
  assert.equal(state.renderCount, 1);
  assert.equal(state.rendered.length, 3);
  assert.equal(state.renderedFp, "3|t3");
  assert.equal(state.currentDomain, "new-domain");
  assert.equal(state.vmTimers.pending.size, 0);
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  assert.equal(calls.length, 2, "不产生重复请求风暴");
});

test("P2 refreshFp 请求头与响应体挂起时超时均中止请求并保持指纹、已读、域不变", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.syncTimeoutMs = 50;
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "2|t2";
  state.currentDomain = "old-domain";

  // 阶段一：等待响应头超时。
  const r1 = run("refreshFp()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1");
  const ctrl1 = state.abortControllers[state.abortControllers.length - 1];
  assert.equal(calls[0].opts.signal, ctrl1.signal, "refreshFp 必须携带可中止 signal");
  assert.equal(ctrl1.signal.aborted, false);
  assert.equal(state.vmTimers.pending.size, 1, "refreshFp 登记响应头超时定时器");
  assert.equal(state.vmTimers.fire(), true, "手工触发超时回调");
  await r1;
  await flush();
  assert.equal(ctrl1.signal.aborted, true, "响应头超时必须中止请求");
  assert.equal(ctrl1.abortCount, 1);
  assert.equal(state.vmTimers.pending.size, 0, "超时后定时器清理且不残留");
  assert.equal(state.activeSyncReqs.size, 0);
  assert.equal(state.renderedFp, "2|t2", "超时不得推进指纹");
  assert.equal(state.currentDomain, "old-domain", "超时不得写回域");
  assert.equal(state.markReadCalls.length, 0, "超时不得推进已读");
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);

  // 阶段二：响应体挂起超时。
  const r2 = run("refreshFp()");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  const ctrl2 = state.abortControllers[state.abortControllers.length - 1];
  assert.notEqual(ctrl2, ctrl1);
  assert.equal(calls[1].opts.signal, ctrl2.signal, "响应体阶段沿用同一 signal");
  calls[1].deferred.resolve({ ok: true, status: 200, json: () => new Promise(() => {}) });
  await flush();
  assert.equal(state.vmTimers.pending.size, 1, "响应头结束后为响应体阶段登记新定时器");
  assert.equal(state.vmTimers.fire(), true, "手工触发超时回调");
  await r2;
  await flush();
  assert.equal(ctrl2.signal.aborted, true, "响应体超时必须中止请求");
  assert.equal(ctrl2.abortCount, 1);
  assert.equal(state.vmTimers.pending.size, 0);
  assert.equal(state.activeSyncReqs.size, 0);
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.currentDomain, "old-domain");
  assert.equal(state.markReadCalls.length, 0);
  assert.equal(state.redrawPending, false);
  assert.equal(state.syncDirty, false);
});


test("P3 普通轮询重绘（refreshFp 被代际作废）仍保留本轮提示词块并清掉旧轮次块", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  state.filters.prompt = true;
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  // 上一轮遗留的提示词块（旧 turn），本轮重绘后不得保留。
  run('addPromptBlock({ messages: [{ role: "user", content: "old" }] })');
  const oldPrompt = state.messagesEl.querySelectorAll(".prompt-block")[0];
  assert.ok(oldPrompt);
  assert.equal(oldPrompt.dataset.turn, "0");

  state.inputEl.value = "hi";
  state.sseQueue.push([
    { type: "prompt", prompt: { messages: [{ role: "user", content: "hi" }] } },
    { type: "delta", content: "reply" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  await sendP;
  await flush();
  const blocksBefore = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(blocksBefore.length, 2, "旧提示词块 + 本轮提示词块");
  const promptNode = blocksBefore[blocksBefore.length - 1];
  assert.equal(promptNode.dataset.turn, "1");

  // 普通轮询在 refreshFp 返回前发起：同步开始推进代际，作废 refreshFp。
  const poll = run("syncCurrentSession()");
  assert.equal(calls.length, 3, "普通轮询应发出自己的请求");
  assert.equal(calls[2].url, "/api/sessions/s1");
  const historyMsgs = [
    { role: "user", content: "hi", ts: "t1" },
    { role: "assistant", content: "reply", ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await flush();
  assert.equal(state.renderedFp, "0|", "refreshFp 被代际作废不得抢先校准");
  assert.equal(state.markReadCalls.length, 0);

  // 普通同步返回并重绘历史（非强制）：本轮提示词块必须保留且不重复，旧块被清掉。
  calls[2].deferred.resolve(okJson({ messages: historyMsgs, updated_at: "read-2" }));
  await poll;
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-2");
  assert.equal(state.clearCount, clearsBefore + 1, "普通同步重绘历史一次");
  const after = state.messagesEl.querySelectorAll(".prompt-block");
  assert.equal(after.length, 1, "普通重绘后只保留本轮提示词块");
  assert.equal(after[0], promptNode, "保留的是同一块且不重复");
  assert.equal(state.messagesEl.children.includes(oldPrompt), false, "旧轮次提示词块必须清掉");
  assertPromptAfterUser(state.messagesEl, "hi", [promptNode], "reply");
});

test("P2 真实 i18n 文案下工具标签带尾随空格仍一致，参数或结果差异仍判不一致", async () => {
  const labelSets = [
    {
      "block.tool": "🔧 调用工具",
      "block.toolArgs": "参数: ",
      "block.toolResult": "结果: ",
      "block.toolRunning": "执行中…",
    },
    {
      "block.tool": "🔧 Tool call",
      "block.toolArgs": "Arguments: ",
      "block.toolResult": "Result: ",
      "block.toolRunning": "Running…",
    },
  ];
  for (const labels of labelSets) {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.currentDomain = "old-domain";
    state.renderedFp = "2|t2";
    state.t = (k, p) => {
      const base = labels[k] !== undefined ? labels[k] : k;
      return p ? base + ":" + JSON.stringify(p) : base;
    };
    const msgs = [
      { role: "user", content: "查一下", ts: "t1" },
      {
        role: "assistant",
        content: "我来查",
        tool_calls: [{ id: "c1", name: "read_file", arguments: "{\"path\":\"a.txt\"}" }],
        ts: "t2",
      },
      { role: "tool", tool_call_id: "c1", content: "内容\n第二行", ts: "t3" },
      { role: "assistant", content: "好了", ts: "t4" },
    ];
    run(`renderHistory(${JSON.stringify(msgs)})`);
    assert.equal(run(`historyMatchesDom(${JSON.stringify(msgs)})`), true, "带尾随空格的标签必须与归一化后的 DOM 标签匹配");
    const refresh = run("refreshFp()");
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: msgs, updated_at: "read-4" }));
    await refresh;
    assert.equal(calls.length, 1, "含工具块的会话一致时不得触发整区强制重画");
    assert.equal(state.markReadCalls.length, 1);
    assert.equal(state.markReadCalls[0].mark, "read-4");
    assert.equal(state.renderedFp, "4|t4");
    assert.equal(state.redrawPending, false);

    const argsChanged = JSON.parse(JSON.stringify(msgs));
    argsChanged[1].tool_calls[0].arguments = "{\"path\":\"b.txt\"}";
    assert.equal(run(`historyMatchesDom(${JSON.stringify(argsChanged)})`), false, "工具参数不同必须判不一致");
    const nameChanged = JSON.parse(JSON.stringify(msgs));
    nameChanged[1].tool_calls[0].name = "write_file";
    assert.equal(run(`historyMatchesDom(${JSON.stringify(nameChanged)})`), false, "工具名不同必须判不一致");
    const resultChanged = JSON.parse(JSON.stringify(msgs));
    resultChanged[2].content = "另一结果";
    assert.equal(run(`historyMatchesDom(${JSON.stringify(resultChanged)})`), false, "工具结果不同必须判不一致");

    const running = msgs.slice(0, 2);
    run(`renderHistory(${JSON.stringify(running)})`);
    assert.equal(run(`historyMatchesDom(${JSON.stringify(running)})`), true, "运行中的工具块必须与无结果的历史调用匹配");
  }
});

test("P3 同一 assistant 多工具调用中 media 后还有 tool_start 不得提前落图片气泡，收尾轻量校准", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  const probe = installStreamMediaProbe(state);
  state.inputEl.value = "发图";
  state.sseQueue.push([
    { type: "delta", content: "先看图" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
    { type: "media", media: [{ name: "a.png" }] },
    { type: "tool_result", tool_call_id: "t1", tool_result: "sent-t1" },
    { type: "tool_start", tool_call_id: "t2", tool_name: "read_file", tool_args: { path: "x" } },
    { type: "tool_result", tool_call_id: "t2", tool_result: "ok-t2" },
    { type: "delta", content: "给你了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  await sendP;
  await flush();
  const history = [
    { role: "user", content: "发图", ts: "t1" },
    {
      role: "assistant",
      content: "先看图",
      tool_calls: [
        { id: "t1", name: "media_send", arguments: "{}" },
        { id: "t2", name: "read_file", arguments: "{\"path\":\"x\"}" },
      ],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "sent-t1", ts: "t2a" },
    { role: "tool", tool_call_id: "t2", content: "ok-t2", ts: "t2b" },
    { role: "assistant", content: "给你了", media: [{ name: "a.png" }], ts: "t3" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await until(() => state.renderedFp === "5|t3");
  assert.equal(calls.length, 2, "media 后还有 tool_start 仍应轻量校准，不追加强制同步");
  assert.equal(state.clearCount, clearsBefore, "不得因过早落图片气泡触发整区重画");
  assert.equal(state.redrawPending, false);
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  const tools = state.messagesEl.querySelectorAll(".tool-block");
  assert.equal(assistants.length, 2, "图片不得单独占一个助手气泡插在工具调用之间");
  assert.equal(tools.length, 2);
  const kids = state.messagesEl.children;
  const iA = kids.indexOf(assistants[0]);
  const iT1 = kids.indexOf(tools[0]);
  const iT2 = kids.indexOf(tools[1]);
  const iB = kids.indexOf(assistants[1]);
  assert.equal(iA < iT1 && iT1 < iT2 && iT2 < iB, true, "顺序必须为 助手A → 工具t1 → 工具t2 → 助手B");
  assert.equal(assistants[0].querySelectorAll(".chat-image").length, 0);
  assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1, "图片应归并到下一条含正文的助手气泡");
  assert.equal(assistants[1].querySelector(".bubble")._rawText, "给你了");
  assert.equal(assistants[1].querySelectorAll(".chat-image")[0], probe.img, "tool_start 后图片节点仍是同一节点");
  assert.equal(probe.removed.length, 0, "插入工具块不得搬动含图片的媒体气泡");
  assert.equal(probe.movedWrap, 0, "媒体气泡包装节点不得被重新插入");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true);
});

test("P3 media 实际属于仅工具调用的中间 assistant 时收尾只收敛重画一次并对齐历史", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "查一下";
  state.sseQueue.push([
    { type: "delta", content: "先查" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
    { type: "media", media: [{ name: "a.png" }] },
    { type: "tool_result", tool_call_id: "t1", tool_result: "sent-t1" },
    { type: "tool_start", tool_call_id: "t2", tool_name: "read_file", tool_args: {} },
    { type: "tool_result", tool_call_id: "t2", tool_result: "ok-t2" },
    { type: "delta", content: "都好了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾先走 refreshFp");
  await sendP;
  await flush();
  const history = [
    { role: "user", content: "查一下", ts: "t1" },
    {
      role: "assistant",
      content: "先查",
      tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "sent-t1", ts: "t2a" },
    {
      role: "assistant",
      content: "",
      media: [{ name: "a.png" }],
      tool_calls: [{ id: "t2", name: "read_file", arguments: "{}" }],
      ts: "t3",
    },
    { role: "tool", tool_call_id: "t2", content: "ok-t2", ts: "t3a" },
    { role: "assistant", content: "都好了", ts: "t4" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await flush();
  assert.equal(calls.length, 3, "媒体归属与流式位置不同时必须触发一次收敛重画");
  assert.equal(state.clearCount, clearsBefore, "响应返回前不得先重画");
  assert.equal(state.markReadCalls.length, 0, "未收敛前不得推进已读");
  assert.equal(state.renderedFp, "");
  assert.equal(state.redrawPending, true);

  calls[2].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await until(() => state.renderedFp === "6|t4");
  assert.equal(calls.length, 3, "收敛重画只发一次请求");
  assert.equal(state.clearCount, clearsBefore + 1, "仅一次收敛整区重画");
  assert.equal(state.redrawPending, false);
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "收敛后 DOM 必须与历史一致");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  const tools = state.messagesEl.querySelectorAll(".tool-block");
  assert.equal(assistants.length, 3);
  assert.equal(tools.length, 2);
  const kids = state.messagesEl.children;
  const iA = kids.indexOf(assistants[0]);
  const iT1 = kids.indexOf(tools[0]);
  const iR2 = kids.indexOf(assistants[1]);
  const iT2 = kids.indexOf(tools[1]);
  const iB = kids.indexOf(assistants[2]);
  assert.equal(iA < iT1 && iT1 < iR2 && iR2 < iT2 && iT2 < iB, true,
    "最终顺序必须为 助手A → 工具t1 → 图片助手 → 工具t2 → 助手B");
  assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1);
  assert.equal(assistants[1].querySelector(".bubble")._rawText, "");
  assert.equal(assistants[2].querySelectorAll(".chat-image").length, 0);
  assert.equal(assistants[2].querySelector(".bubble")._rawText, "都好了");
});

test("P3 流式连续多条 media 归并到同一条助手气泡，成功收尾轻量校准", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "连发";
  state.sseQueue.push([
    { type: "delta", content: "先发" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
    { type: "media", media: [{ name: "a.png" }] },
    { type: "media", media: [{ name: "b.png" }] },
    { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
    { type: "delta", content: "发完了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "连发", ts: "t1" },
    {
      role: "assistant",
      content: "先发",
      tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
    {
      role: "assistant",
      content: "发完了",
      media: [{ name: "a.png" }, { name: "b.png" }],
      ts: "t3",
    },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "多条 media 成功轮次不得追加强制同步");
  assert.equal(state.clearCount, clearsBefore, "多条 media 成功轮次不得触发整区重画");
  assert.equal(state.renderedFp, "4|t3");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.equal(assistants.length, 2);
  assert.equal(assistants[0].querySelectorAll(".chat-image").length, 0);
  assert.equal(assistants[1].querySelectorAll(".chat-image").length, 2, "多条图片都必须归并在同一条助手气泡");
  assert.equal(assistants[1].querySelector(".bubble")._rawText, "发完了");
});

test("P3 media 后直接 done 在收尾落出图片气泡并与历史对齐", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  state.inputEl.value = "只发图";
  state.sseQueue.push([
    { type: "delta", content: "先发" },
    { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
    { type: "media", media: [{ name: "only.png" }] },
    { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "只发图", ts: "t1" },
    {
      role: "assistant",
      content: "先发",
      tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
      ts: "t2",
    },
    { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
    { role: "assistant", content: "", media: [{ name: "only.png" }], ts: "t3" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "media 后直接 done 不得追加强制同步");
  assert.equal(state.clearCount, clearsBefore, "media 后直接 done 不得触发整区重画");
  assert.equal(state.renderedFp, "4|t3");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-3");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  const tools = state.messagesEl.querySelectorAll(".tool-block");
  assert.equal(assistants.length, 2, "done 收尾必须把暂存图片落成助手气泡");
  assert.equal(tools.length, 1);
  const kids = state.messagesEl.children;
  assert.equal(kids.indexOf(assistants[0]) < kids.indexOf(tools[0])
    && kids.indexOf(tools[0]) < kids.indexOf(assistants[1]), true, "图片气泡必须排在工具块之后");
  assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1);
  assert.equal(assistants[1].querySelector(".bubble")._rawText, "");
});

test("P3 流式 media 后接 confirm_request 不丢图片，接可重试 error 不留幽灵图片", async () => {
  // confirm_request / confirm_done 边界：暂存媒体保留到后续正文气泡。
  {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    state.inputEl.value = "确认后发";
    state.sseQueue.push([
      { type: "delta", content: "稍等" },
      { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
      { type: "media", media: [{ name: "c.png" }] },
      { type: "confirm_request", id: "c1", title: "确认" },
      { type: "confirm_done", id: "c1", approved: true },
      { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
      { type: "delta", content: "确认了" },
      { type: "done" },
    ]);
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
    const history = [
      { role: "user", content: "确认后发", ts: "t1" },
      {
        role: "assistant",
        content: "稍等",
        tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
        ts: "t2",
      },
      { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
      { role: "assistant", content: "确认了", media: [{ name: "c.png" }], ts: "t3" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
    await sendP;
    await flush();
    assert.equal(calls.length, 2, "confirm 边界不得触加强制同步");
    assert.equal(state.clearCount, clearsBefore, "confirm 边界不得触发整区重画");
    assert.equal(state.renderedFp, "4|t3");
    const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
    assert.equal(assistants.length, 2, "confirm 后图片仍归并到正文气泡，不丢不重复");
    assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1);
    assert.equal(assistants[1].querySelector(".bubble")._rawText, "确认了");
  }

  // 可重试 error 边界：图片未落盘，暂存媒体不得残留成幽灵图片气泡。
  {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    state.inputEl.value = "发图失败";
    state.sseQueue.push([
      { type: "delta", content: "先发" },
      { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
      { type: "media", media: [{ name: "ghost.png" }] },
      { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
      { type: "error", retryable: true, error: "boom-retry", retry_of: "u-old" },
    ]);
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1", "失败收尾走 refreshFp");
    await sendP;
    await flush();
    const history = [
      { role: "user", content: "发图失败", ts: "t1" },
      {
        role: "assistant",
        content: "先发",
        tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
        ts: "t2",
      },
      { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
    await flush();
    assert.equal(state.renderedFp, "3|t2a", "错误轮次按未含媒体的历史轻量校准");
    assert.equal(state.messagesEl.querySelectorAll(".chat-image").length, 0, "未落盘的暂存图片不得残留");
    assert.equal(state.messagesEl.querySelectorAll(".msg.assistant").length, 1);
    assert.equal(state.messagesEl.querySelectorAll(".msg-retry").length, 1, "可重试错误入口保留");
  }
});

test("P3 runCompact 压缩进度块标记为纯 UI，残留时不被当成历史摘要也不触发重画", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  const msgs = [
    { role: "user", content: "问", ts: "t1" },
    { role: "assistant", content: "答", ts: "t2" },
  ];
  run(`renderHistory(${JSON.stringify(msgs)})`);
  state.renderedFp = "2|t2";
  const compactP = run("runCompact()");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/sessions/s1/compact");
  const block = state.messagesEl.querySelector(".thinking-block");
  assert.ok(block, "压缩进度块已挂出");
  assert.equal(block.dataset.kind, "compacting", "压缩进度块必须显式标记为纯 UI");
  assert.equal(run("domHistorySigs().length"), 2, "进度块不得被当成摘要计入可见历史块");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(msgs)})`), true, "残留进度块不得导致历史比对不一致");

  state.sseQueue.push([]);
  calls[0].deferred.resolve({ ok: true, status: 200, body: null });
  await compactP;
  assert.equal(state.busy, false);
  // 组合上下文的 selectSession 为空桩，进度块仍残留在消息区；此时 refreshFp 必须轻量校准。
  assert.equal(run(`historyMatchesDom(${JSON.stringify(msgs)})`), true);
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].url, "/api/sessions/s1");
  calls[1].deferred.resolve(okJson({ messages: msgs, updated_at: "read-2" }));
  await refresh;
  assert.equal(calls.length, 2, "残留进度块不得触发强制重画");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-2");
});

test("P2 延迟到达的 notice 事件不重复显示注记，连续普通轮询后仍只有一条", async () => {
  const noticeTs = "2026-12-20T10:00:00.000Z";
  const noticeMsg = { kind: "notice", role: "system", content: "后台注记", ts: noticeTs };
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.currentDomain = "old-domain";
  const old = [{ role: "user", content: "旧", ts: "t1" }];
  state.renderedFp = "1|t1";
  run(`renderHistory(${JSON.stringify(old)})`);
  const clearsBefore = state.clearCount;
  const next = [
    { role: "user", content: "旧", ts: "t1" },
    { role: "assistant", content: "新", ts: "t2" },
    noticeMsg,
  ];
  const refresh = run("refreshFp()");
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: next, updated_at: "read-3" }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "历史不一致触发强制重画");
  calls[1].deferred.resolve(okJson({ messages: next, updated_at: "read-3" }));
  await until(() => state.renderedFp === "3|" + noticeTs);
  await refresh;
  assert.equal(state.clearCount, clearsBefore + 1, "强制重画一次补齐注记");
  let notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1);
  assert.equal(notes[0].dataset.kind, "notice");
  assert.equal(notes[0].dataset.ts, noticeTs, "历史渲染的 notice 节点带 data-ts");

  // 延迟的实时 notice 事件在强制重画后到达：同会话同 ts 已显示，不再重复追加。
  run(`handleNoticeEvent(${JSON.stringify({
    type: "notice", session_id: "s1", content: "后台注记", ts: noticeTs,
  })})`);
  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1, "延迟 notice 事件不得重复追加");
  assert.equal(state.clearCount, clearsBefore + 1, "重复事件不得触发重画");

  // 连续普通轮询：指纹一致走轻量校准，注记仍只有一条。
  for (let i = 0; i < 2; i++) {
    const poll = run("syncCurrentSession()");
    assert.equal(calls.length, 3 + i);
    calls[2 + i].deferred.resolve(okJson({ messages: next, updated_at: "read-3" }));
    await poll;
  }
  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1, "连续普通轮询后仍只有一条注记");
  assert.equal(state.clearCount, clearsBefore + 1, "普通轮询不得重画");
});

test("P2 注记去重按会话与时间戳隔离：实时后重绘不重复、不同 ts 都显示、无 ts 保持追加", async () => {
  const ts1 = "2026-12-20T10:00:00.000Z";
  const ts2 = "2026-12-20T10:00:05.000Z";
  const { state, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  run("renderHistory([])");

  // 实时追加先到，随后历史重绘同一 ts 注记：不得重复。
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s1", content: "同文注记", ts: ts1 })})`);
  let notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1);
  assert.equal(notes[0].dataset.ts, ts1, "实时追加的 notice 节点同样带 data-ts");
  run(`renderHistory(${JSON.stringify([
    { kind: "notice", role: "system", content: "同文注记", ts: ts1 },
  ])})`);
  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1, "历史重绘不重复显示已实时追加的同 ts 注记");
  assert.equal(notes[0].dataset.ts, ts1);
  // 历史重绘后迟到的同 ts 实时事件仍被抑制。
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s1", content: "同文注记", ts: ts1 })})`);
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 1, "历史重绘后重复事件仍被抑制");

  // 不同 ts 的同文注记都要显示。
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s1", content: "同文注记", ts: ts2 })})`);
  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 2, "不同 ts 的同文注记保持各自显示");
  assert.equal(notes[1].dataset.ts, ts2);

  // 没有 ts 的旧报文无法去重：保持现有行为照常追加。
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s1", content: "无时间戳" })})`);
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s1", content: "无时间戳" })})`);
  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 4, "没有 ts 时无法去重，照常追加");

  // 切换会话：同一 ts 在另一个会话里仍要显示，两边延迟事件互不压制。
  state.currentSession = "s2";
  run(`renderHistory(${JSON.stringify([
    { kind: "notice", role: "system", content: "s2同ts", ts: ts1 },
  ])})`);
  notes = state.messagesEl.querySelectorAll(".sys-block");
  assert.equal(notes.length, 1, "不同会话的相同 ts 注记不得被前一会话压制");
  assert.equal(notes[0].dataset.ts, ts1);
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s2", content: "s2同ts", ts: ts1 })})`);
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 1, "s2 重复事件被抑制");

  state.currentSession = "s1";
  run(`renderHistory(${JSON.stringify([
    { kind: "notice", role: "system", content: "同文注记", ts: ts1 },
    { kind: "notice", role: "system", content: "同文注记", ts: ts2 },
  ])})`);
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 2, "切回 s1 历史注记完整重现");
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s1", content: "同文注记", ts: ts1 })})`);
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s2", content: "s2同ts", ts: ts1 })})`);
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 2, "切换会话后延迟事件不串会话也不重复");
});

test("P3 media 事件立即显示临时图片，确认等待期间可见且定稿后才计入历史签名", async () => {
  // confirm 后还有正文 delta：等待期间图片已可见，确认后归并进正文气泡不丢不重。
  {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    const snapshots = [];
    const snapshot = () => {
      const imgs = state.messagesEl.querySelectorAll(".chat-image");
      const sigs = run("domHistorySigs()");
      snapshots.push({
        images: imgs.length,
        imgEls: imgs.slice(),
        sigKinds: sigs.map((s) => s.kind),
        sigImages: sigs.map((s) => s.images),
        tempNodes: state.messagesEl.children.filter(
          (n) => n.dataset && n.dataset.streamTemp === "1",
        ).length,
      });
    };
    state.addConfirmBlock = () => {
      snapshot(); // confirm_request 到达：等待用户确认期间
      return { el: state.document.createElement("div"), settle() { snapshot(); } }; // confirm_done
    };
    state.inputEl.value = "确认后发";
    state.sseQueue.push([
      { type: "delta", content: "稍等" },
      { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
      { type: "media", media: [{ name: "c.png" }] },
      { type: "confirm_request", id: "c1", title: "确认" },
      { type: "confirm_done", id: "c1", approved: true },
      { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
      { type: "delta", content: "确认了" },
      { type: "done" },
    ]);
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
    const history = [
      { role: "user", content: "确认后发", ts: "t1" },
      {
        role: "assistant",
        content: "稍等",
        tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
        ts: "t2",
      },
      { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
      { role: "assistant", content: "确认了", media: [{ name: "c.png" }], ts: "t3" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
    await sendP;
    await flush();
    assert.equal(calls.length, 2, "confirm 边界不得追加强制同步");
    assert.equal(state.clearCount, clearsBefore, "confirm 边界不得触发整区重画");
    assert.equal(snapshots.length, 2, "confirm_request 与 confirm_done 期间均完成检查");
    for (const snap of snapshots) {
      assert.equal(snap.images, 1, "确认等待期间已发送图片必须可见");
      assert.equal(snap.tempNodes, 1, "未定稿前临时图片气泡带临时标记");
      assert.equal(snap.sigKinds.filter((k) => k === "assistant").length, 1, "临时媒体气泡定稿前不得计入可见历史签名");
      assert.equal(snap.sigImages.every((n) => n === 0), true, "临时媒体气泡的图片不得计入历史签名");
    }
    assert.equal(
      state.messagesEl.children.filter((n) => n.dataset && n.dataset.streamTemp === "1").length,
      0,
      "定稿后临时标记必须移除",
    );
    const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
    assert.equal(assistants.length, 2);
    assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1);
    assert.equal(
      assistants[1].querySelectorAll(".chat-image")[0],
      snapshots[0].imgEls[0],
      "确认后正文复用同一图片节点，不丢不重",
    );
    assert.equal(assistants[1].querySelector(".bubble")._rawText, "确认了");
    assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "定稿后临时气泡必须计入并匹配历史签名");
    assert.equal(state.renderedFp, "4|t3");
    assert.equal(state.markReadCalls.length, 1);
    assert.equal(state.markReadCalls[0].mark, "read-3");
  }

  // confirm 后直接 done（无正文）：等待期间可见，收尾定稿为正式图片气泡。
  {
    const { state, calls, run } = await makeComboCtx();
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    const snapshots = [];
    const snapshot = () => {
      const imgs = state.messagesEl.querySelectorAll(".chat-image");
      snapshots.push({ images: imgs.length, imgEls: imgs.slice() });
    };
    state.addConfirmBlock = () => {
      snapshot();
      return { el: state.document.createElement("div"), settle() { snapshot(); } };
    };
    state.inputEl.value = "只发图确认";
    state.sseQueue.push([
      { type: "delta", content: "稍等" },
      { type: "tool_start", tool_call_id: "t1", tool_name: "media_send", tool_args: {} },
      { type: "media", media: [{ name: "d.png" }] },
      { type: "confirm_request", id: "c1", title: "确认" },
      { type: "confirm_done", id: "c1", approved: true },
      { type: "tool_result", tool_call_id: "t1", tool_result: "sent" },
      { type: "done" },
    ]);
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1");
    const history = [
      { role: "user", content: "只发图确认", ts: "t1" },
      {
        role: "assistant",
        content: "稍等",
        tool_calls: [{ id: "t1", name: "media_send", arguments: "{}" }],
        ts: "t2",
      },
      { role: "tool", tool_call_id: "t1", content: "sent", ts: "t2a" },
      { role: "assistant", content: "", media: [{ name: "d.png" }], ts: "t3" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-3" }));
    await sendP;
    await flush();
    assert.equal(calls.length, 2, "confirm + done 不得追加强制同步");
    assert.equal(state.clearCount, clearsBefore, "confirm + done 不得触发整区重画");
    assert.equal(snapshots.length, 2);
    assert.equal(snapshots[0].images, 1, "确认等待期间图片必须可见");
    const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
    const tools = state.messagesEl.querySelectorAll(".tool-block");
    assert.equal(assistants.length, 2, "done 定稿后图片占独立助手气泡");
    assert.equal(tools.length, 1);
    const kids = state.messagesEl.children;
    assert.equal(
      kids.indexOf(assistants[0]) < kids.indexOf(tools[0])
        && kids.indexOf(tools[0]) < kids.indexOf(assistants[1]),
      true,
      "图片助手气泡排在工具块之后",
    );
    assert.equal(assistants[1].querySelectorAll(".chat-image").length, 1);
    assert.equal(assistants[1].querySelectorAll(".chat-image")[0], snapshots[0].imgEls[0], "图片节点保持同一份");
    assert.equal(assistants[1].querySelector(".bubble")._rawText, "");
    assert.equal(
      state.messagesEl.children.filter((n) => n.dataset && n.dataset.streamTemp === "1").length,
      0,
      "done 定稿后临时标记移除",
    );
    assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "定稿后计入历史签名并与历史一致");
    assert.equal(state.renderedFp, "4|t3");
  }
});

test("P3 流式 delta 只刷新正文容器，图片节点与容器跨多次增量保持不变", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  const snapshots = [];
  const baseRender = state.renderMarkdown;
  state.renderMarkdown = (el, raw) => {
    baseRender(el, raw);
    if (!raw) return;
    const bubble = el.parentElement;
    const wrap = bubble && bubble.parentElement;
    const imgs = state.messagesEl.querySelectorAll(".chat-image");
    snapshots.push({
      raw: el.textContent,
      bubbleRaw: bubble ? bubble._rawText : "",
      bodyEl: el,
      imgCount: imgs.length,
      imgEls: imgs.slice(),
      structure: bubble ? bubble.children.map((c) => c.className) : [],
      connected: !!(wrap && wrap.parentNode === state.messagesEl),
    });
  };
  state.inputEl.value = "看图";
  state.sseQueue.push([
    { type: "media", media: [{ name: "p.png" }] },
    { type: "delta", content: "第一段" },
    { type: "delta", content: "第二句" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "看图", ts: "t1" },
    { role: "assistant", content: "第一段第二句", media: [{ name: "p.png" }], ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "流式正文增量不得触发额外同步");
  assert.equal(state.clearCount, clearsBefore, "增量刷新不得整区重画");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(snapshots.length, 2, "两个 delta 各触发一次正文渲染");
  assert.equal(snapshots[0].raw, "第一段");
  assert.equal(snapshots[1].raw, "第一段第二句");
  assert.equal(snapshots[0].bubbleRaw, "第一段");
  assert.equal(snapshots[1].bubbleRaw, "第一段第二句");
  assert.equal(snapshots[0].imgCount, 1);
  assert.equal(snapshots[1].imgCount, 1, "图片数量不增不减");
  assert.equal(snapshots[0].imgEls[0], snapshots[1].imgEls[0], "首个图片节点在多次 delta 后仍是同一节点");
  assert.equal(snapshots[0].bodyEl, snapshots[1].bodyEl, "正文容器跨 delta 保持不变");
  assert.equal(snapshots[1].connected, true, "图片气泡仍在消息区");
  for (const snap of snapshots) {
    const mediaIdx = snap.structure.findIndex((c) => c.split(/\s+/).includes("bubble-media"));
    const bodyIdx = snap.structure.findIndex((c) => c.split(/\s+/).includes("bubble-body"));
    assert.equal(mediaIdx >= 0 && bodyIdx > mediaIdx, true, "图片容器必须在正文容器之前");
  }
  const firstImg = snapshots[0].imgEls[0];
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.equal(assistants.length, 1);
  assert.equal(assistants[0].querySelectorAll(".chat-image").length, 1);
  assert.equal(assistants[0].querySelectorAll(".chat-image")[0], firstImg, "最终 DOM 中仍是同一图片节点");
  assert.equal(assistants[0].querySelectorAll(".bubble-media")[0].querySelectorAll(".chat-image")[0], firstImg, "图片节点始终在图片容器里");
  assert.equal(assistants[0].querySelector(".bubble-body").textContent, "第一段第二句", "正文内容正确更新");
  assert.equal(assistants[0].querySelector(".bubble")._rawText, "第一段第二句");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "流式结构与历史签名一致");

  // 历史重绘生成的助手气泡同样采用图片容器 + 正文容器结构。
  run(`renderHistory(${JSON.stringify(history)})`);
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "历史重绘与流式结构签名一致");
  const histAssistant = state.messagesEl.querySelectorAll(".msg.assistant")[0];
  const histBubble = histAssistant.querySelector(".bubble");
  assert.equal(histAssistant.querySelectorAll(".chat-image").length, 1);
  assert.equal(histAssistant.querySelector(".bubble-body").textContent, "第一段第二句");
  assert.equal(histBubble.children[0].classList.contains("bubble-media"), true, "历史气泡图片容器在前");
  assert.equal(histBubble.children[1].classList.contains("bubble-body"), true, "历史气泡正文容器在后");
});

test("P3 media 后出现 thinking 块插在临时媒体气泡之前，图片节点不复挂且成功收尾轻量校准", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  const probe = installStreamMediaProbe(state);
  state.inputEl.value = "看图想";
  state.sseQueue.push([
    { type: "media", media: [{ name: "think.png" }] },
    { type: "thinking", content: "先想一想" },
    { type: "delta", content: "想清楚了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "看图想", ts: "t1" },
    {
      role: "assistant",
      content: "想清楚了",
      reasoning_content: "先想一想",
      media: [{ name: "think.png" }],
      ts: "t2",
    },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "thinking 排在媒体气泡之前应轻量校准，不得追加强制同步");
  assert.equal(state.clearCount, clearsBefore, "不得触发整区重画");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-2");
  const thinkEl = state.messagesEl.querySelector(".thinking-block");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.ok(thinkEl, "思考块已挂出");
  assert.equal(assistants.length, 1);
  const kids = state.messagesEl.children;
  assert.equal(kids.indexOf(thinkEl) < kids.indexOf(assistants[0]), true, "最终顺序必须为 thinking → 媒体+正文助手气泡");
  assert.equal(probe.img, state.messagesEl.querySelectorAll(".chat-image")[0], "图片节点跨 thinking 与 delta 保持同一节点");
  assert.equal(assistants[0].querySelectorAll(".chat-image")[0], probe.img);
  assert.equal(probe.removed.length, 0, "插入思考块不得搬动含图片的媒体气泡");
  assert.equal(probe.movedWrap, 0, "媒体气泡包装节点不得被重新插入");
  assert.equal(probe.wrap.parentNode, state.messagesEl);
  assert.equal(assistants[0].querySelector(".bubble")._rawText, "想清楚了");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "最终 DOM 必须与历史顺序与签名一致");
});

test("P3 media 后出现 prompt-block 插在临时媒体气泡之前，图片节点不复挂且成功收尾轻量校准", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  const probe = installStreamMediaProbe(state);
  state.inputEl.value = "看图提示词";
  state.sseQueue.push([
    { type: "media", media: [{ name: "prompt.png" }] },
    { type: "prompt", prompt: { messages: [{ role: "user", content: "看图提示词" }] } },
    { type: "delta", content: "看到提示词了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "看图提示词", ts: "t1" },
    { role: "assistant", content: "看到提示词了", media: [{ name: "prompt.png" }], ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "prompt-block 排在媒体气泡之前应轻量校准，不得追加强制同步");
  assert.equal(state.clearCount, clearsBefore, "不得触发整区重画");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-2");
  const promptEl = state.messagesEl.querySelector(".prompt-block");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.ok(promptEl, "提示词块已挂出");
  assert.equal(assistants.length, 1);
  const kids = state.messagesEl.children;
  assert.equal(kids.indexOf(promptEl) < kids.indexOf(assistants[0]), true, "最终顺序必须为 prompt-block → 媒体+正文助手气泡");
  assert.equal(probe.img, state.messagesEl.querySelectorAll(".chat-image")[0], "图片节点跨 prompt 与 delta 保持同一节点");
  assert.equal(assistants[0].querySelectorAll(".chat-image")[0], probe.img);
  assert.equal(probe.removed.length, 0, "插入提示词块不得搬动含图片的媒体气泡");
  assert.equal(probe.movedWrap, 0, "媒体气泡包装节点不得被重新插入");
  assert.equal(assistants[0].querySelector(".bubble")._rawText, "看到提示词了");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "最终 DOM 必须与历史顺序与签名一致");
});

test("P3 media 后 confirm_request/confirm_done 卡片插在临时媒体气泡之前，图片节点不复挂且成功收尾轻量校准", async () => {
  const { state, calls, run } = await makeComboCtx();
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  const probe = installStreamMediaProbe(state);
  state.inputEl.value = "看图确认";
  state.sseQueue.push([
    { type: "media", media: [{ name: "confirm.png" }] },
    { type: "confirm_request", id: "c1", title: "确认" },
    { type: "confirm_done", id: "c1", approved: true },
    { type: "delta", content: "确认完成了" },
    { type: "done" },
  ]);
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => calls.length >= 2);
  assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
  const history = [
    { role: "user", content: "看图确认", ts: "t1" },
    { role: "assistant", content: "确认完成了", media: [{ name: "confirm.png" }], ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(calls.length, 2, "confirm-block 排在媒体气泡之前应轻量校准，不得追加强制同步");
  assert.equal(state.clearCount, clearsBefore, "不得触发整区重画");
  assert.equal(state.renderedFp, "2|t2");
  assert.equal(state.markReadCalls.length, 1);
  assert.equal(state.markReadCalls[0].mark, "read-2");
  const confirmEl = state.messagesEl.querySelector(".confirm-block");
  const assistants = state.messagesEl.querySelectorAll(".msg.assistant");
  assert.ok(confirmEl, "确认卡片已挂出");
  assert.equal(assistants.length, 1);
  const kids = state.messagesEl.children;
  assert.equal(kids.indexOf(confirmEl) < kids.indexOf(assistants[0]), true, "最终顺序必须为 confirm-block → 媒体+正文助手气泡");
  assert.equal(probe.img, state.messagesEl.querySelectorAll(".chat-image")[0], "图片节点跨 confirm 与 delta 保持同一节点");
  assert.equal(assistants[0].querySelectorAll(".chat-image")[0], probe.img);
  assert.equal(probe.removed.length, 0, "插入确认卡片不得搬动含图片的媒体气泡");
  assert.equal(probe.movedWrap, 0, "媒体气泡包装节点不得被重新插入");
  assert.equal(assistants[0].querySelector(".bubble")._rawText, "确认完成了");
  assert.equal(run(`historyMatchesDom(${JSON.stringify(history)})`), true, "最终 DOM 必须与历史顺序与签名一致");
});

test("P2 注记去重只维护当前会话的 ts 集合，切换多个会话不累积旧条目", async () => {
  const { state, run } = await makeComboCtx();
  let lastTs = "";
  for (let i = 0; i < 100; i++) {
    state.currentSession = "s" + i;
    state.sessionEpoch++;
    const ts = "2026-12-20T10:00:" + String(i % 60).padStart(2, "0") + ".000Z";
    lastTs = ts;
    run(`renderHistory(${JSON.stringify([
      { kind: "notice", role: "system", content: "注记" + i, ts },
    ])})`);
    assert.equal(run("shownNoticeSession"), "s" + i, "去重作用域只属于当前会话");
    assert.equal(run("shownNoticeTs.size"), 1, "只保留当前会话的 ts（第 " + i + " 个会话）");
    run(`handleNoticeEvent(${JSON.stringify({ session_id: "s" + i, content: "注记" + i, ts })})`);
    assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 1, "同会话同 ts 实时事件仍被抑制");
    assert.equal(run("shownNoticeTs.size"), 1);
  }
  // 停留在最后一个会话：旧会话的延迟事件不影响当前会话，也不累积旧条目。
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s0", content: "旧会话注记", ts: "2026-12-20T10:00:00.000Z" })})`);
  assert.equal(run("shownNoticeSession"), "s99");
  assert.equal(run("shownNoticeTs.size"), 1, "旧会话延迟事件不得让集合增长");
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 1);
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s99", content: "重复", ts: lastTs })})`);
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 1);
  assert.equal(run("shownNoticeTs.size"), 1);
  // currentSession 已切换但尚未 renderHistory 时 live notice 到达：惰性重置到新会话，
  // 不沿用旧会话集合把相同 ts 误判成已显示。
  state.currentSession = "s-lazy";
  run(`handleNoticeEvent(${JSON.stringify({ session_id: "s-lazy", content: "懒切换注记", ts: lastTs })})`);
  assert.equal(run("shownNoticeSession"), "s-lazy");
  assert.equal(run("shownNoticeTs.size"), 1, "旧会话集合被释放，只保留新会话 ts");
  assert.equal(state.messagesEl.querySelectorAll(".sys-block").length, 2, "新会话同 ts 注记不得被旧集合误压制");
});

test("P2 清空与新建当前会话时释放注记去重集合", async () => {
  const { state, calls, run } = await makeSessionCtx();
  state.currentSession = "s-old";
  run("resetShownNotices(currentSession)");
  run("rememberShownNotice('t1')");
  assert.equal(run("shownNoticeSession"), "s-old");
  assert.equal(run("shownNoticeTs.size"), 1);
  run("clearCommittedSession()");
  assert.equal(state.currentSession, null);
  assert.equal(run("shownNoticeSession"), null);
  assert.equal(run("shownNoticeTs.size"), 0, "清空当前会话释放注记去重集合");
  // 新建会话成功提交时作用域切到新会话并清空。
  state.currentSession = "s-old2";
  run("resetShownNotices(currentSession)");
  run("rememberShownNotice('t2')");
  assert.equal(run("shownNoticeTs.size"), 1);
  const created = run("newSession()");
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ id: "s-new" }));
  const id = await created;
  assert.equal(id, "s-new");
  assert.equal(run("shownNoticeSession"), "s-new");
  assert.equal(run("shownNoticeTs.size"), 0, "新建会话重置注记去重集合");
});

test("P2 多图确认等待期间确认卡片完整可见，结束后恢复跟随底部", async () => {
  // 覆盖：两张图合计 520px、媒体气泡高于 600px 视口（验证 reveal 主动上移）、
  // 以及底部悬浮输入框遮挡 96px（有效可见下界 504px）。
  const layouts = [
    { imageHeight: 260, composerHeight: 0, label: "两图 520px" },
    { imageHeight: 320, composerHeight: 0, label: "媒体高于视口" },
    { imageHeight: 260, composerHeight: 96, label: "输入框占 96px" },
  ];
  for (const layout of layouts) {
    const imageHeight = layout.imageHeight;
    const { state, calls, run } = await makeComboCtx();
    installSimpleMessagesLayout(state, {
      viewport: 600,
      imageHeight,
      composerHeight: layout.composerHeight,
    });
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    let releaseConfirm;
    const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
    state.sseEvents = async function* () {
      yield { type: "media", media: [{ name: "a.png" }, { name: "b.png" }] };
      yield { type: "confirm_request", id: "c1", title: "确认" };
      await confirmGate;
      yield { type: "confirm_done", id: "c1", approved: true };
      yield { type: "delta", content: "确认了" };
      yield { type: "done" };
    };
    state.inputEl.value = "看图确认";
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => state.messagesEl.querySelector(".confirm-block"));
    assertConfirmCardVisible(state, "confirm_request 后（" + layout.label + "）");
    assert.equal(run("confirmPendingCards.size"), 1, "确认请求登记为待确认卡片");
    assert.equal(run("confirmPinnedCards.size"), 1, "跟随底部时立即纳入锁定");
    const beforeWaitTop = state.messagesEl.scrollTop;
    // 等待回答期间：流式跟随、明确滚到底与滚动事件都不得把卡片滚出视口
    run("followBottom()");
    run("scrollBottom()");
    state.messagesEl.dispatch("scroll");
    assert.equal(run("confirmScrollLocked()"), true, "等待期间保持确认滚动锁");
    assert.equal(run("followStick"), true, "等待期间滚动事件不把跟随状态改坏");
    assert.equal(state.messagesEl.scrollTop, beforeWaitTop, "等待期间后续事件不改变滚动位置");
    assertConfirmCardVisible(state, "等待期间事件后（" + layout.label + "）");
    // 确认完成后锁解除并恢复跟随底部，随后 delta/done 新内容继续滚到底
    releaseConfirm();
    await until(() => calls.length >= 2);
    assert.equal(calls[1].url, "/api/sessions/s1", "发送收尾走 refreshFp");
    const history = [
      { role: "user", content: "看图确认", ts: "t1" },
      { role: "assistant", content: "确认了", media: [{ name: "a.png" }, { name: "b.png" }], ts: "t2" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
    await sendP;
    await flush();
    assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
    assert.equal(run("confirmScrollLocked()"), false, "确认结束后滚动锁已解除");
    assert.equal(run("confirmPendingCards.size"), 0, "确认结束后待确认集合清空");
    assert.equal(run("confirmPinnedCards.size"), 0, "确认结束后锁定集合清空");
    assert.equal(run("confirmScrollResumeStick"), false, "确认结束后恢复跟随标志已清理");
    assert.equal(run("followStick"), true, "确认结束后恢复跟随底部");
    assert.equal(
      state.messagesEl.scrollTop,
      state.messagesEl.scrollHeight - state.messagesEl.clientHeight,
      "后续正文 delta/done 正常跟随到底部（" + layout.label + "）",
    );
  }
});

test("P2 上翻阅读时 confirm_request 不抢占滚动，确认结束后保持上翻状态", async () => {
  const { state, calls, run } = await makeComboCtx();
  installSimpleMessagesLayout(state, { viewport: 600, imageHeight: 320 });
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  let releaseMedia;
  let releaseConfirm;
  const mediaGate = new Promise((resolve) => { releaseMedia = resolve; });
  const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
  state.sseEvents = async function* () {
    yield { type: "media", media: [{ name: "a.png" }, { name: "b.png" }] };
    await mediaGate;
    yield { type: "confirm_request", id: "c1", title: "确认" };
    await confirmGate;
    yield { type: "confirm_done", id: "c1", approved: true };
    yield { type: "done" };
  };
  state.inputEl.value = "上翻确认";
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => state.messagesEl.querySelectorAll(".chat-image").length === 2);
  // 模拟用户在确认请求到达前上翻阅读：脱离底部、隐藏提示按钮
  run("followStick = false");
  state.messagesEl.scrollTop = 20;
  state.scrollLatestBtn.classList.add("hidden");
  releaseMedia();
  await until(() => state.messagesEl.querySelector(".confirm-block"));
  assert.equal(state.messagesEl.scrollTop, 20, "上翻阅读时 confirm_request 不得抢占滚动位置");
  assert.equal(run("followStick"), false, "上翻阅读状态保持不变");
  assert.equal(run("confirmPendingCards.size"), 1, "上翻到达的确认请求仍登记为待确认卡片");
  assert.equal(run("confirmPinnedCards.size"), 0, "上翻阅读不自动纳入锁定");
  assert.equal(run("confirmScrollLocked()"), false, "上翻阅读不进入确认滚动锁");
  assert.equal(
    state.scrollLatestBtn.classList.contains("hidden"),
    false,
    "新内容亮出回到最新提示",
  );
  releaseConfirm();
  await until(() => calls.length >= 2);
  const history = [
    { role: "user", content: "上翻确认", ts: "t1" },
    { role: "assistant", content: "", media: [{ name: "a.png" }, { name: "b.png" }], ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(state.messagesEl.scrollTop, 20, "确认结束后不把上翻阅读的用户拽回底部");
  assert.equal(run("followStick"), false, "确认结束后仍保持上翻状态");
  assert.equal(run("confirmPendingCards.size"), 0, "确认结束后待确认集合清空");
  assert.equal(run("confirmPinnedCards.size"), 0, "确认结束后锁定集合为空");
  assert.equal(run("confirmScrollLocked()"), false);
});

test("P2 无媒体时确认卡片本就在视口内不被无谓推走", async () => {
  const { state, calls, run } = await makeComboCtx();
  installSimpleMessagesLayout(state, { viewport: 600 });
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  let releaseConfirm;
  const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
  state.sseEvents = async function* () {
    yield { type: "confirm_request", id: "c1", title: "确认" };
    await confirmGate;
    yield { type: "confirm_done", id: "c1", approved: true };
    yield { type: "delta", content: "完成" };
    yield { type: "done" };
  };
  state.inputEl.value = "直接确认";
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => state.messagesEl.querySelector(".confirm-block"));
  assertConfirmCardVisible(state, "无媒体 confirm_request 后");
  const cardTop = state.messagesEl.querySelector(".confirm-block").offsetTop;
  assert.equal(state.messagesEl.scrollTop, 0, "卡片原本可见时不得被无谓滚动");
  releaseConfirm();
  await until(() => calls.length >= 2);
  const history = [
    { role: "user", content: "直接确认", ts: "t1" },
    { role: "assistant", content: "完成", ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
  assert.equal(state.messagesEl.scrollTop, 0, "确认结束后卡片仍留在原位");
  assert.equal(state.messagesEl.querySelector(".confirm-block").offsetTop, cardTop, "卡片不被无谓推动");
  assert.equal(run("confirmScrollLocked()"), false);
  assert.equal(run("followStick"), true);
});

test("P2 悬浮输入框遮挡底部时确认卡片仍完整落在有效可见区", async () => {
  const { state, calls, run } = await makeComboCtx();
  installSimpleMessagesLayout(state, { viewport: 600, composerHeight: 96 });
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  // 长会话、无图片：12 条历史消息共 480px，加上新用户气泡与确认卡片，
  // 若按完整 600px 视口摆放会把卡片底边放到 600px 处、被输入框盖住。
  const seeded = [];
  for (let i = 0; i < 6; i++) {
    seeded.push({ role: "user", content: "旧问" + i, ts: "tq" + i });
    seeded.push({ role: "assistant", content: "旧答" + i, ts: "ta" + i });
  }
  run(`renderHistory(${JSON.stringify(seeded)})`);
  const clearsBefore = state.clearCount;
  let releaseConfirm;
  const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
  state.sseEvents = async function* () {
    yield { type: "confirm_request", id: "c1", title: "确认" };
    await confirmGate;
    yield { type: "confirm_done", id: "c1", approved: true };
    yield { type: "delta", content: "完成" };
    yield { type: "done" };
  };
  state.inputEl.value = "现在确认";
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => state.messagesEl.querySelector(".confirm-block"));
  const composerRect = state.composerBox.getBoundingClientRect();
  assert.equal(composerRect.top, 504, "输入框顶边为有效可见下界");
  const { top, bottom, visibleHeight } = assertConfirmCardVisible(state, "输入框遮挡下 confirm_request 后");
  assert.equal(visibleHeight, 504, "有效可见高度扣除输入框占用");
  const scrollTop = state.messagesEl.scrollTop;
  assert.equal(top >= scrollTop, true, "卡片顶部落在有效可见区内");
  assert.equal(bottom <= scrollTop + 504, true, "卡片底部与操作按钮避开输入框");
  assert.ok(bottom > scrollTop + visibleHeight - 1, "卡片应贴近有效可见区底部，未被滚到输入框下方");
  // 等待期间后续事件同样不能把卡片顶进输入框遮挡区
  run("followBottom()");
  state.messagesEl.dispatch("scroll");
  assertConfirmCardVisible(state, "输入框遮挡下等待期间");
  releaseConfirm();
  await until(() => calls.length >= 2);
  const history = seeded.concat([
    { role: "user", content: "现在确认", ts: "t-new" },
    { role: "assistant", content: "完成", ts: "t-done" },
  ]);
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
  assert.equal(run("confirmPendingCards.size"), 0);
  assert.equal(run("confirmPinnedCards.size"), 0);
  assert.equal(run("followStick"), true);
  assert.equal(
    state.messagesEl.scrollTop,
    state.messagesEl.scrollHeight - state.messagesEl.clientHeight,
    "确认结束后恢复跟随底部",
  );
});

test("P2 上翻后点击回到最新会锁定待确认卡片并展示，确认结束后恢复跟随", async () => {
  for (const path of ["scrollBottom", "scrollLatestBtn"]) {
    const { state, calls, run } = await makeComboCtx();
    installSimpleMessagesLayout(state, { viewport: 600, imageHeight: 260 });
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    let releaseMedia;
    let releaseConfirm;
    const mediaGate = new Promise((resolve) => { releaseMedia = resolve; });
    const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
    state.sseEvents = async function* () {
      yield { type: "media", media: [{ name: "a.png" }, { name: "b.png" }] };
      await mediaGate;
      yield { type: "confirm_request", id: "c1", title: "确认" };
      await confirmGate;
      yield { type: "confirm_done", id: "c1", approved: true };
      yield { type: "delta", content: "确认了" };
      yield { type: "done" };
    };
    state.inputEl.value = "上翻后回最新";
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => state.messagesEl.querySelectorAll(".chat-image").length === 2);
    // 确认请求到达前上翻阅读：脱离底部
    run("followStick = false");
    state.messagesEl.scrollTop = 0;
    state.scrollLatestBtn.classList.add("hidden");
    releaseMedia();
    await until(() => state.messagesEl.querySelector(".confirm-block"));
    assert.equal(run("confirmPendingCards.size"), 1, "上翻到达的确认请求登记为待确认");
    assert.equal(run("confirmPinnedCards.size"), 0, "上翻时不自动纳入锁定");
    assert.equal(run("confirmScrollLocked()"), false, "上翻时不自动锁定");
    assert.equal(state.messagesEl.scrollTop, 0, "上翻时不抢占滚动");
    assert.equal(state.scrollLatestBtn.classList.contains("hidden"), false, "亮出回到最新提示");
    const bottomTop = state.messagesEl.scrollHeight - state.messagesEl.clientHeight;
    assert.equal(bottomTop > 0, true, "两张高图使消息区可继续向下滚动");
    // 用户主动回到最新：把待确认卡片纳入锁定并优先展示，不直接滚到底
    if (path === "scrollBottom") run("scrollBottom()");
    else state.scrollLatestBtn.click();
    assert.equal(run("confirmPendingCards.size"), 1);
    assert.equal(run("confirmPinnedCards.size"), 1, "回到最新后待确认卡片纳入锁定");
    assert.equal(run("confirmScrollLocked()"), true, "进入自动跟随确认卡片锁");
    assert.equal(run("confirmScrollResumeStick"), true, "记录最终跟随意图");
    assert.equal(run("followStick"), true, "回到最新后处于跟随状态");
    assert.equal(state.scrollLatestBtn.classList.contains("hidden"), true, "隐藏回到最新提示");
    assert.equal(state.messagesEl.scrollTop < bottomTop, true, "不得直接滚到底部把卡片滚走");
    assertConfirmCardVisible(state, "回到最新后（" + path + "）");
    // 锁定期间滚动事件（程序化滚动）不得把跟随状态误判成上翻
    state.messagesEl.dispatch("scroll");
    assert.equal(run("followStick"), true, "锁定期间滚动事件不改变跟随状态");
    assertConfirmCardVisible(state, "滚动事件后（" + path + "）");
    releaseConfirm();
    await until(() => calls.length >= 2);
    const history = [
      { role: "user", content: "上翻后回最新", ts: "t1" },
      { role: "assistant", content: "确认了", media: [{ name: "a.png" }, { name: "b.png" }], ts: "t2" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
    await sendP;
    await flush();
    assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
    assert.equal(run("confirmPendingCards.size"), 0);
    assert.equal(run("confirmPinnedCards.size"), 0);
    assert.equal(run("followStick"), true, "确认结束后恢复跟随底部");
    assert.equal(
      state.messagesEl.scrollTop,
      state.messagesEl.scrollHeight - state.messagesEl.clientHeight,
      "确认结束后滚到底部（" + path + "）",
    );
  }
});

test("P2 超高确认卡片以操作区为目标保证按钮完整可见", async () => {
  // 复现：消息区 400px、输入框 96px（有效可见高 304px）、确认卡片高 340px、
  // 两张图各 140px。滚到底部时卡片位于 -332~8px，旧逻辑只看卡片底边在可见区内
  // 就返回，操作按钮被截断；现在应以 .confirm-actions 完整可见为目标。
  const { state, calls, run } = await makeComboCtx();
  installSimpleMessagesLayout(state, {
    viewport: 400,
    composerHeight: 96,
    imageHeight: 140,
    confirmHeight: 340,
    confirmActionsHeight: 48,
  });
  state.currentSession = "s1";
  state.sessionEpoch = 2;
  state.renderedFp = "0|";
  run("renderHistory([])");
  const clearsBefore = state.clearCount;
  let releaseConfirm;
  const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
  state.sseEvents = async function* () {
    yield { type: "media", media: [{ name: "a.png" }, { name: "b.png" }] };
    yield { type: "confirm_request", id: "c1", title: "确认" };
    await confirmGate;
    yield { type: "confirm_done", id: "c1", approved: true };
    yield { type: "delta", content: "确认了" };
    yield { type: "done" };
  };
  state.inputEl.value = "超高卡片";
  const sendP = run('sendMessageNow("s1")');
  assert.equal(calls.length, 1);
  calls[0].deferred.resolve(okJson({ messages: [] }));
  await until(() => state.messagesEl.querySelector(".confirm-block"));
  assert.equal(state.composerBox.getBoundingClientRect().top, 304, "输入框顶边为有效可见下界");
  assertConfirmActionsVisible(state, "超高卡片 confirm_request 后");
  // 用户手动滚回底部：旧逻辑会把卡片放到 -332~8px，操作按钮被输入框遮挡
  state.messagesEl.scrollTop = state.messagesEl.scrollHeight;
  run("scrollBottom()");
  assertConfirmActionsVisible(state, "超高卡片 scrollBottom 后");
  // 手动滚到底并派发 scroll 事件后同样以操作区可见为准
  state.messagesEl.scrollTop = state.messagesEl.scrollHeight;
  state.messagesEl.dispatch("scroll");
  assertConfirmActionsVisible(state, "超高卡片滚到底 scroll 事件后");
  assert.equal(run("followStick"), true, "锁定期间用户滚到底保持跟随");
  releaseConfirm();
  await until(() => calls.length >= 2);
  const history = [
    { role: "user", content: "超高卡片", ts: "t1" },
    { role: "assistant", content: "确认了", media: [{ name: "a.png" }, { name: "b.png" }], ts: "t2" },
  ];
  calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
  await sendP;
  await flush();
  assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
  assert.equal(run("confirmPendingCards.size"), 0);
  assert.equal(run("confirmPinnedCards.size"), 0);
  assert.equal(run("followStick"), true, "确认结束后恢复跟随底部");
  assert.equal(
    state.messagesEl.scrollTop,
    state.messagesEl.scrollHeight - state.messagesEl.clientHeight,
    "确认结束后滚到底部",
  );
});

test("P3 确认锁定期间用户再次上翻解除跟随并保留阅读位置，滚回底部重新锁定", async () => {
  for (const mode of ["stay-up", "scroll-back"]) {
    const { state, calls, run } = await makeComboCtx();
    installSimpleMessagesLayout(state, { viewport: 600, imageHeight: 320 });
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    let releaseMedia;
    let releaseConfirm;
    const mediaGate = new Promise((resolve) => { releaseMedia = resolve; });
    const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
    state.sseEvents = async function* () {
      yield { type: "media", media: [{ name: "a.png" }, { name: "b.png" }] };
      await mediaGate;
      yield { type: "confirm_request", id: "c1", title: "确认" };
      await confirmGate;
      yield { type: "confirm_done", id: "c1", approved: true };
      yield { type: "delta", content: "确认了" };
      yield { type: "done" };
    };
    state.inputEl.value = "再次上翻";
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => state.messagesEl.querySelectorAll(".chat-image").length === 2);
    // 上翻阅读 → confirm_request 到达（未自动锁定）
    run("followStick = false");
    state.messagesEl.scrollTop = 20;
    state.scrollLatestBtn.classList.add("hidden");
    releaseMedia();
    await until(() => state.messagesEl.querySelector(".confirm-block"));
    assert.equal(run("confirmPendingCards.size"), 1);
    assert.equal(run("confirmPinnedCards.size"), 0);
    // 点击回到最新：进入 pinned 锁定
    run("scrollBottom()");
    assert.equal(run("confirmPinnedCards.size"), 1);
    assert.equal(run("confirmScrollLocked()"), true);
    assert.equal(run("followStick"), true);
    assert.equal(run("confirmScrollResumeStick"), true);
    assertConfirmCardVisible(state, "回到最新后（" + mode + "）");
    assert.equal(state.messagesEl.scrollTop, 20, "卡片已可见时回到最新不跳动");
    // 锁定期间用户再次主动上翻：改变 scrollTop 并派发 scroll
    state.messagesEl.scrollTop = 0;
    state.messagesEl.dispatch("scroll");
    assert.equal(state.messagesEl.scrollTop, 0, "保持用户上翻后的阅读位置");
    assert.equal(run("confirmPinnedCards.size"), 0, "用户上翻立即解除自动跟随锁定");
    assert.equal(run("confirmPendingCards.size"), 1, "待确认卡片记录保留");
    assert.equal(run("confirmScrollResumeStick"), false, "清除跟随收尾意图");
    assert.equal(run("followStick"), false, "上翻后 followStick=false");
    assert.equal(run("confirmScrollLocked()"), false);
    assert.equal(state.scrollLatestBtn.classList.contains("hidden"), false, "亮出回到最新提示");
    if (mode === "scroll-back") {
      // 锁定期间主动滚回底部：重新纳入锁定并优先展示确认卡片
      const bottomTop = state.messagesEl.scrollHeight - state.messagesEl.clientHeight;
      state.messagesEl.scrollTop = bottomTop;
      state.messagesEl.dispatch("scroll");
      assert.equal(run("confirmPinnedCards.size"), 1, "滚回底部后重新纳入锁定");
      assert.equal(run("confirmPendingCards.size"), 1);
      assert.equal(run("confirmScrollLocked()"), true);
      assert.equal(run("followStick"), true);
      assert.equal(run("confirmScrollResumeStick"), true);
      assert.equal(state.messagesEl.scrollTop < bottomTop, true, "优先展示确认卡片而非停到底部");
      assertConfirmCardVisible(state, "滚回底部重新锁定后");
      assert.equal(state.scrollLatestBtn.classList.contains("hidden"), true, "重新锁定隐藏提示");
      // 锁定期间位置未变的 scroll 事件仍是程序化事件，不解除跟随
      state.messagesEl.dispatch("scroll");
      assert.equal(run("followStick"), true);
      assert.equal(run("confirmPinnedCards.size"), 1);
    }
    releaseConfirm();
    await until(() => calls.length >= 2);
    const history = [
      { role: "user", content: "再次上翻", ts: "t1" },
      { role: "assistant", content: "确认了", media: [{ name: "a.png" }, { name: "b.png" }], ts: "t2" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
    await sendP;
    await flush();
    assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
    assert.equal(run("confirmPendingCards.size"), 0);
    assert.equal(run("confirmPinnedCards.size"), 0);
    if (mode === "stay-up") {
      assert.equal(state.messagesEl.scrollTop, 0, "确认结束后不把上翻用户拉到底部");
      assert.equal(run("followStick"), false, "确认结束后保持上翻状态");
    } else {
      assert.equal(run("followStick"), true, "确认结束后恢复跟随底部");
      assert.equal(
        state.messagesEl.scrollTop,
        state.messagesEl.scrollHeight - state.messagesEl.clientHeight,
        "确认结束后滚到底部",
      );
    }
  }
});

test("P2 锁定期间小幅上翻按方向解除锁定不被 nearBottom 容差拉回", async () => {
  // 复现：视口 400、输入框 96（有效可见高 304）、确认卡片高 340、两张图各 140。
  // 操作区贴底且高 24 时，卡片滚到底后距 scrollHeight 仅 16px，旧逻辑用
  // nearBottom() 的 80px 容差判断，单次上翻 10/40/64px 都会被当作回到底部
  // 重新 pin；按方向优先后，scrollTop 变小即解除锁定且不再被容差拉回。
  for (const upStep of [10, 40, 64]) {
    const { state, calls, run } = await makeComboCtx();
    installSimpleMessagesLayout(state, {
      viewport: 400,
      composerHeight: 96,
      imageHeight: 140,
      confirmHeight: 340,
      confirmActionsHeight: 24,
    });
    state.currentSession = "s1";
    state.sessionEpoch = 2;
    state.renderedFp = "0|";
    run("renderHistory([])");
    const clearsBefore = state.clearCount;
    let releaseConfirm;
    const confirmGate = new Promise((resolve) => { releaseConfirm = resolve; });
    state.sseEvents = async function* () {
      yield { type: "media", media: [{ name: "a.png" }, { name: "b.png" }] };
      yield { type: "confirm_request", id: "c1", title: "确认" };
      await confirmGate;
      yield { type: "confirm_done", id: "c1", approved: true };
      yield { type: "delta", content: "确认了" };
      yield { type: "done" };
    };
    state.inputEl.value = "小幅上翻";
    const sendP = run('sendMessageNow("s1")');
    assert.equal(calls.length, 1);
    calls[0].deferred.resolve(okJson({ messages: [] }));
    await until(() => state.messagesEl.querySelector(".confirm-block"));
    assertConfirmActionsVisible(state, "初始锁定 actions（" + upStep + "px）");
    // 先在锁定状态下向下滚回底部：方向向上（scrollTop 增大）且 nearBottom 为真，
    // 保持/恢复锁定并把操作区重新摆到有效可见区内。
    state.messagesEl.scrollTop = state.messagesEl.scrollHeight;
    state.messagesEl.dispatch("scroll");
    assert.equal(run("confirmPinnedCards.size"), 1, "锁定期间向下滚到底保持锁定");
    assert.equal(run("confirmScrollLocked()"), true);
    assert.equal(run("followStick"), true, "向下滚回底部恢复跟随");
    assert.equal(run("confirmPendingCards.size"), 1);
    assertConfirmActionsVisible(state, "向下滚到底后 actions（" + upStep + "px）");
    assert.equal(state.scrollLatestBtn.classList.contains("hidden"), true, "回到最新提示隐藏");
    const startScrollTop = state.messagesEl.scrollTop;
    // 连续上翻 12 次：每次都不能被拉回，且第一次即解除锁定
    for (let i = 0; i < 12; i++) {
      const before = state.messagesEl.scrollTop;
      const want = Math.max(0, before - upStep);
      state.messagesEl.scrollTop = want;
      state.messagesEl.dispatch("scroll");
      assert.equal(
        state.messagesEl.scrollTop,
        want,
        "单次上翻 " + upStep + "px 第 " + (i + 1) + " 次不得被拉回",
      );
      assert.equal(run("confirmPinnedCards.size"), 0, "上翻立即清空 pinned（第 " + (i + 1) + " 次）");
      assert.equal(run("confirmScrollLocked()"), false, "上翻后确认锁解除（第 " + (i + 1) + " 次）");
      assert.equal(run("confirmPendingCards.size"), 1, "待确认记录保留（第 " + (i + 1) + " 次）");
      assert.equal(run("confirmScrollResumeStick"), false, "上翻清除跟随收尾意图");
      assert.equal(run("followStick"), false, "上翻后 followStick=false（第 " + (i + 1) + " 次）");
      assert.equal(
        state.scrollLatestBtn.classList.contains("hidden"),
        false,
        "上翻后回到最新提示可见（第 " + (i + 1) + " 次）",
      );
    }
    assert.equal(state.messagesEl.scrollTop < startScrollTop, true, "连续上翻后 scrollTop 持续减小");
    // 可继续上翻到卡片顶部说明区域，仍不会被容差拉回
    state.messagesEl.scrollTop = 0;
    state.messagesEl.dispatch("scroll");
    assert.equal(state.messagesEl.scrollTop, 0, "可上翻到卡片顶部说明且不被拉回");
    const card = state.messagesEl.querySelector(".confirm-block");
    const cardRect = card.getBoundingClientRect();
    const viewRect = state.messagesEl.getBoundingClientRect();
    assert.equal(cardRect.top - viewRect.top >= 0, true, "卡片顶部说明区域已进入视口");
    assert.equal(cardRect.top - viewRect.top < 304, true, "卡片顶部说明区域位于有效可见区内");
    assert.equal(run("confirmScrollLocked()"), false);
    assert.equal(run("confirmPendingCards.size"), 1);
    // 未锁定状态下主动滚回底部：真正到底部才重新纳入锁定并展示操作区
    state.messagesEl.scrollTop = state.messagesEl.scrollHeight;
    state.messagesEl.dispatch("scroll");
    assert.equal(run("confirmPinnedCards.size"), 1, "滚回底部后重新锁定");
    assert.equal(run("confirmScrollLocked()"), true);
    assert.equal(run("followStick"), true, "滚回底部恢复跟随");
    assert.equal(run("confirmPendingCards.size"), 1);
    assertConfirmActionsVisible(state, "滚回底部重新锁定 actions（" + upStep + "px）");
    assert.equal(state.scrollLatestBtn.classList.contains("hidden"), true, "重新锁定隐藏回到最新");
    releaseConfirm();
    await until(() => calls.length >= 2);
    const history = [
      { role: "user", content: "小幅上翻", ts: "t1" },
      { role: "assistant", content: "确认了", media: [{ name: "a.png" }, { name: "b.png" }], ts: "t2" },
    ];
    calls[1].deferred.resolve(okJson({ messages: history, updated_at: "read-2" }));
    await sendP;
    await flush();
    assert.equal(state.clearCount, clearsBefore, "确认边界不得触发整区重画");
    assert.equal(run("confirmPendingCards.size"), 0);
    assert.equal(run("confirmPinnedCards.size"), 0);
    assert.equal(run("followStick"), true, "确认结束后恢复跟随底部");
  }
});

test("空态引导：建议开场白保护已有草稿与附件，空输入时直接发送", async () => {
  const { state, run } = await makeComboCtx();
  run(CHUNKS.emptyHint);
  state.settleAttachmentReads = () => Promise.resolve();
  state.focusCount = 0;
  state.inputEl.focus = () => { state.focusCount += 1; };
  state.sendCalls = 0;
  state.sendMessage = () => { state.sendCalls += 1; };
  const hint = state.document.createElement("div");
  hint.className = "empty-hint";
  hint.id = "empty-hint";
  state.testHint = hint;
  run("fillEmptyHint(testHint)");

  assert.equal(hint.querySelectorAll(".empty-title").length, 1);
  assert.equal(domText(hint.querySelector(".empty-title")), "chat.emptyTitle");
  assert.equal(domText(hint.querySelector(".empty-desc")), "chat.emptyDesc");
  const suggestions = hint.querySelectorAll(".empty-suggestion");
  assert.equal(suggestions.length, 3, "提供三个建议开场白");
  assert.equal(domText(suggestions[1]), "chat.suggestion2");

  // 已有输入草稿：不覆盖输入框、不发送，只把焦点交回输入框。
  state.inputEl.value = "正在写的草稿";
  suggestions[0].click();
  assert.equal(state.inputEl.value, "正在写的草稿", "已有草稿不得被建议开场白覆盖");
  assert.equal(state.sendCalls, 0, "已有草稿时点击建议不得发送");
  assert.equal(state.focusCount, 1, "已有草稿时把焦点交回输入框");

  // 输入框为空但有待发送图片：不代发、不带附件发送。
  state.inputEl.value = "";
  state.pendingImages = [{ name: "a.png" }];
  suggestions[1].click();
  assert.equal(state.inputEl.value, "", "有待发送图片时不得填入建议");
  assert.equal(state.sendCalls, 0, "有待发送图片时不得发送");
  assert.equal(state.pendingImages.length, 1, "待发送图片保持不动");
  assert.equal(state.focusCount, 2);

  // 输入框为空但有待发送文件：同样保护。
  state.pendingImages = [];
  state.pendingFiles = [{ name: "b.txt" }];
  suggestions[2].click();
  assert.equal(state.inputEl.value, "", "有待发送文件时不得填入建议");
  assert.equal(state.sendCalls, 0, "有待发送文件时不得发送");
  assert.equal(state.pendingFiles.length, 1, "待发送文件保持不动");
  assert.equal(state.focusCount, 3);

  // 正在发送时不代发。
  state.pendingFiles = [];
  state.busy = true;
  suggestions[0].click();
  assert.equal(state.inputEl.value, "");
  assert.equal(state.sendCalls, 0, "忙碌时点击建议不得发送");
  state.busy = false;

  // 草稿与附件都清空后，建议开场白恢复一键填入并发送。
  suggestions[1].click();
  await flush();
  assert.equal(state.inputEl.value, "chat.suggestion2", "点击建议应填入对应开场白");
  assert.equal(state.sendCalls, 1, "空输入时点击建议直接发送");
});

test("空态角色设定入口：等待设置页时退出或切换栏目不再弹配置窗", async () => {
  const { state, run } = await makeCtx(["session"]);
  run(CHUNKS.emptyHint);
  state.stateJumpSeq = 0;
  state.activeSection = "";
  state.showSectionCalls = [];
  state.showSettingsSection = (name) => {
    state.showSectionCalls.push(name);
    state.activeSection = name;
    state.stateJumpSeq += 1;
  };
  state.settingsView = { classList: makeClassList(["hidden"]) };
  state.$ = (sel) => (sel === ".settings-nav-item.active" ? { dataset: { section: state.activeSection } } : makeElement());
  state.pluginsLoaded = true;
  state.pluginsLoading = false;
  state.pluginsLoadError = "";
  state.pluginsCache = [pluginObj("roleplay")];
  state.opened = [];
  state.openPluginConfig = (p) => { state.opened.push(p); };
  state.openSettingsWaiters = [];
  state.openSettingsCalls = 0;
  state.openSettings = () => {
    state.openSettingsCalls += 1;
    state.settingsView.classList.remove("hidden");
    return new Promise((resolve) => { state.openSettingsWaiters.push(resolve); });
  };
  state.document.createElement = (tag) => makeRichElement(tag);

  // 走真实入口：空态上的「调整角色设定」按钮触发 openCharacterSettings。
  const hint = state.document.createElement("div");
  state.testHint = hint;
  run("fillEmptyHint(testHint)");
  const persona = hint.querySelector(".empty-persona-btn");
  assert.ok(persona, "提供调整角色设定的入口");
  persona.click();
  await flush();
  assert.equal(state.showSectionCalls[0], "plugins", "角色设定入口先切到插件栏目");
  assert.equal(state.openSettingsCalls, 1, "角色设定入口应打开设置页");

  // 等待插件清单期间用户返回聊天：迟到的响应不得再弹配置窗。
  state.settingsView.classList.add("hidden");
  state.stateJumpSeq += 1;
  state.openSettingsWaiters.shift()();
  await flush();
  assert.equal(state.opened.length, 0, "退出设置后迟到的响应不得弹出配置窗");

  // 仅设置页被隐藏（序号未变）也不得弹出。
  state.settingsView.classList.remove("hidden");
  let pending = run("openCharacterSettings()");
  state.settingsView.classList.add("hidden");
  state.openSettingsWaiters.shift()();
  await pending;
  assert.equal(state.opened.length, 0, "设置页已关闭时迟到的响应不得弹出配置窗");

  // 等待期间切到别的栏目：不得在插件栏目之外弹配置窗。
  state.settingsView.classList.remove("hidden");
  pending = run("openCharacterSettings()");
  state.activeSection = "state";
  state.openSettingsWaiters.shift()();
  await pending;
  assert.equal(state.opened.length, 0, "切换栏目后迟到的响应不得弹出配置窗");

  // 留在插件栏目且设置页可见：正常打开 roleplay 配置。
  state.activeSection = "plugins";
  state.settingsView.classList.remove("hidden");
  pending = run("openCharacterSettings()");
  assert.equal(state.settingsView.classList.contains("hidden"), false);
  state.openSettingsWaiters.shift()();
  await pending;
  assert.equal(state.opened.length, 1, "留在插件栏目时应打开角色配置");
  assert.equal(state.opened[0].name, "roleplay");
});

test("标签页标题显示未读会话数：每次只读一次已读记录，排除当前查看与归档会话", async () => {
  const { state, run } = await makeCtx(["session"]);
  run(CHUNKS.unread);
  run(CHUNKS.tabTitle);
  state.readBaselineReady = true;
  state.currentSession = "s1";
  let visible = true;
  state.chatVisible = () => visible;
  state.parseTS = (s) => (s ? Date.parse(s) : 0);
  let map = { s1: 0, s2: 0, s3: 0 };
  let reads = 0;
  let saves = 0;
  state.readAtMap = () => {
    reads += 1;
    return JSON.parse(JSON.stringify(map));
  };
  state.saveReadAtMap = (m) => {
    saves += 1;
    map = m;
  };
  state.sessionsCache = [
    { id: "s1", last_message_at: "2026-01-01T00:00:01Z" },
    { id: "s2", last_message_at: "2026-01-01T00:00:02Z" },
    { id: "s3", last_message_at: "2026-01-01T00:00:03Z", archived_at: "2026-01-02T00:00:00Z" },
  ];

  run("updateTabTitle()");
  assert.equal(reads, 1, "一次计算只读取一次已读记录");
  assert.equal(saves, 0, "已有基线时不重复写回");
  assert.equal(state.document.title, 'app.titleUnread{"n":1}', "当前正在查看与归档的会话不计入未读标题");
  const unread = run("computeUnread()");
  assert.equal(unread.unreadIds.has("s3"), true, "归档会话仍保留未读点");
  assert.equal(unread.unreadIds.has("s1"), false, "当前查看的会话不算未读");
  assert.equal(unread.count, 1, "计数不含归档会话");

  visible = false;
  run("updateTabTitle()");
  assert.equal(state.document.title, 'app.titleUnread{"n":2}', "离开聊天区后当前会话也计入未读");
  assert.equal(reads, 3, "每次标题更新只读取一次已读记录");

  map = {
    s1: Date.parse("2026-01-01T00:00:01Z"),
    s2: Date.parse("2026-01-01T00:00:02Z"),
    s3: Date.parse("2026-01-01T00:00:03Z"),
  };
  visible = true;
  run("updateTabTitle()");
  assert.equal(state.document.title, "Wen Agent", "全部已读后恢复基础标题");

  // 首屏之后出现的新会话：会话很多时也只读一次记录、一次性写回基线，并计入未读。
  state.sessionsCache = [
    { id: "new", last_message_at: "2026-01-01T00:00:05Z" },
    ...Array.from({ length: 100 }, (_, i) => ({ id: "n" + i, last_message_at: "2026-01-01T00:00:05Z" })),
  ];
  map = {};
  reads = 0;
  saves = 0;
  run("updateTabTitle()");
  assert.equal(reads, 1, "会话多时也只读取一次已读记录");
  assert.equal(saves, 1, "新会话的基线一次性整份写回");
  assert.equal(Object.keys(map).length, 101, "每个新会话都立了基线");
  assert.equal(map.new, 0);
  assert.equal(state.document.title, 'app.titleUnread{"n":101}', "首屏之后出现的新会话按未读计入标题");
});

test("空态建议开场白：等待附件异步读取后再复查，不把刚读完的附件一起发送", async () => {
  const { state, run } = await makeComboCtx();
  run(CHUNKS.attachQueue);
  run(CHUNKS.attachSettle);
  run(CHUNKS.emptyHint);
  state.MAX_IMAGES = 4;
  state.MAX_IMAGE_BYTES = 5 * 1024 * 1024;
  state.MAX_IMAGE_TOTAL = 10 * 1024 * 1024;
  state.MAX_FILES = 4;
  state.MAX_FILE_BYTES = 20 * 1024 * 1024;
  state.MAX_FILE_TOTAL = 40 * 1024 * 1024;
  state.URL = { createObjectURL: () => "blob:test", revokeObjectURL() {} };
  state.pendingReaders = [];
  state.FileReader = class {
    readAsDataURL() {
      state.pendingReaders.push(this);
    }
  };
  state.imageReadPromise = Promise.resolve();
  state.fileReadPromise = Promise.resolve();
  state.currentSession = "s1";
  state.sessionEpoch = 0;
  state.focusCount = 0;
  state.inputEl.focus = () => { state.focusCount += 1; };
  state.sendCalls = 0;
  state.sendMessage = () => { state.sendCalls += 1; };

  const hint = state.document.createElement("div");
  state.testHint = hint;
  run("fillEmptyHint(testHint)");
  const suggestions = hint.querySelectorAll(".empty-suggestion");

  // 图片异步读取期间点击建议：等读取落地后复查，附件不能被带进发送。
  run('queueIncomingFiles([{ name: "a.png", type: "image/png", size: 4 }])');
  suggestions[0].click();
  await flush();
  assert.equal(state.pendingImages.length, 0, "读取完成前待发送列表仍为空");
  assert.equal(state.sendCalls, 0, "读取完成前不应提前发送");
  assert.equal(state.inputEl.value, "", "读取完成前不应先填入建议");
  assert.equal(state.pendingReaders.length, 1);
  state.pendingReaders[0].result = "data:image/png;base64,AAAA";
  state.pendingReaders[0].onload();
  await flush();
  assert.equal(state.pendingImages.length, 1, "图片读取完成进入待发送列表");
  assert.equal(state.inputEl.value, "", "附件读取完成后不得填入建议");
  assert.equal(state.sendCalls, 0, "图片读完后不得与建议一起发送");
  assert.equal(state.focusCount, 1, "有附件时把焦点交回输入框");

  // 普通文件异步读取期间点击建议：同样保护。
  state.pendingImages = [];
  state.inputEl.value = "";
  const fileReaderIndex = state.pendingReaders.length;
  run('queueIncomingFiles([{ name: "b.txt", type: "text/plain", size: 4 }])');
  suggestions[1].click();
  await flush();
  assert.equal(state.sendCalls, 0, "文件读取完成前不应发送");
  state.pendingReaders[fileReaderIndex].result = "data:text/plain;base64,AAAA";
  state.pendingReaders[fileReaderIndex].onload();
  await flush();
  assert.equal(state.pendingFiles.length, 1, "文件读取完成进入待发送列表");
  assert.equal(state.inputEl.value, "", "文件读完后不得填入建议");
  assert.equal(state.sendCalls, 0, "文件读完后不得与建议一起发送");
  assert.equal(state.focusCount, 2, "有文件时把焦点交回输入框");

  // 等待附件读取期间用户输入了草稿：读取没有产生有效附件，只有草稿复查能拦住发送。
  state.pendingFiles = [];
  state.inputEl.value = "";
  const draftReaderIndex = state.pendingReaders.length;
  run('queueIncomingFiles([{ name: "c.png", type: "image/png", size: 4 }])');
  suggestions[2].click();
  await flush();
  state.inputEl.value = "等待期间写的草稿";
  state.pendingReaders[draftReaderIndex].result = "invalid-without-comma";
  state.pendingReaders[draftReaderIndex].onload();
  await flush();
  assert.equal(state.pendingImages.length, 0, "读取结果无效时不会进入待发送列表");
  assert.equal(state.inputEl.value, "等待期间写的草稿", "等待期间输入的草稿不得被建议覆盖");
  assert.equal(state.sendCalls, 0, "有草稿时不得发送建议");

  // 等待附件读取期间会话发生变化：读取没有产生有效附件，只有会话复查能拦住发送。
  state.pendingImages = [];
  state.inputEl.value = "";
  state.currentSession = "s1";
  const sessionReaderIndex = state.pendingReaders.length;
  run('queueIncomingFiles([{ name: "d.png", type: "image/png", size: 4 }])');
  suggestions[0].click();
  await flush();
  state.currentSession = "s2";
  state.sessionEpoch += 1;
  state.pendingReaders[sessionReaderIndex].result = "invalid-without-comma";
  state.pendingReaders[sessionReaderIndex].onload();
  await flush();
  assert.equal(state.pendingImages.length, 0, "读取结果无效时不会进入待发送列表");
  assert.equal(state.inputEl.value, "", "等待期间切换会话后不得填入建议");
  assert.equal(state.sendCalls, 0, "等待期间切换会话后不得发送");

  // 草稿与附件都清空、会话未变时，建议开场白恢复一键填入并发送。
  state.pendingImages = [];
  state.pendingFiles = [];
  state.inputEl.value = "";
  state.currentSession = "s1";
  suggestions[1].click();
  await flush();
  assert.equal(state.inputEl.value, "chat.suggestion2", "点击建议应填入对应开场白");
  assert.equal(state.sendCalls, 1, "读取完成且无草稿附件时直接发送");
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
