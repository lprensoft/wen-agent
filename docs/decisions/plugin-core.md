# 插件核心边界与配置

[← 返回文档索引](../README.md)　·　设计决策记录，只有中文

> 本篇迁出自 `CLAUDE.md`，原文未改。它记的是对应约束的**来历与判据**；约束本身以 `CLAUDE.md` 为准。两边若不一致，以 `CLAUDE.md` 为准，并回来更新这一篇。
>
> 范围：插件的配置来源、核心扩展点清单、依赖方向、锁外回调与直接依赖的例外
>
> **更正（2026-12-06）**：下面原文第 22 条与代码不符，以此处为准。第 22 条：状态行不用 `InitContext.Lang`，`StatusLines(lang)` 的 `lang` 由调用方传入（Web `/api/status` 按请求语言，IM `/status` 按进程语言），插件须用该参数。第 15 条所列调用方应删去 `wen status`：CLI 只列出已启用与已禁用的插件，不输出状态行。

## 插件架构约定

核心（agent / session / server / llm）不包含具体工具；工具能力一律通过 `internal/plugin` 的 `Plugin` 接口以插件形式提供，内置插件放 `internal/plugin/builtin/<name>/`，在 `cmd/wen/main.go` 的 `buildPlugins` 注册。插件名限小写字母、数字与下划线（`Register` 强制校验，因为它会被用来拼持久化目录）。`Register` 注册的插件来源为 `builtin`，`RegisterExternal` 为 `external`，界面上以「内置 / 外源」标签区分。插件可通过 `SystemPrompt()` 注入提示词片段（可返回空串不注入），注入位置在环境块之后、用户配置提示词之前。插件可选实现 `Configurable`（`ConfigFields() []ConfigField`）声明可配置项，Web UI 设置页据此在插件卡片上显示齿轮按钮并生成配置表单；字段类型有 `int` / `bool` / `string` / `select` / `text`（多行，渲染成 textarea）；保存时由 `Manager.SetConfig` 校验、重新 `Init` 使其立即生效。

**插件的开关与配置只有一个来源**：`<配置目录>/plugins.state.json`（0600，因为里面含插件配置），由设置页维护。config.yaml **不再**支持 `plugins:` 段——两处都能配的时候，哪一份在生效需要记住一条优先级规则，而界面的改动又不回写配置文件，于是文件里的内容会慢慢变成误导；残留的该段由 `config.warnLegacyPlugins` 提示一句后忽略，不报错。`main.go` 的 `buildPlugins` 只给出「状态文件还不存在时」的初值：默认启用，`defaultOffPlugins` 里的除外。那张表现在列着四类理由，各自成立——**不配置就没法工作**（dual_persona 没触发词、weather 没城市、phone 没订阅源、九个 IM 通道没凭据），默认打开只会让人以为功能坏了；**空目录**（skills 的目录与 bookshelf 的书架是空的）；**出站**（web_search 会把从对话里推出来的查询发给第三方）；**权限过大**（`read_file` 能读任意文件、`exec_command` 能执行任意命令，这两样是「拿它当干活的 Agent」时才要的东西，且能绕过可见域直接读到会话文件与记忆目录，dual_persona 正是为此把它们声明为冲突）。整个角色演绎组**不在**表里：它们从前全在，理由是「依赖默认关闭的 roleplay」，而 roleplay 关着的理由是「没有角色设定就不成其为角色扮演」——那条理由成立，但结论下反了，该做的是给一个默认角色设定，而不是把功能关掉。初值的 `Config` 一律留空，插件自己声明的默认值就是初值，不在注册处重复一遍；**没存过值时生效的是哪一份由 `Manager.applyCfg` 按进程语言解析**，不是插件里的中文常量（见「国际化约定」）。

`NormalizeConfig` 的空串语义按类型区分：数值/开关/单选的空输入表示「用默认值」（界面对清空的 number input 提交的就是空串），而 `string` / `text` 的空串是合法取值——否则用户清空文本框后保存会看到默认值又长回来，字段永远清不掉。



