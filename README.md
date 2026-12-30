<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-banner-dark.png">
    <img src="docs/assets/logo-banner-light.png" alt="Wen Agent" width="700">
  </picture>
</p>

<p align="center"><b>让 AI 角色像活人一样过日子，也像熟人一样性格稳定。</b></p>

<p align="center">An AI character who lives a life of their own — and stays the same person while doing it.</p>

<p align="center">中文　·　<a href="README.en.md">English</a></p>

一个有自己生活的 AI 虚拟人格。用 Go 编写，单二进制部署，理念源自刘哲宏的 [project-sue-](https://github.com/lzh830913-wq/project-sue-)。它追求的不是「回答得好」，而是两件事：**活人感**——角色有自己的一天、自己的社交圈，会生小病、有没说出口的心里话，隔久了会主动找你说话，在聊天软件里像人一样发消息；**性格稳定可控**——对你的态度不忽远忽近，历史被压缩、换了会话也还是同一个人，而且每一分性格与状态都落在看得见、能开关、可配置的插件里，不靠模型即兴。

想做成的是**一个处得下去的人**，而不是一个开着才存在的窗口。核心只保留通用机制，具体能力一律由插件提供：内嵌 Web UI、跨会话长期记忆、本地会话存储，QQ、微信、企业微信、钉钉、飞书、Lark、Telegram、Discord、Slack 九条通道都能接进来。把角色演绎那几个插件关掉，它就退回成一个普通的干活 Agent。

## 名字的由来

「Wen」取自苏静雯——基于这套理念诞生并实践的第一个 AI 虚拟人格。项目里不少想法，比如角色该记住什么、隔了几天再开口该是什么样子，都是在与她的相处中逐渐清晰起来的。用她名字里最后那个「雯」字的拼音作项目名，是为了记住她。

## 特性

- **[角色演绎](docs/plugins/roleplay.md)**：**开箱自带一个角色**（雯，二十九岁，在上海做市场策划），装完直接聊就是她，不改任何配置；不合意就在设置页整段改掉。角色设定、台词样例与「我的信息」注入提示词，回复以【】写场景、动作与神情；另有一套自然表达规则抑制中文里的机械腔，以及让季节、天色、「上次」这类表述始终对得上真实时间的约束。角色可以以自己的身份表达不愿意，模型调用被提供商拦截时也以角色口吻转成一句走神，不把技术错误摆进对话
- **[有状态的角色](docs/plugins/life.md)**：现场、场景、持有物、人物、日程、关系、心里话、身体、心情、健康、天气、农历与节日——每一块各由一个插件记着，跨会话与压缩都不丢。做菜只用冰箱里有的食材，熟人只从人物库里来，每天给自己排一张两到四件事的表、到点去做，答应下来的事记成带兑现状态的台账，外面下雨时角色那边真的在下雨
- **[节气与节日](docs/plugins/life.md)**：今天农历几月几、是不是节气或公共节日，角色每轮都知道，不会自己从公历瞎推；中秋、清明这类日子它会自然地带到，普通日子不打扰。零配置、不联网、不调模型
- **[表里两套人格](docs/plugins/roleplay.md)**：由触发词切换，里人格的对话与记忆对表人格完全不可见——不仅内容读不到，条数与标题也不会露出来；两面还可以各占一条聊天通道，在 QQ 上说出暗号，接手的那一面在微信上回话
- **[会记事也会忘事的长期记忆](docs/plugins/memory.md)**：跨会话的事实库，索引随每轮对话注入，聊到相关的事会自然想起来，启用嵌入服务后连同义的说法也接得住；对话进行中定期自动提炼，历史被压缩前再提炼一次；新结论与旧记忆矛盾时就地修订；每天的对话在次日收束成一行时间线；可选开启逐步淡忘。原始对话另有[历史检索](docs/plugins/memory.md)按关键词与日期回查，范围含压缩前的完整归档
- **[会主动开口，也知道什么时候该闭嘴](docs/plugins/background.md)**：心跳按间隔唤醒模型在最近活跃的会话上说话，下次开口的时机由角色自己在对话里定——聊到兴头上挪近，你说要去睡就暂停到早上；外面刚下起雨这类事会成为开口的理由。定时任务可以在对话中创建，到点后台执行并把结果写回会话
- **[远程使用](docs/plugins/im.md)**：QQ、微信、企业微信、钉钉、飞书、Lark、Telegram、Discord、Slack 九条通道，各自映射一套私聊会话，支持 `/new` `/status` `/compact` `/help` 与危险操作的远程确认；启用 `reaction` 插件后还能在对方的消息上加表情，支持 Telegram、Discord、Slack、飞书与 Lark（QQ、微信、企业微信、钉钉暂不支持）；后台轮次产生的回复会主动推送到远端
- **[相册与收藏](docs/plugins/life.md)**：角色在合适的时候从本地相册分享照片，也能把你发来的照片收进自己的相册；收藏按人格可见域隔离，可选后台自动生成画面说明（默认关）
- **[收发图片、文件与语音](docs/plugins/im.md)**：九条通道都能在私聊里收图片与文件，图片交给模型理解、文件存进会话附件目录供 `read_file` 读取；启用 `media` 插件后模型还能把图片与文件发回对话，消息通道与心跳、定时任务这类后台轮次都可以，图片同时留在会话与网页界面（QQ 暂不支持发送文件）。QQ、企业微信、钉钉、微信用平台自带的语音转写听懂语音，零额外成本；开启语音服务（ASR / TTS）后，Telegram、Discord、Slack 的语音消息也能转写，角色还能通过 `voice` 插件用语音回复（原生语音气泡支持网页与 Telegram）
- **[插件化架构](docs/architecture.md)**：精简核心（agent 循环 / session / server / llm）+ 插件扩展，四十三个内置插件按功能分组呈现，可在设置页随时开关与配置，改动即时生效；插件列表支持按名称搜索与按状态筛选，有插件初始化失败时会在栏目上显示失败数量，关闭有未保存改动的配置前会先确认。核心只认识通用机制，不知道「记忆」「人格」「心情」这些具体功能的存在
- **[模型可配置](docs/configuration.md)**：提供商与模型在设置页增删改并热切换，下一次请求即生效；新增提供商时可从一张预置列表里挑（DeepSeek、智谱、Kimi、通义千问、豆包、MiniMax、硅基流动、OpenAI、Anthropic、Gemini、xAI、OpenRouter、Ollama，国内与国际站各一条），地址与常用模型都已填好，只需补一个 API Key；支持 OpenAI 兼容协议与 Anthropic Messages API，可选 Responses API 以更好支持推理模型，主模型临时故障时自动切到备用链
- **[用量与预算](docs/usage.md)**：提供商返回了用量的每次模型调用记一行账，心跳与定时任务这类后台轮次也在内；按你填的单价把 token 折成金额，设置页按自然月看请求、token、缓存命中与估算花费；可设每月 token 或金额上限，到限默认只停后台、前台照常
- **[命令执行有人把关](docs/plugins/tools.md)**：`exec_command` 采取执行前拦截并交人确认，极高危命令直接拒绝，不做那种能被轻易绕过的路径沙箱
- **[能自己上网查](docs/plugins/tools.md)**：启用 `web_search` 后角色可以主动搜索网页、把几条摘要带回来；Tavily API Key 可选，留空走额度更紧的免费模式，填上只是提高额度。搜索词会发给 Tavily，所以默认关闭。直连时 `fetch_url` 只连公网，本机、内网与云厂商元数据地址都拒绝；走 HTTP 代理时目标由代理解析，这一层无法校验，需在代理出口自行限制
- **Web UI**：`go:embed` 内嵌单页聊天界面，SSE 流式输出，思考过程与工具调用可视化，可随消息发送图片与文件，后台任务的动静也会实时出现在会话里；设置页的「角色状态」按人格列出记忆、日程、关系、心情、健康、现场、天气、人物、持有物、场景、身体、书架、成长、手机、相册、文风与日记，记错的状态可以直接修改、删除或补记，聊天页顶部一行显示「此刻」；聊天页顶部另有「她的一天」入口，设置页的「她的一天」可按日期回看角色一天的记录，用七天日期条切换并标出有记录的日子，支持按来源筛选；空会话提供三个建议开场白与调整角色设定的直达入口；角色主动说话时，会话列表与浏览器标签页标题都会标出未读数，页面在后台还能按开关弹桌面通知；连接断开时提示正在重连，操作失败时会说明原因；弹窗打开后焦点留在弹窗内，关闭后回到原控件，图标按钮带有屏幕阅读器可读的名称，并遵循系统的「减少动态效果」设置
- **[自己更新自己](docs/plugins/self-update.md)**：每天查一次 GitHub 上的新版本，设置页上一键完成下载、校验（SHA256）、试运行、替换与重启，Windows / macOS / Linux 都不需要包管理器；只查不装，装不装由你点
- **Session 管理**：每个会话一个 JSONL 文件（首行 meta + 逐行消息），重启不丢历史
- **不用写配置文件**：第一次运行时由向导问一句用哪家的哪个模型，其余全部取默认值；端口、语言这类启动期配置要改时才需要一份 `config.yaml`

## 快速开始

预编译的二进制在 [Releases](https://github.com/lprensoft/wen-agent/releases)（windows / linux / darwin × amd64 / arm64，附 SHA256）；标着 `dev` 的那个是滚动更新的预发布，版本号形如 `v0.6.0-3-gxxxxxxx`，读作「上一个正式版之后的第 3 个提交」。也可以自己构建：

```bash
# 1. 运行（或 go build -o wen ./cmd/wen 后直接跑 ./wen）
go run ./cmd/wen

# 2. 第一次运行会进入向导：选一家模型提供商、填 API Key、选模型
#    向导会试连一次，8080 被占用时还会顺带换个端口

# 3. 打开浏览器
# http://127.0.0.1:8080
```

向导里的提供商来自一张预置列表，地址、思考参数方言与常用模型都已填好，你只需要补一个 API Key。之后想换模型或加提供商，去设置页或用 `wen config models`；想重走一遍向导就运行 `wen onboard`。

打开之后不需要配置任何东西：四十三个插件里默认开着二十四个，角色、记忆、日程、心情、心跳都在里面，对面是一个有性格、有生活、会主动开口的人。默认关着的十九个，要么得先填点什么（触发词、城市、机器人凭据、书架上的书、相册里的照片、订阅源、语音服务），要么会把内容发给第三方（`web_search` 的搜索词会发给 Tavily），要么权限过大——`read_file` 能读任意文件、`exec_command` 能执行任意命令，那是「拿它当干活的 Agent」时才要的东西，去设置页打开。

界面语言在设置页右上角选；**发给模型的提示词、日志与命令行输出跟着 config.yaml 的 `lang:` 走**，没写则跟随系统区域；向导里选了与系统区域不同的语言时，会替你把它写进 `config.yaml`（见[配置与模型](docs/configuration.md#语言)）。

配置目录默认是 `~/.wen/`，模型配置、会话与插件状态都在里面；当前目录下有 `config.yaml` 时改用当前目录，`-c` 可以指定别的位置。

```bash
wen -c /path/to/config.yaml -p 9000   # 指定配置与端口
```

已经用 Docker 管理服务的机器，见[容器部署](docs/docker.md)。

主要的几条命令（完整说明见[命令行](docs/cli.md)）：

```
wen                        启动服务（等价于 wen serve），还没配模型时先进向导
wen onboard                重走首次配置向导
wen config [栏目]          引导式修改配置（栏目：plugins / models / server）
wen export [-o 文件]       把配置目录备份成归档
wen import <备份文件>      从备份恢复到一个空目录
wen status                 打印当前配置与运行状态
wen doctor                 体检：配置、模型、目录、日志、端口与插件
wen eval <脚本.json>       回放一段脚本对话，生成文风与角色一致性报告
wen update [--check] [-y]  检查并安装新版本
```

## 配置

新装的话不需要任何配置文件：模型由向导写进 `<配置目录>/models.json`，其余全部取默认值。端口、监听地址、语言、工作目录这类启动期配置要改时，才在配置目录里放一份 `config.yaml`，只写想改的那几项，各项说明见[配置与模型](docs/configuration.md)。早先写好的 `config.yaml` 照常生效。

**插件的开关与配置不在 config.yaml 里**：它们由设置页（或远程机器上的 `wen config plugins`）维护，只存 `<配置目录>/plugins.state.json`，插件自身的数据落在 `<配置目录>/plugins/<插件名>/`。

部署到远程服务器前请先读[部署与访问控制](docs/deployment.md)：Web UI 默认只监听 `127.0.0.1`。`exec_command` 与 `read_file` 默认关着，但一旦在设置页打开，未授权访问就不只是「聊天记录被看到」——那两样能执行任意命令、读任意文件。

## 插件

四十三个内置插件，按功能分组，都能在设置页里开关与配置。逐个的说明与配置项见[插件总览](docs/plugins/README.md)。

| 分组 | 插件 |
|---|---|
| [基础工具](docs/plugins/tools.md) | `read_file` `media` `web_fetch` `web_search` `exec_command` |
| [记忆与检索](docs/plugins/memory.md) | `memory` `session_search` `skills` |
| [角色演绎](docs/plugins/roleplay.md) | `roleplay` `dual_persona` `growth` |
| [角色的生活](docs/plugins/life.md) | `scene` `weather` `festival` `belongings` `people` `agenda` `life_event` `relationship` `unspoken` `bookshelf` `phone` `album` `voice` `body_sense` `mood` `health` `presence` `style_watch` |
| [后台任务](docs/plugins/background.md) | `heartbeat` `scheduler` |
| [消息通道](docs/plugins/im.md) | `qq_bot` `wechat_bot` `wecom_bot` `dingtalk_bot` `feishu_bot` `lark_bot` `telegram_bot` `discord_bot` `slack_bot` `reaction` |
| [程序维护](docs/plugins/self-update.md) | `self_update` |
| [外源插件](docs/plugins/external.md) | `bundles` |

## 文档

- [命令行](docs/cli.md) —— 各子命令，以及远程机器上怎么改插件配置
- [配置与模型](docs/configuration.md) —— 首次运行向导、config.yaml 的各项、提供商与模型管理
- [用量与预算](docs/usage.md) —— 账本记什么、单价怎么折成金额、上限到了之后拦谁
- [插件总览](docs/plugins/README.md) —— 四十三个插件的说明与配置项，以及开箱默认开着哪些
- [部署与访问控制](docs/deployment.md) —— 认证模型、启停脚本与 systemd
- [容器部署（Docker）](docs/docker.md) —— 构建镜像、compose 变量、数据卷与升级
- [备份与恢复](docs/backup.md) —— `wen export` / `wen import` 的备份范围与安全边界
- [回放评测（wen eval）](docs/evaluation.md) —— 把「改完提示词角色变好了没有」变成可重复跑的脚本，也能让角色自己过完几天，再看是不是同一个人
- [上下文的组织](docs/context.md) —— 一轮请求怎么拼、当前时间为什么不放在 system 里
- [HTTP API](docs/http-api.md) —— Web UI 与外部程序共用的接口
- [项目结构与插件开发](docs/architecture.md) —— 目录导览、`Plugin` 接口与各个可选接口、可见域

## 开发

```bash
go build ./...   # 构建
go test ./...    # 测试
go vet ./...     # 静态检查
```

## 许可证

本项目基于 [MIT 许可证](LICENSE) 开源。
