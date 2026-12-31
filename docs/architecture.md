# 项目结构与插件开发

[← 返回 README](../README.md)　·　中文　·　[English](en/architecture.md)

## 项目结构

```
cmd/wen/                 入口（注册内置插件、装配各层）
internal/config/         配置加载（YAML + ${VAR} 环境变量替换）
internal/llm/            Provider 接口 + OpenAI 兼容（Chat / Responses）/ Anthropic 实现
internal/modelcfg/       模型与提供商配置（models.json 覆盖层，热切换）
internal/agent/          Agent 循环（工具调用 / 思考 / 压缩 / 上下文预算）
internal/usage/          用量账本（按日分片）与月度预算判定，日期按当地日历
internal/backup/         配置目录的备份与恢复（wen export / wen import）
internal/plugin/         插件协议（Plugin / Tool / Configurable / 观察者 / 可见域 / 依赖）+ Manager（开关与聚合）
internal/plugin/builtin/ 内置插件（注册顺序见 cmd/wen/main.go 的 builtinPlugins）
internal/agentplugin/    Agent Plugins 1.0 客户端（读取外源插件包、技能与 MCP 声明）
internal/imbot/          消息通道的公共骨架（分发 / 命令 / 会话绑定 / 确认代理 / 通道路由）
internal/atomicfile/     「写临时文件再改名」的落盘：崩溃不留半个文件，Windows 上改名遇占用会重试
internal/clock/          可替换的「现在几点」：跟着 context 走，评测据此推进时间线
internal/cue/            「开口理由」公告板：产生方按事件投递，心跳开口前按可读域取走
internal/availability/   「忙碌状态」公告板：日程在活动进行中写，心跳与消息通道读
internal/stylecheck/     「助手腔」检测规则与字数 / 句数 / 演绎占比度量，纯函数，style_watch 与 wen eval 共用
internal/mdtext/         markdown 分段与转纯文本，各通道的格式降级共用
internal/textclip/       插件注入文本的预算截断，各插件共用
internal/statustext/     状态输出的措辞，各通道的 /status 共用
internal/i18n/           界面文案语言包（中文源文在代码里，其余语言查表）
internal/prompt/         模型侧提示词与工具文案的语言包
internal/oslocale/       操作系统区域设置
internal/pathsafe/       路径越界检查（符号链接与目录联接）
internal/skillroots/     技能目录的进程级登记处（用户技能与外源插件包技能共用一份清单）
internal/runlock/        配置目录的运行权（wen.runlock，独占锁）与实例登记（wen.lock），
                         wen config 据登记判定在线 / 离线
internal/updater/        自更新：查发布、下载校验、替换可执行文件、重启（三平台各自的做法）
internal/session/        JSONL 会话存储
internal/server/         HTTP API + SSE + 内嵌 Web UI
internal/version/        版本号的唯一来源（界面、/status、启动日志与 exe 属性共用）
tools/                   构建期生成器：genicon（favicon）、genwinres（Windows 版本资源）
```

内置插件的逐个说明见[插件总览](plugins/README.md)。

## 编写插件