插件可选声明 `Dependent`（`Requires() []string`）与 `Conflicting`（`Conflicts() []string`）。依赖是硬性的：依赖未满足时拒绝启用（校验放在 `Init` **之前**，避免产生副作用），被依赖的插件也无法在依赖方仍启用时关闭——拒绝而非级联关闭，因为界面没有确认或提示通道，级联只会表现为「另一个开关自己变灰了」。冲突只告警不阻止。依赖校验必须在**全部 `Register` 之后**由 `Manager.Resolve()` 统一做（register 是逐个进行的，依赖方可能先注册），且要显式检出依赖环。`Register` 阶段因此只登记：依赖未注册、被关掉或自己还在等 `Init` 的插件都不当场 `Init`，否则「校验在 Init 之前」就只是一句空话——生产里的注册顺序恰恰是依赖方在前。`Resolve` 先按依赖强制关闭未满足者（已经初始化过的要真的 `Stop`，长连接与后台循环不能只翻一个布尔值），再按依赖顺序补齐 `Init`；一次 `Init` 失败会继续影响依赖它的插件，所以整个过程迭代到稳定。被强制关闭的插件记在 `entry.forcedOff` 而不是直接改 `enabled`：状态文件是全量重写的，直接改会把强制关闭固化成用户意图，依赖恢复后也回不来。

**依赖方向同时约束提示词：插件的提示词只能引用它所依赖的插件的块名。** roleplay 引用 `[长期记忆]`、`[想起来的事]` 是安全的（它 `Requires` memory），反过来 relationship 依赖 roleplay，roleplay 就不能引用 `[关系]`——那句话会在 relationship 被关掉时指向一段不存在的内容，而模型不会报错，只会照着一个空指代往下演。两个插件要互相划清地盘时，**把话写在依赖方那一侧，单向即可**：`relationship` 的判据里说「一次明确表达过的不愿意归记忆的『边界』类」，memory 那边不必回指。同理，需要「谁归谁管」的分工说明时，先问哪一侧的插件一定在场。

给核心加东西时守住一条界线：加进核心的必须是**通用机制**而非具体功能。已有三十三处按此标准放行：

