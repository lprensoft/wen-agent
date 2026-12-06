# 消息通道的协议与推送

[← 返回文档索引](../README.md)　·　设计决策记录，只有中文

> 本篇迁出自 `CLAUDE.md`，原文未改。它记的是对应约束的**来历与判据**；约束本身以 `CLAUDE.md` 为准。两边若不一致，以 `CLAUDE.md` 为准，并回来更新这一篇。
>
> 范围：九个消息通道的协议细节、通道与骨架的分工、后台推送与飞书 / Lark 的例外
>
> **更正（2026-12-06）**：下面原文「后台轮次（`Origin` 非空且非自身）」的判据漏了通道来源。实际判据还要排除由通道发起的轮次（`imbot.IsChannel(ev.Origin)`），否则两条通道绑同一会话时会互相回推。

远程 IM 通道目前是**九个插件、八套协议实现**：`qq_bot`（QQ 官方开放平台，WebSocket 网关）、`wechat_bot`（微信官方 ClawBot 插件，iLink HTTP 长轮询，扫码绑定走「插件操作入口」）、`feishu_bot` 与 `lark_bot`（飞书 / Lark，同一套实现的两次实例化）、`telegram_bot`（Bot API，HTTP 长轮询）、`discord_bot`（Discord Bot API，Gateway WebSocket 收私信、REST 发送）、`wecom_bot`（企业微信智能机器人，WebSocket 长连接，BotID + Secret 订阅，收单聊并主动推送）、`dingtalk_bot`（钉钉企业内部应用机器人，Stream 长连接收单聊，OpenAPI `batchSend` 发消息与推送，应用 AccessToken + robotCode）、`slack_bot`（Slack Socket Mode，App-Level Token 调 `apps.connections.open` 收 `message.im`，Bot Token 走 `chat.postMessage`；App Home 的 Messages 页必须打开）。企业微信没有可回带的 message_id：回复要透传回调的 `req_id`（24 小时内有效），普通回复用 `stream` 消息（`finish=true`，每段一个 `stream.id`，超长分段与「像人一样发消息」的多条回复由此各成一个气泡）；入站消息先进插件级 FIFO、由独立分发协程按到达顺序处理（读循环只收帧与回执），回执超时或等待被取消的 `req_id` 不再复用、后续段落改走主动推送（否则迟到的回执会被当成下一段的回执）；后台轮次走 `aibot_send_msg` 主动推送（单聊 `chatid` 就是 userid，前提是用户先说过话）；心跳是每 30 秒一条 `ping`，同一个机器人同时只允许一条长连接。钉钉的 Stream 帧要回带相同 `messageId` 的 ack，入站去重也用它；回调里的 `sessionWebhook` 只有约 30 秒有效期，回复与主动推送统一走 `batchSend`（主动推送要求用户先发过消息），单条按 3600 字节 / 1800 字分段。Slack 的每个 envelope 要回 `envelope_id` ack，`disconnect`（warning / refresh_requested / link_disabled）按正常断线重连；标准 markdown 会降级成 Slack mrkdwn，文本里的 `<@…>` 等控制序列会被转义，纯文本模式关闭 `mrkdwn` 解析；斜杠命令走 `slash_commands` 信封（只注册 `/wen`，子命令映射到骨架命令，避免占用 Slack 内置的 `/status`；骨架的帮助与确认文案通过 `CommandDisplay` 显示成 `/wen …` 的实际入口），入站文本先还原 Slack 的 `&amp;` / `&lt;` / `&gt;` 与 `<url|label>`、`<@…>` 格式，读循环用 ping/pong 与失活读超时触发重连。

**通道无关的部分一律走 `internal/imbot`**，不在插件里各写一份：配置项声明、白名单解析与 `imbot.Config` 组装收在 `imbot.NewCore` / `imbot.ParseWhitelist` / `imbot.ConfirmTimeoutField` / `imbot.OutputFields`，推送凭据的通用存储是 `imbot.PushTargetStore`；入站分发（去重、准入、`/apply` `/deny` 直投确认代理）、命令集 /new /status /compact /help、按用户串行的 worker、会话绑定与持久化（`sessions.json`）、确认代理、`WithInteractive` 与过程通知转发也都在这里。通道只实现 `imbot.Sender`（把一段文本发给某个用户）并把入站消息归一化成 `imbot.Message`。这是补课补出来的：QQ 与微信的确认代理曾是逐行相同的两份，命令层约六成重合——`internal/statustext` 当初正是这么分叉的。