实现 `internal/plugin` 的 `Plugin` 接口（`Name` / `Description` / `Init` / `SystemPrompt` / `Tools`），在 `cmd/wen/main.go` 的 `buildPlugins` 注册即可。约定：提示词与描述用中文写，再经 `prompt.T(lang, "键", 中文)` 取用（见[配置与模型](configuration.md#语言)；中文不进语言包，它既是源语言也是兜底），只写功能、不含身份信息；`SystemPrompt()` 返回空串表示不注入；插件名限小写字母、数字与下划线（它会被用来拼持久化目录）。

可选接口（不实现则零成本）：

- `Configurable`（`ConfigFields()`）——声明可配置项，设置页据此生成表单并持久化。字段类型有 `int` / `bool` / `string` / `select` / `text`（多行，渲染成 textarea）。`ActionOnly: true` 的字段只作按钮的操作草稿入参（随 `ActionValues` 传给 `StartAction`），`NormalizeConfig` 跳过它、不落盘、不进未保存脏检查。
- `CompactObserver`（`OnCompact()`）——在会话历史被摘要替换**之前**收到通知，可借此归档或提炼；返回的注记会追加到摘要末尾，从而只落进该会话的历史。事件广播给所有订阅者（`memory` 与 `session_search` 都订阅了它，各做各的事），返回错误只记日志，不阻断压缩。历史带可见域标签时按标签分组，每组一次事件。
- `CompactPrompter`（`CompactPrompt()`）——给压缩摘要的生成提示词追加一段要求（`roleplay` 据此要求摘要保住关系状态、情绪走向与未了的话头）。与 `SystemPrompt` 同契约（廉价、无副作用、不调模型），按域压缩时每组各调一次。
- `ScopeDecider`（`DecideScope()`）与 `TurnPrompter`（`TurnPrompt()`）——见下方「可见域」。
- 操作确认：用 `plugin.ConfirmerFrom(ctx)` 取确认通道，在执行不可逆操作前问一次。第二个返回值为 false 表示当前没有可交互的用户，**不要当作已获同意**；返回 error 同理，拿不到答复不等于得到许可。
- `Dependent`（`Requires()`）——声明必须同时启用的插件。依赖未满足时拒绝启用（开关在界面上置灰），被依赖的插件也无法在依赖方仍启用时关闭。
- `Conflicting`（`Conflicts()`）——声明能力相抵的插件。只告警不阻止。
- `Stoppable`（`Stop()`）——停掉自己起的后台活动。禁用、以新配置重新 `Init`、进程退出三处会调用；只做取消与有界等待，不得等整轮对话跑完。起 goroutine 的插件必须实现它，并保证 `Init` 可重入。
- `TurnObserver`（`OnTurnEnd()`）——观察每轮对话的结束。在收尾的同步路径上广播，实现必须快速返回，耗时工作自行开 goroutine。
- `StatusReporter`（`StatusLines()`）——向状态命令贡献一行运行状况。与 `SystemPrompt` 同契约（廉价、无副作用）。
- `StateReporter`（`State(q)`）——向 Web UI 的「角色状态」页贡献只读快照（记忆索引、今日安排、现场……）。核心只负责收集、分组与限幅，不解释内容；按可见域分块，其它人格域由界面折叠。块可声明 `Pinned`（摘要进聊天页顶部那一行）、`Collapsed`（默认收起）与 `Global`（如心跳，任何人格下都显示），`PinnedOrder` 决定先后；`Manager.State(lang, pinnedOnly)` 只保留置顶块。与 `StatusLines` 同契约（廉价、无副作用），另外要求只读、不调模型、不写盘，且内容绝不进入模型上下文。
- `StateEditor`（`EditState(req)`）——状态页的写入口（可选）。插件在 `State()` 里给行或块挂 `Edits`（操作、静态已译的按钮文字、按类型声明的字段、可选的确认句）与行身份 `ID`；`Manager.EditState` 把界面提交的 {域, 块, 行, 操作, 值} 同步交回插件，由它只认磁盘上真有的域、只按自己的数据核对行，并经自己的 store 接口落盘。`pinned` 查询会裁掉编辑描述与行身份，编辑字段计入状态块的字节上限；错误按请求语言返回给人看，不进模型上下文、不落会话。
- `DayTimelineReporter`（`DayEvents(q)`）——为 Web UI 的「她的一天」贡献某一天的记录。`Manager.DayTimeline(lang, date)` 只问启用插件、按时间排序并执行条数与字节上限；无时刻条目（如已收束日记）排在最前，界面默认只展开当前可见域、其余折叠。与 `StateReporter` 同契约（只读、不调模型、不写盘、自己加锁，内容不进模型上下文）；带 `Ref` 的条目可跳回角色状态页那一行修改。
- `DayReporter`（`DayFacts(date)`）——为某一天补一句客观事实（天气与节日插件据此答那天的天气、节日与节气）。谁要用这份汇总，经 `InitContext.DayFacts` 取——按日收束的日记就是这么在正文前加上抬头的。同样是廉价、无副作用的契约，答不上来返回 nil，别编。
- `BackgroundWorker`（`NextBackgroundAt()` / `RunBackground()`）——声明自己会按时间做后台工作，并能被外部同步驱动。生产路径仍由插件自己的循环调用同一份逻辑；`ManualTime` 下由评测按虚拟时钟推进并在每个到期时刻同步执行，插件不自起 goroutine。`RunBackground` 遇到 `plugin.ErrTurnNotStarted`（预算/限额未开始）必须向上返回。
- `TurnSettler`（`Settle()`）——在轮次彻底返回后执行 `OnTurnEnd` 登记的工作（规划、反思、记忆提炼）。生产路径仍起 goroutine；`ManualTime` 下由评测同步结算，并按插件的 `Requires` 做拓扑排序（例如 `growth` 依赖 `memory`，memory 先结算，反思才看得到刚落盘的昨日时间线）。手动待办不占 WaitGroup，`Stop` 要能正常返回。
- `BackgroundObserver`（`ObserveBackground()`）——手动时间线下由评测在每次推进时间线前调用，让插件记录外部状态（心跳据此记住忙碌结束后的缓冲）。它只更新观察值，不排定工作也不启动轮次；`NextBackgroundAt` 必须保持无副作用。
- `Actionable`（`Actions()` / `StartAction()` / `ActionState()`）——声明可在设置页触发的流程（如扫码绑定），状态含说明文字与一张可选 PNG。`StartAction` 应立即返回，长流程放后台并自带超时。`ActionDef.Confirm` 非空时界面先弹确认框再触发。操作若接收浏览器上传的文件，另实现 `FileActionable`（`StartFileAction(ctx, key, r, filename)`）并把 `ActionDef.Accept` 填上文件类型提示（如 `.zip`），文件经 `POST /api/plugins/{name}/actions/{key}/file` 以 multipart 上传；`r` 随 HTTP 请求关闭，必须在 `StartFileAction` 返回前读完或落到自己的临时文件。
- `Categorized`（`Category()`）——声明功能分组（基础工具 / 记忆与检索 / 角色演绎 / 后台任务 / 消息通道 / 程序维护），设置页据此分节展示。只影响展示，不影响注册顺序。
- `FailureTranslator`（`TranslateFailure()`）——轮次失败时把失败转成一句正常回复的机会（`roleplay` 据此把内容拦截演成角色的走神）。单所有者、按逆注册序征询，只在真人在场的轮次尝试；转译文本以正常助手消息落盘，原始错误转入会话注记；配置类错误（`llm.IsConfigError`）必须放行原样报出。
- `NoticeObserver`（`OnNotice()`）——会话注记落盘并送达 Web 界面之后收到广播（IM 通道据此把后台工作的说明推给绑定用户）。事件携带的是已截断的落盘文本。

插件之间还有几样共享的基础设施，核心不知道它们：`internal/imbot`（消息通道骨架，见下）、`internal/cue`（「开口理由」公告板——产生方按**事件**投递而不是按状态投递，同 (Source, Key) 幂等覆盖，必须带过期时刻；理由可带可见域，心跳在裁决之后只领取目标轮次可读的那些，其余留在队列里。只存内存，检测状态的权威在产生方自己的持久化里）与 `internal/availability`（「忙碌状态」公告板——存状态不存事件，每个写入方只有一条，查询不清、靠到期时刻自然过期；日程在活动进行中写，心跳与消息通道据此把下一拍压后或延后处理入站消息。同样只存内存，重启后由日程从当天的表重建）；`internal/skillroots` 则让用户自己写的技能与外源插件包里的技能进同一份清单；`internal/clock` 让「现在几点」跟着 context 走——时间戳、日界、衰减都读它，缺省是系统时间，评测换成一条自己推进的时间线，而耗时仍用真实时间。

`InitContext` 提供这些运行环境：`Workdir`（工作目录）、`StateDir`（该插件专属的持久化目录 `<配置目录>/plugins/<插件名>/`，可能不存在需自行创建）、`Sessions`（会话的只读窄查询：最近活跃的会话、某会话是否还在）、`SessionDir`（会话目录，只给需要读会话正文或其中附件的插件，如检索、归档、收藏图片）、`Complete` / `CompleteImages`（单次问答或带图问答，不带工具、不写会话。交互调用含失败转译走主链，非交互调用优先使用 `helper`，未配置或遇到可重试的瞬态错误时走主链；`CompleteImages` 会随请求发送图片，插件须由用户显式开启相关功能）、`RunTurn` / `RunTurnImages` / `RunTurnMedia` / `NewSession` / `Compact`（以插件身份跑一轮完整对话、带图片跑一轮、带图片与文件跑一轮、新建会话、压缩历史）、`Status`（模型配置与会话用量快照）、`DayFacts`（问某一天有什么可说的，汇总各插件的回答）、`Embed` / `EmbedModel`（把一批文本变成向量、取当前向量身份；服务由用户在设置页显式启用，默认关闭，未启用时 `Embed` 返回 `ErrEmbedUnavailable`，插件据此静默降级，且要连同 `Model` 一起存下向量——身份不同的向量不能比）、`SynthesizeSpeech` / `TranscribeAudio` / `ASRActive`（语音合成与语音转写闭包和转写可用探针：配置在 `models.json` 的 `speech` 段，默认关闭、每次调用现读配置，未启用返回 `ErrSpeechUnavailable`；先过预算闸门，ASR 返回 `usage` 时按 `helper` 入账；TTS 的 `openai_compat` 无 token 用量回传不虚构入账，`openai_chat_audio` 返回实测 `usage` 时按 `helper` 入账）、`Notice`（往会话里留一行只给人看的说明）、`Lang`（这个进程的语言，插件在 `Init` 里存下，此后提示词、工具描述、状态行与日志都按它取）、`Clock`（进程的「现在几点」；nil 表示系统时间）与 `ManualTime`（为真时时间由外部推进，插件不得自起定时循环，后台工作由 `BackgroundWorker` / `TurnSettler` 显式驱动）。除 `Workdir` 外为空/nil 均表示当前不可用，插件应据此拒绝启用或降级，不要退化到写进程当前目录。`Complete`、`CompleteImages` 与 `RunTurn` 每次调用都产生真实的模型开销，只放在低频路径上。

`RunTurn` / `RunTurnImages` 与 `Notice` 由 Manager 包一层自动注入发起方标记，插件无法伪装成前台；`RunTurn` 在会话忙时立即返回 `ErrSessionBusy` 而不排队——后台任务堆在锁上，只会在解锁瞬间连环轰炸同一个会话。`Notice` 写出的内容落盘、在界面实时展示，但永不进入模型上下文，也不进压缩摘要：后台工作在轮次收尾之后才跑完，那时事件流已经关闭，结果否则只能进日志。

再写一条消息通道的话，通道无关的部分（入站分发与去重、命令集、按用户串行、会话绑定、确认代理、通道路由）在 `internal/imbot` 里，插件只需实现 `imbot.Sender`（把一段文本发给某个用户）并把入站消息归一化成 `imbot.Message`（图片放 `Images`，普通文件放 `Files`，由会话层落盘；消息里只存相对引用，每次组装上下文时按当前会话目录补路径说明）。要在对话中把媒体发给对方，再实现可选的 `imbot.ImageSender` / `imbot.FileSender`：轮次里的 `send_image` / `send_file` 工具分别经 `imbot.SendTurnImage` / `imbot.SendTurnFile` 找到出口——出口跟着这一轮的文字走：前台 IM 轮次用发起通道（或路由指定的那条），心跳、定时任务这类后台轮次按会话推给绑定的用户，前台界面轮次没有外部出口；投不出去就失败，不回落。图片还会经核心记进会话（`StoredMessage.Media`，只给界面看、不进模型上下文），网页界面因此看得到她发出去的照片。语音回复同理：工具调 `plugin.WithReplyAudio` 安装的回调把 MP3 落盘并记进 `StoredMessage.Audio`（同样只给界面看、不进模型上下文），经 `EventMedia` 的 `audio` 字段推给网页以 `<audio controls>` 播放；通道侧另有可选接口 `imbot.VoiceSender` 与出口函数 `imbot.SendTurnVoice`（目前只有 Telegram 实现，其余通道返回 `ErrMediaUnsupported`）。入站语音消息在开启 ASR 后由通道放进 `imbot.Message.Audio` 交给骨架转写（普通音频文件仍走 `Files`，`Audio` 转写后清空、绝不发给模型）。

### 可见域

同一会话内的消息可以分区，使一部分内容对某些轮次不可见。标签的语义完全由插件定义，核心只做三件事：给消息打标签、按标签过滤历史、按标签分组压缩——它不知道「人格」这回事。**空标签始终对所有域可见**，因此升级前无标签的历史继续可用，「共享」也不需要任何插件参与就成立。

两阶段：`ScopeDecider.DecideScope` 先定域（单所有者机制，按注册顺序第一个返回非零 `Scope` 的插件胜出），`TurnPrompter.TurnPrompt` 再按已定的域注入一次性提示词。之所以分开，是因为 `memory` 要按可读域过滤记忆索引，而域由别的插件裁决，单阶段广播里两者无序。可见域随后经 `context` 传给工具执行，用 `plugin.ScopeFrom(ctx)` 取。

`SystemPrompt()` 的签名不变：它的契约是廉价、无副作用、随时可调（插件列表接口会对**禁用**的插件也调用它），需要会话上下文的内容一律走 `TurnPrompt`。

要把数据按可见域分开存放，用 `plugin.DomainDir` 与 `plugin.ReadDomains`：空标签用基准目录本身，其余域用同级的 `<base>-<tag>`。标签会被拼进目录，故按插件名的字符集校验，不合规的裁决整条作废。

可见域还能绑通道：插件安装 `imbot.SetRouter` 之后，各通道就按「这个会话的回复该发往哪条通道」投递，与这一轮从哪条通道进来无关（`dual_persona` 用它让表里两面各占一条 IM）。这部分在 `internal/imbot` 里，核心不参与，`imbot` 也只认通道名。

**可见域是上下文隔离，不是沙箱**——任何提供通用文件或命令通道的插件都能绕过它。

