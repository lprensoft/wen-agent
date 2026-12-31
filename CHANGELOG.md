# 更新日志 / Changelog

记录每个版本对使用者可见的变化，最新的排在最前面。
内部重构、测试与依赖调整不记在这里，它们在提交历史中。
每个版本先写完整的中文区块（新增/变更/修复），再写完整的英文区块；早期的版本只有中文，不再回头补。

Changes visible to users, newest first. Internal refactoring, tests and dependency
updates are not recorded here; they live in the commit history. Each release writes
all Chinese sections first, then all English sections; earlier releases are Chinese
only and are not being backfilled.

## [v1.11.0] - 2027-01-01

### 新增

- 新增默认关闭的 `voice` 插件，支持用 `send_voice` 合成 MP3 语音
- 网页对话新增可播放的语音回复气泡
- 发送过的语音保存在会话里，刷新页面后仍可播放
- Telegram 支持发送原生语音气泡回复
- 不支持的通道会提示模型改用文字回复，不静默改发普通文件
- 开启语音识别后支持转写 Telegram、Discord 与 Slack 的语音消息
- 普通音频文件仍按会话附件处理，不进入语音消息转写
- 设置页新增独立的语音合成与语音识别配置区，默认关闭且保存后立即生效
- 语音设置支持页面内试听合成效果与上传音频测试转写
- 语音合成接口可选 `openai_compat` 或 `openai_chat_audio`
- `openai_chat_audio` 类型走 Chat Completions 模型直出 MP3
- 语音识别与 `openai_chat_audio` 合成的实测用量计入用量账本
- 语音合成与语音识别在调用前统一检查月度用量预算

---

### Added

- New `voice` plugin, off by default, with `send_voice` to synthesize MP3 voice replies
- Web conversations show spoken replies as playable audio bubbles
- Sent voice clips stay stored with the session and remain playable after a reload
- Telegram delivers replies as native voice messages
- Channels without native voice support ask the model to reply in text instead of silently sending files
- With speech recognition enabled, voice notes on Telegram, Discord and Slack are transcribed into text
- Regular audio files still arrive as session attachments rather than going through voice transcription
- Model settings include separate speech synthesis and speech recognition panels, off by default and applied on save
- Speech settings let you preview synthesized voice and test transcription by uploading an audio file
- Speech synthesis offers `openai_compat` or `openai_chat_audio` as its API type
- The `openai_chat_audio` type produces MP3 through Chat Completions models
- Reported token usage from speech recognition and `openai_chat_audio` synthesis is recorded in the usage ledger
- Speech synthesis and speech recognition both check the monthly usage budget before calling out

## [v1.10.0] - 2026-12-26

### 新增

- 设置页新增可选的「模型路由」，可为辅助与摘要、后台轮次指定模型
- 模型路由槽位默认跟随主模型，切换主模型不改变已指定的槽位
- 新增默认关闭的相册插件 `album`，支持分享照片与收藏对方发来的图片
- 相册收藏按人格可见域隔离，照片说明可在角色状态页修改
- 相册自动生成画面说明默认关闭，开启后照片会发给模型服务
- 外源插件支持在设置页上传 `.zip` 安装
- 外源插件支持在设置页卸载，并保留数据目录与开关配置

### 变更

- 删除正在使用中的模型提供商会提示先切换，不能直接删除
- 模型设置在别处被修改后保存会提示冲突，并重新读取最新配置

---

### Added

- Optional Model routing in Settings lets you pick models for helper and summary calls and for background turns
- Routing slots follow the primary model by default and keep explicit picks when the primary model changes
- New `album` plugin, off by default, lets the character share photos and collect pictures you send
- Collected photos stay isolated by persona scope, and captions can be edited on the Character state page
- Automatic photo captions are off by default, and enabling them sends photos to the model service
- External plugin bundles can be installed by uploading a `.zip` in Settings
- External plugin bundles can be uninstalled in Settings while keeping their data folder and toggle settings

### Changed

- Deleting a provider that is currently in use asks you to switch away from it first
- Saving model settings that changed elsewhere reports a conflict and reloads the latest configuration

## [v1.9.0] - 2026-12-21

### 新增

- 设置页的插件列表支持按名称搜索
- 插件列表可按已启用、已停用与有问题筛选
- 插件初始化失败时，插件栏目会显示失败数量
- 关闭有未保存改动的插件配置前会先确认
- 聊天页顶部新增「她的一天」入口
- 「她的一天」显示以选中日期为中心的七天，并标出有记录的日子
- 「她的一天」可按来源筛选当天记录，并显示当天总条数与当前条数
- 连接断开时，页面会提示正在重连
- 无法连接服务时会提示检查服务是否仍在运行
- 会话列表或会话内容加载失败时会显示原因
- 删除会话、修改插件或插件操作失败时会以轻提示说明原因
- 弹窗打开后焦点留在弹窗内，Tab 键只在弹窗内循环
- 关闭弹窗或图片查看器后，焦点回到打开它的控件
- 图标按钮带有屏幕阅读器可读的名称
- 开启系统的「减少动态效果」后，页面定位直接跳到目标位置
- 空会话引导提供三个建议开场白与调整角色设定的入口
- 点击建议开场白会填入输入框并直接发送
- 浏览器标签页标题会显示未读会话数
- 当前正在查看与已归档的会话不计入标签页未读数

### 修复

- 发送或压缩期间到达的后台消息会在结束后补显示出来
- 补同步重绘后会保留重试入口与调试提示词块
- 会话错误提示与压缩失败提示在切换会话或历史重绘后仍会保留
- 同时出现的多条会话提示会全部显示，不会互相覆盖
- 手动压缩失败的提示会与其他会话提示保持正确顺序
- 未落盘就失败的重试会重新显示原消息气泡
- 清空草稿后，空会话会重新显示空态提示
- 流式回复中的图片在后续内容到达时保持显示，不会重复或丢失
- 流式回复中的图片与思考块、工具块按正确顺序排列
- 同一条会话提示重复到达时只显示一次
- 调试提示词块在重复文本的消息间仍对应正确的用户消息
- 插件配置正在保存时不能再次打开同一插件配置
- 上翻查看历史时，新到的确认请求不会抢占当前滚动位置
- 等待确认时小幅上翻会停止跟随到底部
- 点击「回到最新」会重新显示等待确认的卡片并恢复跟随底部
- 确认卡片会避开悬浮输入框，内容很高时操作按钮仍完整可见

---

### Added

- Plugin list in Settings can be searched by name
- Plugins can be filtered as all, enabled, disabled or with problems
- The Plugins tab shows how many plugins failed to start
- Closing a plugin configuration with unsaved changes asks first
- A "Her day" button sits at the top of the chat
- "Her day" shows seven days around the selected date and marks days with records
- "Her day" filters the day's entries by source and shows the total and shown counts
- The page says it is reconnecting when the connection drops
- An unreachable service asks you to check that it is still running
- Loading the chat list or a chat shows the reason on failure
- Deleting a chat or changing a plugin reports failures in a toast
- Focus stays inside an open dialog and Tab cycles within it
- Closing a dialog or the image viewer returns focus to the control that opened it
- Icon buttons carry names readable by screen readers
- With reduced motion enabled, page scrolling jumps directly to the target
- The empty chat offers three suggested openers and a shortcut to character settings
- Clicking a suggested opener fills the input and sends it right away
- The browser tab title shows the number of unread chats
- The chat you are viewing and archived chats are not counted in the tab title

### Fixed

