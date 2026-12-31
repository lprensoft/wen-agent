# 配置与模型

[← 返回 README](../README.md)　·　中文　·　[English](en/configuration.md)

## 首次运行

新装的人不需要写任何配置文件。第一次运行 `wen` 时，如果还没有能用的模型，会先进入一个终端向导：

1. 选语言。界面、发给模型的提示词与运行日志都用它。
2. 选模型提供商。列表就是设置页「新增提供商」那张预置表（见下文[添加提供商](#添加提供商)），最后一项是「自定义」。
3. 填 API Key，并选一个模型。指向本机的提供商（如 Ollama）不要求密钥。
4. 试连一次。连不上可以重新填、换一家，或者照样保存。
5. 确认监听端口。默认 8080，被别的程序占用时会预先换成下一个空着的端口。

答完就接着启动服务。之后要换模型或加提供商，用设置页或 `wen config models`；想重走一遍向导就运行 `wen onboard`，它会新增一家提供商并切换过去，已有的不动。

向导的答案各归各的去处，不另开文件：

- 模型写进 `<配置目录>/models.json`，与设置页、`wen config` 改的是同一份。
- 端口与语言只在**与默认值不同**、且配置目录里还没有 `config.yaml` 时，才写进一份只含这几项的 `config.yaml`。都取默认值的话，就一个配置文件都没有。
- 已有的 `config.yaml` 向导从不改写。

不在终端里运行时（systemd、容器、`nohup`）没法提问，还没配模型的话会打一行提示后退出。这种部署先在终端里跑一次 `wen onboard`，或者照下文在 `config.yaml` 里写好 `model:` 与 `providers:` 两段。

另有两种情况即使在终端里也不进向导，而是直接报错，因为向导解决不了它们：

- 当前提供商写在 `config.yaml` 里、只是 `api_key` 为空。这几乎总是 `${VAR}` 引用的环境变量没设，报错会点名是哪个提供商。进向导的话只能再加一家提供商，并把明文密钥存进 `models.json`。
- 同一配置目录下已经有实例在跑。这时该用 `wen onboard` 或设置页，改动会经运行中的实例当场生效。

**配置目录**默认是 `~/.wen/`；当前目录下有 `config.yaml` 时改用当前目录；`-c` 指定的配置文件所在的目录也就是配置目录。模型配置、会话、插件状态与访问口令都放在这里。

## config.yaml（可选）

只有想改下面这些启动期配置时才需要它，放在配置目录里，只写要改的那几项，其余取默认值。早先写好的完整 `config.yaml` 照常生效。

| 配置项 | 说明 |
|---|---|
| `lang` | 这个服务用哪门语言：`zh` / `en`，不填则跟随系统区域（见下） |
| `server.host` | 监听地址，默认 `127.0.0.1`。改成对外地址前先设访问口令（见[部署与访问控制](deployment.md)） |
| `server.port` | 监听端口，默认 `8080`；命令行的 `-p` 优先于它 |
| `server.trust_loopback` | 回环来源是否免认证，默认开启；套反向代理时必须关掉（见[部署与访问控制](deployment.md)） |
| `model.provider` / `model.name` | 初始使用的提供商与模型 id（之后由设置页的「模型」栏目接管，见下）。不写时，若 `providers` 里有名为 `deepseek` 的条目，默认选它，模型为 `deepseek-flash`（旧版默认的 `deepseek-v4-flash` 已下线） |
| `model.temperature` | 默认 `0.7`；思考开启时不生效 |
| `model.max_tokens` | 单次回复的输出上限，默认 `4096` |
| `model.thinking` | 思考模式：`off` / `low` / `medium` / `high` / `xhigh` / `max`，默认 `high`（思考过程在 Web UI 以可折叠块展示） |
| `model.context_length` | 模型上下文窗口（token），默认 1000000；超出预算时自动从最旧对话轮次整轮裁剪；会话实测占用达到 90% 时自动压缩为摘要 |
| `providers.<name>` | 提供商注册表：`type`（`openai_compat` / `anthropic`）、`base_url`、`api_key`，可选 `thinking_dialect`、`protocol` 与 `prompt_cache`（见下） |
| `agent.system_prompt` | 系统提示词，默认留空（运行时会自动在其前注入 `[系统环境]` 块：操作系统、Shell、工作目录、区域语言） |
| `agent.max_turns` | 单次请求内工具循环上限，默认 `20` |
| `agent.workdir` | 插件与环境块共用的工作目录，空 = 进程当前目录 |
| `session.dir` | 会话存储目录，默认 `<配置目录>/sessions` |

`model.temperature`、`max_tokens`、`thinking`、`context_length` 四项同时是全局默认值：模型条目没有单独覆盖时回落到它们。

值里可以写 `${VAR}`，加载时替换成环境变量。容器这类没有终端的部署可以这样配模型，不必进向导：

```yaml
model:
  provider: deepseek
  name: deepseek-flash
providers:
  deepseek:
    type: openai_compat
    base_url: https://api.deepseek.com
    api_key: ${DEEPSEEK_API_KEY}
```

插件的开关与配置**不在 config.yaml 里**：它们由设置页维护、只存 `<配置目录>/plugins.state.json`。首次运行时按各插件声明的默认参数启用，以下十九个除外：

- `read_file`、`exec_command`——能读任意文件、执行任意命令。这两样是「拿它当干活的 Agent」时才要的东西，要用就去设置页打开，那是个看得见的选择。
- `dual_persona`（不填触发词就切不过去）、`weather`（要填城市，且要联网）、`web_search`（搜索词会发给第三方 Tavily；密钥可选，留空也能用免费额度）、`phone`（要填订阅源，且要联网）、`skills`（技能目录是空的，开着只多两个用不上的工具）、`bookshelf`（书架是空的，不放书就没有可读的）、`album`（相册初始为空，放入照片后再开启）、`voice`（不配 TTS 服务没法工作，且开启后口播文字会发给第三方语音服务）。
- `qq_bot`、`wechat_bot`、`wecom_bot`、`dingtalk_bot`、`feishu_bot`、`lark_bot`、`telegram_bot`、`discord_bot`、`slack_bot`——不填凭证或不扫码绑定就没法工作。

其余全部默认启用，**包括整个角色演绎组与 `heartbeat`**——开箱就该是这个项目本来的样子，见[开箱形态](plugins/README.md)。心跳默认开着意味着装上即按固定节奏消耗额度，不需要就在设置页关掉它。插件自身的数据落在 `<配置目录>/plugins/<插件名>/`。

（早期版本支持在 config.yaml 写 `plugins:` 段。两处都能配的时候，哪一份在生效需要记住一条优先级规则，而设置页的改动又不回写配置文件，于是文件里的内容会慢慢变成误导。现在该段已不再生效，启动时会提示一句，可以直接删掉。）

## 语言

`lang:` 决定**这个服务**用哪门语言：发给模型的提示词与工具说明、插件的状态行、写进会话的注记、运行日志，以及 `wen status`、`wen plugins` 这类命令的输出。取值 `zh` / `en`；不填则跟随系统区域，判不出来时用中文。填了个不认识的语言名按没填算，不会让服务起不来。启动日志与 `wen status` 各打一行说明当前是哪门语言、是配的还是猜的。

首次运行向导里选的语言与系统区域不同时，向导会把它写进新建的 `config.yaml`。此后只能手改这个文件——设置页不写这一项，理由与模型配置相反：`lang` 只有一个值、几乎不会改，而配置文件从不回写（回写会固化 `${VAR}` 的明文并丢掉注释）。

**浏览器界面的语言是另一件事**，在设置页右上角选（`跟随浏览器 / 中文 / English`），只存在浏览器里。同一个服务可能一台电脑一台手机各用一种语言，而 `lang:` 是共享的，所以这两件事分开：一个管这张网页，一个管发给模型的与写进日志的。

**换语言不改写已经存下来的东西。** 旧的压缩摘要、记忆条目、日程与会话注记仍是写入时那门语言——它们是当时发生的事实，不是界面文案。

## 模型配置（设置页 → 模型）

提供商与模型可以在 Web UI 的设置页里增删改，并切换当前使用的组合，保存后**下一次对话请求即生效**，无需重启。

- 改动写入 `<配置目录>/models.json`（权限 0600，已在 `.gitignore` 中），**不回写 config.yaml**——因为 `api_key` 里的 `${VAR}` 在解析前就被展开，回写会把明文密钥固化进文件并丢掉全部注释。
- config.yaml 的 `providers:` 与 `model:` 段（如果写了）是初始值：同名条目由 models.json 完全覆盖；config.yaml 里**新增**的提供商仍会出现在列表中（标记「来自配置文件」），在界面上删除它会记一条删除坠碑，重启不会复活；从未在界面上改过的条目不写进 models.json，继续跟随配置文件。
- 每个模型条目可单独覆盖 `context_length` / `max_tokens` / `thinking` / `temperature`，留空则回退到 `model:` 段的全局值。
- **注意**：`${VAR}` 展开后的密钥一旦被写进 models.json 就固定下来，此后修改环境变量不再生效。
- `protocol` 只对 `openai_compat` 有意义：默认 `chat`（`/v1/chat/completions`），可改为 `responses`（`/v1/responses`）。**只有确认对方真的实现了 Responses API 才改**——同样是「OpenAI 兼容」，不代表有 `/v1/responses`。Responses 模式固定 `store: false`，把每轮输出项原样保存在会话里回放，不把对话状态放到提供商一侧；该模式暂不发送 `temperature`，因为推理模型普遍拒绝它。代价是会话文件会比 Chat 模式大（多存一份原始输出项，含加密推理）。
- 每个模型可以填单价（输入 / 输出 / 缓存读 / 缓存写，每百万 token，带币种），用量报告与月度预算据此把 token 折成金额。价格只存在 models.json 里——config.yaml 那份配置没有模型条目，也就没有价格；四项全留空表示不为这个模型定价，用量计入「未定价」。详见[用量与预算](usage.md)。

### 备用模型

设置页「模型」栏目可以在主模型下面添加一条按顺序尝试的备用链。只在瞬态故障时切换：限流（429）、服务端 5xx、请求超时与网络问题；配置错误（401/403/404）、内容拦截与普通 4xx 不切换，这些需要看到原文或修正请求本身。

备用链耗尽后仍走现有的失败收尾：交互轮次由 `FailureTranslator` 把失败演成一句角色化回复，原始错误只进会话注记（Web UI 可见、不进模型上下文）；后台轮次不转译，失败交给发起方。角色演绎关闭或没有插件接手时，维持原来的原样报错。

备用链存在 `models.json` 的 `fallbacks`，下一次请求即生效。`wen config models` 目前会保留它、但不提供编辑入口；增删与排序在 Web UI 里做。

### 模型路由（可选）

在设置页的「模型」中，备用链下方有两个独立选项。先选提供商，再选模型，每次选择自动保存到 `models.json`。选「跟随主模型」可清空该项。两个选项都留空时，所有请求沿用主模型和备用链。

| 选项 | 字段 | 优先处理的请求 |
|---|---|---|
| 辅助与摘要模型 | `helper` | 非交互的单次调用（如记忆提炼、按日时间线）、手动和自动会话压缩 |
| 后台轮次模型 | `background` | 无人值守的完整工具轮次，如心跳和定时任务 |

Web 与即时消息中的前台对话、交互时的失败转译都走主链。切换主模型会保留显式选择，即使选项恰好与主模型相同。两个字段都引用已有提供商，例如 `"helper": {"provider":"local","model":"small"}`。后台模型需要能调用工具。

遇到可重试的瞬态错误时，先回到主模型，再按备用链顺序尝试，重复目标只试一次。配置错误或流式内容已发出时停止切换。账本按各次请求实际使用的提供商和模型记录用量。

后台模型窗口较小时，只裁剪发给它的历史副本。自动压缩阈值仍按主模型窗口计算。裁剪时始终保留系统消息、固定摘要和当前轮的输入与工具交互。压缩时按每组完整请求估算用量，依次跳过窗口不足的辅助、主模型或备用模型。如果估算显示所有窗口都不足，仍尝试主链。

### 添加提供商

设置页的「新增提供商」先给一张预置列表：挑一家，接口地址、思考参数方言与常用模型就都填好了，你只需要补一个 API Key，表单里还给出了去哪儿领它的链接。挑不到的话，列表最后一项是「自定义」，走原来那套手工填写。`wen config` 的终端界面同样是这个流程。

预置只是**填表单的初值**，不是第三种配置来源：保存下来的就是一条普通的用户条目，此后与预置表再无关系——程序升级后表里多了个模型，你这条不会自己长出来，也不会被改回去。这是刻意的，理由与 config.yaml 和 models.json 那条覆盖规则一样：两处都能配的时候，「哪一份在生效」就成了一条必须记住的规则。

预置里同一家厂商如果国内与国际各有一套账号（智谱、Kimi、通义千问、MiniMax、硅基流动），会各出一条，国内那条名字里缀 `(CN)`。两边的密钥不通用，别拿国内的密钥去连国际站。

通义千问的预置用的是 `dashscope` 那两个通用域名。阿里云现在推荐按工作空间分配的专属域名（`{WorkspaceId}.{region}.maas.aliyuncs.com`），通用域名在 2026-09-30 之后不再加新功能，但仍可使用。专属域名里带着各人自己的工作空间 ID，做不成预置；要用的话，在这条提供商里把 Base URL 改成控制台给你的那个。

`Ollama` 那条指向本机，因此不要求密钥——凡是 `base_url` 指向 `localhost` / `127.0.0.1` 的提供商都不要求。它也刻意不带模型：装了哪些只有你自己的机器知道，先 `ollama pull`，再在这条提供商下把模型添上。它的思考参数方言是「不发送」：Ollama 给不支持思考的模型带上思考参数会直接报 400（`does not support thinking`），而支持思考的模型不带参数也会默认思考。你装的都是思考模型、又想调档位的话，把这条的方言改成「通用 reasoning_effort」。

预置里的模型 ID 是会过期的东西（各家下线旧模型相当频繁），发版时会随更新日志复核一遍；发现哪条调不通，在界面上把它改掉即可。

### 思考参数方言

OpenAI 兼容协议只统一了 messages / tools / stream 这一层，**思考相关的参数是各家的私有扩展**，互不兼容，所以要按提供商选一种「方言」。预置已经选好了，只有自定义提供商才需要自己挑：

| 方言 | 线上写法 | 接受的档位 |
|---|---|---|
| `deepseek` | `thinking:{enabled\|disabled}` + `reasoning_effort` | 五档全收 |
| `glm` | 同上 | `low` / `high` / `max` |
| `minimax` | `thinking:{adaptive}` + `reasoning_split`；用 `max_completion_tokens` | 没有档位，也关不掉（`off` 照开着发：M3.1-Flash 收到 `disabled` 会报 400） |
| `qwen` | `enable_thinking` 布尔 | 只有开关 |
| `kimi` | `reasoning_effort`；不发采样参数，用 `max_completion_tokens` | `low` / `high` / `max`（`off` 发成 `low`：K3 一代的思考关不掉） |
| `openai` | `reasoning_effort`；不发采样参数，用 `max_completion_tokens` | 六档全收（`off` 发成 `none`） |
| `gemini` | `reasoning_effort` | `low` / `medium` / `high` |
| `xai` | `reasoning_effort` | `low` / `medium` / `high` / `xhigh` |
| `effort` | `reasoning_effort` | 五档原样发出 |
| `none` | 不发送任何思考参数 | —— |

界面上那六档（`off` / `low` / `medium` / `high` / `xhigh` / `max`）取自 Anthropic，别家没一家全收。选到对方没有的一档时**向上取整**：取不低于所选档位的最低一档，没有更高的就取最高档——选了 `medium` 的人要的是「比 low 多想一点」，给他 low 是给少了。所以在 `glm` 方言下选 `medium` 实际发出的是 `high`，在 `gemini` 下选 `max` 实际发出的是 `high`。

有一处收敛救不了：`glm-5.3` 强制思考，把档位调到「关闭」它会直接报错。预置里给这个模型钉了 `high`，别去动它。

支持两种 API 模式：

| 模式 | 说明 |
|---|---|
| `openai_compat` | OpenAI 兼容协议（DeepSeek 等） |
| `anthropic` | Anthropic Messages API。思考档位映射为 `thinking:{type:"adaptive"}` + `output_config.effort`，并要求返回思考摘要（新一代模型默认不返回思考文本）；`off` 先发 `disabled`，模型不接受时按报错改用 `between_tools`（Sonnet 5.5），或退到最低档 `low`（Fable 5.1、Opus 5.5 这类思考常开的模型：在它们上面选「关闭」仍会思考并计费，只是想得最少），学到的写法在进程内记住；当前世代 Claude 模型不接受采样参数，故不发送 `temperature`，模型条目里的该项对 Anthropic 无效 |

Anthropic 模式下多一个**提示词缓存**开关（默认开启）：开启时把请求里不变的部分（工具、system、已有历史）标为可缓存，命中的部分按约十分之一的价格计费。代价是未命中时的写入要多付约四分之一，而缓存有效期只有几分钟——如果你的对话节奏比这更慢（比如通过 IM 断断续续地聊），关掉更省。OpenAI 兼容模式没有这个开关：DeepSeek 与 OpenAI 的缓存都是服务端自动维护的，命中与否只取决于请求前缀稳不稳定（见[上下文的组织](context.md)）。

Anthropic 模式只回传**本轮**的思考块，已经结束的轮次只保留正文与工具调用。新一代模型（Fable 5.1、Opus 5.5、Sonnet 5.5）只接受「之前的内容一字没改」的思考块，而本项目的历史在轮次之间是会变的：本轮状态块只拼在当轮输入上，心跳这类一次性输入事后剔除，日界线事后补上，还有压缩。原样回传上一轮的思考块就会整个请求 400，剥掉它们是官方给出的做法之一。代价是：Opus 4.5 起、Sonnet 4.6 起的模型默认会保留之前各轮的思考，现在看不到了；Haiku 4.5 与更早的模型本来就只保留最后一轮。本轮之内若前缀也变了（预算裁剪、工具列表在轮中变化），收到这个 400 时会剥掉全部思考块自动重发一次。

### 嵌入服务

嵌入（把文字变成向量）与聊天是两件事：Anthropic 没有嵌入模型，聊天走它的人仍可能用 OpenAI、Voyage 或本机的 Ollama 做嵌入，所以它是设置页「模型」栏目里**独立的一块**，不复用聊天提供商。目前只有[记忆的语义召回](plugins/memory.md)在用它。

**默认关闭，且必须显式启用。** 启用后，记忆的标题、摘要与正文开头，以及你每一句话，会发给你选的那家服务——这是个必须看得见的决定。想把记忆留在本机，选本机的 Ollama。

- **接口类型**：`openai_compat`（`POST {地址}/embeddings`，OpenAI、Voyage、硅基流动、智谱、通义千问等都是这个形状，地址填到 `/v1` 为止）；`ollama`（Ollama 原生的 `POST {地址}/api/embed`，地址填 `http://localhost:11434`，不带 `/v1`，要先 `ollama pull` 模型）。
- **快速填入**：下拉里挑一家，接口、地址与常用模型就填好了，只需补 API Key。预置同样只是填表单的初值，保存下来的是一条普通配置。预置里的地址与模型 ID 取自各家文档，还没有逐家用真实密钥验证过，调不通就在界面上改。中文建议选多语言模型，如 `bge-m3`。
- **维度**：可选，留空用模型默认值。只有支持降维的模型才认（OpenAI 的 3 代模型等）。改了模型或维度，已建好的记忆向量会在后台整体重建，不同模型的向量不能混用。
- **测试连接**：用一次真实的嵌入请求验证，并报出实际的向量维度。测的是表单上还没保存的内容，所以可以先测通再打开。
- **密钥**：和聊天提供商一样只在界面上显示掩码，留空表示沿用已保存的；**服务地址一旦改了就不再沿用**，要重新填，免得把旧密钥发给另一个主人。本机地址不要求密钥。
- **保存即生效**，不需要重启，也不需要重新启用记忆插件。
- 存在 `models.json` 的 `embedding` 段，权限与保存方式同聊天提供商（含明文密钥，不回写 config.yaml）。保存提供商不会动它。`wen config` 目前没有这一栏，在 Web UI 里改。

嵌入请求失败时，用到它的功能一律退回不用向量的做法，几分钟内不再请求；它是默认关闭的增强，不该成为对话的故障点。

### 语音服务（TTS 与 ASR）

语音合成（TTS，文字变语音）与语音识别（ASR，语音消息变文字）同样是设置页「模型」栏目里**独立的一块**，与聊天模型互不绑定。两块各自有 `enabled` 开关，**默认关闭、必须显式开启**：TTS 会把角色说出口的文字发给语音服务商，ASR 会把收到的语音音频发给识别服务商。输出格式固定为 MP3，不开放 opus/wav 编码，也不依赖 ffmpeg。

`models.json` 中的 `speech` 段形状如下（字段以 JSON 为准）。`tts.type` 可选 `openai_chat_audio`（本项目推荐的 OpenAI 接入方式）或 `openai_compat`（第三方/本地兼容端点）；`asr.type` 只支持 `openai_compat`，两者的下拉候选与服务端校验各自独立。示例给的是 OpenAI 官方当前可用组合：

```json
{
  "speech": {
    "tts": {
      "enabled": true,
      "type": "openai_chat_audio",
      "base_url": "https://api.openai.com/v1",
      "api_key": "…",
      "model": "gpt-audio-1.5",
      "voice": "alloy"
    },
    "asr": {
      "enabled": true,
      "type": "openai_compat",
      "base_url": "https://api.openai.com/v1",
      "api_key": "…",
      "model": "gpt-transcribe"
    }
  }
}
```

- **TTS 字段与通用约束**：必填 `type`、`base_url`、`model`、`voice`（音色名，以服务方文档为准；OpenAI 常用 alloy、marin 等）。`base_url` 末尾带不带 `/` 都可以，通常填到 `/v1` 为止，带 `Authorization: Bearer <key>`（本机无鉴权服务可不填 key）。单次口播上限 2000 字，合成音频上限 20 MB。原生语音气泡支持网页 UI 与 Telegram；`voice` 插件默认关闭，要一起打开才能用 `send_voice`。
- **`tts.type: "openai_chat_audio"`（本项目推荐的 OpenAI 接入方式）**：说明一下归因：OpenAI 官方退役表给 TTS 的官方替代是 Realtime API 的 `gpt-realtime-2.1-mini`（WebSocket 会话、输出 PCM 音频、官方提示不保证逐字一致）。为了非流式直接拿到 MP3、保住网页与 Telegram 原生语音气泡且不引入 ffmpeg 转码，本项目选用同样处于 GA 且不在退役名单里的 `gpt-audio-1.5`（Chat Completions 音频模型）作为推荐接入方式；这不是 OpenAI 官方指定的 TTS 替代模型。请求发到 `POST {base_url}/chat/completions`，非流式（`stream:false`、`store:false`），带 `modalities:["text","audio"]`、`audio:{voice, format:"mp3"}`，并附一条 system 指令要求逐字朗读原文、不增删改写也不回答问题（指令随进程语言走模型侧语言包）；从响应 `choices[0].message.audio.data` 解 base64 得到 MP3。`model` 默认填 `gpt-audio-1.5`，也可填服务方支持的其他音频输出模型。它是音频对话模型而非纯朗读模型，虽内置了严格逐字朗读指令，口播仍应保持简短自然（`voice` 插件的 `max_chars` 上限照常生效）。响应 `finish_reason` 非 `stop`（如 `length` 长度截断、`content_filter` 内容过滤）时**拒绝发送不完整音频、报错让插件降级为文字**（兼容服务省略 `finish_reason` 空串不拦）。只要响应 JSON 里带了实测 `usage`（含 `finish_reason` 异常、缺音频、音频为空或 Base64 损坏等失败响应），都会按 `helper` 入账，不虚构也不漏记（`provider` 记服务地址主机名、`model` 记实际模型名；金额按 `models.json` 里名称等于该主机名的提供商下对应模型单价折算，匹配不到计未定价，且音频 token 单价与文字不同、金额只是估算，精确控费用建议用 token 上限）。
- **`tts.type: "openai_compat"`（兼容端点）**：请求发到 `POST {base_url}/audio/speech`，请求体为 `{model, voice, input, response_format: "mp3"}`，返回纯 `audio/mpeg` 音频字节（无 token 用量回传、不虚构入账）。OpenAI 官方的 `tts-1`、`tts-1-hd`、`gpt-4o-mini-tts`（含日期快照）将于 **2027-01-06** 停服，OpenAI 官方 Key 请在设置页把接口类型切到 `openai_chat_audio`（切换时只会替换精确匹配的旧型号与 `gpt-4o-mini-tts-YYYY-MM-DD` 日期快照（如 `tts-1`、`gpt-4o-mini-tts-2025-12-15`），`tts-1-local`、`gpt-4o-mini-tts-custom` 这类第三方自定义模型名不会被改动；地址为空则补 `https://api.openai.com/v1`。同一次表单里来回切换接口类型会分别保留各自的未保存草稿，切回原类型会恢复原来的模型、地址、音色和已填密钥；保存或重新加载后草稿清空）；第三方或自建的兼容 `/audio/speech` 服务（如自带模型的本地服务）仍可继续用。
- **ASR 字段与接口**：必填 `base_url`、`model`，`voice` 不需要。请求以 multipart 发到 `POST {base_url}/audio/transcriptions`，文件字段 `file`（保留真实扩展名，如 `.oga`、`.ogg`、`.mp3`、`.webm`）、`model`、`response_format: "json"`，不传 `language` 让服务端自动识别语言。音频上限 25 MB。开启后 Telegram 的 `voice` 消息、Discord 的语音消息附件与 Slack 的语音 clip 会被转写；普通以文件形式上传的音频不受影响。
- **ASR 服务商兼容性与型号退役**：需要服务商兼容 OpenAI 的 `/audio/transcriptions`，返回带 `text` 字段、`response_format` 为 `json` 形状的 JSON。`response_format` 固定发 `json` 而不发 `verbose_json`：OpenAI 官方推荐的文件转写模型 `gpt-transcribe` 明确要求用 `json`（不支持 `verbose_json`），旧款 `gpt-4o-mini-transcribe` / `gpt-4o-transcribe` 同样只收 `json`。注意 `whisper-1`、`gpt-4o-transcribe`、`gpt-4o-mini-transcribe` 将于 **2027-02-26** 停服，OpenAI 官方建议改用 `gpt-transcribe`。ASR 返回里带 `usage`（兼容 `input_tokens`/`output_tokens`）就解析入账，不带也能正常转写。Telegram 原生语音通常是 ogg/opus（`file_path` 后缀 `.oga`），所选的 ASR 服务商必须支持该扩展名（`gpt-transcribe` 官方列表写的是 `ogg`，若服务商校验后缀拒绝 `.oga`，可换支持 `.oga` 的兼容服务）；Telegram 出站 MP3 直接交给 `sendVoice`，无需本地转码。
- **测试按钮**：TTS 测试用表单里未保存的参数合成一句示例（可填自定义试听文本，留空用内置示例），直接在页面上用播放器试听；ASR 测试让你选一个本地音频文件上传转写并显示返回的 `text`。两者都不看 `enabled` 开关、不改动已保存配置；密钥留空时按继承规则补已存密钥。TTS 试听属于测试调用，即使服务端返回了 `usage` 也不写入用量账本。
- **密钥继承**：与嵌入相同，界面只拿掩码，不回传明文 `api_key`。保存或测试时 `api_key` 留空，只有**对应子配置**（TTS 和 ASR 各自独立判断）的 `base_url` 没变才沿用已保存密钥。地址比较按解析后的 URL 判：scheme 与主机名忽略大小写、默认端口归一（`http:80` / `https:443`），**path 保持大小写敏感**并去尾部 `/`（`/TenantA` 与 `/tenanta` 算不同地址，不继承），query 与 fragment 不参与比较。换了地址必须重填，防止把旧密钥发给另一家。ASR 测试接口的非密钥字段始终以表单当前值为准，显式清空 `base_url` 会按空地址报 400 而不发请求。`models.json` 权限为 0600，保存聊天提供商整档（`PUT /api/models`）不会动 `speech`。
- **保存即生效**：闭包每次调用现读配置，保存后不用重启、不用重开 `voice` 或 IM 插件。
- **预算与用量入账**：TTS 与 ASR 调用前都先过月度预算闸门（被拦截时不发请求，返回预算上限提示）。TTS 的 `openai_compat`（`/audio/speech`）接口只返回 MP3 音频字节、没有 token 用量回传，因此不虚构 token 入账；`openai_chat_audio`（`/chat/completions`）与 ASR 一样，只要服务端返回了实测 `usage` 对象就按 `helper` 类型记入用量账本（即使音频因 `finish_reason` 截断/过滤、缺音频或 Base64 损坏而合成失败，返回的 `usage` 也照实入账），没返回 `usage` 则不记。语音合成的账本 `Origin` 沿用工具所在轮次的发起方（无发起方且非交互时记为 `internal`），ASR 的 `Origin` 由 `Manager.initCtxFor` 注入的通道插件名归属（如 `telegram_bot`，不会混成网页前台空串）。设置页的语音测试与模型试连、嵌入测试一样不额外入账。


## 用量账本与预算

提供商返回了用量的每次模型调用（含心跳、定时任务这类后台轮次）都会往 `<配置目录>/usage/` 追加一行，金额按 models.json 里填的单价估算；预算设置是 `<配置目录>/usage.json`，设置页 → 用量可以改，也可以手写（键名严格，拼错会报错而不是被忽略）。token 或金额任一过限即拦，默认只停后台任务、前台照常。账本是旁路数据：写不进去不会让服务起不来。严重时（启动时读不到本月历史）预算会暂时放行，等整月重扫成功才恢复拦截；运行中丢掉的那一笔只有运行中的服务能报告（网页与 IM 的状态、`GET /api/usage` 的 `budget.write_failed`），`wen usage` 与 `wen status` 从磁盘重算，发现不了这笔遗漏。细节见[用量与预算](usage.md)，那一页还有完整的字段说明与三处查看入口。