1. `InitContext.StateDir` —— 插件专属持久化目录；
2. `InitContext.Sessions` —— 会话的只读窄查询（最近活跃的会话、某会话是否还在）；`InitContext.SessionDir` —— 会话目录，只给要读会话**正文**的插件；
3. `InitContext.Complete` —— 辅助模型调用；
4. `CompactObserver` —— 压缩前通知；
5. **可见域**（`Scope` / `ScopeDecider` / `TurnPrompter`，见下节）；
6. `Requires` / `Conflicts` —— 插件间的依赖与互斥声明；
7. **操作确认**（`ConfirmFunc` / `WithConfirmer` / `ConfirmerFrom`，见下节）；
8. **插件发起轮次**（`InitContext.RunTurn` / `NewSession` / `Compact`，见「插件发起轮次约定」）；
9. `Stoppable` —— 插件停止钩子（禁用、重配、依赖强制关闭、进程退出四处由 Manager 在**锁外**调用）；
10. `TurnObserver` —— 轮次结束观察（`Manager.NotifyTurnEnd` 逐个 recover 广播）；`SessionIdleObserver` —— 轮次锁**真正释放**后的观察（`Manager.NotifySessionIdle` 在 `Unlock` 之后广播；`OnTurnEnd` 仍在锁内，等会话空出来再重试的后台工作靠它接上）；
11. **交互标记与会话活跃时间**（`WithInteractive` / `Meta.LastActiveAt`，见「插件发起轮次约定」）；
12. `InitContext.Status` —— 模型配置与会话用量快照，与 Web UI 的状态命令同源，远端界面（如 QQ 的 /status）据此保持一致输出。快照带着自动压缩的触发点（`CompactAt`），`CompactLoad()` 按与核心自动压缩相同的判据给出「用量占触发点的比例」——`body_sense` 的困意与心跳睡着时的整理都按它判断，别在插件里再抄一份阈值。
13. **轮次过程通知**（`WithTurnNotes` / `TurnNotesFrom`，`internal/plugin/turn.go`）—— 发起方按需安装回调，核心在每轮模型响应后送出完整思考链与工具名批次（**只有名字**：参数与结果可能载有隐私，转发与否不由核心替接收方决定）；不安装零开销。IM 插件的「展示思考过程 / 展示工具调用」开关（默认都关）据此把过程转发到远端，措辞与 Web UI 对齐（🧠 思考过程 / 🔧 调用工具）。
14. **插件操作入口**（`Actionable`，`internal/plugin/action.go`）—— 插件声明可在设置页触发的操作（如扫码绑定），状态含说明文字、一张可选 PNG 与一个可选链接原文（PNG 给图形界面、链接给终端界面自渲染成字符二维码，均只经内存下发不落盘）；操作的说明分两半——`Description` 是静态的、可翻译，`Detail` 放运行时事实（目录在哪儿、查到哪一版、装了哪几个），展示时接在译文之后，理由见「国际化约定」；`Actions()` 与 `SystemPrompt()` 同契约（廉价、每次刷新列表都调用），`StartAction` 立即返回、长流程放后台 goroutine 自带超时，进行中重复触发=重新开始。**按钮的含义取决于展示时的内容时**（批准的是说明里那一条提议），插件在 `ActionDef.Token` 里放一个凭据，界面点按钮时原样带回（`POST` 体的 `token`，经 `WithActionToken` / `ActionTokenFrom` 进 ctx），插件只认它指的那一个——按下时重新挑「当前那个」不行，插件自己记「最后一次展示的是哪个」也不行：那是全局的，两个窗口各开一份设置页，一边处理掉 A、刷新出 B，另一边停在 A 上的按钮就成了 B。凭据来自客户端，插件要当不可信输入核对（growth 只认磁盘上真有的域）。界面入口统一在齿轮的配置弹窗内（有操作或有配置项都会出齿轮，卡片上不单独摆按钮），点击操作弹出进展窗盖在配置弹窗之上、**配置弹窗不关**（否则填了一半的内容会丢，「测试」类操作就等于要求先保存）；关闭进展窗只停轮询不打断流程。
15. **插件状态行**（`StatusReporter`，`internal/plugin/statusline.go`）—— 插件向状态命令贡献一行运行状况（如心跳报当前节奏与下次时机），`Manager.StatusLines(lang)` 按注册顺序只收**启用**插件的非空行（禁用的插件报一行「已停」只是噪声）；与 `SystemPrompt` 同契约（廉价、无副作用）；带 lang 参数是因为它有两种去处——`/api/status` 按请求语言（与 `/api/plugins` 一致），IM 的 `/status` 与 `wen status` 按进程语言；不得在 `StatusLines` 里回头调 `InitContext.Status`（那条路径又会回到 `StatusLines`，是无限递归），也不能在 `Init` 内查状态，那仍是写锁内。措辞由插件自己负责，核心不解释内容；三处输出（Web UI、QQ、微信）统一从 `StatusInfo.PluginLines` / `/api/status` 的 `plugin_lines` 取同一份数据，接在会话行之后。 状态文本的**措辞**同样只有一份：Go 侧在 `internal/statustext`（QQ 与微信共用，此前是两份逐字节相同的复制品，改一处忘一处就会分叉），Web UI 因为跑在浏览器里另有一份（`app.js` 的 `runStatus`），改措辞时两边要一起动，`internal/statustext` 的测试盯着格式，`TestEnglishStatusHasNoChinese` 盯着拼出来的整段里没有汉字。版面按「一行说一件事」压紧：模型与思考深度同行，上下文窗口并进会话那一行——窗口大小单独占一行时，读的人还得自己拿它和用量做除法，而占用比例本来就在旁边。
16. **会话注记**（`InitContext.Notice`，`internal/agent/notice.go`）—— 插件往一个会话里留一行只给人看的说明（`session.KindNotice`）：落盘、在界面展示，但**永不进入模型上下文**，也不进压缩摘要、不计入 token 估算（与 `KindEphemeral` 正好相反，那个是「给模型看一轮、界面不当用户消息展示」）。存在的理由是后台工作与轮次不同步——插件发起的活儿在轮次收尾之后才跑完，那时 `/api/chat` 的事件流已经关闭，结果只能进日志。标签取自 ctx 的可见域（「在人格 A 的库里记了什么」也属于人格 A），发起方由 Manager 注入。实时送达经 `Agent.SetNoticeSink` → server 的 `noticeHub` → 常驻的 `GET /api/events`（一条流服务所有会话，前端按当前会话筛；订阅者积压就丢，内容已落盘、刷新即补齐）。同一条流还推 `turn` 事件（`Agent.SetTurnSink`：收尾且有内容时与 `SetLastMessage` 一起推；空回复的轮次只通知插件，不标未读）：只带会话 id、时间、发起方与一小段预览，界面据此标未读、在页面不可见时弹桌面通知——带整轮内容会把「随便看一眼列表」变成读完全部消息。`AppendNotice` **刻意不取轮次锁**：工具的 `Execute` 也可能想写一条，而那时本轮正持着锁，取锁就是自锁；代价是与并发压缩的 `Replace` 有极小概率丢一条注记，注记是旁注不是对话内容，丢了不影响任何后续行为。
17. **操作的草稿配置值**（`WithActionValues` / `ActionValuesFrom` / `ActionValueOr`，`internal/plugin/action.go`）—— 触发插件操作时，把配置弹窗里**尚未保存**的表单值经 ctx 一并交给插件，使「测试」类操作能先验后存（`weather` 测城市能不能解析，同样的形状可用于任何「测试连接」）。走 ctx 而不是给 `StartAction` 加参数，是为了不动已有实现的签名；值未经校验，就是界面原样提交的内容。**必须在 `StartAction` 内同步取出**——ctx 属于那个 HTTP 请求，响应发出后就失效了，而长流程在后台 goroutine 里。

