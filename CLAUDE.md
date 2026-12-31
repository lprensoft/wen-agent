# Wen Agent 项目约定

本文件只放**约束**与**查阅入口**。每条约束的来历、判据与踩过的坑，在 `docs/decisions/` 里有完整记录（下面标了路径）。拿不准「为什么这样定」时先读那一篇，别凭直觉改约束。

## 提示词规范（硬性要求）

1. **提示词的源语言是中文，发出去的那一份按语言取。** 工具的 Description、参数 Schema、环境块、各插件注入的片段、块名、工具返回文本与面向模型的错误，一律写成中文常量再经 `prompt.T(lang, "键", zh)` 取用（模型侧的语言包是 `internal/prompt`，与界面的 `internal/i18n` 并列，详见「国际化约定」）。中文不进语言包，它既是源语言也是查不到时的兜底，因此中文用户看到的与从前逐字节一致。**不要直接返回一个中文字面量**——那样英文用户会收到一份半中半英的指令，而模型不会报错。
2. **严禁注入身份信息**——除 session 管理与工具调用所必需的功能性内容外，不得向模型上下文注入任何公司名、模型名等身份类提示词（避免污染底层模型的真实输出）。`agent.system_prompt` 默认留空，由用户在配置中自行决定。
3. **横切信息不进工具描述**——操作系统、Shell、工作目录、区域语言等环境信息统一由 `internal/agent/env.go` 的 `[系统环境]` 块注入 system 消息开头，新增工具时描述只写功能本身。时间不在其中，它归下面的「上下文分层约定」。

## 插件架构约定

