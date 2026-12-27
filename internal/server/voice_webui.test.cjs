// node --test internal/server/voice_webui.test.cjs
// 从真实 app.js 抽取语音气泡渲染、签名与历史渲染函数，在最小 DOM 桩里验证行为。
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const vm = require("node:vm");

const source = readFileSync(join(__dirname, "webui", "app.js"), "utf8").replaceAll("\r", "");

function sliceBetween(startMarker, endMarker) {
  const i = source.indexOf(startMarker);
  assert.notEqual(i, -1, startMarker);
  const j = source.indexOf(endMarker, i + startMarker.length);
  assert.notEqual(j, -1, endMarker);
  return source.slice(i, j);
}

function funcText(name) {
  const start = source.indexOf(`function ${name}(`);
  assert.notEqual(start, -1, name);
  return source.slice(start, source.indexOf("\n}", start) + 2);
}

const code = [
  sliceBetween("function normalizeAnchorText(s) {", "function userAnchorSig(wrap) {"),
  funcText("userAnchorSig"),
  sliceBetween("function makeBlockSig(kind, text, images, files", "function nodeChildren(n) {"),
  funcText("nodeChildren"),
  funcText("contentSig"),
  funcText("bubbleSigFromNode"),
  sliceBetween("function historyBlockSigs(messages) {", "function sameStringList("),
  sliceBetween("function sameStringList(", "// historyMatchesDom"),
  sliceBetween("function addBubble(role, text, images = [], files = [], audios = []) {", "// openImageViewer"),
  sliceBetween("function addSummaryBlock(text, files = [], images = [], audios = []) {", "function addThinkingBlock("),
  sliceBetween("function renderHistory(messages) {", "// ---------- 发送消息 + SSE 流"),
].join("\n");

function makeClassList(initial) {
  const set = new Set(initial || []);
  return {
    set,
    add(...cs) { for (const c of cs) if (c) set.add(c); },
    remove(...cs) { for (const c of cs) set.delete(c); },
    contains(c) { return set.has(c); },
    toggle(c, on) {
      const want = on === undefined ? !set.has(c) : !!on;
      if (want) set.add(c); else set.delete(c);
      return want;
    },
  };
}

function makeEl(tag) {
  const el = {
    tagName: tag === "#text" ? "#TEXT" : tag.toUpperCase(),
    nodeType: tag === "#text" ? 3 : 1,
    childNodes: [],
    parentNode: null,
    parentElement: null,
    classList: makeClassList(),
    attrs: {},
    dataset: {},
    _raw: "",
  };
  Object.defineProperty(el, "className", {
    get() { return [...el.classList.set].join(" "); },
    set(v) {
      el.classList.set.clear();
      for (const c of String(v).split(/\s+/).filter(Boolean)) el.classList.add(c);
    },
  });
  Object.defineProperty(el, "children", {
    get() { return el.childNodes.filter((c) => c.nodeType === 1); },
  });
  Object.defineProperty(el, "textContent", {
    get() {
      if (el.nodeType === 3) return el._raw;
      return el.childNodes.map((c) => c.textContent).join("");
    },
    set(v) {
      for (const c of el.childNodes) { c.parentNode = null; c.parentElement = null; }
      el.childNodes = [];
      if (v !== "" && v !== undefined && v !== null) {
        const tn = makeEl("#text");
        tn._raw = String(v);
        tn.parentNode = el;
        el.childNodes.push(tn);
      }
    },
  });
  el.setAttribute = (k, v) => { el.attrs[k] = String(v); };
  el.addEventListener = () => {};
  el.getAttribute = (k) => (k in el.attrs ? el.attrs[k] : null);
  el.appendChild = (c) => {
    if (c.tagName === "#FRAGMENT") {
      for (const sub of [...c.childNodes]) el.appendChild(sub);
      c.childNodes = [];
      return c;
    }
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = el;
    c.parentElement = el;
    el.childNodes.push(c);
    return c;
  };
  el.removeChild = (c) => {
    const idx = el.childNodes.indexOf(c);
    if (idx >= 0) el.childNodes.splice(idx, 1);
    c.parentNode = null;
    c.parentElement = null;
    return c;
  };
  el.insertBefore = (node, before) => {
    if (!before) return el.appendChild(node);
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = el.childNodes.indexOf(before);
    el.childNodes.splice(idx < 0 ? el.childNodes.length : idx, 0, node);
    node.parentNode = el;
    node.parentElement = el;
    return node;
  };
  el.remove = () => { if (el.parentNode) el.parentNode.removeChild(el); };
  const find = (n, sel, out) => {
    for (const c of n.childNodes) {
      if (c.nodeType !== 1) continue;
      if (sel.startsWith(".") && sel.split(".").filter(Boolean).every((cls) => c.classList.contains(cls))) out.push(c);
      else if (!sel.startsWith(".") && c.tagName === sel.toUpperCase()) out.push(c);
      find(c, sel, out);
    }
    return out;
  };
  el.querySelectorAll = (sel) => find(el, sel, []);
  el.querySelector = (sel) => find(el, sel, [])[0] || null;
  return el;
}

