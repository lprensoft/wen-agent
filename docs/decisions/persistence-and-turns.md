# 插件持久化与发起轮次

[← 返回文档索引](../README.md)　·　设计决策记录，只有中文

> 本篇迁出自 `CLAUDE.md`，原文未改。它记的是对应约束的**来历与判据**；约束本身以 `CLAUDE.md` 为准。两边若不一致，以 `CLAUDE.md` 为准，并回来更新这一篇。
>
> 范围：落盘约定、会话查询、定时状态、插件发起轮次与交互标记

## 插件持久化与生命周期约定

需要落盘的插件用 `InitContext.StateDir` = `<配置目录>/plugins/<插件名>/`（由 `Manager.initCtxFor` 从 `statePath` 推导，目录可能不存在需自行创建）。该字段为空表示没有可用的持久化位置，插件应在 `Init` 中返回错误拒绝启用，**不要**退化到写进程当前目录。`plugins/` 已在 `.gitignore` 中。要读会话数据分两档，**按需要的最窄那一档取**：只想知道「该落在哪个会话上」或「记下的会话还在不在」，用 `InitContext.Sessions`（`SessionQuery`：`LastActive` / `LastInteraction` / `Exists`）；真要读会话**正文**（检索、归档）才用 `SessionDir`。目录是个读写路径，为回答一个布尔值把全部对话的读写权限交出去不划算——心跳、定时任务与两个 IM 插件从前都是这么拿的。写入一律走 `StateDir`。

「最近活跃的会话」的判定规则（按 `LastActiveAt` 排序，旧会话缺该字段时回落 `CreatedAt`）归核心，不要在插件里各写一份——心跳与定时任务曾经就是两份逐行相同的复制品。注意 `LastActive` 与 `LastInteraction` 问的不是同一件事：前者挑会话，后者只答「上一次有人来过是什么时候」，把刚创建的空会话当成「有人来过」会让空闲衰减永不触发。

**初始化失败的诊断单独落盘**：`<配置目录>/plugins.diagnostics.json`（0600），与 `plugins.state.json` 分开。后者表达用户想开还是想关；一次启动失败不该把「想开」改写成「关」，否则下次启动就不再重试。成功初始化会清掉该插件的旧记录。诊断按已加载的表增量更新，等 `Resolve` 确认全部注册完成后才清掉已移除插件的记录——注册途中重建会把还没轮到的插件当成已卸载。评测用 `WithStateDir` 时诊断跟随临时目录，不污染正式配置。`Status.InitError` 让设置页与 `wen doctor` 能把「初始化失败」从「用户关的」里分出来；`Inited` 说明本次进程里是否真的初始化过；依赖未满足仍看 `Unmet`。从前三者都只是 `enabled=false`，界面上的「关着」看不出是哪一种。

`InitContext.Complete` 让插件用当前模型做一次一问一答（不带工具、不启用思考、不写会话），由 `Agent.Complete` 实现。它在 Agent 建好之前就要传进 `buildPlugins`，故 `main.go` 用闭包延迟取值。为 nil 表示当前不可用，插件应降级而不是崩掉；每次调用都是真实开销，只放在低频且信息即将丢失的路径上。「低频」是硬要求：心跳曾用它在**每一轮真人对话结束后**判定聊天热度，只为换回「加快/放缓/保持」三个词，于是用户每发一条消息都要多付一次模型调用——那件事后来改成了给模型一个工具（`set_heartbeat_interval`），模型在对话里自己定下次开口的时机，每轮零额外开销且粒度更细。**能让模型顺手用工具表达的，不要另起一次调用去问它。**

`CompactObserver.OnCompact(ctx, CompactEvent) (note string, err error)` 在 `compact` 用 `store.Replace` 物理删除历史**之前**由 `Manager.NotifyCompact` **广播给所有订阅者**（自动与手动压缩共用一个调用点）：`memory` 借此提炼长期记忆，`session_search` 借此归档原文，`roleplay` 借此保住最后一处场景演绎，各管各的领域。返回的注记由核心追加到摘要消息末尾，因此只落进该会话的历史。插件返回 error 只记日志不阻断压缩：压缩是上下文溢出时的保底手段，不能被插件卡住。历史带可见域标签时按标签分组，每组一次事件，`CompactEvent.Scope` 给出本组的标签。

**定时类状态记「上一次发生的时刻」，不记「还剩多久」。** 进程内的定时器只是执行手段，不是状态载体——它随进程消失，于是重启就把倒计时清零重算，重启比周期更频繁时那件事一次都不会发生（心跳曾经如此：只存了间隔，没存上次心跳时刻）。存了时刻之后，下一次由「时刻 + 周期」推算，重启天然延续；已经过期就补一次，但要给一个启动宽限期，别在服务刚起来的那一秒就动作。同理，带时效的缓存要连同取得时刻一起落盘（天气的观测），否则重启既产生数据空窗，又白打一次外部接口。按轮数累计的缓冲同理（`memory` 的提炼窗口）：只在内存里攒，重启就归零，「每 N 轮做一次」在重启比 N 轮更频繁时永远走不完。`scheduler` 的 `LastRun`、`mood` 的 `Updated` 是这条的既有实现，新写这类插件时照着来。另注：每轮都起 goroutine 写盘时，它们的完成顺序不保证，必须串行化并丢弃过期快照，否则晚到的旧内容会盖掉新进展。