- 核心（agent / session / server / llm）不含具体工具。能力一律经 `internal/plugin` 的 `Plugin` 接口以插件提供，内置插件放 `internal/plugin/builtin/<name>/`，在 `cmd/wen/main.go` 的 `buildPlugins` 注册。插件名限小写字母、数字与下划线（`Register` 强制校验，它会用来拼持久化目录）。`Register` 来源为 `builtin`，`RegisterExternal` 为 `external`。
- `SystemPrompt()` 可返回空串。注入位置在环境块之后、用户配置提示词之前。契约是**廉价、无副作用、整轮逐字节一致**（见「上下文分层约定」）。
- `Configurable`（`ConfigFields()`）声明配置项，字段类型为 `int` / `bool` / `string` / `select` / `text`。保存经 `Manager.SetConfig` 校验并重新 `Init`。需要锁外 `Stop` 的插件在 Stop 前移出可调用范围并暂停同一插件的启用与改配置，旧配置保持为生效值；暂停中的插件仍计入依赖方的禁用检查；运行时依赖复核只对仍处于启用状态的插件执行，已停用插件保存配置不受依赖状态阻塞；依赖复核区分配置重载的暂时暂停与真正失效，重载中的依赖不会导致依赖方被强制关闭，重新初始化前仍复核依赖；回滚失败时标记禁用未初始化并只沿本次失败的依赖链强制关闭依赖方（依赖方在 Stop 完成前同样暂停），并发禁用过的插件不会被恢复重启；所有锁外 `Stop` 经统一受保护流程隔离 panic、清理暂停状态并记录诊断。
- **插件的开关与配置只有一个来源**：`<配置目录>/plugins.state.json`（0600，设置页维护）。config.yaml 不再支持 `plugins:` 段，残留的由 `config.warnLegacyPlugins` 提示一句后忽略。`buildPlugins` 只给状态文件**不存在时**的初值（默认启用，`defaultOffPlugins` 除外）。初值的 `Config` 一律留空，插件自己声明的默认值就是初值。没存过值时生效的是哪一份，由 `Manager.applyCfg` 按进程语言解析（见「国际化约定」）。`defaultOffPlugins` 的四类理由与角色演绎组为何不在表里，见 [插件核心边界与配置](docs/decisions/plugin-core.md)。
- `NormalizeConfig` 的空串语义按类型区分：数值 / 开关 / 单选的空输入表示「用默认值」；`string` / `text` 的空串是合法取值，否则清空文本框后默认值会长回来。
- `ConfigField.ActionOnly` 只用于随按钮草稿传给 `StartAction` 的临时表单项（如卸载下拉选中的包名）：`NormalizeConfig` 跳过它（不进输出、不落盘、不参与冷启动校验），终端配置表单也跳过它，界面不计入未保存改动。**不要把「选一个目标再点按钮」的目标做成普通持久化配置**——冷启动时 `NormalizeConfig` 在 `Init` 之前跑，插件里还没加载 `saved`，候选项一旦过期会把整份持久化配置退回默认值。
- `Categorized`（`Category()`）只影响设置页分节展示。组序与组内顺序仍由注册顺序决定，不为展示而改。
- **依赖方向同时约束提示词**：插件的提示词只能引用它所依赖的插件的块名。需要划清两个插件的地盘时，把话写在依赖方那一侧，单向即可。
- 依赖（`Requires`）是硬性的：依赖未满足时拒绝启用（校验在 `Init` **之前**）；被依赖者无法在依赖方仍启用时关闭。`Register` 只登记，依赖未就绪的插件不会当场 `Init`；`Manager.Resolve()` 在**全部 `Register` 之后**统一校验，先强制关闭依赖未满足者（已初始化过的先 `Stop`），再按依赖顺序补 `Init`，并检出依赖环。强制关闭记在 `entry.forcedOff`，不直接改 `enabled`。冲突（`Conflicts`）只告警不阻止。
- **插件之间的直接 Go 依赖只在三条同时满足时允许**：只读、接口窄到只答一个问题、双方用 `Requires` 绑定启用状态。先例是 `people.Lookup`。超出这三条的需求回到共享基础设施或核心通用机制。
- **核心对插件的回调一律在锁外进行**，每次调用过 `safely` 兜住 panic。例外只有 `Init` 与依赖/冲突推算，两者留在锁内：因此 `Init` 内不得反向调用 `Manager`，`Requires` / `Conflicts` 必须是静态声明。
- **加进核心的必须是通用机制，不是具体功能。** 已有的 39 处扩展点与各自的约束见 [插件核心边界与配置](docs/decisions/plugin-core.md)；新增一处要过同一判据。核心代码里不得出现下列概念：「记忆」「检索」「召回」「人格」「场景」「现场」「持有物」「人物」「日程」「关系」「心里话」「天气」「身体」「健康」「心情」「文风」「危险命令」「心跳」「定时」「技能」「QQ」「微信」「飞书」「Lark」「Telegram」或「更新」。
- 核心扩展点的硬约束（序号与 [插件核心边界与配置](docs/decisions/plugin-core.md) 一致；判据与理由在那一篇）：
  1. `StateDir`：为空则 `Init` 拒绝启用，不退化到进程目录。
  2. `Sessions` / `SessionDir`：按最窄的一档取。
  3. `Complete`：nil 表示降级；只放低频路径。
  4. `CompactObserver`：在删历史**之前**广播；error 只记日志。
  5. 可见域：见「可见域约定」。
  6. `Requires` / `Conflicts`：必须静态声明；依赖未满足拒绝启用，不做级联关闭。
  7. 操作确认：见「操作确认约定」。
  8. 插件发起轮次：见「插件发起轮次约定」。
  9. `Stoppable`：锁外调用；只做取消与有界等待，不等整轮对话。
  10. `TurnObserver` / `SessionIdleObserver`：收尾的同步路径，必须快速返回；`OnTurnEnd` 仍在锁内。轮次开始时抓取实现 `TurnObserver` / `TurnAbortObserver` 的启用插件快照，收集 `TurnPrompts` 时同步登记实际征询过的插件：收尾名单按注册顺序合并此刻启用、开始时快照与参与者中仍处于初始化状态的插件，中途被禁用但未被 `Stop` 的仍收到本轮收尾（已执行的工作要结算）；轮次开始与实际征询 `TurnPrompt` 时记录当时代数，每个回调执行前按当时代数重新核验，已被 `Stop`、停止后重新初始化或执行过 `Stop` 的配置重载重建出的新实例不再回调；未停止的热重载保留运行状态，当前轮次继续收到收尾。
  11. `WithInteractive` / `Meta.LastActiveAt`：只有真人在对面的轮次标记。
  12. `InitContext.Status` / `CompactLoad()`：压缩触发比例直接用它，不在插件里另抄阈值。
  13. `WithTurnNotes`：两类通知。`NoteThinking` 携带思考文本；`NoteToolCalls` 只携带工具名，不送参数与结果。
  14. `Actionable`：`Token` 只认它指的那一个；`Detail` 只放事实；`StartAction` 立即返回，长流程放后台并带超时。
  15. `StatusReporter`：不得在 `StatusLines` 里回调 `InitContext.Status`（无限递归）；不在 `Init` 内查状态。
  16. `InitContext.Notice`：永不进模型上下文、不进摘要；`AppendNotice` 刻意不取轮次锁。
  17. `WithActionValues`：必须在 `StartAction` 内同步取出（ctx 属于那个 HTTP 请求）。
  18. `FailureTranslator`：按逆注册序征询；只在真人在场的轮次尝试；配置类错误（`llm.IsConfigError`）必须放行原样报出。
  19. `NoticeObserver`：只推插件后台工作的注记；前台旁注、带可见域标签的、通道自己发的一律不推。
  20. `CompactPrompter`：与 `SystemPrompt` 同契约；按域压缩时每组各调一次。
  21. `DayReporter`：不得在实现里回调 `InitContext.DayFacts`（无限递归）；答不上返回 nil。
  22. `InitContext.Lang`：插件在 `Init` 里存下，此后提示词、工具描述、注记与日志都按它取。状态行**不**用它：`StatusLines(lang)` 的 `lang` 由调用方传入（Web `/api/status` 按请求语言，IM `/status` 按进程语言），插件必须用这个参数。
  23. `WithReplyPreview`：送的是当前响应的全文而非增量；回调必须立即返回；转投的回复不预览。
  24. `StateReporter`：只读、不写盘、不调模型、不发网络请求，自己加锁；内容绝不进模型上下文。
  25. `Clock` / `ManualTime` / `BackgroundWorker` / `TurnSettler` 等：`plugin.ErrTurnNotStarted` 时必须回滚为执行而做的状态变更；耗时仍用真实时间。
  26. `InitContext.Embed`：默认关闭、显式启用；向量必须连同 `Model` 身份存下；向量是可重建的缓存，不是真相。
  27. `WithSessionID`：前台与后台一视同仁，核心只透传。
  28. `WithReplyMedia`：图片挂到**下一条** assistant 上；轮次没走完只记日志，不造空消息。
  29. `StateEditor`：域与行身份只认磁盘上真有的；`pinned` 查询裁掉编辑描述；写入一律走插件自己的 store。
  30. `TurnVeto`：只对本轮生效、按请求注入；在可见域裁决之后、落任何东西之前问一次；返回 true 返回 `ErrTurnVetoed`，回调 panic 转成普通错误，两者都叫停；与 `ErrTurnNotStarted` 分工不同。
  31. `InitContext.Ready`：装配完成（依赖裁决与插件初始化完成、Agent 已发布）后关闭；`Init` 里就消费外部输入的插件应先等它，等不了的必须把 `ErrTurnNotStarted` 当「这一轮没发生」回滚；nil 视为已就绪。
  32. `ToolHistoryRedactor`：只改写落进会话历史的那一份，当轮发给模型的保持原文；参数一改就清掉 `ResponsesItems`（里面同样存着 `function_call.arguments`，否则原样回放会绕过脱敏）。脱敏能力在 `Register` 校验工具名时同步登记并由 Manager 持有，在初始化成功与配置重载后刷新，只增改不删除（保留停止前已登记的能力），初始化与重载后同样校验工具名唯一、禁止跨插件覆盖已登记的脱敏能力，工具名读取经 `safelyErr` 隔离 panic 并复用已读名称，独立于插件此刻是否启用与 `Tools()` 的运行时返回（工具声明与执行仍受开关控制，主模型切换与开关时序变化都不影响脱敏）；调用回调前克隆原始参数，防止原地改写污染执行参数；回调经 Manager 统一隔离 panic，失败落安全占位，不回退原文。
  33. `TurnAbortObserver`：只在轮次开始（用户消息落盘）之后失败时广播，带 `Err` 与 `ToolsRan`；入口拦截与可见域否决不广播；收尾同步路径，必须快速返回；与 `TurnObserver` 相同按合并后的收尾名单（当前启用、开始时快照、`TurnPrompts` 实际参与者）补送中途被禁用但未停止的插件；每个回调执行前按轮次开始或实际参与时记录的生命周期代数重新核验，已 `Stop`、停止后重新初始化或执行过 `Stop` 的配置重载重建出的新实例不再回调；未停止的热重载保留运行状态，当前轮次继续结算。
  34. `DayTimelineReporter`：只读、不写盘、不调模型、不发网络请求，自己加锁；内容绝不进模型上下文。`DayEvents(q)` 按本地自然日过滤，无时刻条目（`At` 零值，如日记）作为当日摘要，核心只收集、排序与限幅；`Ref` 只指回状态页可修改的那一行，服务端不据此写任何东西。
  35. `InitContext.CompleteImages`：与 `Complete` 同契约的带图辅助调用，模型选取、`KindHelper` 记账与预算闸门一致；图片外发给模型服务，插件须默认关闭、由用户显式开启后才调用，nil 表示降级。
  36. `FileActionable` 与 `ActionDef.Accept` / `Confirm`：文件上传走通用 multipart 流（上限 `MaxFileActionBodyBytes`），核心不认识插件包或压缩格式；`StartFileAction` 必须在返回前把 `r` 读完或落盘（流随 HTTP 请求关闭）；`Confirm` 只是界面确认提示，不替代插件内部校验。
  37. `InitContext.SynthesizeSpeech`：始终非 nil、每次现读 `models.json` 的 `speech.tts`，未启用或配置不完整返回 `ErrSpeechUnavailable`（常态，插件降级文字不报错）；先过 `budgetBlocked` 预算闸门再调 TTS。输出固定 MP3。TTS 接口类型分两类且与 ASR 分开校验/下拉：`openai_compat`（`POST {base_url}/audio/speech`，适合仍提供兼容端点的第三方/本地服务）与 `openai_chat_audio`（仅 TTS 可选，`POST {base_url}/chat/completions` 非流式调 `gpt-audio` 系音频模型、`audio.format=mp3`，避开 OpenAI 官方 `/audio/speech` 模型 2027-01-06 停服；内置逐字朗读指令经 `prompt.T` 走模型侧语言包）。`openai_compat` 音频响应无 token 回传不虚构入账；`openai_chat_audio` 服务端返回实测 `usage` 时按 `KindHelper` 入账（`usage` 独立解析，HTTP 非 2xx 错误体或音频/`finish_reason` 字段类型异常等失败响应附带的 `usage` 也入账），试听测试不入账；其 `finish_reason` 非 `stop`（兼容空串除外）视为不完整音频拒绝发送、降级文字，错误展示只写白名单枚举、未知写 `unknown` 防密钥回显。语音配置集中在核心、由用户在设置页显式启用，插件不得各存一份密钥。
  38. `InitContext.TranscribeAudio` 与 `InitContext.ASRActive`：同样始终非 nil（探针为 nil 视为 false）、每次现读 `speech.asr`、先过预算闸门（入站语音转写按真人交互标记判定）；服务端返回 `usage` 时按 `KindHelper` 入账，未返回不虚构。通道只在 `ASRActive()` 为 true 时下载语音消息交给 `imbot` 转写（`Message.Audio` 正常路径只在内存流转、转写后清空，不进会话也不发给模型；`busy_hold` 忙时扣留时与图片/文件一样把字节暂存在 0600 的 `held.json` 里，重启放行后再转写；普通音频文件仍走 `Files`），保证 ASR 关闭时不额外联网、行为与从前一致。转写提示契约：部分片段未转出但已有成功片段时只补一条轻提示再跑轮次；只要消息还带文字或图片/文件附件等其他内容（`hasOtherContent`）或转出了文字就会进入轮次，预算拦截一律不在本地发预算提示、交由模型轮次预算闸门统一报；只有不进入轮次的纯语音预算拦截才发一次本地预算提示；`ErrSpeechUnavailable` 在 `hasOtherContent` 时不提示、保留其余内容直接处理。
  39. `WithReplyAudio` / `ReplyAudioFrom` 与出站语音：与第 28 条同形。核心把 MP3 落盘成会话文件，引用（不带 `Data`）攒到**下一条** assistant 的 `StoredMessage.Audio`（只给界面看，不进模型上下文），并经 `EventMedia` 的 `Audio` 字段推给前台；轮次未走完只记日志不造空消息。通道侧只有实现 `imbot.VoiceSender` 的原生语音通道（Telegram）才发原生语音气泡，其余通道 `SendTurnVoice` 返回 `ErrMediaUnsupported`，不静默降级成普通文件；`SendTurnVoice` 真实投递成功（返回 nil）才记轮次投递标记，`chat` 在该标记下收到空正文不再补「本轮没有文本回复」。