18. **轮次失败转译**（`FailureTranslator`，`internal/plugin/failure.go`）—— 轮次失败时给插件一个把失败转成一句正常回复的机会（roleplay/dual_persona 据此把内容拦截演成角色的走神），核心不知道「拒绝」「拦截」这些概念。单所有者，但征询按**逆注册序**：提示词注入的约定是靠后注册的片段覆盖靠前的（里人格设定「优先于上文的角色设定」），一句台词该由最上层的声音说出——dual_persona 因此先于 roleplay 拿到里人格的轮次。只在真人在场（`WithInteractive`）的轮次尝试：后台轮次没人看，转译白费一次调用，还会把失败伪装成成功、干扰发起方（如心跳）的判断。转译文本以正常助手消息落盘（带本轮可见域标签），**原始错误转入会话注记**，真相不丢；配置类错误（`llm.IsConfigError`：401/403/404）插件必须放行原样报出，那类问题只有看到原文才修得好。

19. **会话注记旁听**（`NoticeObserver`，`internal/plugin/noticeobs.go`）—— 注记落盘并送达 Web 界面之后，由 `Manager.NotifyNotice` 广播给启用插件；IM 通道据此把后台工作的说明（如提炼的记录）按各自的「推送后台通知」开关推给绑定用户（`imbot.Core.PushNotice`），推送本身不产生任何会话记录。只推来源为插件后台工作的注记，四类不推：来源为空的（前台轮次的旁注，如失败转译留下的报错原文——前门为沉浸感藏起的东西不能从边路漏出去）、带可见域标签的（归属拿不准，宁可少推不泄漏）、IM 通道自己发的（给操作者看的旁注，推出去会暴露另一条通道）、路由不归本通道的；也刻意不做转投那套「自动接入唯一用户」。事件携带的是已截断的落盘文本，远端看到的与 Web 界面一字不差。

20. **压缩提示词追加**（`CompactPrompter`，`internal/plugin/compactprompt.go`）—— 插件给压缩摘要的生成提示词追加一段要求（roleplay 据此要求摘要保住关系状态、情绪走向、未了的话头与彼此的称呼），核心只负责拼进去并声明「与基础要求冲突时以追加为准」——基础要求是按任务型对话写的，把「寒暄客套」列为丢弃项，而关系的变化恰恰藏在那些来回里。与 `SystemPrompt` 同契约（廉价、无副作用、不调模型），按域压缩时每组各调一次，ctx 带本组的可见域。摘要保不住的**原文**（最后一处场景、最近几句原话）仍走 `CompactObserver` 的注记，两者分工：一个管「摘要怎么写」，一个管「摘要之外还留什么」。