function makeEnv() {
  const document = {
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => {
      const f = makeEl("#fragment");
      f.tagName = "#FRAGMENT";
      return f;
    },
  };
  const messagesEl = makeEl("div");
  const sandbox = {
    document,
    console,
    encodeURIComponent,
    JSON,
    Array,
    Object,
    Map,
    Set,
    String,
    currentSession: "s-1",
    messagesEl,
    t: (k) => (k === "chat.voiceMessage" ? "语音消息" : k),
    renderMarkdown(body, text) {
      body.textContent = text || "";
      body._rendered = text || "";
    },
    formatArgs: (a) => JSON.stringify(a || {}),
    hideHint() {},
    followBottom() {},
    clearMessages() { messagesEl.textContent = ""; messagesEl.childNodes = []; },
    resetShownNotices() {},
    rememberShownNotice() {},
    renderFailedDraft() {},
    renderSessionNotice() {},
    addSummaryBlock: null,
    addSysBlock() {},
    addThinkingBlock() { return makeEl("div"); },
    addToolBlock() { return makeEl("div"); },
    setToolDetail() {},
  };
  sandbox.addSummaryBlock = undefined;
  vm.createContext(sandbox);
  vm.runInContext(code, sandbox);
  // renderHistory 的 summary 分支只在摘要消息时调用；本测试只用助手/用户消息。
  return { sandbox, messagesEl };
}

const sampleAudio = { name: "voice.mp3", stored: "abcd1234.mp3", size: 2048, media_type: "audio/mpeg" };

test("assistant 气泡把语音渲染在正文之前并带 controls 与 aria-label", () => {
  const { sandbox, messagesEl } = makeEnv();
  const bubble = sandbox.addBubble("assistant", "晚上好", [], [], ["/api/sessions/s-1/files/abcd1234.mp3?inline=1"]);
  assert.equal(messagesEl.children.length, 1);
  const box = bubble.querySelector(".bubble-media");
  const body = bubble.querySelector(".bubble-body");
  assert.ok(box && body);
  assert.equal(bubble.children.indexOf(box) < bubble.children.indexOf(body), true, "媒体应在正文之前");
  const players = box.querySelectorAll(".chat-audio");
  assert.equal(players.length, 1);
  const p = players[0];
  assert.equal(p.tagName, "AUDIO");
  assert.equal(p.controls, true);
  assert.equal(p.preload, "none");
  assert.equal(p.src, "/api/sessions/s-1/files/abcd1234.mp3?inline=1");
  assert.equal(p.getAttribute("aria-label"), "语音消息");
  assert.equal(body.textContent, "晚上好");
});