- 同一协议的不同租户域做成两个插件（`feishu_bot` / `lark_bot`），判据是「凭证不通用且要能同时连」。域**不做成配置项**。
- 角色成长（`growth`）与程序自更新（`self_update`）的规矩，见 [角色成长与程序自更新](docs/decisions/growth-and-selfupdate.md)。要点：
  - `growth`：角色设定是用户写的配置，成长只叠在上面一层，批准后的大变化**不写回设定**。两个改动工具只在反思轮次（`plugin.TurnOriginFrom(ctx) == "growth"`）放行。批准只在设置页，不做成模型判断对方答应了。反思落在哪个人格上由那一轮自己认领。
  - `self_update`：不注入提示词、不提供工具。替换前先对解压出的候选程序运行 `wen version`，确认能启动且版本匹配后才替换；验证失败时旧程序保持不动。重启只调 `runtimeOverrides.Restart` 回调，不由插件自己做。可执行文件路径必须在启动时就取好。替换后把「换到了哪一版」落盘，由新进程认领。
- 远程 IM 通道的协议细节、推送凭据与各通道分工，见 [消息通道的协议与推送](docs/decisions/im-channels.md)。跨通道的硬约束：
  - 通道实现 `imbot.Sender` 并把入站消息归一化成 `imbot.Message`。通道无关的部分（分发、命令、会话绑定、确认代理、通道路由）一律在 `internal/imbot`，不在插件里各写一份。
  - 协议层（鉴权、收发、错误码、分段、格式降级、推送凭据）留在插件侧。
  - `Config.Allow` 为 nil 表示**一律拒绝**。
  - `Push` 必须如实报告「有没有真的交给平台」。
  - 九个通道都实现 `TurnObserver`：后台轮次（`Origin` 非空，且不是通道发起的，即 `imbot.IsChannel(ev.Origin)` 为假）落在绑定会话上时，把助手最终文本推给绑定用户。前台轮次、自己发起的轮次与另一条通道发起的轮次都不推，否则两条通道绑同一会话时会互相回推。还要经 `imbot.ServedBy(p.Name(), ev.SessionID)` 确认这个会话归本通道投递——装了分通道路由时，后台轮次也跟着路由走，不归本通道的会话不推。