- Background messages that arrive during sending or compaction appear once the turn ends
- The resync redraw keeps the retry entry and debug prompt blocks
- Chat notices and compaction failure notices survive chat switches and history redraws
- Multiple chat notices all show instead of replacing one another
- A manual compaction failure appears in the right order among other chat notices
- A retry that failed before the message was stored shows the original message bubble again
- The empty chat hint comes back after the draft is cleared
- Images in a streaming reply stay visible as later content arrives, without duplicates or gaps
- Images in a streaming reply keep their correct order with thinking and tool blocks
- A repeated chat notice is shown only once
- Debug prompt blocks stay attached to the right user message across messages with identical text
- A plugin configuration cannot be reopened while it is still saving
- A new confirmation request keeps the current scroll position while you are reading older messages
- A small scroll up while waiting for confirmation stops following the bottom
- Going back to the latest message shows the pending confirmation card and resumes following
- The confirmation card stays clear of the floating input box and keeps its action buttons visible even when very tall

## [v1.8.0] - 2026-12-19

### 新增

- 设置页新增「她的一天」，可按日期回看角色这一天的记录
- 「她的一天」汇总已收束的日记、日程归档、生活事件、心情变化与身体状况
- 「她的一天」默认展开当前人格的记录，其他故事线折叠显示
- 「她的一天」只读，带修改入口的条目可跳回角色状态页修改
- 查看「她的一天」不会调用模型
- 日程每天保存时自动归档，保留最近 90 天
- 心情只在分档变化时记入历史，保留最近 90 天
- 健康记录发作与痊愈病程，保留最近 90 天
- 聊天支持发送普通文件，也可拖拽或粘贴添加
- 每次最多发送 4 个文件，单个不超过 20 MB、总计不超过 40 MB
- 聊天里的文件可以下载
- 会话支持重命名、置顶与归档
- 会话列表支持按标题搜索
- 可清理后台创建且从未对话过的会话，确认后连同附件一并删除
- 消息支持复制，代码块也能单独复制
- 失败的回复在未执行工具前可按原消息重试
- 重试会复用原消息与原附件，不重复写入历史
- 回复失败后草稿按会话保留，可恢复到输入框或放弃

### 变更

- `life_event` 插件改为默认启用，并随心跳轮次发生
- `life_event` 不再单独调用模型，整件事只占一次心跳轮次
- 生活事件在夜里 23 点到次日 8 点、最近有对话或日程忙碌时不发生
- 生活事件当天名额用完时等到次日 8 点
- 心跳关闭、暂停或睡着时不会发生生活事件
- 生活事件未成功收尾且未执行工具时不算发生，下一拍重新判断
- 已执行过工具的失败仍计入当天并推进下一次排期
- 「清除全部身体状况」会同时清空健康病程历史
- 聊天向上翻看历史时不会被新内容拉回底部，底部会提示有新内容

### 修复

- 回复过程中连接意外中断时会提示回复可能不完整
- 切换会话后未读标记保持准确
- 服务端返回错误状态时不再提供重试
- 重试时若原消息的附件缺失或损坏会提示重新发送
- 删除会话时一并删除其中的图片与文件
- 附件或消息保存失败时会清理本次新建的附件
- 角色状态条目较多时仍能定位并打开要修改的那一条
- 关闭设置页或连续翻页后不再弹出过期的编辑表单
- 调整插件配置或关闭插件时，相关插件按依赖顺序安全停止
- 「她的一天」按服务器当前日期判断今天与可选范围
- 已删除会话的迟到草稿不会再出现
- 心情或健康的历史文件损坏时仍保留当前状态
- 单份日程归档读坏只跳过那一天，不影响其他日子

### 安全

- 生活事件正文在工具历史里以占位形式保存，较窄可见域无法读到全文

---

### Added

- New "Her day" section in Settings to look back at one day of the character's records
- "Her day" gathers settled diary entries, archived schedules, life events, mood changes and health
- "Her day" opens the current persona's records and folds the other storylines
- "Her day" is read-only, and entries with an edit link jump back to Character state
- Viewing "Her day" makes no model calls
- The day's schedule is archived when saved, keeping the last 90 days
- Mood history records an entry only when the band changes, keeping the last 90 days
- Health history records onset and recovery, keeping the last 90 days
- Chats accept regular files, added by picker, drag and drop or paste
- A message can carry up to 4 files, each up to 20 MB and 40 MB in total
- Files in a chat can be downloaded
- Chats can be renamed, pinned and archived
- The chat list can be searched by title
- Background-created chats that were never used can be cleaned up along with their attachments
- Messages and code blocks can be copied
- A failed reply can be retried with the original message when no tool ran
- Retrying reuses the original message and attachments without duplicating history
- Failed drafts are kept per chat and can be restored to the input or discarded

### Changed

- The `life_event` plugin is now on by default and runs on heartbeat turns
- `life_event` no longer makes a separate model call, taking only one heartbeat turn
- Life events do not happen between 23:00 and 08:00, during recent conversation or while busy
- When the daily cap is reached, life events wait until 08:00 the next day
- No life events happen while the heartbeat is off, paused or asleep
- A life event whose turn did not finish and ran no tool does not count and is reconsidered on the next beat
- A failure after tools ran still counts for the day and advances the next schedule
- "Clear all conditions" also clears the health course history
- Scrolling up through a chat is no longer pulled down by new content, and the bottom hints at new content

### Fixed

- An interrupted connection during a reply now says the reply may be incomplete
- Unread markers stay accurate after switching chats
- An error status from the server no longer offers a retry
- A retry whose original attachments are missing or damaged asks you to send again
- Deleting a chat now removes its images and files too
- Attachments created by a failed save are cleaned up when the attachment or message cannot be saved
- When Character state has many entries, the one being edited can still be located and opened
- Closing Settings or paging quickly no longer pops up a stale edit form
- Changing plugin settings or turning a plugin off stops dependent plugins safely in dependency order
- "Her day" uses the server date for today and the selectable range
- Late drafts no longer show up for a deleted chat
- A corrupt mood or health history file still keeps the current state
- A single corrupt schedule archive skips only that day without affecting the rest

### Security

- Life event text is stored as a placeholder in tool history, so a narrower visibility scope cannot read it

## [v1.7.0] - 2026-12-13

### 新增

- 新增 `life_event` 插件（默认关闭）：按间隔与概率给角色的一天加入外部事件，间隔、概率与每日上限可配
- 生活事件会避开夜里、忙碌与正在对话的时段，错过的顺延到下一个空档
- 角色可以当场回应事件，也可以把它留作下一次主动开口的理由
- 新增 `wen doctor`：检查配置、模型、目录、日志、端口、访问控制与插件
- 服务日志按天写入 `<配置目录>/logs/`，保留 14 天，终端仍输出同一份
- 心跳首次启用后约 5 分钟先醒一次，不再等满一个完整间隔
- 插件新建的会话在侧栏标为「后台」
- 插件初始化失败的原因会显示在设置页与 `wen doctor`，重启后仍保留
- 关掉插件开关即可取消下次启动的自动重试
- `wen status` 增加日志目录一行

### 变更

- 心跳提示词在必要时补充「距上次心跳」
- 记忆提炼与按日时间线把后台轮次按角色独白计入
- 成长注入的变化会带上依据与「为什么还是我」
- 工具失败后可按回执提示用原参数重试
- `exec_command` 的非零退出与超时明确报告为失败
- 插件初始化失败不再等同于「用户关闭」

### 修复

