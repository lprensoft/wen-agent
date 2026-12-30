# 消息通道

[← 插件总览](README.md)　·　[← 返回 README](../../README.md)　·　中文　·　[English](../en/plugins/im.md)

## 远程使用（qq_bot / wechat_bot / wecom_bot / dingtalk_bot / feishu_bot / lark_bot / telegram_bot / discord_bot / slack_bot 插件）

九条通道，都把一个远端用户映射成一个普通会话——远程会话就是普通会话，Web UI 刷新即可看到，两边聊的是同一份历史。默认都不启用。

通道无关的部分（入站分发与去重、命令集、按用户串行、会话绑定、确认代理、推送）只有一份实现，各插件只负责自己的协议层，所以下面这些约定在九条通道上完全一致：

- **命令集**：`/new` 开新会话、`/status` 看模型与用量、`/compact` 手动压缩、`/help`，以及危险操作确认的 `/apply` / `/deny`。
- **白名单之外一律拒绝**，只记日志。白名单为空时拒绝所有人；陌生用户的 id 会写进日志，方便你抄进白名单。
- **危险操作可远程确认**：`exec_command` 需要确认时，请求推到远端，等 `/apply` 或 `/deny`；超时按拒绝处理。拿不到答复不等于得到许可。
- **后台轮次会推送**：心跳、定时任务这类后台轮次落在绑定的会话上时，助手的最终文本会主动推给远端——否则结果只进会话文件，你在手机上永远看不到。前台轮次、自己发起的轮次、以及**由别的通道发起的轮次**都不推，那些各有回复渠道。
- **过程可选转发**：「展示思考过程」与「展示工具调用」默认都关。工具只转发名字，参数与结果可能载有隐私。
- **后台通知可选推送**：「推送后台通知」（默认关）把记忆提炼这类后台工作留在会话里的说明原文推给绑定用户，与 Web 界面看到的一字不差，推送本身不写入会话。只推插件后台工作产生的：带可见域标签的（归属拿不准，宁可少推也不把一面人格的动静泄漏到另一面）、前台轮次的旁注（如失败转译留下的报错原文——前门为沉浸感藏起的东西不从边路漏出去）、IM 通道自己发的操作者旁注，都不推。
- **合并连发消息**：真人常把一句话拆成三条发。「合并连发消息」（默认 3 秒）把同一个人在窗口内连发的普通消息合成一轮再回复，每来一条重新计时，总等待不超过三倍窗口；正在回复时到达的几条，出队时同样合成一轮。命令（`/new` 等）不参与、立即处理，窗口里已攒的先成一轮。设为 0 关闭，恢复逐条回复。
- **像人一样发消息**：「像人一样发消息」（默认关）做三件事：回复按段落与句子拆成几条（每条约 120 字、最多 6 条，代码块与表格整段不拆）、两条之间按上一条的字数模拟打字间隔（0.4–2.5 秒，期间亮「正在输入」）、并在这条通道发起的轮次里提示模型用聊天的口吻说话（短句、口语、不用标题列表加粗）。后台轮次推过来的话同样分条。命令回执、错误提示、确认请求与过程通知不分条、不延迟；Web UI 与 CLI 不受影响。关着时行为与从前完全一致。
- **忙时晚点回**：「忙时晚点回」（默认关）让角色忙着、睡着时不秒回。忙不忙看[日程](life.md)里进行中的活动与[心跳](background.md)里的睡眠：重忙时消息最多等十分钟（抽空看一眼），完全顾不上时等到忙完（提前忙完就提前回），睡着时攒到「多久被吵醒」（默认 15 分钟）才算被吵醒，轻忙照常回。等着的时候不亮「正在输入」，期间连发的几条到时合成一轮。回的那一轮会告诉角色消息是多久前发来的、那时在做什么，道不道歉、怎么解释由角色自己定。等待一律不超过平台的被动回复窗口（QQ 最多等 45 分钟），命令照常立即处理。扣着的消息存在盘上，重启后按原来的到达时刻接着算。Web UI 不受影响。
- **可以按人格分流**：开启 `dual_persona` 的分通道后，回复发往当前人格所属的那条通道，与你从哪条通道说话无关（见[双重人格](roleplay.md)）。
- **图片**：九条通道都会把私聊里的图片下载下来交给模型（图片消息也可以不带文字）。一次最多 4 张、单张 5 MB、总计 10 MB，只收 PNG / JPEG / GIF；下载后会完整解码校验，损坏或超限的图片回一句提示，不会进会话。企业微信的图片是加密的，按 AES-256-CBC 即时解密；钉钉用回调里的 `downloadCode` 换临时链接；微信 iLink 走 CDN，按 AES-128-ECB 解密（图片没有密钥时按明文下载）。
- **文件**：九条通道都会把私聊里的普通文件下载下来交给模型，单次最多 4 个、每个 20 MB、总计 40 MB。文件落在会话附件目录，正文里补一行路径说明，模型需要时用 `read_file` 读取（该插件默认关闭，要用需在设置页打开）。消息里只持久化相对附件引用，路径在组装上下文时按当前会话目录解析，导出/导入或搬到别的机器后仍然有效。企业微信、钉钉与微信 iLink 的文件同样加密，按各自协议即时下载解密；视频仍留到后续版本。
- **语音（入站）**：QQ、企业微信、钉钉、微信 iLink 四条通道直接用平台自带的语音转写（QQ 的 `asr_refer_text`、企业微信的 `voice.content`、钉钉的 `recognition`、微信的 `voice_item.text`），转写文本以「【语音】」（英文 `[Voice]`）前缀拼进正文交给模型，不下载音频、不调用模型转录，零额外成本。平台没给转写的语音回一句暂不支持。飞书 / Lark 的语音消息仍回暂不支持。Telegram、Discord、Slack 则取决于设置页的语音识别（ASR，配置在 `models.json` 的 `speech.asr`）是否已开启且填完整：开启后只拦截「语音消息」——Telegram 的 `voice` 消息（按 `file_path` 保留 `.oga` 等真实后缀，上限 25 MB）、Discord 的原生语音消息（消息对象顶层 `flags` 带 `IS_VOICE_MESSAGE = 8192` 标志，且音频附件 `content_type` 为空或 `audio/*`；附件自身的 `flags` 或 `duration_secs` 不作判据）、Slack 的语音 clip（`mimetype` 为 `audio/*` 且带 `duration_ms > 0`；普通上传的 mp3/wav 不带这个时长字段，不会被误当语音）。Discord 与 Slack 单次最多下载 4 段（单段 ≤25 MB、合计 ≤40 MB），超出部分跳过并提示；合并窗口合成一轮时也按同样的条数/总字节预算拆批，不会无限累积。转写经核心 `InitContext.TranscribeAudio` 完成（按真人交互标记过预算闸门，返回 `usage` 时按 `helper` 入账且账本来源 `Origin` 记为该通道插件名而非网页前台），在按用户串行的 worker 里进行、每段独立超时，不阻塞其他用户。正常路径音频只在内存流转、转写后立刻丢弃，不作为普通文件或会话内容落盘、不发给模型；唯一例外是开启「忙时晚点回」时，语音字节与图片/文件一样暂存在 0600 权限的 `held.json` 里，重启恢复放行后再转写。合并顺序固定为「原文字/caption 在前、成功转出的片段带本地化前缀按到达顺序排在后」；部分片段转写失败不会丢掉已成功的片段或原文字。部分片段没转出来但已有其它片段成功时，会先给用户发一条简短的本地化轻提示（说明有几段没转出来、先按听到的回复），不打断后续 `RunTurn`（预算分支不会叠加这条轻提示）。纯语音（无文字、无图片、无文件且一段都没转出来）在没听清、全部转写失败或超预算时只回对应提示一次、不进模型。只要还带有文字或图片/文件附件等其他内容（`hasOtherContent`）且全部没转出语音：失败或空转写先发一句不特指文字的其他内容提示再继续处理；预算拦截（`budgetHit`）不单独发本地预算提示，直接进轮次交给模型轮次入口的预算闸门给出统一的超限说明（`OverBlockAll` 下文字与附件轮次同样会被预算拦下并报预算；`OverSkipBackground` 下交互语音转写按前台放行、本就不会触发本地 `budgetHit`，若自定义实现返回预算错误但轮次放行则直接处理其它内容、不额外弹预算提示）；同理部分片段成功但后续段超预算也会进入轮次，不在本地另发预算提示——本地 `voice_budget` 只在「最终不进轮次的纯语音预算拦截」时发恰好一次。带其它内容时 `ErrSpeechUnavailable`（转写功能未启用或临时不可用）不发这句提示，保留原文字与图片/文件直接处理；多段纯语音中途超预算若因已有成功片段进入轮次，同样不重复发本地预算提示。转写未启用或探针不可用时各通道行为与从前逐字节一致（Telegram 纯语音仍回「暂不支持该消息类型，请发文字。」，Discord、Slack 的音频附件仍按普通文件下载，Telegram 以 `document` 发来的普通音频文件任何时候都走普通文件路径）。
- **表情回应**：启用 `reaction` 插件后，模型可以在对方的消息上加一个表情（赞、爱心、笑、哭、惊讶、思考、庆祝、加油、收到之一），与文字回复并存或单独使用，一轮只回应一次。Telegram 用 `setMessageReaction`（表情限平台白名单）、Discord 用私聊消息上的 Unicode 表情、Slack 用 `reactions.add`（需 `reactions:write`）、飞书 / Lark 用 `im/v1/messages/:id/reactions`（需 `im:message.reactions:write_only`）。QQ、微信、企业微信与钉钉的公开接口里未找到单聊表情回应，调用会明确报不支持。后台轮次与网页界面没有可回应的消息。
- **发图 / 发文件**：启用 `media` 插件后，模型可以调用 `send_image`（PNG / JPEG / GIF，单张 5 MB）或 `send_file`（普通文件，单个 20 MB）把工作目录里的媒体发给这个会话的收件人。图片还会留在对话里，网页界面看得到。媒体跟随分通道路由：开启 `dual_persona` 后回复该发往哪条通道，媒体就发往哪条；投不出去时明确报错，不会回落到来源通道。真人发起的 IM 轮次用它自己的回复凭据；心跳、定时任务这类后台轮次没有入站消息，按会话推给绑定的用户；网页界面轮次没有外部出口，图片留在会话与界面（`send_file` 暂不展示）。发图：Telegram `sendPhoto`、Discord multipart、Slack 外部上传（Bot Token 需 `files:write`）、飞书 / Lark 先上传拿 `image_key`、QQ 富媒体上传后 `msg_type=7`（暂不支持 GIF）、企业微信分片上传拿 `media_id`、钉钉 `media_id` 填进 `sampleImageMsg`、微信 iLink 走 CDN（AES-128-ECB）上传。发文件：Telegram `sendDocument`、Discord multipart、Slack 外部上传、飞书 / Lark `im/v1/files`、企业微信分片上传后 `msgtype=file`、钉钉 `media_id` 填进 `sampleFile`、微信 iLink 用 `media_type=3` 的 `file_item`；QQ 官方富媒体接口的文件类型仍标注「暂不开放」，调用会明确报不支持。**语音回复（TTS）**由 `voice` 插件的 `send_voice` 提供（见[角色的生活 · 语音](life.md#语音voice-插件)）：音频格式固定 MP3，原生语音气泡支持网页（`<audio controls>`）与 Telegram（`sendVoice`），其余七条通道不实现 `VoiceSender`，调用会返回不支持并提示模型改用文字（已落盘的语音仍留在网页对话里，不会静默发成普通文件）。前台 IM 轮次若语音已真实投递成功且模型最终没有补充正文，骨架不会再多发一条「（本轮没有文本回复）」占位提示；投递失败或未实际外发时仍保留原提示。视频仍留到后续版本。

各自的协议层：

| | 通道 | 凭证 | 要注意的 |
|---|---|---|---|
| `qq_bot` | QQ 官方开放平台，WebSocket 事件网关 | AppID / AppSecret | 被动回复带 msg_id（同一条消息 60 分钟内最多回 4 条，超限降级为主动消息）；C2C 私聊；官方富媒体接口的文件类型仍标注「暂不开放」，出站文件会明确报不支持 |
| `wechat_bot` | 微信官方 ClawBot 插件（iLink），HTTP 长轮询 | 设置页齿轮里**扫码绑定**——凭证不是可粘贴的 Key，而是扫码确认后由服务端下发 | 回消息必须带上入站消息的 context_token，因此按用户持久化最近一次的票据；对方从没说过话时推不出去 |
| `feishu_bot` | 飞书（中国版），官方 SDK 长连接收事件，不需要公网地址 | App ID / App Secret | 需在开发者后台开通 `im:message.p2p_msg:readonly`（收单聊消息）、`im:message:send_as_bot`（以应用身份发消息）与 `im:message.reactions:write_only`（表情回应）权限、事件订阅选「长连接」并订阅收消息事件；仅单聊 |
| `lark_bot` | Lark（国际版），同上 | 同上，但**与飞书不通用** | 与飞书是同一套实现的两次实例化。分成两个插件是因为国际版应用不能用于中国版，凭证与 open_id 都是两套，一个插件只能存一份凭证就只能连一边 |
| `telegram_bot` | Bot API，HTTP 长轮询 | Bot Token | 大陆直连不通，配 `proxy`（http / socks5）；启动时若报 409 说明该 Bot 已设 webhook，需先自行 `deleteWebhook` |
| `discord_bot` | Discord Bot API，Gateway WebSocket 收私信，REST 发送 | Bot Token | 机器人需与用户在同一服务器；只处理私信，服务器频道消息忽略；不需要 Message Content privileged intent（私信正文是官方例外）；白名单填 DM channel ID；单条 2000 字，超长分段；支持「正在输入」；大陆直连不通时配 `proxy` |
| `slack_bot` | Slack Socket Mode，WebSocket 收私聊消息，`chat.postMessage` 发送 | App-Level Token / Bot Token | 应用开启 Socket Mode（app token 需 `connections:write`），Bot Token 需 `chat:write`、`im:history`、`files:read`（下载图片与文件）、`files:write`（发送图片与文件）与 `reactions:write`（表情回应）；权限变更后要重新安装应用才会生效；事件订阅 `message.im`；App Home 的 Messages 页必须打开；只处理私聊（`channel_type=im`），其他频道忽略；白名单填 DM channel ID；单条 3500 字，标准 markdown 会转成 Slack mrkdwn；需在 Slash Commands 里注册 `/wen`（子命令 new / status / compact / help / apply / deny，映射到骨架命令；也可选注册 `/wen-status` 等别名，避免占用 Slack 内置的 `/status`；Socket Mode 下由长连接接收） |
| `wecom_bot` | 企业微信智能机器人（长连接），WebSocket 收单聊消息、推主动消息 | BotID / Secret | 管理后台开启「API 模式」并选择「长连接」；只处理单聊，群聊 @ 消息忽略；白名单填 userid（创建者不是超级管理员时是加密 userid）；回调后 24 小时内可回复，主动推送前用户需先给机器人发过消息；单条消息内容 20480 字节，超长分段；同一机器人同时只能有一条长连接 |
| `dingtalk_bot` | 钉钉 Stream 模式，WebSocket 长连接收单聊消息，OpenAPI 发消息 | Client ID / Secret / RobotCode | 开发者后台创建企业内部应用并添加机器人，消息接收模式选 Stream；需开通机器人收发消息权限；只处理单聊，群聊 @ 消息忽略；白名单填 senderStaffId（机器人发布上线后才有）；回复与推送统一走 batchSend（不用约 30 秒过期的 sessionWebhook），主动推送要求用户先发过消息；单条按 3600 字节 / 1800 字分段 |

| 配置项 | 默认 | 说明 |
|---|---|---|
| `app_id` / `app_secret` | 空 | `qq_bot` 与飞书 / Lark。密钥存在插件状态文件里（0600），不入库 |
| `bot_token` | 空 | `telegram_bot` / `discord_bot` |
| `bot_id` / `secret` | 空 | `wecom_bot`：长连接专用凭证，与回调模式的 Token / EncodingAESKey 不是一回事 |
| `app_key` / `app_secret` / `robot_code` | 空 | `dingtalk_bot`：应用的 Client ID / Client Secret，以及机器人与消息推送页的 RobotCode |
| `app_token` / `bot_token` | 空 | `slack_bot`：Socket Mode 的 App-Level Token（xapp-，`connections:write`）与 Bot Token（xoxb-，`chat:write` / `im:history` / `files:read`） |
| `proxy` | 空 | `telegram_bot` / `discord_bot` / `slack_bot`，形如 `http://…` 或 `socks5://…`，留空直连 |
| `whitelist` | 空 | 允许的用户 id，一行一个（QQ 用 openid，微信形如 `xxx@im.wechat`，飞书 / Lark 用 open_id，Telegram 用 chat_id，Discord 用 DM channel ID，企业微信用 userid，钉钉用 senderStaffId，Slack 用 DM channel ID） |
| `api_base` | 官方地址 | 一般不需要改 |
| `gateway_url` | 官方地址 | `discord_bot` 与 `wecom_bot`：事件网关 / 长连接地址，一般不需要改 |
| `confirm_timeout_sec` | 300 | 等待 `/apply` / `/deny` 的上限，超时按拒绝 |
| `format` | 见右 | QQ / 微信 / Telegram 是 `markdown`（平台拒绝时自动退回纯文本）与 `纯文本`；Discord、企业微信与钉钉是 `markdown`（原生渲染）与 `纯文本`；Slack 是 `markdown`（转成 Slack mrkdwn）与 `纯文本`；飞书 / Lark 是 `卡片`（卡片 JSON 2.0 的 markdown 组件，标题、列表、引用、代码块都能渲染）与 `纯文本` |
| `stream_preview` | 关 | 仅 Telegram：回复还在生成时显示正在写的内容（草稿预览，写完换成正式消息）。开着就不像真人打字了 |
| `show_thinking` / `show_tools` | 关 / 关 | 是否把思考过程与工具名转发到远端 |
| `push_notices` | 关 | 是否把后台工作的说明（如记忆提炼的记录）推送到远端 |
| `merge_window_sec` | 3 | 合并连发消息的窗口（秒），0 关闭 |
| `human_pace` | 关 | 像人一样发消息：回复分条、带打字间隔，并提示模型用聊天口吻 |
| `busy_hold` | 关 | 忙时晚点回：角色按日程正忙或睡着时，消息过一阵再回 |
| `wake_after_minutes` | 15 | 开着忙时晚点回时，角色睡着后攒多久消息算被吵醒；0 = 一来消息就醒 |