- 共享基础设施 `internal/cue`（开口理由）、`internal/availability`（忙碌状态）、`internal/clock`（现在几点）的约束，见 [共享公告板与时钟](docs/decisions/coordination-boards.md)。要点：cue 存事件、消费即清、必须带过期时刻，正文引用了别的域的事实时要带 `SourceScope`；availability 存状态、查询不清；clock 跟着 context 走，**耗时仍用真实时间**。

## 版本与发布约定

- 程序版本号唯一来源是 `internal/version/version.go`，只用于面向用户的展示，**不注入模型上下文**。品牌图标唯一图源是 `internal/server/webui/assets/logo-512.png`（由 `tools/genicon` 生成 `favicon.ico`，与 exe 图标共用）。README 头图是另一对文件 `docs/assets/logo-banner-{light,dark}.png`，不与侧栏 Logo 共用。
- **发版顺序是硬的**：功能分支合并进 `main` → 改 `internal/version/version.go` → `GOTOOLCHAIN=go<go.mod 里的版本> go generate ./cmd/wen`（生成 .ico 与 .syso；本机 Go 版本不同时字节会变，发版流水线的「生成后无 diff」检查就会失败）→ 构建验证 → 提交（版本号与生成物在**同一个提交**）→ CHANGELOG 单独一个提交 → **在 CHANGELOG 那个提交上**打附注 tag（`git tag -a vX.Y.Z`）→ 推送 main 与 tag。tag 压在最后，是为了让它指向的那次提交自带本版本的更新日志。
- 发布产物的两处形状是自更新的接口，**不能改**：包名 `wen-<tag>-<goos>-<goarch>.zip|tar.gz`，以及 `SHA256SUMS.txt`（程序只认清单里对应那一行，清单缺失时拒绝更新）。
- `release.yml` 把两件事做成硬检查：**tag 与 `internal/version.Version` 必须一致**，以及 **`go generate ./cmd/wen` 后不能有 diff**。
- Release 页面标题一律英文：正式版不设 `name`，开发版显式写 `Development build (rolling)`。workflow 里的 `run:` 跑的是 `bash -e`，判断一律写成 `if`，不写 `[ 条件 ] && 赋值`。
- CHANGELOG 条目扫 `git log --no-merges <上一个 tag>..HEAD` 生成。**扫出来的提交不能机械转写**：先剔除使用者感知不到的（内部重构、测试、依赖调整），再改写成使用者的语言。
- `CHANGELOG.md`（Keep a Changelog）的硬性要求：
  - 按改动类型分组（新增 / 变更 / 修复 / 移除 / 废弃 / 安全）。某组这一版没有内容就空着，不硬凑。
  - 一条改动一行、一行一句；不用分号串两件事，不用破折号补充，不举例，不写「以前……现在……」的对照叙事。
  - 只写「现在是什么」。一行约四十字，超了通常是掺了理由或并了两条。
  - 只记使用者能感知的变化；破坏性变更单列并排在最前。措辞面向使用者，但配置项名、插件名、`wen config`、`docs/en/` 这类用户看得见的名字照写。
  - 版本标题保留 `## [vX.Y.Z]`，**不维护文件底部的链接定义**。
  - 每个版本写中英两份，中文在上、英文在下，同在一个标题之下，中间用一条 `---` 隔开，不拆文件。英文分组名用 Keep a Changelog 原名，与中文一一对应，条数与顺序对齐。英文是改写而非逐句直译。
  - **已发布的版本不补英文。**
- 理由与历史事故见 [发布流程与 CHANGELOG 写作](docs/decisions/release-process.md)。

## 插件持久化与生命周期约定