- 重启时扣留的 IM 消息不再提前放行或丢失
- 重启时到期的心跳与定时任务等到运行时就绪再执行
- 定时任务在停止、取消或查询超时时回滚为待处理，不再误标完成
- 插件依赖未满足时不再先初始化再强制关闭
- 被依赖强制关闭的插件会真正停止后台活动
- 生活事件不会越过人格可见域，跨日计数与重启投递不再丢失待办
- 远程 IM 对话结束后心跳不再提前触发，首拍与倒计时状态在重启后保持
- `wen doctor` 正确区分 IPv4/IPv6 回环与旧版运行登记
- 日志保留按日期判断，边界日不再被误删
- 插件诊断不会被一次初始化失败改写成「用户关闭」
- 工具护栏只在执行成功后记「已经做过」，失败后不再误拦同参重试
- 成长反思的到期时间不再被推迟一天

### 安全

- 会话、记忆、附件与归档的权限收紧为 0700/0600，并迁移已有文件

---

### Added

- New `life_event` plugin (off by default): adds outside events to the character's day at a configurable interval, chance and daily cap
- Life events skip nighttime, busy periods and active conversations; missed ones wait for the next opening
- The character can respond to an event in the moment or keep it as a reason to speak up later
- New `wen doctor`: checks configuration, models, directories, logs, port, access control and plugins
- Service logs are written daily under `<config dir>/logs/` and kept for 14 days; the terminal shows the same output
- A newly enabled heartbeat wakes once after about five minutes instead of waiting a full interval
- Sessions created by plugins are marked "background" in the sidebar
- Plugin initialisation failures are shown in Settings and `wen doctor` and survive restarts
- Turning a plugin switch off cancels the automatic retry on the next start
- `wen status` adds a line for the log directory

### Changed

- The heartbeat prompt adds time since the last heartbeat when relevant
- Memory extraction and the daily timeline count background turns as the character's own monologue
- Growth entries in the prompt carry their basis and why the character is still the same person
- A failed tool call can be retried with the same arguments when its receipt says so
- `exec_command` reports non-zero exits and timeouts as failures
- A plugin that failed to initialise is no longer treated as switched off by the user

### Fixed

- Held IM messages are no longer released early or lost on restart
- Heartbeats and scheduled tasks due at startup wait for the runtime to be ready
- Scheduled tasks roll back to pending on stop, cancellation or a query timeout instead of being marked done
- Plugins with unmet dependencies are no longer initialised before being forced off
- Plugins forced off by dependencies now stop their background activity
- Life events stay within persona visibility; day rollover and restart delivery no longer lose pending events
- Heartbeat no longer fires early after a remote IM conversation, and first-beat and countdown state survive restarts
- `wen doctor` distinguishes IPv4/IPv6 loopback and old runtime registrations correctly
- Log retention compares dates, so the boundary day is no longer removed by mistake
- A single initialisation failure no longer rewrites the plugin diagnostic as "switched off by the user"
- The tool guard records "already done" only after success, so failed calls can retry with the same arguments
- Growth reflection is no longer delayed by a day

### Security

- Sessions, memory, attachments and archives are tightened to 0700/0600, with existing files migrated

## [v1.6.0] - 2026-12-04

### 新增

- 新增用量账本：每次模型调用的 token 按日落账
- 心跳与定时任务的后台调用同样入账
- 新增月度预算：可设每月的 token 与金额上限
- 到限后默认只暂停后台任务，前台对话照常
- 设置页新增「用量」栏：按月报表与预算设置在同一页
- 新增 `wen usage` 命令：汇总本月或最近 N 天的用量
- 模型可填单价：按每百万 token 折算金额
- 未定价的用量单独统计，不按 0 元计入金额
- `wen status`、网页状态与 IM 的 `/status` 新增本月用量与预算一行
- 新增 `festival` 插件（默认启用）：每轮注入今天的农历、节气与公共节日
- 节日或节气当天会多一条主动开口的理由
- 按日收束的日记会补一句当天的节日或节气

### 变更

- 备份包含用量账本与预算设置

### 修复

- 名称只差大小写的两家提供商不再互串密钥
- 命令行改名提供商时同步更新当前选择与备用项
- 定时任务的执行备注不再被更早一轮的结果覆盖
- 已取消或已过期的定时任务不再被晚到的执行结果改写

---

### Added

- Usage ledger: every model call's tokens are recorded per day
- Background calls from heartbeat and scheduled tasks are recorded too
- Monthly budget: set a monthly token limit and a monthly cost limit
- When the limit is reached only background tasks pause by default; foreground chat continues
- Settings page adds a Usage section with the monthly report and the budget form on one page
- New `wen usage` command summarises the current month or the last N days
- Models can carry unit prices per million tokens
- Unpriced usage is counted separately and never treated as zero cost
- `wen status`, the web status view and IM `/status` add a line for this month's usage and budget
- New `festival` plugin (enabled by default) injects today's lunar date, solar term and public holidays each turn
- A festival or solar term day adds a reason for the character to speak up
- Day-end diary entries gain a line about that day's festival or solar term

### Changed

- Backups include the usage ledger and budget settings

### Fixed

- Two providers whose names differ only by case no longer swap keys
- Renaming a provider from the command line updates the current selection and fallbacks
- A scheduled task's result note is no longer overwritten by an earlier round
- Cancelled or expired scheduled tasks are no longer rewritten by a late result

## [v1.5.0] - 2026-11-22

### 新增

- 角色状态页新增天气、手机与文风三块状态
- 联网搜索新增 Brave 与 SearXNG，Tavily 仍为默认
- 外源插件包可绑定签名更新来源，自动验签并在重启时应用

### 修复

- 天气状态页、对话与降雨提醒都按观测城市的当地日期和钟点判断
- 手机状态页按刷到时间展示消息
- 清空订阅源后仍保留已刷到的消息
- 重复的订阅地址只抓取一次
- 失败的订阅源按配置里的原始序号标出
- 外源插件包的更新在并发、中断和重启时不会破坏安装目录
- 备份不会导出只复制了一半的插件目录
- 同一配置目录只允许一个实例运行，换端口启动的第二个实例不再改动同一份状态
- 配置向导与 `wen config` 在无法确认服务身份时拒绝写入
- `wen status` 把运行状态与数据来源分开显示
- 英文状态输出不再把两行粘在一起
- 切换联网搜索服务商后不再复用上一家的缓存
- SearXNG 上游搜索引擎全挂时按搜索失败处理
- Brave 的发布日期按原始字段解析，不再把时间串挂进标题
- SearXNG 的反向代理密码错误会明确提示 401

---

### Added

- The Character state page adds weather, phone and writing-style blocks
- Web search adds Brave and SearXNG; Tavily remains the default
- External plugin packages can bind a signed update source, verify it automatically and apply updates on restart

### Fixed

- Weather in the state page, conversations and rain reminders follows the observed city's local date and hour
- The phone block orders messages by when they were seen
- Already-seen messages stay available after all feeds are removed
- Duplicate feed addresses are requested only once
- A failing feed is labelled with its original position in the configuration
- External plugin updates no longer damage the install directory when runs overlap, are interrupted or restart
- Backups no longer capture a half-copied plugin directory while an update is in progress
- Only one instance can run against a configuration directory; a second one on another port cannot change the same state
- The setup wizard and `wen config` refuse to write when the service identity cannot be confirmed
- `wen status` shows the running state and the data source separately
- English status output no longer joins two lines together
- Switching search providers no longer reuses the previous provider's cache
- An all-engines-down reply from SearXNG is treated as a search failure
- Brave publish dates are parsed from the raw field instead of pasting the timestamp into the headline
- SearXNG reports a proxy password error as 401

## [v1.4.0] - 2026-11-18

### 新增