test("签名区分语音数量且 DOM 与历史签名一致", () => {
  const { sandbox } = makeEnv();
  const m0 = { role: "assistant", content: "晚上好", ts: "1" };
  const m1 = { role: "assistant", content: "晚上好", audio: [sampleAudio], ts: "1" };
  const m2 = { role: "assistant", content: "晚上好", audio: [sampleAudio, { ...sampleAudio, stored: "other.mp3" }], ts: "1" };

  const s1 = sandbox.historyBlockSigs([m1])[0];
  const s2 = sandbox.historyBlockSigs([m2])[0];
  assert.equal(sandbox.sameBubbleSig(s1, s2), false, "1 条语音与 2 条语音签名必须不同");

  sandbox.renderHistory([m1]);
  const node1 = sandbox.messagesEl.querySelector(".msg");
  const domSig1 = sandbox.bubbleSigFromNode(node1);
  assert.equal(sandbox.sameBubbleSig(domSig1, s1), true, "渲染后的 DOM 签名应与历史一致");

  sandbox.renderHistory([m2]);
  const node2 = sandbox.messagesEl.children.find((c) => c.classList.contains("msg"));
  assert.equal(sandbox.sameBubbleSig(sandbox.bubbleSigFromNode(node2), s2), true);
  assert.equal(sandbox.sameBubbleSig(sandbox.bubbleSigFromNode(node2), sandbox.historyBlockSigs([m0])[0]), false);
});

test("流式追加语音时复用媒体容器且原播放器节点不被重建", () => {
  const { sandbox } = makeEnv();
  const firstURL = sandbox.fileAudioSrc(sampleAudio.stored);
  const bubble = sandbox.addBubble("assistant", "", [], [], [firstURL]);
  const wrap = bubble.parentElement;
  wrap.dataset.streamTemp = "1";
  const box = bubble.querySelector(".bubble-media");
  const firstPlayer = box.querySelector(".chat-audio");

  // 模拟后续语音与 delta：只往媒体容器追加新 audio，正文只重绘 .bubble-body
  sandbox.addAudios(box, [sandbox.fileAudioSrc("second.mp3")]);
  sandbox.renderMarkdown(sandbox.ensureBubbleBody(bubble), "好呀");
  bubble._rawText = "好呀，听得到吗";
  sandbox.renderMarkdown(sandbox.ensureBubbleBody(bubble), "好呀，听得到吗");

  assert.equal(box.querySelectorAll(".chat-audio").length, 2);
  assert.equal(box.querySelector(".chat-audio"), firstPlayer, "第一条语音节点必须原样保留");
  assert.equal(bubble.querySelector(".bubble-body").textContent, "好呀，听得到吗");

  // done 定稿后从历史重绘仍恰好一条气泡、两条播放器
  delete wrap.dataset.streamTemp;
  const msg = { role: "assistant", content: "好呀，听得到吗", audio: [sampleAudio, { ...sampleAudio, stored: "second.mp3" }], ts: "2" };
  assert.equal(sandbox.sameBubbleSig(sandbox.bubbleSigFromNode(wrap), sandbox.historyBlockSigs([msg])[0]), true);
  sandbox.renderHistory([msg]);
  assert.equal(sandbox.messagesEl.querySelectorAll(".chat-audio").length, 2);
});

test("只有语音没有文字的历史消息也会生成气泡，切会话重进不丢", () => {
  const { sandbox } = makeEnv();
  const msg = { role: "assistant", content: "", audio: [sampleAudio], ts: "3" };
  sandbox.renderHistory([msg]);
  assert.equal(sandbox.messagesEl.querySelectorAll(".msg.assistant").length, 1);
  assert.equal(sandbox.messagesEl.querySelectorAll(".chat-audio").length, 1);
  assert.equal(sandbox.sameBubbleSig(sandbox.bubbleSigFromNode(sandbox.messagesEl.querySelector(".msg")), sandbox.historyBlockSigs([msg])[0]), true);
});