- 落盘插件用 `InitContext.StateDir`（`<配置目录>/plugins/<插件名>/`，目录可能不存在，需自建）。为空则 `Init` 报错拒绝启用，**不要**退化到进程当前目录。写入一律走 `StateDir`。
- 读会话数据按**最窄的一档**取：只想知道「该落在哪个会话」或「记下的会话还在不在」，用 `InitContext.Sessions`（`LastActive` / `LastInteraction` / `Exists`）；真要读会话正文（检索、归档）才用 `SessionDir`。
- 「最近活跃会话」的判定归核心（按 `LastActiveAt`，缺字段回落 `CreatedAt`），不要在插件里各写一份。`LastActive` 挑会话，`LastInteraction` 只答「上次有人来过是什么时候」，两者不能混用。
- `InitContext.Complete` 与 `RunTurn` 都是真实模型开销，只放在低频且信息即将丢失的路径上。**能让模型顺手用工具表达的，不要另起一次调用去问它。**
- `CompactObserver.OnCompact` 在 `store.Replace` 物理删历史**之前**由 `Manager.NotifyCompact` 广播。返回的注记追加到摘要末尾；返回 error 只记日志，不阻断压缩。压缩时要做的事必须**当场做完**，不能靠提示模型「稍后自己处理」，因为「稍后」可能永远不会到来。
- **定时类状态记「上一次发生的时刻」，不记「还剩多久」**。进程内定时器随进程消失，重启会把倒计时清零。带时效的缓存（如天气观测）连同取得时刻落盘；按轮数累计的缓冲同样落盘。新写这类插件照 `scheduler` 的 `LastRun` 与 `mood` 的 `Updated`。每轮起 goroutine 写盘的，必须串行化并丢弃过期快照。
- `Init` 可能在运行时被反复调用（`SetConfig` 会重新 `Init`），此时可能有 in-flight 的 `Execute` 在读插件字段。有状态的插件**必须自己加锁**，不要照抄裸写字段的写法。
- 注入 system 的内容每轮都会重发，且计入自动压缩判据。体量会增长的注入必须有硬上限，超限时保住「存在性」信息，不整条丢弃。
- 理由与细节见 [插件持久化与发起轮次](docs/decisions/persistence-and-turns.md)。

## 插件发起轮次约定

- `InitContext.RunTurn` / `NewSession` / `Compact` 为闭包延迟绑定，nil 表示不可用，应降级。`Manager.initCtxFor` 下发 `RunTurn` 时自动注入发起方标记（`WithTurnOrigin`），插件伪装不了前台；发起方随整轮消息落盘到 `StoredMessage.Origin`。
- **per-session 轮次锁**：前台 `Run` / `Compact` 排队；插件的 `RunTurn` / `CompactTurn` 忙时立即返回 `plugin.ErrSessionBusy`，**不排队**。后台任务堆在锁上只会在解锁瞬间连环轰炸会话。
- **交互标记**：真人在对面的轮次（Web UI chat、远程 IM）用 `WithInteractive(ctx)`，核心只在此时更新 `Meta.LastActiveAt`。机器自发的轮次（心跳、定时任务）**不标记**，否则以最近活跃会话为落点的后台功能会自我续命。
- 机器注入的提示词用 `WithEphemeralInput(ctx)` 标记为**一次性输入**：只在当轮发给模型，落盘带 `Kind=ephemeral`；后续上下文、压缩摘要、会话标题都不含它。
- **后台轮次不注入 confirmer**，拿不到答复即拒绝。要接入远程确认的，由发起方插件自己 `WithConfirmer`。
- 起 goroutine 的插件必须实现 `Stoppable`（只做取消 + 有界等待，不等整轮对话），并保证 `Init` 可重入。`TurnObserver.OnTurnEnd` 在收尾的同步路径上广播，实现必须快速返回。
- 理由见 [插件持久化与发起轮次](docs/decisions/persistence-and-turns.md)。

## 可见域约定

- 可见域的标签语义完全由插件定义，核心只做三件事：给消息打标签、按标签过滤历史、按标签分组压缩。**空标签始终对所有域可见**，升级前的历史因此继续可用。
- 分两阶段：`ScopeDecider.DecideScope` 先定域，`TurnPrompter.TurnPrompt` 再按域注入一次性提示词（进 `<本轮状态>`，不进 system）。可见域是**单所有者**机制，按注册顺序第一个返回非零 `Scope` 的插件胜出。
- **不要改 `SystemPrompt()` 的签名**。它随时可调，且对禁用插件也会调用；需要会话上下文的内容一律走 `TurnPrompt`。
- **可见域一轮只裁决一次**，之后全程从 `ctx`（`plugin.ScopeFrom`）取，否则同一轮的 assistant 与 tool 结果可能落到不同标签，`tool_use` / `tool_result` 被拆散。标签按**整轮**统一分配。
- `Scope.Write` 会拼进持久化目录，须按插件名的字符集校验；按域分目录用 `plugin.DomainDir` / `plugin.ReadDomains`，不要各写一套。
- **计数与报错也必须按可读域算**：条数、「另有 N 条」、「已存在同名 X」都是存在性泄漏。会话标题同理（`session.Meta` 带 `Tag`）。
- 压缩**按域分组**，每组一条带该组标签的摘要。组序按标签**最后一次出现**排。自动压缩判据取「实测用量」与「全量历史估算」的较大者。
- 可见域可绑通道（`imbot.SetRouter`，`dual_persona` 使用）。硬约束：
  - 转投失败**不回落**到来源通道，丢弃并留一条会话注记。
  - 过程通知与最终回复走同一条出口。
  - 命令回执、错误提示与确认请求原路回。
  - 目标通道上没人绑到该会话时，只在「已知用户恰好一人」时接管；多于一人宁可不送达。
  - 没装路由时，后台轮次发媒体只投给已绑定的用户，不接管。
  - `TurnObserver` 的推送必须排除由某条通道发起的轮次（`imbot.IsChannel(ev.Origin)`）。
- **可见域是上下文隔离，不是沙箱。** `read_file` 与 `exec_command` 能直接读到会话文件与记忆目录，绕过一切过滤。这是产品前提，不是待修的漏洞。
- 理由与各条边界的推导见 [可见域与通道路由](docs/decisions/scope-and-routing.md)。

## 操作确认约定

不可逆的操作在执行前交由人判断（`internal/plugin/confirm.go` + `internal/server/confirm.go`）。核心只提供通道，**不知道什么算危险**——由插件自己判定风险并发起请求。

链路：工具用 `plugin.ConfirmerFrom(ctx)` 取通道并调用 → server 侧的确认器经当前对话的 SSE 流发 `confirm_request` 帧、在 broker 里登记一个 channel 并阻塞等待 → 浏览器 `POST /api/confirmations/{id}` → broker 交回答复 → 再发一帧 `confirm_done` 让界面定稿。