留在插件侧的只有协议层：鉴权、收发、错误码、分段上限与格式降级（markdown 转纯文本共用 `internal/mdtext`）、推送凭据。`Message.ReplyTo` 是通道自定义的回复凭据，骨架不解释内容原样交回 `Sender`（QQ 是 msg_id，微信是 context_token，Telegram / 飞书 / Discord 是 message_id，企业微信是回调的 req_id，钉钉与 Slack 没有可回带的入站凭据、回复走 OpenAPI）。Discord 的 `Message.UserID` 直接用 DM channel ID：一条私信就是一个频道，回复、输入状态与后台推送都发给它。企业微信用 userid：单聊回复透传 `req_id`，主动推送把它当 `chatid`。钉钉用 `senderStaffId` 作为用户标识，回复与推送都把它当 `userIds`。Slack 用 DM channel ID 作为用户标识，回复与推送都发给这个频道。两个可选钩子把通道特有的概念留在通道里：`OnAccepted`（微信记住 context_token）与 `Typing`（微信的输入状态、Telegram 的 sendChatAction、Discord 的 typing endpoint）。`Push` 是主动推送（没有可回带的入站凭据时用），返回值要如实报告「有没有真的交给平台」——微信缺 context_token 时推不出去，转投方据此才知道那段话没送达；Discord 按 DM channel ID 直发，企业微信按 userid 发（用户没先说过话时平台会拒）；钉钉按 senderStaffId 走 `batchSend`，同样要求用户先发过消息；Slack 按 DM channel ID 走 `chat.postMessage`。`Config.Allow` 为 nil 表示**一律拒绝**而不是一律放行——某条通道忘了实现不该变成对全网开放。

九个插件都实现 `TurnObserver`：**后台轮次**（`Origin` 非空且非自身，如心跳、定时任务）落在 IM 绑定的会话上时，把助手最终文本推送给绑定用户——否则结果只进会话文件，远端永远看不到；前台轮次与自己发起的轮次不推（各有回复渠道）。推送凭据各不相同：QQ 走主动消息（无 msg_id，受限容忍）；微信必须回带 context_token，故按用户持久化最近一次入站消息的 token（`tokens.json`，0600），没有 token 的用户只记日志；Telegram、飞书与 Discord 按 chat_id / open_id / DM channel ID 直接发；企业微信按 userid 走 `aibot_send_msg`，同样要求用户先发过消息；钉钉按 senderStaffId 走 `batchSend`，同样要求用户先发过消息；Slack 按 DM channel ID 走 `chat.postMessage`。推送 goroutine 用插件自己的 ctx——广播的 ctx 在发起方轮次结束后立即被取消。

**同一套协议的不同租户域做成两个插件**（`feishu_bot` / `lark_bot`），判据是「凭证不通用且要能同时连」：飞书与 Lark 的接口、事件、SDK 完全一致，但国际版应用不能用于中国版，open_id 也是两套；一个插件只能存一份凭证就只能连一边。协议代码只写一遍，差异集中在 `larkbot.variant`（插件名、默认域、开发者后台地址、文案里的产品名），插件名不同意味着 `StateDir` 不同，白名单与会话绑定天然隔离。域**不做成配置项**——能在界面上改就等于允许「飞书插件连 Lark」，那是个必然失败的组合。以后再来一条 IM 时按这条判据决定合还是分。

飞书的收消息是唯一一处「协议层不自己写」的例外：长连接的线格式是 protobuf 私有协议，官方不公开，只能用 `github.com/larksuite/oapi-sdk-go/v3` 的 `ws` 包（好处是本机就能收事件，不需要公网地址）。发消息仍是手写 HTTP。SDK 回调带进来的 ctx 属于那一次事件投递，**不能拿去跑轮次**，要用插件自己的 ctx。