- 角色状态页从只读变为可修正：补齐人物、持有物、场景、身体状态、书架、成长与每日日记；记忆、日记、今日安排、健康、心情、现场与关系等行可直接修改、删除、添加或重置。修正会核对行身份与真正改动的字段，多个窗口同时改同一项不会互相覆盖；各人格的状态仍按可见域隔离
- 设置页新增嵌入服务：可为记忆开启语义召回（默认关闭），词面匹配与语义相似度互补，同义说法也能被想起来；支持 OpenAI 兼容服务与本机 Ollama，服务不可用时自动退回纯词面匹配
- 新增 `web_search` 插件（默认关闭）：填入 Tavily API Key 后，角色可以主动上网搜索；结果条数、每小时调用上限与超时可配
- 新增 `reaction` 插件：模型可以在对方的消息上加赞、笑、惊讶等表情，与文字回复并存或单独使用；支持 Telegram、Discord、Slack 与飞书
- 媒体出站扩展到后台轮次：心跳、定时任务也能把工作目录里的图片或文件推给会话绑定的用户，图片同时留在会话与网页界面

### 修复

- 主动开口的提醒更可靠：提醒只交给读得到它的那一人格，不会出现在另一人格的心跳里；会话忙时会在真正空闲后重试，保存配置或重新启用后也不会提前触发或丢失
- 状态页修正更安全：复制或重建记忆后不会删错条目，过期页面与后台并发修改不会把新值覆盖回旧值
- `fetch_url` 只连公网：本机、内网与云厂商元数据地址都会被拒绝，重定向也绕不过

---

### Added

- The Character state page can now be edited, not just read: people, belongings, scenes, body state, bookshelf, growth and the daily diary are covered, and rows for memories, diary days, today's schedule, health, mood, presence and relationship can be changed, deleted, added or reset. Edits verify row identity and the fields actually changed, so two open windows cannot overwrite each other, and personas remain isolated by visible domain
- New embedding service in settings: semantic recall for memories (off by default) complements word matching so paraphrases can be recalled; supports OpenAI-compatible services and local Ollama, falling back to word matching when unavailable
- New `web_search` plugin (off by default): with a Tavily API key the character can actively search the web; result count, hourly cap and timeout are configurable
- New `reaction` plugin: the model can react to a message with a like, laugh, surprise and other emoji, alongside or instead of text; supported on Telegram, Discord, Slack and Feishu
- Media output now works in background turns: heartbeat and scheduled turns can send images or files from the working directory to the user bound to the session, with images also kept in the conversation and web UI

### Fixed

- More reliable proactive reminders: a reminder is delivered only to the persona that can read it and never appears in the other persona's heartbeat; a busy session is retried once it is actually free, and saving settings or re-enabling the plugin no longer fires early or loses the reminder
- Safer edits from the Character state page: copying or recreating a memory no longer deletes the wrong entry, and stale pages or concurrent background writes cannot overwrite newer values
- `fetch_url` now only reaches the public internet: loopback, private networks and cloud metadata addresses are rejected, including through redirects

## [v1.3.0] - 2026-11-15

### 新增

- 设置页新增「角色状态」：只读列出角色的记忆、日程、关系、心情、健康、现场与心里话；其他人格的状态折叠显示，不下发到对话
- 聊天页顶部新增「此刻」一行：显示角色此刻在哪、心情与下次开口的时间，点击进入角色状态
- 会话列表新增未读标记：心跳、定时任务或 IM 让角色主动开口后，不必刷新或切换会话才能发现
- 设置页「通用」新增桌面通知：页面不在前台时弹一条系统通知，点击直接回到那个会话

### 修复

- 修复 Windows 上插件状态偶发保存失败：杀毒软件短暂占用状态文件时，保存会报 `Access is denied`

---

### Added

- New Character state section in settings: a read-only view of the character's memories, schedule, relationship, mood, health, presence and unspoken thoughts; other personas' state is collapsed and never enters the conversation
- New "Now" strip at the top of the chat: where the character is, their mood and when they will speak next; click it to open Character state
- Unread markers in the session list: when the character speaks on its own (heartbeat, scheduled tasks or an IM channel), you no longer need to refresh or switch sessions to notice
- New desktop notifications in General settings: a system notification while the page is not in front, and clicking it opens that chat

### Fixed

- Fixed occasional plugin state save failures on Windows: a brief lock on the state file by antivirus software could make saving fail with `Access is denied`

## [v1.2.0] - 2026-11-10

### 新增

- 新增模型备用链：主模型临时故障（超时、限流、服务端错误）时自动切到备用模型，可在设置页配置多个备用
- 新增 Responses API 协议支持：提供商可在设置里切换 `chat` / `responses`，更好支持推理模型，对话状态仍存在本地
- Web UI 可随消息发送图片，支持预览与历史回看
- 九条 IM 通道支持私聊接收图片与文件：图片交给模型理解，文件存入会话附件目录供 `read_file` 读取
- 新增 `media` 插件：模型可调用 `send_image` / `send_file` 把工作目录里的图片或文件发回当前 IM 对话（QQ 暂不支持发送文件）
- 微信 iLink 支持入站图片与文件
- QQ、企业微信、钉钉、微信 iLink 支持入站语音，直接用平台自带转写，零额外成本

---

### Added

- Model fallback chain: automatically switches to backup models when the primary hits a transient failure (timeout, rate limit, server error); configure several backups in the settings page
- Responses API protocol support: a provider can switch between `chat` and `responses` in settings, with better support for reasoning models while conversation state stays local
- The web UI can send images with a message, with preview and history rendering
- All nine IM channels receive images and files in direct messages: images go to the model, files are stored in the session attachment directory for `read_file`
- New `media` plugin: the model can call `send_image` / `send_file` to send an image or file from the working directory back to the current IM chat (QQ cannot send files yet)
- WeChat iLink supports inbound images and files
- QQ, WeCom, DingTalk and WeChat iLink support inbound voice using the platform's own transcription, at no extra cost

## [v1.1.0] - 2026-11-09

### 新增

- 新增 Discord 私聊通道
- 新增企业微信智能机器人长连接通道
- 新增钉钉 Stream 模式私聊通道
- 新增 Slack Socket Mode 私聊通道
- 新增 Docker 部署，镜像同时提供 amd64 与 arm64
- 新增 `wen export` 与 `wen import`，可备份与恢复配置目录
- `wen serve` 新增 `-host` 参数，可覆盖监听地址

### 修复

- Slack 斜杠命令可正常使用，特殊字符与断线重连已修正
- Slack 的帮助与确认提示显示 `/wen` 入口
- 钉钉断线后能重新连接，纯文本消息可正常接收
- 企业微信取消请求后，后续消息不再沿用旧回执
- 企业微信入站顺序与回执不再错配
- Discord 断线重连与消息处理已修正

---

### Added

- New Discord DM channel
- New WeCom smart-bot long-connection channel
- New DingTalk Stream-mode DM channel
- New Slack Socket Mode DM channel
- New Docker deployment, with images for both amd64 and arm64
- New `wen export` and `wen import` to back up and restore the configuration directory
- `wen serve` gains a `-host` flag to override the listen address

### Fixed

- Slack slash commands work, and special characters and reconnection after a disconnect are fixed
- Slack help and confirmation prompts show the `/wen` entry
- DingTalk reconnects after a disconnect and receives plain-text messages
- WeCom no longer reuses an old receipt for later messages after a request is cancelled
- WeCom inbound ordering and receipt matching no longer get crossed
- Discord reconnection and message handling are fixed

## [v1.0.0] - 2026-10-25

### 新增

- 角色会犯困，困了去睡觉，睡着时整理上下文
- 睡着的角色收到消息会被叫醒
- 角色睡着或忙碌时，心跳不主动找人
- 消息通道新增「忙时晚点回」开关，默认关闭
- 新增 `growth` 插件，角色在相处中长出新的喜好与习惯
- 角色的大变化要在设置页批准后才生效
- `relationship` 记得值得纪念的日子，当天会主动提起
- `people` 记下身边人物的近况
- 新增 `bookshelf` 插件，角色在没人时读你放上书架的书
- 新增 `phone` 插件，角色闲下来时刷你配置的订阅源
- Telegram 新增「边写边显示」开关，默认关闭
- QQ 回复前显示「正在输入」
- QQ 主动推送被拒时改用互动召回送达