21. **当日事实**（`DayReporter`，`internal/plugin/dayfact.go`）—— 插件为**某一天**补一句客观事实（weather 据此答那天的天气），`Manager.DayFacts(date)` 按注册顺序汇总启用插件的非空行，`InitContext.DayFacts` 把汇总交给要用的插件（memory 按日收束的日记靠它在正文前加抬头）。与 `StatusReporter` 同一族、同契约（廉价、无副作用、不调模型，且不得在实现里回头调 `InitContext.DayFacts`——那是无限递归）；先例是 `InitContext.Status` 返回的 `PluginLines`，插件早就在经核心的汇总读别家贡献的行。它存在的理由是「三条同时满足」那条规矩挡住了直接依赖：memory 不能 `Requires` weather（weather 又依赖 roleplay，那等于「想让日记里有天气就得打开角色扮演」），于是回到核心的通用机制。核心因此仍然不知道「天气」，也不知道这些行会被拼成一篇日记。**问的人在第二天才来问**，所以答的人要自己留档（weather 存最近 40 天的按日概要，数据是取现况时白带回来的）。

22. **进程语言**（`InitContext.Lang`）—— 这个进程在没有请求可依附时用哪门语言（判定顺序与下发范围见「国际化约定」）。插件在 `Init` 里存下，此后提示词、工具描述、状态行、会话注记与日志都按它取。核心只管透传：它不知道被取走的是提示词还是日志，也不知道插件会不会用。加进核心的理由与其它二十一条同形——几乎每个插件都要，而每个插件自己去猜一遍必然猜出好几种答案。

23. **回复预览**（`WithReplyPreview` / `ReplyPreviewFrom`，`internal/plugin/preview.go`）—— 与第 13 条同形：发起方按需安装回调，核心在模型流式输出时送出**当前这次响应到目前为止的全文**（不是增量：调了工具之后下一次响应从空开始，接收方据此就知道前面那段过渡话作废了，不需要另一个「重置」信号）；不安装零开销。回调在输出的同步路径上，必须立即返回。`imbot` 据此做「边写边显示」（`Config.Preview`，Telegram 的 `sendMessageDraft`）：节流在骨架里做（至多每秒一次、只送最新的一份），最后一次预览必须在正式回复**之前**送完；回复要转投别的通道时不预览——预览出现在这一侧，等于把另一面的话露在这一面。通道的开关默认关：开着就不像真人打字了。QQ 的流式消息没有接：它的流本身就是那条正式消息、已发出的前缀不能改，与工具轮次的「前面那段作废」、QQ 的 markdown 方言转换都对不上。

24. **角色状态**（`StateReporter`，`internal/plugin/state.go`）—— 插件向 Web UI 的「角色状态」页贡献只读快照（记忆索引、今日安排、现场……）。`Manager.State(lang, pinnedOnly)` 按注册顺序只收启用插件的非空块，按 `Category()` 分组，并执行硬上限（单块行数、单插件与总量字节数；超出的行累加进 `More`，整块被丢时置 `Truncated`）。与 `StatusLines` 同契约（廉价、无副作用），另加三条：**只读**（不写盘、不调模型、不发网络请求）、**只给人看**（绝不进入模型上下文、不落会话、不经 IM 转发）、**自己加锁**（会与轮次写入并发）。块带可选的 `Domain` 标签，插件按 `plugin.ReadDomains` 枚举全部域、每域一块；前端据当前会话最后一条真正的消息的域把其它人格折叠起来。块还可声明 `Pinned`（摘要进聊天页顶部那一行「此刻」）、`Collapsed`（默认收起）与 `Global`（不属于任何可见域，如心跳，任何人格下都显示），`PinnedOrder` 决定顶部那一行里的先后；`Manager.State` 的 pinnedOnly 只保留置顶块，插件经 `StateQuery.PinnedOnly` 提前跳过不需要的磁盘读取。行的语义见文件头，核心不知道「记忆」「日程」「现场」这些概念。