- 确认器**按请求注入**（`WithConfirmer`）而不是放进 `InitContext`：确认必须回到发起这轮对话的那个界面，而插件是进程级单实例。
- 工具执行是 `run` 循环里的**同步调用**，所以阻塞在这里就等于这一轮对话停住了、命令还没执行——这正是想要的效果，同时也意味着 SSE 写入仍是单 goroutine，不需要加锁。
- **拿不到答复不等于得到许可**：`ConfirmerFrom` 返回 false（无可交互界面）、返回 error（超时、断开）都必须按拒绝处理。别给「无人值守就放行」的开关，要放行就用插件自己的总开关，那是个看得见的选择。
- 等待必须有上限（`ctx` 超时）并在结束时 `release`，否则 broker 的 pending 会一直涨、工具会永久挂住。
- 拦截生效时要把规则**告诉模型**，否则被拒绝的模型会改写命令重试。

关于 `exec_command` 为什么选拦截确认而不是沙箱，见 `internal/plugin/builtin/execcmd/guard.go` 顶部的说明：shell 接的是任意字符串，靠文本分析做路径约束是能被轻易绕过的安全假象，而用户会信它。

## 模型配置约定

- 提供商与模型由 `internal/modelcfg` 管理。config.yaml 的 `model:` / `providers:` 段是初始值；Web UI 的改动写入 `<配置目录>/models.json` 覆盖层（0600，含明文密钥），**永不回写 config.yaml**。同名条目由覆盖层完全覆盖。保存与切换由 `Agent.SetModel` 热生效，一轮请求全程用入口处取的同一份快照。
- **config.yaml 整个是可选的。**「有没有能用的模型」只由 `modelcfg.Store.Resolve` 判（含缺密钥），不在 `config.Load` 里判。`config.Default()` 不带任何提供商。
- 首次运行向导（`cmd/wen/onboard.go`）：模型进 models.json（服务在跑时经 `modelsBackend.saveModels`，当场生效）。端口与语言只在与默认值不同、且还没有 config.yaml 时由 `config.CreateMinimal` 新建；已有 config.yaml 一律不改写，也不问端口。端口只在默认端口确实被占时才换预填值。
- 不在终端里（`isInteractive` 为假）不进向导，打一行提示后退出。
- 当前提供商来自 config.yaml、密钥为空时直接点名报错，不进向导（进向导只会把明文密钥存进 models.json，永久压过 config.yaml）。同一配置目录已有实例在跑时也报错。
- `config.legacyModelDefaults` 补回旧版的 deepseek 默认，只对写了 config.yaml 的人生效。
- 试连与设置页「测试连接」共用 `llm.Probe`，判据只有一份。
- 新增 API 模式：在 `internal/llm/factory.go` 的 `KnownTypes` 注册，并实现 `Provider` 接口。
- Anthropic 只支持当前世代的参数形式（`thinking:{type:"adaptive"}` + `output_config.effort`，不发 `temperature`）。签名思考块经 `llm.Message.ReasoningBlocks` 原样回传，无签名的丢弃。细节：
  - 只回传本轮的思考块，已结束的轮次剥掉。历史不是只追加的，回传旧轮会整个请求 400。收到「Invalid `signature`」时剥掉全部思考块重发一次。本轮签名块即使文本为空也要回传。
  - 思考开启时要求 `display: "summarized"`。
  - 关闭思考按报错学：先发 `disabled`；400 点名 `between_tools` 就换它；说 `thinking.type.disabled` 不支持就退到 adaptive + `low`。学到的写法按模型记在 provider 里，不维护「哪个模型认哪种写法」的表。
- DeepSeek 相反：请求带工具时要回传**所有**之前轮次的 `reasoning_content`。
- `prompt_cache`（三态 `*bool`，未设置 = 开启，只对 anthropic 有意义）必须是**看得见的开关**：未命中的缓存写入要多付钱。openai_compat 的缓存由服务端自动维护，没有开关。
- 理由与细节见 [模型配置、思考参数与用量预算](docs/decisions/llm-and-usage.md)。

## 用量与预算约定

- 用量账本在 `<配置目录>/usage/YYYY-MM-DD.jsonl`（只追加，一行一次带回实测用量的调用）。**限额的唯一来源**是 `<配置目录>/usage.json`。单价只来自 models.json 的模型条目；没填价格的用量计「未定价」，不算成 0 元。模型试连与嵌入调用不入账；TTS 的 `openai_compat` 响应只有音频字节不虚构入账，`openai_chat_audio` 返回实测 `usage` 时按 `helper` 入账（试听测试不入账；调用前都过预算闸门），ASR 返回实测 `usage` 时按 `helper` 入账。
- **所有带回实测用量的模型调用都要入账**，唯一入口是 `Agent.recordUsage`。新增绕过 Agent 直接调 provider 的路径，等于让「这个月花了多少」悄悄少一块。
- 账本故障的后果分档：运行中追加失败只记日志，仍计入已用、照常拦，不能让对话失败。启动时探活或首次扫描失败进降级一律放行，恢复靠一次成功的整月重扫（由下一次 `Status` 触发）。
- `usage.json` 运行中被改坏时只报 `settings_error`，限额仍按上次加载的值拦；启动时读不出则按不设限跑。金额按预算币种用纳单位整数累加。
- **前台的一轮总能走完，后台轮次在每个模型请求前重判。** 中途被拦报成「轮次已开始」，插件按「这一拍已经过去」处理（心跳不回滚、调度任务不重放）。
- 保存模型配置时重扫本月预算，且排在应用当前模型之前。`usage.json` 版本比程序新时拒绝覆盖（409）。
- `wen eval` 把账本与设置搬进临时目录，评测不污染真实账本，也不被真实限额拦住。
- 理由与细节见 [模型配置、思考参数与用量预算](docs/decisions/llm-and-usage.md)。

## 上下文分层约定