### 变更

- `growth` 默认开启，有人聊天的日子每天多一次模型调用
- Kimi 预置的默认模型改为 `kimi-k3.1-pro`
- MiniMax 预置的模型改为 `MiniMax-M3` 与 `MiniMax-M3.1-Flash`
- MiniMax 不能关闭思考，选「关闭」时照常思考
- 硅基流动预置的默认模型改为 `DeepSeek-V4.1-Flash`
- 豆包、MiniMax、OpenRouter 预置的 API Key 领取链接已更新
- QQ 的默认接口地址改为 `api.bot.qq.com`
- 飞书 / Lark 的卡片消息能渲染标题、列表与代码块

### 修复

- 飞书 / Lark 连上后，停用、改配置或退出程序不再卡住
- 微信扫码遇到跨机房跳转时不再一直等到超时
- 微信扫码要求输入验证码时会直接提示
- 微信收到超大的消息 ID 时不再停止收信
- 发到微信的消息不再露出无法显示的 markdown 符号
- QQ 机器人被下架或封禁后不再反复重连
- QQ 网关断线后能接上原来的会话
- QQ 的 token 快到期时不再反复重新获取
- Anthropic 密钥没绑定工作区时，报错会说明该怎么改
- 飞书 / Lark 连接失败的提示点名所需的单聊消息权限

---

### Added

- The character gets sleepy, goes to sleep, and tidies up its context while asleep
- A sleeping character is woken up by incoming messages
- Heartbeat does not reach out while the character is asleep or busy
- New "Reply later when busy" switch for message channels, off by default
- New `growth` plugin: the character picks up new likes and habits as you spend time together
- Bigger changes to the character take effect only after you approve them on the settings page
- `relationship` remembers dates worth remembering and brings them up on the day
- `people` keeps track of what the people around the character are up to
- New `bookshelf` plugin: the character reads the books you put on the shelf when nobody is around
- New `phone` plugin: the character checks the feeds you set up when it is free
- New "Show replies as they are written" switch for Telegram, off by default
- QQ shows a typing indicator before replying
- QQ falls back to an interaction recall when a proactive push is refused

### Changed

- `growth` is on by default and adds one model call on each day someone chats
- The Kimi presets now default to `kimi-k3.1-pro`
- The MiniMax presets now offer `MiniMax-M3` and `MiniMax-M3.1-Flash`
- MiniMax thinking cannot be turned off, and choosing "off" still thinks
- The SiliconFlow presets now default to `DeepSeek-V4.1-Flash`
- API key links for the Doubao, MiniMax and OpenRouter presets are updated
- QQ now uses `api.bot.qq.com` as its default endpoint
- Feishu / Lark card messages render headings, lists and code blocks

### Fixed

- Disabling, reconfiguring or quitting no longer hangs once Feishu / Lark has connected
- WeChat binding no longer waits until timeout when the scan is redirected to another data center
- WeChat binding says right away when it asks for a verification code
- WeChat keeps receiving messages when a message ID is very large
- Messages sent to WeChat no longer show markdown symbols WeChat cannot display
- QQ stops reconnecting once the bot has been taken down or banned
- QQ picks up its previous gateway session after a disconnect
- QQ no longer fetches its token again and again as it nears expiry
- When an Anthropic key is not tied to a workspace, the error says how to fix it
- The Feishu / Lark connection error names the permission needed for direct messages

## [v0.9.0] - 2026-10-02

### 破坏性变更

- 不再支持只设 `DEEPSEEK_API_KEY`、不写配置文件就启动
- 删除样例配置 `config.example.yaml` 与 `config.example.en.yaml`

### 新增

- 首次运行时由向导配置模型提供商、API Key 与模型
- 向导保存前会试连一次所选模型
- 向导会确认端口，8080 被占用时自动换成空闲端口
- 新增 `wen onboard`，随时重走一遍首次配置
- `wen status` 标出未配置模型与缺 API Key 的情况

### 变更

- `config.yaml` 改为可选，只在改端口、语言等启动期配置时需要
- 只写了 `providers.deepseek` 的旧配置默认使用 `deepseek-flash`
- 预置的模型清单与领取 API Key 的链接按各家官方文档更新
- MiniMax 国内站预置的接口地址改为 `api.minimax.cn`
- Anthropic 不再回传已经结束的轮次里的思考内容
- Kimi 关闭思考时改用最低一档，且不再发送 `temperature`

### 修复

- 没有配置文件时 `wen config` 与 `wen status` 也能正常进入
- OpenRouter 预置的模型别名改为实际存在的写法
- Anthropic 新一代模型的思考过程在界面上不再为空
- Anthropic 新一代模型关闭思考时不再报错
- Anthropic 新一代模型的多轮对话不再因思考签名报错
- 端口被占用时不再先提示已启动、随后退出

---

### Breaking changes

- Starting with only `DEEPSEEK_API_KEY` set and no config file is no longer supported
- The sample configs `config.example.yaml` and `config.example.en.yaml` are removed

### Added

- On first run a wizard sets up the model provider, API key and model
- The wizard tests the chosen model once before saving
- The wizard confirms the port and picks a free one if 8080 is taken
- New `wen onboard` command to go through the setup again at any time
- `wen status` points out a missing model or a missing API key

### Changed

- `config.yaml` is optional and only needed to change start-up settings such as the port or language
- An old config with only `providers.deepseek` now defaults to `deepseek-flash`
- Preset model lists and API key links are updated from each provider's official docs
- The MiniMax China preset now uses the endpoint `api.minimax.cn`
- Anthropic no longer receives the thinking from turns that have already finished
- Kimi uses its lowest effort when thinking is off and no longer receives `temperature`

### Fixed

- `wen config` and `wen status` now work without a config file
- The OpenRouter preset now uses model aliases that actually exist
- Thinking from newer Anthropic models is no longer blank in the interface
- Turning thinking off no longer fails on newer Anthropic models
- Multi-turn conversations with newer Anthropic models no longer fail on thinking signatures
- A busy port no longer reports a successful start right before exiting

## [v0.8.2] - 2026-08-27

### 新增

- 新增提供商时先从预置列表挑一家，地址与常用模型已填好
- 预置覆盖十三家提供商，国内与国际站各出一条
- 预置的表单里给出该提供商领取 API Key 的链接
- 本机推理服务（如 Ollama）不再要求填写 API Key

### 变更

- Logo 与图标换成新的一套视觉，侧栏、标签页与 exe 共用
- 思考档位选到提供商不支持的一档时，自动落到最近的可用档
- 思考参数方言按厂商细分，新增智谱、Kimi、OpenAI、Gemini、xAI 五种
- 手工新增提供商时不再预填接口地址

### 修复

- OpenAI 的 GPT-5 系模型可以正常调用了
- 页内切换语言后，模型设置页的下拉文字跟着切换

---

### Added

- Adding a provider starts from a preset list with the endpoint and common models filled in
- The presets cover thirteen providers, with separate China and international entries
- Each preset links to the page where that provider issues an API key
- A local inference server such as Ollama no longer asks for an API key

### Changed

- A new logo and icon set, shared by the sidebar, the browser tab and the exe
- A thinking level the provider does not support now falls to the nearest one it does
- Thinking-parameter dialects split by vendor, adding Zhipu, Kimi, OpenAI, Gemini and xAI
- Adding a provider by hand no longer prefills an endpoint