25. **可替换时钟与后台工作的人工驱动**（`InitContext.Clock` / `ManualTime`、`BackgroundWorker`、`TurnSettler`、`BackgroundObserver`，`internal/plugin/background.go`）—— 时间与后台调度不再由各插件直接绑死在系统时钟上：`Clock` 非空时插件读它取「现在」；`ManualTime` 为真时插件不得自起定时循环，到点该做什么由评测按虚拟时钟调用 `RunBackground` 同步执行；`TurnSettler.Settle` 在轮次彻底返回后执行 `OnTurnEnd` 登记的工作，并按 `Requires` 做拓扑排序（`growth` 依赖 `memory`，所以记忆先结算、反思才看得到刚落盘的昨日时间线），成环是运行错误。`BackgroundObserver.ObserveBackground` 在每次推进前记录外部状态（心跳据此维护忙碌结束后的缓冲），只观察不排期，查询保持无副作用。`runtimeOverrides` 的 `BeforeTurn` / `AfterTurn` 让评测在 `RunTurn` 入口扣预算；`plugin.ErrTurnNotStarted` 表示「这一轮没有开始」，插件必须回滚为执行而做的状态变更，未执行的待办保持待处理。手动待办不占 WaitGroup，`Stop` 必须正常返回。生产路径全为零值，行为与从前一致；核心仍然不知道「心跳」「日程」「反思」这些概念。

26. **文本向量化**（`InitContext.Embed` / `EmbedModel`，`internal/plugin/embed.go`）—— 把一批文本变成单位向量，核心不知道调用方拿它做什么。服务配置在核心一侧（`models.json` 的 `embedding` 段，设置页「模型」栏目里单独一块），**不是**插件配置：每个要用向量的插件各配一遍，等于把同一份密钥存几处、让用户对「哪些东西发给了谁」失去全局视野。三条不能松：**默认关闭、显式启用**（启用后记忆正文与用户输入会发给第三方，这个决定必须看得见；未启用时 `Embed` 返回 `ErrEmbedUnavailable`，那是常态不是故障，插件静默降级，不记日志不报错）；**向量必须连同身份存下**（`EmbedResult.Model` 随结果交回，而不是另问一次——配置可能在两次调用之间被改掉，另问就会把新身份贴到旧向量上；身份不同的向量不能比，换了模型整份重建）；**向量是可重建的缓存而不是真相**（正文只在原文件里，索引只存「文本哈希 + 向量」，哈希对不上就当没有，任何失败都退回不用向量的做法，并在一段时间内不再请求——它是默认关闭的增强，不能成为对话的故障点）。闭包始终非 nil、每次调用现读配置，设置页保存即生效，不需要重新 Init 任何插件。保存提供商的整档提交不会动 `embedding`（`Store.Save` 沿用已存的值），只有 `SetEmbedding` 能改；密钥留空时**只在服务地址没变时沿用旧值**，否则等于把旧密钥发给另一个主人。召回的三档阈值与 `memory` 里向量索引的细节见 `docs/plugins/memory.md`。

27. **本轮所在会话**（`WithSessionID` / `SessionIDFrom`，`internal/plugin/session.go`）—— 由 Agent 在轮次入口注入，告诉插件「这一轮落在哪个会话上」。后台轮次没有入站消息可依附（心跳、定时任务只知道自己被派到哪个会话），而媒体出口正是靠它找到「这张图该发给谁」。前台与后台一视同仁；核心只透传，不知道被取走的是用来问人、查状态还是投递。

28. **出站媒体**（`WithReplyMedia` / `ReplyMediaFrom`，`internal/plugin/replymedia.go`）—— 与第 7 条同形：核心在轮次入口安装一个 `func(llm.ImagePart) error`，插件把发给对方的图片交给它，由核心落盘、记进会话（`StoredMessage.Media`，只给界面看、绝不进入模型上下文）、并经 `EventMedia` 推给前台界面。图片是在工具执行中发出的，而带 `tool_use` 的 assistant 消息先一步落盘、store 又只追加，因此它挂到**下一条** assistant 上——顺序正好是先图后话；轮次没走完（护栏终止、模型报错）时没有下一条可挂，图片已在通道送出却进不了会话，只记日志（不为此造一条空 assistant 消息——Anthropic 不接受空 content）。`send_image` 据此在后台轮次也可用：**媒体的出口跟着这一轮的文字走，会话本身永远是记录**——前台 IM 轮次回给对面，后台轮次推给绑定了该会话的用户，前台界面轮次没有外部出口（文字走 SSE，图片留在会话与界面）。压缩时引用搬到摘要消息上，否则压一次照片就从会话里消失。

