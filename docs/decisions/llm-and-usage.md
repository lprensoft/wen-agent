# 模型配置、思考参数与用量预算

[← 返回文档索引](../README.md)　·　设计决策记录，只有中文

> 本篇迁出自 `CLAUDE.md`，原文未改。它记的是对应约束的**来历与判据**；约束本身以 `CLAUDE.md` 为准。两边若不一致，以 `CLAUDE.md` 为准，并回来更新这一篇。
>
> 范围：models.json 覆盖层、首次运行向导、各提供商的思考与缓存写法、用量账本与预算闸门

## 模型配置约定

提供商与模型由 `internal/modelcfg` 管理：config.yaml 的 `model:` / `providers:` 段（可选）是初始值，Web UI 的改动写入 `<配置目录>/models.json` 覆盖层（0600 权限，含明文密钥，不入库），**永不回写 config.yaml**（`${VAR}` 在解析前展开，回写会固化明文并丢注释）。同名条目由覆盖层完全覆盖，config.yaml 新增的提供商仍可见（`source=config`），界面删除写「删除坠碑」，未改动过的条目不落盘。保存与切换后由 `Agent.SetModel` 热生效，一轮请求全程使用入口处取的同一份快照。

**config.yaml 整个是可选的，新用户一个配置文件都没有。** 第一次运行 `wen` 且没有能用的模型时进首次运行向导（`cmd/wen/onboard.go`，也可 `wen onboard` 重跑），只问模型提供商、API Key、模型与端口，其余全取默认值。几条必须守住的：

- **「有没有能用的模型」只由 `modelcfg.Store.Resolve` 判**（含缺密钥），不在 `config.Load` 里判。Load 只校验 config.yaml 里**写了**的东西——此前它在合并 models.json 之前就查密钥，于是 models.json 配好了的人照样起不来，连 `wen config` 都进不去。`config.Default()` 因此不带任何提供商，`modelcfg.NewStore` 载入时也放行零个提供商（「至少保留一个」只在保存时把关）。
- **向导的答案各归原处，不新开文件**：模型走 `modelsBackend.saveModels` 进 models.json（服务在跑时经接口，当场生效）；端口与语言只在与默认值不同、且还没有 config.yaml 时由 `config.CreateMinimal` **新建**一份只含这几项的文件。已有的 config.yaml 一律不改写，那时向导也不问端口。
- 端口一项存在的理由是 8080 被占用时服务起不来，所以向导只在默认端口确实被占时才把预填值换掉；`serve` 也先 `net.Listen` 再宣布「已启动」，占用时给出该怎么改的提示。
- 不在终端里（`isInteractive` 为假）不进向导：打一行提示后退出，不能卡着等一个永远不来的输入。
- **向导解决不了的不进向导**：当前提供商来自 config.yaml、只是密钥为空（几乎总是 `${VAR}` 没设）时直接点名报错——进向导只能再加一家、把明文密钥存进 models.json，从此永久压过 config.yaml；同一配置目录已有实例在跑时也报错，离线改 models.json 会被它下一次保存整个盖掉。
- 旧版 `Default()` 带的 `model.provider: deepseek` / `name: deepseek-v4-flash` 由 `config.legacyModelDefaults` 补回（只对写了 config.yaml 的人、只认名叫 deepseek 的提供商；模型名补成 `deepseek-flash`，旧名已下线），否则只写了 `providers.deepseek` 的老配置升级后会起不来。
- 试连与设置页的「测试连接」共用 `llm.Probe`，判据只有一份。

新增 API 模式需在 `internal/llm/factory.go` 的 `KnownTypes` 注册并实现 `Provider` 接口（构造参数走 `llm.Config`）。Anthropic 侧只支持当前世代模型的参数形式（`thinking:{type:"adaptive"}` + `output_config.effort`，不发 `temperature`），带签名的思考块通过 `llm.Message.ReasoningBlocks` 原样回传，无签名的一律丢弃。几条随新一代模型（Fable 5.1 / Opus 5.5 / Sonnet 5.5）补上的规矩：

- **只回传本轮的思考块**，已经结束的轮次剥掉（正文与工具调用照留）。新一代模型只接受「之前的 system、tools 与每条消息都没变」的思考块，而我们的历史**不是只追加的**——本轮状态块下一轮就去掉、一次性输入事后剔除、日界线事后补、还有压缩——回传上一轮的就是整个请求 400。改「上下文分层约定」里任何一处让历史在轮次之间变化的做法时，这条仍然成立；反过来，想让历史回到只追加，得先把这几样都挪走。代价要知道：Opus 4.5 起、Sonnet 4.6 起的模型默认本会保留之前各轮的思考。本轮之内**通常**只追加，但预算裁剪与轮中工具列表变化也会改前缀，所以收到「Invalid `signature`」的 400 时剥掉全部思考块重发一次（官方给的做法，原样重发没用）。本轮的签名思考块即使文本为空也要回传（omitted 与工具间进度块），少一个就是「部分丢弃」。
- 思考开启时要求 `display: "summarized"`：新一代模型默认 omitted，不要的话界面上的思考过程是空的。`display` 只能跟 adaptive 同发。
- **关闭思考按报错学**：先发 `disabled`，400 里点名 `between_tools` 就换它（Sonnet 5.5），说 `thinking.type.disabled` 不支持就退到 adaptive + `low`（思考常开的模型；只是不发 thinking 的话它按默认档位去想，而压缩、记忆提炼这些内部调用正是以 off 发起的），学到的写法按模型记在 provider 里。不维护「哪个模型认哪种写法」的表——每出一代就要改，漏一次就是关掉思考的用户整轮报错。
- DeepSeek 相反：请求带工具时要回传**所有**之前轮次的 `reasoning_content`，核心因此不在历史里丢思考内容，剥不剥由各 provider 决定。