一轮请求的上下文分**稳定段**与**易变段**两层，`internal/agent/agent.go` 的 `run` 按这个顺序组装：

    system（[系统环境] + [工具与回复] + [历史与时间] + 各插件 SystemPrompt + 用户配置提示词）
    历史（日期翻篇处插一行日界线，隔得久的地方插一行「此处距上一条消息……」）
    <本轮状态>（当前时间 + 距上一条消息 + 各插件 TurnPrompt）+ 本轮用户输入

- **当前时间与插件的每轮片段一律不进 system。** 两个理由：模型对「现在」的判断（历史里出现过的时刻是叙事事实，放在 system 开头离生成位置太远，多轮后会把上次的时刻当成现在），以及提示词缓存的前缀精确匹配。
- 由此得到两条硬性要求：`SystemPrompt()` 的返回值整轮逐字节一致；`<本轮状态>` 里不放会话历史级别的长内容。`internal/agent/context_layout_test.go` 盯着这两条。
- **`[工具与回复]`**（`internal/agent/toolrules.go`）：工具结果是回执不是对话；一轮只回一次；做成了的事不重复做。配套硬护栏在 `internal/agent/toolguard.go`：一轮之内同名同参不重复执行，同一工具超过六次不再执行，拦下三次即结束这一轮。
- **`[历史与时间]`**（`internal/agent/historyrules.go`）：历史里说过的「明天」不等于还没做。标注的措辞与 `dayMark` / `gapNote` 的实际输出由测试绑在一起，别分头改。
- 历史里的时间标记（日界线、间隔）只加在发出去的副本上，**不落盘**。插入位置要避开工具结果（`tool_result` 必须排在最前）。
- 要求模型「输出空回复」的提示词，必须同时说清「不要再调用工具」。这类轮次的成功回执要说明「做完了，到此为止」，而不是一份状态回声。
- 压缩器要把相对日期换算成具体日期，所以既给原料（日界线），也在压缩提示词里提要求。摘要末尾带时间锚，间隔的计算与措辞归核心。
- 理由与细节见 [上下文分层](docs/decisions/context-layout.md)。

## 文档约定

- `README.md` 是门面，只到「这是什么、怎么跑、有哪些东西」为止。功能细节、配置表格与设计取舍一律放 `docs/`，README 只留一句话与一个链接。
- **每篇文档都有中英两版，改一处就要改另一处**：`README.md` / `README.en.md`，以及 `docs/<名>.md` / `docs/en/<名>.md`（插件文档同理）。两边导航行末尾挂语言切换链接。英文版按英语的语法与用词写，不做逐句直译。
- 英文版的块名与枚举值写英文字面量（`[Character]`、`preference` / `boundary`），因为程序发给英文用户的模型的就是这些。英文措辞以 `internal/i18n/locales/en.json` 与 `internal/prompt/locales/en.json` 为准。
- 新增插件：在 `docs/plugins/` 对应分组文件里加一节，并在 `docs/plugins/README.md` 总览表补一行（分组与设置页的 `Category()` 一致）。
- 新增 config.yaml 配置项：补 `docs/configuration.md` 的表格（中英两份）。**不再提供样例配置文件**，样例与表格各写一遍迟早会分叉。
- 发布包含 `README.md` + `README.en.md` + 整个 `docs/`（含 `docs/en/`）。链接都要指向包内。
- `docs/decisions/` 是设计决策记录，只有中文，不需要英文版。文档约定本身的判据（README 只到「是什么」、样例与表格不各写一遍）见 [文档约定](docs/decisions/docs-convention.md)。

## 国际化约定

- **两份语言包，按受众分**：界面文案、状态行、会话注记、日志、命令行输出走 `internal/i18n`；注入的提示词片段、块名、工具描述与参数 Schema、工具返回文本、面向模型的错误走 `internal/prompt`。两份各有覆盖测试（`TestLocaleCoverage` / `TestPromptCoverage`）。
- **中文不进语言包**，它留在产生文案的 Go 代码里，同时是源语言与兜底。回退链是：目标语言 → 英语 → 代码里的中文。`fallback` 参数**永远不要传空串**。
- 调用点一律写成 `prompt.T(lang, "全写的键", zh)`，两个实参都须是可求值的常量（覆盖检查靠 `go/ast` 静态扫描）。声明在表里、用在别处的文本走 `prompt.Piece`；日志走 `i18n.Logf`。
- **会落盘的枚举值走 `prompt.Enum`**。中文值是规范形式，模型答回的值在入口先 `Canonical` 换回中文再落盘。`Canonical` 认所有语言。落盘之后的全部比对点（排序、分组、判定）必须一起改，漏一个只在英文下失效，而且不报错。
- **块名全部翻译，引用方与被引用方必须同键同语言**。`cmd/wen/blockref_test.go` 盯着这件事。
- 可编辑提示词的默认值归 `internal/i18n`（`plugin.DefaultKey`），由 `Manager.applyCfg` 在 `Init` 之前按进程语言解析好。**不能让插件在 `Init` 里取 Go 常量兜底**，否则界面与模型会收到两种语言。
- **语言分两档**：有请求可依附的（Web UI、在线 `wen config`）走 `reqLang`（`?lang=` > `Accept-Language`）；没有请求可依附的（模型上下文、会话注记、运行日志）走进程语言（`config.yaml` 的 `lang:` > 系统区域 > 中文）。**状态行按调用方传入的语言**：Web `/api/status` 传请求语言，IM `/status` 传进程语言；`wen status` 不输出插件状态行，不算调用方。本地化必须是普通库调用 `plugin.Localize`，不能做成 HTTP 中间件。
- 落盘的内容不随语言改写，不做迁移。
- **动态拼出来的文案不能整句进字典。** 运行时事实放 `ActionDef.Detail`，只放事实本身，不写成句子；`Description` 与 `Label` 保持静态。插件只说事实（如 `ConfigOption.Unavailable`），缀字的动作挪到翻译层。
- 服务端下发的文案（插件名与说明、配置项标签与说明、单选候选值、分组名）的键从插件已有的东西推出来：`plugin.<插件名>.field.<配置项 Key>.label` 这一族（推导在 `internal/plugin/i18n.go`），**不给 `ConfigField` 加字段**。翻译在展示时复制一份（`Manager.List` 仍返回中文）。分组按稳定的 `category_key` 分组，按译名展示。
- **浏览器字典**在 `internal/server/webui/i18n.js`（`{ zh, en }`，键是语义化的点分名）。新增界面文案两种语言一起补；带变量的句子参数化，不拼接；与服务端比对或原样回传的中文（如兜底分组名「其他」）不译。
- 浏览器语言三态（`auto | zh | en`，存 `localStorage["wen-lang"]`），**只存浏览器不上服务端**。`auto` 逐个认 `navigator.languages`；`zh-TW` / `zh-HK` 归中文。
- 文案必须在首屏之前填好：`i18n.js` 同步引入，挂了键的元素留空，`<html lang>` 同时定下。切换语言不刷新页面，靠 `I18N.onChange` 上的 `retranslate()`。
- `login.html` 自带四句话的小字典，不引用 `i18n.js`，不放切换器。
- **`wen config` 的语言不持久化**，每次跟随进程语言。顶层第一项 `Language: 中文`；「Language」与各语言名字不译。
- **改了配置项、操作、日志或注入的提示词，跑两条覆盖测试**（命令见「常用命令」）。另有几条覆盖测试查不到的：`TestFormatVerbsMatchAcrossLanguages`（占位符）、`TestToolSchemasAreValidJSONInEveryLanguage`（Schema 可解析）、`TestEnglishModelContextHasNoChinese`（发给模型的上下文里不得有汉字）、`TestChinesePathUnchanged` 与 `TestChineseWordingUnchanged`（中文侧的排版）。
- 加一门新语言三处：`internal/i18n` 的 `langs` 加一行（含它自己的名字）；`internal/i18n/locales/<code>.json` 与 `internal/prompt/locales/<code>.json`；前端 `i18n.js` 里加一份。
- 理由与细节见 [国际化](docs/decisions/i18n.md)。

