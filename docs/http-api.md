# HTTP API

[← 返回 README](../README.md)　·　中文　·　[English](en/http-api.md)


| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/sessions` | 会话列表 |
| POST | `/api/sessions` | 新建会话 |
| GET | `/api/sessions/{id}` | 会话历史消息（图片只给 `name` / `media_type` / `size`，文件与语音只给 `name` / `stored` / `media_type` / `size`，不含字节；助手发出去的语音在 `audio` 字段） |
| PUT | `/api/sessions/{id}` | 修改会话的界面整理信息：`{"title","pinned","archived"}` 均可选，只改提供的项。`title` 去掉首尾空白后不能为空且不超过 80 字；返回更新后的会话 meta |
| GET | `/api/sessions/{id}/images/{name}` | 返回会话里一张聊天图片的原始字节 |
| GET | `/api/sessions/{id}/files/{name}` | 默认以附件下载方式返回会话里一份普通文件的原始字节。`?inline=1` 内联播放严格只白名单放行 `.mp3`（`Content-Type: audio/mpeg`、不设 `Content-Disposition: attachment`，经 `http.ServeContent` 支持 HTTP Range 返回 206）；其它扩展名（含 `.html`、`.svg`、`.htm`）即使带 `inline=1` 也一律回落原 attachment 分支，防止同源脚本执行。路径名校验与默认下载一致，拒绝目录穿越 |
| DELETE | `/api/sessions/{id}` | 删除会话 |
| POST | `/api/sessions/cleanup-background` | 清理后台会话：请求 `{"ids":[id...]}` 为确认框列出的候选会话，服务端在会话轮次锁内重新核对「由插件创建、从未有真人交互、未归档」且会话里没有普通用户消息后才删除会话及附件，条件不满足或会话正在跑轮次的跳过；返回 `{"deleted":[id...],"failed":n}`，跳过的既不计入 `deleted` 也不计入 `failed` |
| POST | `/api/chat` | `{"session_id","message","images","files","retry_of"}` → SSE 流（`delta` / `thinking` / `tool_start` / `tool_result` / `confirm_request` / `confirm_done` / `compact_*` / `done` / `error`）。`images` 可省略，每项是 `{"media_type","data"}`，`data` 为 base64；`files` 可省略，每项是 `{"name","media_type","data"}`，`data` 为 base64；`retry_of` 可省略，取自 `error` 帧给出的那条用户消息时间戳：服务端在轮次锁内确认它仍是会话末尾的普通用户消息后，复用原消息与原附件重跑，不删除历史也不重新落盘附件，此时请求里的消息、图片与文件被忽略。`error` 帧在失败前尚未执行工具且可安全重试时带 `retryable: true`，需要按原消息重试时同时给出 `retry_of`；原消息的附件已从磁盘丢失时返回不可重试的错误并提示重新发送，不会按缺少附件的请求重跑。附件保存或用户消息落盘失败时，本次新建的附件一并删除 |
| POST | `/api/sessions/{id}/compact` | 手动压缩该会话的历史（SSE 流，帧同 `/api/chat` 的 `compact_*`） |
| POST | `/api/confirmations/{id}` | `{"approved": bool}` 回答一次操作确认（id 取自 `confirm_request` 帧）。已超时或已回答过时返回 409 |
| GET | `/api/plugins` | 插件列表与状态（含来源 `source`、可配置项声明 `config_fields` 与当前生效值 `config`） |
| PUT | `/api/plugins/{name}` | `{"enabled": bool}` 运行时开关插件 |
| PUT | `/api/plugins/{name}/config` | `{"config": {...}}` 保存插件配置，校验通过后立即生效并持久化 |
| POST | `/api/plugins/{name}/actions/{key}` | 触发插件声明的操作（如微信扫码绑定），立即返回，流程在后台跑。请求体可选：`{"config": {...}, "token": "..."}`，`config` 是配置弹窗里尚未保存的值，`token` 原样带回列表里该操作的 `token`（按钮指的是哪一个，如批准的是哪一条提议） |
| POST | `/api/plugins/{name}/actions/{key}/file` | 触发带 `accept` 提示的文件上传操作：请求体为 `multipart/form-data`，文件字段名 `file`，可选文本字段 `token`。插件实现了 `FileActionable` 且已启用时返回 `{"status":"started"}`，否则或请求超体量上限（70 MiB）时返回 400。操作列表里 `action.accept` 非空表示用此端点，`action.confirm` 非空表示界面会先弹确认框 |
| GET | `/api/plugins/{name}/actions/{key}` | 轮询该操作的进展：状态、说明文字与一张可选 PNG（只经内存下发，不落盘） |
| POST | `/api/plugins/{name}/state/edit` | 状态页上的一次修正：`{"domain","section","row","op","values","originals"}`。`originals` 是表单打开时各字段的值，服务端据此只写用户真正改过的字段（旧客户端不带时按全部提交处理，个别插件在无法判断意图时会要求刷新页面）。各字段都是客户端提交的，插件只认磁盘上真有的可见域、只按自己的数据核对行，并经自己的存储接口落盘；错误按请求语言原样返回。请求体上限 64KB |
| GET | `/api/status` | 模型配置与插件状态行；带 `session_id` 查询参数时附上该会话的用量 |
| GET | `/api/state` | 启用插件的状态快照（记忆索引、日记、今日安排、现场等），按功能分组；带 `lang` 查询参数；`pinned=1` 只返回置顶块。带 `plugin` / `domain` / `section` / `row` 时按这些维度定向收窄（`domain` 出现即限定，空串表示共享域），在核心上限之前过滤，用于快照被截断时仍能定位一条记录；与 `pinned` 同时出现时仍按置顶规则过滤并裁掉 `edits` 与 `id`。行与块可带 `edits`（可修改项）与 `id`（行身份），`pinned` 响应里会裁掉。内容含记忆、日程、关系、心情、健康、现场与心里话这类私人文本，响应带 `Cache-Control: no-store`，不进入模型上下文 |
| GET | `/api/day` | 某一天的记录（已收束日记、生活事件、日程、心情与病程等），由启用插件经 `DayTimelineReporter` 贡献；`date=YYYY-MM-DD`（缺省为服务器本地今天，格式非法返回 400），带 `lang` 查询参数。响应 `{date, today, events[], truncated}`（`today` 是服务端本地自然日，界面据此限制日期上限与判断「今天」，不按浏览器时区推算），无时刻条目（日记）排在最前，其余按时间升序；`source` 是来源插件名，`ref` 指回角色状态页可修改的那一行（没有可修改入口时省略）。内容含记忆、生活事件、日程与身心状况这类私人文本，响应带 `Cache-Control: no-store`，不进入模型上下文 |
| GET | `/api/events` | 常驻 SSE 流，推送两类事件：`notice`（后台任务在会话里留下的、模型看不到的一行说明）与 `turn`（一轮结束，只带会话 id、时间与一小段预览，界面据此标未读、在页面不可见时弹桌面通知） |
| GET | `/api/models` | 提供商与模型配置（`api_key` 只返回掩码） |
| PUT | `/api/models` | 整档保存；请求里 `api_key` 留空表示不修改 |
| PUT | `/api/models/current` | `{"provider","model"}` 切换当前模型，立即热生效 |
| POST | `/api/models/test` | 用一次极小的真实请求测试连接 |
| GET | `/api/embedding` | 嵌入服务配置（`api_key` 只返回掩码），并带上接口类型与预置 |
| PUT | `/api/embedding` | 保存嵌入服务配置，立即生效；`api_key` 留空且地址没变时表示不修改 |
| POST | `/api/embedding/test` | 用一次真实的嵌入请求测试表单里的配置，返回 `{"ok":true,"dimensions":N}` |
| GET | `/api/speech` | 语音服务配置，返回 `{tts:{enabled,type,base_url,api_key_masked,has_api_key,model,voice},asr:{enabled,type,base_url,api_key_masked,has_api_key,model},types:[...],tts_types:[...],asr_types:[...]}`（`tts_types` 含 `openai_compat` 与 `openai_chat_audio`，`asr_types` 只有 `openai_compat`；`types` 为兼容保留，同 `tts_types`）；绝不包含明文 `api_key` |
| PUT | `/api/speech` | 保存语音配置 `{"tts":{enabled,type,base_url,api_key,model,voice},"asr":{enabled,type,base_url,api_key,model}}`，立即生效。`api_key` 留空且对应 `base_url` 没变时沿用已存密钥；`tts.type` 取 `openai_compat` 或 `openai_chat_audio`，`asr.type` 只取 `openai_compat`；开启项必填缺失或类型不属于对应候选返回 400。响应同 GET（只含掩码） |
| POST | `/api/speech/tts/test` | 用请求体里未保存的 `tts` 表单参数合成一句示例（可选 `text` 字段指定试听句，留空用本地化示例），不看 `enabled` 开关；成功返回 `200 audio/mpeg` 原始音频字节，失败返回 400 `{"error":"…"}`（错误已脱敏） |
| POST | `/api/speech/asr/test` | `multipart/form-data` 上传 `file` 音频字段（上限 25 MB）+ 表单字段 `type` / `base_url` / `model` / `api_key`（不看 `enabled`）。候选配置只从表单构造：非密钥字段一律以表单当前值为准（`type` 空串默认 `openai_compat`；显式清空或省略 `base_url` 即视为空地址，返回 400 且不发任何转写请求），绝不从已存配置回填非密钥字段；`api_key` 省略或留空时**只有 `base_url` 与已存配置相同才继承已存密钥**，换了 `base_url` 绝不带旧密钥（远程强制密钥地址因此返回 400 且不发请求，本机无密钥服务则不带 `Authorization` 发出请求）。成功返回 `{"text":"…"}`，失败返回 400 `{"error":"…"}` |
| GET | `/api/usage` | 某个自然月的用量报告，`month=YYYY-MM`（默认本月）：合计、按日、按来源与按模型（模型键是「提供商 / 模型」，与价格表逐行对得上），附当前预算状态与 `usage.json` 里的设置。`degraded`、`settings_error` 与 `settings_stale` 分别说明报告不完整、设置读不出来、磁盘上的设置与运行中的预算不一致；`degraded` 只表示这次运行没有接上账本或设置读不出来，某个分片读不完整不会置它——那种情况看合计行上的 `totals.skipped_files`，大于 0 时合计可能偏少 |
| PUT | `/api/usage/settings` | 保存预算设置并立即生效；只提交改过的字段（缺省保持原值），未知键与 `null` 一律拒绝，未超过 64 KB。返回 `{"settings","budget"}`；`usage.json` 由更新的版本写过时返回 409 |
| GET | `/api/auth/status` | 访问控制状态（是否已设口令、当前请求是否已认证、是否对外监听），登录前即可访问 |
| POST | `/api/auth/login` | `{"password"}` 登录，成功后下发会话 Cookie |
| POST | `/api/auth/logout` | 退出登录 |
| PUT | `/api/auth/password` | `{"current","new"}` 设置或清除访问口令；`new` 留空表示清除（仅在只监听本机时允许） |

## 模型路由

`GET /api/models` 在配置后返回顶层 `helper`（辅助调用与摘要）和 `background`（非交互工具轮次）。两项均使用与 `current` 相同的对象格式，例如 `{"provider":"local","model":"small"}`。两者可独立设置，前台对话和交互时的失败转译始终使用主链。

`GET /api/models`、`PUT /api/models` 和 `PUT /api/models/current` 成功时都返回字符串 `revision`。整档保存时，请把编辑所依据的版本作为顶层 `base_revision` 传给 `PUT /api/models`。非空版本不匹配时，服务端返回 409，保留已保存的配置。Web 界面会重新读取最新配置并提示冲突。其他客户端应重新获取配置、核对改动后再提交。省略 `base_revision` 或传空串会跳过版本检查。版本仅在内存中维护，服务重启后请重新读取。

`PUT /api/models` 是整档替换。要保留已有路由，请原样带回这两项。省略、传 `null` 或两个值都留空会清除对应选择。只填一项、引用不存在的提供商或模型、缺少必需密钥都返回 400。删除或改名时请在同一次请求中一并清除或修改相关引用。`PUT /api/models/current` 保留显式路由。

`GET /api/status` 仅在对应项已配置时返回 `helper_model` 和 `background_model`，值为 `提供商 / 模型 ID`。`context_length` 始终是主模型的窗口。

## 聊天附件

聊天图片一次最多 4 张、单张不超过 5 MB、总计不超过 10 MB；只接受 PNG、JPEG 与 GIF；类型与可解码性按文件字节判断，不信任请求里声明的 MIME。图片写入 `<会话目录>/<会话 id>/images/`，JSONL 里只保存文件名引用，删除会话时一并删除。

普通文件一次最多 4 个、单个不超过 20 MB、总计不超过 40 MB（与 IM 通道上限一致）；文件名去掉路径与危险字符，MIME 优先用请求声明的，其次按扩展名推断，最后嗅探内容。文件写入 `<会话目录>/<会话 id>/files/`，JSONL 里只保存落盘名引用，删除会话时一并删除。流式过程中工具发出的图片与语音经 `media` 事件即时推送（图片引用在 `media` 字段，语音引用在 `audio` 字段，均不含字节），助手最终回复落盘后引用也在该条 assistant 的 `audio` 字段返回；语音引用绝不进入模型上下文。