### Fixed

- OpenAI's GPT-5 family of models can now be called
- Switching language in the page now also switches the dropdowns in model settings

## [v0.8.1] - 2026-08-26

### 新增

- 样例配置新增英文版 `config.example.en.yaml`

### 变更

- 样例配置只写每一项是什么，详细说明移到 `docs/configuration.md`
- 英文文档与英文发布说明改指英文版样例配置
- 发布包同时带上中英两份样例配置

---

### Added

- An English example configuration, `config.example.en.yaml`

### Changed

- The example configuration only names each option; the details have moved to `docs/en/configuration.md`
- The English documentation and release notes now point at the English example configuration
- Release archives carry both example configurations

## [v0.8.0] - 2026-08-26

### 破坏性变更

- 角色演绎整组、`heartbeat` 与 `agenda` 默认启用，开箱即是角色「雯」
- `read_file` 与 `exec_command` 默认关闭，要用需在设置页打开
- 以上两条只影响从未在设置页改过插件开关的用户

### 新增

- 可安装 Agent Plugins 1.0 格式的插件包，带来其中的技能与 MCP 工具
- 插件包里的 MCP server 支持 stdio 与 HTTP 两种传输
- 认 Claude、Codex、Cursor 格式插件包里的技能与 MCP 声明
- 设置页新增插件包的安装入口，命令行对应 `wen plugins`
- config.yaml 新增 `lang:`，决定发给模型与写进日志的语言
- `roleplay` 自带一份默认角色设定与四段台词样例
- 发给模型的提示词、工具说明与参数提供英文
- 插件状态行、会话注记、运行日志与命令行输出提供英文
- 文风观察补上英文的助手腔检测规则

### 变更

- 换语言不改写已经存下来的摘要、记忆与日程
- `wen config` 顶层菜单新增 `Language`
- `wen help` 与未知命令的提示跟随 `lang:`

### 修复

- 插件配置项的默认值现在会交给插件，英文下不再收到中文
- 插件包里链接进来的技能不再被悄悄丢掉
- 刚登记的健康状况不再注入一个空的严重度词
- 角色排当天日程时不再引用一个不存在的段落

### 安全

- 插件包技能目录的越界检查在 Windows 上同样生效

---

### Breaking changes

- The whole roleplay group, `heartbeat` and `agenda` are on by default, so out of the box you get the character Wen
- `read_file` and `exec_command` are off by default and have to be turned on from the settings page
- Both only affect users who have never changed a plugin toggle on the settings page

### Added

- Agent Plugins 1.0 bundles can be installed, bringing their skills and MCP tools with them
- An MCP server in a bundle works over both stdio and HTTP
- Skills and MCP declarations inside Claude, Codex and Cursor bundles are recognised
- The settings page has an install entry for bundles, with `wen plugins` on the command line
- config.yaml gains `lang:`, which sets the language sent to the model and written to the log
- `roleplay` ships with a default character sheet and four sample lines
- The prompts, tool descriptions and parameters sent to the model are available in English
- Plugin status lines, session notes, the runtime log and command-line output are available in English
- Style watch gains English assistant-speak detection rules

### Changed

- Changing the language does not rewrite summaries, memories or agenda items already stored
- `wen config` gains `Language` on its top-level menu
- `wen help` and the unknown-command message follow `lang:`

### Fixed

- Plugin setting defaults now reach the plugin, so English no longer receives Chinese
- Skills linked into a bundle are no longer silently dropped
- A newly recorded ailment no longer injects an empty severity word
- Planning the day no longer refers to a section that does not exist

### Security

- The bundle skills directory escape check now works on Windows too

## [v0.7.0] - 2026-08-22

### 新增

- Web UI 支持中英双语，可在设置页切换（跟随浏览器 / 中文 / English）
- 插件的名称、说明、配置项与候选值提供英文，随界面语言切换
- `wen config` 新增语言选择，菜单与插件文案一并切换
- 文档新增英文版 `README.en.md` 与 `docs/en/`，每篇附语言切换链接

### 变更

- 设置页中可编辑的提示词默认值随界面语言给出，「恢复默认」按当前语言填充
- README 精简为概览，配置项与设计细节移入 `docs/`
- 侧栏顶部改为 Logo 与新建按钮上下两行
- 身体感知的部位名长度上限由 12 字放宽至 24 字
- CHANGELOG 与 Release 说明改为中英双语
- 开发版预发布标题改为 Development build (rolling)

---

### Added

- The web UI is available in Chinese and English, switchable on the settings page (follow browser / 中文 / English)
- Plugin names, descriptions, settings and option labels are available in English and follow the interface language
- `wen config` has a language selector; the menus and the plugin text switch together
- English documentation: `README.en.md` and `docs/en/`, each page with a language switch link

### Changed

- Editable prompt defaults on the settings page follow the interface language, "restore defaults" included
- README is now an overview; settings tables and design notes have moved into `docs/`
- The sidebar header puts the logo and the new-chat button on two rows
- The body-part name limit in body sense is raised from 12 to 24 characters
- The changelog and the release notes are written in both Chinese and English
- The development prerelease is titled "Development build (rolling)"

## [v0.6.3] - 2026-08-21

### 新增

- 答应下来的事有地方记了：角色答应你的、你答应角色的，都能记成一条带日期的账，兑现了、没做成、或者不作数了都要了结。了结之后它就不再出现在角色眼前——这正是「已经带走的菜第二天又被提起一遍」要防的事；到期没了结的会先多留一天（你可能晚上才做），再没动静就自动记成没做成，并在会话里留一行说明
- 历史里按日期标出每天的分界，隔着几天的对话不再糊成一片；角色主动开口说的那些话也带上时间标记——此前它们在上下文里一点时间信息都没有
- Windows 版程序的文件属性里补上了版权信息

### 变更

- 开源协议由 GNU GPL v3.0 改为 MIT
- 插件操作弹窗里的说明文字可以按 markdown 显示，链接与分行不再挤成一团

### 修复

- 角色不再把几天前说过的「明天要怎样」当成眼下还没做的事反复提起。那句话会一直留在上下文里、措辞永远是「明天」，而没有任何东西记着它是哪天说的、后来做没做，于是它每晚重来一次，还会把自己往后续一天
- 历史被压缩后，摘要里的时间一律写成具体日期，不再留下「明天」「昨天」这类说法；摘要是永不裁剪的，一句相对时间进去就会在此后每一轮里被重新当成「现在」
- 设置页里插件操作的进展窗，正文太长时不再把弹窗撑破，改为限高滚动

## [v0.6.2] - 2026-08-21

### 新增

- 程序会自己更新自己：设置页「程序维护 · 程序更新」里一键完成下载、校验、替换与重启，Windows / macOS / Linux 都不需要包管理器，也不必再去解压覆盖；后台默认每天查一次新版本，**只查不装**，装不装由你点。按钮上写着的就是下一步会发生的事——不知道有没有新版时它是「检查更新」，查到之后变成「更新到 vX.Y.Z 并重启」
- 命令行新增 `wen update`：不加参数只报告有没有新版与更新说明，`--check` 只查，`-y` 才真的替换程序文件；它不会去重启另一个进程里跑着的服务
- 按日的时间线写成日记的样子：日期、星期几、当天的天气，然后才是那天的正文

### 修复

- 修复角色在调用工具之后接着替你说话的问题：它会编出一句你没说过的话再回答它，一条消息因此换回好几段回复，编出来的「事实」还会被存进长期记忆、被日程照着排表
- 修复后台任务把同一个工具反复提交、直到耗尽单轮上限的问题：日程排表曾连提十三次，两分半烧掉三十万 token。现在同一轮里重复的调用会被当场挡下，反复不收尾的那一轮直接结束
- 修复日程活动的结束轮次出错时，角色不再提起刚做完那件事的问题——经历本来就已经记在表里了
- 程序退出时先停插件再关 HTTP：收到退出信号之后不再有后台任务继续动作

