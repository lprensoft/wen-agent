"use strict";

// Web UI 的界面文案（中文 / 英文）。
//
// 这里只管**界面外壳**：服务端下发的文字（插件名称与说明、配置项标签、状态行、
// 会话注记）仍旧由服务端给出，目前只有中文，界面原样展示。
//
// 为什么在首屏之前同步加载：文案是填进 DOM 的，晚一步就会先闪一屏旧语言再跳成新的。
// index.html 的 <head> 里用普通 <script src> 引入（解析器阻塞，本地 embed 没有网络成本），
// 挂了键的元素在 HTML 里是**空的**，由解析过程中的观察器就地填好——留着原文的话，
// 解析器会在填好之后再把原文的文本节点追加进去，两份文字叠在一起。
//
// 三态与主题控件同构：auto / zh / en，存 localStorage["wen-lang"]，默认 auto。
// 只存浏览器、不上服务端：同一个服务可能一台电脑一台手机各用一种语言，而服务端配置
// 是共享的。三态也不能压成两态——只存 zh/en 的话，「我从没选过」与「我选了中文」
// 是同一个值，之后改了浏览器语言界面就跟不动了。
//
// 新增界面文案时两种语言一起补：缺键时 t() 回落中文并在控制台留一行，不会静默变空白。

(function () {
  const DICT = {
    zh: {
      // ---- 通用 ----
      "common.save": "保存",
      "common.cancel": "取消",
      "common.close": "关闭",
      "common.back": "返回",
      "common.loading": "加载中…",
      "common.resetDefaults": "恢复默认",
      "common.increase": "增加",
      "common.decrease": "减少",
      "common.unknownError": "未知错误",
      "common.confirm": "确定",
      "common.delete": "删除",

      // ---- 侧栏与会话 ----
      "session.new": "＋ 新会话",
      "session.newTitle": "新建会话",
      "session.untitled": "（新会话）",
      "session.background": "后台",
      "session.unread": "有新消息",
      "notify.body": "有新消息",
      "session.delete": "删除会话",
      "session.deleteConfirm": "删除该会话？",
      "session.search": "搜索会话…",
      "session.noMatch": "没有匹配的会话",
      "session.archived": "已归档",
      "session.archivedToggle": "显示或隐藏已归档会话",
      "session.pin": "置顶会话",
      "session.unpin": "取消置顶",
      "session.pinned": "已置顶",
      "session.rename": "重命名会话",
      "session.renameTitle": "重命名会话",
      "session.renameLabel": "会话标题",
      "session.renameEmpty": "标题不能为空",
      "session.renameFailed": "重命名失败：{msg}",
      "session.archive": "归档会话",
      "session.unarchive": "取消归档",
      "session.deleteTitle": "删除会话",
      "session.deleteFailed": "删除失败：{msg}",
      "session.updateFailed": "操作失败：{msg}",
      "session.cleanupBackground": "清理后台会话（{n}）",
      "session.cleanupTitle": "清理后台会话",
      "session.cleanupConfirm": "将删除 {n} 个由后台创建且从未对话过的会话，以及它们的附件。删除后无法恢复。",
      "session.cleanupAction": "全部删除",
      "session.cleanupFailed": "有 {n} 个会话没能删除。",
      "session.cleanupRequestFailed": "清理后台会话失败：{msg}",
      "settings.open": "设置",
      "theme.title": "界面风格",
      "theme.system": "跟随系统",
      "theme.light": "浅色",
      "theme.dark": "深色",

      // ---- 聊天区 ----
      "chat.empty": "新建或选择一个会话开始对话",
      "chat.state.prefix": "此刻：",
      "chat.state.openTitle": "打开角色状态",
      "chat.placeholder": "输入消息，Enter 发送，Shift+Enter 换行",
      "chat.send": "发送",
      "chat.attachTitle": "添加图片或文件（也可拖拽、粘贴）",
      "chat.imageAlt": "图片",
      "chat.fileFallback": "文件",
      "chat.imageLimit": "一次最多发送 4 张图片。",
      "chat.imageType": "只支持 PNG、JPEG 与 GIF 图片。",
      "chat.imageSize": "单张图片不能超过 5 MB。",
      "chat.imageTotal": "图片总大小不能超过 10 MB。",
      "chat.fileLimit": "一次最多发送 4 个文件。",
      "chat.fileEmpty": "不能发送空文件。",
      "chat.fileSize": "单个文件不能超过 20 MB。",
      "chat.fileTotal": "文件总大小不能超过 40 MB。",
      "chat.downloadFile": "下载文件",
      "chat.newContent": "有新内容 ↓",
      "chat.copy": "复制",
      "chat.copyMessage": "复制这条消息",
      "chat.copyCode": "复制代码",
      "chat.copied": "已复制",
      "chat.retry": "重试",
      "chat.restoreDraft": "恢复到输入框",
      "chat.discardDraft": "放弃草稿",
      "chat.draftRestoreLimit": "当前已选附件与草稿合并后超出数量或大小限制，请先移除部分附件再恢复。",
      "chat.stop": "停止生成",
      "chat.filterTitle": "选择聊天区显示哪些内容",
      "chat.filterChip": "显示内容",
      "chat.filterHeading": "聊天区显示以下内容",
      "chat.filter.prompt": "发给模型的提示词",
      "chat.filter.promptNote": "调试用",
      "chat.filter.tools": "工具调用",
      "chat.filter.thinking": "思考过程",
      "chat.filter.heartbeat": "心跳唤醒",
      "chat.modelTitle": "切换当前使用的模型",
      "chat.modelUnavailable": "模型不可用",
      "chat.modelNone": "未选择模型",
      "chat.modelChipTitle": "{name}（点击切换）",
      "chat.modelMenuLoading": "模型清单加载中…",
      "chat.modelMenuTitle": "切换模型",
      "chat.modelNoModels": "无模型",
      "chat.modelNoKey": "未配置密钥",
      "chat.modelSwitching": "切换中…",
      "chat.modelSwitchFailed": "切换模型失败：{msg}",

      // ---- 消息区里的各种块 ----
      "block.summary": "📦 历史摘要（已压缩）",
      "block.thinking": "🧠 思考过程",
      "block.tool": "🔧 调用工具",
      "block.toolArgs": "参数: ",
      "block.toolResult": "结果: ",
      "block.toolRunning": "执行中…",
      "block.prompt": "📤 发给模型的提示词 ",
      "block.promptSize": "（{n} 条消息，{size}）",
      "block.heartbeat": "💓 心跳唤醒",
      "block.backgroundWake": "⏱ 后台唤醒（{origin}）",
      "block.backgroundWakeSystem": "系统",
      "block.confirmTitle": "需要确认",
      "block.confirmDeny": "拒绝",
      "block.confirmAllow": "允许执行",
      "block.confirmAllowed": "已允许",
      "block.confirmDenied": "已拒绝",
      "block.confirmExpired": "已超时，按拒绝处理",
      "block.confirmSubmitFailed": "提交失败：{msg}",

      "size.chars": "{n} 字符",
      "size.kchars": "{n}k 字符",
      "size.mchars": "{n}M 字符",

      // ---- 一轮对话的过程与收尾 ----
      "chat.compacting": "📦 上下文接近上限，正在自动压缩会话…",
      "chat.compactFailed": "自动压缩失败：{msg}",
      "chat.error": "出错了：{msg}",
      "chat.noText": "（本轮没有文本回复）",
      "chat.requestFailed": "请求失败：{msg}",
      "chat.streamInterrupted": "连接意外中断，回复可能不完整。",
      "chat.stopped": "⏹ 已停止生成",
      "chat.autoCompacted": "✅ 会话已自动压缩",

      // ---- 斜杠命令 ----
      "cmd.statusDesc": "显示 Agent 状态：模型、思考深度、上下文用量、会话 ID、插件状态",
      "cmd.compactDesc": "压缩当前会话为摘要",
      "cmd.unknown": "⚠️ 未知命令：{cmd}\n可用命令：/status、/compact",

      "status.head": "📊 Agent 状态",
      "status.model": "模型：{provider} / {model} · 思考深度 {thinking}",
      "status.session": "当前会话：{count} 条消息，{used} / {total} tokens（占用 {pct}%）",
      "status.sessionApprox": "当前会话：{count} 条消息，约 {used} / {total} tokens（占用 {pct}%）",
      "status.cache": "提示词缓存：命中 {hit} tokens",
      "status.cacheWrite": "提示词缓存：命中 {hit} / 写入 {write} tokens",
      "status.cacheShare": "（占本轮输入 {pct}%）",
      "status.sessionId": "会话 ID：{id}",
      "status.noSession": "当前会话：无（上下文窗口 {total} tokens）",
      "status.budgetHead": "本月用量预算：",
      "status.budgetTokens": "{spent} / {limit} tokens（{pct}%）",
      "status.budgetNoPrice": "（缺少价格，金额上限未生效）",
      "status.budgetCostUnpriced": "（本月有用量没有价格，金额上限未生效）",
      "status.budgetForeign": "（有其他币种的花费未计入 {currency} 上限）",
      "status.budgetSkipped": "（{n} 个账本分片读不出来，合计可能偏少）",
      "status.budgetWriteFailed": "（账本写入失败，本月统计可能不完整）",
      "status.budgetUnpriced": "（含 {n} tokens 未定价，金额为估算）",
      "status.budgetInexact": "（金额为估算，可能偏高或偏低）",
      "status.budgetWarn": "（接近上限）",
      "status.budgetExceeded": "（已达上限，后台任务已暂停）",
      "status.budgetExceededAll": "（已达上限，所有请求已暂停）",
      "status.budgetDegraded": "⚠️ 本月用量预算不可用（账本或设置读不出来）",
      "status.budgetNone": "本月未设用量上限",
      "status.failed": "获取状态失败：{msg}",

      "compact.noSession": "⚠️ 没有活动会话，无法压缩",
      "compact.running": "📦 正在压缩会话…",
      "compact.failed": "压缩失败：{msg}",
      "compact.done": "✅ 压缩完成",

      // ---- 设置页外壳 ----
      "settings.title": "设置",
      "settings.nav.general": "通用",
      "settings.nav.state": "角色状态",
      "settings.nav.day": "她的一天",
      "settings.nav.plugins": "插件",
      "settings.nav.access": "访问控制",
      "settings.nav.models": "模型",
      "settings.nav.usage": "用量",

      "settings.general.title": "通用",
      "settings.general.desc": "界面外观设定，只影响本机的浏览器显示，不写入服务端配置。",
      "settings.language.label": "界面语言",
      "settings.language.desc": "只影响本机的浏览器显示，不写入服务端配置。",
      "settings.language.auto": "跟随浏览器",
      "settings.language.zh": "中文",
      "settings.language.en": "English",
      "settings.chatWidth.label": "聊天栏宽度",
      "settings.chatWidth.desc": "消息与输入框所占的栏宽，窗口不够宽时自动收窄。当前 {width}。",
      "settings.notify.label": "桌面通知",
      "settings.notify.desc": "页面切到后台时，角色主动说的话会弹一条系统通知；点它回到那个会话。",
      "settings.notify.blocked": "浏览器没有授予通知权限，去地址栏的站点设置里打开后重新选择。",
      "settings.notify.unsupported": "这个浏览器不支持桌面通知。",
      "settings.notify.on": "开",
      "settings.notify.off": "关",
      "settings.chatWidth.narrow": "窄",
      "settings.chatWidth.medium": "中",
      "settings.chatWidth.wide": "宽",

      // ---- 插件 ----
      "settings.plugins.title": "插件",
      "settings.plugins.desc": "开关立即生效并持久化，作用于下一次对话请求。",
      "settings.state.title": "角色状态",
      "settings.state.desc": "角色此刻在哪、记得什么、状态如何。带修改入口的条目可以直接改，改动从下一轮对话起生效；它不会改写角色设定。",
      "settings.state.refresh": "刷新",
      "settings.state.readonly": "带按钮的条目可直接改",
      "settings.state.loadFailed": "读取失败：{msg}",
      "settings.state.editFailed": "修改失败：{msg}",
      "settings.state.empty": "还没有可显示的状态。启用角色相关的插件并聊几句，这里会慢慢长出来。",
      "settings.state.more": "还有 {n} 条",
      "settings.state.truncated": "内容过多，部分已省略。",
      "settings.state.domain": "域：{name}",
      "settings.state.shared": "共享",
      "settings.state.others": "其它域（{n}）",
      "settings.day.title": "她的一天",
      "settings.day.desc": "按天回看她这一天：已收束的日记、日程归档、生活事件、心情变化与身体状况。记录只读，带「在角色状态里修改」的条目可跳回去改；查看不会调用模型。",
      "settings.day.prev": "前一天",
      "settings.day.next": "后一天",
      "settings.day.today": "今天",
      "settings.day.refresh": "刷新",
      "settings.day.dateLabel": "选择日期",
      "settings.day.loadFailed": "读取失败：{msg}",
      "settings.day.empty": "这一天还没有留下记录。",
      "settings.day.diaryTitle": "日记",
      "settings.day.todayPending": "今天还在进行中，这里展示目前已有的记录。",
      "settings.day.count": "共 {n} 条记录",
      "settings.day.truncated": "记录过多，部分已省略。",
      "settings.day.others": "其他故事线（{n}）",
      "settings.day.editInState": "在角色状态里修改",
      "settings.day.editNotFound": "这条记录已不在角色状态页可修改的范围内。",
      "settings.day.editLoadFailed": "读取这条记录失败：{msg}",
      "settings.day.source.memory": "记忆",
      "settings.day.source.life_event": "生活事件",
      "settings.day.source.agenda": "日程",
      "settings.day.source.mood": "心情",
      "settings.day.source.health": "健康",
      "settings.plugins.loadFailed": "加载插件列表失败：{msg}",
      "settings.plugins.configure": "配置",
      "settings.plugins.source.builtin": "内置",
      "settings.plugins.source.external": "外源",
      "settings.plugins.hasPrompt": "注入提示词",
      "settings.plugins.blocked": "需先启用 {names}",
      "settings.plugins.blockedTitle": "该插件依赖 {names}，需要先启用后才能打开",
      "settings.plugins.initFailed": "初始化失败",
      "settings.plugins.configNotApplied": "配置未生效",
      "settings.plugins.requires": "依赖 {names}",
      "settings.plugins.conflicts": "与 {names} 能力相抵",
      "settings.plugins.tools": "工具：{names}",
      "settings.plugins.toggleFailed": "切换插件失败：{msg}",
      "settings.plugins.configModalTitle": "插件配置",
      "settings.plugins.configTitle": "{name} · 配置",
      "settings.plugins.saveFailed": "保存失败：{msg}",
      "settings.plugins.range": "取值范围 {min} ~ {max}。",
      "settings.plugins.min": "不小于 {min}。",
      "settings.plugins.max": "不大于 {max}。",
      "settings.plugins.actionModalTitle": "插件操作",
      "settings.plugins.actionStarting": "正在开始…",
      "settings.plugins.actionStartFailed": "操作启动失败：{msg}",
      "settings.plugins.actionExpired": "登录已失效（服务可能已重启），请刷新页面重新登录。",
      "settings.plugins.actionPollFailed": "查询进展失败：{msg}",
      "settings.plugins.actionRetrying": "（与服务的连接中断，正在重试…）",

      // ---- 访问控制 ----
      "settings.access.title": "访问控制",
      "settings.access.desc": "来自本机的访问免登录，其它来源需要口令。口令存于 <配置目录>/auth.json，不写入 config.yaml。",
      "access.current": "当前口令",
      "access.new": "新口令",
      "access.newDesc": "至少 8 位。留空并保存表示清除口令（仅在只监听本机时允许）。",
      "access.confirm": "确认新口令",
      "access.logout": "退出登录",
      "access.envManaged": "口令由环境变量 WEN_AUTH_PASSWORD 提供，此处无法修改。",
      "access.noPassword": "尚未设置口令。服务当前只监听本机，配置了对外监听也会被降级——设置口令并重启后才会真正对外提供服务。",
      "access.allLogin": "已设置口令，所有来源（包括本机）都需要登录。",
      "access.loopbackFree": "已设置口令。本机访问免登录，其它来源需要登录。",
      "access.localOnly": "已设置口令，但当前只监听本机，外部访问不到。",
      "access.stateFailed": "读取访问控制状态失败：{msg}",
      "access.mismatch": "两次输入的新口令不一致",
      "access.saveFailed": "保存失败",
      "access.saveFailedMsg": "保存失败：{msg}",

      // ---- 模型配置 ----
      "settings.models.title": "模型",
      "settings.models.desc": "改动写入 <配置目录>/models.json，保存后下一次对话请求即生效。",
      "models.addProvider": "＋ 新增提供商",
      "models.loadFailed": "加载模型配置失败：{msg}",
      "models.current": "当前使用：",
      "models.currentNone": "未选择",
      "models.fromConfig": "来自配置文件",
      "models.editProvider": "编辑提供商",
      "models.deleteProvider": "删除提供商",
      "models.metaWithKey": "{url}  ·  API Key {masked}",
      "models.metaNoKey": "{url}  ·  未配置 API Key",
      "models.empty": "暂无模型",
      "models.addModel": "＋ 添加模型",
      "models.inUse": "当前使用中",
      "models.switchTo": "点击切换到该模型",
      "models.editModel": "编辑模型",
      "models.deleteModel": "删除模型",
      "models.switchFailed": "切换模型失败：{msg}",
      "models.deleteProviderConfirm": "确定删除提供商「{name}」？",
      "models.deleteModelConfirm": "确定删除模型「{id}」？",
      "models.deleteFailed": "删除失败：{msg}",
      "models.fallbacks": "备用模型",
      "models.addFallback": "＋ 添加备用模型",
      "models.fallbacksDesc": "主模型遇到限流、服务端故障或网络问题时按顺序尝试；配置错误、内容拦截与普通请求错误不会切换。",
      "models.fallbackEmpty": "尚未配置备用模型",
      "models.fallbackProvider": "提供商",
      "models.fallbackModel": "模型",
      "models.fallbackUp": "上移",
      "models.fallbackDown": "下移",
      "models.fallbackRemove": "移除",
      "models.fallbackNoMore": "没有其他可用的模型了",
      "models.fallbackNoUsable": "没有可用作备用模型的组合，请先为提供商配置 API Key（本机服务除外）",
      "models.fallbacksSaveFailed": "保存备用模型失败：{msg}",

      // ---- 用量与预算 ----
      "settings.usage.title": "用量",
      "settings.usage.desc": "按自然月统计的请求与估算花费，数据来自本机用量账本。金额按你在模型里填的单价估算，仅供参考，不作为账单。",
      "settings.usage.month": "月份",
      "settings.usage.refresh": "刷新",
      "settings.usage.loadFailed": "读取用量失败：{msg}",
      "settings.usage.requests": "请求数",
      "settings.usage.tokens": "输入 / 输出 tokens",
      "settings.usage.cacheHit": "缓存命中率",
      "settings.usage.cost": "估算金额",
      "settings.usage.estimate": "含估算项，金额可能偏高或偏低",
      "settings.usage.overflow": "金额超出可表示范围，已截断",
      "settings.usage.overflowMark": "（已截断）",
      "settings.usage.unpriced": "未定价 tokens",
      "settings.usage.unpricedHint": "这些用量没有找到单价，未计入金额",
      "settings.usage.skipped": "读不出的账本分片",
      "settings.usage.skippedHint": "这部分用量缺失，合计可能偏少",
      "settings.usage.budgetTitle": "月度预算",
      "settings.usage.budgetMissing": "这次运行没有预算判定，下面的设置仍可保存。",
      "settings.usage.budgetOtherMonth": "预算按当前月（{month}）统计，与上面选的月份无关。",
      "settings.usage.budgetStale": "usage.json 已变更，运行中的预算仍是旧值；点保存或重启后生效。",
      "settings.usage.budgetSettingsError": "预算设置读不出来，下面是默认值：{msg}",
      "settings.usage.budgetSaveFailed": "保存预算失败：{msg}",
      "settings.usage.tokenInteger": "token 上限必须是非负整数，填 0 表示不设限。",
      "settings.usage.warnInteger": "提醒阈值必须是 0 到 100 之间的整数。",
      "settings.usage.badInput": "数字还没有输完，请修正后再保存。",
      "settings.usage.costNumber": "金额上限必须是非负数字，填 0 表示不设限。",
      "settings.usage.monthlyTokens": "每月 token 上限",
      "settings.usage.monthlyCost": "每月金额上限",
      "settings.usage.noLimitHint": "填 0 表示不设限。",
      "settings.usage.currency": "币种",
      "settings.usage.currencyDesc": "只累计这个币种的花费；别的币种单独统计，不计入上限。",
      "settings.usage.warnPercent": "提醒阈值（%）",
      "settings.usage.warnPercentDesc": "用量达到上限的这个百分比时提醒。",
      "settings.usage.over": "超限后",
      "settings.usage.overDesc": "到限之后怎么办。",
      "settings.usage.overSkip": "暂停后台任务，前台照常",
      "settings.usage.overBlock": "暂停所有请求",
      "settings.usage.budgetNote": "token 与金额任一维度过限都会拦截；金额上限需要模型单价才生效。",
      "settings.usage.chartTitle": "按日用量",
      "settings.usage.chartEmpty": "这个月没有可画的 token 用量。",
      "settings.usage.chartTooltip": "{date}：请求 {requests} 次，{tokens} tokens",
      "settings.usage.bySource": "按来源",
      "settings.usage.byModel": "按模型",
      "settings.usage.tableEmpty": "没有记录",
      "settings.usage.colName": "名称",
      "settings.usage.colRequests": "请求数",
      "settings.usage.colInput": "输入",
      "settings.usage.colOutput": "输出",
      "settings.usage.colCache": "缓存",
      "settings.usage.colCost": "金额",
      "settings.usage.colUnpriced": "未定价",
      "settings.usage.sourceForeground": "网页对话",
      "settings.usage.sourceInternal": "内部任务",
      "settings.usage.sourceUnknown": "未知来源",
      "settings.usage.unknown": "未知",
      "settings.usage.degradedNote": "这份报表不完整：没有账本，或预算设置读不出来。",
      "settings.usage.inexactNote": "有缓存价没填或有用量未定价，金额是估算值。",
      "settings.usage.priceNote": "单价在模型编辑里按模型填写；缓存价留空按输入价估算；金额为估算，不作为账单。",

      "embedding.title": "嵌入服务（语义召回）",
      "embedding.desc": "把文字变成向量，让记忆召回能听懂同义的说法（「睡不好」想起「失眠」）。与聊天模型是两套配置；Anthropic 没有嵌入模型，可以选 OpenAI、Voyage 或本机的 Ollama。",
      "embedding.on": "已启用",
      "embedding.off": "未启用",
      "embedding.enable": "启用嵌入服务",
      "embedding.enableDesc": "默认关闭。启用后，记忆的标题、摘要与正文开头，以及你每一句话，都会发给下面这家服务。想把记忆留在本机，请选本机的 Ollama。",
      "embedding.preset": "快速填入",
      "embedding.presetPick": "选一家，自动填好接口、地址与模型…",
      "embedding.type": "接口类型",
      "embedding.typeDesc": "大多数服务（OpenAI、Voyage、硅基流动、智谱、通义千问）选 OpenAI 兼容；本机的 Ollama 选原生接口。",
      "embedding.baseUrl": "服务地址",
      "embedding.baseUrlDesc": "OpenAI 兼容填到 /v1 为止（程序会补上 /embeddings）；Ollama 填 http://localhost:11434，不带 /v1。",
      "embedding.apiKey": "API Key",
      "embedding.apiKeyDesc": "本机服务不需要。换了服务地址后需要重新填写。",
      "embedding.model": "模型",
      "embedding.modelDesc": "本机 Ollama 要先 ollama pull 这个模型。中文建议选多语言模型（如 bge-m3）。",
      "embedding.dimensions": "向量维度（可选）",
      "embedding.dimensionsDefault": "留空用模型默认值",
      "embedding.dimensionsDesc": "只有支持降维的模型才认。改了模型或维度，已建好的记忆向量会在后台自动重建。",
      "embedding.loadFailed": "加载嵌入服务配置失败：{msg}",
      "embedding.saved": "已保存，立即生效。",
      "embedding.saveFailed": "保存失败：{msg}",
      "embedding.testOk": "连接正常（向量维度 {dimensions}）",

      "preset.modalTitle": "选择提供商",
      "preset.hint": "挑一家即可，地址与常用模型都已填好，你只要补上 API Key。",
      "preset.custom": "自定义",
      "preset.customDesc": "上面没有你要的那家，手工填写地址与参数。",
      "preset.getKey": "去 {name} 拿 API Key",
      "preset.noKeyNeeded": "本机服务，不需要密钥",

      "provider.modalTitle": "提供商",
      "provider.edit": "编辑提供商 · {name}",
      "provider.add": "新增提供商",
      "provider.name": "名称",
      "provider.nameDesc": "列表中显示的名字，需唯一。",
      "provider.type": "API 模式",
      "provider.typeDesc": "Anthropic 模式使用 Messages API；OpenAI 兼容适用于 DeepSeek 等服务。",
      "provider.protocol": "线上协议",
      "provider.protocolDesc": "OpenAI 兼容服务的接口形态。只有确认对方实现了 /v1/responses 才选 Responses API；否则保持 Chat Completions。",
      "provider.dialect": "思考参数方言",
      "provider.dialectDesc": "各家 OpenAI 兼容接口的思考/推理参数写法不同：DeepSeek 用 thinking+reasoning_effort，MiniMax 用 adaptive+reasoning_split，Qwen 用 enable_thinking。选错会被对方 API 以 400 拒绝或思考内容混入正文。",
      "provider.baseUrl": "Base URL",
      "provider.baseUrlDesc": "服务地址，需以 http:// 或 https:// 开头。",
      "provider.apiKey": "API Key",
      "provider.apiKeyDesc": "保存在本机 models.json 中，不会提交到仓库。",
      "provider.apiKeyPlaceholder": "留空表示不修改（当前 {masked}）",
      "provider.cache": "提示词缓存",
      "provider.cacheDesc": "开启后把不变的部分（工具、system、已有历史）标为可缓存，命中时这部分按约十分之一的价格计费。未命中的写入要多付约四分之一，因此若对话间隔常常超过几分钟（缓存有效期），关掉更省。",
      "provider.test": "测试连接",
      "provider.testNeedModel": "请先为该提供商添加模型后再测试",
      "provider.testing": "正在测试…",
      "provider.testOk": "连接正常（模型 {model}）",
      "provider.saveFailed": "保存失败：{msg}",

      "model.modalTitle": "模型",
      "model.edit": "编辑模型 · {id}",
      "model.add": "添加模型 · {provider}",
      "model.id": "模型 ID",
      "model.idDesc": "传给 API 的模型 id，例如 deepseek-flash。",
      "model.name": "显示名",
      "model.nameDesc": "列表中显示的名字，留空则显示模型 ID。",
      "model.context": "上下文窗口",
      "model.contextDesc": "token 数，用于裁剪与自动压缩阈值。留空则使用 config.yaml 的全局值。",
      "model.maxTokens": "最大输出 tokens",
      "model.maxTokensDesc": "单次回复的输出上限。留空则使用全局值。",
      "model.thinking": "思考模式",
      "model.thinkingDescAnthropic": "Anthropic 模式下 off 之外的档位映射为 adaptive + effort。",
      "model.thinkingDesc": "off 关闭思考，其余为思考强度。",
      "model.temperature": "temperature",
      "model.temperatureDescAnthropic": "Anthropic 模式忽略此项：当前世代 Claude 模型不接受采样参数。",
      "model.temperatureDesc": "0 ~ 2，思考开启时不生效。留空则使用全局值。",
      "model.followGlobal": "跟随全局（{value}）",
      "model.price.currency": "价格币种",
      "model.price.currencyDesc": "例如 CNY、USD；留空按 CNY 记。",
      "model.price.input": "输入价（每百万 token）",
      "model.price.inputDesc": "未命中缓存的输入 token 单价。",
      "model.price.output": "输出价（每百万 token）",
      "model.price.outputDesc": "输出 token 的单价。",
      "model.price.cacheRead": "缓存读价（每百万 token）",
      "model.price.cacheReadDesc": "命中缓存的输入单价。留空按输入价估算。",
      "model.price.cacheWrite": "缓存写价（每百万 token）",
      "model.price.cacheWriteDesc": "写入缓存的单价。留空按输入价估算。",
      "model.price.cacheOmitted": "按输入价估算",
      "model.price.note": "价格由你手动填写，单位为每百万 token。四项数字都留空表示不为这个模型估算金额，用量会记入「未定价」。",
      "model.price.badgeTitle": "单价 {currency}：输入 {input} / 输出 {output}，每百万 token",
      "model.saveFailed": "保存失败：{msg}",
      "model.priceBadInput": "单价还没有输完，请修正后再保存。",
      "model.stale": "模型已被其他窗口修改或删除，刷新后再试。",
    },

    en: {
      // ---- 通用 ----
      "common.save": "Save",
      "common.cancel": "Cancel",
      "common.close": "Close",
      "common.back": "Back",
      "common.loading": "Loading…",
      "common.resetDefaults": "Restore defaults",
      "common.increase": "Increase",
      "common.decrease": "Decrease",
      "common.unknownError": "unknown error",
      "common.confirm": "OK",
      "common.delete": "Delete",

      // ---- 侧栏与会话 ----
      "session.new": "＋ New chat",
      "session.newTitle": "Start a new chat",
      "session.untitled": "(New chat)",
      "session.background": "Background",
      "session.unread": "New messages",
      "notify.body": "New message",
      "session.delete": "Delete chat",
      "session.deleteConfirm": "Delete this chat?",
      "session.search": "Search chats…",
      "session.noMatch": "No matching chats",
      "session.archived": "Archived",
      "session.archivedToggle": "Show or hide archived chats",
      "session.pin": "Pin chat",
      "session.unpin": "Unpin chat",
      "session.pinned": "Pinned",
      "session.rename": "Rename chat",
      "session.renameTitle": "Rename chat",
      "session.renameLabel": "Chat title",
      "session.renameEmpty": "The title cannot be empty",
      "session.renameFailed": "Couldn't rename: {msg}",
      "session.archive": "Archive chat",
      "session.unarchive": "Unarchive chat",
      "session.deleteTitle": "Delete chat",
      "session.deleteFailed": "Couldn't delete: {msg}",
      "session.updateFailed": "Action failed: {msg}",
      "session.cleanupBackground": "Clean up background chats ({n})",
      "session.cleanupTitle": "Clean up background chats",
      "session.cleanupConfirm": "This deletes {n} background-created chats that were never used for a conversation, along with their attachments. This cannot be undone.",
      "session.cleanupAction": "Delete all",
      "session.cleanupFailed": "{n} chats could not be deleted.",
      "session.cleanupRequestFailed": "Failed to clean up background chats: {msg}",
      "settings.open": "Settings",
      "theme.title": "Appearance",
      "theme.system": "Match system",
      "theme.light": "Light",
      "theme.dark": "Dark",

      // ---- 聊天区 ----
      "chat.empty": "Start a new chat, or pick one from the list",
      "chat.state.prefix": "Now: ",
      "chat.state.openTitle": "Open character state",
      "chat.placeholder": "Type a message. Enter sends, Shift+Enter adds a line",
      "chat.send": "Send",
      "chat.attachTitle": "Attach images or files (or drag and drop, or paste)",
      "chat.imageAlt": "Image",
      "chat.fileFallback": "File",
      "chat.imageLimit": "Up to 4 images per message.",
      "chat.imageType": "Only PNG, JPEG and GIF images are supported.",
      "chat.imageSize": "Each image must be 5 MB or smaller.",
      "chat.imageTotal": "Images must total 10 MB or less.",
      "chat.fileLimit": "Up to 4 files per message.",
      "chat.fileEmpty": "Empty files cannot be sent.",
      "chat.fileSize": "Each file must be 20 MB or smaller.",
      "chat.fileTotal": "Files must total 40 MB or less.",
      "chat.downloadFile": "Download file",
      "chat.newContent": "New messages ↓",
      "chat.copy": "Copy",
      "chat.copyMessage": "Copy this message",
      "chat.copyCode": "Copy code",
      "chat.copied": "Copied",
      "chat.retry": "Retry",
      "chat.restoreDraft": "Restore to input",
      "chat.discardDraft": "Discard draft",
      "chat.draftRestoreLimit": "Restoring this draft would exceed the attachment count or size limits; remove some attachments first.",
      "chat.stop": "Stop generating",
      "chat.filterTitle": "Choose what the chat area shows",
      "chat.filterChip": "Show",
      "chat.filterHeading": "Show these in the chat area",
      "chat.filter.prompt": "Prompt sent to the model",
      "chat.filter.promptNote": "for debugging",
      "chat.filter.tools": "Tool calls",
      "chat.filter.thinking": "Thinking",
      "chat.filter.heartbeat": "Heartbeat wake-ups",
      "chat.modelTitle": "Switch the model in use",
      "chat.modelUnavailable": "Models unavailable",
      "chat.modelNone": "No model selected",
      "chat.modelChipTitle": "{name} (click to switch)",
      "chat.modelMenuLoading": "Loading models…",
      "chat.modelMenuTitle": "Switch model",
      "chat.modelNoModels": "no models",
      "chat.modelNoKey": "no API key",
      "chat.modelSwitching": "Switching…",
      "chat.modelSwitchFailed": "Couldn't switch model: {msg}",

      // ---- 消息区里的各种块 ----
      "block.summary": "📦 Earlier conversation (compacted)",
      "block.thinking": "🧠 Thinking",
      "block.tool": "🔧 Tool call",
      "block.toolArgs": "Arguments: ",
      "block.toolResult": "Result: ",
      "block.toolRunning": "Running…",
      "block.prompt": "📤 Prompt sent to the model ",
      "block.promptSize": function (v) {
        return "(" + (v.n === 1 ? "1 message" : v.n + " messages") + ", " + v.size + ")";
      },
      "block.heartbeat": "💓 Heartbeat wake-up",
      "block.backgroundWake": "⏱ Background wake-up ({origin})",
      "block.backgroundWakeSystem": "system",
      "block.confirmTitle": "Confirmation needed",
      "block.confirmDeny": "Deny",
      "block.confirmAllow": "Allow",
      "block.confirmAllowed": "Allowed",
      "block.confirmDenied": "Denied",
      "block.confirmExpired": "Timed out, treated as denied",
      "block.confirmSubmitFailed": "Couldn't submit: {msg}",

      "size.chars": "{n} chars",
      "size.kchars": "{n}k chars",
      "size.mchars": "{n}M chars",

      // ---- 一轮对话的过程与收尾 ----
      "chat.compacting": "📦 The context is near its limit, compacting the conversation…",
      "chat.compactFailed": "Automatic compaction failed: {msg}",
      "chat.error": "Something went wrong: {msg}",
      "chat.noText": "(no text in this reply)",
      "chat.requestFailed": "Request failed: {msg}",
      "chat.streamInterrupted": "The connection ended unexpectedly; the reply may be incomplete.",
      "chat.stopped": "⏹ Generation stopped",
      "chat.autoCompacted": "✅ The conversation was compacted",

      // ---- 斜杠命令 ----
      "cmd.statusDesc": "Show agent status: model, thinking depth, context usage, chat ID, plugin status",
      "cmd.compactDesc": "Compact this conversation into a summary",
      "cmd.unknown": "⚠️ Unknown command: {cmd}\nAvailable commands: /status, /compact",

      "status.head": "📊 Agent status",
      "status.model": "Model: {provider} / {model} · thinking {thinking}",
      "status.session": function (v) {
        return "This chat: " + (v.count === 1 ? "1 message" : v.count + " messages") +
          ", " + v.used + " / " + v.total + " tokens (" + v.pct + "% of the window)";
      },
      "status.sessionApprox": function (v) {
        return "This chat: " + (v.count === 1 ? "1 message" : v.count + " messages") +
          ", about " + v.used + " / " + v.total + " tokens (" + v.pct + "% of the window)";
      },
      "status.cache": "Prompt cache: {hit} tokens read",
      "status.cacheWrite": "Prompt cache: {hit} tokens read, {write} written",
      "status.cacheShare": " ({pct}% of this request's input)",
      "status.sessionId": "Chat ID: {id}",
      "status.noSession": "No active chat (context window {total} tokens)",
      "status.budgetHead": "This month's usage budget: ",
      "status.budgetTokens": "{spent} / {limit} tokens ({pct}%)",
      "status.budgetNoPrice": " (no model prices yet; the cost limit is not in effect)",
      "status.budgetCostUnpriced": " (this month's usage has no prices; the cost limit is not in effect)",
      "status.budgetForeign": " (spending in other currencies is not counted toward the {currency} limit)",
      "status.budgetSkipped": " (unreadable ledger shards: {n}; the total may be low)",
      "status.budgetWriteFailed": " (the ledger write failed; this month's totals may be incomplete)",
      "status.budgetUnpriced": " (incl. unpriced tokens: {n}; amount is an estimate)",
      "status.budgetInexact": " (amount is an estimate; it may be high or low)",
      "status.budgetWarn": " (nearing the limit)",
      "status.budgetExceeded": " (limit reached; background tasks are paused)",
      "status.budgetExceededAll": " (limit reached; all requests are paused)",
      "status.budgetDegraded": "⚠️ This month's usage budget is unavailable (the ledger or settings cannot be read)",
      "status.budgetNone": "No usage limit set for this month",
      "status.failed": "Couldn't read the status: {msg}",

      "compact.noSession": "⚠️ No active chat to compact",
      "compact.running": "📦 Compacting the conversation…",
      "compact.failed": "Compaction failed: {msg}",
      "compact.done": "✅ Compaction finished",

      // ---- 设置页外壳 ----
      "settings.title": "Settings",
      "settings.nav.general": "General",
      "settings.nav.state": "Character state",
      "settings.nav.day": "Her day",
      "settings.nav.plugins": "Plugins",
      "settings.nav.access": "Access",
      "settings.nav.models": "Models",
      "settings.nav.usage": "Usage",

      "settings.general.title": "General",
      "settings.general.desc": "Appearance settings. They apply to this browser only and are never written to the server config.",
      "settings.language.label": "Language",
      "settings.language.desc": "Applies to this browser only; nothing is written to the server.",
      "settings.language.auto": "Follow browser",
      "settings.language.zh": "中文",
      "settings.language.en": "English",
      "settings.chatWidth.label": "Chat column width",
      "settings.chatWidth.desc": "How wide the messages and the composer are. Narrows on its own when the window is too small. Currently {width}.",
      "settings.notify.label": "Desktop notifications",
      "settings.notify.desc": "When the page is in the background, a message the character starts on its own shows a system notification. Click it to open that chat.",
      "settings.notify.blocked": "The browser has not granted notification permission. Allow it in the site settings, then choose again.",
      "settings.notify.unsupported": "This browser does not support desktop notifications.",
      "settings.notify.on": "On",
      "settings.notify.off": "Off",
      "settings.chatWidth.narrow": "Narrow",
      "settings.chatWidth.medium": "Medium",
      "settings.chatWidth.wide": "Wide",

      // ---- 插件 ----
      "settings.plugins.title": "Plugins",
      "settings.plugins.desc": "Switches take effect at once and are remembered; they apply from the next request on.",
      "settings.state.title": "Character state",
      "settings.state.desc": "Where the character is, what it remembers, and how it is doing. Entries with an edit control can be corrected directly; changes apply from the next turn and never rewrite the character sheet.",
      "settings.state.refresh": "Refresh",
      "settings.state.readonly": "Entries with buttons can be edited",
      "settings.state.loadFailed": "Could not load: {msg}",
      "settings.state.editFailed": "Could not save: {msg}",
      "settings.state.empty": "Nothing to show yet. Enable the character plugins and chat a little; this page fills in over time.",
      "settings.state.more": "{n} more",
      "settings.state.truncated": "Too much to show; some content was omitted.",
      "settings.state.domain": "Domain: {name}",
      "settings.state.shared": "Shared",
      "settings.state.others": "Other domains ({n})",
      "settings.day.title": "Her day",
      "settings.day.desc": "Look back on one day at a time: settled diary entries, archived schedule, life events, mood changes and health. Entries are read-only; ones with \"Edit in Character state\" jump back there. Viewing makes no model calls.",
      "settings.day.prev": "Previous day",
      "settings.day.next": "Next day",
      "settings.day.today": "Today",
      "settings.day.refresh": "Refresh",
      "settings.day.dateLabel": "Pick a date",
      "settings.day.loadFailed": "Couldn't load this day: {msg}",
      "settings.day.empty": "Nothing was recorded on this day.",
      "settings.day.diaryTitle": "Diary",
      "settings.day.todayPending": "Today is still in progress; this shows what has been recorded so far.",
      "settings.day.count": "{n} entries",
      "settings.day.truncated": "Too many entries; some were omitted.",
      "settings.day.others": "Other storylines ({n})",
      "settings.day.editInState": "Edit in Character state",
      "settings.day.editNotFound": "That entry is no longer editable on the Character state page.",
      "settings.day.editLoadFailed": "Couldn't load this entry: {msg}",
      "settings.day.source.memory": "Memory",
      "settings.day.source.life_event": "Life event",
      "settings.day.source.agenda": "Agenda",
      "settings.day.source.mood": "Mood",
      "settings.day.source.health": "Health",
      "settings.plugins.loadFailed": "Couldn't load the plugin list: {msg}",
      "settings.plugins.configure": "Configure",
      "settings.plugins.source.builtin": "Built-in",
      "settings.plugins.source.external": "External",
      "settings.plugins.hasPrompt": "Adds to the prompt",
      "settings.plugins.blocked": "Enable {names} first",
      "settings.plugins.blockedTitle": "This plugin depends on {names}. Enable those before turning it on.",
      "settings.plugins.initFailed": "Failed to start",
      "settings.plugins.configNotApplied": "Settings not applied",
      "settings.plugins.requires": "Needs {names}",
      "settings.plugins.conflicts": "Overlaps with {names}",
      "settings.plugins.tools": "Tools: {names}",
      "settings.plugins.toggleFailed": "Couldn't switch the plugin: {msg}",
      "settings.plugins.configModalTitle": "Plugin settings",
      "settings.plugins.configTitle": "{name} · settings",
      "settings.plugins.saveFailed": "Couldn't save: {msg}",
      "settings.plugins.range": "Between {min} and {max}.",
      "settings.plugins.min": "At least {min}.",
      "settings.plugins.max": "At most {max}.",
      "settings.plugins.actionModalTitle": "Plugin action",
      "settings.plugins.actionStarting": "Starting…",
      "settings.plugins.actionStartFailed": "Couldn't start the action: {msg}",
      "settings.plugins.actionExpired": "Your login expired (the service may have restarted). Reload the page and sign in again.",
      "settings.plugins.actionPollFailed": "Couldn't read the progress: {msg}",
      "settings.plugins.actionRetrying": "(Lost the connection to the service, retrying…)",

      // ---- 访问控制 ----
      "settings.access.title": "Access",
      "settings.access.desc": "Requests from this machine skip the login; anything else needs the password. The password lives in <config dir>/auth.json, not in config.yaml.",
      "access.current": "Current password",
      "access.new": "New password",
      "access.newDesc": "At least 8 characters. Save it empty to remove the password, which is allowed only while the service listens on this machine alone.",
      "access.confirm": "Confirm new password",
      "access.logout": "Sign out",
      "access.envManaged": "The password comes from the WEN_AUTH_PASSWORD environment variable and cannot be changed here.",
      "access.noPassword": "No password set. The service listens on this machine only — an external listen address is downgraded until a password exists. Set one and restart to serve other hosts.",
      "access.allLogin": "Password set. Every request, including from this machine, has to sign in.",
      "access.loopbackFree": "Password set. Requests from this machine skip the login; anything else has to sign in.",
      "access.localOnly": "Password set, but the service listens on this machine only, so nothing outside can reach it.",
      "access.stateFailed": "Couldn't read the access settings: {msg}",
      "access.mismatch": "The two new passwords don't match",
      "access.saveFailed": "Couldn't save",
      "access.saveFailedMsg": "Couldn't save: {msg}",

      // ---- 模型配置 ----
      "settings.models.title": "Models",
      "settings.models.desc": "Changes go to <config dir>/models.json and take effect from the next request on.",
      "models.addProvider": "＋ Add provider",
      "models.loadFailed": "Couldn't load the model settings: {msg}",
      "models.current": "In use: ",
      "models.currentNone": "none",
      "models.fromConfig": "from config file",
      "models.editProvider": "Edit provider",
      "models.deleteProvider": "Delete provider",
      "models.metaWithKey": "{url}  ·  API key {masked}",
      "models.metaNoKey": "{url}  ·  no API key",
      "models.empty": "No models yet",
      "models.addModel": "＋ Add model",
      "models.inUse": "Currently in use",
      "models.switchTo": "Click to switch to this model",
      "models.editModel": "Edit model",
      "models.deleteModel": "Delete model",
      "models.switchFailed": "Couldn't switch model: {msg}",
      "models.deleteProviderConfirm": "Delete the provider “{name}”?",
      "models.deleteModelConfirm": "Delete the model “{id}”?",
      "models.deleteFailed": "Couldn't delete: {msg}",
      "models.fallbacks": "Backup models",
      "models.addFallback": "＋ Add backup model",
      "models.fallbacksDesc": "Tried in order when the main model is rate-limited, fails at the provider, or has a network problem. Configuration errors, content filters and ordinary request errors do not switch.",
      "models.fallbackEmpty": "No backup models yet",
      "models.fallbackProvider": "Provider",
      "models.fallbackModel": "Model",
      "models.fallbackUp": "Move up",
      "models.fallbackDown": "Move down",
      "models.fallbackRemove": "Remove",
      "models.fallbackNoMore": "No other models are available",
      "models.fallbackNoUsable": "No usable backup model yet; configure an API key for the provider first (local services excepted)",
      "models.fallbacksSaveFailed": "Couldn't save the backup models: {msg}",

      // ---- Usage and budget ----
      "settings.usage.title": "Usage",
      "settings.usage.desc": "Requests and estimated spending per calendar month, from the local usage ledger. Amounts are estimated from the prices you enter on each model and are not a bill.",
      "settings.usage.month": "Month",
      "settings.usage.refresh": "Refresh",
      "settings.usage.loadFailed": "Couldn't load usage: {msg}",
      "settings.usage.requests": "Requests",
      "settings.usage.tokens": "Input / output tokens",
      "settings.usage.cacheHit": "Cache hit rate",
      "settings.usage.cost": "Estimated cost",
      "settings.usage.estimate": "Includes estimates; the amount may be high or low",
      "settings.usage.overflow": "The amount exceeds the representable range and has been truncated",
      "settings.usage.overflowMark": "(truncated)",
      "settings.usage.unpriced": "Unpriced tokens",
      "settings.usage.unpricedHint": "No price matched this usage, so it is not included in the cost",
      "settings.usage.skipped": "Unreadable ledger shards",
      "settings.usage.skippedHint": "Usage in those shards is missing, so totals may be low",
      "settings.usage.budgetTitle": "Monthly budget",
      "settings.usage.budgetMissing": "No budget check is active in this run; you can still save the settings below.",
      "settings.usage.budgetOtherMonth": "The budget follows the current month ({month}), not the month selected above.",
      "settings.usage.budgetStale": "usage.json changed on disk; the running budget still uses the old values. Save the settings or restart to apply.",
      "settings.usage.budgetSettingsError": "The budget settings could not be read; the defaults are shown: {msg}",
      "settings.usage.budgetSaveFailed": "Couldn't save the budget: {msg}",
      "settings.usage.tokenInteger": "The token limit must be a non-negative whole number; 0 means no limit.",
      "settings.usage.warnInteger": "The warn threshold must be a whole number from 0 to 100.",
      "settings.usage.badInput": "That number isn't finished yet; fix it before saving.",
      "settings.usage.costNumber": "The cost limit must be a non-negative number; 0 means no limit.",
      "settings.usage.monthlyTokens": "Monthly token limit",
      "settings.usage.monthlyCost": "Monthly cost limit",
      "settings.usage.noLimitHint": "0 means no limit.",
      "settings.usage.currency": "Currency",
      "settings.usage.currencyDesc": "Only spending in this currency counts toward the limit; other currencies are tracked separately.",
      "settings.usage.warnPercent": "Warn threshold (%)",
      "settings.usage.warnPercentDesc": "Warn once usage reaches this percentage of the limit.",
      "settings.usage.over": "When the limit is reached",
      "settings.usage.overDesc": "What happens once a limit is hit.",
      "settings.usage.overSkip": "Pause background tasks; foreground continues",
      "settings.usage.overBlock": "Pause all requests",
      "settings.usage.budgetNote": "Either limit blocks requests once reached. The cost limit only works once models have prices.",
      "settings.usage.chartTitle": "Daily usage",
      "settings.usage.chartEmpty": "No token volume to draw for this month.",
      "settings.usage.chartTooltip": "{date}: requests {requests}, tokens {tokens}",
      "settings.usage.bySource": "By source",
      "settings.usage.byModel": "By model",
      "settings.usage.tableEmpty": "No records",
      "settings.usage.colName": "Name",
      "settings.usage.colRequests": "Requests",
      "settings.usage.colInput": "Input",
      "settings.usage.colOutput": "Output",
      "settings.usage.colCache": "Cache",
      "settings.usage.colCost": "Cost",
      "settings.usage.colUnpriced": "Unpriced",
      "settings.usage.sourceForeground": "Web chat",
      "settings.usage.sourceInternal": "Internal tasks",
      "settings.usage.sourceUnknown": "Unknown source",
      "settings.usage.unknown": "Unknown",
      "settings.usage.degradedNote": "This report is incomplete: the ledger is unavailable or the budget settings could not be read.",
      "settings.usage.inexactNote": "Some cache prices are missing or some usage has no price; the amounts are estimates.",
      "settings.usage.priceNote": "Prices are set per model in the model editor. Leave the cache prices blank to estimate them from the input price. Amounts are estimates, not a bill.",

      "embedding.title": "Embedding service (semantic recall)",
      "embedding.desc": "Turns text into vectors so memory recall understands a different way of saying the same thing (\"can't sleep\" recalls \"insomnia\"). It is configured separately from the chat model. Anthropic has no embedding model; pick OpenAI, Voyage, or Ollama on this machine.",
      "embedding.on": "Enabled",
      "embedding.off": "Not enabled",
      "embedding.enable": "Enable the embedding service",
      "embedding.enableDesc": "Off by default. Once on, the title, summary and opening of each memory, and every message you send, go to the service below. To keep memories on this machine, choose Ollama running locally.",
      "embedding.preset": "Quick fill",
      "embedding.presetPick": "Pick one to fill in the interface, address and model…",
      "embedding.type": "Interface",
      "embedding.typeDesc": "Most services (OpenAI, Voyage, SiliconFlow, Zhipu, Qwen) use OpenAI-compatible; local Ollama uses its native interface.",
      "embedding.baseUrl": "Service address",
      "embedding.baseUrlDesc": "For OpenAI-compatible, stop at /v1 (/embeddings is added for you). For Ollama use http://localhost:11434, without /v1.",
      "embedding.apiKey": "API key",
      "embedding.apiKeyDesc": "Not needed for a local service. Enter it again after changing the service address.",
      "embedding.model": "Model",
      "embedding.modelDesc": "With Ollama, run ollama pull for this model first. For Chinese, prefer a multilingual model such as bge-m3.",
      "embedding.dimensions": "Vector dimensions (optional)",
      "embedding.dimensionsDefault": "Leave blank for the model's default",
      "embedding.dimensionsDesc": "Only models that support reducing dimensions honor this. After changing the model or dimensions, existing memory vectors are rebuilt in the background.",
      "embedding.loadFailed": "Couldn't load the embedding settings: {msg}",
      "embedding.saved": "Saved. It takes effect immediately.",
      "embedding.saveFailed": "Couldn't save: {msg}",
      "embedding.testOk": "The connection works ({dimensions} dimensions)",

      "preset.modalTitle": "Choose a provider",
      "preset.hint": "Pick one and the address and common models are filled in for you — all you add is an API key.",
      "preset.custom": "Custom",
      "preset.customDesc": "Not listed above? Enter the address and settings yourself.",
      "preset.getKey": "Get an API key from {name}",
      "preset.noKeyNeeded": "Runs on this machine — no key needed",

      "provider.modalTitle": "Provider",
      "provider.edit": "Edit provider · {name}",
      "provider.add": "Add provider",
      "provider.name": "Name",
      "provider.nameDesc": "The name shown in the list. Has to be unique.",
      "provider.type": "API mode",
      "provider.typeDesc": "Anthropic mode uses the Messages API; OpenAI-compatible covers DeepSeek and similar services.",
      "provider.protocol": "Wire protocol",
      "provider.protocolDesc": "The API shape used by this OpenAI-compatible service. Choose Responses API only if it implements /v1/responses; otherwise keep Chat Completions.",
      "provider.dialect": "Thinking parameter dialect",
      "provider.dialectDesc": "OpenAI-compatible services spell the thinking parameters differently: DeepSeek uses thinking+reasoning_effort, MiniMax adaptive+reasoning_split, Qwen enable_thinking. The wrong one is rejected by the API with a 400, or leaks the thinking into the reply.",
      "provider.baseUrl": "Base URL",
      "provider.baseUrlDesc": "The service address. Has to start with http:// or https://.",
      "provider.apiKey": "API key",
      "provider.apiKeyDesc": "Kept in models.json on this machine; never committed to the repository.",
      "provider.apiKeyPlaceholder": "Leave blank to keep the current key ({masked})",
      "provider.cache": "Prompt caching",
      "provider.cacheDesc": "Marks the unchanging part (tools, system prompt, existing history) as cacheable; on a hit that part bills at about a tenth of the price. A miss costs about a quarter extra to write, so if your messages are usually minutes apart — longer than the cache lives — turning this off is cheaper.",
      "provider.test": "Test connection",
      "provider.testNeedModel": "Add a model to this provider before testing",
      "provider.testing": "Testing…",
      "provider.testOk": "The connection works (model {model})",
      "provider.saveFailed": "Couldn't save: {msg}",

      "model.modalTitle": "Model",
      "model.edit": "Edit model · {id}",
      "model.add": "Add model · {provider}",
      "model.id": "Model ID",
      "model.idDesc": "The id sent to the API, for example deepseek-flash.",
      "model.name": "Display name",
      "model.nameDesc": "The name shown in the list. Leave it blank to show the model ID.",
      "model.context": "Context window",
      "model.contextDesc": "In tokens; drives trimming and the automatic compaction threshold. Leave blank to use the global value from config.yaml.",
      "model.maxTokens": "Max output tokens",
      "model.maxTokensDesc": "The output limit for one reply. Leave blank to use the global value.",
      "model.thinking": "Thinking",
      "model.thinkingDescAnthropic": "In Anthropic mode every level other than off maps to adaptive + effort.",
      "model.thinkingDesc": "off turns thinking off; the rest set how hard it thinks.",
      "model.temperature": "temperature",
      "model.temperatureDescAnthropic": "Ignored in Anthropic mode: current-generation Claude models take no sampling parameters.",
      "model.temperatureDesc": "0 to 2. Has no effect while thinking is on. Leave blank to use the global value.",
      "model.followGlobal": "Global default ({value})",
      "model.price.currency": "Price currency",
      "model.price.currencyDesc": "For example CNY or USD. Blank means CNY.",
      "model.price.input": "Input price (per million tokens)",
      "model.price.inputDesc": "Price per million uncached input tokens.",
      "model.price.output": "Output price (per million tokens)",
      "model.price.outputDesc": "Price per million output tokens.",
      "model.price.cacheRead": "Cache read price (per million tokens)",
      "model.price.cacheReadDesc": "Price for cached input. Leave blank to estimate from the input price.",
      "model.price.cacheWrite": "Cache write price (per million tokens)",
      "model.price.cacheWriteDesc": "Price for writing to the cache. Leave blank to estimate from the input price.",
      "model.price.cacheOmitted": "estimated from input price",
      "model.price.note": "Prices are entered by you, per million tokens. Leave all four numbers blank to skip costing this model; its usage is then counted as unpriced.",
      "model.price.badgeTitle": "Prices in {currency}: input {input} / output {output} per million tokens",
      "model.saveFailed": "Couldn't save: {msg}",
      "model.priceBadInput": "That price isn't finished yet; fix it before saving.",
      "model.stale": "This model was changed or removed in another window. Refresh and try again.",
    },
  };

  // 只认这两种语言；其余一律英文。
  const LOCALES = { zh: "zh-CN", en: "en" };

  // detect 按 navigator.languages 的顺序找第一个认得的语言。用整个列表而不是
  // navigator.language：排在最前的可能是本项目没有的第三种语言，而用户在后面
  // 还列了中文。
  function detect() {
    const list = (navigator.languages && navigator.languages.length)
      ? navigator.languages
      : [navigator.language || ""];
    for (const raw of list) {
      const code = String(raw).toLowerCase();
      // zh-TW / zh-HK 也归中文：繁体读者读简体比读英文近
      if (code === "zh" || code.startsWith("zh-")) return "zh";
      if (code === "en" || code.startsWith("en-")) return "en";
    }
    return "en";
  }

  function readSetting() {
    let v = null;
    try {
      v = localStorage.getItem("wen-lang");
    } catch {
      // 隐私模式下取不到，按默认走
    }
    return v === "zh" || v === "en" ? v : "auto";
  }

  let setting = readSetting();
  let lang = setting === "auto" ? detect() : setting;

  function format(tpl, vars) {
    if (typeof tpl === "function") return tpl(vars || {});
    if (!vars) return tpl;
    return tpl.replace(/\{(\w+)\}/g, (m, k) =>
      Object.prototype.hasOwnProperty.call(vars, k) ? String(vars[k]) : m);
  }

  // t 取一条文案。缺键时回落中文并在控制台留一行——静默显示空白的话，漏译要等到
  // 有人截图才会发现。
  function t(key, vars) {
    const table = DICT[lang] || DICT.zh;
    let tpl = table[key];
    if (tpl === undefined) {
      tpl = DICT.zh[key];
      if (tpl === undefined) {
        console.warn("i18n: 未知文案键", key);
        return key;
      }
      console.warn("i18n: 缺少译文", lang, key);
    }
    return format(tpl, vars);
  }

  // 属性版的键：正文用 data-i18n，其余每个属性一个。textContent 会清空子节点，
  // 因此带图标的按钮把 data-i18n 挂在里面的 <span> 上，外层只挂属性键。
  const ATTR_KEYS = [
    ["data-i18n-title", "title"],
    ["data-i18n-placeholder", "placeholder"],
    ["data-i18n-aria-label", "aria-label"],
  ];
  const SELECTOR = "[data-i18n]," + ATTR_KEYS.map(([a]) => "[" + a + "]").join(",");

  function applyTo(el) {
    if (!el.getAttribute) return;
    const key = el.getAttribute("data-i18n");
    if (key) el.textContent = t(key);
    for (const [attr, target] of ATTR_KEYS) {
      const k = el.getAttribute(attr);
      if (k) el.setAttribute(target, t(k));
    }
  }

  function apply(root) {
    const node = root || document;
    if (node.nodeType === 1) applyTo(node);
    for (const el of node.querySelectorAll(SELECTOR)) applyTo(el);
  }

  function syncHtmlLang() {
    document.documentElement.lang = LOCALES[lang];
  }

  const listeners = [];

  const I18N = {
    lang,
    setting,
    locale: LOCALES[lang],
    t,
    apply,
    // set 切到某一档（auto / zh / en）并就地重刷界面，不需要刷新页面。
    set(next) {
      if (next !== "auto" && next !== "zh" && next !== "en") return;
      setting = next;
      try {
        localStorage.setItem("wen-lang", next);
      } catch {
        // 存不下也让本次切换生效，只是下次打开回到默认
      }
      lang = setting === "auto" ? detect() : setting;
      I18N.lang = lang;
      I18N.setting = setting;
      I18N.locale = LOCALES[lang];
      syncHtmlLang();
      apply(document);
      for (const fn of listeners) {
        try {
          fn();
        } catch (e) {
          console.error("i18n: 重绘回调出错", e);
        }
      }
    },
    onChange(fn) {
      listeners.push(fn);
    },
    // list 把若干名字连成一句里的并列成分：中文用顿号，英文用逗号。
    list(items) {
      return (items || []).join(lang === "zh" ? "、" : ", ");
    },
    // num 按当前语言的习惯给数字加千分位。
    num(n) {
      return Number(n).toLocaleString(LOCALES[lang]);
    },
  };

  window.I18N = I18N;
  window.t = t;

  syncHtmlLang();

  // 解析过程中就地填字：挂了键的元素在 HTML 里是空的，元素一进 DOM 就译好，因此
  // 永远不会先画出一屏旧语言。观察器在 DOMContentLoaded 上撤掉——之后消息区每秒
  // 都在增删节点，没必要一直听着。
  const observer = new MutationObserver((records) => {
    for (const rec of records) {
      for (const node of rec.addedNodes) {
        if (node.nodeType === 1) apply(node);
      }
    }
  });
  observer.observe(document.documentElement, { childList: true, subtree: true });
  document.addEventListener("DOMContentLoaded", () => {
    observer.disconnect();
    apply(document);
  });
})();
