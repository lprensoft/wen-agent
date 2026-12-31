"use strict";

// 会话过期（或被踢下线）后，任何一个接口都会返回 401。在这里统一接住并回到登录页，
// 否则界面会表现为「所有操作都静默失败」。包一层 fetch 而不是在每个调用点判断，
// 是因为调用点有二十多处，漏掉一处就是一个查不出来的怪毛病。
const rawFetch = window.fetch.bind(window);
window.fetch = async (input, init) => {
  const res = await rawFetch(input, init);
  if (res.status === 401 && location.pathname !== "/login.html") {
    location.replace("/login.html");
  }
  return res;
};

const $ = (sel) => document.querySelector(sel);

// 插件的名称、说明与配置项文字由服务端下发，当前语言随请求带过去。服务端不记
// 任何人的语言：同一个服务可能同时连着一个中文浏览器和一个英文的 wen config，
// 谁后到谁就会改掉先到的人的界面。
function withLang(url) {
  return url + (url.includes("?") ? "&" : "?") + "lang=" + encodeURIComponent(I18N.lang);
}

// errText 把异常翻成可直接展示给用户的一句话。服务端返回的 error 原样保留（调用方
// 已把它包进 Error.message）；断网或服务不可达时 fetch 抛出的 TypeError 各浏览器
// 措辞不同，统一换成一句能看懂的提示。
function isNetworkError(e) {
  if (!e) return false;
  const msg = String(e.message || "");
  if (e.name === "TypeError") {
    return msg === "" || /fetch|network|load failed|connection|socket/i.test(msg);
  }
  return /networkerror|failed to fetch|load failed|network request failed/i.test(msg);
}

function errText(e) {
  if (e === null || e === undefined) return t("common.unknownError");
  if (typeof e === "string") return e || t("common.unknownError");
  if (isNetworkError(e)) return t("common.networkError");
  return e.message || t("common.unknownError");
}

// ---------- 全局轻提示（toast） ----------
// 不拦截点击、可堆叠、自动消失；同一文案重复触发时只重置计时器，不无限堆叠。
const TOAST_TTL = 4000;
const TOAST_MAX = 4;
const toastEntries = new Map(); // kind|msg -> { el, timer }

function dismissToast(key) {
  const entry = toastEntries.get(key);
  if (!entry) return;
  clearTimeout(entry.timer);
  if (entry.el && entry.el.parentNode) entry.el.remove();
  toastEntries.delete(key);
}

function showToast(msg, kind = "info") {
  if (!msg) return;
  const container = $("#toast-container");
  if (!container) return;
  const k = kind === "success" || kind === "error" ? kind : "info";
  const key = k + "|" + msg;
  const existing = toastEntries.get(key);
  if (existing) {
    clearTimeout(existing.timer);
    existing.timer = setTimeout(() => dismissToast(key), TOAST_TTL);
    return;
  }
  while (toastEntries.size >= TOAST_MAX) {
    dismissToast(toastEntries.keys().next().value);
  }
  const el = document.createElement("div");
  el.className = "toast toast-" + k;
  el.setAttribute("role", k === "error" ? "alert" : "status");
  el.textContent = msg;
  container.appendChild(el);
  const timer = setTimeout(() => dismissToast(key), TOAST_TTL);
  toastEntries.set(key, { el, timer });
}

// ---------- 弹窗焦点管理 ----------
// 所有 modal-overlay 与图片查看器共用一叠：打开时记住触发元素并把焦点移入，
// Tab/Shift+Tab 只在最上层循环，关闭时把焦点还给触发元素（若它还在 DOM 里）。
const modalFocusStack = [];

// canFocusTarget 判断元素此刻能否真正接住焦点：脱离 DOM、被隐藏、禁用或没有
// 布局盒子的都不算，否则兜底焦点会落空。
function canFocusTarget(el) {
  if (!el || !document.contains(el) || typeof el.focus !== "function" || el.disabled) return false;
  if (el.closest(".hidden")) return false;
  return el.getClientRects().length > 0;
}

// defaultModalFallbackFocus 在触发元素已被列表重渲染移除时给出一个稳定落点：
// 设置页里回当前栏目入口，聊天界面回设置按钮或输入框。
function defaultModalFallbackFocus() {
  const view = $("#settings-view");
  const candidates = [];
  if (view && !view.classList.contains("hidden")) {
    candidates.push($(".settings-nav-item.active"), $("#plugin-search"), $("#btn-settings-back"));
  } else {
    candidates.push($("#btn-settings"), $("#input"));
  }
  return candidates.find(canFocusTarget) || null;
}

function focusableIn(root) {
  const selector = 'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])';
  return [...root.querySelectorAll(selector)].filter((el) => {
    if (el.disabled || el.hidden) return false;
    if (el.getAttribute("aria-hidden") === "true") return false;
    if (el.closest(".hidden")) return false;
    // tabindex="-1" 的控件（如数字步进器）不进 Tab 循环，但仍可被点击。
    if (el.tabIndex < 0) return false;
    const style = window.getComputedStyle(el);
    return style.display !== "none" && style.visibility !== "hidden" && el.getClientRects().length > 0;
  });
}

function pushModalFocus(overlay, initialTarget, fallback) {
  if (!overlay) return;
  const existing = modalFocusStack.find((item) => item.overlay === overlay);
  if (existing) {
    if (fallback) existing.fallback = fallback;
  } else {
    const active = document.activeElement;
    const prev = active && active !== document.body ? active : null;
    modalFocusStack.push({ overlay, prev, fallback: fallback || null });
  }
  const root = overlay.querySelector(".modal") || overlay;
  const items = focusableIn(root);
  const target = initialTarget || items[0] || root;
  if (target && typeof target.focus === "function") {
    if (target === root && !root.hasAttribute("tabindex")) root.setAttribute("tabindex", "-1");
    target.focus({ preventScroll: true });
  }
}

function popModalFocus(overlay) {
  let idx = -1;
  for (let i = modalFocusStack.length - 1; i >= 0; i--) {
    if (modalFocusStack[i].overlay === overlay) { idx = i; break; }
  }
  if (idx < 0) return;
  const item = modalFocusStack.splice(idx, 1)[0];
  if (idx !== modalFocusStack.length) return; // 关的不是最上层：焦点留给更上面那层
  const prev = item.prev;
  if (prev && document.contains(prev) && typeof prev.focus === "function") {
    prev.focus({ preventScroll: true });
    return;
  }
  // 触发元素可能随列表重渲染被换掉：先按调用方给的定位函数找回新元素，
  // 再退到当前栏目的稳定入口，焦点不落到 body。
  let target = null;
  if (typeof item.fallback === "function") {
    try {
      target = item.fallback();
    } catch {
      target = null;
    }
  }
  if (!canFocusTarget(target)) target = defaultModalFallbackFocus();
  if (target) target.focus({ preventScroll: true });
}

function topModalOverlay() {
  while (modalFocusStack.length) {
    const layer = modalFocusStack[modalFocusStack.length - 1];
    if (!document.contains(layer.overlay) || layer.overlay.classList.contains("hidden")) {
      modalFocusStack.pop();
      continue;
    }
    return layer.overlay;
  }
  return null;
}

document.addEventListener("keydown", (e) => {
  if (e.key !== "Tab") return;
  const overlay = topModalOverlay();
  const view = $("#settings-view");
  const settingsOpen = !!view && !view.classList.contains("hidden");
  const root = overlay ? (overlay.querySelector(".modal") || overlay) : (settingsOpen ? view : null);
  if (!root) return;
  const items = focusableIn(root);
  if (!items.length) {
    if (!root.hasAttribute("tabindex")) root.setAttribute("tabindex", "-1");
    e.preventDefault();
    root.focus({ preventScroll: true });
    return;
  }
  const active = document.activeElement;
  const idx = items.indexOf(active);
  if (e.shiftKey) {
    if (idx <= 0) {
      e.preventDefault();
      items[items.length - 1].focus();
    }
  } else if (idx === -1 || idx === items.length - 1) {
    e.preventDefault();
    items[0].focus();
  }
});

// 设置页可见时不让焦点跑进被遮住的 .app：inert 已挡住支持的浏览器，
// 这里兜住不支持 inert 的情况；盖在设置页上的弹窗不在 .app 里，要放行。
document.addEventListener("focusin", (e) => {
  const view = $("#settings-view");
  if (!view || view.classList.contains("hidden")) return;
  const target = e.target;
  if (!(target instanceof Element)) return;
  if (view.contains(target)) return;
  const modal = target.closest(".modal-overlay");
  if (modal && !modal.classList.contains("hidden")) return;
  const overlay = topModalOverlay();
  if (overlay && overlay.contains(target)) return;
  const back = $("#btn-settings-back");
  if (canFocusTarget(back)) back.focus({ preventScroll: true });
  else {
    view.setAttribute("tabindex", "-1");
    view.focus({ preventScroll: true });
  }
});

// 尊重系统「减少动态效果」偏好：滚动定位从 smooth 退回 auto。
const reducedMotionQuery = window.matchMedia("(prefers-reduced-motion: reduce)");
function motionBehavior() {
  return reducedMotionQuery.matches ? "auto" : "smooth";
}
const messagesEl = $("#messages");
const sessionListEl = $("#session-list");
const inputEl = $("#input");
const sendBtn = $("#btn-send");
const attachBtn = $("#btn-attach");
const imageInput = $("#image-input");
const pendingImagesEl = $("#pending-images");
const pendingFilesEl = $("#pending-files");
const scrollLatestBtn = $("#scroll-latest");

const MAX_IMAGES = 4;
const MAX_IMAGE_BYTES = 5 * 1024 * 1024;
const MAX_IMAGE_TOTAL = 10 * 1024 * 1024;
const MAX_FILES = 4;
const MAX_FILE_BYTES = 20 * 1024 * 1024;
const MAX_FILE_TOTAL = 40 * 1024 * 1024;
let pendingImages = []; // {name, mediaType, dataBase64, dataUrl, size}
let pendingFiles = [];  // {name, mediaType, dataBase64, size, url}
// 每个会话最近一次结果不确定或不可重试的失败草稿，按会话 ID 保存：历史重绘
// 或切走再切回来时能重新挂载恢复入口，直到用户恢复、放弃或在该会话重新发送。
let failedDrafts = new Map(); // sessionId -> { text, images, files, error }
let activeSendSession = ""; // 正在发送/重试的目标会话，删除它时要取消请求
const deletedSessions = new Set(); // 已删除的会话：迟到的失败收尾不得再写回草稿
let imageReadPromise = Promise.resolve();
let fileReadPromise = Promise.resolve();
let sending = false;

let currentSession = null; // 已成功加载并显示在屏幕上的 session id，也是发送目标
let currentDomain = ""; // 当前会话最后一条消息所属的可见域，供角色状态页折叠其它人格
// 正在请求的会话与请求序号：只有最新一次 selectSession 能提交，加载成功前
// currentSession/currentDomain 保持不变，避免屏幕是 A 而发送目标变成 B。
let pendingSelectId = null;
let sessionSelectSeq = 0;
// 已提交会话的代际：currentSession 提交、清空、新建时递增。
// 在途的后台同步/指纹校准发现代际变了就丢弃，不能把旧会话的数据写回来。
let sessionEpoch = 0;
let busy = false;          // 正在等待回复
let flowEpoch = 0;         // 发送/压缩等独占流程的代际：开始新流程即作废在途的后台轮询
let promptTurnId = 0;      // 当前发送轮次：补同步重绘时只保留这一轮的调试提示词块
let chatAbort = null;      // 进行中对话的中断控制器，非 null 表示可停止

// 发送按钮在等待回复期间变为「停止」，点击可中断本轮生成。
// 两个图标都在 DOM 里，由 .stop 决定显示哪个，因此这里只需切类。
function setSending(on) {
  if (on) flowEpoch++;
  busy = on;
  sendBtn.classList.toggle("stop", on);
  sendBtn.title = on ? t("chat.stop") : t("chat.send");
  sendBtn.setAttribute("aria-label", sendBtn.title);
}

// ---------- 主题（三段滑块：跟随系统 / 浅色 / 深色） ----------

const themeSeg = $("#theme-seg");
const darkMedia = window.matchMedia("(prefers-color-scheme: dark)");
let themeSetting = localStorage.getItem("wen-theme") || "system";

function applyTheme() {
  const dark = themeSetting === "dark" || (themeSetting === "system" && darkMedia.matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  themeSeg.dataset.active = themeSetting; // 滑块指示位置由 CSS 按此属性移动
  for (const btn of themeSeg.querySelectorAll(".theme-seg-btn")) {
    btn.classList.toggle("active", btn.dataset.themeOpt === themeSetting);
  }
}

themeSeg.addEventListener("click", (e) => {
  const btn = e.target.closest(".theme-seg-btn");
  if (!btn) return;
  themeSetting = btn.dataset.themeOpt;
  localStorage.setItem("wen-theme", themeSetting);
  applyTheme();
});
darkMedia.addEventListener("change", () => {
  if (themeSetting === "system") applyTheme();
});
applyTheme();

// ---------- 通用设置：聊天栏宽度 ----------
// 与主题同一套做法：JS 只写 data-chat-width 标记，三档的具体宽度写在 style.css 里，
// 免得同一组数值散在两处。首屏前由 index.html 的内联脚本先套上，避免布局跳动。

const chatWidthSeg = $("#chat-width-seg");
const chatWidthDesc = $("#chat-width-desc");

let chatWidthSetting = localStorage.getItem("wen-chat-width") || "medium";

function applyChatWidth(name) {
  chatWidthSetting = name;
  document.documentElement.dataset.chatWidth = name;
  localStorage.setItem("wen-chat-width", name);
  for (const btn of chatWidthSeg.querySelectorAll(".seg-btn")) {
    btn.classList.toggle("active", btn.dataset.width === name);
  }
  // 实际宽度取自计算样式而不是 JS 里的常量，改 CSS 就会跟着变
  const px = getComputedStyle(document.documentElement).getPropertyValue("--chat-width").trim();
  chatWidthDesc.textContent = t("settings.chatWidth.desc", { width: px });
}

chatWidthSeg.addEventListener("click", (e) => {
  const btn = e.target.closest(".seg-btn");
  if (btn) applyChatWidth(btn.dataset.width);
});
applyChatWidth(chatWidthSetting);

// ---------- 通用设置：界面语言 ----------
// 与主题、聊天栏宽度同一套三段控件，三态：跟随浏览器 / 中文 / English。
// 字典、自动识别与存储都在 i18n.js 里，这里只管按钮的选中态与切换后的重绘。
// 语言只存浏览器不上服务端：同一个服务可能一台电脑一台手机各用一种语言，
// 而服务端配置是共享的。

const langSeg = $("#lang-seg");

function markLangSeg() {
  for (const btn of langSeg.querySelectorAll(".seg-btn")) {
    btn.classList.toggle("active", btn.dataset.lang === I18N.setting);
  }
}

langSeg.addEventListener("click", (e) => {
  const btn = e.target.closest(".seg-btn");
  if (btn) I18N.set(btn.dataset.lang);
});
markLangSeg();

// ---------- 通用设置：桌面通知 ----------
// 通知权限只能由用户手势触发，所以「开」这一下同时申请授权；被拒绝就退回关闭，
// 并说明去浏览器站点设置里改。开关只存本机：换设备各开各的。

const notifySeg = $("#notify-seg");
const notifyDesc = $("#notify-desc");

function notifySetting() {
  return localStorage.getItem("wen-notify") === "on" ? "on" : "off";
}

function markNotifySeg() {
  // 页面与脚本可能不是同一版本（浏览器缓存了旧 HTML）：缺元素就整块跳过，
  // 不能让一个新控件把整个脚本带崩。
  if (!notifySeg || !notifyDesc) return;
  const on = notifySetting() === "on";
  for (const btn of notifySeg.querySelectorAll(".seg-btn")) {
    btn.classList.toggle("active", (btn.dataset.notify === "on") === on);
  }
  if (!("Notification" in window)) {
    notifyDesc.textContent = t("settings.notify.unsupported");
  } else if (on && Notification.permission !== "granted") {
    notifyDesc.textContent = t("settings.notify.blocked");
  } else {
    notifyDesc.textContent = t("settings.notify.desc");
  }
}

if (notifySeg) notifySeg.addEventListener("click", async (e) => {
  const btn = e.target.closest(".seg-btn");
  if (!btn) return;
  if (btn.dataset.notify === "on") {
    if (!("Notification" in window)) {
      markNotifySeg();
      return;
    }
    if (Notification.permission === "default") {
      await Notification.requestPermission();
    }
    localStorage.setItem("wen-notify", Notification.permission === "granted" ? "on" : "off");
  } else {
    localStorage.setItem("wen-notify", "off");
  }
  markNotifySeg();
});

markNotifySeg();

// ---------- 输入框工具条上的弹出菜单 ----------
// 筛选与模型切换共用一套开合逻辑：同时最多开一个，点击别处或按 Esc 关闭。

const openPopups = new Set();

function closePopups(except) {
  for (const p of openPopups) {
    if (p.menu === except) continue;
    p.menu.classList.add("hidden");
    p.chip.classList.remove("open");
    openPopups.delete(p);
  }
}

function togglePopup(chip, menu, build) {
  const willOpen = menu.classList.contains("hidden");
  closePopups(willOpen ? menu : null);
  if (!willOpen) {
    menu.classList.add("hidden");
    chip.classList.remove("open");
    return;
  }
  build();
  menu.classList.remove("hidden");
  chip.classList.add("open");
  openPopups.add({ chip, menu });
}

document.addEventListener("click", (e) => {
  if (!e.target.closest(".composer-anchor")) closePopups(null);
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") closePopups(null);
});

const checkIconSVG =
  '<svg class="menu-check" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" ' +
  'stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>';
const blankIconSVG = '<span class="menu-check"></span>';
const arrowIconSVG =
  '<svg class="menu-arrow" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" ' +
  'stroke-linecap="round" stroke-linejoin="round"><path d="M9 18l6-6-6-6"/></svg>';

// ---------- 显示内容筛选 ----------
// 纯展示开关：加在消息区上的类由 CSS 决定藏什么，因此对历史与正在流式输出的
// 内容一视同仁，切换时不需要重新渲染，也不会跟轮询的指纹比对打架。
// 唯一的例外是「提示词」——它还要让服务端开始采集，见 sendMessage。

const FILTERS = [
  { key: "prompt", labelKey: "chat.filter.prompt", noteKey: "chat.filter.promptNote" },
  { key: "tools", labelKey: "chat.filter.tools" },
  { key: "thinking", labelKey: "chat.filter.thinking" },
  { key: "heartbeat", labelKey: "chat.filter.heartbeat" },
];
const FILTER_DEFAULTS = { prompt: false, tools: true, thinking: true, heartbeat: true };

const filterChip = $("#btn-filter");
const filterMenu = $("#filter-menu");
let filters = loadFilters();

function loadFilters() {
  const saved = { ...FILTER_DEFAULTS };
  try {
    Object.assign(saved, JSON.parse(localStorage.getItem("wen-filters") || "{}"));
  } catch {
    // 存档损坏时退回默认值，不值得为此打断使用
  }
  return saved;
}

function applyFilters() {
  for (const f of FILTERS) {
    messagesEl.classList.toggle("hide-" + f.key, !filters[f.key]);
  }
  // 有项被关掉时点亮入口，否则「东西藏起来了」这件事本身看不出来
  const changed = FILTERS.some((f) => filters[f.key] !== FILTER_DEFAULTS[f.key]);
  filterChip.classList.toggle("filtered", changed);
  localStorage.setItem("wen-filters", JSON.stringify(filters));
}

function buildFilterMenu() {
  filterMenu.textContent = "";
  const title = document.createElement("div");
  title.className = "popup-title";
  title.textContent = t("chat.filterHeading");
  filterMenu.appendChild(title);

  for (const f of FILTERS) {
    const item = document.createElement("button");
    item.type = "button";
    item.className = "menu-item";
    item.innerHTML = filters[f.key] ? checkIconSVG : blankIconSVG;
    const label = document.createElement("span");
    label.className = "menu-grow";
    label.textContent = t(f.labelKey);
    item.appendChild(label);
    if (f.noteKey) {
      const note = document.createElement("span");
      note.className = "menu-note";
      note.textContent = t(f.noteKey);
      item.appendChild(note);
    }
    item.addEventListener("click", () => {
      filters[f.key] = !filters[f.key];
      applyFilters();
      buildFilterMenu(); // 就地重建，菜单保持展开便于连续勾选
    });
    filterMenu.appendChild(item);
  }
}

filterChip.addEventListener("click", () => togglePopup(filterChip, filterMenu, buildFilterMenu));
applyFilters();

// ---------- 模型快捷切换 ----------
// 快捷切换和设置页共享同一份模型快照与写入锁。

const modelChip = $("#btn-model");
const modelMenu = $("#model-menu");
const modelLabel = $("#model-label");
let subTimer = null;

function renderModelLabel() {
  const cur = (modelsDoc && modelsDoc.current) || {};
  if (!cur.provider) {
    modelLabel.textContent = t("chat.modelNone");
    modelChip.title = t("chat.modelTitle");
    return;
  }
  const p = modelsDoc.providers.find((x) => x.name === cur.provider);
  const m = p && (p.models || []).find((x) => x.id === cur.model);
  const text = cur.provider + " / " + ((m && m.name) || cur.model || "—");
  modelLabel.textContent = text;
  modelChip.title = t("chat.modelChipTitle", { name: text });
}

function buildModelMenu() {
  modelMenu.textContent = "";
  if (!modelsDoc) {
    const tip = document.createElement("div");
    tip.className = "popup-title";
    tip.textContent = t("chat.modelMenuLoading");
    modelMenu.appendChild(tip);
    loadModels().then(() => {
      if (modelsDoc && !modelMenu.classList.contains("hidden")) buildModelMenu();
    });
    return;
  }
  const cur = modelsDoc.current || {};
  const title = document.createElement("div");
  title.className = "popup-title";
  title.textContent = t("chat.modelMenuTitle");
  modelMenu.appendChild(title);

  for (const p of modelsDoc.providers) {
    const row = document.createElement("div");
    row.className = "menu-row";

    const item = document.createElement("button");
    item.type = "button";
    item.className = "menu-item";
    item.innerHTML = p.name === cur.provider ? checkIconSVG : blankIconSVG;
    const name = document.createElement("span");
    name.className = "menu-grow";
    name.textContent = p.name;
    item.appendChild(name);

    // 不可用的提供商置灰保留而非隐藏——不然会以为配置丢了
    const models = p.models || [];
    const reason = models.length === 0
      ? t("chat.modelNoModels")
      : !p.has_api_key ? t("chat.modelNoKey") : "";
    if (reason) {
      item.disabled = true;
      const note = document.createElement("span");
      note.className = "menu-note";
      note.textContent = reason;
      item.appendChild(note);
    } else {
      item.insertAdjacentHTML("beforeend", arrowIconSVG);
    }
    row.appendChild(item);

    if (!reason) {
      const sub = buildModelSubmenu(p, cur);
      sub.classList.add("hidden");
      row.appendChild(sub);
      const open = () => {
        clearTimeout(subTimer);
        for (const s of modelMenu.querySelectorAll(".menu-sub")) s.classList.add("hidden");
        sub.classList.remove("hidden");
        // 右侧放不下时翻到左边展开
        sub.classList.toggle("flip", sub.getBoundingClientRect().right > window.innerWidth - 8);
      };
      // 悬停展开，离开留一点余量：鼠标斜着移向子菜单时不该被判成「离开」
      row.addEventListener("mouseenter", open);
      row.addEventListener("mouseleave", () => {
        subTimer = setTimeout(() => sub.classList.add("hidden"), 220);
      });
      item.addEventListener("click", open); // 触摸设备没有悬停，点击也能展开
    }
    modelMenu.appendChild(row);
  }
}

function buildModelSubmenu(p, cur) {
  const sub = document.createElement("div");
  sub.className = "menu-sub";
  for (const m of p.models || []) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "menu-item";
    const active = p.name === cur.provider && m.id === cur.model;
    btn.innerHTML = active ? checkIconSVG : blankIconSVG;
    const label = document.createElement("span");
    label.className = "menu-grow";
    label.textContent = m.name || m.id;
    btn.appendChild(label);
    btn.title = m.id;
    btn.addEventListener("click", () => quickSwitchModel(p.name, m.id));
    sub.appendChild(btn);
  }
  return sub;
}

// 名字不能叫 switchModel：设置页的模型配置那节已经有一个同名函数，
// 而函数声明同名时后写的会覆盖先写的，两处都会调到设置页那个版本。
async function quickSwitchModel(provider, model) {
  if (modelsWriting) return;
  modelLabel.textContent = t("chat.modelSwitching");
  closePopups(null);
  try {
    await putModels({ provider, model }, "/api/models/current");
  } catch (e) {
    addError(t("chat.modelSwitchFailed", { msg: errText(e) }));
  }
}

modelChip.addEventListener("click", () => togglePopup(modelChip, modelMenu, buildModelMenu));

// ---------- Markdown 渲染 ----------

marked.setOptions({ gfm: true, breaks: true });

// ---------- 剪贴板：消息、代码块复制共用 ----------
async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch { /* 落到下面的兜底 */ }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  } catch {
    return false;
  }
}

function flashCopied(btn) {
  if (!btn) return;
  if (!btn.dataset.label) btn.dataset.label = btn.textContent;
  btn.textContent = t("chat.copied");
  clearTimeout(btn._copyTimer);
  btn._copyTimer = setTimeout(() => {
    btn.textContent = btn.dataset.label;
  }, 1500);
}

// 给每个代码块挂一个复制按钮。流式输出时每次重绘都会重建，内容变化不影响复制结果。
function decorateCodeBlocks(el) {
  for (const pre of el.querySelectorAll("pre")) {
    const parent = pre.parentNode;
    if (!parent || (parent.classList && parent.classList.contains("code-wrap"))) continue;
    const code = pre.querySelector("code");
    const wrap = document.createElement("div");
    wrap.className = "code-wrap";
    parent.insertBefore(wrap, pre);
    wrap.appendChild(pre);
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "code-copy";
    btn.textContent = t("chat.copyCode");
    btn.title = t("chat.copyCode");
    btn.setAttribute("aria-label", t("chat.copyCode"));
    btn.addEventListener("click", async (e) => {
      e.stopPropagation();
      if (await copyText(code ? code.textContent : pre.textContent)) flashCopied(btn);
    });
    wrap.appendChild(btn);
  }
}

function renderMarkdown(el, text) {
  // md-body 是 markdown 正文的共用排版类（标题、列表、代码块、表格）。
  // 聊天气泡与插件操作弹窗都靠它，样式只有一份。
  el.classList.add("md-body");
  el.innerHTML = DOMPurify.sanitize(marked.parse(text || ""));
  for (const a of el.querySelectorAll("a")) {
    a.target = "_blank";
    a.rel = "noopener noreferrer";
  }
  decorateCodeBlocks(el);
}

// ---------- 未读 ----------
// 已读位置存在浏览器而不是服务端：同一份会话可能同时开在几台设备上，服务端只存一个
// 「已读」会被另一台覆盖。代价是换设备或清缓存后旧会话会重新算一次未读。
const READ_KEY = "wen-read-at";

function readAtMap() {
  try {
    return JSON.parse(localStorage.getItem(READ_KEY)) || {};
  } catch {
    return {};
  }
}

function readAtOf(id) {
  const m = readAtMap();
  return id in m ? m[id] : null;
}

// parseTS 解析服务端时间。Go 的 RFC3339Nano 小数位不定长，有的浏览器只认三位，
// 先截到毫秒再交给 Date.parse；解析不出来按 0 处理（当作没有时间戳）。
function parseTS(s) {
  if (!s) return 0;
  const ts = Date.parse(String(s).replace(/(\.\d{3})\d+/, "$1"));
  return ts > 0 ? ts : 0;
}

// saveReadAtMap 把整份已读记录写回 localStorage；存不下就算了。
function saveReadAtMap(m) {
  try {
    localStorage.setItem(READ_KEY, JSON.stringify(m));
  } catch {
    // 存不下就算了：下次打开这个会话会再标一次
  }
}

// setReadAt 直接写已读位置；0 也是有效值，用来给还没有消息的旧会话立基线。
function setReadAt(id, ts) {
  const m = readAtMap();
  m[id] = ts;
  saveReadAtMap(m);
}

// markRead 把已读位置推到最后一条消息的时间戳上。只用服务端给的时间，不掺本地
// 时钟：浏览器快几分钟时，用 Date.now() 会把接下来那几分钟的消息一起吞掉。
function markRead(id, ts) {
  if (!id || !(ts > 0)) return;
  // 已读只允许前进：并发请求乱序返回时，旧快照不能把已读位置退回更早的时刻。
  const prev = readAtOf(id);
  if (prev !== null && prev > ts) return;
  setReadAt(id, ts);
  updateTabTitle();
}

// forgetRead 在删除会话时清掉位置，别让一个 id 永远留在 localStorage 里。
function forgetRead(id) {
  const m = readAtMap();
  if (!(id in m)) return;
  delete m[id];
  saveReadAtMap(m);
}

// 首屏加载时已经存在的会话都算「之前看过」；此后才出现的会话（心跳新建、IM 新开）
// 不能靠基线把它们的头一条消息冲掉，否则永远差一个未读点。
let readBaselineReady = false;

// computeUnread 用同一份已读记录一次性算出未读情况，供侧栏未读点与标签页标题
// 共用：避免每个会话都重新读取解析一遍 localStorage（会话多时会退化成 O(n²)）。
// 机器自发的一轮也算新内容，last_message_at 在轮次收尾与写注记时更新。
// unreadIds 含归档会话（展开已归档时仍显示未读点），count 只统计未归档会话。
function computeUnread() {
  const map = readAtMap();
  let changed = false;
  const unreadIds = new Set();
  let count = 0;
  for (const m of sessionsCache) {
    if (!m) continue;
    let at = Object.prototype.hasOwnProperty.call(map, m.id) ? map[m.id] : null;
    if (at === null) {
      // 首屏之后才出现的会话（IM 新开、心跳新建）：基线记 0，而且按未读处理，
      // 否则要等下一次刷新（通常是 30 秒后的轮询）。首屏已有的会话已由
      // renderSessions 的基线块写入，不会走到这里。
      map[m.id] = 0;
      changed = true;
      at = 0;
    }
    const viewing = m.id === currentSession && chatVisible();
    if (viewing) continue;
    if (parseTS(m.last_message_at) > at) {
      unreadIds.add(m.id);
      if (!m.archived_at) count += 1;
    }
  }
  if (changed) saveReadAtMap(map);
  return { unreadIds, count };
}

// readMarkOf 取这次拉回来的快照应该把已读推到哪。用 meta 上的 last_message_at——
// 它与未读判定是同一个基准；服务端在轮次收尾时才写它，比最后一条消息的 TS 晚几毫秒，
// 只拿消息 TS 会让刚看完的会话永远差一点点、反复亮未读。快照里若已含更新的消息，
// 取两者较大值。
function readMarkOf(data) {
  const msgs = (data && data.messages) || [];
  const fromMeta = data && data.meta ? parseTS(data.meta.last_message_at) : 0;
  const fromLast = msgs.length ? parseTS(msgs[msgs.length - 1].ts) : 0;
  return Math.max(fromMeta, fromLast);
}

// chatVisible 判断聊天区是不是真的在用户眼前：标签页可见，而且没有被设置页盖住。
// 已读只在内容真的显示之后推进，否则「开着设置页放一会儿」会悄悄读掉消息。
function chatVisible() {
  return !document.hidden && settingsView.classList.contains("hidden");
}

// 会话标题缓存，供桌面通知用；列表刷新时顺手更新。
const sessionTitles = new Map();

// ---------- Session 列表 ----------
// 侧栏支持搜索、置顶、重命名、归档与后台会话清理。置顶与归档是写在会话 meta
// 里的整理标记（PUT /api/sessions/{id}）；服务端 List 仍按「最近活跃」排序，
// 界面在此基础上把置顶排前、归档默认收起，不改变后台挑「最近活跃会话」的口径。

const sessionSearchEl = $("#session-search");
const btnArchivedEl = $("#btn-archived");
const archivedCountEl = $("#archived-count");
const btnCleanupBgEl = $("#btn-cleanup-bg");

let sessionsSeq = 0; // 列表刷新的序号，防止慢的旧响应盖掉新状态
let sessionsCache = [];
let sessionQuery = "";
let showArchived = false;
let sessionsLoadFailed = false; // 连续失败只提示一次，成功恢复后复位

const SESSION_ICONS = {
  pin: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/></svg>',
  rename: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4z"/></svg>',
  archive: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="4" rx="1"/><path d="M5 7v12a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V7"/><path d="M10 12h4"/></svg>',
  unarchive: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="4" rx="1"/><path d="M5 7v12a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V7"/><path d="M12 17v-7"/><polyline points="9 13 12 10 15 13"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6"/><path d="M14 11v6"/><path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2"/></svg>',
};

async function updateSessionMeta(id, patch) {
  const res = await fetch(`/api/sessions/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `HTTP ${res.status}`);
  }
  return res.json();
}

async function patchSession(id, patch) {
  try {
    await updateSessionMeta(id, patch);
    await loadSessions();
  } catch (err) {
    addSysBlock(t("session.updateFailed", { msg: errText(err) }));
  }
}

// ---------- 自绘确认弹窗（替代原生 confirm，样式统一、键盘可操作） ----------

const confirmModal = $("#confirm-modal");
let confirmResolve = null;

function askConfirm({ title, message, confirmLabel }) {
  return new Promise((resolve) => {
    if (confirmResolve) settleConfirm(false); // 上一张还没答就来了新的，旧的按取消收场
    confirmResolve = resolve;
    $("#confirm-title").textContent = title || "";
    $("#confirm-message").textContent = message || "";
    $("#btn-confirm-ok").textContent = confirmLabel || t("common.confirm");
    confirmModal.classList.remove("hidden");
    pushModalFocus(confirmModal, $("#btn-confirm-cancel"));
  });
}

function settleConfirm(result) {
  if (!confirmResolve) {
    confirmModal.classList.add("hidden");
    popModalFocus(confirmModal);
    return;
  }
  const resolve = confirmResolve;
  confirmResolve = null;
  confirmModal.classList.add("hidden");
  popModalFocus(confirmModal);
  resolve(result);
}

$("#btn-confirm-cancel").addEventListener("click", () => settleConfirm(false));
$("#btn-confirm-ok").addEventListener("click", () => settleConfirm(true));
confirmModal.addEventListener("mousedown", (e) => {
  if (e.target === confirmModal) settleConfirm(false);
});

// ---------- 重命名弹窗 ----------

const renameModal = $("#rename-modal");
const renameInput = $("#rename-input");
const renameErrorEl = $("#rename-error");
let renameTargetId = "";
let renameSaving = false;

function showRenameError(msg) {
  renameErrorEl.textContent = msg || "";
  renameErrorEl.classList.toggle("hidden", !msg);
}

function openRenameModal(m) {
  renameTargetId = m.id;
  renameInput.value = m.title || "";
  showRenameError("");
  renameModal.classList.remove("hidden");
  pushModalFocus(renameModal, renameInput);
  renameInput.select();
}

function closeRenameModal() {
  renameModal.classList.add("hidden");
  renameTargetId = "";
  popModalFocus(renameModal);
}

async function submitRename(e) {
  if (e) e.preventDefault();
  if (!renameTargetId || renameSaving) return;
  const title = renameInput.value.trim();
  if (!title) {
    showRenameError(t("session.renameEmpty"));
    renameInput.focus();
    return;
  }
  const saveBtn = $("#btn-rename-save");
  renameSaving = true;
  saveBtn.disabled = true;
  try {
    await updateSessionMeta(renameTargetId, { title });
    closeRenameModal();
    await loadSessions();
  } catch (err) {
    showRenameError(t("session.renameFailed", { msg: errText(err) }));
  } finally {
    renameSaving = false;
    saveBtn.disabled = false;
  }
}

$("#rename-form").addEventListener("submit", submitRename);
$("#btn-rename-close").addEventListener("click", closeRenameModal);
$("#btn-rename-cancel").addEventListener("click", closeRenameModal);
renameModal.addEventListener("mousedown", (e) => {
  if (e.target === renameModal) closeRenameModal();
});

// 删除成功后的统一清理：已删会话的迟到失败收尾不得再写回草稿；若它正在发送，
// 立即取消对应请求，避免继续往已删会话上产生副作用与界面残留。
function forgetDeletedSession(id) {
  deletedSessions.add(id);
  clearSessionNotice(id);
  releaseFailedDraft(id);
  if (activeSendSession === id && chatAbort) chatAbort.abort();
}

async function deleteSessionMeta(id) {
  const ok = await askConfirm({
    title: t("session.deleteTitle"),
    message: t("session.deleteConfirm"),
    confirmLabel: t("common.delete"),
  });
  if (!ok) return;
  try {
    const res = await fetch(withLang("/api/sessions/" + encodeURIComponent(id)), { method: "DELETE" });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || `HTTP ${res.status}`);
    }
  } catch (err) {
    showToast(t("session.deleteFailed", { msg: errText(err) }), "error");
    return;
  }
  if (currentSession === id) clearCommittedSession();
  invalidatePendingSelect(id);
  forgetRead(id);
  sessionTitles.delete(id);
  forgetDeletedSession(id);
  loadSessions();
}

// 清理后台会话：只删「由插件创建且从未有真人交互」的条目——正是侧栏标「后台」的那批。
// 确认框里的数量只是用户看到的预估；真正删除由服务端在会话锁内重新核对条件，
// 避免确认期间有新消息落进的会话被按过期名单误删。
async function cleanupBackgroundSessions() {
  const targets = sessionsCache.filter((m) => m.created_by && !m.last_active_at && !m.archived_at);
  if (!targets.length) return;
  const ok = await askConfirm({
    title: t("session.cleanupTitle"),
    message: t("session.cleanupConfirm", { n: targets.length }),
    confirmLabel: t("session.cleanupAction"),
  });
  if (!ok) return;
  let result;
  try {
    const res = await fetch("/api/sessions/cleanup-background", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ids: targets.map((m) => m.id) }),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || `HTTP ${res.status}`);
    }
    result = await res.json();
  } catch (err) {
    addSysBlock(t("session.cleanupRequestFailed", { msg: errText(err) }));
    await loadSessions();
    return;
  }
  const deleted = Array.isArray(result.deleted) ? result.deleted : [];
  const failed = Number(result.failed) || 0;
  for (const id of deleted) {
    if (currentSession === id) clearCommittedSession();
    invalidatePendingSelect(id);
    forgetRead(id);
    sessionTitles.delete(id);
    forgetDeletedSession(id);
  }
  if (failed) addSysBlock(t("session.cleanupFailed", { n: failed }));
  await loadSessions();
}

if (sessionSearchEl) {
  sessionSearchEl.addEventListener("input", () => {
    sessionQuery = sessionSearchEl.value;
    renderSessions();
  });
}
if (btnArchivedEl) {
  btnArchivedEl.addEventListener("click", () => {
    showArchived = !showArchived;
    renderSessions();
  });
}
if (btnCleanupBgEl) {
  btnCleanupBgEl.addEventListener("click", cleanupBackgroundSessions);
}

function sessionActButton(svg, label, danger, onClick) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "session-act" + (danger ? " danger" : "");
  btn.innerHTML = svg;
  btn.title = label;
  btn.setAttribute("aria-label", label);
  btn.addEventListener("click", (e) => {
    e.stopPropagation();
    onClick();
  });
  return btn;
}

async function loadSessions() {
  const seq = ++sessionsSeq;
  let metas;
  try {
    const res = await fetch("/api/sessions");
    if (!res.ok) throw new Error("HTTP " + res.status);
    metas = await res.json();
  } catch (e) {
    // 失败保留已有列表与 DOM，不清空；30 秒轮询持续失败时只在首次（或状态变化）
    // 时提示一次，成功恢复后把状态复位。
    if (seq !== sessionsSeq) return;
    if (!sessionsLoadFailed) {
      sessionsLoadFailed = true;
      showToast(t("session.loadFailed", { msg: errText(e) }), "error");
    }
    return;
  }
  // 事件流、定时器与用户操作都可能同时拉起刷新：只让最后一次落地。
  if (seq !== sessionsSeq) return;
  sessionsLoadFailed = false;
  sessionsCache = Array.isArray(metas) ? metas : [];
  try {
    renderSessions();
  } catch (err) {
    console.error(err);
  }
}

// updateTabTitle 把未读会话数写进标签页标题：口径与侧栏未读点一致，排除当前
// 正在眼前查看的会话与归档会话；已读推进或新消息到达后立即回写，页面在后台
// 也能从标签上看出有没有新动静。
function renderTabTitle(count) {
  document.title = count > 0 ? t("app.titleUnread", { n: count }) : "Wen Agent";
}

function updateTabTitle() {
  if (!readBaselineReady) return;
  renderTabTitle(computeUnread().count);
}

function renderSessions() {
  sessionListEl.innerHTML = "";

  // 首屏已有的会话按当前进度立基线，否则一升级满列表都是未读点；已经有阅读
  // 记录的会话保留原进度，不能用首屏快照覆盖掉离线期间积累的未读。放到渲染
  // 之前、对全部会话做（含归档与搜索过滤掉的），这样之后取消归档不会凭空冒出未读。
  if (!readBaselineReady) {
    const map = readAtMap();
    let changed = false;
    for (const m of sessionsCache) {
      if (!m || Object.prototype.hasOwnProperty.call(map, m.id)) continue;
      map[m.id] = parseTS(m.last_message_at);
      changed = true;
    }
    if (changed) saveReadAtMap(map);
    readBaselineReady = true;
  }
  const unreadState = computeUnread();
  renderTabTitle(unreadState.count);

  for (const m of sessionsCache) {
    sessionTitles.set(m.id, m.title || t("session.untitled"));
  }

  const archivedCount = sessionsCache.filter((m) => m.archived_at).length;
  if (btnArchivedEl) {
    btnArchivedEl.classList.toggle("hidden", archivedCount === 0 && !showArchived);
    btnArchivedEl.classList.toggle("active", showArchived);
    if (archivedCountEl) archivedCountEl.textContent = " (" + archivedCount + ")";
  }
  const bgTargets = sessionsCache.filter((m) => m.created_by && !m.last_active_at && !m.archived_at);
  if (btnCleanupBgEl) {
    btnCleanupBgEl.classList.toggle("hidden", bgTargets.length === 0);
    btnCleanupBgEl.textContent = t("session.cleanupBackground", { n: bgTargets.length });
  }

  const q = sessionQuery.trim().toLowerCase();
  // 置顶在前；同一档内保持服务端给的「最近活跃」倒序。展开已归档时归档沉到最下面。
  const ordered = sessionsCache.map((m, index) => ({ m, index }));
  ordered.sort((a, b) => {
    const ra = showArchived && a.m.archived_at ? 1 : 0;
    const rb = showArchived && b.m.archived_at ? 1 : 0;
    if (ra !== rb) return ra - rb;
    const ap = !!a.m.pinned_at;
    const bp = !!b.m.pinned_at;
    if (ap !== bp) return ap ? -1 : 1;
    if (ap && bp) {
      const dt = parseTS(b.m.pinned_at) - parseTS(a.m.pinned_at);
      if (dt) return dt;
    }
    return a.index - b.index;
  });

  let shown = 0;
  for (const { m } of ordered) {
    if (m.archived_at && !showArchived) continue;
    const label = m.title || t("session.untitled");
    if (q && !label.toLowerCase().includes(q)) continue;
    shown += 1;

    // 未读状态由 computeUnread 统一算出（已排除当前正在查看的会话）。
    const unread = unreadState.unreadIds.has(m.id);
    const pinned = !!m.pinned_at;
    const archived = !!m.archived_at;
    const li = document.createElement("li");
    li.className = "session-item"
      + (m.id === currentSession ? " active" : "")
      + (unread ? " unread" : "")
      + (pinned ? " pinned" : "")
      + (archived ? " archived" : "");
    li.dataset.id = m.id;
    li.title = label;
    li.tabIndex = 0; // 键盘可聚焦：Enter / Space 选择会话

    const title = document.createElement("span");
    title.className = "title";
    title.textContent = label;
    li.appendChild(title);

    if (pinned) {
      const pin = document.createElement("span");
      pin.className = "session-pin";
      pin.title = t("session.pinned");
      pin.setAttribute("aria-label", t("session.pinned"));
      pin.innerHTML = SESSION_ICONS.pin;
      li.appendChild(pin);
    }

    // 机器发起、还没有人说过话的会话在侧栏留一个记号：它可能是心跳或定时任务
    // 新建的，不标出来就只是一条自己冒出来的「新会话」。一旦有人在这里说过话，
    // 它就和普通会话没有分别，标签随之消失。悬停可看具体发起方。
    if (m.created_by && !m.last_active_at) {
      const badge = document.createElement("span");
      badge.className = "session-origin";
      badge.textContent = t("session.background");
      badge.title = m.created_by;
      li.appendChild(badge);
    }

    if (unread) {
      const dot = document.createElement("span");
      dot.className = "unread-dot";
      dot.title = t("session.unread");
      dot.setAttribute("aria-label", t("session.unread"));
      li.appendChild(dot);
    }

    const actions = document.createElement("div");
    actions.className = "session-actions";
    actions.appendChild(sessionActButton(
      SESSION_ICONS.pin,
      t(pinned ? "session.unpin" : "session.pin"),
      false,
      () => patchSession(m.id, { pinned: !pinned })));
    actions.appendChild(sessionActButton(
      SESSION_ICONS.rename,
      t("session.rename"),
      false,
      () => openRenameModal(m)));
    actions.appendChild(sessionActButton(
      archived ? SESSION_ICONS.unarchive : SESSION_ICONS.archive,
      t(archived ? "session.unarchive" : "session.archive"),
      false,
      () => patchSession(m.id, { archived: !archived })));
    actions.appendChild(sessionActButton(
      SESSION_ICONS.trash,
      t("session.delete"),
      true,
      () => deleteSessionMeta(m.id)));
    li.appendChild(actions);

    li.addEventListener("click", () => selectSession(m.id));
    li.addEventListener("keydown", (e) => {
      if (e.target !== li) return; // 内部操作按钮自己处理按键，不冒泡成选择会话
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        selectSession(m.id);
      }
    });
    sessionListEl.appendChild(li);
  }

  if (shown === 0 && q) {
    const empty = document.createElement("li");
    empty.className = "session-empty";
    empty.textContent = t("session.noMatch");
    sessionListEl.appendChild(empty);
  }
}

// 恢复选中项后把侧栏高亮对齐：失败回滚不一定伴随列表重渲染，
// 高亮会停在请求失败的那个会话上。
function syncSessionActiveItem() {
  for (const li of sessionListEl.querySelectorAll(".session-item")) {
    li.classList.toggle("active", li.dataset.id === currentSession);
  }
}

// invalidatePendingSelect 作废正在途中的 selectSession（可只针对某个 id）：
// 新会话创建、删除会话等权威状态变更后，旧请求不能再把界面提交回去。
function invalidatePendingSelect(matchId) {
  if (matchId === undefined || pendingSelectId === matchId) {
    sessionSelectSeq++;
    pendingSelectId = null;
  }
}

// clearCommittedSession 清空已提交会话的界面与发送目标；
// 只影响当前真正显示的会话，不打断另一个正在请求的会话。
function clearCommittedSession() {
  currentSession = null;
  currentDomain = "";
  syncDirty = false;
  redrawPending = false;
  syncQueued = false;
  sessionEpoch++;
  resetShownNotices(null); // 清空/删除当前会话：注记去重集合一并释放
  clearMessages();
  loadPinnedState();
  syncSessionActiveItem();
}

// newSession 与 selectSession 共用 sessionSelectSeq：发起即作废在途切换；
// 返回时若已被其它选择/发送/删除作废，只刷新列表让新会话出现，
// 不切 currentSession、不清空聊天区、不抢焦点。失败返回空串供调用方安全中止。
async function newSession() {
  const seq = ++sessionSelectSeq;
  pendingSelectId = null;
  let res;
  try {
    res = await fetch("/api/sessions", { method: "POST" });
  } catch (e) {
    if (seq === sessionSelectSeq) showToast(t("session.createFailed", { msg: errText(e) }), "error");
    return "";
  }
  if (seq !== sessionSelectSeq) {
    if (res.ok) loadSessions(); // 会话可能已创建：列表同步，但界面选择权已归更新的操作
    return "";
  }
  let meta;
  try {
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      if (seq !== sessionSelectSeq) return "";
      throw new Error((err && err.error) || "HTTP " + res.status);
    }
    meta = await res.json();
  } catch (e) {
    if (seq !== sessionSelectSeq) return "";
    showToast(t("session.createFailed", { msg: errText(e) }), "error");
    return "";
  }
  if (seq !== sessionSelectSeq) {
    loadSessions();
    return "";
  }
  if (!meta || !meta.id) {
    showToast(t("session.createFailed", { msg: t("common.unknownError") }), "error");
    return "";
  }
  if (deletedSessions.has(meta.id)) {
    // 响应回来前新会话已被删除：不能把已删会话重新选成当前会话，也不能拿它当发送目标。
    loadSessions();
    return "";
  }
  currentSession = meta.id;
  currentDomain = "";
  syncDirty = false;
  syncQueued = false;
  sessionEpoch++;
  resetShownNotices(currentSession); // 新建会话：注记去重作用域切到新会话
  clearMessages();
  loadPinnedState();
  renderedFp = historyFp([]);
  redrawPending = false;
  syncSessionActiveItem();
  await loadSessions();
  if (seq === sessionSelectSeq) inputEl.focus();
  return meta.id;
}

// internal=true 用于停止生成、压缩完成后的收尾重载：那是当前发送流程的一部分，
// 不能被「发送中禁止切换」挡住。
//
// currentSession 只表示「已成功加载并显示在屏幕上、也是发送目标」的会话；
// 点击另一个会话只登记 pendingSelectId 与请求序号，加载成功才一次性提交。
// 这样快速 A→B→C 时，旧响应与失败响应都不会把发送目标改成屏幕上看不到的会话。
async function selectSession(id, internal = false) {
  if (!internal && (busy || sending)) return;
  const seq = ++sessionSelectSeq;
  pendingSelectId = id;
  try {
    let res;
    try {
      res = await fetch(withLang("/api/sessions/" + encodeURIComponent(id)));
    } catch (e) {
      if (seq !== sessionSelectSeq) return;
      // 网络错误不能把当前会话清空：仍停留在屏幕上已显示的会话并给出提示。
      syncSessionActiveItem();
      showToast(t("session.openFailed", { msg: errText(e) }), "error");
      return;
    }
    // 等待期间用户可能又点了别的会话：慢回来的旧响应直接丢掉，不能盖掉新选中
    // 的会话，也不能让旧消息按新会话 id 去拼图片与文件地址。
    if (seq !== sessionSelectSeq) return;
    if (!res.ok) {
      let detail = "HTTP " + res.status;
      const err = await res.json().catch(() => ({}));
      // 读错误体也是异步等待：期间用户可能已切到别的会话，旧请求不能再提交/提示。
      if (seq !== sessionSelectSeq) return;
      if (err && err.error) detail = err.error;
      if (res.status === 404) {
        if (currentSession === id) {
          // 正在显示（或重载）的会话确实不在了：清空界面并刷新列表。
          clearCommittedSession();
        } else {
          // 点开的另一条会话已不存在：保留当前显示的会话，只刷新列表并提示。
          showToast(t("session.openFailed", { msg: detail }), "error");
        }
        syncSessionActiveItem();
        await loadSessions();
        return;
      }
      // 其它请求失败（如 500）同样不把当前显示的会话莫名清空。
      syncSessionActiveItem();
      showToast(t("session.openFailed", { msg: detail }), "error");
      return;
    }
    let data;
    try {
      data = await res.json();
    } catch (e) {
      if (seq !== sessionSelectSeq) return;
      syncSessionActiveItem();
      showToast(t("session.openFailed", { msg: errText(e) }), "error");
      return;
    }
    if (seq !== sessionSelectSeq) return;
    if (deletedSessions.has(id)) {
      // 迟到响应指向已删除会话：不得提交为当前会话；若它正是当前显示的则清空并刷新列表。
      if (currentSession === id) clearCommittedSession();
      syncSessionActiveItem();
      loadSessions();
      return;
    }
    // 加载成功才提交：会话 id、域、历史、已读与侧栏高亮一次对齐。
    currentSession = id;
    currentDomain = domainOf(data.messages);
    syncDirty = false;
    syncQueued = false;
    sessionEpoch++;
    pendingSelectId = null;
    renderHistory(data.messages);
    scrollBottom();
    renderedFp = historyFp(data.messages);
    redrawPending = false;
    if (chatVisible() && data.messages.length) {
      markRead(id, readMarkOf(data));
    }
    syncSessionActiveItem();
    loadSessions();
    loadPinnedState();
  } finally {
    // 只清理属于本次最新请求的 pending；更新一次的选择已经接管的不要动。
    if (seq === sessionSelectSeq && pendingSelectId === id) pendingSelectId = null;
  }
}

// ---------- 当前会话的后台同步 ----------
// QQ 远程对话、心跳、定时任务都会往会话里写消息，而消息区只在选中时渲染一次。
// 用「条数 + 末条时间戳」做指纹，变了才整体重渲染，避免无谓的闪动。

let renderedFp = ""; // 消息区当前渲染内容对应的指纹
// 强制重绘代际：开始/结束强制同步都会推进。更早发起或与强制重绘重叠的
// refreshFp 在写回前发现代际变化就丢弃自己的指纹/已读校准，不能把它当成已展示。
let fpEpoch = 0;
let forceSyncActive = 0; // 在途强制同步请求数（计数；refreshFp 放行看最新有效在途请求与指纹代际）
// 后台同步请求代际：每次发起同步自增。后发起的请求胜出，迟到的旧响应（例如前一次
// 慢的强制同步）不得把更新的渲染、指纹、已读与可见域回退到旧快照。
let syncReqSeq = 0;
// 发送/压缩等独占流程期间有轮询被跳过或丢弃：收尾时必须强制重同步完整历史，
// 不能只对齐指纹把漏掉的背景消息标成「已经显示过」。
let syncDirty = false;
// 消息区欠一次强制重画：强制同步开始就置位，直到有完整历史真正渲染进 DOM 才清除。
// 与 syncDirty 分开，是因为 resyncIfDirty 会先清 dirty，而重画意图在请求失败、
// 被更新请求作废或 refreshFp 竞态时都必须保留到真正渲染为止。
let redrawPending = false;
// 在途的后台同步请求：reqGen -> { sid, epoch, flow }。普通轮询遵循「单请求在途 +
// 合并后续刷新」：在途期间到达的普通轮询只记一次待刷新，不新开请求、不推进
// syncReqSeq，慢请求因此不会被 5 秒轮询反复作废而永远无法渲染；显式强制同步
// （force=true）仍可并发作废旧请求，保持「最新胜出」。
let activeSyncReqs = new Map();
let syncQueued = false; // 在途期间被合并的普通刷新：在途请求结束后补发一次
// 后台历史同步请求超时（毫秒）：覆盖等待响应头与读取响应体两个阶段。响应体
// 一直不返回时若不超时，在途登记永不释放，单飞合并会让该会话的后台轮询停摆。
let syncTimeoutMs = 25000;

// domainOf 取会话里最后一条带标签的消息所属的域。状态页据此把其它人格
// 折叠起来；没有标签（共享域）时返回空串。
function domainOf(msgs) {
  for (let i = (msgs || []).length - 1; i >= 0; i--) {
    const m = msgs[i];
    if (!m) continue;
    // 注记与一次性输入不属于对话本身，跳过它们找最后一条真正的消息。
    if (m.kind === "notice" || m.kind === "ephemeral") continue;
    // 空标签是共享域，必须原样返回；继续往前找会把「现在在共享域」
    // 误判成上一条带标签的消息所属的人格。
    return m.tag || "";
  }
  return "";
}

function historyFp(msgs) {
  const last = msgs[msgs.length - 1];
  return msgs.length + "|" + (last ? last.ts : "");
}

// noteSyncDiscarded 记录「这次同步因为发送/压缩占用或流程代际变化被丢弃」。
// 只有仍停在原会话时才需要补同步：切走/新建/重载后的会话内容已经另有来源。
function noteSyncDiscarded(sid, epoch, flow) {
  if (currentSession === sid && sessionEpoch === epoch && (busy || flowEpoch !== flow)) {
    syncDirty = true;
  }
}

// hasValidSyncInFlight 判断「最新一次」后台同步是否仍在途且仍属于当前会话/代际/流程。
// 被更新请求取代的旧请求、旧会话或旧代际/流程的陈旧请求都不算：它们的内容会被
// 丢弃，不能拿来阻断普通轮询合并、补发或 refreshFp，否则挂起的旧请求会让该会话
// 的后台刷新永久停摆。
function hasValidSyncInFlight() {
  const v = activeSyncReqs.get(syncReqSeq);
  return !!(v && v.sid === currentSession && v.epoch === sessionEpoch && v.flow === flowEpoch);
}

// normalizeAnchorText 统一空白，避免 DOM 文本与历史消息的换行/缩进差异导致签名对不上。
function normalizeAnchorText(s) {
  return String(s || "").replace(/\s+/g, " ").trim();
}

// userAnchorSig 从一条用户气泡的 DOM 提取可跨重绘匹配的签名：文本、图片数量、附件名。
// 乐观气泡里的图片是本地 data URL、附件是 blob URL，重绘后换成服务端地址，因此只比
// 数量与附件名，不比较地址。命令气泡（/status 等）没有对应历史，不参与锚定。
function userAnchorSig(wrap) {
  const bubble = (wrap && typeof wrap.querySelector === "function"
    ? wrap.querySelector(".bubble") : null) || wrap;
  let text = "";
  let images = 0;
  let audios = 0;
  const files = [];
  const visit = (node) => {
    if (!node) return;
    const cls = node.classList;
    if (cls && cls.contains("chat-image")) {
      images++;
      return;
    }
    if (cls && cls.contains("chat-audio")) {
      audios++;
      return;
    }
    if (cls && cls.contains("chat-file")) {
      const nameEl = typeof node.querySelector === "function"
        ? node.querySelector(".chat-file-name") : null;
      const name = normalizeAnchorText((nameEl && nameEl.textContent) || node.textContent);
      if (name) files.push(name);
      return;
    }
    const kids = node.children || [];
    if (kids.length === 0) {
      if (node.textContent) text += node.textContent;
      return;
    }
    for (const c of kids) visit(c);
  };
  const kids = (bubble && bubble.children) || [];
  for (const c of kids) visit(c);
  files.sort();
  return { text: normalizeAnchorText(text), images, files, audios };
}

function sameAnchorSig(a, b) {
  if (!a || !b) return false;
  if (a.text !== b.text || a.images !== b.images || (a.audios || 0) !== (b.audios || 0)) return false;
  if (a.files.length !== b.files.length) return false;
  for (let i = 0; i < a.files.length; i++) {
    if (a.files[i] !== b.files[i]) return false;
  }
  return true;
}

function isUserBubbleNode(node) {
  const cls = node && node.classList;
  return !!(cls && cls.contains("msg") && cls.contains("user"));
}

// isHistoryUserBubble 判断用户气泡是否由 renderHistory 从服务端历史渲染而来。
// 未落盘的乐观气泡（失败残留、重试补挂）与本地命令气泡没有对应的历史条目，
// 计数锚点相对位置时必须排除，否则重发同文消息会被误判成歧义。
function isHistoryUserBubble(node) {
  return isUserBubbleNode(node) && !!(node.dataset && node.dataset.fromHistory === "1");
}

// promptBlockSigFromDom 从提示词块所在位置向前找最近一条 .msg.user（跳过中间可能
// 存在的回复、思考、工具与系统块），提取该用户气泡的签名；找不到前置用户消息时返回 null。
// 同时记下锚点之前「真正来自历史渲染」的同签名气泡条数 beforeSame：重绘后同签名
// 气泡总数必须等于 beforeSame + 1（锚点自身），才能确定本轮消息仍处在同一相对位置；
// 重复/归一化后同文的场景只靠文本无法区分归属，多一条或少一条都按歧义处理。
// 乐观气泡与命令气泡不计入 beforeSame：它们不会出现在重绘后的历史里。
function promptBlockSigFromDom(el) {
  const kids = (messagesEl && messagesEl.children) || [];
  let at = -1;
  for (let i = 0; i < kids.length; i++) {
    if (kids[i] === el) {
      at = i;
      break;
    }
  }
  let anchorAt = -1;
  for (let i = at - 1; i >= 0; i--) {
    if (isUserBubbleNode(kids[i])) {
      anchorAt = i;
      break;
    }
  }
  if (anchorAt < 0) return null;
  const sig = userAnchorSig(kids[anchorAt]);
  let beforeSame = 0;
  for (let i = 0; i < anchorAt; i++) {
    if (isHistoryUserBubble(kids[i]) && sameAnchorSig(sig, userAnchorSig(kids[i]))) beforeSame++;
  }
  return { text: sig.text, images: sig.images, files: sig.files, beforeSame };
}

// capturePromptBlocks 保存当前轮次仅由 SSE 产生的调试提示词块：强制补同步会清空
// 消息区，但提示词不落盘，不能让它随历史重绘一起消失。只收当前会话且属于当前
// 发送轮次的块，上一轮留下的旧块仍按原有行为在重绘时清掉。
// 同时记住每个块锚定的用户气泡签名：重绘后历史里的用户消息顺序可能与发送时不同
// （其他端先落盘、命令气泡、未落盘重试），不能靠发送瞬间的序号猜。
function capturePromptBlocks(sid) {
  if (!messagesEl || typeof messagesEl.querySelectorAll !== "function") return [];
  const out = [];
  for (const el of messagesEl.querySelectorAll(".prompt-block")) {
    if (!el || !el.dataset) continue;
    if (el.dataset.session && el.dataset.session !== sid) continue;
    if (el.dataset.turn !== undefined && String(el.dataset.turn) !== String(promptTurnId)) continue;
    // 已经锚定过的块沿用首次记录的签名：兜底挂到末尾后不能在下一次重绘时把末尾
    // 其他用户的 .msg.user 误当成它的锚点。
    if (!el._promptAnchorCaptured) {
      el._promptAnchorSig = promptBlockSigFromDom(el);
      el._promptAnchorCaptured = true;
    }
    out.push({ el, sig: el._promptAnchorSig || null });
  }
  return out;
}

// restorePromptBlocks 把保留的提示词块挂回重绘后的历史：按签名在新渲染的 .msg.user
// 里找匹配，并核对同签名气泡总数与捕获时一致后定位到对应序号那一项，紧跟其后再
// 接回复；同一锚点的多个块保持原顺序。重复或归一化后同文的气泡在以下歧义场景
// 一律按「找不到匹配」回退末尾，绝不猜测挂到别人的用户消息下：
//   - 本轮消息尚未落盘（同签名条数少于捕获时预期）；
//   - 本轮消息落盘后其他端又发了同文消息（同签名条数多于预期）。
// 落盘后数量一致的正常同文场景仍能定位到本轮对应的那条，后续重绘按首次记录的
// 签名与 beforeSame 继续匹配。
function restorePromptBlocks(entries) {
  if (!entries || entries.length === 0) return;
  const existing = new Set(
    typeof messagesEl.querySelectorAll === "function"
      ? messagesEl.querySelectorAll(".prompt-block")
      : [],
  );
  // 只在历史渲染出的 .msg.user 里找锚点：乐观气泡/命令气泡不属于落盘历史。
  const renderedUsers = typeof messagesEl.querySelectorAll === "function"
    ? messagesEl.querySelectorAll(".msg.user")
    : [];
  const users = [];
  for (const u of renderedUsers) {
    if (isHistoryUserBubble(u)) users.push(u);
  }
  const userSigs = [];
  for (const u of users) userSigs.push(userAnchorSig(u));
  const afterByAnchor = new Map();
  const afterFor = (entry) => {
    const sig = entry && entry.sig ? entry.sig : null;
    let anchor = null;
    if (sig) {
      const same = [];
      for (let i = 0; i < users.length; i++) {
        if (sameAnchorSig(sig, userSigs[i])) same.push(users[i]);
      }
      const beforeSame = Number.isInteger(sig.beforeSame) && sig.beforeSame >= 0
        ? sig.beforeSame : null;
      // 数量一致才定位：同签名气泡里第 beforeSame 个（0 基）就是捕获时的锚点。
      // 数量不一致说明本轮消息未落盘或混入了其他端的同文消息，回退末尾。
      if (beforeSame !== null && same.length === beforeSame + 1) {
        anchor = same[beforeSame] || null;
      }
    }
    const key = anchor || "end";
    if (afterByAnchor.has(key)) return afterByAnchor.get(key);
    const after = anchor && anchor.parentNode === messagesEl ? anchor.nextSibling : null;
    afterByAnchor.set(key, after);
    return after;
  };
  let inserted = 0;
  for (const entry of entries) {
    const el = entry && entry.el ? entry.el : entry;
    if (!el || existing.has(el)) continue;
    if (el.parentNode) el.parentNode.removeChild(el);
    const after = afterFor(entry);
    if (after && after.parentNode === messagesEl) {
      messagesEl.insertBefore(el, after);
    } else {
      messagesEl.appendChild(el);
    }
    inserted++;
  }
  // 空历史的强制重绘会保留空态提示；提示词块挂回后它就不再是空历史了。
  if (inserted > 0) hideHint();
}

// makeBlockSig 生成消息区可见历史块的统一签名：按 renderHistory 的渲染顺序逐块
// 与 DOM 比对，覆盖气泡、摘要、注记、一次性/心跳来源行、思考块与工具调用块。
function makeBlockSig(kind, text, images, files, audios = 0) {
  return {
    kind,
    text: normalizeAnchorText(text),
    images: images || 0,
    audios: audios || 0,
    files: files || [],
    toolName: "",
    toolArgs: "",
    toolResult: null,
  };
}

// normalizeFileNames 与 renderHistory 一致：过滤无名字的附件、用界面兜底名并按名字
// 排序，避免同一组附件因字段顺序不同被误判成不一致。
function normalizeFileNames(files) {
  const out = [];
  for (const f of files || []) {
    if (!f || !(f.name || f.stored)) continue;
    const name = normalizeAnchorText(f.name || t("chat.fileFallback"));
    if (name) out.push(name);
  }
  out.sort();
  return out;
}

// nodeChildren 统一真实 DOM（childNodes，含文本节点）与测试桩（children）的子节点读取。
function nodeChildren(n) {
  if (!n) return [];
  if (n.childNodes && n.childNodes.length) return n.childNodes;
  return n.children || [];
}

// contentSig 提取一个容器的可见文本、图片数与附件名（跳过附件卡片自带的文件名/大小
// 文本），用于摘要与思考等非气泡块与历史字段对齐。
function contentSig(container) {
  let text = "";
  let images = 0;
  let audios = 0;
  const files = [];
  const walk = (n) => {
    if (!n) return;
    if (n.nodeType === 3 || n.tagName === "#TEXT") {
      text += n.textContent || n._textContent || "";
      return;
    }
    const cls = n.classList;
    if (cls && cls.contains("chat-image")) {
      images++;
      return;
    }
    if (cls && cls.contains("chat-audio")) {
      audios++;
      return;
    }
    if (cls && cls.contains("chat-file")) {
      const nameEl = typeof n.querySelector === "function" ? n.querySelector(".chat-file-name") : null;
      const name = normalizeAnchorText((nameEl && nameEl.textContent) || n.textContent);
      if (name) files.push(name);
      return;
    }
    // 测试桩把 textContent 直接存在元素上；真实 DOM 的文本在 childNodes 文本节点里。
    if (typeof n._textContent === "string" && n._textContent) text += n._textContent;
    for (const c of nodeChildren(n)) walk(c);
  };
  walk(container);
  files.sort();
  return { text: normalizeAnchorText(text), images, files, audios };
}

// bubbleSigFromNode 从一条 .msg 气泡提取可比对签名：角色、原始文本（助手用
// _rawText，避免 Markdown 渲染格式差异；用户用子树归一化文本）、图片数量与附件名。
function bubbleSigFromNode(node) {
  const user = !!(node.classList && node.classList.contains("user"));
  const sig = userAnchorSig(node);
  if (user) {
    return makeBlockSig("user", sig.text, sig.images, sig.files, sig.audios);
  }
  const bubble = (typeof node.querySelector === "function" ? node.querySelector(".bubble") : null) || node;
  let text = sig.text;
  if (bubble && typeof bubble._rawText === "string") text = normalizeAnchorText(bubble._rawText);
  return makeBlockSig("assistant", text, sig.images, [], sig.audios);
}

// toolSigFromNode 从工具块提取名字、参数与结果：运行中（只有运行中标签）的结果记
// 为 null，与历史里还没有对应 tool 结果消息的调用对齐。
function toolSigFromNode(node) {
  const nameEl = typeof node.querySelector === "function" ? node.querySelector(".tool-name") : null;
  const detail = typeof node.querySelector === "function" ? node.querySelector(".tool-detail") : null;
  let args = "";
  let result = null;
  let running = false;
  if (detail) {
    // 真实 i18n 文案带尾随空格（如 "参数: " / "Arguments: "），比较前双方都要
    // 过 normalizeAnchorText，否则标签永远匹配不上、参数与结果都会被漏掉。
    const argsLabel = normalizeAnchorText(t("block.toolArgs"));
    const resultLabel = normalizeAnchorText(t("block.toolResult"));
    const runningLabel = normalizeAnchorText(t("block.toolRunning"));
    let mode = "";
    const scan = (n) => {
      for (const c of nodeChildren(n)) {
        if (!c) continue;
        if (c.nodeType === 3 || c.tagName === "#TEXT") {
          const txt = c.textContent || c._textContent || "";
          if (mode === "args") args += txt;
          else if (mode === "result") result = (result === null ? "" : result) + txt;
          continue;
        }
        const cls = c.classList;
        if (cls && cls.contains("label")) {
          const label = normalizeAnchorText(c.textContent);
          if (label === argsLabel) mode = "args";
          else if (label === resultLabel) { mode = "result"; result = ""; }
          else if (label === runningLabel) { mode = ""; running = true; }
          continue;
        }
        scan(c);
      }
    };
    scan(detail);
  }
  const sig = makeBlockSig("tool", "", 0, []);
  sig.toolName = normalizeAnchorText(nameEl ? nameEl.textContent : "");
  sig.toolArgs = normalizeAnchorText(args);
  sig.toolResult = running ? null : (result === null ? null : normalizeAnchorText(result));
  return sig;
}

// domHistorySigs 按 DOM 顺序收集当前消息区里所有「来自历史的可见块」：
//   - 气泡：助手气泡全部参与；用户气泡只计入历史渲染或落盘确认后打过 fromHistory
//     标记的，命令气泡与未落盘乐观气泡不参与；
//   - 非气泡块：摘要、注记、一次性输入/心跳来源行、思考块、工具块及其结果；
//   - 纯 UI 节点（调试提示词块、错误/失败草稿、会话临时提示、空态提示、确认块、
//     流内压缩进度块等）忽略。
// 消息区不可检查时返回 null 表示无法确认（按不一致处理，走重画）。
function domHistorySigs() {
  const kids = messagesEl && messagesEl.children;
  if (!kids || typeof kids.length !== "number") return null;
  const out = [];
  for (let i = 0; i < kids.length; i++) {
    const node = kids[i];
    const cls = node && node.classList;
    if (!cls) continue;
    if (cls.contains("prompt-block") || cls.contains("msg-error")
        || cls.contains("session-notice") || cls.contains("empty-hint")
        || cls.contains("confirm-block")) continue;
    if (cls.contains("msg")) {
      if (cls.contains("user")) {
        if (!isHistoryUserBubble(node)) continue;
        out.push(bubbleSigFromNode(node));
      } else if (cls.contains("assistant")) {
        // 流式媒体临时气泡在定稿前不参与历史比对；定稿会移除该标记并计入签名。
        if (!(node.dataset && node.dataset.streamTemp)) out.push(bubbleSigFromNode(node));
      }
      continue;
    }
    if (cls.contains("sys-block")) {
      const kind = node.dataset && node.dataset.kind;
      if (kind === "notice") {
        out.push(makeBlockSig("notice", node.textContent, 0, []));
      } else if (kind === "heartbeat" || kind === "ephemeral") {
        out.push(makeBlockSig(kind, node.textContent, 0, []));
      }
      // 其它无来源标记的 sys-block（已停止、已自动压缩、图片提示等）是纯 UI 提示。
      continue;
    }
    if (cls.contains("thinking-block")) {
      const kind = node.dataset && node.dataset.kind;
      const content = typeof node.querySelector === "function" ? node.querySelector(".thinking-content") : null;
      if (kind === "thinking") {
        const sig = contentSig(content || node);
        out.push(makeBlockSig("thinking", sig.text, 0, []));
      } else if (!kind) {
        const sig = contentSig(content || node);
        out.push(makeBlockSig("summary", sig.text, sig.images, sig.files, sig.audios));
      }
      // data-kind 为其它值（如流内自动压缩进度块）的是纯 UI 节点。
      continue;
    }
    if (cls.contains("tool-block")) {
      out.push(toolSigFromNode(node));
    }
  }
  return out;
}

// historyBlockSigs 按 renderHistory 的同一判定与顺序提取服务端历史实际会渲染的
// 全部可见块签名（摘要、注记、一次性/心跳来源行、用户气泡、思考块、助手气泡、
// 工具调用块及结果）。与 renderHistory 一样，工具结果按 tool_call_id 原地更新。
function historyBlockSigs(messages) {
  const out = [];
  const toolByCall = new Map();
  for (const m of messages || []) {
    if (!m) continue;
    if (m.kind === "summary") {
      const images = (m.media || []).filter((img) => img && img.name).length;
      const audios = (m.audio || []).filter((a) => a && (a.stored || a.name)).length;
      out.push(makeBlockSig("summary", m.content, images, normalizeFileNames(m.files), audios));
    } else if (m.kind === "notice") {
      out.push(makeBlockSig("notice", m.content, 0, []));
    } else if (m.role === "user" && (m.kind === "ephemeral" || m.origin === "heartbeat")) {
      const text = m.origin === "heartbeat"
        ? t("block.heartbeat")
        : t("block.backgroundWake", { origin: m.origin || t("block.backgroundWakeSystem") });
      out.push(makeBlockSig(m.origin === "heartbeat" ? "heartbeat" : "ephemeral", text, 0, []));
    } else if (m.role === "user") {
      const images = (m.images || []).filter((img) => img && img.name).length;
      out.push(makeBlockSig("user", m.content, images, normalizeFileNames(m.files)));
    } else if (m.role === "assistant") {
      if (m.reasoning_content) {
        out.push(makeBlockSig("thinking", m.reasoning_content, 0, []));
      }
      const images = (m.media || []).filter((img) => img && img.name).length;
      const audios = (m.audio || []).filter((a) => a && (a.stored || a.name)).length;
      if (m.content || images || audios) {
        out.push(makeBlockSig("assistant", m.content, images, [], audios));
      }
      for (const tc of m.tool_calls || []) {
        const sig = makeBlockSig("tool", "", 0, []);
        sig.toolName = normalizeAnchorText(tc && tc.name);
        sig.toolArgs = normalizeAnchorText(formatArgs(tc && tc.arguments));
        out.push(sig);
        if (tc && tc.id) toolByCall.set(tc.id, sig);
      }
    } else if (m.role === "tool") {
      const sig = toolByCall.get(m.tool_call_id);
      if (sig && m.content !== undefined && m.content !== null) {
        sig.toolResult = normalizeAnchorText(m.content);
      }
    }
  }
  return out;
}

function sameStringList(a, b) {
  const x = a || [];
  const y = b || [];
  if (x.length !== y.length) return false;
  for (let i = 0; i < x.length; i++) {
    if (x[i] !== y[i]) return false;
  }
  return true;
}

// sameBubbleSig 逐字段比较两块签名：块类型、文本、图片数、附件名（含顺序）、
// 工具名/参数/结果（null 表示尚未返回）。
function sameBubbleSig(a, b) {
  if (!a || !b) return false;
  if (a.kind !== b.kind || a.text !== b.text || a.images !== b.images || (a.audios || 0) !== (b.audios || 0)) return false;
  if ((a.toolName || "") !== (b.toolName || "")) return false;
  if ((a.toolArgs || "") !== (b.toolArgs || "")) return false;
  const ra = a.toolResult === undefined ? null : a.toolResult;
  const rb = b.toolResult === undefined ? null : b.toolResult;
  if (ra !== rb) return false;
  return sameStringList(a.files, b.files);
}

// historyMatchesDom 判断服务端历史里所有会渲染出来的可见块是否已经按顺序上屏。
// refreshFp 只在一致时才能校准指纹与已读；不一致说明还有后台消息/注记/摘要/思考/
// 工具变化没显示，交由强制重画补齐，绝不能把未展示内容提前标成已读。
function historyMatchesDom(messages) {
  const dom = domHistorySigs();
  if (!dom) return false;
  const want = historyBlockSigs(messages);
  if (dom.length !== want.length) return false;
  for (let i = 0; i < want.length; i++) {
    if (!sameBubbleSig(want[i], dom[i])) return false;
  }
  return true;
}

// withSyncTimeout 给后台同步请求加超时，覆盖「等待响应头」与「读取响应体」两个
// 阶段。超时后中止请求（若环境支持 AbortController）并按失败路径清理，避免挂起
// 的请求永久占用在途登记、让单飞合并停止刷新。
function withSyncTimeout(promise, ms, onTimeout) {
  if (!(ms > 0)) return promise;
  let timer = null;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => {
      try {
        if (onTimeout) onTimeout();
      } catch { /* 忽略中止失败 */ }
      reject(new Error("sync timeout"));
    }, ms);
    // Node 测试环境下让挂起的计时器不阻止进程退出（浏览器为数字无 unref）
    if (timer && typeof timer.unref === "function") timer.unref();
  });
  return Promise.race([promise, timeout]).finally(() => {
    if (timer !== null) clearTimeout(timer);
  });
}

async function syncCurrentSession(force = false) {
  if (!currentSession) return;
  if (busy) {
    // 发送/压缩期间轮询被跳过：收尾时不能只对齐指纹，必须补一次完整重同步。
    syncDirty = true;
    return;
  }
  // 普通轮询不新开请求：已有当前会话/代际/流程的同步在途时合并到它结束后的一次
  // 补发刷新，避免慢请求被 5 秒轮询反复作废而永远无法渲染。显式强制同步（force）
  // 仍可并发发起并作废在途请求，收尾/切换语言等路径保持优先。
  if (!force && hasValidSyncInFlight()) {
    syncQueued = true;
    return;
  }
  // 迟到的脏标记由下一次普通轮询消费：按强制重画处理，否则指纹相同会被
  // 当成「已经显示过」，后台新消息永久漏显。先记下本次是否消费了脏标记，
  // 请求失败且仍停在原会话/代际时恢复它，不能开始一次就永久丢掉。
  const consumedDirty = syncDirty;
  if (syncDirty) {
    syncDirty = false;
    force = true;
  }
  // 指纹已失效或还有未完成的重画意图（强制同步失败/被更新请求作废/语言切换）：
  // 普通轮询也必须按强制重画完整历史，不能只对齐指纹把漏掉的消息当成已显示。
  if (redrawPending || renderedFp === "") force = true;
  const sid = currentSession;
  const epoch = sessionEpoch;
  const flow = flowEpoch;
  // 本次同步的请求代际：后发起的同步胜出。收尾强制同步很慢时，发送期间补发的
  // 轮询（消费 dirty）可能先完成并渲染更新历史；旧请求迟到不得再写回旧状态。
  const reqGen = ++syncReqSeq;
  // 新请求取代此前合并等待的普通刷新：它的内容比刚补发的那次请求更新。
  syncQueued = false;
  activeSyncReqs.set(reqGen, { sid, epoch, flow });
  // 任何后台同步开始都推进指纹代际：更早发起或与之重叠的 refreshFp 不能在这份
  // 历史渲染进 DOM 之前抢先校准指纹、已读与域（普通同步同样会真实渲染）。
  fpEpoch++;
  if (force) {
    forceSyncActive++;
    renderedFp = "";
    redrawPending = true;
  }
  const ctrl = typeof AbortController === "function" ? new AbortController() : null;
  const abortSync = () => {
    if (ctrl) {
      try { ctrl.abort(); } catch { /* 忽略中止失败 */ }
    }
  };
  const init = ctrl ? { signal: ctrl.signal } : undefined;
  try {
    const res = await withSyncTimeout(fetch(`/api/sessions/${sid}`, init), syncTimeoutMs, abortSync);
    if (!res.ok) {
      noteSyncDiscarded(sid, epoch, flow);
      if (consumedDirty && reqGen === syncReqSeq
          && currentSession === sid && sessionEpoch === epoch) {
        syncDirty = true; // 请求失败但仍在原会话/代际：保留待同步，下次轮询继续重画
      }
      return;
    }
    // 期间用户切了/清空了会话，或开始了发送/压缩：这份内容已经不属于当前的聊天区，丢掉。
    if (currentSession !== sid || sessionEpoch !== epoch || busy || flowEpoch !== flow) {
      noteSyncDiscarded(sid, epoch, flow);
      return;
    }
    const data = await withSyncTimeout(res.json(), syncTimeoutMs, abortSync);
    // res.json() 也是异步等待，期间可能已经切走/重载/新建/开始发送：写任何状态前再核验一次。
    if (currentSession !== sid || sessionEpoch !== epoch || busy || flowEpoch !== flow) {
      noteSyncDiscarded(sid, epoch, flow);
      return;
    }
    // 已有更新的同步请求开始（例如两个强制同步重叠、后一次轮询消费 dirty）：这份
    // 旧快照静默作废，不写域/已读/指纹也不重画，避免把新结果回退。若被作废的是
    // 强制重画或消费了待同步标记且更新请求尚未成功渲染（renderedFp 仍失效），
    // 必须保留重画意图，由后续请求/轮询真正渲染；若更新请求已渲染成功，则不再
    // 制造额外待同步，避免脏标记残留导致重复重画。
    if (reqGen !== syncReqSeq) {
      if ((force || consumedDirty) && renderedFp === ""
          && currentSession === sid && sessionEpoch === epoch) {
        redrawPending = true;
      }
      return;
    }
    // 域先更新：refreshFp 也会把指纹对齐，轮询随即因指纹相同提前返回，
    // 否则聊天里切换人格后 currentDomain 会一直停在上一个人格。
    currentDomain = domainOf(data.messages);
    // 内容已经在屏幕上（或正要画上去）：已读推到最后一条。放在指纹判断之前，
    // 指纹相同也说明这些内容早已渲染过，同样算看过。
    if (chatVisible() && data.messages.length) {
      markRead(sid, readMarkOf(data));
    }
    const fp = historyFp(data.messages);
    // force=true 用于失败收尾：即使指纹没变也要按服务端历史重画，清掉界面上
    // 可能残留的半截回复与残缺工具块，并补上其他客户端已经落盘的新消息。
    if (!force && fp === renderedFp) return;
    // 重画前记住用户是不是在底部：在底部就继续跟随新内容，上翻阅读时保留位置并提示。
    const wasNearBottom = followStick;
    const prevTop = messagesEl.scrollTop;
    // 任何同会话历史重绘都会清空消息区：先收好当前轮的调试提示词块，画完历史
    // 再挂回（强制重绘与普通轮询重绘同样保留；旧轮次块由 capture 按 turn 过滤）。
    const keptPrompts = capturePromptBlocks(sid);
    renderHistory(data.messages);
    if (keptPrompts.length) restorePromptBlocks(keptPrompts);
    renderedFp = fp;
    redrawPending = false;
    if (wasNearBottom) {
      scrollBottom();
    } else {
      followStick = false;
      messagesEl.scrollTop = prevTop;
      if (scrollLatestBtn) scrollLatestBtn.classList.remove("hidden");
    }
    loadPinnedState();
  } catch {
    // 网络抖动：只要仍停在原会话/代际且没有更新的同步接管，恢复这次消费掉的
    // 待同步状态，让下一次普通轮询继续按完整历史重画；切走/重载后不把脏标记带到别的会话。
    if (consumedDirty && reqGen === syncReqSeq
        && currentSession === sid && sessionEpoch === epoch) {
      syncDirty = true;
    }
  } finally {
    activeSyncReqs.delete(reqGen);
    if (force) forceSyncActive = Math.max(0, forceSyncActive - 1);
    // 只有仍属于当前会话/代际/流程的最新请求结束才推进指纹代际，作废期间发起或
    // 返回的 refreshFp。被切换/发送作废、或被更新请求取代的陈旧请求不影响当前
    // 视图，不得无谓作废当前会话刚发起的 refreshFp（其开始已推进过一次代际）。
    const stillCurrent = reqGen === syncReqSeq && currentSession === sid
      && sessionEpoch === epoch && flowEpoch === flow;
    if (stillCurrent) fpEpoch++;
    // 在途期间合并的普通刷新：等最新有效请求结束后补发一次。当前会话或代际已变
    // 时不补发，避免把刷新意图带到切换后的会话。
    if (syncQueued && currentSession === sid && sessionEpoch === epoch
        && !hasValidSyncInFlight()) {
      syncQueued = false;
      syncCurrentSession();
    }
  }
}

// 静默校准指纹（内容已经在流式过程中渲染到界面上，不需要重画）
async function refreshFp() {
  if (!currentSession) return;
  if (busy) {
    syncDirty = true;
    return;
  }
  const sid = currentSession;
  const epoch = sessionEpoch;
  const flow = flowEpoch;
  const fpGen = fpEpoch;
  const ctrl = typeof AbortController === "function" ? new AbortController() : null;
  const abortSync = () => {
    if (ctrl) {
      try { ctrl.abort(); } catch { /* 忽略中止失败 */ }
    }
  };
  const init = ctrl ? { signal: ctrl.signal } : undefined;
  try {
    const res = await withSyncTimeout(fetch(`/api/sessions/${sid}`, init), syncTimeoutMs, abortSync);
    if (!res.ok || currentSession !== sid || sessionEpoch !== epoch || busy || flowEpoch !== flow) {
      noteSyncDiscarded(sid, epoch, flow);
      return;
    }
    // 已有强制重绘开始/完成：这份迟到的指纹校准过期了，静默丢弃，
    // 不再写 renderedFp/已读/域，也不追加脏标记（待同步由强制重绘路径负责）。
    if (fpGen !== fpEpoch || hasValidSyncInFlight()) return;
    // 消息区还没有对齐到当前历史（强制重绘失败/被更新请求作废/语言切换）：
    // 这份快照不能当成「已显示」去校准指纹与已读，否则后台消息会被永久漏掉。
    // 保留待重画意图，交给下一次同步强制渲染完整历史。
    if (redrawPending || renderedFp === "") {
      redrawPending = true;
      syncDirty = true;
      return;
    }
    const data = await withSyncTimeout(res.json(), syncTimeoutMs, abortSync);
    if (currentSession !== sid || sessionEpoch !== epoch || busy || flowEpoch !== flow) {
      noteSyncDiscarded(sid, epoch, flow);
      return;
    }
    if (fpGen !== fpEpoch || hasValidSyncInFlight()) return;
    if (redrawPending || renderedFp === "") {
      redrawPending = true;
      syncDirty = true;
      return;
    }
    // 指纹只代表「条数 + 末条时间」，不能证明服务端历史里的每条消息都已上屏：
    // 其他客户端可能先写了消息而本页尚未收到通知/重绘。写回前核对历史气泡序列与
    // 当前 DOM 是否逐条一致；不一致或无法确认时绝不推进指纹/已读/域，改走完整
    // 强制重绘，把后台消息显示出来（已读只在真实渲染时推进）。
    if (!historyMatchesDom(data.messages)) {
      redrawPending = true;
      syncDirty = true;
      syncCurrentSession(true);
      return;
    }
    currentDomain = domainOf(data.messages);
    // 这一轮的内容是流式画上去的，不用重画；但它确实已经看过了。
    if (chatVisible() && data.messages.length) {
      markRead(sid, readMarkOf(data));
    }
    renderedFp = historyFp(data.messages);
    loadPinnedState();
  } catch { /* 忽略 */ }
}

// resyncIfDirty 在独占流程（发送/压缩）结束、busy 复位后调用：期间被跳过或丢弃的
// 轮询不能只靠 refreshFp 对齐指纹，否则后台新消息会被当成「已经显示过」永久漏掉。
// 强制同步会先让 renderedFp 失效，即使这次请求失败，下一次普通轮询也会重画。
async function resyncIfDirty() {
  if (!syncDirty || !currentSession || busy) return false;
  syncDirty = false;
  await syncCurrentSession(true);
  return true;
}

// syncAfterTurn 是发送成功收尾的同步出口：有脏标记就强制重同步完整历史；
// 指纹已失效或还有待重画意图时同样必须真实重画，不能只调用 refreshFp 把
// 尚未显示的后台消息校准成「已经看过」；只有消息区与当前历史已对齐时才走
// 轻量的指纹校准。
async function syncAfterTurn() {
  if (await resyncIfDirty()) return;
  if (redrawPending || renderedFp === "") {
    await syncCurrentSession(true);
    return;
  }
  refreshFp();
}

setInterval(syncCurrentSession, 5000);

// 「此刻」里的相对时间会过期：心跳的「下次约」、心情的回落都随时间变。
// 页面不可见时不发请求，回到页面时立刻补一次。
setInterval(() => {
  if (!document.hidden) loadPinnedState();
}, 60000);
document.addEventListener("visibilitychange", () => {
  if (document.hidden) return;
  loadPinnedState();
  // 回到页面：先把这一轮错过的内容画出来（它会顺手推进已读），再刷列表。
  if (currentSession && !busy) syncCurrentSession();
  loadSessions();
});

// ---------- 消息渲染 ----------

// fillEmptyHint 把空态容器填成首用引导：标题、说明、三个建议开场白与调整角色
// 设定的入口。容器本身仍是单个 .empty-hint，历史渲染与提示恢复逻辑只认这个类名。
function fillEmptyHint(hint) {
  if (!hint) return null;
  hint.textContent = "";
  const title = document.createElement("div");
  title.className = "empty-title";
  title.textContent = t("chat.emptyTitle");
  const desc = document.createElement("div");
  desc.className = "empty-desc";
  desc.textContent = t("chat.emptyDesc");
  const list = document.createElement("div");
  list.className = "empty-suggestions";
  for (const key of ["chat.suggestion1", "chat.suggestion2", "chat.suggestion3"]) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "empty-suggestion";
    btn.textContent = t(key);
    btn.addEventListener("click", async () => {
      if (busy || sending) return;
      // 输入框已有草稿或待发送附件时不覆盖、不代发，保护用户正在准备的内容。
      if (inputEl.value.trim() !== "" || pendingImages.length > 0 || pendingFiles.length > 0) {
        inputEl.focus();
        return;
      }
      // 刚选中的附件还在异步读取，数组此刻仍为空：等全部落地后再复查一次，
      // 否则读取完成时会把这批附件连同建议开场白一起发出去。
      const session = currentSession;
      const epoch = sessionEpoch;
      await settleAttachmentReads();
      if (busy || sending) return;
      if (currentSession !== session || sessionEpoch !== epoch) return;
      if (inputEl.value.trim() !== "" || pendingImages.length > 0 || pendingFiles.length > 0) {
        inputEl.focus();
        return;
      }
      inputEl.value = t(key);
      autoGrow();
      sendMessage();
    });
    list.appendChild(btn);
  }
  const persona = document.createElement("button");
  persona.type = "button";
  persona.className = "btn-ghost empty-persona-btn";
  persona.textContent = t("chat.editPersona");
  persona.title = t("chat.editPersonaTitle");
  persona.setAttribute("aria-label", t("chat.editPersonaTitle"));
  persona.addEventListener("click", () => openCharacterSettings());
  hint.append(title, desc, list, persona);
  return hint;
}

// openCharacterSettings 从空态直达角色设定：先切到插件栏目并等清单加载完，
// 再打开 roleplay 的配置弹窗；清单没加载出来就停在插件页，由页面显示错误。
async function openCharacterSettings() {
  showSettingsSection("plugins");
  const seq = stateJumpSeq;
  await openSettings();
  // 等待插件清单期间用户可能已返回聊天或切换栏目：迟到的响应不得再弹配置窗。
  if (seq !== stateJumpSeq) return;
  if (settingsView.classList.contains("hidden")) return;
  const active = $(".settings-nav-item.active");
  if (!active || active.dataset.section !== "plugins") return;
  if (!pluginsLoaded || pluginsLoading || pluginsLoadError) return;
  const roleplay = pluginsCache.find((p) => p && p.name === "roleplay");
  if (roleplay) openPluginConfig(roleplay);
}

function clearMessages() {
  messagesEl.textContent = "";
  // 重绘/切换会话会丢弃等待中的确认卡片，滚动锁也必须随之清空。
  releaseAllConfirmScrollLocks();
  followStick = true;
  hideScrollLatest();
  const hint = document.createElement("div");
  hint.className = "empty-hint";
  hint.id = "empty-hint";
  fillEmptyHint(hint);
  messagesEl.appendChild(hint);
}

function hideHint() {
  const hint = $("#empty-hint");
  if (hint) hint.remove();
}

// 距底部多少像素内算「贴着底」：用户上翻阅读时不再把人拽回底部。
const NEAR_BOTTOM_PX = 80;

// followStick 表示用户是否正在跟随最新内容，由滚动事件持续维护。内容插入后
// 再量一次距底会被「一次追加超过阈值的大块内容」误判成上翻阅读，因此插入前
// 的状态才是依据。
let followStick = true;

function nearBottom() {
  return messagesEl.scrollHeight - messagesEl.scrollTop - messagesEl.clientHeight <= NEAR_BOTTOM_PX;
}

function hideScrollLatest() {
  if (scrollLatestBtn) scrollLatestBtn.classList.add("hidden");
}

// 操作确认卡片在等待回答期间必须留在视口内：如果内容更新仍照常跟随底部，
// 高于视口的临时媒体气泡会把卡片与按钮顶到视口上方，而这一轮正阻塞在等回答。
// 分两个集合管理：pending 是所有待确认卡片（不管用户是否在跟随），pinned 是
// 当前纳入自动跟随锁定、需要保住可见的卡片。原本跟随底部或用户点「回到最新」
// 后把待确认卡片纳入 pinned；全部确认结束后再按最终意图恢复跟随底部。
const confirmPendingCards = new Set();
const confirmPinnedCards = new Set();
let confirmScrollResumeStick = false;
// 锁定期间记录最近一次已知的滚动位置（程序化滚动后的位置或用户滚动处理后的基准）。
// scroll 事件里只有 scrollTop 真的变了才算用户主动滚动；位置没变的事件（程序化滚动
// 自己触发的异步事件、测试 dispatch）不得被误判成上翻。
let confirmKnownScrollTop = null;

function confirmScrollLocked() {
  return confirmPinnedCards.size > 0;
}

function confirmScrollHasPending() {
  return confirmPendingCards.size > 0;
}

// 真正滚到可滚动范围底部（不套用 nearBottom 的 80px 容差）：有待确认卡片但
// 尚未锁定时，只有用户确实回到底部才重新纳入锁定，避免小幅上翻被容差拉回。
function confirmAtBottom() {
  return messagesEl.scrollHeight - (messagesEl.scrollTop || 0) - (messagesEl.clientHeight || 0) <= 1;
}

// confirmVisibleHeight 计算消息区真正可见的高度：悬浮输入框盖住底部时，
// 有效下界取消息区底边与输入框顶边的较小值；无测量或输入框不遮挡时退回完整高度。
function confirmVisibleHeight(viewRect, fullHeight) {
  if (!(fullHeight > 0)) return 0;
  const composer = typeof composerBox !== "undefined" ? composerBox : null;
  if (!composer || typeof composer.getBoundingClientRect !== "function") return fullHeight;
  if (!viewRect || typeof viewRect.top !== "number" || typeof viewRect.bottom !== "number") {
    return fullHeight;
  }
  const composerRect = composer.getBoundingClientRect();
  if (!composerRect || typeof composerRect.top !== "number") return fullHeight;
  const visible = Math.min(viewRect.bottom, composerRect.top) - viewRect.top;
  if (!(visible > 0)) return fullHeight;
  return Math.min(fullHeight, visible);
}

// measureConfirmElement 把元素位置换算到滚动内容坐标：真实浏览器用 getBoundingClientRect，
// 缺测量能力时回退 offsetTop/offsetHeight。
function measureConfirmElement(el, viewRect, scrollTop) {
  if (!el) return null;
  if (viewRect && typeof el.getBoundingClientRect === "function") {
    const rect = el.getBoundingClientRect();
    if (rect && typeof rect.top === "number" && typeof rect.height === "number") {
      return { top: rect.top - (viewRect.top || 0) + scrollTop, height: rect.height };
    }
  }
  if (typeof el.offsetTop === "number" || typeof el.offsetHeight === "number") {
    return {
      top: typeof el.offsetTop === "number" ? el.offsetTop : 0,
      height: typeof el.offsetHeight === "number" ? el.offsetHeight : 0,
    };
  }
  return null;
}

// revealConfirmCard 用真实布局把确认卡片完整摆进有效可见区：卡片能整张放进有效区时
// 保证整卡可见；卡片高于有效区时以底部 .confirm-actions 操作区为目标，保证整块
// 按钮区完整可见（操作区已完整可见则不动）；缺失操作区测量时回退到卡片底部可见。
function revealConfirmCard(box) {
  if (!box) return;
  const fullHeight = messagesEl.clientHeight || 0;
  if (fullHeight <= 0) return; // 界面不可见或无法测量时不改变滚动位置
  const viewRect = typeof messagesEl.getBoundingClientRect === "function"
    ? messagesEl.getBoundingClientRect()
    : null;
  const viewHeight = confirmVisibleHeight(viewRect, fullHeight);
  if (viewHeight <= 0) return;
  const scrollTop = messagesEl.scrollTop || 0;
  const card = measureConfirmElement(box, viewRect, scrollTop);
  if (!card) return;
  const cardTop = card.top;
  const cardHeight = card.height;
  const viewTop = scrollTop;
  const viewBottom = scrollTop + viewHeight;
  const cardBottom = cardTop + cardHeight;
  let next = scrollTop;
  if (cardHeight <= viewHeight) {
    // 卡片能完整放进有效可见区：保持整卡可见逻辑，已完整可见时不动
    if (cardTop < viewTop) {
      next = cardTop; // 卡片顶部滚出可见区上方：上移到卡片顶部贴齐
    } else if (cardBottom > viewBottom) {
      next = cardBottom - viewHeight; // 卡片底部在可见区下方：下移到卡片底部贴齐
    } else {
      return;
    }
  } else {
    // 卡片高于有效可见区：以底部操作区为目标，保证按钮区完整可见
    const actions = typeof box.querySelector === "function"
      ? box.querySelector(".confirm-actions")
      : null;
    const actionsBox = actions ? measureConfirmElement(actions, viewRect, scrollTop) : null;
    if (actionsBox && actionsBox.height > 0) {
      const actionTop = actionsBox.top;
      const actionBottom = actionTop + actionsBox.height;
      if (actionsBox.height >= viewHeight) {
        // 操作区本身高于有效区：优先保证其底部（按钮）可见，已可见则不动
        if (actionBottom > viewBottom || actionBottom < viewTop) next = actionBottom - viewHeight;
        else return;
      } else if (actionTop < viewTop) {
        next = actionTop; // 操作区顶部滚出上方：上移到操作区顶部贴齐
      } else if (actionBottom > viewBottom) {
        next = actionBottom - viewHeight; // 操作区底部滚出下方：下移到操作区底部贴齐
      } else {
        return; // 操作区已经完整可见：保持当前位置，不无谓跳动
      }
    } else if (cardBottom > viewBottom || cardBottom < viewTop) {
      // 缺失操作区测量时回退到保证卡片底部可见
      next = cardBottom - viewHeight;
    } else {
      return;
    }
  }
  // 上界仍按真实可滚动范围夹取，不能用扣掉输入框后的高度，否则干脆滚不到卡片。
  const maxScroll = Math.max(0, (messagesEl.scrollHeight || 0) - fullHeight);
  if (next < 0) next = 0;
  if (next > maxScroll) next = maxScroll;
  if (next !== scrollTop) {
    messagesEl.scrollTop = next;
    // 写入后立刻校准已知位置，程序化滚动产生的 scroll 事件不会被当成用户上翻。
    if (confirmScrollLocked()) confirmKnownScrollTop = messagesEl.scrollTop || 0;
  }
}

function revealLockedConfirmCards() {
  for (const box of confirmPinnedCards) revealConfirmCard(box);
  if (confirmScrollLocked()) confirmKnownScrollTop = messagesEl.scrollTop || 0;
}

function pinPendingConfirmCards() {
  if (confirmPendingCards.size === 0) return;
  for (const box of confirmPendingCards) {
    confirmPinnedCards.add(box);
    confirmScrollResumeStick = true;
  }
  revealLockedConfirmCards();
  confirmKnownScrollTop = messagesEl.scrollTop || 0;
}

// lockConfirmScroll 在确认请求到达时调用：任何确认请求都先登记为待确认卡片；
// 原本跟随底部时立即纳入锁定并摆进有效可见区；原本上翻阅读时不移动滚动、
// 不自动锁定，只亮出「回到最新」提示。
function lockConfirmScroll(box) {
  if (!box) return;
  confirmPendingCards.add(box);
  if (!followStick) {
    followBottom();
    return;
  }
  pinPendingConfirmCards();
  hideScrollLatest();
}

// releaseConfirmScrollLock 在确认收尾时逐块解锁：还有待确认卡片就保留剩余
// 锁定并摆回有效可见区；全部结束后按最终意图收尾（跟随则恢复并滚到底部，
// 一直上翻则保持原位置与 followStick=false）。
function releaseConfirmScrollLock(box) {
  if (!box) return;
  const wasPending = confirmPendingCards.delete(box);
  confirmPinnedCards.delete(box);
  if (!wasPending) return;
  if (confirmPendingCards.size > 0) {
    if (confirmScrollLocked()) revealLockedConfirmCards();
    return;
  }
  const resume = confirmScrollResumeStick;
  confirmScrollResumeStick = false;
  confirmPinnedCards.clear();
  confirmKnownScrollTop = null;
  if (!resume) return;
  followStick = true;
  messagesEl.scrollTop = messagesEl.scrollHeight;
  hideScrollLatest();
}

function releaseAllConfirmScrollLocks() {
  confirmPendingCards.clear();
  confirmPinnedCards.clear();
  confirmKnownScrollTop = null;
  if (!confirmScrollResumeStick) return;
  confirmScrollResumeStick = false;
  followStick = true;
  messagesEl.scrollTop = messagesEl.scrollHeight;
  hideScrollLatest();
}

// scrollBottom 用于「明确要求看最新」的场合：选中会话、发出自己的消息、点回到底部。
function scrollBottom() {
  followStick = true;
  if (confirmPendingCards.size > 0) {
    // 存在待确认卡片：把它们全部纳入锁定并优先展示卡片，不直接滚到底把卡片滚走
    pinPendingConfirmCards();
    hideScrollLatest();
    return;
  }
  if (confirmScrollLocked()) {
    revealLockedConfirmCards();
    return;
  }
  messagesEl.scrollTop = messagesEl.scrollHeight;
  hideScrollLatest();
}

// followBottom 用于流式输出与后台新消息：原本贴着底就继续跟随，已经上翻时保留位置并亮出提示。
function followBottom() {
  if (confirmScrollLocked()) {
    // 等待确认期间：后续新内容/流式跟随不得把确认卡片再次滚出视口
    revealLockedConfirmCards();
    return;
  }
  if (followStick) {
    if (confirmPendingCards.size > 0) {
      // 已在跟随且仍有待确认卡片：优先锁定并展示卡片，不拉到底部把卡片滚走
      pinPendingConfirmCards();
      hideScrollLatest();
      return;
    }
    messagesEl.scrollTop = messagesEl.scrollHeight;
    hideScrollLatest();
  } else if (scrollLatestBtn) {
    scrollLatestBtn.classList.remove("hidden");
  }
}

if (scrollLatestBtn) {
  scrollLatestBtn.addEventListener("click", () => scrollBottom());
}
messagesEl.addEventListener("scroll", () => {
  const scrollTop = messagesEl.scrollTop || 0;
  if (confirmScrollLocked()) {
    // 位置没变的事件（程序化滚动自身触发的异步事件、测试 dispatch）不是用户滚动
    if (confirmKnownScrollTop !== null && scrollTop === confirmKnownScrollTop) return;
    const known = confirmKnownScrollTop !== null ? confirmKnownScrollTop : scrollTop;
    if (scrollTop > known && nearBottom()) {
      // 用户向下滚回底部：切回跟随，重新纳入锁定并优先展示确认卡片
      followStick = true;
      pinPendingConfirmCards();
      hideScrollLatest();
    } else {
      // 方向优先：scrollTop 变小即使用户主动上翻，不套用 nearBottom() 的 80px
      // 容差；向下滚但未接近底部同样不拉回、不重新 pin。解除自动跟随但保留
      // 待确认记录，保持当前阅读位置。
      confirmPinnedCards.clear();
      confirmScrollResumeStick = false;
      confirmKnownScrollTop = null;
      followStick = false;
      if (scrollLatestBtn) scrollLatestBtn.classList.remove("hidden");
    }
    return;
  }
  if (confirmPendingCards.size > 0) {
    // 有待确认卡片但未锁定：只有真正到底部才重新纳入锁定；普通滚动事件不得
    // 借用 nearBottom() 容差把刚上翻的用户重新拉回卡片位置。
    if (nearBottom() && confirmAtBottom()) {
      followStick = true;
      pinPendingConfirmCards();
      hideScrollLatest();
    } else {
      followStick = false;
      if (scrollLatestBtn) scrollLatestBtn.classList.remove("hidden");
    }
    return;
  }
  followStick = nearBottom();
  if (followStick) hideScrollLatest();
});

function addBubble(role, text, images = [], files = [], audios = []) {
  hideHint();
  const wrap = document.createElement("div");
  wrap.className = `msg ${role}`;
  const bubble = document.createElement("div");
  bubble.className = "bubble";
  if (role === "assistant") {
    bubble.classList.add("md");
    // 图片与语音容器和 Markdown 正文容器分离：流式增量只刷新正文，媒体节点保持不变。
    // 媒体是在工具执行中发出去的，接着才是这一轮的话：媒体容器排在正文之前。
    if ((images && images.length) || (audios && audios.length)) {
      const box = ensureBubbleMedia(bubble);
      addImages(box, images);
      addAudios(box, audios);
    }
    renderMarkdown(ensureBubbleBody(bubble), text);
  } else {
    addImages(bubble, images);
    addFileCards(bubble, files);
    if (text) {
      const line = document.createElement("div");
      line.textContent = text;
      bubble.appendChild(line);
    }
  }
  wrap.appendChild(bubble);
  if (role === "assistant") {
    bubble._rawText = text || "";
    const actions = document.createElement("div");
    actions.className = "msg-actions" + (text ? "" : " hidden");
    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.className = "msg-action";
    copyBtn.textContent = t("chat.copy");
    copyBtn.title = t("chat.copyMessage");
    copyBtn.setAttribute("aria-label", t("chat.copyMessage"));
    copyBtn.addEventListener("click", async () => {
      const raw = bubble._rawText || "";
      if (raw && await copyText(raw)) flashCopied(copyBtn);
    });
    actions.appendChild(copyBtn);
    wrap.appendChild(actions);
  }
  messagesEl.appendChild(wrap);
  followBottom();
  return bubble;
}

// 会话图片的地址。助手发出去的图片与用户发来的共用同一个附件接口。
function imageSrc(name) {
  return `/api/sessions/${encodeURIComponent(currentSession)}/images/${encodeURIComponent(name)}`;
}

// fileAudioSrc 语音附件的内联播放地址（支持 Range 拖动进度，不触发下载）。
function fileAudioSrc(storedOrName) {
  return `/api/sessions/${encodeURIComponent(currentSession)}/files/${encodeURIComponent(storedOrName)}?inline=1`;
}

// ensureBubbleMedia 取/建助手气泡里的图片容器。图片容器固定在正文容器之前，
// 流式增量只重建正文，图片节点（及图片查看器的焦点）因此跨 delta 保持同一份。
function ensureBubbleMedia(bubble) {
  const existing = typeof bubble.querySelector === "function"
    ? bubble.querySelector(".bubble-media") : null;
  if (existing) return existing;
  const media = document.createElement("div");
  media.className = "bubble-media";
  const body = typeof bubble.querySelector === "function"
    ? bubble.querySelector(".bubble-body") : null;
  if (body) bubble.insertBefore(media, body);
  else bubble.appendChild(media);
  return media;
}

// addAudios 把一组语音播放器塞进容器。audio 标签不带文本节点，不干扰气泡文本签名。
function addAudios(container, audios) {
  if (!audios || audios.length === 0) return;
  const frag = document.createDocumentFragment();
  for (const src of audios) {
    if (!src) continue;
    const el = document.createElement("audio");
    el.className = "chat-audio";
    el.src = src;
    el.controls = true;
    el.preload = "none";
    el.setAttribute("controls", "");
    el.setAttribute("preload", "none");
    el.setAttribute("aria-label", t("chat.voiceMessage"));
    el.title = t("chat.voiceMessage");
    frag.appendChild(el);
  }
  container.appendChild(frag);
}

// ensureBubbleBody 取/建助手气泡里的 Markdown 正文容器。
function ensureBubbleBody(bubble) {
  const existing = typeof bubble.querySelector === "function"
    ? bubble.querySelector(".bubble-body") : null;
  if (existing) return existing;
  const body = document.createElement("div");
  body.className = "bubble-body";
  bubble.appendChild(body);
  return body;
}

// addImages 把一组图片地址塞进容器；before 非空时插在它前面（用于「先图后话」）。
function addImages(container, images, before = null) {
  if (!images || images.length === 0) return;
  const frag = document.createDocumentFragment();
  for (const src of images) {
    const img = document.createElement("img");
    img.className = "chat-image";
    img.src = src;
    img.alt = t("chat.imageAlt");
    img.loading = "lazy";
    img.tabIndex = 0; // 键盘可聚焦，打开查看器后焦点从这里还原
    img.setAttribute("role", "button");
    img.setAttribute("aria-label", t("chat.imageAlt"));
    img.title = t("chat.imageAlt");
    // 气泡里只放缩略图，点开才按原尺寸看细节
    img.addEventListener("click", () => openImageViewer(src, img));
    img.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        openImageViewer(src, img);
      }
    });
    frag.appendChild(img);
  }
  if (before) container.insertBefore(frag, before);
  else container.appendChild(frag);
}

// openImageViewer 打开一张原图。点击遮罩或按 Esc 关闭；图片本身就是遮罩的一部分，
// 所以点图也能关，不需要另做关闭按钮。
function openImageViewer(src, trigger) {
  const overlay = document.createElement("div");
  overlay.className = "image-viewer";
  overlay.setAttribute("role", "dialog");
  overlay.setAttribute("aria-modal", "true");
  overlay.setAttribute("aria-label", t("chat.imageAlt"));
  const img = document.createElement("img");
  img.src = src;
  img.alt = t("chat.imageAlt");
  overlay.appendChild(img);

  const close = () => {
    overlay.remove();
    document.removeEventListener("keydown", onKey);
    document.body.classList.remove("viewing-image");
    popModalFocus(overlay);
  };
  const onKey = (e) => {
    if (e.key === "Escape") close();
  };
  overlay.addEventListener("click", close);
  document.addEventListener("keydown", onKey);
  document.body.classList.add("viewing-image");
  // 记住真正的触发元素（缩略图）：鼠标点击不一定把焦点给它，先对齐再入栈。
  if (trigger && trigger.isConnected && document.activeElement !== trigger && typeof trigger.focus === "function") {
    trigger.focus({ preventScroll: true });
  }
  document.body.appendChild(overlay);
  pushModalFocus(overlay);
}

function formatFileSize(n) {
  const size = Number(n) || 0;
  if (size >= 1024 * 1024) return (size / 1024 / 1024).toFixed(1) + " MB";
  if (size >= 1024) return (size / 1024).toFixed(1) + " KB";
  return size > 0 ? size + " B" : "";
}

function fileDownloadURL(file) {
  if (file.url) return file.url;
  if (file.stored && currentSession) {
    return "/api/sessions/" + encodeURIComponent(currentSession) + "/files/" + encodeURIComponent(file.stored);
  }
  return "";
}

function addFileCards(container, files) {
  for (const file of files || []) {
    const href = fileDownloadURL(file);
    const card = document.createElement(href ? "a" : "div");
    card.className = "chat-file" + (href ? " chat-file-link" : "");
    if (href) {
      card.href = href;
      card.download = file.name || "";
      card.title = t("chat.downloadFile");
    }
    const name = document.createElement("span");
    name.className = "chat-file-name";
    name.textContent = file.name || t("chat.fileFallback");
    const size = document.createElement("span");
    size.className = "chat-file-size";
    size.textContent = formatFileSize(file.size);
    card.append(name, size);
    container.appendChild(card);
  }
}

// kind 供显示内容筛选按块过滤；不传表示不受筛选影响（如「已停止生成」这类提示）
function addSysBlock(text, kind, ts) {
  hideHint();
  const div = document.createElement("div");
  div.className = "sys-block";
  if (kind) div.dataset.kind = kind;
  // 历史注记带时间戳：与常驻 SSE 的 notice 事件按会话 + ts 去重。
  if (ts) div.dataset.ts = String(ts);
  div.textContent = text;
  messagesEl.appendChild(div);
  followBottom();
  return div;
}

function addSummaryBlock(text, files = [], images = [], audios = []) {
  hideHint();
  const details = document.createElement("details");
  details.className = "thinking-block";
  const summary = document.createElement("summary");
  summary.textContent = t("block.summary");
  details.appendChild(summary);
  const div = document.createElement("div");
  div.className = "thinking-content";
  div.textContent = text;
  // 压缩后原来的消息行被物理删除，她发过的照片靠引用搬到摘要上，否则一压缩就没了
  addImages(div, images);
  addAudios(div, audios);
  addFileCards(div, files);
  details.appendChild(div);
  messagesEl.appendChild(details);
  followBottom();
  return details;
}

function addThinkingBlock(text, open, before = null) {
  hideHint();
  const details = document.createElement("details");
  details.className = "thinking-block";
  details.dataset.kind = "thinking";
  if (open) details.open = true;
  const summary = document.createElement("summary");
  summary.textContent = t("block.thinking");
  details.appendChild(summary);
  const div = document.createElement("div");
  div.className = "thinking-content";
  div.textContent = text;
  details.appendChild(div);
  // before 指向流式临时媒体气泡时插在它之前（思考属于这条即将生成的 assistant，
  // 必须排在气泡之前）；不移动媒体节点本身。
  if (before && before.parentNode === messagesEl) messagesEl.insertBefore(details, before);
  else messagesEl.appendChild(details);
  followBottom();
  return details;
}

function addToolBlock(name, args, result, before = null) {
  hideHint();
  const details = document.createElement("details");
  details.className = "tool-block";
  details.dataset.kind = "tool";

  const summary = document.createElement("summary");
  summary.append(t("block.tool") + " ");
  const toolName = document.createElement("span");
  toolName.className = "tool-name";
  toolName.textContent = name;
  summary.appendChild(toolName);
  details.appendChild(summary);

  const detail = document.createElement("div");
  detail.className = "tool-detail";
  setToolDetail(detail, args, result);
  details.appendChild(detail);

  // 流式期间工具块先于下一条 assistant 的媒体气泡：插在临时媒体气泡之前。
  if (before && before.parentNode === messagesEl) messagesEl.insertBefore(details, before);
  else messagesEl.appendChild(details);
  followBottom();
  return details;
}

function setToolDetail(detailEl, args, result) {
  detailEl.textContent = "";
  const argsLabel = document.createElement("span");
  argsLabel.className = "label";
  argsLabel.textContent = t("block.toolArgs");
  detailEl.appendChild(argsLabel);
  detailEl.appendChild(document.createTextNode(formatArgs(args) + "\n"));
  if (result !== undefined && result !== null) {
    const resLabel = document.createElement("span");
    resLabel.className = "label";
    resLabel.textContent = t("block.toolResult");
    detailEl.appendChild(resLabel);
    detailEl.appendChild(document.createTextNode(result));
  } else {
    const running = document.createElement("span");
    running.className = "label";
    running.textContent = t("block.toolRunning");
    detailEl.appendChild(running);
  }
}

// addPromptBlock 展示本次调用实际提交给模型的请求体。内容可能有几十万字，
// 因此默认折叠且延迟到展开那一刻才格式化并写进 DOM——每轮都渲染一遍会明显卡顿。
function addPromptBlock(payload, before = null) {
  hideHint();
  const details = document.createElement("details");
  details.className = "prompt-block";
  details.dataset.kind = "prompt";
  details.dataset.session = currentSession || "";
  details.dataset.turn = String(promptTurnId);

  const text = JSON.stringify(payload, null, 2);
  const summary = document.createElement("summary");
  summary.textContent = t("block.prompt");
  const size = document.createElement("span");
  size.className = "prompt-size";
  const msgCount = (payload && payload.messages && payload.messages.length) || 0;
  size.textContent = t("block.promptSize", { n: msgCount, size: formatSize(text.length) });
  summary.appendChild(size);
  details.appendChild(summary);

  const content = document.createElement("div");
  content.className = "prompt-content";
  details.appendChild(content);

  let filled = false;
  details.addEventListener("toggle", () => {
    if (!details.open || filled) return;
    filled = true;
    content.textContent = text;
  });

  // 流式期间提示词块属于下一次调用，排在下一条 assistant 媒体气泡之前。
  if (before && before.parentNode === messagesEl) messagesEl.insertBefore(details, before);
  else messagesEl.appendChild(details);
  followBottom();
  return details;
}

function formatSize(chars) {
  if (chars < 1000) return t("size.chars", { n: chars });
  if (chars < 1000000) return t("size.kchars", { n: (chars / 1000).toFixed(1) });
  return t("size.mchars", { n: (chars / 1000000).toFixed(2) });
}

function formatArgs(args) {
  if (args == null) return "{}";
  try {
    return JSON.stringify(typeof args === "string" ? JSON.parse(args) : args);
  } catch {
    return String(args);
  }
}

function addError(text, onRetry) {
  hideHint();
  const div = document.createElement("div");
  div.className = "msg-error";
  div.textContent = text;
  if (onRetry) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-ghost msg-retry";
    btn.textContent = t("chat.retry");
    btn.addEventListener("click", () => {
      if (busy || sending) return;
      btn.disabled = true;
      div.remove(); // 重试替换掉这条错误提示，不留一条过期的报错在对话里
      onRetry();
    });
    div.appendChild(btn);
  }
  messagesEl.appendChild(div);
  followBottom();
}

// ---------- 失败草稿（按会话保存） ----------

function renderFailedDraft() {
  const existing = messagesEl.querySelector(".draft-recovery");
  if (existing) existing.remove();
  if (!currentSession) return;
  // 按钮归属创建时的会话与那条草稿：selectSession 在请求返回前就改掉了
  // currentSession，旧按钮必须核对身份，不能去操作新会话的草稿。
  const sid = currentSession;
  const draft = failedDrafts.get(sid);
  if (!draft) {
    // 放弃/恢复掉最后一条失败草稿后，空历史需要把空态提示补回来；
    // 若仍有消息、提示词块或会话提示，restoreEmptyHintIfNeeded 不会误插。
    restoreEmptyHintIfNeeded();
    return;
  }
  hideHint();
  const div = document.createElement("div");
  div.className = "msg-error draft-recovery";
  div.textContent = draft.error || t("common.unknownError");
  const restore = document.createElement("button");
  restore.type = "button";
  restore.className = "btn-ghost msg-restore";
  restore.textContent = t("chat.restoreDraft");
  restore.addEventListener("click", async () => {
    if (busy || sending) return;
    // 恢复也占住发送互斥状态：等待附件读取期间点发送会被挡住，不会先清掉草稿。
    sending = true;
    restore.disabled = true;
    try {
      // 还在读取的附件落地后再算合并上限，否则读取完成后追加会突破限制。
      await settleAttachmentReads();
      if (busy || currentSession !== sid || failedDrafts.get(sid) !== draft) return;
      restoreFailedDraft(sid, draft);
    } finally {
      sending = false;
      if (failedDrafts.get(sid) === draft) restore.disabled = false;
    }
  });
  const discard = document.createElement("button");
  discard.type = "button";
  discard.className = "btn-ghost msg-discard";
  discard.textContent = t("chat.discardDraft");
  discard.addEventListener("click", () => {
    if (busy || sending) return;
    if (currentSession !== sid || failedDrafts.get(sid) !== draft) return;
    releaseFailedDraft(sid);
  });
  div.append(restore, discard);
  messagesEl.appendChild(div);
  followBottom();
}

function saveFailedDraft(sessionId, draft) {
  if (!sessionId || deletedSessions.has(sessionId)) return;
  failedDrafts.set(sessionId, {
    text: draft.text || "",
    images: (draft.images || []).slice(),
    files: (draft.files || []).slice(),
    error: draft.error || "",
  });
  if (currentSession === sessionId) renderFailedDraft();
}

// 只从内存里忘掉草稿（恢复成功或测试用），不释放附件 URL：文件对象会被
// 待发送列表继续使用。
function clearFailedDraft(sessionId) {
  if (!sessionId || !failedDrafts.has(sessionId)) return;
  failedDrafts.delete(sessionId);
  if (currentSession === sessionId) renderFailedDraft();
}

// 释放草稿附件 URL 前，先把界面上仍引用它的本地文件卡片（失败后强制同步也没
// 成功、尚未被历史重绘清掉的用户气泡）降级成纯展示，避免留下点开就失败的链接。
function detachFileCards(url) {
  for (const card of messagesEl.querySelectorAll("a.chat-file-link")) {
    if (card.getAttribute("href") !== url) continue;
    card.removeAttribute("href");
    card.removeAttribute("download");
    card.removeAttribute("title");
    card.classList.remove("chat-file-link");
  }
}

// 释放一份本地附件的 Blob URL：先让仍引用它的文件卡片降级为纯展示，再撤销
// URL，避免页面上留下点开就失败的下载链接。
function releaseFileURL(url) {
  if (!url) return;
  detachFileCards(url);
  URL.revokeObjectURL(url);
}

// 放弃草稿或会话被删除时调用：除了丢掉 Base64 数据，也释放草稿附件创建的
// Blob URL，避免大附件留在内存里直到页面刷新。
function releaseFailedDraft(sessionId) {
  const draft = failedDrafts.get(sessionId);
  if (!draft) return;
  failedDrafts.delete(sessionId);
  for (const f of draft.files || []) {
    releaseFileURL(f.url);
  }
  if (currentSession === sessionId) renderFailedDraft();
}

// 等待当前排队的附件读取全部落地；等待期间又排入新读取就继续等，确保草稿
// 恢复时的合并上限校验看到最终数量。
async function settleAttachmentReads() {
  let img = imageReadPromise;
  let file = fileReadPromise;
  await Promise.all([img, file]);
  while (img !== imageReadPromise || file !== fileReadPromise) {
    img = imageReadPromise;
    file = fileReadPromise;
    await Promise.all([img, file]);
  }
}

// 把失败草稿放回输入框与待发送列表。合并后的附件先按与选择附件相同的数量、
// 总容量上限检查；超限时什么都不改，恢复入口保留并提示用户先移除部分附件。
function restoreFailedDraft(sessionId, draft) {
  if (!draft || currentSession !== sessionId || failedDrafts.get(sessionId) !== draft) return;
  const addImages = (draft.images || []).filter((img) => !pendingImages.includes(img));
  const addFiles = (draft.files || []).filter((f) => !pendingFiles.includes(f));
  const imageBytes = pendingImages.reduce((n, img) => n + img.size, 0) +
    addImages.reduce((n, img) => n + img.size, 0);
  const fileBytes = pendingFiles.reduce((n, f) => n + f.size, 0) +
    addFiles.reduce((n, f) => n + f.size, 0);
  if (pendingImages.length + addImages.length > MAX_IMAGES ||
      imageBytes > MAX_IMAGE_TOTAL ||
      pendingFiles.length + addFiles.length > MAX_FILES ||
      fileBytes > MAX_FILE_TOTAL) {
    addSysBlock(t("chat.draftRestoreLimit"));
    return;
  }
  if (inputEl.value.trim() === "") {
    inputEl.value = draft.text || "";
  } else if (draft.text) {
    inputEl.value = inputEl.value.replace(/\s+$/, "") + "\n" + draft.text;
  }
  autoGrow();
  pendingImages.push(...addImages);
  pendingFiles.push(...addFiles);
  renderPendingImages();
  renderPendingFiles();
  inputEl.focus();
  clearFailedDraft(sessionId);
}

// ---------- 会话级临时提示（按会话保存） ----------
// 可重试错误（含 retry_of 回调）、无正文提示、自动/手动压缩失败这类 DOM-only 提示
// 不落盘，但发送/压缩收尾的补同步重绘会清空消息区；按会话记住它们，由
// renderHistory 末尾统一重挂，切换会话不会串，也不会因迟到旧轮询触发的后续重绘
// 而丢失。同一会话可以同时有多条（如压缩失败与无正文提示、失败压缩与旧重试入口），
// 按加入顺序全部挂出；同一内容重复设置只更新那一条，不重复堆叠。
let sessionNotices = new Map(); // sessionId -> [{ kind: "error"|"sys", text, retry? }]

// 提示清空后若消息区已经没有任何实质内容，把空态提示放回去；仍有消息、提示词块、
// 失败草稿、系统块、会话提示等时不动，避免在非空内容里误插。
// （renderSessionNotice 会先移除自己的 .session-notice；这里保留对其它提示的检测，
// 供 renderFailedDraft 等调用方复用，不会误把还挂着的提示清掉。）
function restoreEmptyHintIfNeeded() {
  if (!messagesEl || !messagesEl.children) return;
  const kids = Array.from(messagesEl.children);
  const hasHint = kids.some((n) => n && n.classList && n.classList.contains("empty-hint"));
  const hasContent = kids.some((n) => n && n.classList && !n.classList.contains("empty-hint"));
  if (hasContent || hasHint) return;
  clearMessages();
}

function renderSessionNotice() {
  for (const n of messagesEl.querySelectorAll(".session-notice")) n.remove();
  if (!currentSession) return;
  const notices = sessionNotices.get(currentSession) || [];
  if (notices.length === 0) {
    restoreEmptyHintIfNeeded();
    return;
  }
  hideHint();
  const sessionId = currentSession;
  for (const notice of notices) {
    if (notice.kind === "sys") {
      const div = document.createElement("div");
      div.className = "sys-block session-notice";
      div.textContent = notice.text;
      messagesEl.appendChild(div);
      continue;
    }
    const div = document.createElement("div");
    div.className = "msg-error session-notice";
    div.textContent = notice.text;
    if (notice.retry) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn-ghost msg-retry";
      btn.textContent = t("chat.retry");
      btn.addEventListener("click", () => {
        if (busy || sending) return;
        if (currentSession !== sessionId || deletedSessions.has(sessionId)) return;
        btn.disabled = true;
        // 重试意味着这一轮重来：清掉该会话全部临时提示（含并存的压缩失败等），
        // 再由 retry 回调发起新一轮发送。
        clearSessionNotice(sessionId);
        notice.retry();
      });
      div.appendChild(btn);
    }
    messagesEl.appendChild(div);
  }
  followBottom();
}

function setSessionNotice(sessionId, notice) {
  if (!sessionId || deletedSessions.has(sessionId) || !notice || !notice.text) return;
  const list = sessionNotices.get(sessionId) || [];
  const idx = list.findIndex((n) => n && n.kind === notice.kind && n.text === notice.text);
  if (idx >= 0) list[idx] = notice;
  else list.push(notice);
  sessionNotices.set(sessionId, list);
  if (currentSession === sessionId) renderSessionNotice();
}

function clearSessionNotice(sessionId) {
  if (!sessionId || !sessionNotices.has(sessionId)) return;
  sessionNotices.delete(sessionId);
  if (currentSession === sessionId) renderSessionNotice();
}

// addConfirmBlock 渲染一次操作确认请求。这一轮对话正阻塞在这里等回答，
// 因此不设默认动作：必须显式点一个按钮，或让它超时（按拒绝处理）。
function addConfirmBlock(ev, before = null) {
  hideHint();
  const box = document.createElement("div");
  box.className = "confirm-block";

  const head = document.createElement("div");
  head.className = "confirm-head";
  head.textContent = "⚠️ " + (ev.title || t("block.confirmTitle"));
  box.appendChild(head);

  if (ev.reason) {
    const reason = document.createElement("div");
    reason.className = "confirm-reason";
    reason.textContent = ev.reason;
    box.appendChild(reason);
  }

  const detail = document.createElement("pre");
  detail.className = "confirm-detail";
  detail.textContent = ev.detail || "";
  box.appendChild(detail);

  const actions = document.createElement("div");
  actions.className = "confirm-actions";
  const status = document.createElement("span");
  status.className = "confirm-status";
  const deny = document.createElement("button");
  deny.type = "button";
  deny.className = "btn-ghost";
  deny.textContent = t("block.confirmDeny");
  const allow = document.createElement("button");
  allow.type = "button";
  allow.className = "btn-danger";
  allow.textContent = t("block.confirmAllow");

  const settle = (approved, note) => {
    allow.remove();
    deny.remove();
    box.classList.add(approved ? "confirm-allowed" : "confirm-denied");
    status.textContent = note;
  };
  const answer = async (approved) => {
    allow.disabled = true;
    deny.disabled = true;
    try {
      const res = await fetch("/api/confirmations/" + encodeURIComponent(ev.id), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ approved }),
      });
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || "HTTP " + res.status);
      }
      // 定稿交给 confirm_done 事件统一处理，避免两处各写一遍
    } catch (e) {
      allow.disabled = false;
      deny.disabled = false;
      status.textContent = t("block.confirmSubmitFailed", { msg: errText(e) });
    }
  };
  deny.addEventListener("click", () => answer(false));
  allow.addEventListener("click", () => answer(true));

  actions.append(status, deny, allow);
  box.appendChild(actions);
  // 确认卡片在等待回答期间先于下一条 assistant 媒体气泡（答复正文排在卡片之后）。
  // 滚动位置由调用方的 lockConfirmScroll 负责摆进视口；这里不跟随底部，否则媒体
  // 气泡高于视口时会把卡片与操作按钮顶到视口上方。
  if (before && before.parentNode === messagesEl) messagesEl.insertBefore(box, before);
  else messagesEl.appendChild(box);
  return { el: box, settle };
}

// ---------- 会话注记去重 ----------
// 历史渲染与常驻 SSE 通道可能先后送达同一条已落盘注记（同一会话 + 同一时间戳）：
// 例如 refreshFp 先强制重画显示了已落盘的注记，随后延迟的 notice 事件才到达。
// 去重只需要当前正在显示会话的 ts：只维护一份集合 + 所属会话，切换/清空/删除
// 当前会话时重置，访问过的会话再多也不会累积旧条目。没有 ts 的旧报文照常追加。
let shownNoticeSession = null;
let shownNoticeTs = new Set();

// resetShownNotices 以一次历史渲染为权威快照重置当前会话已显示的注记集合：切换
// 会话不串状态，重新渲染历史后也只认快照里真实出现过的注记（不会误压制其它 ts）。
function resetShownNotices(sessionId) {
  shownNoticeSession = sessionId || null;
  shownNoticeTs = new Set();
}

// ensureShownNoticeScope 惰性对齐当前会话：实时 notice 在当前会话已切换但还没走
// 历史渲染时到达，也按新会话作用域清空集合，不沿用旧会话的 ts 误压制。
function ensureShownNoticeScope() {
  if (shownNoticeSession !== (currentSession || null)) {
    resetShownNotices(currentSession);
  }
}

function noticeWasShown(ts) {
  if (!ts) return false;
  ensureShownNoticeScope();
  return shownNoticeTs.has(String(ts));
}

function rememberShownNotice(ts) {
  if (!ts) return;
  ensureShownNoticeScope();
  shownNoticeTs.add(String(ts));
}

// handleNoticeEvent 处理一条实时 notice 事件：当前会话且未显示过的注记才追加。
// 重复事件仍刷新会话列表与已读（markRead 只前进，无副作用），只是不再重复挂节点。
function handleNoticeEvent(n) {
  if (!n || !n.content) return;
  // 注记同样更新了那个会话的 last_message_at：列表刷一下，未读点才跟得上，
  // 不管这条注记是不是当前会话的。
  loadSessions();
  if (n.session_id !== currentSession) return;
  if (!noticeWasShown(n.ts)) {
    addSysBlock(n.content, "notice", n.ts);
    rememberShownNotice(n.ts);
  }
  if (chatVisible()) markRead(n.session_id, parseTS(n.ts));
}

function renderHistory(messages) {
  clearMessages();
  // 历史渲染是当前会话的权威快照：重置该会话已显示注记的集合（按快照里的
  // 注记 ts 重建），切换会话不串状态，重新渲染也不会误压制其它注记。
  resetShownNotices(currentSession);
  if (!messages || messages.length === 0) {
    renderFailedDraft();
    renderSessionNotice();
    return;
  }
  hideHint();
  const toolBlocks = {}; // tool_call id -> {el, args}
  for (const m of messages) {
    if (m.kind === "summary") {
      const files = (m.files || []).filter((file) => file.name || file.stored);
      const media = (m.media || []).filter((img) => img.name).map((img) => imageSrc(img.name));
      const audios = (m.audio || []).filter((a) => a && (a.stored || a.name)).map((a) => fileAudioSrc(a.stored || a.name));
      addSummaryBlock(m.content, files, media, audios);
    } else if (m.kind === "notice") {
      // 会话注记：只给人看的一行，模型从来看不到它
      addSysBlock(m.content, "notice", m.ts);
      // 记下已显示的注记 ts：延迟到达的同一条实时 notice 事件不再重复追加。
      rememberShownNotice(m.ts);
    } else if (m.role === "user" && (m.kind === "ephemeral" || m.origin === "heartbeat")) {
      // 机器注入的一次性输入：不渲染成用户气泡，只留一行来源提示。
      // origin=heartbeat 的兜底覆盖标记机制上线前落盘的旧心跳。
      addSysBlock(
        m.origin === "heartbeat"
          ? t("block.heartbeat")
          : t("block.backgroundWake", { origin: m.origin || t("block.backgroundWakeSystem") }),
        m.origin === "heartbeat" ? "heartbeat" : "ephemeral");
    } else if (m.role === "user") {
      const images = (m.images || [])
        .filter((img) => img.name)
        .map((img) => imageSrc(img.name));
      const files = (m.files || []).filter((file) => file.name || file.stored);
      const bubble = addBubble("user", m.content, images, files);
      const wrap = bubble && bubble.parentElement;
      // 打上历史来源标记：提示词锚点的 beforeSame 只统计真正来自历史渲染的用户
      // 气泡，乐观气泡与命令气泡不参与计数，避免重发同文时误判成歧义。
      if (wrap && wrap.dataset) wrap.dataset.fromHistory = "1";
    } else if (m.role === "assistant") {
      if (m.reasoning_content) addThinkingBlock(m.reasoning_content, false);
      // 她发出去的图片与语音挂在 assistant 消息上（m.media / m.audio），只给界面看
      const images = (m.media || []).filter((img) => img.name).map((img) => imageSrc(img.name));
      const audios = (m.audio || []).filter((a) => a && (a.stored || a.name)).map((a) => fileAudioSrc(a.stored || a.name));
      if (m.content || images.length || audios.length) addBubble("assistant", m.content, images, [], audios);
      for (const tc of m.tool_calls || []) {
        toolBlocks[tc.id] = { el: addToolBlock(tc.name, tc.arguments), args: tc.arguments };
      }
    } else if (m.role === "tool") {
      const tb = toolBlocks[m.tool_call_id];
      if (tb) setToolDetail(tb.el.querySelector(".tool-detail"), tb.args, m.content);
    }
  }
  // 重绘清掉了消息区：当前会话若留有失败草稿或临时提示，把它们重新挂出来。
  renderFailedDraft();
  renderSessionNotice();
}

// ---------- 发送消息 + SSE 流 ----------

function renderPendingImages() {
  pendingImagesEl.textContent = "";
  pendingImagesEl.classList.toggle("hidden", pendingImages.length === 0);
  pendingImages.forEach((img, index) => {
    const wrap = document.createElement("div");
    wrap.className = "pending-image";
    const el = document.createElement("img");
    el.src = img.dataUrl;
    el.alt = t("chat.imageAlt");
    const remove = document.createElement("button");
    remove.type = "button";
    remove.textContent = "×";
    remove.title = t("common.delete");
    remove.setAttribute("aria-label", t("common.delete"));
    remove.addEventListener("click", () => {
      pendingImages.splice(index, 1);
      renderPendingImages();
    });
    wrap.append(el, remove);
    pendingImagesEl.appendChild(wrap);
  });
}

function renderPendingFiles() {
  pendingFilesEl.textContent = "";
  pendingFilesEl.classList.toggle("hidden", pendingFiles.length === 0);
  pendingFiles.forEach((file, index) => {
    const chip = document.createElement("div");
    chip.className = "pending-file";
    const name = document.createElement("span");
    name.className = "pending-file-name";
    name.textContent = file.name;
    name.title = file.name;
    const size = document.createElement("span");
    size.className = "pending-file-size";
    size.textContent = formatFileSize(file.size);
    const remove = document.createElement("button");
    remove.type = "button";
    remove.textContent = "×";
    remove.title = t("common.delete");
    remove.setAttribute("aria-label", t("common.delete") + " " + file.name);
    remove.addEventListener("click", () => {
      releaseFileURL(file.url);
      pendingFiles.splice(index, 1);
      renderPendingFiles();
    });
    chip.append(name, size, remove);
    pendingFilesEl.appendChild(chip);
  });
}

function readFileDataURL(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result);
    reader.onerror = () => reject(reader.error || new Error("read failed"));
    reader.readAsDataURL(file);
  });
}

async function addImageFiles(files) {
  for (const file of files) {
    if (pendingImages.length >= MAX_IMAGES) {
      addSysBlock(t("chat.imageLimit"));
      break;
    }
    if (!["image/png", "image/jpeg", "image/gif"].includes(file.type)) {
      addSysBlock(t("chat.imageType"));
      continue;
    }
    if (file.size > MAX_IMAGE_BYTES) {
      addSysBlock(t("chat.imageSize"));
      continue;
    }
    const total = pendingImages.reduce((n, img) => n + img.size, 0);
    if (total + file.size > MAX_IMAGE_TOTAL) {
      addSysBlock(t("chat.imageTotal"));
      break;
    }
    let dataUrl;
    try {
      dataUrl = await readFileDataURL(file);
    } catch (err) {
      console.error(err);
      continue; // 单个文件读不出来不拖垮同批其余文件
    }
    const comma = dataUrl.indexOf(",");
    if (comma < 0) continue;
    const head = dataUrl.slice(5, comma);
    pendingImages.push({
      name: file.name,
      mediaType: head.split(";")[0],
      dataBase64: dataUrl.slice(comma + 1),
      dataUrl,
      size: file.size,
    });
  }
  renderPendingImages();
}

async function addRegularFiles(files) {
  for (const file of files) {
    if (pendingFiles.length >= MAX_FILES) {
      addSysBlock(t("chat.fileLimit"));
      break;
    }
    if (file.size === 0) {
      addSysBlock(t("chat.fileEmpty"));
      continue;
    }
    if (file.size > MAX_FILE_BYTES) {
      addSysBlock(t("chat.fileSize"));
      continue;
    }
    const total = pendingFiles.reduce((n, f) => n + f.size, 0);
    if (total + file.size > MAX_FILE_TOTAL) {
      addSysBlock(t("chat.fileTotal"));
      break;
    }
    let dataUrl;
    try {
      dataUrl = await readFileDataURL(file);
    } catch (err) {
      console.error(err);
      continue; // 单个文件读不出来不拖垮同批其余文件
    }
    const comma = dataUrl.indexOf(",");
    if (comma < 0) continue;
    pendingFiles.push({
      name: file.name || t("chat.fileFallback"),
      mediaType: file.type || "",
      size: file.size,
      dataBase64: dataUrl.slice(comma + 1),
      url: URL.createObjectURL(file),
    });
  }
  renderPendingFiles();
}

// 读取是异步的，发送必须排在所有已选附件之后，否则一次多选时先点发送只会
// 带走已经读完的那几个，剩下的落进下一条消息。
function queueImageFiles(files) {
  imageReadPromise = imageReadPromise.then(() => addImageFiles(files)).catch((err) => {
    console.error(err);
  });
  return imageReadPromise;
}

function queueFileFiles(files) {
  fileReadPromise = fileReadPromise.then(() => addRegularFiles(files)).catch((err) => {
    console.error(err);
  });
  return fileReadPromise;
}

// 收进来的附件按类型分流：图片走图片校验（只收 PNG/JPEG/GIF），其余都当普通文件。
function queueIncomingFiles(files) {
  const list = [...files];
  if (!list.length) return;
  const images = list.filter((f) => (f.type || "").startsWith("image/"));
  const docs = list.filter((f) => !(f.type || "").startsWith("image/"));
  if (images.length) queueImageFiles(images);
  if (docs.length) queueFileFiles(docs);
}

attachBtn.addEventListener("click", () => imageInput.click());
imageInput.addEventListener("change", () => {
  queueIncomingFiles(imageInput.files);
  imageInput.value = "";
});

// 粘贴截图：剪贴板里带文件（图片）时才拦截，普通文本粘贴不受影响。
inputEl.addEventListener("paste", (e) => {
  const dt = e.clipboardData;
  if (!dt || !dt.files || dt.files.length === 0) return;
  e.preventDefault();
  queueIncomingFiles(dt.files);
});

// 拖拽文件到聊天区：整块聊天区接收，输入卡片高亮提示。
const chatDropArea = $(".chat");
const composerDropBox = $(".composer-box");
let dragDepth = 0;
function hasDraggedFiles(e) {
  return !!(e.dataTransfer && [...e.dataTransfer.types].includes("Files"));
}
chatDropArea.addEventListener("dragenter", (e) => {
  if (!hasDraggedFiles(e)) return;
  e.preventDefault();
  dragDepth += 1;
  composerDropBox.classList.add("drag-over");
});
chatDropArea.addEventListener("dragover", (e) => {
  if (!hasDraggedFiles(e)) return;
  e.preventDefault();
  e.dataTransfer.dropEffect = "copy";
});
chatDropArea.addEventListener("dragleave", (e) => {
  if (!hasDraggedFiles(e)) return;
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) composerDropBox.classList.remove("drag-over");
});
chatDropArea.addEventListener("drop", (e) => {
  if (!hasDraggedFiles(e)) return;
  e.preventDefault();
  dragDepth = 0;
  composerDropBox.classList.remove("drag-over");
  queueIncomingFiles(e.dataTransfer.files);
});

// 普通发送与重试共用发送状态：整段流程（含失败后的历史同步与草稿/错误挂载）
// 都占住 sending，期间界面不能切换会话，草稿也不会挂到别的会话里。
async function runSend(targetSession, retry = null, waitPending = false) {
  if (sending) return;
  sending = true;
  // 发送目标已固定为当前屏幕上已提交的会话：作废在途会话切换，
  // 避免本轮进行中迟到的切换把界面换成另一个会话。
  invalidatePendingSelect();
  activeSendSession = targetSession || (retry && retry.sessionId) || "";
  try {
    if (waitPending) {
      await imageReadPromise;
      await fileReadPromise;
    }
    await sendMessageNow(targetSession, retry);
  } finally {
    activeSendSession = "";
    sending = false;
  }
}

async function sendMessage() {
  if (sending) return;
  // 固定本次发送的目标会话：等待图片读取期间用户仍可能切换会话，
  // 后续请求必须落回点击发送时的那个会话。
  await runSend(currentSession, null, true);
}

async function sendMessageNow(targetSession, retry = null) {
  const retrying = !!retry;
  const retryOf = retrying ? (retry.retryOf || "") : "";
  const text = retrying ? retry.text : inputEl.value.trim();
  const images = retrying ? (retry.images || []) : pendingImages.slice();
  const files = retrying ? (retry.files || []) : pendingFiles.slice();
  if ((!text && images.length === 0 && files.length === 0) || busy) return;
  if (!retrying && text.startsWith("/") && images.length === 0 && files.length === 0) {
    await handleCommand(text);
    return;
  }
  let target = targetSession || (retrying && retry.sessionId) || "";
  if (!target) {
    target = await newSession();
    // 新会话创建失败或已被更新的操作作废：保留输入与草稿，安全中止发送，
    // 不能拿未提交的会话 id 继续请求。
    if (!target) return;
  }
  activeSendSession = target;
  // 等待附件读取期间会话已被删除：不再请求，也不把草稿写回。
  if (deletedSessions.has(target)) return;
  // 这个会话重新发送了：上一次失败留下的临时提示与失败草稿作废，入口一并撤掉。
  clearSessionNotice(target);
  releaseFailedDraft(target);

  chatAbort = new AbortController();
  promptTurnId++;
  setSending(true);
  // 本轮用户气泡在消息区里的 DOM 节点。retry_of 为空表示原消息尚未落盘，强制重绘后
  // 历史里没有它；重试时若原气泡已不在消息区要补挂回来（含附件），仍在则复用，
  // 避免重复插气泡。提示词块锚定由重绘前的 DOM 签名负责，不依赖发送时猜序号。
  let userBubble = null;
  const showUserBubble = () => {
    const bubble = addBubble("user", text, images.map((img) => img.dataUrl),
      files.map((f) => ({ name: f.name, size: f.size, url: f.url })));
    userBubble = bubble && bubble.parentElement ? bubble.parentElement : null;
    return userBubble;
  };
  if (!retrying) {
    // 已经翻篇的报错不再允许重试：旧错误块留着文字，撤掉按钮，避免把旧输入
    // 又插进已经继续进行的对话里。
    for (const old of messagesEl.querySelectorAll(".msg-retry")) old.remove();
    inputEl.value = "";
    autoGrow();
    showUserBubble();
    scrollBottom();
    pendingImages = [];
    pendingFiles = [];
    renderPendingImages();
    renderPendingFiles();
  } else if (!retryOf) {
    // 未落盘重发：服务端历史里没有原用户消息。原气泡（可能已被收尾强制重绘
    // 清掉）不在消息区时按原文本与图片/附件重新挂出；还在就复用并保留 Blob URL。
    const kept = retry.userBubble;
    if (kept && kept.parentNode === messagesEl) {
      userBubble = kept;
    } else {
      showUserBubble();
      scrollBottom();
    }
  }
  // 已落盘重试（retry_of 非空）：历史里已有原用户气泡，本轮不新建。

  // 记下本轮开始前消息区里已有的节点：失败后重试时只撤掉这一轮留下的残缺
  // 输出（半截回复、思考块、工具块等），不影响之后新发的消息。
  const nodesBeforeTurn = new Set(messagesEl.children);
  let failedTurnNodes = [];
  const markFailedTurn = () => {
    failedTurnNodes = [...messagesEl.children].filter((n) => !nodesBeforeTurn.has(n));
  };

  let aborted = false; // 用户点了停止，结束后按落盘内容重载历史
  // 结果不确定或不可重试的失败：收尾时强制按服务端历史重画，再保留这条错误提示。
  let settleError = null;
  // 可重试失败的界面提示与「无正文」提示也等收尾同步完成后再挂出，
  // 否则强制重绘历史会把刚建好的错误块、重试按钮与提示一起清掉。
  let retryError = null;
  let noTextNote = "";
  // 流内自动压缩失败同样等收尾同步完成后再挂出，避免被强制重绘清掉。
  // 它不置 sawError，因此可能与无正文提示同时存在，靠会话级多条提示一起保留。
  let compactError = "";
  let sawTerminal = false; // 本轮是否收到过 done 或 error 终止帧

  let assistantBubble = null; // 惰性创建，收到第一个 delta 才建
  let assistantRaw = "";      // 当前气泡的原始 Markdown 文本
  // 媒体事件属于下一条 assistant 消息（核心把它挂在下一条落盘的 assistant 上，
  // 与后续正文同属一个气泡）：收到时立即挂出临时助手气泡（确认等待期间也能看到
  // 图片），后续正文增量复用同一条气泡，done 时定稿。临时气泡带 data-stream-temp
  // 标记，定稿前不参与历史一致性比对。
  let pendingMediaBubble = null;
  let sawText = false;        // 本轮是否出现过任何正文增量
  let sawMedia = false;       // 本轮是否发过图片（只发图时不该提示「没有回复」）
  let sawError = false;       // 本轮是否报过错（报过就不再提示空回复）
  let thinkingBlock = null;   // 当前轮的思考块
  let compactBlock = null;    // 自动压缩的动态展示块
  let autoCompacted = false;  // 本轮发生过自动压缩，结束后需重载历史
  const toolBlocks = {};
  const confirmBlocks = {};
  const finishBubble = () => {
    if (assistantBubble) assistantBubble.classList.remove("streaming");
    assistantBubble = null;
    assistantRaw = "";
  };
  // finalizeMediaBubble 把临时媒体气泡转成正式助手气泡：移除纯 UI 标记，使其
  // 参与可见历史签名；返回该气泡以便后续正文增量复用。
  const finalizeMediaBubble = () => {
    const bubble = pendingMediaBubble;
    if (!bubble) return null;
    pendingMediaBubble = null;
    const wrap = bubble.parentElement;
    if (wrap && wrap.dataset) delete wrap.dataset.streamTemp;
    return bubble;
  };
  // dropPendingMediaBubble 撤销尚未定稿的临时媒体气泡（error/abort 清理），
  // 不留幽灵图片；已经并入正文气泡的图片维持原有失败轮次处理。
  const dropPendingMediaBubble = () => {
    if (!pendingMediaBubble) return;
    const wrap = pendingMediaBubble.parentElement;
    if (wrap && typeof wrap.remove === "function") wrap.remove();
    pendingMediaBubble = null;
  };
  // pendingMediaBefore 返回流式临时媒体气泡的外层节点：语义上应先于该气泡的块
  // （思考、工具、提示词、确认卡片、压缩进度）直接插在它之前，而不是移动媒体
  // 气泡本身，图片节点因此不会脱离/重挂，焦点与键盘可达性保持不变。
  const pendingMediaBefore = () => {
    if (!pendingMediaBubble) return null;
    const wrap = pendingMediaBubble.parentElement;
    return wrap && wrap.parentNode === messagesEl ? wrap : null;
  };
  const finishThinking = () => {
    if (thinkingBlock) thinkingBlock.open = false;
    thinkingBlock = null;
  };
  // 重试：先撤掉这一轮失败的残缺输出，再按服务端指回的原用户消息重试
  // （retry_of 为空表示原消息还没落盘，按原内容重发；调用方按需补回原用户气泡
  // 并复用附件，不重新上传）。把当前用户气泡节点带过去，保证连续重试不重复插气泡。
  const retryFailedTurn = (retryOfValue) => {
    if (sending || busy) return;
    clearSessionNotice(target);
    for (const n of failedTurnNodes) n.remove();
    failedTurnNodes = [];
    runSend(target, {
      sessionId: target,
      retryOf: retryOfValue || "",
      text,
      images,
      files,
      userBubble,
    });
  };
  // 原消息已落盘的重试（retry_of 非空）失败时用户气泡仍在历史里，没必要再放回
  // 输入框；没落盘或首次发送失败则保留草稿恢复入口。
  const canRestoreDraft = !retrying || !retryOf;

  try {
    const res = await fetch("/api/chat", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      // 提示词采集由界面开关驱动：关着时服务端不组装也不下发，
      // 代价是它只对开启之后的轮次生效，回溯不了之前的
      body: JSON.stringify(retryOf
        ? {
          session_id: target,
          retry_of: retryOf,
          debug_prompt: !!filters.prompt,
        }
        : {
          session_id: target,
          message: text,
          images: images.map((img) => ({ media_type: img.mediaType, data: img.dataBase64 })),
          files: files.map((f) => ({ name: f.name, media_type: f.mediaType || "", data: f.dataBase64 })),
          debug_prompt: !!filters.prompt,
        }),
      signal: chatAbort.signal,
    });
    if (!res.ok) {
      // 反向代理可能在请求已经被后端处理后返回 502/504，不能把所有非 2xx 都
      // 当成「没执行」：只有在服务端明确给出可重试标记时才放重试按钮。结果
      // 不确定的失败交给收尾的强制历史同步，之后按轮询回收服务端结果。
      const err = await res.json().catch(() => ({}));
      settleError = t("chat.requestFailed", { msg: err.error || `HTTP ${res.status}` });
      return;
    }

    for await (const ev of sseEvents(res.body)) {
      if (ev.type === "prompt") {
        finishBubble();   // 属于下一次调用，先给上一段文本定稿
        finishThinking();
        addPromptBlock(ev.prompt, pendingMediaBefore());
      } else if (ev.type === "thinking") {
        if (!thinkingBlock) thinkingBlock = addThinkingBlock("", true, pendingMediaBefore());
        thinkingBlock.querySelector(".thinking-content").textContent += ev.content || "";
        followBottom();
      } else if (ev.type === "delta") {
        sawText = true;
        if (thinkingBlock) thinkingBlock.open = false; // 正文开始，折叠思考
        if (!assistantBubble) {
          // 已有临时媒体气泡时直接复用为正文气泡（先图后话，图片节点不动）；
          // 没有就新建普通助手气泡。
          assistantBubble = finalizeMediaBubble() || addBubble("assistant", "", []);
          assistantBubble.classList.add("streaming");
        }
        assistantRaw += ev.content || "";
        assistantBubble._rawText = assistantRaw;
        const acts = assistantBubble.parentElement && assistantBubble.parentElement.querySelector(".msg-actions");
        if (acts) acts.classList.remove("hidden");
        // 只刷新正文容器：图片容器里的节点保持不变，不随每次增量重建。
        renderMarkdown(ensureBubbleBody(assistantBubble), assistantRaw);
        followBottom();
      } else if (ev.type === "tool_start") {
        finishBubble();   // 工具前的文本气泡定稿
        finishThinking(); // 本轮思考结束，下一轮会新建
        // 工具块属于下一条 assistant 之前的步骤：已有临时媒体气泡时直接插在它
        // 前面，保持「助手A → 工具块 → 助手B/媒体」的最终顺序，不搬动图片节点。
        toolBlocks[ev.tool_call_id] = {
          el: addToolBlock(ev.tool_name, ev.tool_args, null, pendingMediaBefore()),
          args: ev.tool_args,
        };
      } else if (ev.type === "tool_result") {
        const tb = toolBlocks[ev.tool_call_id];
        if (tb) setToolDetail(tb.el.querySelector(".tool-detail"), tb.args, ev.tool_result);
      } else if (ev.type === "media") {
        // 她在这一轮里发出了一张图片：先把正在流的正文/思考定稿，再立即挂出临时
        // 图片气泡（确认等待期间用户能看到图）。后续正文增量复用同一条气泡，
        // done 收尾时定稿为正式图片气泡。
        finishBubble();
        finishThinking();
        const images = (ev.media || []).filter((img) => img && img.name).map((img) => imageSrc(img.name));
        const audios = (ev.audio || []).filter((a) => a && (a.stored || a.name)).map((a) => fileAudioSrc(a.stored || a.name));
        if (images.length || audios.length) {
          sawMedia = true;
          if (!pendingMediaBubble) {
            pendingMediaBubble = addBubble("assistant", "", images, [], audios);
            const wrap = pendingMediaBubble.parentElement;
            if (wrap && wrap.dataset) wrap.dataset.streamTemp = "1";
          } else {
            const box = ensureBubbleMedia(pendingMediaBubble);
            addImages(box, images);
            addAudios(box, audios);
          }
          followBottom();
        }
      } else if (ev.type === "confirm_request") {
        finishBubble();   // 等待期间正文气泡先定稿
        finishThinking();
        const cb = addConfirmBlock(ev, pendingMediaBefore());
        confirmBlocks[ev.id] = cb;
        // 等待回答期间优先保证确认卡片完整可见，并暂缓跟随底部
        lockConfirmScroll(cb.el);
      } else if (ev.type === "confirm_done") {
        const cb = confirmBlocks[ev.id];
        if (cb) {
          cb.settle(ev.approved, t(
            ev.approved ? "block.confirmAllowed"
              : ev.expired ? "block.confirmExpired" : "block.confirmDenied"));
          releaseConfirmScrollLock(cb.el);
        }
      } else if (ev.type === "compact_start") {
        finishBubble();
        finishThinking();
        compactBlock = document.createElement("details");
        compactBlock.className = "thinking-block";
        compactBlock.dataset.kind = "compacting"; // 纯 UI 进度块，不参与历史一致性比对
        compactBlock.open = true;
        const cs = document.createElement("summary");
        cs.textContent = t("chat.compacting");
        compactBlock.appendChild(cs);
        const cc = document.createElement("div");
        cc.className = "thinking-content";
        compactBlock.appendChild(cc);
        const before = pendingMediaBefore();
        if (before) messagesEl.insertBefore(compactBlock, before);
        else messagesEl.appendChild(compactBlock);
        followBottom();
      } else if (ev.type === "compact_delta") {
        if (compactBlock) {
          compactBlock.querySelector(".thinking-content").textContent += ev.content || "";
          followBottom();
        }
      } else if (ev.type === "compact_done") {
        if (ev.error) {
          compactError = t("chat.compactFailed", { msg: ev.error });
        } else {
          autoCompacted = true; // 流结束后重载历史并提示
          if (compactBlock) compactBlock.open = false;
        }
        compactBlock = null;
      } else if (ev.type === "error") {
        sawTerminal = true;
        sawError = true;
        // 未定稿的临时图片气泡不能留成幽灵图片；错误提示/重试按原逻辑处理。
        dropPendingMediaBubble();
        if (ev.retryable) {
          markFailedTurn();
          retryError = {
            text: t("chat.error", { msg: ev.error || t("common.unknownError") }),
            retryOf: ev.retry_of || "",
          };
        } else {
          // 不可重试的失败（如过期重试被拒）也要按服务端历史对齐：其他客户端
          // 可能已经完成这一轮，不能只刷新指纹把新消息藏起来。
          settleError = t("chat.error", { msg: ev.error || t("common.unknownError") });
        }
      } else if (ev.type === "done") {
        sawTerminal = true;
        // 媒体之后没有正文时把临时图片气泡定稿为正式助手气泡，与历史重绘对齐。
        finalizeMediaBubble();
        finishBubble();
        finishThinking();
        // 一次没有任何正文的成功轮次：不提示的话界面完全静默，像什么都没发生。
        // 等收尾同步完成后再挂出，避免被强制重绘清掉。
        if (!sawText && !sawMedia && !sawError) noTextNote = t("chat.noText");
      }
    }
    if (!settleError && !sawTerminal) {
      // 流正常结束却没有 done / error 终止帧：多半是代理或网络提前断开，不能当成功。
      settleError = t("chat.requestFailed", { msg: t("chat.streamInterrupted") });
    }
  } catch (e) {
    if (e.name === "AbortError") {
      aborted = true; // 中断 SSE 即取消服务端本轮 ctx，生成随之终止
    } else if (!settleError && !sawTerminal) {
      // 网络或流中途断开时不知道服务端是否仍在执行或已经完成：不提供一键重试，
      // 结束时按服务端历史强制对齐，回收已经落盘的结果并避免重复副作用。
      settleError = t("chat.requestFailed", { msg: errText(e) });
    }
  } finally {
    finishBubble();
    finishThinking();
    dropPendingMediaBubble(); // 任何未定稿的临时媒体气泡都在收尾清理，不留幽灵图片
    releaseAllConfirmScrollLocks(); // 完成/失败/中止等任何收尾都清理确认滚动锁并恢复跟随
    setSending(false);
    chatAbort = null;
    if (deletedSessions.has(target)) {
      // 目标会话已被删除：本轮附件不会再进入失败草稿，直接释放它们的 Blob URL；
      // 不重载历史、不追加提示（包括已取消请求的「已停止」），更不把失败草稿
      // 或错误块写回已删会话。
      if (!currentSession || currentSession === target) syncDirty = false;
      for (const f of files) releaseFileURL(f.url);
    } else if (aborted) {
      await selectSession(currentSession, true); // 半截生成不落盘，按磁盘内容重载对齐
      await resyncIfDirty(); // 整页重载未提交时按脏标记补一次强制同步
      // 同轮若先出现过自动压缩失败，重载历史不能把它带走。
      if (compactError && currentSession === target) {
        setSessionNotice(target, { kind: "error", text: compactError });
      }
      addSysBlock(t("chat.stopped"));
    } else if (autoCompacted) {
      await selectSession(currentSession, true); // 重载压缩后的历史
      await resyncIfDirty(); // 整页重载未提交时按脏标记补一次强制同步
      // 同轮若先出现过自动压缩失败，重载历史不能把它带走。
      if (compactError && currentSession === target) {
        setSessionNotice(target, { kind: "error", text: compactError });
      }
      addSysBlock(t("chat.autoCompacted"));
    } else if (settleError) {
      syncDirty = false; // 本分支已强制重画完整历史
      await syncCurrentSession(true); // 强制重画，清掉半截输出并回收其他端落盘的内容
      if (deletedSessions.has(target)) {
        // 等待同步期间会话被删除：草稿不再保存，直接释放本轮附件的 Blob URL。
        for (const f of files) releaseFileURL(f.url);
      } else {
        if (canRestoreDraft) {
          // 草稿按目标会话保存，并只在仍停留在这个会话时挂出恢复入口；之后
          // 历史重绘会自动重新挂载，不会被轮询重画清掉。
          saveFailedDraft(target, { text, images, files, error: settleError });
        } else if (currentSession === target) {
          setSessionNotice(target, { kind: "error", text: settleError });
        }
        // 强制重绘同样会清掉流内提示：同轮的自动压缩失败独立于本轮失败，移到失败
        // 草稿 / settleError 提示之后挂回，保证当场 DOM 顺序与 renderHistory 末尾
        // 「草稿 → 会话提示」一致，下次重绘不会翻转。
        if (compactError && currentSession === target) {
          setSessionNotice(target, { kind: "error", text: compactError });
        }
      }
    } else {
      // 落盘确认：本轮用户气泡现在在服务端历史里有对应条目，补上历史来源标记。
      // 否则连续两轮发送相同文本时，第一轮乐观气泡（只走 refreshFp 未重绘）不会
      // 计入下一轮强制重绘的 beforeSame，提示词块会因条数不匹配退化到末尾。
      // 可重试失败且 retry_of 为空说明用户消息未落盘，绝不能打标；retry_of 非空
      // 说明服务端已收下用户消息，可以标记。
      const userPersisted = !retryError || !!retryError.retryOf;
      if (userPersisted && userBubble && userBubble.parentNode === messagesEl
          && userBubble.dataset) {
        userBubble.dataset.fromHistory = "1";
      }
      // 本轮内容已在流式过程中上屏：没有丢弃过轮询才只校准指纹；
      // 发送期间被跳过/丢弃的轮询必须按完整历史重画，否则后台消息会永久漏显。
      await syncAfterTurn();
      if (!deletedSessions.has(target) && currentSession === target) {
        // 收尾同步完成后统一挂出，按发生顺序：自动压缩失败、可重试错误、无正文提示。
        // 它们可以同时存在（例如压缩失败不置 sawError，同轮无正文 done 也会提示），
        // sessionNotices 按会话存多条，避免互相覆盖。
        if (compactError) setSessionNotice(target, { kind: "error", text: compactError });
        if (retryError) {
          setSessionNotice(target, {
            kind: "error",
            text: retryError.text,
            retry: () => retryFailedTurn(retryError.retryOf),
          });
        }
        if (noTextNote) setSessionNotice(target, { kind: "sys", text: noTextNote });
      }
    }
    loadSessions(); // 刷新标题
    inputEl.focus();
  }
}

// ---------- 命令菜单（输入 / 时弹出，随输入筛选） ----------

const COMMANDS = [
  { cmd: "/status", descKey: "cmd.statusDesc" },
  { cmd: "/compact", descKey: "cmd.compactDesc" },
];
const cmdMenu = $("#cmd-menu");
let cmdMatches = [];
let cmdIndex = -1;

function updateCmdMenu() {
  const text = inputEl.value;
  // 仅当整个输入是一个正在敲的命令词（以 / 开头、无空白）时才弹出
  if (!text.startsWith("/") || /\s/.test(text)) {
    hideCmdMenu();
    return;
  }
  cmdMatches = COMMANDS.filter((c) => c.cmd.startsWith(text.toLowerCase()));
  if (cmdMatches.length === 0) {
    hideCmdMenu();
    return;
  }
  cmdIndex = 0;
  cmdMenu.innerHTML = "";
  cmdMatches.forEach((c, i) => {
    const item = document.createElement("div");
    item.className = "cmd-item" + (i === cmdIndex ? " active" : "");
    const name = document.createElement("span");
    name.className = "cmd-name";
    name.textContent = c.cmd;
    const desc = document.createElement("span");
    desc.className = "cmd-desc";
    desc.textContent = t(c.descKey);
    item.append(name, desc);
    // mousedown + preventDefault：避免输入框先失焦
    item.addEventListener("mousedown", (e) => {
      e.preventDefault();
      pickCommand(i);
    });
    cmdMenu.appendChild(item);
  });
  cmdMenu.classList.remove("hidden");
}

function hideCmdMenu() {
  cmdMenu.classList.add("hidden");
  cmdMatches = [];
  cmdIndex = -1;
}

function pickCommand(i) {
  inputEl.value = cmdMatches[i].cmd;
  hideCmdMenu();
  autoGrow();
  inputEl.focus();
}

function moveCmdSel(delta) {
  cmdIndex = (cmdIndex + delta + cmdMatches.length) % cmdMatches.length;
  [...cmdMenu.children].forEach((el, i) => el.classList.toggle("active", i === cmdIndex));
}

// ---------- 斜杠命令（本地处理，不进入对话历史） ----------

async function handleCommand(text) {
  inputEl.value = "";
  autoGrow();
  addBubble("user", text);
  scrollBottom(); // 命令的回执接在输入后面，和普通发送一样把人带回最新内容
  const cmd = text.split(/\s+/)[0].toLowerCase();
  if (cmd === "/status") {
    await runStatus();
  } else if (cmd === "/compact") {
    await runCompact();
  } else {
    addSysBlock(t("cmd.unknown", { cmd }));
  }
  inputEl.focus();
}

// money 把金额排成两位小数，与 Go 侧 statustext.Money 一致：单价是每百万 token
// 的价，账单上的数到分就够了。
function money(v) {
  return Number.isFinite(v) ? v.toFixed(2) : "0.00";
}

async function runStatus() {
  try {
    const q = currentSession ? "?session_id=" + encodeURIComponent(currentSession) : "";
    const st = await fetch(withLang("/api/status" + q)).then((r) => r.json());
    // 措辞与 internal/statustext 的 Render 一致，两边改动要一起动
    const pct = (used) => ((used / st.context_length) * 100).toFixed(1);
    const lines = [
      st.version ? "📊 Wen Agent " + st.version : t("status.head"),
      t("status.model", { provider: st.provider, model: st.model, thinking: st.thinking }),
    ];
    if (st.helper_model) lines.push(t("status.helper", { model: st.helper_model }));
    if (st.background_model) lines.push(t("status.background", { model: st.background_model }));
    if (st.session) {
      // 实测值不加标注，估算值那一条多一个「约」——区别只在这一个字上
      const measured = st.session.measured_tokens != null;
      const used = measured ? st.session.measured_tokens : st.session.est_tokens;
      lines.push(t(measured ? "status.session" : "status.sessionApprox", {
        count: st.session.message_count,
        used: I18N.num(used),
        total: I18N.num(st.context_length),
        pct: pct(used),
      }));
      // 提示词缓存：字段只在本轮真的命中或写入过时才下发
      if (st.session.cached_tokens != null) {
        let cache = st.session.cache_write_tokens
          ? t("status.cacheWrite", {
            hit: I18N.num(st.session.cached_tokens),
            write: I18N.num(st.session.cache_write_tokens),
          })
          : t("status.cache", { hit: I18N.num(st.session.cached_tokens) });
        if (st.session.prompt_tokens) {
          // measured_tokens 含输出，不能拿来当分母
          cache += t("status.cacheShare", {
            pct: ((st.session.cached_tokens / st.session.prompt_tokens) * 100).toFixed(1),
          });
        }
        lines.push(cache);
      }
      // 会话 ID 便于用 read_session / read_archive 定位这次对话
      lines.push(t("status.sessionId", { id: st.session.id || currentSession }));
    } else {
      lines.push(t("status.noSession", { total: I18N.num(st.context_length) }));
    }
    // 本月用量预算：与会话无关，字段只在本月设了限、数据不可靠或账本写不进去时下发。
    // 措辞与 internal/statustext 的 BudgetLine 一致，两边改动要一起动。
    if (st.budget && (st.budget.enabled || st.budget.degraded || st.budget.write_failed)) {
      lines.push(budgetText(st.budget));
    }
    // 插件贡献的状态行（如心跳节奏），没有插件可报时字段不存在
    if (Array.isArray(st.plugin_lines)) lines.push(...st.plugin_lines);
    addSysBlock(lines.join("\n"));
  } catch (e) {
    addError(t("status.failed", { msg: errText(e) }));
  }
}

// budgetText 拼一行本月预算状态。/status 与设置页「用量」共用它：两处各写一份的话，
// 一次改措辞就会让同一个数字在两页上说两套话。
function budgetText(b) {
  if (b.degraded) return t("status.budgetDegraded");
  // token 段与金额段各算各的：只设了钱的上限是正常配置，不该显示「0 / 0 tokens」。
  // 任一段的限额/已用不是有限数字时整段省略——拿 NaN 或除零去算比例，出来的
  // 「NaN%」会被当成真实用量。与 Go 侧同一条规矩。
  const parts = [];
  if (Number.isFinite(b.limit_tokens) && b.limit_tokens > 0 && Number.isFinite(b.spent_tokens)) {
    parts.push(t("status.budgetTokens", {
      spent: I18N.num(b.spent_tokens),
      limit: I18N.num(b.limit_tokens),
      pct: ((b.spent_tokens / b.limit_tokens) * 100).toFixed(1),
    }));
  }
  if (b.cost_ready && ((b.limit_cost > 0) || (b.spent_cost > 0))) {
    let amount = money(b.spent_cost || 0);
    if (b.limit_cost > 0) amount += " / " + money(b.limit_cost);
    if (b.currency) amount = b.currency + " " + amount;
    // 未定价与缓存价回退都会让这个数字偏离账单，二选一说一句就够；花了 0 元
    // 时这两句没有意义，那时由下面那两句解释为什么是 0。
    if (b.spent_cost > 0 && b.unpriced_tokens > 0) {
      amount += t("status.budgetUnpriced", { n: I18N.num(b.unpriced_tokens) });
    } else if (b.spent_cost > 0 && b.cost_inexact) amount += t("status.budgetInexact");
    parts.push(amount);
  }
  if (!b.enabled) {
    // 没设上限时前面的数字段没有意义，但「合计本身可能偏少」与上限定没定无关：
    // 账本写不进去、有分片读不出来，这两句仍要说，否则默认配置下永远看不到它们。
    let none = t("status.budgetNone");
    if (b.skipped_files > 0) none += t("status.budgetSkipped", { n: I18N.num(b.skipped_files) });
    // 记账失败同样只让统计偏少，不改变拦截：说出来即可。
    if (b.write_failed) none += t("status.budgetWriteFailed");
    return none;
  }
  let budget = t("status.budgetHead") + parts.join(" · ");
  // 设了金额上限却没有价格表：那一段永远不会生效，必须说出来。
  if (b.limit_cost > 0 && !b.cost_ready) budget += t("status.budgetNoPrice");
  // 价格表在、本月用到的模型却没定价：同样等于没有金额上限。
  else if (b.limit_cost > 0 && b.cost_unpriced) budget += t("status.budgetCostUnpriced");
  // 别的币种不计入本币上限；坏分片让合计偏少。两者都会让上面的数字偏离真相。
  if (b.limit_cost > 0 && b.foreign_cost) {
    budget += t("status.budgetForeign", { currency: b.currency });
  }
  if (b.skipped_files > 0) budget += t("status.budgetSkipped", { n: I18N.num(b.skipped_files) });
  // 记账失败同样只让统计偏少，不改变拦截：说出来即可。
  if (b.write_failed) budget += t("status.budgetWriteFailed");
  // 超限的拦截范围取决于 over：block_all 连前台一起停，只说「后台」是低报。
  if (b.exceeded) {
    budget = "⛔ " + budget +
      t(b.over === "block_all" ? "status.budgetExceededAll" : "status.budgetExceeded");
  } else if (b.warn) budget = "⚠️ " + budget + t("status.budgetWarn");
  else budget = "💰 " + budget;
  return budget;
}

async function runCompact() {
  if (!currentSession) {
    addSysBlock(t("compact.noSession"));
    return;
  }
  const compactSid = currentSession;
  flowEpoch++; // 作废在途轮询，压缩过程不能被旧历史覆盖
  busy = true;
  sendBtn.disabled = true;
  // 压缩过程的动态展示块：摘要内容实时流入；纯 UI 进度块，不参与历史一致性比对
  const block = document.createElement("details");
  block.className = "thinking-block";
  block.dataset.kind = "compacting";
  block.open = true;
  const summary = document.createElement("summary");
  summary.textContent = t("compact.running");
  block.appendChild(summary);
  const contentEl = document.createElement("div");
  contentEl.className = "thinking-content";
  block.appendChild(contentEl);
  messagesEl.appendChild(block);
  followBottom();

  let completed = false;
  let failMsg = "";
  try {
    const res = await fetch(`/api/sessions/${currentSession}/compact`, { method: "POST" });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || `HTTP ${res.status}`);
    }
    let failed = false;
    for await (const ev of sseEvents(res.body)) {
      if (ev.type === "delta") {
        contentEl.textContent += ev.content || "";
        followBottom();
      } else if (ev.type === "error") {
        failed = true;
        failMsg = t("compact.failed", { msg: ev.error || t("common.unknownError") });
      }
    }
    completed = !failed;
  } catch (e) {
    failMsg = t("compact.failed", { msg: errText(e) });
  } finally {
    busy = false; // selectSession/收尾同步都要求独占流程已结束
    try {
      if (completed) {
        // 用户主动压缩成功会重写历史：旧轮次的可重试入口（retry_of）与空回复/压缩
        // 失败提示指向的内容已被压缩掉，视为翻篇，重载前整体清掉，避免重挂失效按钮。
        // 失败分支则相反：历史未变，旧提示仍然有效，因此不清空，由 sessionNotices
        // 追加压缩错误，与旧提示并存互不覆盖。
        clearSessionNotice(compactSid);
        await selectSession(currentSession, true); // 重新加载压缩后的历史
        await resyncIfDirty(); // 整页重载未提交时按脏标记补一次强制同步
        addSysBlock(t("compact.done"));
      } else {
        await resyncIfDirty(); // 压缩失败也补上期间被跳过的后台同步，别让错误块盖掉
        if (failMsg) setSessionNotice(compactSid, { kind: "error", text: failMsg });
      }
    } finally {
      sendBtn.disabled = false;
    }
  }
}

// ---------- 设置页（全屏覆盖，左侧栏目导航 + 右侧内容） ----------

const settingsView = $("#settings-view");
const settingsPluginsEl = $("#settings-plugins");
const appRoot = $(".app");
// settingsReturnFocus 记下实际打开设置页的元素（齿轮、她的一天、此刻…），关闭时还给它。
let settingsReturnFocus = null;

// setAppInert 在设置页盖住聊天界面时把底层 .app 移出 Tab 顺序与辅助技术；
// 关闭时恢复。不支持 inert 的浏览器由上面的 focusin/Tab 边界兜底。
function setAppInert(on) {
  if (!appRoot) return;
  if (on) {
    appRoot.setAttribute("inert", "");
    appRoot.setAttribute("aria-hidden", "true");
    appRoot.inert = true;
  } else {
    appRoot.removeAttribute("inert");
    appRoot.removeAttribute("aria-hidden");
    appRoot.inert = false;
  }
}

async function openSettings() {
  const wasHidden = settingsView.classList.contains("hidden");
  if (wasHidden) {
    const active = document.activeElement;
    settingsReturnFocus = active && active !== document.body && !settingsView.contains(active) ? active : null;
  }
  settingsView.classList.remove("hidden");
  if (wasHidden) {
    const backBtn = $("#btn-settings-back");
    if (canFocusTarget(backBtn)) backBtn.focus({ preventScroll: true });
    else {
      settingsView.setAttribute("tabindex", "-1");
      settingsView.focus({ preventScroll: true });
    }
  }
  setAppInert(true);
  loadModels();
  loadEmbedding();
  loadSpeech();
  // 关闭设置不会重置当前栏目：再次打开时若还停在角色状态，要重新取快照，
  // 否则刚聊完的记忆与现场会一直是上次打开时的那一份。先于插件列表启动：
  // 切换人格后重开设置时，旧人格的时间线与状态不该留在屏幕上等插件清单请求完成。
  const nav = $(".settings-nav-item.active");
  if (nav && nav.dataset.section === "state") loadState();
  if (nav && nav.dataset.section === "day") loadSelectedDay();
  if (nav && nav.dataset.section === "usage") loadUsage();
  await loadSettingsPlugins();
}

async function loadSettingsPlugins() {
  const seq = ++pluginsLoadSeq;
  // 刷新期间展示加载态：旧缓存里的卡片不能继续被搜索/筛选重新画出来并打开配置。
  pluginsLoading = true;
  renderSettingsPluginsView();
  try {
    const res = await fetch(withLang("/api/plugins"));
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error((err && err.error) || "HTTP " + res.status);
    }
    const list = await res.json();
    if (!Array.isArray(list)) throw new Error(t("common.unknownError"));
    if (seq !== pluginsLoadSeq) return;
    renderSettingsPlugins(list, seq);
  } catch (e) {
    if (seq !== pluginsLoadSeq) return;
    // 保留上一次成功拿到的清单：失败只在视图上显示错误，成功重试后再恢复。
    pluginsLoading = false;
    pluginsLoadError = errText(e);
    renderSettingsPluginsView();
  }
}

// ---------- 角色状态 ----------
//
// 只读快照：内容由各插件经 StateReporter 提供，服务端已按请求语言译好静态文字。
// 这里所有 Value / Detail 都用 textContent 写入——记忆与人物是用户与模型写的
// 文本，走 innerHTML 等于把它们当 HTML 执行。

const stateEl = $("#settings-state");
const stateMetaEl = $("#state-meta");
const stateRefreshBtn = $("#btn-state-refresh");
const chatStateEl = $("#chat-state");
const chatStateTextEl = $("#chat-state-text");
let stateLoading = false;
let stateReloadQueued = false;
// stateLoadFailed 标记最近一次读取失败：跳转定位据此直接放弃，不把读取失败误报成「没有这一行」。
let stateLoadFailed = false;
// stateLoadWaiters 等的是「排在队里的那次刷新也读完」——只等旧的那次会拿到还没更新的 DOM。
let stateLoadWaiters = [];
let pinnedStateLoading = false;
// lastStateEditKey 让刚改过的那一块在刷新后保持展开：整页重建会把 <details> 折回去。
let lastStateEditKey = "";

// relativeTime 用浏览器自带的复数与语序规则，不另造一套「N 分钟前」的字典。
function relativeTime(iso) {
  const ts = Date.parse(iso);
  if (!ts) return "";
  const diff = (ts - Date.now()) / 1000;
  const abs = Math.abs(diff);
  const rtf = new Intl.RelativeTimeFormat(I18N.locale, { numeric: "auto" });
  if (abs < 60) return rtf.format(Math.round(diff), "second");
  if (abs < 3600) return rtf.format(Math.round(diff / 60), "minute");
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), "hour");
  return rtf.format(Math.round(diff / 86400), "day");
}

function flushStateLoadWaiters() {
  const waiters = stateLoadWaiters;
  stateLoadWaiters = [];
  for (const resolve of waiters) resolve();
}

async function loadState() {
  if (!stateEl) return;
  if (stateLoading) {
    // 保存后紧接刷新时可能撞上一次正在进行的读取；记下来，等这次读完再补一次，
    // 否则界面会停在这之前那一份快照上。调用方拿到的是等补刷也结束的承诺，
    // 跳转定位靠它等待新 DOM 就绪。
    stateReloadQueued = true;
    return new Promise((resolve) => stateLoadWaiters.push(resolve));
  }
  stateLoading = true;
  stateLoadFailed = false;
  stateEl.textContent = t("common.loading");
  stateMetaEl.textContent = "";
  try {
    const res = await fetch(withLang("/api/state"));
    if (!res.ok) throw new Error(t("common.unknownError"));
    renderState(await res.json());
  } catch (e) {
    stateLoadFailed = true;
    stateEl.textContent = t("settings.state.loadFailed", { msg: errText(e) });
  } finally {
    stateLoading = false;
    if (stateReloadQueued) {
      stateReloadQueued = false;
      await loadState();
    }
    flushStateLoadWaiters();
  }
}

// stateDomainFor 选状态页要展开的那一个可见域：有当前会话的域就只认它，
// 没有会话信息时才退到共享域或最近更新的一块。
function stateDomainFor(plugins) {
  // 有当前人格就只认它；没有当前人格时才退回共享域或最近更新的域。
  if (currentDomain !== "") return currentDomain;

  let hasShared = false;
  const domains = new Set();
  for (const p of plugins) {
    for (const s of p.sections || []) {
      if (s.domain) domains.add(s.domain);
      else hasShared = true;
    }
  }
  if (hasShared) return "";

  let latest = 0;
  let domain = "";
  for (const p of plugins) {
    for (const s of p.sections || []) {
      const ts = Date.parse(s.updated_at || "") || 0;
      if (s.domain && ts >= latest) {
        latest = ts;
        domain = s.domain;
      }
    }
  }
  if (!domain) domain = domains.values().next().value || "";
  return domain;
}

async function loadPinnedState() {
  if (!chatStateEl || pinnedStateLoading) return;
  if (!currentSession) {
    chatStateEl.classList.add("hidden");
    return;
  }
  pinnedStateLoading = true;
  try {
    const res = await fetch(withLang("/api/state?pinned=1"));
    if (!res.ok) throw new Error("state");
    const snap = await res.json();
    const plugins = (snap && snap.plugins) || [];
    // 顶部条只认当前人格：当前域即使为空（共享域）也不去借别的人格的状态。
    // 没有当前会话时上面已经返回了，所以这里 currentDomain 是权威值。
    const domain = currentDomain;
    const items = [];
    for (const p of plugins) {
      for (const s of p.sections || []) {
        if (!s.pinned || !s.summary) continue;
        // Domain 带 omitempty：单人格时后端根本不下发这个字段，undefined 要按空域处理。
        if (!s.global && (s.domain || "") !== domain) continue;
        items.push(s);
      }
    }
    items.sort((a, b) => (a.pinned_order || 999) - (b.pinned_order || 999));
    const text = items.slice(0, 3).map((s) => s.summary).join(" · ");
    chatStateTextEl.textContent = text;
    chatStateEl.classList.toggle("hidden", !text);
    chatStateEl.title = text;
  } catch {
    chatStateEl.classList.add("hidden");
  } finally {
    pinnedStateLoading = false;
  }
}

function renderState(snap) {
  if (!stateEl) return;
  stateEl.textContent = "";
  stateMetaEl.classList.remove("error");
  stateMetaEl.textContent = t("settings.state.readonly");

  const plugins = (snap && snap.plugins) || [];
  if (!plugins.length) {
    const empty = document.createElement("div");
    empty.className = "state-empty";
    // 全都因为超限被丢掉了，与「确实没有状态」不是一回事。
    empty.textContent = snap && snap.truncated
      ? t("settings.state.truncated")
      : t("settings.state.empty");
    stateEl.append(empty);
    return;
  }

  // 当前域只影响折叠，不影响返回什么。
  const domain = stateDomainFor(plugins);

  const primary = [];
  const others = [];
  for (const p of plugins) {
    const sections = (p.sections || []).filter((s) => s && s.title);
    if (!sections.length) continue;
    const keep = [];
    const rest = [];
    for (const s of sections) {
      // 空域在人格启用后是旧共享库留下的状态，不再属于当前人格；
      // 只有标了 global 的心跳等真正全局块可以跨人格显示。
      if (s.global || (domain === "" ? !s.domain : s.domain === domain)) keep.push(s);
      else rest.push(s);
    }
    if (keep.length) primary.push({ ...p, sections: keep });
    if (rest.length) for (const s of rest) others.push({ name: p.name, section: s });
  }

  renderStatePlugins(primary);

  // 其它人格域默认折叠：表人格的窗口里不该一进来就摊开里人格的状态。
  if (others.length) {
    const det = document.createElement("details");
    det.className = "state-others";
    const sum = document.createElement("summary");
    sum.textContent = t("settings.state.others", { n: new Set(others.map((o) => o.section.domain)).size });
    det.append(sum);
    for (const o of others) det.append(renderStateSection(o.section, o.name, true));
    stateEl.append(det);
  }

  if (snap && snap.truncated) {
    const note = document.createElement("div");
    note.className = "state-more";
    note.textContent = t("settings.state.truncated");
    stateEl.append(note);
  }
}

function renderStatePlugins(plugins) {
  // 按稳定标识分组、按译名展示，与设置页的插件卡片同一套规则。
  const groups = new Map();
  for (const p of plugins) {
    const key = p.category_key || "other";
    if (!groups.has(key)) {
      groups.set(key, { title: p.category || key, plugins: [] });
    }
    groups.get(key).plugins.push(p);
  }

  for (const g of groups.values()) {
    const head = document.createElement("div");
    head.className = "state-group-title";
    head.textContent = g.title;
    stateEl.append(head);

    for (const p of g.plugins) {
      const wrap = document.createElement("div");
      wrap.className = "state-plugin";
      for (const s of p.sections) wrap.append(renderStateSection(s, p.name));
      if (p.truncated) {
        const note = document.createElement("div");
        note.className = "state-more";
        note.textContent = t("settings.state.truncated");
        wrap.append(note);
      }
      stateEl.append(wrap);
    }
  }
}

function renderStateSection(s, pluginName, showDomain = false) {
  const det = document.createElement("details");
  det.className = "state-block";
  det.dataset.sectionKey = s.key || "";
  det.dataset.domain = s.domain || "";
  const rows = s.rows || [];
  det.open = (!s.collapsed && rows.length <= 8) || s.key === lastStateEditKey;

  const sum = document.createElement("summary");
  const title = document.createElement("span");
  title.className = "state-block-title";
  title.textContent = s.title || "";
  sum.append(title);

  if (s.summary) {
    const brief = document.createElement("span");
    brief.className = "state-block-summary";
    brief.textContent = s.summary;
    sum.append(brief);
  }

  const meta = document.createElement("span");
  meta.className = "state-block-meta";
  if (showDomain && !s.global) {
    const chip = document.createElement("span");
    chip.className = "state-domain";
    chip.textContent = s.domain
      ? t("settings.state.domain", { name: s.domain })
      : t("settings.state.shared");
    meta.append(chip);
  }
  if (s.updated_at) {
    const when = document.createElement("span");
    when.textContent = relativeTime(s.updated_at);
    meta.append(when);
  }
  if (meta.childNodes.length) sum.append(meta);
  det.append(sum);

  if (!rows.length) {
    if (s.empty) {
      const empty = document.createElement("div");
      empty.className = "state-empty";
      empty.textContent = s.empty;
      det.append(empty);
    }
    const actions = renderStateEdits(s, pluginName, null);
    if (actions) det.append(actions);
    return det;
  }

  const body = document.createElement("div");
  body.className = "state-rows";
  for (const r of rows) body.append(renderStateRow(r, s, pluginName));
  det.append(body);

  if (s.more) {
    const more = document.createElement("div");
    more.className = "state-more";
    more.textContent = t("settings.state.more", { n: s.more });
    det.append(more);
  }
  const actions = renderStateEdits(s, pluginName, null);
  if (actions) det.append(actions);
  return det;
}

// renderStateEdits 渲染一块或一行的修改按钮。没有可做的事时返回 null。
function renderStateEdits(section, pluginName, row) {
  const edits = (row ? row.edits : section.edits) || [];
  if (!edits.length) return null;
  const box = document.createElement("span");
  box.className = row ? "state-row-actions" : "state-block-actions";
  for (const edit of edits) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-ghost state-edit-btn" + (edit.danger ? " danger" : "");
    // 只有带字段的编辑才打开表单；无字段的操作点了就立即执行，跳转不能代按。
    if (edit.fields && edit.fields.length) btn.dataset.hasFields = "1";
    btn.textContent = edit.label || edit.op;
    btn.addEventListener("click", () => startStateEdit({ pluginName, section, row, edit }));
    box.append(btn);
  }
  return box;
}

function renderStateRow(r, section, pluginName) {
  const row = document.createElement("div");
  row.className = "state-row";
  // 供「她的一天」跳转定位：插件名 + 块 key + 行 ID，与服务端快照里的身份一致。
  row.dataset.plugin = pluginName;
  if (r.id) row.dataset.rowId = r.id;
  if (r.tone === "muted" || r.tone === "warn") row.classList.add("tone-" + r.tone);

  if (r.meta) {
    const meta = document.createElement("span");
    meta.className = "state-row-meta";
    meta.textContent = r.meta;
    row.append(meta);
  }
  if (r.label) {
    const label = document.createElement("span");
    label.className = "state-row-label";
    label.textContent = r.label;
    row.append(label);
  }

  const value = document.createElement("span");
  value.className = "state-row-value";
  value.textContent = r.value || "";
  row.append(value);

  if (r.detail) {
    const detail = document.createElement("span");
    detail.className = "state-row-detail";
    detail.textContent = r.detail;
    row.append(detail);
  }
  const actions = renderStateEdits(section, pluginName, r);
  if (actions) row.append(actions);
  return row;
}

// ---------- 状态页的修改 ----------
//
// 编辑入口由插件经 StateEditor 声明：带字段的弹表单，不带字段的直接执行（删除、
// 重置、批准）。域名、行身份与操作原样交回服务端，由插件按自己的数据核对。

const stateEditModal = $("#state-edit-modal");
const stateEditTitle = $("#state-edit-title");
const stateEditForm = $("#state-edit-form");
const stateEditError = $("#state-edit-error");
const stateEditSaveBtn = $("#btn-state-edit-save");
let stateEditPending = null;
// 一次只放行一个修正：连点保存等于把同一次改动发两遍，第二次通常只会报「已经不在了」。
let stateEditSaving = false;
// stateJumpSeq 丢弃过期的「从时间线跳转编辑」：每次跳转取一个序号，用户打开别的编辑、
// 切换栏目或再次跳转都会让它过期，迟到的定向查询不能再盖掉当前表单。
let stateJumpSeq = 0;

function stateEditOpen() {
  if (stateEditPending || stateEditSaving) return true;
  return !!(stateEditModal && !stateEditModal.classList.contains("hidden"));
}

function stateSectionActive() {
  if (!settingsView || settingsView.classList.contains("hidden")) return false;
  const nav = $(".settings-nav-item.active");
  return !!nav && nav.dataset.section === "state";
}

function startStateEdit(payload) {
  // 任何一次打开编辑都会让还在路上的跳转作废，别让旧响应替换用户正在填的表单。
  stateJumpSeq++;
  if (stateEditSaving) return;
  if (!payload.edit.fields || !payload.edit.fields.length) {
    if (payload.edit.confirm && !window.confirm(payload.edit.confirm)) return;
    runDirectStateEdit(payload);
    return;
  }
  stateEditPending = payload;
  stateEditTitle.textContent = [payload.section.title, payload.edit.label].filter(Boolean).join(" · ");
  stateEditForm.textContent = "";
  for (const f of payload.edit.fields) stateEditForm.append(renderStateField(f));
  showStateEditError("");
  stateEditModal.classList.remove("hidden");
  const first = stateEditForm.querySelector("input,textarea,select");
  pushModalFocus(stateEditModal, first || undefined);
}

async function runDirectStateEdit(payload) {
  if (stateEditSaving) return;
  stateEditSaving = true;
  try {
    await submitStateEdit(payload, {}, {});
  } catch (e) {
    showStatePageError(errText(e));
  } finally {
    stateEditSaving = false;
  }
}

function closeStateEdit() {
  if (stateEditModal) stateEditModal.classList.add("hidden");
  stateEditPending = null;
  if (stateEditModal) popModalFocus(stateEditModal);
}

function showStateEditError(msg) {
  if (!stateEditError) return;
  stateEditError.textContent = msg || "";
  stateEditError.classList.toggle("hidden", !msg);
}

// showStatePageError 是一行小字提示，用于没有弹窗的直接操作（删除、重置）。
function showStatePageError(msg) {
  if (!stateMetaEl) return;
  stateMetaEl.textContent = t("settings.state.editFailed", { msg });
  stateMetaEl.classList.add("error");
}

function renderStateField(f) {
  const wrap = document.createElement("label");
  wrap.className = "field";
  const label = document.createElement("span");
  label.className = "field-label";
  label.textContent = f.label || f.key || "";
  wrap.append(label);

  let input;
  switch (f.type) {
    case "select": {
      input = document.createElement("select");
      for (const o of f.options || []) {
        const opt = document.createElement("option");
        opt.value = o.value;
        opt.textContent = o.label;
        input.append(opt);
      }
      input.value = f.value || "";
      break;
    }
    case "textarea":
      input = document.createElement("textarea");
      input.rows = 4;
      input.value = f.value || "";
      break;
    case "number":
      input = document.createElement("input");
      input.type = "number";
      if (f.min !== null && f.min !== undefined) input.min = f.min;
      if (f.max !== null && f.max !== undefined) input.max = f.max;
      input.value = f.value || "";
      break;
    default:
      input = document.createElement("input");
      input.type = "text";
      input.value = f.value || "";
  }
  if (f.max_len) input.maxLength = f.max_len;
  if (f.required) input.required = true;
  input.dataset.fieldKey = f.key;
  // 打开表单时的值：提交时带回去，服务端据此只写用户真正改过的字段。
  input.dataset.originalValue = f.value || "";
  wrap.append(input);
  return wrap;
}

async function submitStateEdit(payload, values, originals) {
  const body = {
    domain: payload.section.domain || "",
    section: payload.section.key || "",
    row: payload.row ? payload.row.id || "" : "",
    op: payload.edit.op || "",
    values: values || {},
    originals: originals || {},
  };
  const res = await fetch(withLang(`/api/plugins/${encodeURIComponent(payload.pluginName)}/state/edit`), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `HTTP ${res.status}`);
  }
  lastStateEditKey = payload.section.key || "";
  closeStateEdit();
  await loadState();
  loadPinnedState();
}

if (stateEditForm) {
  stateEditForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!stateEditPending || stateEditSaving) return;
    const values = {};
    const originals = {};
    for (const el of stateEditForm.querySelectorAll("[data-field-key]")) {
      values[el.dataset.fieldKey] = el.value;
      originals[el.dataset.fieldKey] = el.dataset.originalValue ?? "";
    }
    stateEditSaving = true;
    if (stateEditSaveBtn) stateEditSaveBtn.disabled = true;
    try {
      await submitStateEdit(stateEditPending, values, originals);
    } catch (err) {
      showStateEditError(t("settings.state.editFailed", { msg: errText(err) }));
    } finally {
      stateEditSaving = false;
      if (stateEditSaveBtn) stateEditSaveBtn.disabled = false;
    }
  });
}
if (stateEditModal) {
  $("#btn-state-edit-close")?.addEventListener("click", closeStateEdit);
  $("#btn-state-edit-cancel")?.addEventListener("click", closeStateEdit);
  stateEditModal.addEventListener("click", (e) => {
    if (e.target === stateEditModal) closeStateEdit();
  });
}

if (stateRefreshBtn) stateRefreshBtn.addEventListener("click", loadState);
if (chatStateEl) {
  chatStateEl.addEventListener("click", () => {
    showSettingsSection("state");
    openSettings();
  });
}

// 左侧栏目与右侧 section 按 data-section 对应
function showSettingsSection(name) {
  // 切栏目让还在路上的跳转作废：离开状态页后迟到的定向查询不该弹出编辑表单。
  stateJumpSeq++;
  for (const b of document.querySelectorAll(".settings-nav-item")) {
    b.classList.toggle("active", b.dataset.section === name);
  }
  for (const s of document.querySelectorAll(".settings-section")) {
    s.classList.toggle("hidden", s.id !== "section-" + name);
  }
}

$("#settings-nav").addEventListener("click", (e) => {
  const btn = e.target.closest(".settings-nav-item");
  if (!btn) return;
  showSettingsSection(btn.dataset.section);
  if (btn.dataset.section === "access") loadAccessState();
  if (btn.dataset.section === "state") loadState();
  if (btn.dataset.section === "day") loadSelectedDay();
  if (btn.dataset.section === "usage") loadUsage();
});

// ---------- 她的一天 ----------
//
// 按日汇总：内容由各插件经 DayTimelineReporter 提供，服务端已按请求语言译好静态
// 文字并按时间排好。与角色状态页一样只读；带 ref 的条目可跳回状态页修改。

const dayEl = $("#settings-day");
const dayMetaEl = $("#day-meta");
const dayDateInput = $("#day-date");
const btnDayPrev = $("#btn-day-prev");
const btnDayNext = $("#btn-day-next");
const btnDayToday = $("#btn-day-today");
const btnDayRefresh = $("#btn-day-refresh");
const dayWeekEl = $("#day-week");
const dayFiltersEl = $("#day-filters");
const DAY_SOURCE_KEYS = {
  album: "settings.day.source.album",
  memory: "settings.day.source.memory",
  life_event: "settings.day.source.life_event",
  agenda: "settings.day.source.agenda",
  mood: "settings.day.source.mood",
  health: "settings.day.source.health",
};
// daySelected 是用户当前选中的日期（输入框与翻页都按它算），不等请求成功就更新：
// 连续点翻页时第二次也以刚选中的那一天为起点。dayLoaded 是当前画面那份快照的日期。
let daySelected = "";
let dayLoaded = "";
// dayWantToday 记住用户点的是「今天」：跨午夜后服务端今天变了，请求失败时不能退回旧日期，
// 刷新会继续问服务端今天，直到成功或用户明确选了别的日期。
let dayWantToday = false;
// dayToday 是服务端的本地自然日：日期上限、哪一天算「今天」都由它定，
// 不拿浏览器时区去猜——浏览器与服务器跨时区时两边会差出一天。
let dayToday = "";
// dayReqSeq 丢弃迟到的响应：连点前一天时后到的旧请求不能盖掉新选的那一天。
let dayReqSeq = 0;
// 来源筛选：只过滤时间线展示，不改数据；翻页时若新日期没有该来源则回退到全部。
let daySourceFilter = "all";
let lastDaySnap = null;
// 日期条打点缓存：键为「语言|日期」，60 秒内复用；切换语言后键不同自然失效。
// 只对这七天并行请求，不逐日扫整月。
const DAY_DOT_TTL = 60000;
const dayDotCache = new Map(); // key -> { has, at }
// dayDotsPending 记 key -> 本次请求的令牌：收尾时按令牌比较，旧请求不会删掉新一轮的 pending。
const dayDotsPending = new Map();
// dayDotVersions 按缓存键递增：主列表成功写入或其它结果落地都会抬高版本，
// 在途的旧响应发现版本变了就丢弃，不能用迟到结果盖掉更新的打点。
const dayDotVersions = new Map();
// dayDotEpoch 在整份缓存作废（手动刷新、切换语言）时递增，使全部在途请求失效。
let dayDotEpoch = 0;
let dayWeekKey = "";
let dayWeekSeq = 0;

function pad2(n) {
  return String(n).padStart(2, "0");
}

// 这里只做「不含时刻的日期字符串」的校验与加减，不参与「今天是哪一天」的判断。
function dateStrOf(d) {
  return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate());
}

function parseDateStr(s) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(s || "")) return null;
  const [y, m, d] = s.split("-").map(Number);
  const dt = new Date(y, m - 1, d);
  if (dt.getFullYear() !== y || dt.getMonth() !== m - 1 || dt.getDate() !== d) return null;
  return dt;
}

function shiftDateStr(s, delta) {
  const dt = parseDateStr(s) || new Date();
  dt.setDate(dt.getDate() + delta);
  return dateStrOf(dt);
}

// timeStrOf 取事件记录里自带的钟点（HH:MM），不做浏览器时区换算：
// 服务端按事件自己的本地自然日分天，界面上显示的也该是同一天的钟点。
function timeStrOf(iso) {
  if (!iso) return "";
  const m = /T(\d{2}:\d{2})/.exec(iso);
  if (m) return m[1];
  const dt = new Date(iso);
  return Number.isNaN(dt.getTime()) ? "" : pad2(dt.getHours()) + ":" + pad2(dt.getMinutes());
}

function daySourceLabel(source) {
  const key = DAY_SOURCE_KEYS[source];
  return key ? t(key) : source || "";
}

// 来源筛选按 kind/source 归类：日记用日记标题做筛选项，其余用来源翻译。
function dayFilterKey(ev) {
  if (ev && ev.kind === "diary") return "diary";
  return (ev && ev.source) || "other";
}

function dayFilterLabel(key) {
  return key === "diary" ? t("settings.day.diaryTitle") : daySourceLabel(key);
}

function dayCacheKey(date) {
  return I18N.lang + "|" + date;
}

function dayCacheGet(date) {
  const key = dayCacheKey(date);
  const entry = dayDotCache.get(key);
  if (!entry) return null;
  if (Date.now() - entry.at > DAY_DOT_TTL) {
    dayDotCache.delete(key);
    return null;
  }
  return entry.has;
}

function dayCacheSet(date, has) {
  const key = dayCacheKey(date);
  dayDotVersions.set(key, (dayDotVersions.get(key) || 0) + 1);
  dayDotCache.set(key, { has: !!has, at: Date.now() });
}

// clearDayDotCache 作废整份打点缓存：递增代际并清空 pending 表，
// 让手动刷新/切换语言之前发出的请求全部失效，同时不影响随后发起的新请求。
function clearDayDotCache() {
  dayDotEpoch++;
  dayDotCache.clear();
  dayDotVersions.clear();
  dayDotsPending.clear();
}

function setDayWeekDot(date, has) {
  if (!dayWeekEl) return;
  const btn = dayWeekEl.querySelector('.day-week-cell[data-date="' + date + '"]');
  const dot = btn && btn.querySelector(".day-week-dot");
  if (dot) dot.classList.toggle("hidden", !has);
}

function applyDayDotCache() {
  if (!dayWeekEl) return;
  for (const btn of dayWeekEl.querySelectorAll(".day-week-cell")) {
    const ds = btn.dataset.date;
    const dot = btn.querySelector(".day-week-dot");
    if (!dot) continue;
    // 未来日期不可查看，也不该有打点
    if (dayToday && ds > dayToday) {
      dot.classList.add("hidden");
      continue;
    }
    const cached = dayCacheGet(ds);
    if (cached !== null) dot.classList.toggle("hidden", !cached);
  }
}

// fetchDayWeekDots 只对当前七天里未缓存的日期并行请求；选中的那天由主列表的
// loadDay 在成功时写缓存并打点，这里跳过以免重复请求。失败静默不显示点。
function fetchDayWeekDots(dates, seq) {
  const jobs = [];
  for (const ds of dates) {
    if (ds === daySelected) continue;
    if (dayToday && ds > dayToday) continue; // 未来日期不可查看，不必请求也不显示点
    const ck = dayCacheKey(ds);
    if (dayCacheGet(ds) !== null) continue;
    if (dayDotsPending.has(ck)) continue;
    const token = {};
    const epoch = dayDotEpoch;
    const version = dayDotVersions.get(ck) || 0;
    dayDotsPending.set(ck, token);
    jobs.push((async () => {
      try {
        const res = await fetch(withLang("/api/day?date=" + encodeURIComponent(ds)));
        if (!res.ok) return;
        const snap = await res.json();
        // 落地前核验：缓存被清（手动刷新/切语言）、语言变了、或这一天已被更新的
        // 结果写过，都丢弃这份迟到响应，只清理自己的 pending 标记。
        if (epoch !== dayDotEpoch) return;
        if (ck !== dayCacheKey(ds)) return;
        if ((dayDotVersions.get(ck) || 0) !== version) return;
        const has = !!(snap && Array.isArray(snap.events) && snap.events.length > 0);
        dayCacheSet(ds, has);
        // 序号拦住旧一周去动新周历；点按日期定位，这一天若仍在新一周里就补上
        // 它自己的点（不会覆盖别的日期），已翻走的日期查不到 DOM 自然跳过。
        if (seq === dayWeekSeq || (dayWeekEl && dayWeekEl.querySelector('.day-week-cell[data-date="' + ds + '"]'))) {
          setDayWeekDot(ds, has);
        }
      } catch {
        // 打点只是辅助信息：失败不显示点，也不打扰主列表
      } finally {
        if (dayDotsPending.get(ck) === token) dayDotsPending.delete(ck);
      }
    })());
  }
}

// focusDayWeekCell 在整周重建后把键盘焦点放回同一天的格子；原日期翻出这一周
// 或变成不可点的未来日时落到当前选中日。
function focusDayWeekCell(date) {
  if (!dayWeekEl) return;
  const cells = [...dayWeekEl.querySelectorAll(".day-week-cell")];
  let target = date ? cells.find((btn) => btn.dataset.date === date) : null;
  if (!target || target.disabled) {
    target = cells.find((btn) => btn.classList.contains("selected")) || null;
  }
  if (target && !target.disabled && typeof target.focus === "function") {
    target.focus({ preventScroll: true });
  }
}

// renderDayWeek 以选中日期为中心画七天：选中日高亮、今天有标记、未来日期不可点。
// 打点基于 /api/day?date=YYYY-MM-DD，只请求这七天里的日期，不扫整月。
function renderDayWeek() {
  if (!dayWeekEl) return;
  const base = parseDateStr(daySelected || dayToday || "");
  if (!base) {
    dayWeekEl.textContent = "";
    dayWeekKey = "";
    return;
  }
  const key = [daySelected, dayToday, I18N.lang].join("|");
  if (key === dayWeekKey) {
    applyDayDotCache();
    const dates = [...dayWeekEl.querySelectorAll(".day-week-cell")].map((el) => el.dataset.date);
    fetchDayWeekDots(dates, dayWeekSeq);
    return;
  }
  dayWeekKey = key;
  const seq = ++dayWeekSeq;
  // 整周重建会换掉按钮节点：先记下焦点所在的日期，建完再放回去。
  const activeNode = document.activeElement;
  const focusedDate = activeNode && dayWeekEl.contains(activeNode) && activeNode.classList.contains("day-week-cell")
    ? activeNode.dataset.date
    : "";
  dayWeekEl.textContent = "";
  const weekdayFmt = new Intl.DateTimeFormat(I18N.locale, { weekday: "short" });
  const dates = [];
  for (let i = -3; i <= 3; i++) {
    const d = new Date(base.getFullYear(), base.getMonth(), base.getDate() + i);
    const ds = dateStrOf(d);
    dates.push(ds);
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "day-week-cell";
    btn.dataset.date = ds;
    const future = !!(dayToday && ds > dayToday);
    if (future) btn.disabled = true;
    if (ds === daySelected) {
      btn.classList.add("selected");
      btn.setAttribute("aria-current", "date");
    }
    if (dayToday && ds === dayToday) btn.classList.add("today");
    const wd = document.createElement("span");
    wd.className = "day-week-wd";
    wd.textContent = weekdayFmt.format(d);
    const num = document.createElement("span");
    num.className = "day-week-num";
    num.textContent = String(d.getDate());
    const dot = document.createElement("span");
    dot.className = "day-week-dot hidden";
    dot.setAttribute("aria-hidden", "true");
    btn.append(wd, num, dot);
    let label = t("settings.day.pickDate", { date: ds });
    if (dayToday && ds === dayToday) label += " · " + t("settings.day.today");
    btn.title = label;
    btn.setAttribute("aria-label", label);
    if (!future) btn.addEventListener("click", () => loadDay(ds));
    dayWeekEl.appendChild(btn);
  }
  if (focusedDate) focusDayWeekCell(focusedDate);
  applyDayDotCache();
  fetchDayWeekDots(dates, seq);
}

function syncDayControls() {
  if (dayDateInput) {
    if (dayToday) dayDateInput.max = dayToday;
    dayDateInput.value = daySelected;
  }
  if (btnDayNext) btnDayNext.disabled = !daySelected || !dayToday || daySelected >= dayToday;
}

// loadSelectedDay 重新读取当前这一天；仍挂着「要今天」的意图时继续让服务端按它的今天返回。
function loadSelectedDay() {
  return loadDay(dayWantToday ? "" : daySelected);
}

// loadDay 读取某一天：
//   date 省略（undefined）沿用当前选中的一天；
//   date 为空串表示让服务端按它的今天来（首次打开与「今天」按钮）；
//   给了具体日期时按服务端今天钳回，未来日期不可查看。
async function loadDay(date) {
  if (!dayEl) return;
  const askToday = date === "";
  let want = date === undefined ? daySelected : date;
  if (askToday) {
    dayWantToday = true;
    // 让界面与后续翻页先指向已知的服务端今天；请求本身不带 date，跨午夜也能拿到新的今天。
    if (dayToday) {
      daySelected = dayToday;
      syncDayControls();
    }
  } else {
    if (want && !parseDateStr(want)) want = "";
    if (want && dayToday && want > dayToday) want = dayToday;
    // 选中日期先落地：等待响应期间再点前一天，起点是这次刚选的那天而不是上一份快照。
    // 请求失败时也保留用户选中的这一天，刷新会重新请求它。明确选了日期就不再挂「要今天」。
    dayWantToday = false;
    daySelected = want;
    syncDayControls();
  }

  if (daySelected || dayToday) renderDayWeek();
  if (dayFiltersEl) {
    dayFiltersEl.textContent = "";
    dayFiltersEl.classList.add("hidden");
  }

  const seq = ++dayReqSeq;
  dayEl.textContent = t("common.loading");
  dayMetaEl.classList.remove("error");
  dayMetaEl.textContent = "";
  try {
    const url = !askToday && want ? "/api/day?date=" + encodeURIComponent(want) : "/api/day";
    const res = await fetch(withLang(url));
    if (seq !== dayReqSeq) return;
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || t("common.unknownError"));
    }
    const snap = await res.json();
    if (seq !== dayReqSeq) return;
    // 日期与「今天」都以服务端返回的为准，浏览器时区不同也不会翻到另一天。
    if (snap.today) dayToday = snap.today;
    dayLoaded = snap.date || want || dayToday;
    daySelected = dayLoaded;
    dayWantToday = false;
    syncDayControls();
    // 主列表这一份顺手写进打点缓存，周历里选中的那天不必再单独请求。
    dayCacheSet(dayLoaded, Array.isArray(snap.events) && snap.events.length > 0);
    renderDayWeek();
    renderDay(snap);
  } catch (e) {
    if (seq !== dayReqSeq) return;
    dayEl.textContent = t("settings.day.loadFailed", { msg: errText(e) });
  }
}

// renderDayEvent 渲染一张条目卡片。内容可能来自用户与模型，一律 textContent。
function renderDayEvent(ev, showTime = false) {
  const card = document.createElement("div");
  card.className = "day-card";
  if (ev.tone === "muted" || ev.tone === "warn") card.classList.add("tone-" + ev.tone);

  const head = document.createElement("div");
  head.className = "day-card-head";
  if (showTime && ev.at) {
    const time = document.createElement("span");
    time.className = "day-time-inline";
    time.textContent = timeStrOf(ev.at);
    head.append(time);
  }
  const tag = document.createElement("span");
  tag.className = "day-tag";
  tag.textContent = ev.kind === "diary" ? t("settings.day.diaryTitle") : daySourceLabel(ev.source);
  head.append(tag);
  if (ev.ref && ev.ref.section) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-ghost state-edit-btn day-edit-btn";
    btn.textContent = t("settings.day.editInState");
    btn.addEventListener("click", () => jumpToStateEdit(ev));
    head.append(btn);
  }
  card.append(head);

  if (ev.text) {
    const text = document.createElement("div");
    text.className = "day-text";
    text.textContent = ev.text;
    card.append(text);
  }
  if (ev.detail) {
    const detail = document.createElement("div");
    detail.className = "day-detail";
    detail.textContent = ev.detail;
    card.append(detail);
  }
  return card;
}

function renderDayFilters(keys) {
  if (!dayFiltersEl) return;
  const activeNode = document.activeElement;
  const hadFocus = !!(activeNode && dayFiltersEl.contains(activeNode) && activeNode.classList.contains("day-filter-chip"));
  const focusedValue = hadFocus ? activeNode.dataset.dayFilter || "" : "";
  dayFiltersEl.textContent = "";
  if (!keys.length) {
    dayFiltersEl.classList.add("hidden");
    if (hadFocus) focusDayWeekCell(daySelected);
    return;
  }
  dayFiltersEl.classList.remove("hidden");
  const add = (value, label) => {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "day-filter-chip" + (daySourceFilter === value ? " active" : "");
    btn.setAttribute("aria-pressed", daySourceFilter === value ? "true" : "false");
    btn.dataset.dayFilter = value;
    btn.textContent = label;
    btn.addEventListener("click", () => {
      if (daySourceFilter === value) return;
      daySourceFilter = value;
      if (lastDaySnap) renderDay(lastDaySnap); // 只重排展示，不重新请求、不改数据
    });
    dayFiltersEl.appendChild(btn);
  };
  add("all", t("settings.day.filter.all"));
  for (const key of keys) add(key, dayFilterLabel(key));
  if (!hadFocus) return;
  // 整组重建后把焦点放回同一筛选项；它已不在新日期里则落到当前选中的那项。
  const chips = [...dayFiltersEl.querySelectorAll(".day-filter-chip")];
  const target = chips.find((b) => b.dataset.dayFilter === focusedValue)
    || chips.find((b) => b.classList.contains("active"));
  if (target) target.focus({ preventScroll: true });
  else focusDayWeekCell(daySelected);
}

function renderDay(snap) {
  if (!dayEl) return;
  lastDaySnap = snap || null;
  const events = (snap && snap.events) || [];
  dayEl.textContent = "";
  dayMetaEl.classList.remove("error");
  dayMetaEl.textContent = t("settings.day.count", { n: events.length });

  // 按当天实际出现的来源/种类生成筛选项；之前选的来源在新日期不存在时回退到全部。
  const filterKeys = [];
  for (const ev of events) {
    const k = dayFilterKey(ev);
    if (!filterKeys.includes(k)) filterKeys.push(k);
  }
  if (daySourceFilter !== "all" && !filterKeys.includes(daySourceFilter)) daySourceFilter = "all";
  renderDayFilters(filterKeys);

  if (!events.length) {
    const empty = document.createElement("div");
    empty.className = "state-empty";
    // 全部被上限丢掉时与「这一天确实没有记录」不是一回事。
    empty.textContent = snap && snap.truncated ? t("settings.day.truncated") : t("settings.day.empty");
    dayEl.append(empty);
    return;
  }

  // 筛选统一作用于事件列表（含日记摘要与其他故事线），不改原始数据。
  const active = daySourceFilter === "all"
    ? events
    : events.filter((ev) => dayFilterKey(ev) === daySourceFilter);
  if (daySourceFilter === "all") {
    dayMetaEl.textContent = t("settings.day.count", { n: events.length });
  } else {
    dayMetaEl.textContent = t("settings.day.countFiltered", { total: events.length, n: active.length });
  }
  if (!active.length) {
    const empty = document.createElement("div");
    empty.className = "state-empty";
    empty.textContent = t("settings.day.filterEmpty");
    dayEl.append(empty);
    return;
  }

  // 当前人格只展开自己的域（没有当前人格时只认共享域），其余故事线默认折叠。
  const domain = currentDomain;
  const primary = [];
  const others = [];
  for (const ev of active) {
    const mine = domain === "" ? !ev.domain : ev.domain === domain;
    if (mine) primary.push(ev);
    else others.push(ev);
  }
  // 无时刻的条目（已收束日记）是当日摘要，放在时间线之上。
  const summaries = primary.filter((ev) => !ev.at);
  const timed = primary.filter((ev) => !!ev.at);

  if (summaries.length) {
    const box = document.createElement("div");
    box.className = "day-summary";
    for (const ev of summaries) box.append(renderDayEvent(ev));
    dayEl.append(box);
  }

  if (timed.length) {
    const timeline = document.createElement("div");
    timeline.className = "day-timeline";
    for (const ev of timed) {
      const row = document.createElement("div");
      row.className = "day-item";
      const time = document.createElement("div");
      time.className = "day-time";
      time.textContent = timeStrOf(ev.at);
      row.append(time, renderDayEvent(ev));
      timeline.append(row);
    }
    dayEl.append(timeline);
  }

  // 今天还没收束：已经有定时事件却还没有当日摘要时提示一句。
  // 这一判断用未筛选的完整事件，避免筛选藏掉摘要后误报。
  const own = (ev) => (domain === "" ? !ev.domain : ev.domain === domain);
  const hasOwnTimed = events.some((ev) => own(ev) && !!ev.at);
  const hasOwnSummary = events.some((ev) => own(ev) && !ev.at);
  if (dayToday && dayLoaded === dayToday && hasOwnTimed && !hasOwnSummary) {
    const note = document.createElement("div");
    note.className = "state-more";
    note.textContent = t("settings.day.todayPending");
    dayEl.append(note);
  }

  if (others.length) {
    const det = document.createElement("details");
    det.className = "state-others";
    const domains = [...new Set(others.map((ev) => ev.domain || ""))];
    const sum = document.createElement("summary");
    sum.textContent = t("settings.day.others", { n: domains.length });
    det.append(sum);
    for (const d of domains) {
      const title = document.createElement("div");
      title.className = "state-group-title day-others-title";
      title.textContent = d ? t("settings.state.domain", { name: d }) : t("settings.state.shared");
      det.append(title);
      for (const ev of others) {
        if ((ev.domain || "") !== d) continue;
        det.append(renderDayEvent(ev, true));
      }
    }
    dayEl.append(det);
  }

  if (snap && snap.truncated) {
    const note = document.createElement("div");
    note.className = "state-more";
    note.textContent = t("settings.day.truncated");
    dayEl.append(note);
  }
}

// findFocusedStateTarget 在一份状态快照里按插件、域、块 key 与行 ID 找目标。
function findFocusedStateTarget(snap, ev, ref) {
  const domain = ev.domain || "";
  for (const p of (snap && snap.plugins) || []) {
    if ((p.name || "") !== (ev.source || "")) continue;
    for (const s of p.sections || []) {
      if ((s.key || "") !== ref.section) continue;
      if ((s.domain || "") !== domain) continue;
      for (const r of s.rows || []) {
        if ((r.id || "") !== (ref.row || "")) continue;
        return { pluginName: p.name, section: s, row: r };
      }
    }
  }
  return null;
}

// fetchFocusedState 按身份定向读取状态页的一条记录：整页快照受上限截断时，
// 目标那一块可能已被丢掉，收窄后的查询仍能取到它（核心在硬上限之前先按身份过滤）。
async function fetchFocusedState(ev, ref) {
  const params = new URLSearchParams();
  params.set("plugin", ev.source || "");
  params.set("domain", ev.domain || "");
  params.set("section", ref.section);
  if (ref.row) params.set("row", ref.row);
  const res = await fetch(withLang("/api/state?" + params.toString()));
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || "HTTP " + res.status);
  }
  return res.json();
}

// editHasFields 判断一个编辑入口是否会打开表单；没有字段的编辑点了就立即执行。
function editHasFields(edit) {
  return !!(edit && edit.fields && edit.fields.length);
}

// pickJumpEdit 为跳转挑一个可安全自动打开的表单入口：只选带字段的编辑，
// 同时满足时优先非危险操作。无字段的操作（确认后直接执行）一律不代按。
function pickJumpEdit(edits) {
  const withFields = (edits || []).filter(editHasFields);
  return withFields.find((e) => !e.danger) || withFields[0] || null;
}

// jumpToStateEdit 跳回角色状态页那一行并点开它的修改入口。
// 先切栏目、重新取快照（刚在别处改过时旧 DOM 不能信），再按插件名、块 key 与行 ID 找；
// 找不到时按身份定向再取一次直接打开修改表单——整页截断不该让可改的条目失去入口。
// 每次跳转记一个序号：用户中途切走栏目、打开别的编辑或再次跳转，旧响应一律作废。
async function jumpToStateEdit(ev) {
  const ref = ev && ev.ref;
  if (!ref || !ref.section) return;
  showSettingsSection("state");
  const seq = ++stateJumpSeq;
  await loadState();
  if (seq !== stateJumpSeq || !stateSectionActive()) return;
  // 快照都没取到就别再报「这一条不可修改」：页面已经显示读取失败。
  if (stateLoadFailed) return;
  if (stateEditOpen()) return;
  let target = null;
  for (const row of document.querySelectorAll("#settings-state .state-row")) {
    if (row.dataset.plugin !== (ev.source || "")) continue;
    if (row.dataset.rowId !== (ref.row || "")) continue;
    const block = row.closest(".state-block");
    if (!block || block.dataset.sectionKey !== ref.section) continue;
    // 同一天可能在多个可见域里各有一条，按条目自己的域挑，别命中另一个人格的同名行。
    if (block.dataset.domain !== (ev.domain || "")) continue;
    target = row;
    break;
  }
  if (!target) {
    let snap;
    try {
      snap = await fetchFocusedState(ev, ref);
    } catch (e) {
      if (seq !== stateJumpSeq || !stateSectionActive()) return;
      stateMetaEl.classList.add("error");
      stateMetaEl.textContent = t("settings.day.editLoadFailed", { msg: errText(e) });
      return;
    }
    if (seq !== stateJumpSeq || !stateSectionActive() || stateEditOpen()) return;
    const found = findFocusedStateTarget(snap, ev, ref);
    const edits = (found && found.row && found.row.edits) || [];
    const edit = pickJumpEdit(edits);
    if (found && edit) {
      startStateEdit({ pluginName: found.pluginName, section: found.section, row: found.row, edit });
      return;
    }
    // 读取成功但没有这条可修改的记录（例如超出状态页保留条数的旧日记）：说出来，别装作已经跳过去。
    stateMetaEl.classList.add("error");
    stateMetaEl.textContent = t("settings.day.editNotFound");
    return;
  }
  let det = target.closest("details");
  while (det) {
    det.open = true;
    const parent = det.parentElement;
    det = parent ? parent.closest("details") : null;
  }
  target.scrollIntoView({ block: "center", behavior: motionBehavior() });
  target.classList.add("state-jump-highlight");
  setTimeout(() => target.classList.remove("state-jump-highlight"), 2000);
  const btns = [...target.querySelectorAll(".state-row-actions .state-edit-btn[data-has-fields='1']")];
  const btn = btns.find((b) => !b.classList.contains("danger")) || btns[0];
  if (btn) {
    btn.focus({ preventScroll: true });
    btn.click();
    return;
  }
  // 这一行只有不带字段的操作（点了会直接执行）：不代按，告诉用户没有可修改入口。
  stateMetaEl.classList.add("error");
  stateMetaEl.textContent = t("settings.day.editNotFound");
}

if (dayDateInput) {
  dayDateInput.addEventListener("change", () => {
    if (dayDateInput.value) loadDay(dayDateInput.value);
    else syncDayControls();
  });
}
if (btnDayPrev) {
  btnDayPrev.addEventListener("click", () => {
    const base = daySelected || dayToday;
    if (base) loadDay(shiftDateStr(base, -1));
  });
}
if (btnDayNext) {
  // 未来日期由 loadDay 钳回服务端的今天，按钮在今天就禁用。
  btnDayNext.addEventListener("click", () => {
    const base = daySelected || dayToday;
    if (base) loadDay(shiftDateStr(base, 1));
  });
}
if (btnDayToday) {
  // 空串让服务端按它的今天来：页面开着跨过午夜也能回到新的今天。
  btnDayToday.addEventListener("click", () => loadDay(""));
}
if (btnDayRefresh) {
  btnDayRefresh.addEventListener("click", () => {
    // 手动刷新连打点缓存一起作废，立即重新取这一周有没有记录。
    clearDayDotCache();
    dayWeekKey = "";
    loadSelectedDay();
  });
}

// 聊天页顶部「她的一天」入口：打开设置页对应栏目并要求服务端今天（跨时区以服务端为准）。
const chatDayBtn = $("#btn-open-day");
if (chatDayBtn) {
  chatDayBtn.addEventListener("click", () => {
    dayWantToday = true; // openSettings 里的 loadSelectedDay 会请求服务端今天
    showSettingsSection("day");
    openSettings();
  });
}

// ---------- 访问控制 ----------

const accessStateEl = $("#access-state");
const accessErrorEl = $("#access-error");

// 状态一句话讲清「现在谁能进来」。措辞与启动日志的 authSummary 对齐。
function accessSummary(s) {
  if (s.env_managed) return ["ok", t("access.envManaged")];
  if (!s.has_password) return ["warn", t("access.noPassword")];
  if (!s.trust_loopback) return ["ok", t("access.allLogin")];
  if (s.exposed) return ["ok", t("access.loopbackFree")];
  return ["ok", t("access.localOnly")];
}

async function loadAccessState() {
  accessErrorEl.classList.add("hidden");
  try {
    const st = await fetch("/api/auth/status").then((r) => r.json());
    const [kind, text] = accessSummary(st);
    accessStateEl.className = "access-state " + kind;
    accessStateEl.textContent = text;
    // 没设过口令时不该问「当前口令」
    $("#access-current-field").classList.toggle("hidden", !st.has_password);
    const locked = !!st.env_managed;
    $("#btn-access-save").disabled = locked;
    for (const id of ["#access-current", "#access-new", "#access-confirm"]) $(id).disabled = locked;
  } catch (e) {
    accessStateEl.className = "access-state warn";
    accessStateEl.textContent = t("access.stateFailed", { msg: errText(e) });
  }
}

$("#access-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  accessErrorEl.classList.add("hidden");

  const next = $("#access-new").value;
  if (next !== $("#access-confirm").value) {
    accessErrorEl.textContent = t("access.mismatch");
    accessErrorEl.classList.remove("hidden");
    return;
  }
  try {
    const res = await fetch("/api/auth/password", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ current: $("#access-current").value, new: next }),
    });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      accessErrorEl.textContent = body.error || t("access.saveFailed");
      accessErrorEl.classList.remove("hidden");
      return;
    }
    for (const id of ["#access-current", "#access-new", "#access-confirm"]) $(id).value = "";
    await loadAccessState();
    // 改口令会踢掉所有会话。本机来源靠回环免认证仍在，远程来源会在下一个请求上被弹回登录页。
  } catch (err) {
    accessErrorEl.textContent = t("access.saveFailedMsg", { msg: errText(err) });
    accessErrorEl.classList.remove("hidden");
  }
});

$("#btn-access-logout").addEventListener("click", async () => {
  await fetch("/api/auth/logout", { method: "POST" }).catch(() => {});
  location.replace("/login.html");
});

function closeSettings() {
  // 关闭设置页让还在路上的「从时间线跳转编辑」作废：请求随后返回时不该在聊天界面上弹出表单，
  // 关闭后马上重新打开也一样，旧跳转的序号已经不在了。
  stateJumpSeq++;
  settingsView.classList.add("hidden");
  setAppInert(false);
  // 回到实际打开入口（齿轮、她的一天、此刻…）；入口已消失时退到齿轮再退输入框。
  const opener = settingsReturnFocus;
  settingsReturnFocus = null;
  let target = canFocusTarget(opener) ? opener : null;
  if (!target) {
    const gear = $("#btn-settings");
    if (canFocusTarget(gear)) target = gear;
  }
  if (!target) {
    const input = $("#input");
    if (canFocusTarget(input)) target = input;
  }
  if (target) target.focus({ preventScroll: true });
  // 设置页里也能改当前模型，回到聊天界面时把工具条上的显示对齐
  loadModels();
  // 被盖住期间到达的内容还没画出来，也就不该算已读：回聊天时先同步再刷列表。
  if (currentSession && !busy) {
    syncCurrentSession().finally(() => loadSessions());
  } else {
    loadSessions();
  }
}

// 与 internal/plugin 的 SourceBuiltin / SourceExternal 对应
const SOURCE_LABEL_KEYS = { builtin: "settings.plugins.source.builtin", external: "settings.plugins.source.external" };

const pluginSearchEl = $("#plugin-search");
const pluginFilterEl = $("#plugin-filter");
const pluginBadgeEl = $("#plugins-badge");
let pluginsCache = [];
let pluginsLoaded = false;
let pluginsLoading = false; // 加载/刷新中：此时只显示加载态，不展示旧的可操作卡片
let pluginsLoadError = ""; // 最近一次加载失败的原因：视图优先显示它，不清空缓存
let pluginsLoadSeq = 0;
let pluginQuery = "";
let pluginFilter = "all";

function pluginStatusMatches(p) {
  const wanted = p.wanted ?? p.enabled; // 与卡片开关一致：表示「想开」而不是「此刻跑着」
  if (pluginFilter === "enabled") return !!wanted;
  if (pluginFilter === "disabled") return !wanted;
  if (pluginFilter === "problem") {
    return !!p.init_error
      || (p.unmet || []).length > 0
      || (!!p.enabled && (p.conflicting || []).length > 0);
  }
  return true;
}

function pluginSearchText(p) {
  const parts = [p.name, p.description, p.category, p.category_key, p.source];
  if (SOURCE_LABEL_KEYS[p.source]) parts.push(t(SOURCE_LABEL_KEYS[p.source]));
  if (p.has_prompt) parts.push(t("settings.plugins.hasPrompt"));
  if ((p.requires || []).length) parts.push(t("settings.plugins.requires", { names: I18N.list(p.requires) }));
  if ((p.conflicting || []).length) parts.push(t("settings.plugins.conflicts", { names: I18N.list(p.conflicting) }));
  if ((p.unmet || []).length) parts.push(t("settings.plugins.blocked", { names: I18N.list(p.unmet) }));
  // 与卡片标签一致：初始化失败与「配置未生效」分开，工具名也纳入搜索。
  if (p.init_error) {
    parts.push(t(p.enabled ? "settings.plugins.configNotApplied" : "settings.plugins.initFailed"), p.init_error);
  }
  if ((p.tool_names || []).length) parts.push(t("settings.plugins.tools", { names: I18N.list(p.tool_names) }));
  return parts.filter(Boolean).join(" ").toLowerCase();
}

function updatePluginsBadge(list) {
  if (!pluginBadgeEl) return;
  const count = (list || []).filter((p) => p && p.init_error).length;
  pluginBadgeEl.classList.toggle("hidden", count === 0);
  pluginBadgeEl.textContent = count ? String(count) : "";
  if (count) {
    const label = t("settings.plugins.errorBadge", { n: count });
    pluginBadgeEl.title = label;
    pluginBadgeEl.setAttribute("aria-label", label);
  } else {
    pluginBadgeEl.removeAttribute("title");
    pluginBadgeEl.removeAttribute("aria-label");
  }
}

function syncPluginFilterButtons() {
  if (!pluginFilterEl) return;
  for (const btn of pluginFilterEl.querySelectorAll("[data-plugin-filter]")) {
    btn.classList.toggle("active", btn.dataset.pluginFilter === pluginFilter);
  }
}

// 按功能分组分节展示：组间与组内都保持注册顺序（分组名随每个插件由后端给出），
// 未声明分组的插件（如外源插件）由后端归入「其他」，自然落在最后。
// 搜索/筛选状态放在模块变量里，切换插件开关或保存配置后重渲染不会丢失。
function renderSettingsPlugins(list, seq) {
  // 每个会产出清单的请求都在发起时分配序号；只有自己仍是最新才提交。
  // 渲染本身不作废其它请求，避免旧 PUT 把后发的新语言 GET 顶掉。
  if (seq !== pluginsLoadSeq) return false;
  pluginsLoading = false;
  pluginsLoadError = "";
  pluginsCache = Array.isArray(list) ? list : [];
  pluginsLoaded = true;
  updatePluginsBadge(pluginsCache);
  renderSettingsPluginsView();
  return true;
}

function renderSettingsPluginsView() {
  // 加载中只显示加载态：重新打开设置或刷新期间，搜索/筛选不能把旧缓存卡片画回来。
  if (pluginsLoading) {
    settingsPluginsEl.textContent = t("common.loading");
    return;
  }
  // 加载失败时搜索/筛选不能拿旧缓存把错误文案盖回去。
  if (pluginsLoadError) {
    settingsPluginsEl.textContent = t("settings.plugins.loadFailed", { msg: pluginsLoadError });
    return;
  }
  if (!pluginsLoaded) return;
  settingsPluginsEl.textContent = "";
  const q = pluginQuery.trim().toLowerCase();
  const filtered = pluginsCache.filter((p) => {
    if (!pluginStatusMatches(p)) return false;
    if (!q) return true;
    return pluginSearchText(p).includes(q);
  });
  if (!filtered.length) {
    const empty = document.createElement("div");
    empty.className = "state-empty plugin-empty";
    empty.textContent = pluginsCache.length === 0
      ? t("settings.plugins.empty")
      : t("settings.plugins.noMatch");
    settingsPluginsEl.appendChild(empty);
    return;
  }
  const order = [];
  const byCat = new Map();
  for (const p of filtered) {
    // 按稳定标识分组、按译名展示：分组的展示名会随界面语言变，拿它当身份的话，
    // 同一组会因为译名不同而裂成两组。后端未声明分组的插件已被归进 other。
    const key = p.category_key || "other";
    if (!byCat.has(key)) {
      byCat.set(key, { label: p.category || key, items: [] });
      order.push(key);
    }
    byCat.get(key).items.push(p);
  }
  for (const cat of order) {
    const title = document.createElement("div");
    title.className = "plugin-group-title";
    title.textContent = byCat.get(cat).label;
    const grid = document.createElement("div");
    grid.className = "plugin-grid";
    for (const p of byCat.get(cat).items) grid.appendChild(buildPluginCard(p));
    settingsPluginsEl.append(title, grid);
  }
}

if (pluginSearchEl) {
  pluginSearchEl.addEventListener("input", () => {
    pluginQuery = pluginSearchEl.value;
    renderSettingsPluginsView();
  });
}
if (pluginFilterEl) {
  pluginFilterEl.addEventListener("click", (e) => {
    const btn = e.target.closest("[data-plugin-filter]");
    if (!btn) return;
    pluginFilter = btn.dataset.pluginFilter || "all";
    syncPluginFilterButtons();
    renderSettingsPluginsView();
  });
}
syncPluginFilterButtons();

// pluginCardFocusTarget 在插件列表重渲染后按插件名找回新的触发按钮；
// 找不到（如该插件已被筛掉）时返回 null，由通用兜底接管。
function pluginCardFocusTarget(name) {
  if (!name || !settingsPluginsEl) return null;
  for (const card of settingsPluginsEl.querySelectorAll(".plugin-card")) {
    if (card.dataset.pluginName !== name) continue;
    return card.querySelector(".btn-gear") || card.querySelector('input[type="checkbox"]') || null;
  }
  return null;
}

function buildPluginCard(p) {
  const card = document.createElement("div");
  card.className = "plugin-card";
  card.dataset.pluginName = p.name;

  const head = document.createElement("div");
  head.className = "plugin-card-head";
  const name = document.createElement("span");
  name.className = "plugin-card-name";
  name.textContent = p.name;

  const label = document.createElement("label");
  label.className = "switch";
  const input = document.createElement("input");
  input.type = "checkbox";
  // 开关表示「想开」而不是「此刻跑着」：初始化失败的插件仍显示为开，
  // 用户把它关掉就是取消下次启动的自动重试。旧版服务没有 wanted，回落 enabled。
  const wanted = p.wanted ?? p.enabled;
  input.checked = wanted;
  const slider = document.createElement("span");
  slider.className = "slider";
  label.append(input, slider);

  const actions = document.createElement("div");
  actions.className = "plugin-card-actions";
  // 操作入口（如扫码绑定）也走齿轮：入口统一在配置弹窗里，卡片上不单独摆按钮
  if ((p.config_fields || []).length > 0 || (p.actions || []).length > 0) {
    const gear = document.createElement("button");
    gear.type = "button";
    gear.className = "btn-icon btn-square btn-gear";
    gear.title = t("settings.plugins.configure");
    gear.setAttribute("aria-label", t("settings.plugins.configure"));
    gear.innerHTML = gearIconSVG;
    gear.addEventListener("click", () => openPluginConfig(p));
    actions.appendChild(gear);
  }
  actions.appendChild(label);
  head.append(name, actions);
  card.appendChild(head);

  const tags = document.createElement("div");
  tags.className = "plugin-card-tags";
  const addTag = (text, extraClass) => {
    const tag = document.createElement("span");
    tag.className = extraClass ? "tag " + extraClass : "tag";
    tag.textContent = text;
    tags.appendChild(tag);
  };
  addTag(SOURCE_LABEL_KEYS[p.source]
    ? t(SOURCE_LABEL_KEYS[p.source])
    : p.source || t("settings.plugins.source.builtin"), "tag-source");
  if (p.has_prompt) addTag(t("settings.plugins.hasPrompt"));

  // 依赖未满足时不让开：后端也会拒绝，这里只是别让用户白点一次
  const unmet = p.unmet || [];
  if (unmet.length > 0) {
    addTag(t("settings.plugins.blocked", { names: I18N.list(unmet) }), "tag-blocked");
    // 已经想开的插件要允许关掉，否则初始化失败/依赖未满足时没法取消重试意图。
    input.disabled = !wanted;
    label.title = t("settings.plugins.blockedTitle", { names: I18N.list(unmet) });
    card.classList.add("plugin-card-blocked");
  } else if ((p.requires || []).length > 0) {
    addTag(t("settings.plugins.requires", { names: I18N.list(p.requires) }));
  }
  // 冲突只告警不阻止：能力相抵的代价由用户自己权衡
  const conflicting = p.conflicting || [];
  if (p.enabled && conflicting.length > 0) {
    addTag(t("settings.plugins.conflicts", { names: I18N.list(conflicting) }), "tag-warn");
  }
  // 初始化失败与「用户关的」看起来都是开关没开；这里把它们分开。
  // 已启用但仍有错误，说明最后一次保存的配置没生效，旧配置还在跑。
  if (p.init_error) {
    addTag(p.enabled
      ? t("settings.plugins.configNotApplied")
      : t("settings.plugins.initFailed"), "tag-warn");
  }
  card.appendChild(tags);

  // 工具名不再逐个占一个标签（数量多时会把版面撑乱），改为悬停查看
  const tools = p.tool_names || [];
  if (tools.length > 0) {
    card.title = t("settings.plugins.tools", { names: I18N.list(tools) });
  }

  const desc = document.createElement("div");
  desc.className = "plugin-card-desc";
  desc.textContent = p.description;
  card.appendChild(desc);

  if (p.init_error) {
    const err = document.createElement("div");
    err.className = "plugin-card-error";
    err.textContent = p.init_error;
    card.appendChild(err);
  }

  input.addEventListener("change", async () => {
    const want = input.checked;
    input.disabled = true;
    const seq = ++pluginsLoadSeq;
    try {
      const res = await fetch(withLang("/api/plugins/" + encodeURIComponent(p.name)), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled: want }),
      });
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || "HTTP " + res.status);
      }
      const list = await res.json();
      if (!Array.isArray(list)) throw new Error(t("common.unknownError"));
      if (!renderSettingsPlugins(list, seq)) {
        // 这次 PUT 已成功但界面已被更新的请求接管：不拿旧响应覆盖，
        // 重新拉一次权威清单（语言/配置以当前界面为准）。
        loadSettingsPlugins();
      }
    } catch (e) {
      // 只有本次仍是最新时才回滚旧卡片上的开关；过期卡片可能已不在 DOM。
      if (seq === pluginsLoadSeq) {
        input.checked = !want; // 先回滚；服务端可能仍然保存了「想开」的意图
        input.disabled = false;
      }
      showToast(t("settings.plugins.toggleFailed", { msg: errText(e) }), "error");
      // 初始化失败时 wanted 仍为 true，重新拉一次才能显示成「开 + 初始化失败」，
      // 用户才有机会再关掉、取消下次启动的自动重试。
      loadSettingsPlugins();
    }
  });

  return card;
}

$("#btn-settings").addEventListener("click", openSettings);
$("#btn-settings-back").addEventListener("click", closeSettings);
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  // 弹窗盖在设置页之上，Esc 先关最上层的弹窗
  if (!renameModal.classList.contains("hidden")) closeRenameModal();
  else if (!confirmModal.classList.contains("hidden")) settleConfirm(false);
  else if (!presetModal.classList.contains("hidden")) closePresetModal();
  else if (!providerModal.classList.contains("hidden")) closeProviderModal();
  else if (!modelModal.classList.contains("hidden")) closeModelModal();
  else if (!actionModal.classList.contains("hidden")) closePluginAction();
  else if (!configModal.classList.contains("hidden")) requestClosePluginConfig();
  else if (stateEditModal && !stateEditModal.classList.contains("hidden")) closeStateEdit();
  else if (!settingsView.classList.contains("hidden")) closeSettings();
});

// ---------- 插件操作弹窗 ----------

const actionModal = $("#plugin-action-modal");
const actionTitleEl = $("#plugin-action-title");
const actionImageEl = $("#plugin-action-image");
const actionMessageEl = $("#plugin-action-message");

let actionPollTimer = null;

function renderActionState(st) {
  // 是不是 markdown 由插件声明（见 plugin.ActionState.Markdown），界面不去猜：
  // 绝大多数操作给的是纯文本，拿 markdown 解析它们，正文里的 * 会变强调、
  // 四个空格会变代码块。默认这一支与从前完全一致。
  if (st.markdown) {
    renderMarkdown(actionMessageEl, st.message || "");
  } else {
    actionMessageEl.classList.remove("md-body");
    actionMessageEl.textContent = st.message || "";
  }
  if (st.image) {
    actionImageEl.src = "data:image/png;base64," + st.image;
    actionImageEl.classList.remove("hidden");
  } else {
    actionImageEl.removeAttribute("src");
    actionImageEl.classList.add("hidden");
  }
  actionMessageEl.classList.toggle("action-error", st.status === "error");
}

// 打开系统文件选择器选一个文件；用户取消时返回 null。弹窗本身留在原地不关。
function pickActionFile(accept) {
  return new Promise((resolve) => {
    const input = document.createElement("input");
    input.type = "file";
    if (accept) input.accept = accept;
    input.style.display = "none";
    let settled = false;
    const done = (f) => {
      if (settled) return;
      settled = true;
      input.remove();
      resolve(f || null);
    };
    input.addEventListener("change", () => done(input.files && input.files[0] ? input.files[0] : null));
    input.addEventListener("cancel", () => done(null));
    document.body.appendChild(input);
    input.click();
  });
}

// 触发插件操作并弹出进展窗；长流程由插件在后台推进，这里只轮询展示。
// draft 是配置弹窗里当前填写、尚未保存的值，随请求带给插件，使「测试」类操作
// 能验证还没保存的配置。file 非空表示这是带 Accept 的文件操作，走 multipart 上传。
async function startPluginAction(pluginName, actionDef, draft, trigger, file) {
  if (actionDef.confirm) {
    const ok = await askConfirm({
      title: actionDef.label, message: actionDef.confirm, confirmLabel: t("common.confirm"),
    });
    if (!ok) return;
  }
  actionTitleEl.textContent = pluginName + " · " + actionDef.label;
  renderActionState({ message: t("settings.plugins.actionStarting") });
  actionModal.classList.remove("hidden");
  if (trigger && trigger.isConnected && document.activeElement !== trigger && typeof trigger.focus === "function") {
    trigger.focus({ preventScroll: true });
  }
  pushModalFocus(actionModal);
  const url =
    "/api/plugins/" + encodeURIComponent(pluginName) +
    "/actions/" + encodeURIComponent(actionDef.key);
  try {
    let res;
    if (file) {
      const fd = new FormData();
      fd.append("file", file);
      if (actionDef.token) fd.append("token", actionDef.token);
      res = await fetch(url + "/file", { method: "POST", body: fd });
    } else {
      res = await fetch(url, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        // token 是这个按钮展示时插件给的凭据，原样带回：插件据此核对点的是哪一个
        //（批准的是这一页上显示的那条，而不是别的窗口刷新出来的另一条）
        body: JSON.stringify({ config: draft || {}, token: actionDef.token || "" }),
      });
    }
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || "HTTP " + res.status);
    }
  } catch (e) {
    renderActionState({ status: "error", message: t("settings.plugins.actionStartFailed", { msg: errText(e) }) });
    return;
  }
  // 连不上时不立刻判死：有的操作会把服务重启掉（程序更新就是），那期间这里必然
  // 查不通，但几秒后同一个操作的结果就在新进程里等着被取走。重试的上限按最坏情况
  // 的重启时间给，超过了才当作真的断了。
  let misses = 0;
  let lastMessage = "";
  let lastMarkdown = false;
  const maxMisses = 20; // × 1.5 秒 ≈ 30 秒
  const poll = async () => {
    try {
      const res = await fetch(url);
      if (res.status === 401) {
        // 服务重启会让登录会话失效（令牌只在内存里），远程访问时会走到这里
        renderActionState({ status: "error", message: t("settings.plugins.actionExpired") });
        actionPollTimer = null;
        return;
      }
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || "HTTP " + res.status);
      }
      const st = await res.json();
      misses = 0;
      lastMessage = st.message || "";
      lastMarkdown = !!st.markdown;
      renderActionState(st);
      if (st.status === "done" || st.status === "error") {
        actionPollTimer = null;
        if (st.status === "done") {
          // 操作可能改变按钮文案（如「绑定」变「重新绑定」、「检查更新」变「更新到 vX 并重启」）
          loadSettingsPlugins();
          refreshOpenPluginActions(pluginName);
        }
        return;
      }
    } catch (e) {
      misses += 1;
      if (misses > maxMisses) {
        renderActionState({ status: "error", message: t("settings.plugins.actionPollFailed", { msg: errText(e) }) });
        actionPollTimer = null;
        return;
      }
      // 重新渲染最后一次取到的进展再加一句提示，而不是往上追加——
      // 否则重试二十次就会堆出二十行同样的话
      renderActionState({
        status: "pending",
        markdown: lastMarkdown, // 重连提示不该把已经渲染好的正文打回纯文本
        message: (lastMessage ? lastMessage + "\n\n" : "") + t("settings.plugins.actionRetrying"),
      });
    }
    actionPollTimer = setTimeout(poll, 1500);
  };
  actionPollTimer = setTimeout(poll, 800);
}

// 关闭弹窗只停轮询，不打断插件侧的流程（插件自带超时）
function closePluginAction() {
  actionModal.classList.add("hidden");
  if (actionPollTimer) {
    clearTimeout(actionPollTimer);
    actionPollTimer = null;
  }
  popModalFocus(actionModal);
}

$("#btn-action-close").addEventListener("click", closePluginAction);
$("#btn-action-dismiss").addEventListener("click", closePluginAction);
actionModal.addEventListener("mousedown", (e) => {
  if (e.target === actionModal) closePluginAction();
});

// ---------- 插件配置弹窗 ----------

const gearIconSVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' +
  '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>';

const configModal = $("#plugin-config-modal");
const configTitleEl = $("#plugin-config-title");
const configFormEl = $("#plugin-config-form");
const configErrorEl = $("#plugin-config-error");
const configSaveBtn = $("#btn-config-save");

let configPlugin = null; // 当前编辑的插件状态
let configOpenSeq = 0; // 配置弹窗打开序号
let configOpenId = 0; // 当前弹窗实例；0 表示未打开。旧保存响应只有匹配它才允许动弹窗
const configSavingPlugins = new Set(); // 正在保存配置的插件名：同插件完成后才允许重新打开编辑
let configInitial = null; // 打开弹窗时的落盘字段值快照（configPersistedValues 的 JSON）
let configClosePending = false; // 未保存确认进行中：避免连点重复弹确认
let configInputs = new Map(); // 配置项 key -> 输入元素
// 操作 key -> {btn, desc, action}：操作结束后就地更新文案用。action 是这个按钮此刻对应的
// 那份操作声明，点击时现取——它带着展示凭据（token），文案刷新了而凭据还是旧的，
// 按下去就成了对上一个东西的操作。
let configActionEls = new Map();
let pluginActionRefreshSeq = 0; // 弹窗操作/下拉刷新请求序号：只接受当前弹窗最新一次请求的响应

function openPluginConfig(p) {
  if (configSavingPlugins.has(p.name)) {
    // 保存还在路上时缓存里的 p 是旧配置：重新打开并再保存会发出并发 PUT 互相覆盖。
    showToast(t("settings.plugins.saveInProgress", { name: p.name }));
    return;
  }
  configPlugin = p;
  configOpenId = ++configOpenSeq;
  configInputs = new Map();
  configTitleEl.textContent = t("settings.plugins.configTitle", { name: p.name });
  configFormEl.textContent = "";
  showConfigError("");
  const fields = p.config_fields || [];
  const values = p.config || {};
  for (const f of fields) {
    configFormEl.appendChild(buildConfigField(f, values[f.key]));
  }
  // 插件的操作入口（如扫码绑定）附在配置项之后；点击后转入操作进展弹窗
  configActionEls = new Map();
  for (const a of p.actions || []) {
    const row = document.createElement("div");
    row.className = "plugin-config-action";
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-ghost";
    btn.textContent = a.label;
    // 配置弹窗不关：进展窗盖在它上面，测试完回到原处，填了一半的内容还在。
    // 「测试」类操作正是为「保存之前先验一下」而存在的，关掉就等于要求先保存。
    // 点击时现取这个按钮当前对应的操作声明，不用闭包里捕获的那份：弹窗开着时文案与
    // 凭据会随 refreshOpenPluginActions 一起换新
    const entry = { btn: null, desc: null, action: a };
    btn.addEventListener("click", async () => {
      // 文件类操作先弹系统选文件框，取消就不动；选好再连同表单草稿一起提交
      if (entry.action.accept) {
        const picked = await pickActionFile(entry.action.accept);
        if (!picked) return;
        await startPluginAction(p.name, entry.action, readConfigValues(), btn, picked);
        return;
      }
      await startPluginAction(p.name, entry.action, readConfigValues(), btn);
    });
    row.appendChild(btn);
    const desc = document.createElement("div");
    desc.className = "field-desc";
    desc.textContent = a.description || "";
    desc.classList.toggle("hidden", !a.description);
    row.appendChild(desc);
    entry.btn = btn;
    entry.desc = desc;
    configActionEls.set(a.key, entry);
    configFormEl.appendChild(row);
  }
  // 没有配置项（纯操作入口）时保存与恢复默认没有意义
  const hasFields = fields.length > 0;
  configSaveBtn.classList.toggle("hidden", !hasFields);
  configSaveBtn.disabled = false; // 新弹窗不继承旧请求留下的禁用状态
  $("#btn-config-reset").classList.toggle("hidden", !hasFields);
  configClosePending = false;
  configInitial = JSON.stringify(configPersistedValues()); // 初始快照：关闭前判断有无未保存改动
  configModal.classList.remove("hidden");
  const first = configFormEl.querySelector("input, select, textarea");
  pushModalFocus(configModal, first || undefined, () => pluginCardFocusTarget(p.name));
}

// 操作结束后就地更新配置弹窗里那几个按钮的文案。
//
// 只动按钮，不重建整个表单：表单里可能有填了一半、还没保存的内容，而「操作」正是
// 为「保存之前先验一下」而存在的（见 openPluginConfig 里那条注释）。文案会变是因为
// 插件的状态变了——「检查更新」在查到新版之后就该变成「更新到 vX 并重启」，
// 不然按钮上写的和点下去发生的事就对不上了。
//
// 换文案的同时换掉按钮对应的那份操作声明：它带着展示凭据（批准的是哪一条提议），
// 说明换成了提议 B 而凭据还是 A 的话，B 永远批不了，只能关掉弹窗重开。
async function refreshOpenPluginActions(name) {
  if (!configPlugin || configPlugin.name !== name) return;
  const openId = configOpenId; // 弹窗实例：关掉重开同一插件也不能套用旧响应
  const seq = ++pluginActionRefreshSeq; // 同一次会话里只接受最后发出的那次刷新响应
  try {
    const list = await fetch(withLang("/api/plugins")).then((r) => r.json());
    const fresh = (list || []).find((p) => p.name === name);
    if (!fresh || !configPlugin || configPlugin.name !== name ||
        configOpenId !== openId || seq !== pluginActionRefreshSeq) return;
    configPlugin.actions = fresh.actions || [];
    for (const a of configPlugin.actions) {
      const els = configActionEls.get(a.key);
      if (!els) continue;
      els.action = a;
      els.btn.textContent = a.label;
      els.desc.textContent = a.description || "";
      els.desc.classList.toggle("hidden", !a.description);
    }
    // 操作可能改变了下拉候选（如卸载后已装列表变了）：只刷新选项有变化的 select，
    // 当前选中的值还在新候选里就原样保留，不动其它下拉里的未保存草稿。
    for (const f of fresh.config_fields || []) {
      if (f.type !== "select") continue;
      const input = configInputs.get(f.key);
      if (!input || typeof input.replaceChildren !== "function") continue;
      const opts = f.options || [];
      const prev = input.value;
      const currentOpts = Array.from(input.options || [], (o) => [o.value, o.textContent]);
      const nextOpts = opts.map((o) => [o.value, o.label || o.value]);
      const cf = (configPlugin.config_fields || []).find((x) => x.key === f.key);
      if (cf) cf.options = opts;
      if (JSON.stringify(currentOpts) === JSON.stringify(nextOpts)) continue;
      input.replaceChildren();
      for (const o of opts) {
        const opt = document.createElement("option");
        opt.value = o.value;
        opt.textContent = o.label || o.value;
        input.appendChild(opt);
      }
      if (opts.some((o) => o.value === prev)) {
        input.value = prev;
      } else {
        input.value = f.default === undefined || f.default === null ? "" : String(f.default);
      }
    }
  } catch (e) {
    // 拿不到就维持原样：文案与凭据仍是同一份，按下去要么正是看到的那个，要么插件
    // 认出凭据过期、请用户刷新——不会对一个没看到的东西动手
  }
}

function closePluginConfig() {
  configModal.classList.add("hidden");
  configPlugin = null;
  configOpenId = 0;
  configInitial = null;
  configClosePending = false;
  popModalFocus(configModal);
}

// configIsDirty 按 readConfigValues() 的取值比较表单与打开时的快照：
// 布尔/数字/文本沿用保存时的同一份归一规则，不另造一套比较语义。
// configPersistedValues 只取会落盘的字段：action_only 只是按钮的操作草稿，
// 选一下目标不该让弹窗变成「有未保存改动」。
function configPersistedValues() {
  const all = readConfigValues();
  const out = {};
  for (const f of (configPlugin && configPlugin.config_fields) || []) {
    if (!f.action_only) out[f.key] = all[f.key];
  }
  return out;
}

function configIsDirty() {
  if (!configPlugin || configInitial === null) return false;
  return JSON.stringify(configPersistedValues()) !== configInitial;
}

// 用户主动关闭（取消 / 右上角 / 点遮罩 / Esc）时若有未保存改动先确认；
// 取消确认就保持弹窗打开，保存成功走 closePluginConfig 不弹确认。
async function requestClosePluginConfig() {
  if (!configPlugin || configClosePending) return;
  if (!configIsDirty()) {
    closePluginConfig();
    return;
  }
  const token = configOpenId;
  configClosePending = true;
  try {
    const ok = await askConfirm({
      title: t("settings.plugins.discardTitle"),
      message: t("settings.plugins.discardConfirm"),
      confirmLabel: t("settings.plugins.discardAction"),
    });
    if (ok && configOpenId === token) closePluginConfig();
  } finally {
    if (configOpenId === token) configClosePending = false;
  }
}

// buildConfigField 按字段声明生成一行表单项，并登记其输入元素
function buildConfigField(f, value) {
  const wrap = document.createElement("div");
  wrap.className = "field";

  const label = document.createElement("span");
  label.className = "field-label";
  label.textContent = f.label || f.key;

  let el;
  if (f.type === "bool") {
    el = document.createElement("input");
    el.type = "checkbox";
    const sw = document.createElement("label");
    sw.className = "switch";
    const slider = document.createElement("span");
    slider.className = "slider";
    sw.append(el, slider);
    const row = document.createElement("div");
    row.className = "field-row";
    row.append(label, sw);
    wrap.appendChild(row);
  } else if (f.type === "select") {
    el = document.createElement("select");
    for (const o of f.options || []) {
      const opt = document.createElement("option");
      opt.value = o.value;
      opt.textContent = o.label || o.value;
      el.appendChild(opt);
    }
    wrap.append(label, el);
  } else if (f.type === "text") {
    el = document.createElement("textarea");
    el.rows = 5; // 够看清几行就行，太高会把配置弹窗撑得要滚动
    el.spellcheck = false;
    wrap.append(label, el);
  } else {
    el = document.createElement("input");
    if (f.type === "int") {
      el.type = "number";
      el.step = "1";
      if (f.min !== undefined) el.min = f.min;
      if (f.max !== undefined) el.max = f.max;
    } else {
      el.type = "text";
    }
    wrap.append(label, wrapNumberInput(el));
  }

  setFieldValue(f, el, value === undefined ? f.default : value);
  configInputs.set(f.key, el);

  const descText = [f.description, rangeHint(f)].filter(Boolean).join(" ");
  if (descText) {
    const desc = document.createElement("div");
    desc.className = "field-desc";
    desc.textContent = descText;
    wrap.appendChild(desc);
  }
  return wrap;
}

function rangeHint(f) {
  if (f.type !== "int") return "";
  if (f.min !== undefined && f.max !== undefined) return t("settings.plugins.range", { min: f.min, max: f.max });
  if (f.min !== undefined) return t("settings.plugins.min", { min: f.min });
  if (f.max !== undefined) return t("settings.plugins.max", { max: f.max });
  return "";
}

function setFieldValue(f, el, v) {
  if (f.type === "bool") el.checked = Boolean(v);
  else el.value = v === undefined || v === null ? "" : String(v);
}

// readConfigValues 收集表单值；数值以字符串提交，由服务端统一校验并给出中文提示。
// 多行文本不做 trim：首尾的空行也是用户排版的一部分，服务端只统一换行符。
function readConfigValues() {
  const out = {};
  for (const f of configPlugin.config_fields || []) {
    const el = configInputs.get(f.key);
    if (!el) continue;
    if (f.type === "bool") out[f.key] = el.checked;
    else if (f.type === "text") out[f.key] = el.value;
    else out[f.key] = el.value.trim();
  }
  return out;
}

function showConfigError(msg) {
  configErrorEl.textContent = msg;
  configErrorEl.classList.toggle("hidden", !msg);
}

async function savePluginConfig() {
  if (!configPlugin) return;
  const name = configPlugin.name;
  // 同插件已有保存请求在途：连点/回车/旧弹窗都不能再发第二份并发 PUT。
  if (configSavingPlugins.has(name)) return;
  const token = configOpenId;
  const stillOpen = () => configOpenId === token && !!configPlugin && configPlugin.name === name;
  configSavingPlugins.add(name);
  configSaveBtn.disabled = true;
  const seq = ++pluginsLoadSeq;
  try {
    const res = await fetch(withLang("/api/plugins/" + encodeURIComponent(name) + "/config"), {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ config: readConfigValues() }),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || "HTTP " + res.status);
    }
    const list = await res.json();
    if (!Array.isArray(list)) throw new Error(t("common.unknownError"));
    if (!renderSettingsPlugins(list, seq)) {
      // 配置已保存但响应过期：拉当前语言/状态的权威清单；只有原弹窗还开着才关闭。
      loadSettingsPlugins();
      if (stillOpen()) closePluginConfig();
      return;
    }
    if (stillOpen()) closePluginConfig();
  } catch (e) {
    const msg = t("settings.plugins.saveFailed", { msg: errText(e) });
    // 旧弹窗的保存失败不能把错误写进后来打开的弹窗，也不能动它的保存按钮。
    if (stillOpen()) showConfigError(msg);
    showToast(msg, "error");
    // 保存占用过清单序号：被顶掉的加载请求不会回来清加载态，失败时重拉权威清单。
    if (seq === pluginsLoadSeq) loadSettingsPlugins();
  } finally {
    configSavingPlugins.delete(name);
    // 只有仍是同一个弹窗才恢复按钮；新弹窗的按钮状态归新弹窗自己的请求。
    if (configOpenId === token) configSaveBtn.disabled = false;
  }
}

$("#btn-config-save").addEventListener("click", savePluginConfig);
$("#btn-config-cancel").addEventListener("click", requestClosePluginConfig);
$("#btn-config-close").addEventListener("click", requestClosePluginConfig);
$("#btn-config-reset").addEventListener("click", () => {
  if (!configPlugin) return;
  for (const f of configPlugin.config_fields || []) {
    setFieldValue(f, configInputs.get(f.key), f.default);
  }
  showConfigError("");
});
configFormEl.addEventListener("submit", (e) => {
  e.preventDefault(); // 回车提交等同点击保存
  savePluginConfig();
});
configModal.addEventListener("mousedown", (e) => {
  if (e.target === configModal) requestClosePluginConfig(); // 点击遮罩关闭（未保存先确认）
});

// ---------- 模型配置 ----------

const pencilIconSVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' +
  '<path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4z"/></svg>';
const trashIconSVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' +
  '<polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/>' +
  '<path d="M10 11v6"/><path d="M14 11v6"/><path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2"/></svg>';

const modelsEl = $("#settings-models");
const modelsErrorEl = $("#models-error");
const modelsCurrentEl = $("#models-current");

let modelsDoc = null;
let modelsWriting = false;
let modelsReadSeq = 0;
let modelsSynced = false;

function lockModelControls(locked) {
  // 整个操作区包含可点击的行和表单，不能只禁用下拉框。
  for (const el of document.querySelectorAll(
    ".models-toolbar, #settings-models, #fallback-section, #routing-section, #btn-model, #model-menu, #btn-model-save, #btn-provider-save, #btn-provider-test"
  )) el.inert = locked;
}

async function requestModels(url, options) {
  const res = await fetch(withLang(url), options);
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || "HTTP " + res.status);
  }
  return res.json();
}

async function loadModels() {
  if (modelsWriting) return;
  const seq = ++modelsReadSeq;
  lockModelControls(true);
  if (!modelsDoc) modelsEl.textContent = t("common.loading");
  try {
    const doc = await requestModels("/api/models");
    if (seq === modelsReadSeq) renderModels(doc);
  } catch (e) {
    if (seq === modelsReadSeq) markModelsUnavailable(e);
  } finally {
    if (seq === modelsReadSeq) lockModelControls(!modelsSynced);
  }
}

function markModelsUnavailable(e) {
  modelsSynced = false;
  modelLabel.textContent = t("chat.modelUnavailable");
  modelsEl.textContent = t("models.loadFailed", { msg: errText(e) });
}

function showModelsError(msg) {
  modelsErrorEl.textContent = msg;
  modelsErrorEl.classList.toggle("hidden", !msg);
}

// 提交整档配置：api_key 一律留空表示不修改，需要改的由调用方填上。
// ref 必须原样带回：旧配置里可能有只差大小写的两家提供商，改名保存时服务端靠它
// 找到被编辑的那一条并沿用密钥；没有 ref 会退化成按名字匹配，两家的密钥可能对调。
function payloadFromDoc(baseRevision = modelsDoc.revision) {
  return {
    base_revision: baseRevision || "",
    providers: modelsDoc.providers.map((p) => ({
      ref: p.ref || "",
      name: p.name,
      type: p.type,
      base_url: p.base_url,
      api_key: "",
      thinking_dialect: p.thinking_dialect || "",
      protocol: p.protocol || "",
      // 三态原样带回：null 表示「未设置」，与「明确关过」不同
      prompt_cache: typeof p.prompt_cache === "boolean" ? p.prompt_cache : null,
      models: p.models,
    })),
    current: { ...modelsDoc.current },
    helper: modelsDoc.helper,
    background: modelsDoc.background,
    fallbacks: modelsDoc.fallbacks || [],
  };
}

async function putModels(payload, url = "/api/models") {
  // 禁止排队重放基于旧快照组装的整档请求，包括表单回车提交。
  if (modelsWriting || !modelsSynced) throw new Error(t("models.writeUnavailable"));
  modelsWriting = true;
  ++modelsReadSeq; // 写入前发出的 GET 即使晚到也不能覆盖新视图。
  lockModelControls(true);
  const lang = I18N.lang;
  try {
    const doc = await requestModels(url, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    renderModels(lang === I18N.lang ? doc : await requestModels("/api/models"));
  } catch (e) {
    // 保存可能已落盘，只有热应用失败。重读完成前保持互斥，随后由调用处显示原错误。
    try {
      renderModels(await requestModels("/api/models"));
    } catch (reloadError) {
      markModelsUnavailable(reloadError);
    }
    throw e;
  } finally {
    modelsWriting = false;
    lockModelControls(!modelsSynced);
  }
}

function typeLabel(value) {
  const t = (modelsDoc.types || []).find((x) => x.value === value);
  return t ? t.label : value;
}

function renderModels(doc) {
  modelsDoc = doc;
  modelsSynced = true;
  renderModelLabel();
  showModelsError("");
  modelsEl.textContent = "";

  const cur = doc.current || {};
  modelsCurrentEl.textContent = "";
  modelsCurrentEl.append(t("models.current"));
  const b = document.createElement("b");
  const curProvider = doc.providers.find((p) => p.name === cur.provider);
  const curModel = curProvider && (curProvider.models || []).find((m) => m.id === cur.model);
  b.textContent = cur.provider
    ? cur.provider + " / " + ((curModel && curModel.name) || cur.model || "—")
    : t("models.currentNone");
  modelsCurrentEl.appendChild(b);

  for (const p of doc.providers) {
    modelsEl.appendChild(buildProviderCard(p));
  }
  renderFallbacks(doc);
  renderRouting(doc);
}

// ---------- 备用模型链 ----------

function fallbackKey(sel) {
  return (sel.provider || "") + "\u0000" + (sel.model || "");
}

function fallbackProviderHasModels(p) {
  return (p.models || []).length > 0;
}

// 与后端 modelcfg.RequiresKey 同一判据：本机地址不要求密钥，其余提供商必须已经配置。
function fallbackLocalURL(baseURL) {
  try {
    const host = new URL(baseURL).hostname.toLowerCase();
    return host === "localhost" || host === "127.0.0.1" || host === "::1" || host === "[::1]" || host === "0.0.0.0";
  } catch {
    return false;
  }
}

function fallbackProviderUsable(p) {
  return fallbackProviderHasModels(p) && (!!p.has_api_key || fallbackLocalURL(p.base_url));
}

function fillFallbackModels(providerName, select, selected) {
  select.textContent = "";
  const p = (modelsDoc.providers || []).find((x) => x.name === providerName);
  const models = (p && p.models) || [];
  for (const m of models) {
    const opt = document.createElement("option");
    opt.value = m.id;
    opt.textContent = m.name || m.id;
    select.appendChild(opt);
  }
  select.value = selected || (models[0] ? models[0].id : "");
}

const modelRoles = ["helper", "background"];

function renderRouting(doc) {
  const list = $("#routing-list");
  list.replaceChildren();
  const error = $("#routing-error");
  error.classList.add("hidden");
  for (const role of modelRoles) {
    const sel = doc[role];
    const row = document.createElement("div");
    row.className = "fallback-row routing-row";
    const label = document.createElement("label");
    label.className = "routing-label";
    label.textContent = t(role === "helper" ? "models.helper" : "models.background");
    const provider = document.createElement("select");
    const model = document.createElement("select");
    label.htmlFor = provider.id = role + "-provider";
    model.id = role + "-model";
    provider.title = t("models.fallbackProvider");
    model.title = t("models.fallbackModel");
    model.setAttribute("aria-label", label.textContent);
    provider.add(new Option(t("models.followPrimary"), ""));
    for (const p of doc.providers) {
      if (fallbackProviderUsable(p)) provider.add(new Option(p.name, p.name));
    }
    provider.value = sel?.provider || "";
    fillFallbackModels(provider.value, model, sel?.model);
    model.disabled = !provider.value;
    const save = async () => {
      const payload = payloadFromDoc();
      payload[role] = provider.value ? { provider: provider.value, model: model.value } : null;
      error.classList.add("hidden");
      try {
        await putModels(payload);
      } catch (e) {
        error.textContent = t("models.routingSaveFailed", { msg: e.message });
        error.classList.remove("hidden");
      }
    };
    provider.onchange = () => {
      fillFallbackModels(provider.value, model, "");
      save();
    };
    model.onchange = save;
    row.append(label, provider, model);
    list.appendChild(row);
  }
}

// 备用链和两个可选槽位都引用同一份提供商与模型列表。
function mapModelReferences(payload, update) {
  payload.fallbacks = payload.fallbacks.map(update).filter(Boolean);
  for (const role of modelRoles) {
    if (payload[role]) payload[role] = update(payload[role]);
  }
}

function fallbackButton(label, title, onClick, disabled) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "btn-icon btn-square";
  btn.textContent = label;
  btn.title = title;
  btn.setAttribute("aria-label", title);
  btn.disabled = !!disabled;
  btn.addEventListener("click", onClick);
  return btn;
}

function renderFallbacks(doc) {
  const list = $("#fallback-list");
  if (!list) return;
  list.textContent = "";
  const fallbacks = doc.fallbacks || [];
  if (fallbacks.length === 0) {
    const empty = document.createElement("div");
    empty.className = "fallback-empty";
    empty.textContent = t("models.fallbackEmpty");
    list.appendChild(empty);
    return;
  }
  fallbacks.forEach((sel, i) => list.appendChild(buildFallbackRow(doc, sel, i, fallbacks.length)));
}

function buildFallbackRow(doc, sel, index, total) {
  const row = document.createElement("div");
  row.className = "fallback-row";

  const order = document.createElement("span");
  order.className = "fallback-index";
  order.textContent = String(index + 1);
  row.appendChild(order);

  const providerSelect = document.createElement("select");
  providerSelect.title = t("models.fallbackProvider");
  for (const p of doc.providers || []) {
    if (!fallbackProviderUsable(p)) continue;
    const opt = document.createElement("option");
    opt.value = p.name;
    opt.textContent = p.name;
    providerSelect.appendChild(opt);
  }
  const provider = sel.provider || (providerSelect.options[0] && providerSelect.options[0].value) || "";
  providerSelect.value = provider;

  const modelSelect = document.createElement("select");
  modelSelect.title = t("models.fallbackModel");
  fillFallbackModels(provider, modelSelect, sel.model);

  providerSelect.addEventListener("change", () => {
    fillFallbackModels(providerSelect.value, modelSelect, "");
    updateFallback(index, providerSelect.value, modelSelect.value);
  });
  modelSelect.addEventListener("change", () => {
    updateFallback(index, providerSelect.value, modelSelect.value);
  });
  row.append(providerSelect, modelSelect);

  const actions = document.createElement("div");
  actions.className = "fallback-actions";
  actions.append(
    fallbackButton("↑", t("models.fallbackUp"), () => moveFallback(index, -1), index === 0),
    fallbackButton("↓", t("models.fallbackDown"), () => moveFallback(index, 1), index === total - 1),
    fallbackButton("×", t("models.fallbackRemove"), () => removeFallback(index)),
  );
  row.appendChild(actions);
  return row;
}

function updateFallback(index, provider, model) {
  if (!provider || !model) return;
  const next = (modelsDoc.fallbacks || []).slice();
  next[index] = { provider, model };
  saveFallbacks(next);
}

function moveFallback(index, delta) {
  const next = (modelsDoc.fallbacks || []).slice();
  const to = index + delta;
  if (to < 0 || to >= next.length) return;
  [next[index], next[to]] = [next[to], next[index]];
  saveFallbacks(next);
}

function removeFallback(index) {
  const next = (modelsDoc.fallbacks || []).slice();
  next.splice(index, 1);
  saveFallbacks(next);
}

function addFallback() {
  if (!modelsDoc) return;
  const used = new Set([fallbackKey(modelsDoc.current || {})]);
  for (const sel of modelsDoc.fallbacks || []) used.add(fallbackKey(sel));
  let usable = false;
  for (const p of modelsDoc.providers || []) {
    if (!fallbackProviderUsable(p)) continue;
    usable = true;
    for (const m of p.models || []) {
      const sel = { provider: p.name, model: m.id };
      if (!used.has(fallbackKey(sel))) {
        saveFallbacks([...(modelsDoc.fallbacks || []), sel]);
        return;
      }
    }
  }
  showModelsError(t(usable ? "models.fallbackNoMore" : "models.fallbackNoUsable"));
}

async function saveFallbacks(fallbacks) {
  const payload = payloadFromDoc();
  payload.fallbacks = fallbacks;
  showModelsError("");
  try {
    await putModels(payload);
  } catch (e) {
    const msg = t("models.fallbacksSaveFailed", { msg: errText(e) });
    showModelsError(msg);
    showToast(msg, "error");
  }
}

// providerCardFocusTarget 在模型列表重渲染后按提供商名找回新的编辑按钮；
// 找不到就落到「添加提供商」这个不随列表重建的入口。
function providerCardFocusTarget(name) {
  const cards = [...document.querySelectorAll("#settings-models .provider-card")];
  if (name) {
    const card = cards.find((c) => c.dataset.providerName === name);
    const edit = card && card.querySelector(".provider-actions .btn-gear");
    if (edit) return edit;
  }
  return $("#btn-add-provider");
}

function buildProviderCard(p) {
  const card = document.createElement("div");
  card.className = "provider-card";
  card.dataset.providerName = p.name;
  if (modelsDoc.current.provider === p.name) card.classList.add("active");

  const head = document.createElement("div");
  head.className = "provider-head";
  const name = document.createElement("span");
  name.className = "provider-name";
  name.textContent = p.name;
  head.append(name, tagEl(typeLabel(p.type)));
  if (p.source === "config") head.appendChild(tagEl(t("models.fromConfig")));

  const actions = document.createElement("div");
  actions.className = "provider-actions";
  actions.append(
    iconButton(gearIconSVG, t("models.editProvider"), () => openProviderModal(p.name)),
    iconButton(trashIconSVG, t("models.deleteProvider"), () => deleteProvider(p.name), "btn-icon-danger"),
  );
  head.appendChild(actions);
  card.appendChild(head);

  const meta = document.createElement("div");
  meta.className = "provider-meta";
  meta.textContent = p.has_api_key
    ? t("models.metaWithKey", { url: p.base_url, masked: p.api_key_masked })
    : t("models.metaNoKey", { url: p.base_url });
  card.appendChild(meta);

  const list = document.createElement("div");
  list.className = "model-list";
  for (const m of p.models || []) list.appendChild(buildModelRow(p, m));
  if ((p.models || []).length === 0) {
    const empty = document.createElement("div");
    empty.className = "model-empty";
    empty.textContent = t("models.empty");
    list.appendChild(empty);
  }
  const add = document.createElement("button");
  add.type = "button";
  add.className = "btn-link";
  add.textContent = t("models.addModel");
  add.addEventListener("click", () => openModelModal(p.name, null));
  list.appendChild(add);
  card.appendChild(list);
  return card;
}

// trimPrice 把单价显示成紧凑的样子：最多四位小数，去掉无意义的零（2 而不是 2.0000）。
function trimPrice(v) {
  const n = Number(v);
  if (!Number.isFinite(n)) return "0";
  return String(Number(n.toFixed(4)));
}

// modelRowFocusTarget 在重渲染后按提供商与模型 ID 找回那一行的编辑按钮，
// 再退到该提供商的「添加模型」链接、提供商编辑按钮。
function modelRowFocusTarget(provider, id) {
  const cards = [...document.querySelectorAll("#settings-models .provider-card")];
  const card = cards.find((c) => c.dataset.providerName === provider) || null;
  if (card && id) {
    const row = [...card.querySelectorAll(".model-row")].find((r) => r.dataset.modelId === id);
    const edit = row && row.querySelector(".model-row-actions .btn-gear");
    if (edit) return edit;
  }
  if (card) {
    const addModel = card.querySelector(".model-list .btn-link");
    if (addModel) return addModel;
    const editProvider = card.querySelector(".provider-actions .btn-gear");
    if (editProvider) return editProvider;
  }
  return $("#btn-add-provider");
}

function buildModelRow(p, m) {
  const row = document.createElement("div");
  row.className = "model-row";
  row.dataset.modelId = m.id;
  const active = modelsDoc.current.provider === p.name && modelsDoc.current.model === m.id;
  if (active) row.classList.add("active");
  row.title = active ? t("models.inUse") : t("models.switchTo");

  const radio = document.createElement("span");
  radio.className = "model-radio";
  const name = document.createElement("span");
  name.className = "model-name";
  name.textContent = m.name || m.id;
  row.append(radio, name);
  // 模型名旁只标币种与输入价：一眼看出这个模型有没有算钱、按哪国货币算。
  if (m.price && m.price.currency) {
    const priceTag = document.createElement("span");
    priceTag.className = "model-price-tag";
    priceTag.textContent = m.price.currency + " " + trimPrice(m.price.input);
    priceTag.title = t("model.price.badgeTitle", {
      currency: m.price.currency,
      input: trimPrice(m.price.input),
      output: trimPrice(m.price.output),
    });
    row.appendChild(priceTag);
  }
  if (m.name) {
    const id = document.createElement("span");
    id.className = "model-id";
    id.textContent = m.id;
    row.appendChild(id);
  }

  const actions = document.createElement("div");
  actions.className = "model-row-actions";
  actions.append(
    iconButton(pencilIconSVG, t("models.editModel"), (e) => { e.stopPropagation(); openModelModal(p.name, m.id); }),
    iconButton(trashIconSVG, t("models.deleteModel"), (e) => { e.stopPropagation(); deleteModel(p.name, m.id); }, "btn-icon-danger"),
  );
  row.appendChild(actions);

  row.addEventListener("click", () => switchModel(p.name, m.id));
  return row;
}

function tagEl(text) {
  const el = document.createElement("span");
  el.className = "tag";
  el.textContent = text;
  return el;
}

function iconButton(svg, title, onClick, extraClass) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "btn-icon btn-square btn-gear" + (extraClass ? " " + extraClass : "");
  btn.title = title;
  btn.setAttribute("aria-label", title);
  btn.innerHTML = svg;
  btn.addEventListener("click", onClick);
  return btn;
}

async function switchModel(provider, model) {
  if (modelsDoc.current.provider === provider && modelsDoc.current.model === model) return;
  showModelsError("");
  try {
    await putModels({ provider, model }, "/api/models/current");
  } catch (e) {
    const msg = t("models.switchFailed", { msg: errText(e) });
    showModelsError(msg);
    showToast(msg, "error");
  }
}

async function deleteProvider(name) {
  // 服务端已将 current.provider 解析为实际条目名，旧配置中的大小写变体是不同条目。
  if (modelsDoc.current.provider === name) {
    showModelsError(t("models.providerInUse", { name }));
    return;
  }
  if (!confirm(t("models.deleteProviderConfirm", { name }))) return;
  const payload = payloadFromDoc();
  payload.providers = payload.providers.filter((p) => p.name !== name);
  mapModelReferences(payload, (sel) => sel.provider === name ? null : sel);
  showModelsError("");
  try {
    await putModels(payload);
  } catch (e) {
    const msg = t("models.deleteFailed", { msg: errText(e) });
    showModelsError(msg);
    showToast(msg, "error");
  }
}

async function deleteModel(provider, id) {
  if (!confirm(t("models.deleteModelConfirm", { id }))) return;
  const payload = payloadFromDoc();
  const p = payload.providers.find((x) => x.name === provider);
  p.models = (p.models || []).filter((m) => m.id !== id);
  mapModelReferences(payload, (sel) =>
    sel.provider === provider && sel.model === id ? null : sel,
  );
  showModelsError("");
  try {
    await putModels(payload);
  } catch (e) {
    const msg = t("models.deleteFailed", { msg: errText(e) });
    showModelsError(msg);
    showToast(msg, "error");
  }
}

// ---------- 提供商弹窗 ----------

const providerModal = $("#provider-modal");
const providerForm = $("#provider-form");
const providerErrorEl = $("#provider-error");
const providerTitleEl = $("#provider-modal-title");
let providerEditing = null; // 正在编辑的提供商名，null 表示新增
let providerEditingRef = ""; // 正在编辑的条目在当前视图里的 ref：测试连接时带回，服务端据此沿用这一条的密钥
let providerInputs = {};
let providerTestSeq = 0;
// 冲突后列表会刷新，但弹窗里的字段仍来自打开时的版本。
let providerEditorBaseRev = "";

// ---------- 嵌入服务 ----------
// 默认关闭。启用后，记忆正文与每轮的用户输入会发给所选的服务——这个决定必须看得见，
// 所以开关旁边写着直白的说明；保存与测试分开，先测通再打开。

const embeddingFormEl = $("#embedding-form");
const embeddingErrorEl = $("#embedding-error");
const embeddingStatusEl = $("#embedding-status");
let embeddingInputs = null;

async function loadEmbedding() {
  try {
    const res = await fetch(withLang("/api/embedding"));
    if (!res.ok) throw new Error("HTTP " + res.status);
    renderEmbedding(await res.json());
  } catch (e) {
    showEmbeddingMsg(t("embedding.loadFailed", { msg: errText(e) }));
  }
}

// kind：error（默认，红）/ info（进行中，蓝）/ ok（成功，绿）
function showEmbeddingMsg(msg, kind) {
  embeddingErrorEl.textContent = msg;
  embeddingErrorEl.classList.toggle("hidden", !msg);
  embeddingErrorEl.classList.toggle("is-info", kind === "info");
  embeddingErrorEl.classList.toggle("is-ok", kind === "ok");
}

function renderEmbedding(doc) {
  showEmbeddingMsg("");
  embeddingStatusEl.textContent = doc.enabled ? t("embedding.on") : t("embedding.off");
  embeddingStatusEl.classList.toggle("is-on", !!doc.enabled);
  embeddingFormEl.textContent = "";

  const enabled = switchInput(doc.enabled);

  const presetSelect = document.createElement("select");
  const pick = document.createElement("option");
  pick.value = "";
  pick.textContent = t("embedding.presetPick");
  presetSelect.appendChild(pick);
  for (const preset of doc.presets || []) {
    const opt = document.createElement("option");
    opt.value = preset.key;
    opt.textContent = preset.name + " · " + preset.model;
    presetSelect.appendChild(opt);
  }

  const typeSelect = document.createElement("select");
  for (const ty of doc.types || []) {
    const opt = document.createElement("option");
    opt.value = ty.value;
    opt.textContent = ty.label;
    typeSelect.appendChild(opt);
  }
  typeSelect.value = doc.type || ((doc.types || [])[0] || {}).value || "";
  const urlInput = textInput(doc.base_url);
  const keyInput = textInput("");
  keyInput.type = "password";
  keyInput.placeholder = doc.has_api_key
    ? t("provider.apiKeyPlaceholder", { masked: doc.api_key_masked })
    : "";
  const modelInput = textInput(doc.model);
  const dimInput = numberInput(doc.dimensions || "", t("embedding.dimensionsDefault"), { min: 0, max: 8192 });

  // 预置只是填表单：挑一条把接口、地址与模型填上，密钥与维度仍由用户自己决定
  presetSelect.addEventListener("change", () => {
    const preset = (doc.presets || []).find((x) => x.key === presetSelect.value);
    if (!preset) return;
    typeSelect.value = preset.type;
    urlInput.value = preset.base_url;
    modelInput.value = preset.model;
    dimInput.value = "";
  });

  embeddingInputs = {
    enabled: enabled.input, type: typeSelect, base_url: urlInput,
    api_key: keyInput, model: modelInput, dimensions: dimInput,
  };
  embeddingFormEl.append(
    fieldEl(t("embedding.enable"), enabled.wrap, t("embedding.enableDesc")),
    fieldEl(t("embedding.preset"), presetSelect),
    fieldEl(t("embedding.type"), typeSelect, t("embedding.typeDesc")),
    fieldEl(t("embedding.baseUrl"), urlInput, t("embedding.baseUrlDesc")),
    fieldEl(t("embedding.apiKey"), keyInput, t("embedding.apiKeyDesc")),
    fieldEl(t("embedding.model"), modelInput, t("embedding.modelDesc")),
    fieldEl(t("embedding.dimensions"), dimInput, t("embedding.dimensionsDesc")),
  );
}

function embeddingPayload() {
  const dims = parseInt(embeddingInputs.dimensions.value, 10);
  return {
    enabled: embeddingInputs.enabled.checked,
    type: embeddingInputs.type.value,
    base_url: embeddingInputs.base_url.value.trim(),
    api_key: embeddingInputs.api_key.value.trim(),
    model: embeddingInputs.model.value.trim(),
    dimensions: Number.isFinite(dims) && dims > 0 ? dims : 0,
  };
}

async function embeddingRequest(method, url, body) {
  const res = await fetch(withLang(url), {
    method,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || "HTTP " + res.status);
  }
  return res.json();
}

async function saveEmbedding() {
  if (!embeddingInputs) return;
  const saveBtn = $("#btn-embedding-save");
  saveBtn.disabled = true;
  try {
    renderEmbedding(await embeddingRequest("PUT", "/api/embedding", embeddingPayload()));
    showEmbeddingMsg(t("embedding.saved"), "ok");
  } catch (e) {
    const msg = t("embedding.saveFailed", { msg: errText(e) });
    showEmbeddingMsg(msg);
    showToast(msg, "error");
  } finally {
    saveBtn.disabled = false;
  }
}

async function testEmbedding() {
  if (!embeddingInputs) return;
  const testBtn = $("#btn-embedding-test");
  showEmbeddingMsg(t("provider.testing"), "info");
  testBtn.disabled = true;
  try {
    const out = await embeddingRequest("POST", "/api/embedding/test", embeddingPayload());
    showEmbeddingMsg(t("embedding.testOk", { dimensions: out.dimensions }), "ok");
  } catch (e) {
    showEmbeddingMsg(errText(e));
  } finally {
    testBtn.disabled = false;
  }
}

// ---------- 语音服务（TTS / ASR） ----------
// 与嵌入服务一样独立于聊天模型保存，保存即生效。两组密钥框都只显示掩码，
// 留空提交时由服务端在地址未变的前提下沿用旧密钥。

const speechFormEl = $("#speech-form");
const speechErrorEl = $("#speech-error");
const speechStatusEl = $("#speech-status");
let speechInputs = null;
let speechBusy = { save: false, tts: false, asr: false };
let speechPreviewURL = "";

async function loadSpeech() {
  try {
    const res = await fetch(withLang("/api/speech"));
    if (!res.ok) throw new Error("HTTP " + res.status);
    renderSpeech(await res.json());
  } catch (e) {
    showSpeechMsg(t("speech.loadFailed", { msg: errText(e) }));
  }
}

function showSpeechMsg(msg, kind) {
  if (!speechErrorEl) return;
  speechErrorEl.textContent = msg;
  speechErrorEl.classList.toggle("hidden", !msg);
  speechErrorEl.classList.toggle("is-info", kind === "info");
  speechErrorEl.classList.toggle("is-ok", kind === "ok");
}

function speechTypeSelect(doc, current, listKey) {
  const sel = document.createElement("select");
  const types = (listKey && doc[listKey]) || doc.types || [];
  for (const ty of types) {
    const opt = document.createElement("option");
    opt.value = ty.value;
    opt.textContent = ty.label;
    sel.appendChild(opt);
  }
  sel.value = current || (types[0] || {}).value || "openai_compat";
  return sel;
}

function isRetiringOpenAITTSModel(model) {
  const m = (model || "").trim().toLowerCase();
  return m === "tts-1" || m === "tts-1-hd" || m === "gpt-4o-mini-tts" ||
    /^gpt-4o-mini-tts-\d{4}-\d{2}-\d{2}$/.test(m);
}

function speechSecretInput(hasKey, masked) {
  const input = textInput("");
  input.type = "password";
  input.placeholder = hasKey ? t("provider.apiKeyPlaceholder", { masked }) : "";
  return input;
}

function speechGroupBox(title, enabled, fields) {
  const box = document.createElement("div");
  box.className = "speech-group";
  const head = document.createElement("div");
  head.className = "speech-group-head";
  const name = document.createElement("span");
  name.textContent = title;
  const status = document.createElement("span");
  status.className = "embedding-status" + (enabled ? " is-on" : "");
  status.textContent = enabled ? t("embedding.on") : t("embedding.off");
  head.append(name, status);
  box.appendChild(head);
  for (const f of fields) box.appendChild(f);
  return box;
}

function renderSpeech(doc) {
  showSpeechMsg("");
  const ttsDoc = doc.tts || {};
  const asrDoc = doc.asr || {};
  const anyOn = !!(ttsDoc.enabled || asrDoc.enabled);
  speechStatusEl.textContent = anyOn ? t("embedding.on") : t("embedding.off");
  speechStatusEl.classList.toggle("is-on", anyOn);
  speechFormEl.textContent = "";

  const ttsEnabled = switchInput(ttsDoc.enabled);
  const ttsType = speechTypeSelect(doc, ttsDoc.type, "tts_types");
  const ttsURL = textInput(ttsDoc.base_url);
  const ttsKey = speechSecretInput(ttsDoc.has_api_key, ttsDoc.api_key_masked);
  const ttsModel = textInput(ttsDoc.model);
  const ttsVoice = textInput(ttsDoc.voice);
  const ttsTypeNote = document.createElement("div");
  ttsTypeNote.className = "field-desc";
  const syncTTSNote = () => {
    ttsTypeNote.textContent = t(ttsType.value === "openai_chat_audio" ? "speech.chatAudioNote" : "speech.ttsCompatNote");
  };
  // 本表单内各接口类型各存一份未保存草稿：来回切换只恢复各自草稿，不冲掉第三方自定义模型。
  // 只在本次渲染的闭包里存活；保存或重新加载后 renderSpeech 重建表单，自然回到已保存状态。
  const typeDrafts = {};
  let lastTtsType = ttsType.value;
  ttsType.addEventListener("change", () => {
    typeDrafts[lastTtsType] = {
      base_url: ttsURL.value, api_key: ttsKey.value, model: ttsModel.value, voice: ttsVoice.value,
    };
    const nextType = ttsType.value;
    const draft = typeDrafts[nextType];
    if (draft) {
      ttsURL.value = draft.base_url;
      ttsKey.value = draft.api_key;
      ttsModel.value = draft.model;
      ttsVoice.value = draft.voice;
    } else if (nextType === "openai_chat_audio") {
      if (!ttsURL.value.trim()) ttsURL.value = "https://api.openai.com/v1";
      if (!ttsModel.value.trim() || isRetiringOpenAITTSModel(ttsModel.value)) ttsModel.value = "gpt-audio-1.5";
      if (!ttsVoice.value.trim()) ttsVoice.value = "alloy";
    }
    lastTtsType = nextType;
    syncTTSNote();
  });
  syncTTSNote();
  const ttsSample = textInput("");
  ttsSample.placeholder = t("speech.ttsTestTextPlaceholder");
  const ttsTestBtn = document.createElement("button");
  ttsTestBtn.type = "button";
  ttsTestBtn.className = "btn-ghost";
  ttsTestBtn.textContent = t("speech.ttsTest");
  const ttsResult = document.createElement("div");
  ttsResult.className = "speech-test-result";
  const ttsTestRow = document.createElement("div");
  ttsTestRow.className = "speech-test-row";
  ttsTestRow.appendChild(ttsTestBtn);

  ttsTestBtn.addEventListener("click", testSpeechTTS);
  const ttsFields = [
    fieldEl(t("speech.enableTTS"), ttsEnabled.wrap, t("speech.ttsEnableDesc")),
    fieldEl(t("embedding.type"), ttsType),
    ttsTypeNote,
    fieldEl(t("speech.baseUrl"), ttsURL, t("speech.baseUrlDesc")),
    fieldEl(t("embedding.apiKey"), ttsKey, t("embedding.apiKeyDesc")),
    fieldEl(t("embedding.model"), ttsModel, t("speech.modelTTSDesc")),
    fieldEl(t("speech.voice"), ttsVoice, t("speech.voiceDesc")),
    fieldEl(t("speech.ttsTestText"), ttsSample),
    ttsTestRow,
    ttsResult,
  ];

  const asrEnabled = switchInput(asrDoc.enabled);
  const asrType = speechTypeSelect(doc, asrDoc.type, "asr_types");
  const asrURL = textInput(asrDoc.base_url);
  const asrKey = speechSecretInput(asrDoc.has_api_key, asrDoc.api_key_masked);
  const asrModel = textInput(asrDoc.model);
  const asrFile = document.createElement("input");
  asrFile.type = "file";
  asrFile.accept = "audio/*";
  const asrTestBtn = document.createElement("button");
  asrTestBtn.type = "button";
  asrTestBtn.className = "btn-ghost";
  asrTestBtn.textContent = t("speech.asrTest");
  const asrResult = document.createElement("div");
  asrResult.className = "speech-test-result field-desc";
  const asrTestRow = document.createElement("div");
  asrTestRow.className = "speech-test-row";
  asrTestRow.appendChild(asrTestBtn);
  asrTestBtn.addEventListener("click", testSpeechASR);
  const asrFields = [
    fieldEl(t("speech.enableASR"), asrEnabled.wrap, t("speech.asrEnableDesc")),
    fieldEl(t("embedding.type"), asrType),
    fieldEl(t("speech.baseUrl"), asrURL, t("speech.baseUrlDesc")),
    fieldEl(t("embedding.apiKey"), asrKey, t("embedding.apiKeyDesc")),
    fieldEl(t("embedding.model"), asrModel, t("speech.modelASRDesc")),
    fieldEl(t("speech.asrPickFile"), asrFile),
    asrTestRow,
    asrResult,
  ];

  speechInputs = {
    tts: { enabled: ttsEnabled.input, type: ttsType, base_url: ttsURL, api_key: ttsKey,
      model: ttsModel, voice: ttsVoice, sample: ttsSample, testBtn: ttsTestBtn, resultEl: ttsResult },
    asr: { enabled: asrEnabled.input, type: asrType, base_url: asrURL, api_key: asrKey,
      model: asrModel, file: asrFile, testBtn: asrTestBtn, resultEl: asrResult },
  };
  speechFormEl.append(
    speechGroupBox(t("speech.ttsTitle"), !!ttsDoc.enabled, ttsFields),
    speechGroupBox(t("speech.asrTitle"), !!asrDoc.enabled, asrFields),
  );
}

function speechGroupPayload(g, withVoice) {
  const out = {
    enabled: g.enabled.checked,
    type: g.type.value,
    base_url: g.base_url.value.trim(),
    api_key: g.api_key.value.trim(),
    model: g.model.value.trim(),
  };
  if (withVoice) out.voice = g.voice.value.trim();
  return out;
}

async function saveSpeech() {
  if (!speechInputs || speechBusy.save) return;
  speechBusy.save = true;
  const saveBtn = $("#btn-speech-save");
  saveBtn.disabled = true;
  try {
    const body = { tts: speechGroupPayload(speechInputs.tts, true), asr: speechGroupPayload(speechInputs.asr, false) };
    const res = await fetch(withLang("/api/speech"), {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || "HTTP " + res.status);
    }
    renderSpeech(await res.json());
    showSpeechMsg(t("embedding.saved"), "ok");
  } catch (e) {
    showSpeechMsg(t("speech.saveFailed", { msg: errText(e) }));
  } finally {
    speechBusy.save = false;
    saveBtn.disabled = false;
  }
}

async function testSpeechTTS() {
  if (!speechInputs || speechBusy.tts) return;
  speechBusy.tts = true;
  const g = speechInputs.tts;
  g.testBtn.disabled = true;
  const origLabel = g.testBtn.textContent;
  g.testBtn.textContent = t("speech.ttsTesting");
  showSpeechMsg("");
  try {
    const payload = speechGroupPayload(g, true);
    payload.enabled = true;
    payload.text = g.sample.value.trim();
    const res = await fetch(withLang("/api/speech/tts/test"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ tts: payload }),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || "HTTP " + res.status);
    }
    const blob = await res.blob();
    if (speechPreviewURL) URL.revokeObjectURL(speechPreviewURL);
    speechPreviewURL = URL.createObjectURL(blob);
    g.resultEl.textContent = "";
    const note = document.createElement("div");
    note.className = "field-desc";
    note.textContent = t("speech.ttsTestOk");
    const audio = document.createElement("audio");
    audio.className = "speech-preview-audio";
    audio.controls = true;
    audio.preload = "auto";
    audio.src = speechPreviewURL;
    audio.setAttribute("aria-label", t("chat.voiceMessage"));
    g.resultEl.append(note, audio);
    audio.play().catch(() => {});
  } catch (e) {
    showSpeechMsg(errText(e));
  } finally {
    speechBusy.tts = false;
    g.testBtn.disabled = false;
    g.testBtn.textContent = origLabel;
  }
}

async function testSpeechASR() {
  if (!speechInputs || speechBusy.asr) return;
  const g = speechInputs.asr;
  const file = g.file.files && g.file.files[0];
  if (!file) {
    showSpeechMsg(t("speech.asrNoFile"));
    return;
  }
  speechBusy.asr = true;
  g.testBtn.disabled = true;
  const origLabel = g.testBtn.textContent;
  g.testBtn.textContent = t("speech.asrTesting");
  showSpeechMsg("");
  try {
    const fd = new FormData();
    fd.append("file", file);
    const p = speechGroupPayload(g, false);
    fd.append("type", p.type);
    fd.append("base_url", p.base_url);
    fd.append("model", p.model);
    fd.append("api_key", p.api_key);
    const res = await fetch(withLang("/api/speech/asr/test"), { method: "POST", body: fd });
    const out = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(out.error || "HTTP " + res.status);
    g.resultEl.textContent = t("speech.asrTestResult", { text: out.text || "" });
    showSpeechMsg(t("speech.asrTestResult", { text: out.text || "" }), "ok");
  } catch (e) {
    showSpeechMsg(errText(e));
  } finally {
    speechBusy.asr = false;
    g.testBtn.disabled = false;
    g.testBtn.textContent = origLabel;
  }
}

// ---------- 预置提供商 ----------

const presetModal = $("#preset-modal");
const presetListEl = $("#preset-list");
// pendingPresetModels 是刚挑中的预置带来的模型清单，等这条提供商保存时一并写进去。
// 走一个模块级变量而不是塞进表单，是因为它不是用户能编辑的字段——表单里没有它的位置。
let pendingPresetModels = null;

function openPresetModal() {
  if (!modelsDoc) return; // /api/models 还没回来，这一步没有原料
  presetListEl.textContent = "";
  for (const preset of modelsDoc.presets || []) {
    presetListEl.appendChild(presetRow(preset));
  }
  // 「自定义」压在最后：挑不到才手工填
  presetListEl.appendChild(customPresetRow());
  presetModal.classList.remove("hidden");
  const first = presetListEl.querySelector("button");
  pushModalFocus(presetModal, first || undefined);
}

function closePresetModal() {
  presetModal.classList.add("hidden");
  popModalFocus(presetModal);
}

function presetRow(preset) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "preset-row";
  const name = document.createElement("span");
  name.className = "preset-row-name";
  name.textContent = preset.name;
  const desc = document.createElement("span");
  desc.className = "preset-row-desc";
  desc.textContent = preset.description;
  btn.append(name, desc);
  btn.addEventListener("click", () => {
    closePresetModal();
    openProviderModal(null, preset);
  });
  return btn;
}

function customPresetRow() {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "preset-row is-custom";
  const name = document.createElement("span");
  name.className = "preset-row-name";
  name.textContent = t("preset.custom");
  const desc = document.createElement("span");
  desc.className = "preset-row-desc";
  desc.textContent = t("preset.customDesc");
  btn.append(name, desc);
  btn.addEventListener("click", () => {
    closePresetModal();
    openProviderModal(null, null);
  });
  return btn;
}

// preset 非空表示这是从预置表挑来的一条：表单预填好，模型清单随保存一并写入。
function openProviderModal(name, preset) {
  providerEditorBaseRev = modelsDoc.revision || "";
  providerEditing = name || null;
  pendingPresetModels = preset ? preset.models || [] : null;
  providerEditingRef = "";
  const p = name ? modelsDoc.providers.find((x) => x.name === name) : null;
  providerEditingRef = (p && p.ref) || "";
  providerTitleEl.textContent = p ? t("provider.edit", { name: p.name }) : t("provider.add");
  providerForm.textContent = "";
  showProviderError("");

  const nameInput = textInput((p && p.name) || (preset && preset.name) || "");
  const typeSelect = document.createElement("select");
  for (const t of modelsDoc.types || []) {
    const opt = document.createElement("option");
    opt.value = t.value;
    opt.textContent = t.label;
    typeSelect.appendChild(opt);
  }
  typeSelect.value = (p && p.type) || (preset && preset.type) || (modelsDoc.types[0] || {}).value;
  const urlInput = textInput((p && p.base_url) || (preset && preset.base_url) || "");
  const keyInput = textInput("");
  keyInput.type = "password";
  keyInput.placeholder = p && p.has_api_key
    ? t("provider.apiKeyPlaceholder", { masked: p.api_key_masked })
    : "";

  // 思考参数方言：OpenAI 兼容协议里各家的思考扩展互不兼容，按提供商选择
  const dialectSelect = document.createElement("select");
  for (const d of modelsDoc.dialects || []) {
    const opt = document.createElement("option");
    opt.value = d.value;
    opt.textContent = d.label;
    dialectSelect.appendChild(opt);
  }
  dialectSelect.value = (p && p.thinking_dialect) || (preset && preset.thinking_dialect) || "deepseek";
  const dialectField = fieldEl(t("provider.dialect"), dialectSelect, t("provider.dialectDesc"));

  // 线上协议：Chat Completions 是默认；只有确认对方实现了 /v1/responses 才选 Responses
  const protocolSelect = document.createElement("select");
  for (const proto of modelsDoc.protocols || []) {
    const opt = document.createElement("option");
    opt.value = proto.value;
    opt.textContent = proto.label;
    protocolSelect.appendChild(opt);
  }
  protocolSelect.value = (p && p.protocol) || "chat";
  const protocolField = fieldEl(t("provider.protocol"), protocolSelect, t("provider.protocolDesc"));

  // 提示词缓存：仅 Anthropic 需要在请求里显式打断点，故只在该模式下出现。
  // 默认开启——未设置（null）与明确开启在效果上一致。
  const cacheSwitch = switchInput(p ? p.prompt_cache !== false : true);
  const cacheField = fieldEl(t("provider.cache"), cacheSwitch.wrap, t("provider.cacheDesc"));

  const syncTypeFields = () => {
    dialectField.classList.toggle("hidden", typeSelect.value !== "openai_compat");
    protocolField.classList.toggle("hidden", typeSelect.value !== "openai_compat");
    cacheField.classList.toggle("hidden", typeSelect.value !== "anthropic");
  };

  typeSelect.addEventListener("change", syncTypeFields);

  // 预置带来的取密钥地址：省得用户自己去搜控制台在哪儿，这一步正是新手最容易卡住的。
  const keyField = fieldEl(t("provider.apiKey"), keyInput, t("provider.apiKeyDesc"));
  if (preset && preset.console_url) {
    const link = document.createElement("a");
    link.className = "field-link";
    link.href = preset.console_url;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    link.textContent = t("preset.getKey", { name: preset.name });
    keyField.appendChild(link);
  }
  if (preset && preset.requires_key === false) {
    keyInput.placeholder = t("preset.noKeyNeeded");
  }

  providerForm.append(
    fieldEl(t("provider.name"), nameInput, t("provider.nameDesc")),
    fieldEl(t("provider.type"), typeSelect, t("provider.typeDesc")),
    dialectField,
    protocolField,
    fieldEl(t("provider.baseUrl"), urlInput, t("provider.baseUrlDesc")),
    keyField,
    cacheField,
  );
  syncTypeFields();
  providerInputs = { name: nameInput, type: typeSelect, dialect: dialectSelect, protocol: protocolSelect,
    base_url: urlInput, api_key: keyInput, prompt_cache: cacheSwitch.input };

  providerModal.classList.remove("hidden");
  pushModalFocus(providerModal, nameInput, () => {
    const typed = providerInputs.name ? providerInputs.name.value.trim() : "";
    return providerCardFocusTarget(typed);
  });
}

// 旧试连可能在保存之后或下一次打开弹窗时才返回。
function invalidateProviderTest() {
  ++providerTestSeq;
  $("#btn-provider-test").disabled = false;
}

function closeProviderModal() {
  invalidateProviderTest();
  providerModal.classList.add("hidden");
  providerEditing = null;
  providerEditingRef = "";
  pendingPresetModels = null;
  popModalFocus(providerModal);
}

// kind：error（默认，红）/ info（进行中，蓝）/ ok（成功，绿）
function showProviderError(msg, kind) {
  providerErrorEl.textContent = msg;
  providerErrorEl.classList.toggle("hidden", !msg);
  providerErrorEl.classList.toggle("is-info", kind === "info");
  providerErrorEl.classList.toggle("is-ok", kind === "ok");
}

async function saveProvider() {
  invalidateProviderTest();
  const values = {
    name: providerInputs.name.value.trim(),
    type: providerInputs.type.value,
    base_url: providerInputs.base_url.value.trim(),
    api_key: providerInputs.api_key.value.trim(),
    // 方言与协议只对 OpenAI 兼容模式有意义，Anthropic 模式一律留空
    thinking_dialect: providerInputs.type.value === "openai_compat" ? providerInputs.dialect.value : "",
    protocol: providerInputs.type.value === "openai_compat" ? providerInputs.protocol.value : "",
    // 勾上就交回 null（未设置=开启）而不是 true：这样与 config.yaml 一致的条目不会
    // 因为多了一个显式取值就被 models.json 接管过来。
    prompt_cache: promptCacheValue(),
  };
  const payload = payloadFromDoc(providerEditorBaseRev);
  if (providerEditing) {
    const p = payload.providers.find((x) => x.name === providerEditing);
    if (!p || (providerEditingRef && p.ref !== providerEditingRef)) {
      showProviderError(t("model.stale"));
      return;
    }
    Object.assign(p, values, { models: p.models });
    if (payload.current.provider === providerEditing) payload.current.provider = values.name;
    mapModelReferences(payload, (sel) =>
      sel.provider === providerEditing ? { ...sel, provider: values.name } : sel,
    );
  } else {
    payload.providers.push({ ...values, models: pendingPresetModels || [] });
  }
  try {
    await putModels(payload);
    closeProviderModal();
  } catch (e) {
    const msg = t("provider.saveFailed", { msg: errText(e) });
    showProviderError(msg);
    showToast(msg, "error");
  }
}

async function testProvider() {
  if (modelsWriting) return;
  const seq = ++providerTestSeq;
  const p = providerEditing ? modelsDoc.providers.find((x) => x.name === providerEditing) : null;
  const model = p && (p.models || [])[0];
  if (!model) {
    showProviderError(t("provider.testNeedModel"));
    return;
  }
  showProviderError(t("provider.testing"), "info");
  const testBtn = $("#btn-provider-test");
  testBtn.disabled = true;
  try {
    const res = await fetch(withLang("/api/models/test"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        provider: providerEditing,
        // 旧配置里可能有两家只差大小写的提供商：不带 ref，服务端会沿用第一家的密钥
        // 去连第二家的地址。
        ref: providerEditingRef,
        type: providerInputs.type.value,
        base_url: providerInputs.base_url.value.trim(),
        api_key: providerInputs.api_key.value.trim(),
        thinking_dialect: providerInputs.type.value === "openai_compat" ? providerInputs.dialect.value : "",
        protocol: providerInputs.type.value === "openai_compat" ? providerInputs.protocol.value : "",
        prompt_cache: promptCacheValue(),
        model: model.id,
      }),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || "HTTP " + res.status);
    }
    if (seq === providerTestSeq) showProviderError(t("provider.testOk", { model: model.id }), "ok");
  } catch (e) {
    if (seq === providerTestSeq) showProviderError(errText(e));
  } finally {
    if (seq === providerTestSeq) testBtn.disabled = false;
  }
}

// ---------- 模型弹窗 ----------

const modelModal = $("#model-modal");
const modelForm = $("#model-form");
const modelErrorEl = $("#model-error");
const modelTitleEl = $("#model-modal-title");
let modelEditing = null; // {provider, id}，id 为 null 表示新增
let modelInputs = {};
let modelEditorBaseRev = "";

function openModelModal(provider, id) {
  modelEditorBaseRev = modelsDoc.revision || "";
  const p = modelsDoc.providers.find((x) => x.name === provider);
  const m = id ? (p.models || []).find((x) => x.id === id) : null;
  modelEditing = { provider, id: id || null };
  modelTitleEl.textContent = m ? t("model.edit", { id: m.id }) : t("model.add", { provider });
  modelForm.textContent = "";
  showModelError("");

  const d = modelsDoc.defaults || {};
  const idInput = textInput(m ? m.id : "");
  const nameInput = textInput(m && m.name ? m.name : "");
  const ctxInput = numberInput(m && m.context_length, t("model.followGlobal", { value: d.context_length }), { min: 1 });
  const maxInput = numberInput(m && m.max_tokens, t("model.followGlobal", { value: d.max_tokens }), { min: 1 });
  const tempInput = numberInput(m && m.temperature, t("model.followGlobal", { value: d.temperature }), { min: 0, max: 2, step: 0.1 });

  // 单价（每百万 token）。缓存两项留空表示「按输入价估算」，所以回填时要区分
  // 「没写」（不填）与写着 0（缓存免费）：0 是合法价，不能当成没填。
  const price = m && m.price ? m.price : null;
  const currencyInput = textInput(price && price.currency ? price.currency : "CNY");
  currencyInput.placeholder = "CNY";
  const inputPrice = numberInput(price ? price.input : "", "0", { min: 0, step: "any" });
  const outputPrice = numberInput(price ? price.output : "", "0", { min: 0, step: "any" });
  const cacheRead = numberInput(price && price.cache_read != null ? price.cache_read : "",
    t("model.price.cacheOmitted"), { min: 0, step: "any" });
  const cacheWrite = numberInput(price && price.cache_write != null ? price.cache_write : "",
    t("model.price.cacheOmitted"), { min: 0, step: "any" });

  const thinkSelect = document.createElement("select");
  const follow = document.createElement("option");
  follow.value = "";
  follow.textContent = t("model.followGlobal", { value: d.thinking });
  thinkSelect.appendChild(follow);
  for (const lv of modelsDoc.thinking_levels || []) {
    const opt = document.createElement("option");
    opt.value = lv;
    opt.textContent = lv;
    thinkSelect.appendChild(opt);
  }
  thinkSelect.value = m && m.thinking ? m.thinking : "";

  const isAnthropic = p.type === "anthropic";
  modelForm.append(
    fieldEl(t("model.id"), idInput, t("model.idDesc")),
    fieldEl(t("model.name"), nameInput, t("model.nameDesc")),
    fieldEl(t("model.context"), ctxInput, t("model.contextDesc")),
    fieldEl(t("model.maxTokens"), maxInput, t("model.maxTokensDesc")),
    fieldEl(t("model.thinking"), thinkSelect,
      t(isAnthropic ? "model.thinkingDescAnthropic" : "model.thinkingDesc")),
    fieldEl(t("model.temperature"), tempInput,
      t(isAnthropic ? "model.temperatureDescAnthropic" : "model.temperatureDesc")),
    // 价格四项都由用户手填：账本不猜任何单价，不填就只统计 token 不折算金额。
    fieldEl(t("model.price.currency"), currencyInput, t("model.price.currencyDesc")),
    fieldEl(t("model.price.input"), inputPrice, t("model.price.inputDesc"), { plain: true }),
    fieldEl(t("model.price.output"), outputPrice, t("model.price.outputDesc"), { plain: true }),
    fieldEl(t("model.price.cacheRead"), cacheRead, t("model.price.cacheReadDesc"), { plain: true }),
    fieldEl(t("model.price.cacheWrite"), cacheWrite, t("model.price.cacheWriteDesc"), { plain: true }),
  );
  const priceNote = document.createElement("div");
  priceNote.className = "field-desc price-note";
  priceNote.textContent = t("model.price.note");
  modelForm.appendChild(priceNote);
  modelInputs = {
    id: idInput, name: nameInput, context_length: ctxInput, max_tokens: maxInput,
    thinking: thinkSelect, temperature: tempInput,
    currency: currencyInput, price_input: inputPrice, price_output: outputPrice,
    price_cache_read: cacheRead, price_cache_write: cacheWrite,
  };

  modelModal.classList.remove("hidden");
  pushModalFocus(modelModal, idInput, () => modelRowFocusTarget(provider, idInput.value.trim()));
}

function closeModelModal() {
  modelModal.classList.add("hidden");
  modelEditing = null;
  popModalFocus(modelModal);
}

function showModelError(msg) {
  modelErrorEl.textContent = msg;
  modelErrorEl.classList.toggle("hidden", !msg);
}

async function saveModel() {
  const payload = payloadFromDoc(modelEditorBaseRev);
  // 弹窗开着的时候，别处（另一个窗口、或刚刷新过列表）可能已经删掉了这个提供商或
  // 模型。找不到就当场停下并说明：继续拼下去会把一整份缺了目标的配置写回去，
  // 而且是在用户以为只是在改一个字段的时候。
  const p = payload.providers.find((x) => x.name === modelEditing.provider);
  if (!p) {
    showModelError(t("model.stale"));
    return;
  }
  p.models = (p.models || []).slice();
  // 以原模型为底：这个弹窗只编几项基础字段，整体替换会把 price（以及将来别的
  // 字段）悄悄丢掉——保存一次 name 就清掉单价，用户根本看不出发生了什么。
  const i = modelEditing.id ? p.models.findIndex((m) => m.id === modelEditing.id) : -1;
  if (modelEditing.id && i < 0) {
    showModelError(t("model.stale"));
    return;
  }
  const entry = { ...(i >= 0 ? p.models[i] || {} : {}) };
  entry.id = modelInputs.id.value.trim();
  const name = modelInputs.name.value.trim();
  // 留空的可选项从底稿里删掉，由服务端回退到全局值；不删就会保留旧值，
  // 「清空输入框」反而成了「恢复原来那一个」。
  if (name) entry.name = name;
  else delete entry.name;
  const ctx = modelInputs.context_length.value.trim();
  if (ctx) entry.context_length = Number(ctx);
  else delete entry.context_length;
  const max = modelInputs.max_tokens.value.trim();
  if (max) entry.max_tokens = Number(max);
  else delete entry.max_tokens;
  const temp = modelInputs.temperature.value.trim();
  if (temp) entry.temperature = Number(temp);
  else delete entry.temperature;
  if (modelInputs.thinking.value) entry.thinking = modelInputs.thinking.value;
  else delete entry.thinking;

  // 单价：四个数字全空表示不为这个模型折算金额——底稿里的旧价要删掉，否则「清空
  // 输入框」反而成了「保留原来那份价格」。只填币种不算价格。
  // 缓存两项只在非空时写入：留空是「按输入价估算」（指针缺省），写成 0 会被当成
  // 「缓存免费」，那是另一个意思。
  //
  // 但半成品（1e、-. 之类）读出来也是空串、只是带 validity.badInput：那在下面表示
  // 「这一项不填」，不先拦下，正在填的输入价就被提交成 0，之后的用量全按零价重算。
  // 守卫必须在构造 entry.price 之前——一旦拼进 price，零价就已经写进配置了。
  for (const key of ["price_input", "price_output", "price_cache_read", "price_cache_write"]) {
    const input = modelInputs[key];
    if (input && input.validity && input.validity.badInput) {
      showModelError(t("model.priceBadInput"));
      return;
    }
  }
  const priceInputs = [
    modelInputs.price_input.value.trim(),
    modelInputs.price_output.value.trim(),
    modelInputs.price_cache_read.value.trim(),
    modelInputs.price_cache_write.value.trim(),
  ];
  if (priceInputs.some((v) => v !== "")) {
    const price = {
      currency: modelInputs.currency.value.trim().toUpperCase() || "CNY",
      input: numberOrZero(priceInputs[0]),
      output: numberOrZero(priceInputs[1]),
    };
    if (priceInputs[2] !== "") price.cache_read = numberOrZero(priceInputs[2]);
    if (priceInputs[3] !== "") price.cache_write = numberOrZero(priceInputs[3]);
    entry.price = price;
  } else {
    delete entry.price;
  }

  if (modelEditing.id) {
    p.models[i] = entry;
    if (payload.current.provider === p.name && payload.current.model === modelEditing.id) {
      payload.current.model = entry.id;
    }
    mapModelReferences(payload, (sel) =>
      sel.provider === p.name && sel.model === modelEditing.id ? { ...sel, model: entry.id } : sel,
    );
  } else {
    p.models.push(entry);
  }
  try {
    await putModels(payload);
    closeModelModal();
  } catch (e) {
    const msg = t("model.saveFailed", { msg: errText(e) });
    showModelError(msg);
    showToast(msg, "error");
  }
}

// ---------- 用量与预算 ----------
//
// 报表来自 GET /api/usage：账本按自然月扫一遍，金额是用户自己填的单价估出来的。
// 这里所有内容都用 textContent 写：来源名与模型名来自用户配置，拼进 innerHTML
// 等于把它们当 HTML 执行。

const usageEls = {
  month: $("#usage-month"),
  summary: $("#usage-summary"),
  budget: $("#usage-budget"),
  chart: $("#usage-chart"),
  tables: $("#usage-tables"),
  note: $("#usage-note"),
};
// lastUsage 是最近一次响应：切语言时按它就地把整页重画，不再重新扫一遍账本。
let lastUsage = null;
// usageSeq 挡住乱序返回：连点两次刷新或快速换月份时，先发的那份可能后到，
// 不认序号就会把旧月份的数字画在新月份上。
let usageSeq = 0;

// currentMonth 给出本机时区的 YYYY-MM。账本按落盘日期分月，墙上月份才是用户认的月。
function currentMonth() {
  const d = new Date();
  return d.getFullYear() + "-" + String(d.getMonth() + 1).padStart(2, "0");
}

async function loadUsage() {
  // 旧版页面缓存里没有这一节：查询是 null，直接跳过，不必报错。
  if (!usageEls.month) return;
  const month = usageEls.month.value || currentMonth();
  usageEls.month.value = month;
  const seq = ++usageSeq;
  // 清掉上一个月的内容再取：请求失败或还没回来时，旧数字挂在新月份上会被当真。
  clearUsageBody();
  usageEls.note.textContent = t("common.loading");
  usageEls.note.classList.remove("error");
  try {
    const res = await fetch(withLang("/api/usage?month=" + encodeURIComponent(month)));
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || "HTTP " + res.status);
    }
    const data = await res.json();
    if (seq !== usageSeq) return;
    renderUsage(data);
  } catch (e) {
    if (seq !== usageSeq) return;
    // 换月份失败时不能让上一个月的数字留在屏幕上：那几个数会被当成新月份的。
    lastUsage = null;
    clearUsageBody();
    usageEls.note.textContent = t("settings.usage.loadFailed", { msg: errText(e) });
    usageEls.note.classList.add("error");
  }
}

function clearUsageBody() {
  if (usageEls.summary) usageEls.summary.textContent = "";
  if (usageEls.budget) usageEls.budget.textContent = "";
  if (usageEls.chart) usageEls.chart.textContent = "";
  if (usageEls.tables) usageEls.tables.textContent = "";
}

function renderUsage(data) {
  if (!usageEls.summary) return;
  lastUsage = data;
  if (data && data.month) usageEls.month.value = data.month;
  renderUsageSummary(data || {});
  renderUsageBudget(data || {});
  renderUsageChart(data || {});
  renderUsageTables(data || {});
  renderUsageNote(data || {});
}

// usageCostText 把按币种分开的金额排成一行：币种不折算，并列几行比一个换算过的总数诚实。
// overflow 为真时在金额后加一个小标记：这个数已经被截断到可表示范围的上限，与「估算」
// 是两件事，标记本身说不清原因，完整说明挂在调用处的 title 上。
function usageCostText(costs, overflow) {
  const keys = Object.keys(costs || {}).sort();
  if (!keys.length) return "—";
  const text = keys.map((c) => c + " " + money(costs[c])).join(" · ");
  return overflow ? text + " " + t("settings.usage.overflowMark") : text;
}

function usageCard(parent, label, value, hint) {
  const card = document.createElement("div");
  card.className = "usage-card";
  const l = document.createElement("div");
  l.className = "usage-card-label";
  l.textContent = label;
  const v = document.createElement("div");
  v.className = "usage-card-value";
  v.textContent = value;
  card.append(l, v);
  if (hint) {
    const h = document.createElement("div");
    h.className = "usage-card-hint";
    h.textContent = hint;
    card.appendChild(h);
  }
  parent.appendChild(card);
}

function renderUsageSummary(data) {
  const el = usageEls.summary;
  el.textContent = "";
  const tot = data.totals || {};
  const prompt = tot.prompt || 0;
  const completion = tot.completion || 0;
  const cached = tot.cached || 0;
  // 命中率的分母是总输入：缓存写与未命中都算在输入里，只拿命中去除会高估。
  const hit = prompt > 0 ? ((cached / prompt) * 100).toFixed(1) + "%" : "—";
  usageCard(el, t("settings.usage.requests"), I18N.num(tot.requests || 0));
  usageCard(el, t("settings.usage.tokens"), I18N.num(prompt) + " / " + I18N.num(completion));
  usageCard(el, t("settings.usage.cacheHit"), hit);
  // 两个提示可以同时成立：金额既可能是估算，也可能已经超出可表示范围被截断。
  const costHints = [];
  if (tot.inexact) costHints.push(t("settings.usage.estimate"));
  if (tot.overflow) costHints.push(t("settings.usage.overflow"));
  usageCard(el, t("settings.usage.cost"), usageCostText(tot.costs, tot.overflow),
    costHints.join(" · "));
  if (tot.unpriced_tokens > 0) {
    usageCard(el, t("settings.usage.unpriced"), I18N.num(tot.unpriced_tokens), t("settings.usage.unpricedHint"));
  }
  if (tot.skipped_files > 0) {
    usageCard(el, t("settings.usage.skipped"), I18N.num(tot.skipped_files), t("settings.usage.skippedHint"));
  }
}

function usageBlockTitle(text) {
  const head = document.createElement("div");
  head.className = "usage-block-title";
  head.textContent = text;
  return head;
}

function renderUsageBudget(data) {
  const el = usageEls.budget;
  el.textContent = "";
  el.appendChild(usageBlockTitle(t("settings.usage.budgetTitle")));

  const budget = data.budget;
  if (budget) {
    // 与 /status 同一份措辞：两处各写一份，改一次就会让同一个数字说两套话。
    const status = document.createElement("div");
    status.className = "usage-budget-status";
    status.textContent = budgetText(budget);
    if (budget.exceeded || budget.degraded) status.classList.add("danger");
    else if (budget.warn) status.classList.add("warn");
    el.appendChild(status);
    // 查历史月份时预算仍按运行中的当前月算：不说清楚，读者会把它当成这份报表的预算。
    if (data.budget_month_matches === false) {
      const mismatch = document.createElement("div");
      mismatch.className = "usage-budget-note";
      mismatch.textContent = t("settings.usage.budgetOtherMonth", { month: budget.month || "" });
      el.appendChild(mismatch);
    }
    // 磁盘上的 usage.json 与运行中的预算分叉了（另一个窗口或手改过文件）：上面的
    // 表单显示的是新值，真正在管的仍是旧值，不说出来会让人以为改完就生效了。
    if (data.settings_stale) {
      const stale = document.createElement("div");
      stale.className = "usage-budget-note warn";
      stale.textContent = t("settings.usage.budgetStale");
      el.appendChild(stale);
    }
  } else {
    // 没有 budget 字段表示这次运行没装配预算，不是「不设限」。
    const none = document.createElement("div");
    none.className = "usage-budget-note";
    none.textContent = t("settings.usage.budgetMissing");
    el.appendChild(none);
  }
  if (data.settings_error) {
    const err = document.createElement("div");
    err.className = "usage-budget-note error";
    err.textContent = t("settings.usage.budgetSettingsError", { msg: data.settings_error });
    el.appendChild(err);
  }
  // 强制应用要跟着表单走：表单里的值与加载时同一份，用户点保存时看不出任何改动，
  // 但这一次点击的意思正是「把磁盘上的那份应用起来」。
  // 两种情形都得强制：settings_stale 是磁盘配置与运行中的预算分叉；settings_error
  // 是文件根本读不出来（此处显示的是默认值，磁盘上还坏着）——不强制的话这一次保存
  // 只重新取一遍数据，文件不会修好，预算继续降级到进程结束。
  el.appendChild(usageBudgetForm(data.settings || {}, !!(data.settings_stale || data.settings_error)));
}

function usageCurrencySelect(current) {
  const sel = document.createElement("select");
  const cur = (current || "CNY").toUpperCase();
  const opts = ["CNY", "USD", "EUR"];
  // 文件里写着 JPY 之类的币种也要能原样保存，不能因为下拉里没有就悄悄改成 CNY。
  if (!opts.includes(cur)) opts.unshift(cur);
  for (const c of opts) {
    const opt = document.createElement("option");
    opt.value = c;
    opt.textContent = c;
    sel.appendChild(opt);
  }
  sel.value = cur;
  return sel;
}

function usageOverSelect(current) {
  const sel = document.createElement("select");
  for (const v of ["skip_background", "block_all"]) {
    const opt = document.createElement("option");
    opt.value = v;
    opt.textContent = t(v === "block_all" ? "settings.usage.overBlock" : "settings.usage.overSkip");
    sel.appendChild(opt);
  }
  sel.value = current === "block_all" ? "block_all" : "skip_background";
  return sel;
}

// forceApply 为真表示这一次保存无论有没有改动字段，都要让服务端拿磁盘上的那份重写
// 一遍并应用到运行中的预算：磁盘与运行中的预算分叉（另一个窗口或手改过文件），或者
// 磁盘上的 usage.json 根本读不出来（页面显示的是默认值，保存才能把文件修好）。
function usageBudgetForm(settings, forceApply) {
  const form = document.createElement("div");
  form.className = "usage-budget-form";
  const fields = document.createElement("div");
  fields.className = "usage-budget-fields";

  const tokens = numberInput(settings.monthly_tokens || "", "0", { min: 0, step: 1 });
  const cost = numberInput(settings.monthly_cost || "", "0", { min: 0, step: 0.01 });
  const currency = usageCurrencySelect(settings.currency);
  const warn = numberInput(settings.warn_percent != null ? settings.warn_percent : 80, "80",
    { min: 0, max: 100, step: 1 });
  const over = usageOverSelect(settings.over);

  fields.append(
    fieldEl(t("settings.usage.monthlyTokens"), tokens, t("settings.usage.noLimitHint")),
    fieldEl(t("settings.usage.monthlyCost"), cost, t("settings.usage.noLimitHint")),
    fieldEl(t("settings.usage.currency"), currency, t("settings.usage.currencyDesc")),
    fieldEl(t("settings.usage.warnPercent"), warn, t("settings.usage.warnPercentDesc")),
    fieldEl(t("settings.usage.over"), over, t("settings.usage.overDesc")),
  );
  form.appendChild(fields);

  const note = document.createElement("div");
  note.className = "field-desc";
  note.textContent = t("settings.usage.budgetNote");
  form.appendChild(note);

  const err = document.createElement("div");
  err.className = "usage-budget-error hidden";
  const actions = document.createElement("div");
  actions.className = "usage-budget-actions";
  const save = document.createElement("button");
  save.type = "button";
  save.className = "btn-primary";
  save.textContent = t("common.save");
  save.addEventListener("click", () => saveUsageBudget({ tokens, cost, currency, warn, over }, settings, err, save, forceApply));
  actions.appendChild(save);
  form.append(err, actions);
  return form;
}

// budgetBaseline 把加载时的设置归一成与表单提交值同一形态，好逐项比较：文件里
// 可能没写币种、阈值或 over，缺省值由服务端补，界面上看到的就是补过之后的默认档。
function budgetBaseline(settings) {
  const s = settings || {};
  const num = (v, dft) => {
    const n = Number(v);
    return Number.isFinite(n) ? n : dft;
  };
  return {
    monthly_tokens: num(s.monthly_tokens, 0),
    monthly_cost: num(s.monthly_cost, 0),
    currency: String(s.currency || "CNY").toUpperCase(),
    warn_percent: num(s.warn_percent ?? 80, 80),
    over: s.over || "skip_background",
  };
}

// budgetBadInput 判断一个数字框是不是「还没输完」：输入 1e、-. 这类半成品时浏览器
// 回的是空串加 validity.badInput=true，而空串在 budgetInteger/budgetCost 里表示
// 「主动清空限额」——不先拦下，一次保存就把用户正在填的上限解除了。
function budgetBadInput(input) {
  return !!(input && input.validity && input.validity.badInput);
}

async function saveUsageBudget(inputs, baseline, errEl, saveBtn, forceApply) {
  errEl.textContent = "";
  errEl.classList.add("hidden");
  // 先于格式校验：半成品数字代表的不是错误值，而是「还没输完」——它读出来是空串，
  // 留着走后面的路径就等于替用户把限额清成 0。
  if (budgetBadInput(inputs.tokens) || budgetBadInput(inputs.cost) || budgetBadInput(inputs.warn)) {
    errEl.textContent = t("settings.usage.badInput");
    errEl.classList.remove("hidden");
    return;
  }
  // 先在本地校一遍再发请求：服务端按整份配置校验，遇到 0.5 会截成 0——也就是把
  // 「每月上限」悄悄改成了「不设限」，而界面还显示保存成功。宁可当场报字段错误。
  const tokens = budgetInteger(inputs.tokens.value);
  const cost = budgetCost(inputs.cost.value);
  const warn = budgetInteger(inputs.warn.value);
  let invalid = "";
  if (tokens === null) invalid = t("settings.usage.tokenInteger");
  else if (cost === null) invalid = t("settings.usage.costNumber");
  else if (warn === null || warn > 100) invalid = t("settings.usage.warnInteger");
  if (invalid) {
    errEl.textContent = invalid;
    errEl.classList.remove("hidden");
    return; // 不提交：这一次请求会把用户看不清的值写进 usage.json
  }
  // 只提交与加载时不同的字段：服务端按「缺失字段沿用现有值」合并，整份提交会拿
  // 本页加载时的旧值盖掉另一个标签页刚改的那几项（token 上限就这样被解除过）。
  // 显式清空（空串）读出来是 0，与 baseline 不同，照常发送。
  const base = budgetBaseline(baseline);
  const current = {
    monthly_tokens: tokens,
    monthly_cost: cost,
    currency: inputs.currency.value.trim().toUpperCase() || "CNY",
    warn_percent: warn,
    over: inputs.over.value,
  };
  const body = {};
  for (const key of Object.keys(current)) {
    if (current[key] !== base[key]) body[key] = current[key];
  }
  // 一个字段都没改时：不强制就不发请求（那在服务端也是一次写入），重新取一份即可；
  // 强制时发空对象——服务端以磁盘上的现有值为底稿，落盘 + 热更新，把磁盘上的那份
  // 配置真正应用到运行中的预算。文件坏了的时候底稿就是默认值，这一次保存顺手把
  // 文件写成合法内容（版本比程序新时服务端回 409，界面照原话显示，文件不动）。
  // 只在「没有改动」时发空对象：有改动时仍只提交改动的字段，多标签页各改一项才不会
  // 互相覆盖。
  if (!Object.keys(body).length && !forceApply) {
    await loadUsage();
    return;
  }
  saveBtn.disabled = true;
  try {
    // 只提交这五个键里的改动项：请求体里的未知字段会被服务端拒绝，多塞一个 version 就是一次 400。
    const res = await fetch(withLang("/api/usage/settings"), {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const e = await res.json().catch(() => ({}));
      throw new Error(e.error || "HTTP " + res.status);
    }
    // 存进去的是服务端归一化后的值（币种大写、over 补默认），重新取一份比自算可靠。
    await loadUsage();
  } catch (e) {
    // 服务端校验失败的原话（负限额、未知 over）直接给用户看，不自造一句。
    const msg = t("settings.usage.budgetSaveFailed", { msg: errText(e) });
    errEl.textContent = msg;
    errEl.classList.remove("hidden");
    showToast(msg, "error");
  } finally {
    saveBtn.disabled = false;
  }
}

function renderUsageChart(data) {
  const el = usageEls.chart;
  el.textContent = "";
  el.appendChild(usageBlockTitle(t("settings.usage.chartTitle")));
  const daily = Array.isArray(data.daily) ? data.daily : [];
  const totalOf = (d) => (d.prompt || 0) + (d.completion || 0);
  const max = daily.reduce((m, d) => Math.max(m, totalOf(d)), 0);
  if (!daily.length || max <= 0) {
    const empty = document.createElement("div");
    empty.className = "usage-chart-empty";
    empty.textContent = t("settings.usage.chartEmpty");
    el.appendChild(empty);
    return;
  }
  const bars = document.createElement("div");
  bars.className = "usage-bars";
  for (const d of daily) {
    const total = totalOf(d);
    const col = document.createElement("div");
    col.className = "usage-bar-col";
    const track = document.createElement("div");
    track.className = "usage-bar-track";
    const bar = document.createElement("div");
    bar.className = "usage-bar";
    // 有记录的那一天至少留 2% 高度，否则一天的用量在这里会看不见。
    bar.style.height = total > 0 ? Math.max(2, (total / max) * 100).toFixed(2) + "%" : "0";
    const date = d.key || "";
    bar.title = t("settings.usage.chartTooltip", {
      date,
      requests: I18N.num(d.requests || 0),
      tokens: I18N.num(total),
    });
    track.appendChild(bar);
    const label = document.createElement("div");
    label.className = "usage-bar-label";
    label.textContent = date.length >= 10 ? date.slice(8) : date;
    col.append(track, label);
    bars.appendChild(col);
  }
  el.appendChild(bars);
}

function usageSourceLabel(key) {
  const k = {
    foreground: "settings.usage.sourceForeground",
    internal: "settings.usage.sourceInternal",
    // 早期记录或插件没带来源时账本写 unknown：原样输出会把内部键名当成人看的名字。
    unknown: "settings.usage.sourceUnknown",
  }[key];
  return k ? t(k) : (key || "—");
}

// usageModelLabel 把「提供商 / 模型」两段里的 unknown 换成译名。unknown 是账本对
// 空值的落点（旧记录、外部写入方没写模型），原样输出等于把内部键名当成用户认得的名。
function usageModelLabel(key) {
  if (!key) return "—";
  return key
    .split(" / ")
    .map((part) => (part === "unknown" ? t("settings.usage.unknown") : part))
    .join(" / ");
}

function usageTableCell(row, text, cls, title) {
  const td = document.createElement("td");
  if (cls) td.className = cls;
  td.textContent = text;
  if (title) td.title = title;
  row.appendChild(td);
}

function usageTable(title, rows, labelOf) {
  const block = document.createElement("div");
  block.className = "usage-table-block";
  block.appendChild(usageBlockTitle(title));
  const list = Array.isArray(rows) ? rows : [];
  if (!list.length) {
    const empty = document.createElement("div");
    empty.className = "usage-table-empty";
    empty.textContent = t("settings.usage.tableEmpty");
    block.appendChild(empty);
    return block;
  }
  const table = document.createElement("table");
  table.className = "usage-table";
  const thead = document.createElement("thead");
  const headRow = document.createElement("tr");
  for (const key of ["colName", "colRequests", "colInput", "colOutput", "colCache", "colCost", "colUnpriced"]) {
    const th = document.createElement("th");
    th.textContent = t("settings.usage." + key);
    headRow.appendChild(th);
  }
  thead.appendChild(headRow);
  const tbody = document.createElement("tbody");
  for (const row of list) {
    const tr = document.createElement("tr");
    usageTableCell(tr, labelOf ? labelOf(row.key) : (row.key || "—"), "name");
    usageTableCell(tr, I18N.num(row.requests || 0), "num");
    usageTableCell(tr, I18N.num(row.prompt || 0), "num");
    usageTableCell(tr, I18N.num(row.completion || 0), "num");
    // 缓存一列把命中与写入合在一起：两者都是「没按普通输入价算的那部分」。
    usageTableCell(tr, I18N.num((row.cached || 0) + (row.cache_write || 0)), "num");
    // 这一行的金额被截断过：金额后加小标记，鼠标悬停时给出完整原因。
    usageTableCell(tr, usageCostText(row.costs, row.overflow), "num",
      row.overflow ? t("settings.usage.overflow") : "");
    usageTableCell(tr, row.unpriced_tokens > 0 ? I18N.num(row.unpriced_tokens) : "—", "num");
    tbody.appendChild(tr);
  }
  table.append(thead, tbody);
  block.appendChild(table);
  return block;
}

function renderUsageTables(data) {
  const el = usageEls.tables;
  el.textContent = "";
  el.append(
    usageTable(t("settings.usage.bySource"), data.by_source, usageSourceLabel),
    usageTable(t("settings.usage.byModel"), data.by_model, usageModelLabel),
  );
}

function renderUsageNote(data) {
  const el = usageEls.note;
  el.textContent = "";
  el.classList.remove("error");
  const lines = [];
  if (data.degraded) lines.push(t("settings.usage.degradedNote"));
  if (data.totals && data.totals.inexact) lines.push(t("settings.usage.inexactNote"));
  // 截断与估算分开说：金额被截断时，改缓存价解决不了问题，得先知道这个数的来历。
  if (data.totals && data.totals.overflow) lines.push(t("settings.usage.overflow"));
  // 单价怎么来的、金额能信到几分，固定写在这里：只给数字不给口径，会被当成账单。
  lines.push(t("settings.usage.priceNote"));
  el.textContent = lines.join("\n");
}

if (usageEls.month) {
  usageEls.month.value = currentMonth();
  usageEls.month.addEventListener("change", loadUsage);
}
if ($("#btn-usage-refresh")) $("#btn-usage-refresh").addEventListener("click", loadUsage);

// ---------- 表单小工具 ----------

const chevronUpSVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><polyline points="18 15 12 9 6 15"/></svg>';
const chevronDownSVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><polyline points="6 9 12 15 18 9"/></svg>';

// wrapNumberInput 给数字输入配上自定义的上下箭头（系统默认样式已在 CSS 中隐藏）
function wrapNumberInput(input) {
  if (!(input instanceof HTMLInputElement) || input.type !== "number") return input;

  const wrap = document.createElement("div");
  wrap.className = "number-field";
  const steppers = document.createElement("div");
  steppers.className = "number-steppers";
  steppers.append(stepButton(chevronUpSVG, input, 1), stepButton(chevronDownSVG, input, -1));
  wrap.append(input, steppers);
  return wrap;
}

function stepButton(svg, input, dir) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "number-step";
  btn.tabIndex = -1; // 键盘上下键本来就能调值，按钮不进 Tab 顺序
  const label = t(dir > 0 ? "common.increase" : "common.decrease");
  btn.title = label;
  btn.setAttribute("aria-label", label);
  btn.innerHTML = svg;
  btn.addEventListener("click", () => {
    // 空值时从下限（没有下限则从 0）起步，避免浏览器各自的默认行为
    if (input.value.trim() === "") input.value = input.min !== "" ? input.min : "0";
    else if (dir > 0) input.stepUp();
    else input.stepDown();
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.focus();
  });
  return btn;
}

// promptCacheValue 读提供商弹窗里的缓存开关：非 Anthropic 模式该项无意义，交 null。
function promptCacheValue() {
  if (providerInputs.type.value !== "anthropic") return null;
  return providerInputs.prompt_cache.checked ? null : false;
}

// switchInput 造一个滑动开关，返回 {wrap, input}（与插件配置里的 bool 字段同一套样式）。
function switchInput(checked) {
  const input = document.createElement("input");
  input.type = "checkbox";
  input.checked = !!checked;
  const wrap = document.createElement("label");
  wrap.className = "switch";
  const slider = document.createElement("span");
  slider.className = "slider";
  wrap.append(input, slider);
  return { wrap, input };
}

function textInput(value) {
  const el = document.createElement("input");
  el.type = "text";
  el.value = value || "";
  return el;
}

function numberInput(value, placeholder, opts) {
  const el = document.createElement("input");
  el.type = "number";
  el.value = value === undefined || value === null ? "" : String(value);
  el.placeholder = placeholder || "";
  const o = opts || {};
  if (o.min !== undefined) el.min = o.min;
  if (o.max !== undefined) el.max = o.max;
  if (o.step !== undefined) el.step = o.step;
  return el;
}

function fieldEl(label, input, desc, opts) {
  const wrap = document.createElement("div");
  wrap.className = "field";
  const lab = document.createElement("span");
  lab.className = "field-label";
  lab.textContent = label;
  // plain 用于 step="any" 的数字框：浏览器的 stepUp/stepDown 对 any 会抛异常，
  // 上下箭头按钮点了就是一次报错，索性不挂。
  const o = opts || {};
  wrap.append(lab, o.plain ? input : wrapNumberInput(input));
  if (desc) {
    const d = document.createElement("div");
    d.className = "field-desc";
    d.textContent = desc;
    wrap.appendChild(d);
  }
  return wrap;
}

// numberOrZero 把输入框里的字符串读成数字：空串与非法值都按 0，负数交给服务端校验报错。
function numberOrZero(v) {
  const n = Number(v);
  return Number.isFinite(n) ? n : 0;
}

// budgetInteger 读预算里的 token 数这类非负整数输入：空串按 0（显式填 0 表示解除
// 上限），其余必须全是十进制数字。返回 null 表示格式不对，由调用方显示字段错误——
// 这里不能像 numberOrZero 那样抹成 0，那等于把用户填的上限悄悄改成不设限。
function budgetInteger(raw) {
  const v = String(raw).trim();
  if (v === "") return 0;
  return /^\d+$/.test(v) ? Number(v) : null;
}

// budgetCost 读金额上限：空串按 0，其余必须是非负有限数（金额允许小数）。
function budgetCost(raw) {
  const v = String(raw).trim();
  if (v === "") return 0;
  const n = Number(v);
  return Number.isFinite(n) && n >= 0 ? n : null;
}

// 添加提供商先进预置列表，挑不到再走「自定义」到手工表单
$("#btn-add-provider").addEventListener("click", openPresetModal);
$("#btn-add-fallback").addEventListener("click", addFallback);
$("#btn-embedding-save").addEventListener("click", saveEmbedding);
$("#btn-speech-save").addEventListener("click", saveSpeech);
$("#btn-embedding-test").addEventListener("click", testEmbedding);
$("#btn-preset-cancel").addEventListener("click", closePresetModal);
$("#btn-preset-close").addEventListener("click", closePresetModal);
presetModal.addEventListener("mousedown", (e) => {
  if (e.target === presetModal) closePresetModal();
});
$("#btn-provider-save").addEventListener("click", saveProvider);
$("#btn-provider-test").addEventListener("click", testProvider);
$("#btn-provider-cancel").addEventListener("click", closeProviderModal);
$("#btn-provider-close").addEventListener("click", closeProviderModal);
providerForm.addEventListener("submit", (e) => { e.preventDefault(); saveProvider(); });
providerModal.addEventListener("mousedown", (e) => {
  if (e.target === providerModal) closeProviderModal();
});

$("#btn-model-save").addEventListener("click", saveModel);
$("#btn-model-cancel").addEventListener("click", closeModelModal);
$("#btn-model-close").addEventListener("click", closeModelModal);
modelForm.addEventListener("submit", (e) => { e.preventDefault(); saveModel(); });
modelModal.addEventListener("mousedown", (e) => {
  if (e.target === modelModal) closeModelModal();
});

// 解析 POST 响应体中的 SSE 流，逐个产出 {type, ...} 事件对象
async function* sseEvents(body) {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = "";
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let idx;
    while ((idx = buf.indexOf("\n\n")) >= 0) {
      const frame = buf.slice(0, idx);
      buf = buf.slice(idx + 2);
      const dataLines = frame
        .split("\n")
        .filter((l) => l.startsWith("data:"))
        .map((l) => l.slice(5).trimStart());
      if (dataLines.length === 0) continue;
      try {
        yield JSON.parse(dataLines.join("\n"));
      } catch { /* 忽略坏帧 */ }
    }
  }
}

// ---------- 输入框行为 ----------

// 输入框随内容增高，最多 3 行；超过 3 行固定高度并出现滚动条
const inputMaxHeight = (() => {
  const cs = getComputedStyle(inputEl);
  return parseFloat(cs.lineHeight) * 3 +
    parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom);
})();

function autoGrow() {
  inputEl.style.height = "auto";
  inputEl.style.height = Math.min(inputEl.scrollHeight, inputMaxHeight) + "px";
  inputEl.style.overflowY = inputEl.scrollHeight > inputMaxHeight ? "auto" : "hidden";
  syncComposerHeight(); // 输入框高度一变，悬浮卡片给消息区让出的空白也要跟着变
}

// 输入框是悬浮的，消息区得留出与它等高的底部空白，否则最后一条消息被压在下面。
// 高度随输入内容变化，所以量出来写进 CSS 变量，而不是在样式里写死一个值。
const composerBox = $(".composer-box");
const chatEl = $(".chat");

function syncComposerHeight() {
  // 原本贴着底就继续贴着，不因输入框变高而"浮起"；上翻阅读时保持原地，
  // 不因为底部留白变化凭空亮出提示。
  const stuck = followStick;
  chatEl.style.setProperty("--composer-h", composerBox.offsetHeight + 20 + "px"); // 20 = 卡片下方留白
  // 消息区为滚动条预留的宽度，输入框要让出同样一段才能与上方内容对齐。
  // 各系统与缩放比例下取值不同，只能实测
  chatEl.style.setProperty("--scrollbar-w", messagesEl.offsetWidth - messagesEl.clientWidth + "px");
  if (stuck) scrollBottom();
}

// 输入时同步调用而不是只靠观察器：观察器要等到下一帧才回调，
// 且页面不在前台时可能一直不回调，留出的空白会停在旧值上。
// 观察器仍然保留，兜住窗口缩放、工具条文字换行这些非输入引起的变化。
syncComposerHeight();
new ResizeObserver(syncComposerHeight).observe(composerBox);
new ResizeObserver(syncComposerHeight).observe(messagesEl); // 窗口缩放改变栏宽时重新对齐

inputEl.addEventListener("input", () => {
  autoGrow();
  updateCmdMenu();
});
inputEl.addEventListener("blur", hideCmdMenu);
inputEl.addEventListener("keydown", (e) => {
  if (cmdMatches.length > 0 && !e.isComposing) {
    if (e.key === "ArrowDown") { e.preventDefault(); moveCmdSel(1); return; }
    if (e.key === "ArrowUp") { e.preventDefault(); moveCmdSel(-1); return; }
    if (e.key === "Enter" || e.key === "Tab") { e.preventDefault(); pickCommand(cmdIndex); return; }
    if (e.key === "Escape") { hideCmdMenu(); return; }
  }
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    sendMessage();
  }
});

$("#chat-form").addEventListener("submit", (e) => {
  e.preventDefault();
  if (busy) {
    // 等待回复期间按钮是「停止」：点击中断本轮生成（Enter 发送不受影响，仍被 sendMessage 的 busy 挡住）
    if (chatAbort) chatAbort.abort();
    return;
  }
  sendMessage();
});

$("#btn-new").addEventListener("click", () => {
  if (!busy && !sending) newSession();
});

// 切换语言后就地重绘：静态文案由 i18n.js 自己填，动态渲染出来的部分在这里点名重画。
// 不整页刷新，是因为那会丢掉输入框里没发出去的内容与消息区的滚动位置——而语言是
// 装完调一次的设置，为它清空正在写的一段话不值当。
function retranslate() {
  clearDayDotCache(); // 打点缓存按语言分开，切换语言后旧语言的缓存与在途请求一并作废
  markLangSeg();
  markNotifySeg();
  setSending(busy);
  applyChatWidth(chatWidthSetting);
  renderModelLabel();
  updateTabTitle();
  const emptyHint = $("#empty-hint");
  if (emptyHint) fillEmptyHint(emptyHint);
  loadSessions();
  loadPinnedState();
  if (currentSession && !busy) {
    renderedFp = ""; // 指纹作废，让同步把消息区按新语言整体重画
    redrawPending = true;
    syncCurrentSession();
  }
  if (!settingsView.classList.contains("hidden")) {
    loadSettingsPlugins();
    loadModels();
    loadEmbedding();
    loadSpeech();
    const nav = $(".settings-nav-item.active");
    if (nav && nav.dataset.section === "access") loadAccessState();
    if (nav && nav.dataset.section === "state") loadState();
    if (nav && nav.dataset.section === "day") loadSelectedDay();
    // 用量报表里几乎全是拼出来的文字：有上一份数据就地重画，没有再去取。
    if (nav && nav.dataset.section === "usage") {
      if (lastUsage) renderUsage(lastUsage);
      else loadUsage();
    }
  }
}

I18N.onChange(retranslate);

const initialEmptyHint = $("#empty-hint");
if (initialEmptyHint) fillEmptyHint(initialEmptyHint);
loadModels();
loadSessions();
loadPinnedState();

// 左下角的版本号：取自 /api/status，取不到就不显示，不影响使用
fetch("/api/status")
  .then((r) => r.json())
  .then((st) => {
    if (!st.version) return;
    const el = $("#version-label");
    el.textContent = st.version;
    el.title = "Wen Agent " + st.version;
  })
  .catch(() => {});

// 侧栏定期刷新：QQ 远程会话、心跳与定时任务产生的新会话及标题变化自动出现。
// 只刷列表不动消息区，对话进行中（busy）跳过，避免打扰。
setInterval(() => {
  if (!busy) loadSessions();
}, 30000);
inputEl.focus();

// ---- 后台事件的实时通道 ----
//
// /api/chat 的事件流一轮就关，而后台工作（记忆提炼、心跳主动开口这类）在那之后才
// 跑完。这里订阅一条常驻流，服务端推两种事件：
//   notice —— 已落盘的会话注记，按当前会话筛选后追加到消息区；
//   turn   —— 一轮结束，只带会话 id、时间与一小段预览，用来标未读、弹通知。
// 内容都已经落盘，断线期间漏掉的东西刷新页面就能补齐——不需要补发机制。

// handleTurn 处理「一轮结束」：当前会话在前台就把内容取回来、顺手标已读，
// 人不在这个页面上时再弹一条桌面通知。
function handleTurn(n) {
  const inCurrent = n.session_id === currentSession;
  const viewing = inCurrent && !document.hidden;
  // 后台回复不在流式里，必须真正拉回来重画。只对齐指纹会让五秒轮询以为
  // 内容已经上屏，于是这条消息一直不显示。
  if (inCurrent && busy) {
    // 发送/压缩进行中不能重画：先登记待补同步，由独占流程收尾补回这条后台消息。
    syncDirty = true;
  } else if (viewing) {
    syncCurrentSession();
  }
  loadSessions();
  // 只有聊天区不在眼前时才提醒：切到别的标签、最小化、窗口被挡住，或设置页
  // 正盖着它。人就看着聊天时，消息本身已经在屏幕上，再弹通知只会吵。
  if (!chatVisible() || !document.hasFocus()) notifyTurn(n);
}

// notifyTurn 弹一条桌面通知。开关与授权都在浏览器本地：通知是这台设备的事，
// 不该跟着服务端配置走。
function notifyTurn(n) {
  if (localStorage.getItem("wen-notify") !== "on") return;
  if (!("Notification" in window) || Notification.permission !== "granted") return;
  let note;
  try {
    note = new Notification(sessionTitles.get(n.session_id) || t("session.untitled"), {
      body: n.preview || t("notify.body"),
      // 同一会话的通知互相替换，不在系统通知里堆一列
      tag: n.session_id,
    });
  } catch {
    // 某些浏览器在没有安全上下文时会抛错：通知失败不该影响会话列表
    return;
  }
  note.onclick = () => {
    window.focus();
    selectSession(n.session_id);
    note.close();
  };
}

// ---------- 连接状态提示 ----------
// SSE /api/events 断开（error 事件或 readyState 非 OPEN）与浏览器 offline 都算断开；
// 延迟一小段再显示，避免短暂重连时横幅闪烁；恢复（open / online）立即隐藏与复位。
// 重连仍由 EventSource 自带逻辑与 CLOSED 后的 5 秒兜底负责，这里只做状态展示。
let sseDisconnected = false;
let sseOpen = false; // EventSource 是否真正连通：连上就说明服务可达
let browserOnline = navigator.onLine !== false;
let connBannerTimer = null;
let connBannerShown = false;

function connIsDown() {
  // SSE 开着就说明本机服务可用，不因浏览器的离线标志误报；只有 SSE 断开，
  // 或 SSE 还没连上且浏览器也报告离线时才算连接断开。
  return sseDisconnected || (!sseOpen && !browserOnline);
}

function updateConnBanner() {
  const banner = $("#conn-banner");
  if (!banner) return;
  if (connIsDown()) {
    if (connBannerShown || connBannerTimer) return;
    const delay = browserOnline ? 800 : 0;
    connBannerTimer = setTimeout(() => {
      connBannerTimer = null;
      if (!connIsDown() || connBannerShown) return;
      connBannerShown = true;
      banner.classList.remove("hidden");
      showToast(t("conn.offline"), "error");
    }, delay);
  } else {
    if (connBannerTimer) {
      clearTimeout(connBannerTimer);
      connBannerTimer = null;
    }
    if (connBannerShown) {
      connBannerShown = false;
      banner.classList.add("hidden");
    }
  }
}

window.addEventListener("offline", () => {
  browserOnline = false;
  updateConnBanner();
});
window.addEventListener("online", () => {
  browserOnline = true;
  updateConnBanner();
  loadSessions();
});
updateConnBanner(); // 页面就是离线打开的：等 SSE 报错或立刻把离线状态显示出来

function subscribeNotices() {
  const es = new EventSource("/api/events");
  es.addEventListener("open", () => {
    sseOpen = true;
    sseDisconnected = false;
    updateConnBanner();
  });
  es.addEventListener("notice", (e) => {
    let n;
    try {
      n = JSON.parse(e.data);
    } catch {
      return;
    }
    handleNoticeEvent(n);
  });
  es.addEventListener("turn", (e) => {
    let n;
    try {
      n = JSON.parse(e.data);
    } catch {
      return;
    }
    if (n.session_id) handleTurn(n);
  });

  // EventSource 自带重连；这里记录断线状态，只在彻底关闭时兜一次底。
  es.addEventListener("error", () => {
    if (es.readyState !== EventSource.OPEN) {
      sseOpen = false;
      sseDisconnected = true;
      updateConnBanner();
    }
    if (es.readyState === EventSource.CLOSED) setTimeout(subscribeNotices, 5000);
  });
}

subscribeNotices();