## [v0.6.1] - 2026-08-21

### 新增

- 记忆新增「边界」分类：任何一方明确表达过的不愿意与坚持单独记成一类且不随时间淡忘，角色划下这条线时当场就记；之后再被试探到同一件事，会按上次说过的态度回应，立场真的变了就修订那条记忆、交代改变的来由并把改变演出来——压缩之后、换了会话都还对得上

### 修复

- 修复表里人格分通道时「切回表人格就接不上」的问题：两条通道此前各记各的当前会话，在里人格那条通道上打字会另起一个会话，切回来时又把你从原来的会话拖走、上下文就此断掉；现在分通道的两条通道共用同一个会话，任一条上的 /new 会把两条一起搬到新会话

## [v0.6.0] - 2026-08-21

### 新增

- 新增人物库插件：角色生活里的朋友、家人、常打交道的人各有名字、关系、设定与亲近度，随相处更新；演绎里的熟人只从这里来，新认识的人先登记才算存在，名字不再三天一换
- 新增日程感知插件：角色每天醒来给自己排一张两到四件事的表（留大段空白），到点去做、做完带回一句经历；与你定下的约定单独登记、每轮都在眼前、次日必排进表且不能由它单方面改动，遇到变故会先跟你商量
- 新增健康感知插件：角色偶尔会有日常小恙——淋了雨晚上可能着凉，吃没吃药、去没去医院决定好得快慢；病程随时间自动起落，病着的时候话少没精神。只演绎小毛病，不做疾病模拟器
- 新增人际感知插件：把与你的关系记成一份快照（阶段、彼此称呼、最近的变动、默契与禁区、你的近况），角色对你的态度不再忽远忽近
- 新增心里话插件：角色没说出口的事——真实看法、憋着的话、在等的事——记成有上限的清单，决定态度与潜台词而不被念出来；嘴上说没事，心里可以记三天
- 记忆会「想起来」：每轮按你说的话自动把最相关的一两条记忆正文带到眼前，不再只靠模型主动去翻目录；记忆分类新增「经历」，角色自己做过、遇到过的事有了归处
- 消息通道像人一样收发：你连发几条短消息会合成一轮再回；打开「像人一样发消息」后回复按句分成几条、带打字间隔与输入状态，不再加「(1/N)」前缀；IM 上的对话会被引导成发消息的口吻
- 新增文风观察插件：每轮检查回复里的助手腔（自称 AI、客套收尾、套话、列表加粗、emoji 等）并按天统计，状态命令里有一行汇总，命中会留一条旁注——只测量不干预
- 新增 `wen eval` 命令：按脚本回放一段对话、可强制压缩，跑完由模型按「像不像同一个人、语气是否一致、关系是否连续」打分出报告，用来看改动前后有没有漂
- 天气同时给出今天的概要（早上看过的预报，带不带伞按它来）；明天的预报只在傍晚之后、或你提到「明天」时才出现在角色眼前，几点起看得到可配置

### 变更

- 历史压缩的摘要会保住关系状态、情绪走向、未了的话头与彼此的称呼，并附上角色压缩前的几句原话作为语气锚——压缩之后角色不再只剩设定
- 明天的预报看到三小时后会标「早些时候就知道了」，角色不再把早已看过的预报当新消息反复提醒带伞；叮嘱与提醒说一次就够，成为角色表达的一条通用规则
- 插件中文名对齐：健康感知、人际感知、日程感知；「表里人格」改称「双重人格」
- 按日时间线的注入块改名「最近几天」，与新的「经历」分类区分开

## [v0.5.0] - 2026-08-20

### 新增

- 新增持有物插件：把冰箱、衣柜这类容器里的物品记成一份随演绎增减的账本（买入叠加、消耗减量、用完移除），每件物品自带放入时间，角色能据此判断食材新不新鲜；跨会话与历史压缩都不丢，按人格分库
- 主动开口有了「理由」：插件可以把值得现在说的事投到一块公告板上，心跳会为此提前一拍并带着理由开口，不再无话找话；天气是第一个来源——所在地刚下起雨或雨刚停会成为开口的由头
- 天气同时带上昨天与明天的概要（同一次请求取回，不多打接口）；明天预报有雨会让角色主动提醒带伞，预报撤销则不再提
- 角色扮演新增台词样例：给出几段角色的原话，语气以它为准，样例之外的场合按同一个声音延伸，比形容词式的性格描述更能压住语气漂移
- 表里人格为里人格单独配台词样例，只在里人格接手的轮次注入并声明优先于表人格的样例，不再被表人格的腔调带跑
- 心跳内置一个「生活」情境提示词范例：无人时角色先过自己的日子（更新场景、心情等状态，幅度与实际过去的时间相称），再决定要不要开口
- 暂停心跳时可以顺带指定醒来后的情境（如「睡前暂停到早上，醒来用早安的说法开场」），一次调用完成，不会只做一半
- 消息通道新增「推送后台通知」开关（默认关）：记忆提炼等后台工作留下的说明会推给绑定的用户，此前只有 Web 界面看得到
- 定时任务提示词引导角色在对方随口提到将来的事时顺手定一次性任务，到时主动提起
- 发布流水线支持手动出滚动的开发版预发布；开发版构建的版本号自我标识为「上一个正式版之后第 N 个提交」，不再冒充正式版

### 变更

- 心跳节奏补上自动变快的通道：你一说话，衰减出来的慢节奏就恢复常态（热聊中调快的设定保留）；暂停到点视为睡醒，回到基础节奏；当前节奏每轮亮给模型，便于它在话题正热时调快
- 会话列表按最近活跃排序，很久以前建但一直在用的会话不再沉底
- 持有物插件默认关闭（它依赖同样默认关闭的角色扮演），与现场、心情、身体感知一致
- 侧栏底部的版本号过长时尾部省略，完整版本号在悬停提示里

### 修复

- 修复心跳暂停期间空闲衰减仍在放缓间隔、一觉睡完节奏必然磨到最慢档的问题
- 修复「推送后台通知」会把前台轮次里模型调用失败的报错原文也推到 IM 的问题：失败转译在前门藏起的东西不再从边路漏出去
- 修复记忆自动提炼（定期与压缩前）判据过窄、「我早上十点上班」这类生活近况落不进任何一类的问题，现在与当场保存的判据一致

## [v0.4.1] - 2026-08-20

### 新增

- 微信扫码绑定可以在终端里完成：`wen config plugins` 里选中微信通道会出现操作入口，二维码直接以字符画在终端里（黑白不随终端配色，深色主题也能扫），码下附链接原文兜底，过期自动刷新重绘——远程服务器上不必再为扫码打开 Web UI

### 变更

- 设置页的配置说明文字修订一轮：删掉「（默认）」这类多余标注，把只有开发者才懂的词换成日常说法，补上缺失的说明

### 修复

- 修复终端配置界面（插件、模型列表）按下方向键就整页滚动、第一项被顶出屏幕的问题：列表装得下屏幕时不再滚动

## [v0.4.0] - 2026-08-20

### 新增