压缩这个时机上要做的事必须**当场做完**，不能靠提示模型"稍后自己处理"：自动压缩无人值守触发、历史随即被物理删除，而"稍后"可能永远不会到来（会话可能就此结束）。

注意 `Init` 可能在运行时被反复调用（`SetConfig` 会重新 `Init`），此时可能有 in-flight 的 `Execute` 正在读插件字段——有状态的插件必须自己加锁，不要照抄现有几个内置插件在 `Init` 里裸写字段的写法。

插件向 system 消息注入的内容会随**每一轮** LLM 调用重复发送（`trimToBudget` 永不裁 `msgs[0]`），且计入自动压缩的判据。因此体量会增长的注入内容必须有硬上限，超限时降级要保住"存在性"信息而不是整条丢弃。

## 插件发起轮次约定

插件能以编程方式跑一轮完整对话：`InitContext.RunTurn`（写会话、带工具、注入 system 提示词，返回助手最终文本）、`NewSession`、`Compact`，均为闭包延迟绑定（`main.go`），nil 表示不可用应降级。`Manager.initCtxFor` 下发 `RunTurn` 时自动注入发起方标记（`WithTurnOrigin(插件名)`），插件无法伪装成前台；发起方随整轮消息落盘到 `StoredMessage.Origin`。

插件经 `InitContext.NewSession` 新建的会话，`Meta.CreatedBy` 记下发起方插件名（前台新建为空）。它由 `Manager.initCtxFor` 包装 `NewSession` 时写入：`NewSession` 没有 ctx，发起方只能在这里补；只写第一次，后到的路径不会把前台会话改标成后台的。侧栏据此把后台冒出来的会话标成「后台」，`StoredMessage.Origin` 仍负责轮次级的审计。

**per-session 轮次锁**（`Agent.turnLocks`）：前台 `Run` / `Compact` 排队；插件的 `RunTurn` / `CompactTurn` 忙时立即返回 `plugin.ErrSessionBusy` **不排队**——后台任务堆在锁上只会在解锁瞬间连环轰炸会话，跳过等下个周期才是对的。这把锁同时根治并发轮次交错写历史与压缩 `Replace` 覆盖并发 `Append` 的丢消息竞态。

**发起方可以否决本轮**：`WithTurnVeto(ctx, TurnVetoFunc)` / `ErrTurnVetoed`（`internal/plugin/turnveto.go`）让发起方在核心裁决完可见域、还没落任何东西之前叫停这一轮。判据归发起方——它比谁都清楚要送的东西是否还对得上这一轮的可见域、这一轮是否该被让开。回调返回 true 时轮次返回 `ErrTurnVetoed`；回调自身 panic 时经 `safelyErr` 转成一条普通错误，同样叫停但 `errors.Is` 匹配不到。`ErrTurnVetoed` 表示「这一轮本来就不该发生」，发起方据此回滚为执行而做的状态变更、待办保持待处理。它与 `ErrTurnNotStarted` 分工不同：后者是外部（预算、限额）把这一轮拦下，处置由发起方决定。与确认器同理按请求注入而不是放进 `InitContext`：插件是进程级单实例，放进去就成了「所有轮次都归它管」。核心在问完或轮次入口之后立刻把回调从 ctx 上摘掉，空闲通知与后续回调另起的轮次不会继承上一轮的投递条件。

**交互标记**：真人在对面的轮次（Web UI 的 chat handler、QQ 等远程 IM 插件）用 `WithInteractive(ctx)` 标记，核心只在此时更新 `Meta.LastActiveAt`。「最近活跃会话」按它判定（缺字段回落 `CreatedAt`，查询逻辑放插件侧）；机器自发的轮次（心跳、定时任务）不标记，否则以最近活跃会话为落点的后台功能会自我续命。

机器注入的提示词（如心跳）用 `WithEphemeralInput(ctx)` 标记为**一次性输入**：只在当轮发给模型，落盘带 `Kind=ephemeral`（审计与界面提示仍在），后续轮次的上下文、压缩摘要、会话标题都不含它，Web UI 渲染成一行来源提示而非用户气泡；助手的回复照常保留。抽掉 user 消息后 Anthropic 侧可能出现连续 assistant，其组装层本就合并同角色消息，安全。

后台轮次**不注入 confirmer**，execcmd 的「拿不到答复=拒绝」正是无人值守想要的默认；要接入远程确认（如 QQ 的 /apply //deny）由发起方插件自己 `WithConfirmer`。起 goroutine 的插件必须实现 `Stoppable`（只做取消 + 有界等待，不得等整轮对话），并保证 `Init` 可重入（先停旧循环再起新的）。`TurnObserver.OnTurnEnd` 在轮次收尾的同步路径上广播，实现必须快速返回，耗时工作自行开 goroutine。