提供商级的 `prompt_cache`（config.yaml 的 `providers.<name>.prompt_cache` 与设置页的开关，三态 `*bool`，未设置=开启）只对 anthropic 有意义——只有它要求调用方在请求里显式打断点，且缓存写入单独计费。它必须是个**看得见的开关**而不是默认行为：命中按约十分之一计费，而未命中的写入要多付约四分之一，使用节奏比缓存有效期还慢的人（消息间隔常常超过几分钟）开着就是一直在付写入的钱。openai_compat 那边（DeepSeek、OpenAI）的缓存由服务端自动维护，没有开关可言，命中与否只取决于前缀是否稳定。

## 用量与预算约定

模型调用的用量由 `internal/usage` 记进 `<配置目录>/usage/` 下的按日分片账本（`YYYY-MM-DD.jsonl`，一行一次带回实测用量的调用，只追加），单价只来自 models.json 的模型条目（config.yaml 没有模型条目，也就没有价格），预算设置是 `<配置目录>/usage.json`——**它是限额的唯一来源**：`wen usage`、`wen status`、`/api/status` 与预算闸门都读这一份。金额是按**当前**价格表现算的估算（账本只存 token），多币种不折算、并列报出；没填价格的用量计「未定价」，不算成 0 元。模型试连与嵌入调用不入账：前者是一次显式探测，后者那条接口不返回用量。

几条改动时必须守住的：

- **所有带回实测用量的模型调用都要入账**，入口只有 `Agent.recordUsage`（轮次成败各一笔、压缩、辅助调用，`Kind` 与 `Origin` 决定报告里的归属；不带发起方的后台辅助调用记成 `internal`；`u == nil` 时直接返回，提供商不报 usage 的调用因此没有记录，也不计入请求数与预算已用量，`TestUsageAbsentProviderWritesNothing` 锁的就是这条）。新增一条绕过 Agent 直接调 provider 的路径，等于让「这个月花了多少」悄悄少一块。
- **记账是旁路，但账本故障的几档后果不同**：**运行中**某一笔追加失败只记一条日志（`usageWarned` 只提示一次），那一笔仍计入已用、照常拦，不能因此让对话失败；`writeFailed` 只活在运行中的 `Budget` 里、磁盘上查不到，所以只能由运行中的服务报告（网页与 IM 的 `/status`、`GET /api/usage` 的 `budget.write_failed`）；`wen usage` / `wen status` 从磁盘重算，合计可能偏低而无告警。**启动时**写入探活失败（`MarkLedgerDegraded`）或首次扫描失败（`scanFailed`）都进降级、一律放行；前者一次成功记账或重扫即清，后者**只能**靠一次成功的整月重扫——成功记账不够，本月历史还没读全。重试不早于 `rescanRetry`（30 秒），由下一次 `Status`（预算判定、状态查询）触发，没有后台定时器。账本目录不可写时服务照常启动。
- **账本读不出来时不拦**：扫描失败期间一律放行、状态标降级，恢复条件（一次成功的整月重扫，由下一次 `Status` 触发）见上一条。**启动时** `usage.json` 读不出有效值，这次运行按默认值（不设限）跑；此后刷新用量页只调 `MarkReady` 清降级标记，**不会换掉运行中的设置**——上限要页面保存一次或重启才生效。**运行中**把 `usage.json` 改坏是另一回事：报表只报 `settings_error` 与「仍是旧值」，运行中的限额照旧按上次加载的那份拦，只有保存一次或重启才换（重启后文件仍无效才退回不设限）。坏分片与写失败不并进降级——能读的照常算、照常拦；坏分片各报告都会标「合计可能偏少」，写失败只有运行中的预算能标（见上一条）。金额按预算币种用纳单位整数累加（浮点累加会让「恰好到限」判不出来），别的币种另存并计入 `CostInexact`。
- **前台的一轮总能走完，后台的轮次在每个模型请求前重判**（`budgetBlocked` 的 `interactive` / `started` 两个参数）。`over` 只决定前台是否也拦：到限后后台一律停，所以 `block_all` 切回 `skip_background` 只恢复前台，要恢复后台得调高或取消上限。中途被拦要报成「轮次已开始」，插件据此按「这一拍已经过去」处理（心跳不回滚、调度任务不重放），额度恢复后不会把同一件事再做一遍。
- **保存模型配置时重扫本月预算**（单价可能刚改过），且排在应用当前模型之前——应用失败时价格已经落盘，预算更不该继续按旧价算。保存预算设置先落盘再热更新；`usage.json` 版本比程序新时拒绝覆盖（409），那份文件里可能有本程序不认识的字段，覆盖一次就被抹平了。
- **`wen eval` 把账本与设置搬进临时目录**（`usageDirFor` / `usageSettingsFor`）：评测期间的调用不污染真实账本，也不会被开发机上真实的限额拦住。