## Git 工作流约定

1. **功能开发一律先建分支**（`feature/<功能名>`），实现并验证通过后合并回 `main`，不直接在 `main` 上开发。
2. **敏感与本地文件不入库**：`config.yaml`（本地配置，可能含 API Key）、`models.json`（向导与设置页存的模型配置，含明文 API Key）、`auth.json`、`plugins.state.json`、`sessions/`（会话数据）、`*.log`、构建产物均已在 `.gitignore` 中，新增此类文件时同步维护忽略列表。
3. **推送前必须做一次敏感信息检查**：对 `origin/main..HEAD` 的全部 diff 扫描密钥模式（API Key、token、`Bearer`/JWT 形态的长串）、真实的 AppID/AppSecret/openid、个人身份信息；测试与示例一律用明显的占位值（如 `"123"`），不用任何真实凭据脱敏改造。发现疑似内容先停下与用户确认，不带病推送。
4. 提交信息用中文，说明"做了什么、为什么"。

## 常用命令

```bash
go build -o wen.exe ./cmd/wen   # 构建
go test ./...                   # 测试
go run ./cmd/wen                # 运行（没配过模型时先进首次运行向导）
```

**在 Windows 上跑测试要把临时构建放进项目目录**：`go test` 把每个包编译成一个无签名的临时 exe 放在 `%TEMP%` 里跑，而 `execcmd` 的测试会真的起 `cmd /C del …` 去删文件——「临时目录里的陌生程序一启动就起 shell 删文件」正是杀毒软件的行为规则要拦的，于是那个包每次都以 `exit status 0xffffffff` 被杀掉，看上去像测试挂了。只在这条命令上设 `GOTMPDIR`，**不要用 `go env -w`**——那是用户级配置，会让本机所有 Go 项目都往这里编译：

```bash
mkdir -p .gotmp && GOTMPDIR="$PWD/.gotmp" go test ./...   # Git Bash 会把 $PWD 换成 D:/ 形式的路径
```

`.gotmp/` 已在 `.gitignore` 中，go 跑完会自己清掉里面的东西。PowerShell 里写成 `$env:GOTMPDIR="$PWD\.gotmp"`，它会留在当前会话里，用完 `Remove-Item Env:GOTMPDIR`。

改了文案、提示词、配置项或日志之后，两份语言包各查一次：

```bash
go test ./cmd/wen -run TestLocaleCoverage   # 界面侧 internal/i18n
go test ./cmd/wen -run TestPromptCoverage   # 模型侧 internal/prompt
```

它们双向比对（缺译报缺，改了键之后剩下的死键也报）。要导出待填的骨架：

```bash
WEN_I18N_DUMP=missing   WEN_I18N_OUT=<路径>   go test ./cmd/wen -run TestLocaleCoverage
WEN_PROMPT_DUMP=missing WEN_PROMPT_OUT=<路径> go test ./cmd/wen -run TestPromptCoverage
```

**查 gofmt 要先去掉 `\r`。** 工作区是 CRLF（`core.autocrlf`，库里存的是 LF），`gofmt -l ./...` 会把**每个** .go 文件都列出来，等于没有信号——正因如此格式漂移过很久没人发现。可用的做法是先把副本正规化成 LF 再比：

```bash
T=$(mktemp -d); git ls-files '*.go' | while read -r f; do
  tr -d '\r' < "$f" > "$T/a.go"; gofmt "$T/a.go" > "$T/b.go"
  cmp -s "$T/a.go" "$T/b.go" || echo "$f"
done
```

要回写就把 gofmt 的输出转回 CRLF（`awk '{printf "%s\r\n", $0}'`），别直接写 LF 进工作区。差异几乎全来自中文注释的宽度计算（gofmt 按东亚宽度对齐行尾注释与结构体标签），以及 Go 1.19 起对**文档注释**的规范化（`//` 后会补一个空格，包括后面接全角括号时）。