29. **状态修正**（`StateEditor` / `StateEdit` / `StateEditRequest`，`internal/plugin/stateedit.go`）—— `StateReporter` 的契约是只读的；需要主人直接修正状态页上那条记录时，插件另实现这个可选接口：`State()` 在行或块上挂 `Edits`（`Op`、静态已译的 `Label`、按类型声明的 `Fields`、可选的 `Confirm` 与 `Danger`），行身份放 `StateRow.ID`；`Manager.EditState(name, StateEditRequest)` 把界面提交的 {`Domain`, `Section`, `Row`, `Op`, `Values`} **同步**交回插件，由它核对并落盘。几条必须守住的：**`pinned` 查询里裁掉编辑描述与行身份**——顶部那一行只用来瞄一眼，不摆可写入口，也别让每轮都发的请求变大；**域名、行身份与操作都来自客户端，插件只认磁盘上真有的域、只按自己的数据核对行**，绝不拿它们拼路径；**写一律走插件自己的 store 接口**（校验、原子写、目录指纹缓存、向量索引的哈希重算都在那条路上），不直接改文件；**编辑描述计入状态块的字节上限**（字段值可能与行里已有的文本重复），单块至多四个操作、单操作至多八个字段，HTTP 层限 64KB 请求体、十六个值、单值 8KB；核心在锁外调用，panic 转成一条错误而不是吞掉——界面要知道这次改动成没成。它是**人**的修正入口：不经模型、不进上下文、不落会话；growth 的「只在反思轮次里改自己」是模型侧的门禁，人在设置页的修改不受它约束（与「批准只在设置页」同一条理由）。现已接入 people、memory 的索引与日记、scene、belongings、growth、bookshelf、agenda、body_sense、presence、relationship、mood 与 health；其余块按同一契约逐个加即可，不必再动核心。

30. **本轮否决**（`TurnVeto` / `WithTurnVeto` / `TurnVetoFrom` / `ErrTurnVetoed`，`internal/plugin/turnveto.go`）—— 发起方为本轮装一个否决回调，核心在可见域裁决之后、落任何东西之前问一次；判据由发起方自己定（要送的东西还对不对得上这一轮的可见域、这一轮该不该让开），核心不知道「生活事件」「投递范围」这些概念。按请求注入而不是放进 `InitContext`：否决只对这一轮成立，插件是进程级单实例，放进初始化环境就成了「所有轮次都归它管」。回调返回 true 时轮次返回 `ErrTurnVetoed`；回调自身 panic 时经 `safelyErr` 转成一条普通错误，同样叫停（不能因为发起方代码出错就绕过它声明的条件），但调用方不能用 `errors.Is(err, ErrTurnVetoed)` 把它当成「主动让开」。两种路径都没有模型调用、没有消息落盘、也没有轮次结束通知；发起方据此回滚为执行而做的状态变更、待办保持待处理。它与 `ErrTurnNotStarted` 分工不同：后者是「外部把这一轮拦下了」（预算、限额），处置由发起方决定；前者是「这一轮本来就不该发生」，发起方自己知道原因。核心在问完（或轮次入口）之后立刻把回调从 ctx 摘掉，空闲通知与后续回调另起的轮次不会继承上一轮的投递条件。

31. **运行时就绪**（`InitContext.Ready`，`cmd/wen/runtime.go`）—— 一个在装配完成时关闭的 channel：依赖裁决与插件初始化都已完成、Agent 已发布。插件如果在 `Init` 里就开始消费外部输入（IM 长连接、定时器），应先等它再调用 `RunTurn` / `NewSession`，否则启动窗口里的消息会在插件状态尚未恢复、Agent 尚未就绪时被处理掉；确实无法等待的路径必须把 `ErrTurnNotStarted` 当作「这一轮没有发生」回滚，不能把失败记成完成。为 nil 表示没有这个信号（测试或独立使用），按已就绪处理；可用 `plugin.WaitReady` 等待。它是在「注册顺序不等于依赖顺序」之后暴露出来的：IM 通道没有依赖，在 `Register` 阶段就启动；`agenda` 依赖 `roleplay`，恢复忙碌状态要等 `Resolve`。没有这个信号，重启时扣留的消息会被提前放行并从 `held.json` 删除，而 Agent 还没就绪，那一轮失败后不会重新入队。