- 新增现场状态插件：把角色的所在、穿着、姿态、正在做的事、持续状态与感官焦点记成一份快照随对话注入，跨会话与历史压缩都不丢，场景与穿着不再越聊越漂移
- 身体感知新增即时状态：唤起与疲劳随演绎增减、随时间各按各的速度自然回落，跨会话延续——余韵与恢复有了实体，设置页可调回落速度、可一键重置
- 心跳可以真正睡觉：角色能暂停主动开口一段时间（最长一天），到点按原节奏恢复，你一说话立即恢复
- 心跳情境提示词：可按情境（睡前、闲聊、干活等）配多套唤醒提示词，角色调整节奏时自行切换，消除每次醒来都说同一套的机械感
- 记忆新增按日时间线：每天的对话在次日自动收束成一行「日期 | 关键事件」，最近几天随对话注入，隔几天再聊也接得上「我们最近经历了什么」
- 角色边界表达：角色可以以自己的身份表达不愿意——轻则带开话头，再则说出感受请求停顿，极限处直接拒绝，全部第一人称、从感受出发
- 模型调用失败（如内容被提供商安全策略拦截）时，以当前人格的口吻转成一句走神般的回复，不再把技术错误直接摆进对话；原始错误转入会话注记，随时可查

### 变更

- 隔了很久的心跳唤醒会先回顾记忆与最近经历再决定说什么，不再顺着早已过时的话题接话
- 状态命令的心跳一行会显示当前情境，暂停期间改报恢复时间

### 修复

- 修复部分提供商在回复中途报错时表现为「空回复且正常结束」、什么提示都看不到的问题
- 心跳里被要求保持安静时，不再发来只有动作演绎、一句话都没有的消息
- 界面上没有任何文字的回复轮次现在会显示一行提示，不再完全静默

## [v0.3.0] - 2026-08-19

### 新增

- 新增技能插件：把一批 SKILL.md 放进目录就能被按需读取，常驻上下文的只有名称与用途，正文用到时才取
- 新增飞书与 Lark 两条消息通道：单聊远程会话，长连接收消息，不需要公网地址；两者凭证不通用，可以同时连
- 新增 Telegram 消息通道：私聊远程会话，支持代理
- 表里人格可以各占一条消息通道：在一条通道上说出切换暗号，接手的那一面在另一条通道上回话，心跳与定时任务的结果也跟着当前人格走
- 心跳节奏可以由角色自己在对话里定：聊到兴头上就把下次开口挪近，你说要去忙就往后推

### 变更

- 心跳不再在每轮对话结束后额外调用一次模型来判断节奏，日常聊天少一次开销

### 修复

- 心跳间隔不再出现「16 分 52.5 秒」这样越调越精细的小数，一律取整到分钟
- 心跳间隔顶到设定的上下限时不再反复空转调整
- 两条消息通道绑在同一个会话上时，一边的回复会在另一边重复出现一次

## [v0.2.0] - 2026-08-19

### 破坏性变更

- 此前配置为对外监听（`host: 0.0.0.0`）且没有设置口令的实例，升级后会降级为只监听本机；设置口令后重启即可恢复对外服务

### 新增

- Web UI 加入访问控制：本机访问免口令，从其它机器访问需要口令
- 口令在设置页里设置与修改，容器部署可用 `WEN_AUTH_PASSWORD` 环境变量提供
- 新增 `wen config` 命令：在终端里引导式修改插件与模型配置，远程机器上不打开 Web UI 也能改
- `wen config plugins`、`wen config models` 可以直接进入对应的配置界面
- 服务正在运行时，`wen config` 的改动当场生效；服务没运行时直接改配置文件
- 新增 `wen status`、`wen version`、`wen help` 命令，`wen help <命令>` 查看单条命令的说明

### 变更

- 状态输出压紧版面：模型与思考深度并作一行，上下文窗口并进会话那一行，占用比例就在用量旁边
- 记忆插件的状态行改为提要式的短句

### 修复

- 心跳的倒计时在重启后接着走，不再从头重算——此前重启比心跳间隔更频繁时，心跳一次都不会触发
- 关掉动态心跳后，修改基础间隔不生效，而且此后怎么改都不动
- 天气在重启后沿用上次的观测，不再每次重启都重新抓一遍，也不再有从启动到抓到之间取不到天气的空窗
- 记忆的定期提炼进度在重启后接着攒，不再归零——此前重启比提炼间隔更频繁时，定期提炼一次都不会发生
- 自动压缩期间在设置页改动插件，会让所有对话一起卡住直到本次记忆提炼结束

### 安全

- 补上跨站写请求防护：此前任意网站都能让你的浏览器向本机运行的 Wen Agent 发起写请求

## [v0.1.3] - 2026-08-19

### 新增

- 天气感知插件：按设定的城市定时获取现实天气，作为角色所处环境的一部分每轮注入（需要先开启角色扮演）
- 天气可以分别设置角色所在的城市与自己所在的城市，两人同城时只查一次；奇幻或舞台剧类的设定留空即可
- 天气设置里可以先测试城市能不能查到、当前是什么天气，确认之后再保存
- 模型设置中新增提示词缓存开关（Anthropic 提供商专用，默认开启）：不变的部分命中缓存后按更低的价格计费
- 状态命令会显示最近一轮命中了多少缓存
- 发布页提供 Windows、macOS、Linux 六种平台的现成安装包，不必自己编译

### 变更

- 当前时间、心情、天气这类每轮都在变的信息改在对话末尾给出，离角色开口的位置更近
- 历史对话中间隔较久的地方会标出隔了多长时间
- 压缩后的摘要会记下它对应的时刻，避免其中的时段描述被当成当下
- 记忆的保存判据扩展到日常生活：近况、心情、当下的处境与安排同样会被记住
- 明确说「记住……」时一律保存，不再由模型判断值不值得记
- 长对话的输入费用明显下降：上下文中不变的部分保持稳定，服务端的自动缓存因此能够命中

### 修复

- 聊了多轮之后，角色会把之前对话里出现过的时刻当成现在（深夜聊过，第二天下午仍在演深夜）
- 角色扮演的场景会沿用上文的时段与天色，而不是按当前时间推进
- QQ、微信里回复 /apply 之后，可能先看到执行结果、再看到「已允许」的回执
- 心跳自动调整后的间隔，在插件重新配置或程序退出时可能来不及保存

## [v0.1.2] - 2026-08-18

### 新增

- 对话进行中会定期自动提炼记忆，不必等到历史被压缩才记（默认每 10 轮，可在设置里调整或关闭）
- 提炼到的结论与已有记忆矛盾时，会就地修订那一条，并在正文里交代被推翻的旧说法
- 记忆可以逐步淡忘（默认关闭）：久未提及的记忆先只剩一句要点，更久之后移出记忆库
- 被移出的记忆会留在记忆库的 forgotten 目录里，不会真正删除
- 保存记忆时可以标记它会不会随时间失去意义，只有标记过的才会淡忘
- 后台自动提炼记了什么、改了什么，会实时显示在会话里，且不会被模型看到
- 角色扮演新增「记忆与回想约束」：把生活类记忆标为会淡忘，结论变了就修订旧记忆，不去翻历史对话的原文复述细节，记不清就直说
- 状态命令会显示记忆的提炼节奏与淡忘时限，QQ、微信里同样可见

### 变更

- 记忆索引里的日期显示这条结论最后一次被确认的时间
- 设置里的「单次压缩最多提炼条数」改名为「单次最多提炼条数」，两种提炼场合共用同一个上限

## [v0.1.1] - 2026-08-18

### 新增

- `/status` 会显示心跳的节奏与下次唤醒时间，QQ、微信里同样可见
- 心跳唤醒时会告诉模型距上次聊天过了多久

### 修复

- 心跳会在聊天进行中插话；现在改为对话结束后重新计时

### 变更

- 滚动条改用自定义样式，更细更淡，深浅主题下都不刺眼
- 侧边栏底部去掉分隔线

## [v0.1.0] - 2026-08-18

初始版本。