32. **工具历史脱敏**（`ToolHistoryRedactor`，`internal/plugin/plugin.go`）—— 工具的参数在助手消息落盘前、回执在工具消息落盘前各被问一次，返回写进会话历史的那一份；当轮发给模型的仍是原文（执行工具与同一轮的下一请求都依赖原文）。含只应在当轮出现的内容的工具实现它，避免正文绕过可见域过滤、从历史里进入后续每一轮。一旦参数被改写，核心连同 `ResponsesItems` 一起清掉（里面同样存着 `function_call.arguments`），否则 Responses 协议原样回放会绕过脱敏。改的只能是落盘副本，不得改动当轮内存里的消息。

33. **轮次失败观察**（`TurnAbortObserver` / `TurnAbortEvent`，`internal/plugin/turn.go`）—— 与 `TurnObserver` 分开：`OnTurnEnd` 只给真正走完的轮次；失败轮次在用户输入落盘之后、失败返回的同步路径上广播，带 `Err` 与 `ToolsRan`（失败前是否已经执行过工具）。入口预算拦截与可见域否决还没有开始过一轮，不广播。观察者据此区分「还没执行工具的失败」（保持未完成、可以重试）与「已经执行过工具、可能改过外部世界的失败」（不能当作没发生，否则重试会把同一件事再做一遍）；实现必须快速返回。

任何插件都能用，核心不知道「记忆」「检索」「召回」「人格」「场景」「现场」「持有物」「人物」「日程」「关系」「心里话」「天气」「身体」「健康」「心情」「文风」「危险命令」「心跳」「定时」「技能」「QQ」「微信」「飞书」「Lark」「Telegram」或「更新」这回事。

`skills` 是这条界线的一次正例检验：外面那套「技能」（一批用户自己安装的 SKILL.md，模型按需读取）在本项目里不需要核心加任何东西——`StateDir` 拿目录、`SystemPrompt` 常驻一份「名称 + 用途」的清单、工具返回正文，现有契约刚好够用。它的正文之所以走**工具返回值**而不是任何提示词注入，是「上下文分层约定」直接推出来的：按需加载意味着内容会在第 N 轮才出现，落进 system 或 `<本轮状态>` 都会让整段前缀作废，而工具结果是追加进历史的，此后前缀不再变动。它排在角色演绎那组之后，理由与 `memory` 相同（见 `buildPlugins` 的注释）。

**插件之间的直接 Go 依赖只在一种形状下允许**：只读、接口窄到只答一个问题、双方用 `Requires` 绑定启用状态——三条同时满足。先例是 `people.Lookup`（`Known` / `Names`），由 `main.go` 经构造函数交给日程插件校验「和谁」。它不是核心机制，核心仍不知道「人物」；之所以不走 `cue` 那类共享基础设施，是因为那是事件通道，而这里要的是一次同步的查询。替代方案——对方自己读这边的文件，或不校验只靠提示词——都更差：前者把文件格式变成了两个插件的契约，后者正是人物库要解决的问题。超出这三条的需求（写入、宽接口、单向依赖）回到共享基础设施或核心通用机制去想。

**核心对插件的回调一律在锁外进行。** `Manager` 先在锁内快照「实现了某个接口的启用插件」（`enabledAs`），再到锁外逐个调用，每次调用都过 `safely` 兜住 panic（单个插件不该连累整轮对话）。这不是风格偏好：Go 的 `RWMutex` 在有写者排队时会挡住后续所有 `RLock`，读锁一旦跨进插件代码，插件里一次反向调用就会永久卡住——而 `OnCompact` 里有一次真实的模型往返，那把锁会一直握到提炼结束，期间在设置页拨一下开关就足以让整个服务停住。代价是快照与调用之间有个窗口，期间刚被禁用的插件仍会被回调一次，可接受（插件本就要求自行加锁、`Init` 可重入）。例外只有两处，都留在锁内：`Init` 要与开关状态一起原子完成，依赖与冲突的推算要看一致的整张注册表——因此 `Init` 内不得反向调用 `Manager`，`Requires` / `Conflicts` 必须是静态声明。
