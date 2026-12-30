<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-banner-dark.png">
    <img src="docs/assets/logo-banner-light.png" alt="Wen Agent" width="700">
  </picture>
</p>

<p align="center"><b>An AI character who lives a life of their own — and stays the same person while doing it.</b></p>

<p align="center"><a href="README.md">中文</a>　·　English</p>

An AI persona with a life of its own. Written in Go, deployed as a single binary; the idea comes from [project-sue-](https://github.com/lzh830913-wq/project-sue-) by Liu Zhehong (刘哲宏). It is not aiming at "good answers" but at two other things. **Aliveness** — the character has its own day and its own social circle, catches a cold now and then, keeps things it never said out loud, starts a conversation when you have been quiet for a while, and texts like a person in your chat apps. **A personality that stays put** — it is not warm one turn and distant the next; after the history is compacted, or in a brand-new session, it is still the same person. Every trait and every piece of state lives in a plugin you can see, toggle and configure, instead of being improvised by the model each turn.

The goal is **someone you can keep company with**, not a window that only exists while it is open. The core keeps only general mechanisms; every concrete capability is a plugin: an embedded web UI, long-term memory across sessions, local session storage, and nine chat channels — QQ, WeChat, WeCom, DingTalk, Feishu, Lark, Telegram, Discord and Slack. Turn the roleplay plugins off and it falls back to an ordinary get-things-done agent.

## Where the name comes from

"Wen" comes from Su Jingwen (苏静雯) — the first AI persona built and lived with under these ideas. Much of what is in this project (what a character should remember, what it should sound like when it speaks up after a few days of silence) became clear through that company. The project is named after the last character of her name so as not to forget her.

## Features

- **[Roleplay](docs/en/plugins/roleplay.md)** — **a character ships with it** (Wen, twenty-nine, a marketing planner in Shanghai): install it, start talking, and that is who answers, with nothing to configure; rewrite the sheet on the settings page if she is not what you wanted. The character sheet, sample lines and "about me" are injected as top-priority prompts; replies open with a 【】 block describing the scene, the action and the expression. A set of natural-expression rules suppresses the mechanical register Chinese LLM output tends to fall into, and time-consistency rules keep the season, the light outside and phrases like "last time" lined up with the real clock. The character may refuse in its own voice, and when a provider blocks a call the failure is translated into the character drifting off mid-sentence rather than a technical error dropped into the conversation
- **[A character with state](docs/en/plugins/life.md)** — presence, scenes, belongings, people, agenda, relationship, unspoken thoughts, body, mood, health, weather, lunar dates and festivals: each kept by its own plugin, surviving compaction and new sessions. It cooks only with what is actually in the fridge, mentions only friends who exist in its people book, plans two to four things for itself each day and goes and does them, keeps promises in a ledger with a due date and a settled state — and when it rains where the character lives, it really is raining there
- **[Solar terms and festivals](docs/en/plugins/life.md)** — the character knows today's lunar date and whether it is a solar term or a public festival, instead of guessing from the Gregorian calendar; days like Mid-Autumn and Qingming come up naturally, ordinary days do not. No configuration, no network, no model calls
- **[Two personas, outer and inner](docs/en/plugins/roleplay.md)** — switched by trigger phrases. The inner persona's conversations and memories are completely invisible to the outer one: not just the contents, but the counts and titles too. The two sides can each own a chat channel — say the phrase on QQ and the side that takes over answers you on WeChat
- **[Memory that remembers, and forgets](docs/en/plugins/memory.md)** — a cross-session store of facts whose index is injected every turn, with relevant entries surfacing on their own when you touch on them, and, with an embedding service enabled, even when you put it differently; distilled periodically during a conversation and once more before the history is compacted; a new conclusion that contradicts an old memory revises it in place; each day's conversation is folded into a one-line timeline the next day; gradual forgetting is available. The raw conversations stay searchable by keyword and date through [history search](docs/en/plugins/memory.md), archives of pre-compaction transcripts included
- **[It speaks first — and knows when not to](docs/en/plugins/background.md)** — a heartbeat wakes the model up on the most recently active session, and the character sets the timing of its next opening itself: closer when the conversation is lively, paused until morning when you say you are going to bed. Things like rain that has just started become a reason to speak. Scheduled tasks can be created mid-conversation and run in the background, writing their results back into the session
- **[Remote channels](docs/en/plugins/im.md)** — QQ, WeChat, WeCom, DingTalk, Feishu, Lark, Telegram, Discord and Slack, each mapping a remote user to an ordinary session, with `/new` `/status` `/compact` `/help` and remote confirmation of dangerous operations; with the `reaction` plugin it can also react to your message with an emoji on Telegram, Discord, Slack, Feishu and Lark (QQ, WeChat, WeCom and DingTalk are not supported yet), and replies produced by background turns are pushed to the remote side
- **[Photo album and keepsakes](docs/en/plugins/life.md)** — the character shares photos from a local album when they fit and can keep photos you send; collected photos follow persona visibility domains, with optional background auto-captions (off by default)
- **[Images, files and voice](docs/en/plugins/im.md)** — all nine channels receive images and files in direct messages: images go to the model, files land in the session attachment directory for `read_file`; with the `media` plugin the model can also send images and files back into the chat, from chat channels and from background turns such as heartbeat and scheduled tasks alike, with images kept in the conversation and web UI (QQ cannot send files yet). QQ, WeCom, DingTalk and WeChat understand voice through the platform's own transcription, at no extra cost; with speech recognition (ASR) enabled, voice messages on Telegram, Discord and Slack can also be transcribed, and with the `voice` plugin and speech synthesis (TTS) configured the character can reply with voice (native voice bubbles on the web UI and Telegram)
- **[Plugin architecture](docs/en/architecture.md)** — a small core (agent loop / session / server / llm) plus plugins; forty-three built-in plugins grouped by function, toggled and configured from the settings page, effective immediately; the plugin list can be searched by name and filtered by status, plugins that failed to start are counted on the Plugins tab, and closing a configuration with unsaved changes asks first. The core knows only general mechanisms — it has never heard of "memory", "persona" or "mood"
- **[Configurable models](docs/en/configuration.md)** — providers and models are added, edited and switched from the settings page and take effect on the next request; adding a provider starts from a list of presets (DeepSeek, Zhipu, Kimi, Qwen, Doubao, MiniMax, SiliconFlow, OpenAI, Anthropic, Gemini, xAI, OpenRouter, Ollama, with separate China and international entries) that fills in the endpoint and the common models, leaving only an API key to add; OpenAI-compatible and Anthropic Messages API are both supported, with an optional Responses API for better reasoning-model support and a fallback chain that takes over when the primary model hits a transient failure
- **[A human in the loop for commands](docs/en/plugins/tools.md)** — `exec_command` intercepts before execution and asks you; the most destructive commands are refused outright. No path sandbox that could be trivially bypassed
- **[Usage and budget](docs/en/usage.md)** — every model call whose provider reports usage appends a line to the ledger, background turns such as the heartbeat and scheduled jobs included; tokens turn into money using the prices you enter, and the settings page shows a calendar-month report of requests, tokens, cache hits and estimated cost. An optional monthly token or cost limit, by default pausing background work only
- **[It can search the web on its own](docs/en/plugins/tools.md)** — with the `web_search` plugin enabled the character can actively search the web and bring back a few summaries; the Tavily API key is optional, with a tighter free tier when left empty and a higher quota when filled in. Search terms are sent to Tavily, which is why the plugin is off by default. On a direct connection `fetch_url` reaches only the public internet, refusing loopback, private networks and cloud metadata addresses; behind an HTTP proxy the target is resolved by the proxy and this layer cannot verify it, so the proxy's egress must be restricted separately
- **Web UI** — a single-page chat interface embedded with `go:embed`, SSE streaming, visible thinking and tool calls, and images and files sent alongside a message; background activity shows up in the session in real time; the Character state section of the settings page lists memories, plans, relationships, mood, health, presence, weather, people, belongings, scenes, body state, bookshelf, growth, phone, album, writing style and the diary per persona, and a wrong entry can be changed, deleted or added directly, with a strip at the top of the chat showing the current moment; a "Her day" button sits at the top of the chat, and the Her day section of the settings page looks back at one day of the character's records with a seven-day strip, marks on days with records and filtering by source; an empty chat offers three suggested openers and a shortcut to character settings; when the character starts talking on its own, the session and browser tab title show the unread count, and with the setting on the page can raise a desktop notification while it is in the background; when the connection drops the page says it is reconnecting, and failed actions explain why; dialogs keep focus inside and return it when closed, icon buttons carry screen-reader names, and the page follows the system's reduced-motion setting
- **[It updates itself](docs/en/plugins/self-update.md)** — checks GitHub for a new release once a day; one click on the settings page downloads, verifies (SHA256), test-runs, replaces and restarts. No package manager needed on Windows, macOS or Linux. It only checks — installing is always your click
- **Session management** — one JSONL file per session (a meta line followed by one line per message); history survives restarts
- **No config file to write** — on first run a wizard asks which provider and model to use, and everything else takes its default. You only need a `config.yaml` when you want to change start-up settings such as the port or the language

## Quick start

Prebuilt binaries are on the [Releases](https://github.com/lprensoft/wen-agent/releases) page (windows / linux / darwin × amd64 / arm64, with SHA256). The one tagged `dev` is a rolling prerelease whose version reads like `v0.6.0-3-gxxxxxxx` — "the 3rd commit after the last stable release". Or build it yourself:

```bash
# 1. Run (or go build -o wen ./cmd/wen and run ./wen)
go run ./cmd/wen

# 2. The first run opens a wizard: pick a model provider, enter the API key,
#    choose a model. It tests the connection, and picks another port if 8080 is taken

# 3. Open your browser
# http://127.0.0.1:8080
```

The wizard's providers come from a preset list with the endpoint, thinking-parameter dialect and common models already filled in, so all you add is an API key. To switch models or add providers later, use the settings page or `wen config models`. To go through the wizard again, run `wen onboard`.

There is nothing to configure first: twenty-four of the forty-three plugins are on by default — the character, memory, agenda, mood and heartbeat among them — so the other side is someone with a personality, a life, and the habit of speaking first. The nineteen that are off either need something filled in (trigger phrases, a city, bot credentials, books on the shelf, album photos, feeds, speech services), send content to a third party (`web_search` sends search terms to Tavily), or carry too much power: `read_file` can read any file and `exec_command` can run any command, which is what you want when you are using this as an agent that does work for you. Turn those on from the settings page.

The browser interface's language is chosen at the top right of the settings page. **The prompts sent to the model, the log and the command-line output follow `lang:` in config.yaml**, which falls back to the system locale when unset. If you pick a language in the wizard that differs from the system locale, the wizard writes it into `config.yaml` for you (see [Configuration and models](docs/en/configuration.md#language)).

The config directory is `~/.wen/` by default. It holds the model configuration, the sessions and the plugin state. If the current directory contains a `config.yaml`, the current directory is used instead, and `-c` points somewhere else entirely.

```bash
wen -c /path/to/config.yaml -p 9000   # explicit config and port
```

If the machine is already managed by Docker, see [Docker deployment](docs/en/docker.md).

The main commands (see [CLI](docs/en/cli.md) for the full list):

```
wen                        start the server (same as wen serve); runs the wizard first if no model is set up
wen onboard                run the setup wizard again
wen config [section]       guided configuration (sections: plugins / models / server)
wen export [-o file]       back up the configuration directory
wen import <backup file>   restore a backup into an empty directory
wen status                 print the current configuration and runtime state
wen doctor                 diagnose the configuration, model, directories, logs, port and plugins
wen eval <script.json>     replay a scripted conversation, report style and consistency
wen update [--check] [-y]  check for and install a new version
```

## Configuration

A fresh install needs no config file at all. The wizard writes the model into `<config dir>/models.json`, and everything else uses defaults. Only when you want to change start-up settings such as the port, listen address, language or working directory do you put a `config.yaml` in the config directory, containing just the options you are changing. Each option is described in [Configuration and models](docs/en/configuration.md). An existing `config.yaml` keeps working as before.

**Plugin toggles and settings are not in config.yaml.** They are maintained from the settings page (or `wen config plugins` on a remote machine) and stored only in `<config dir>/plugins.state.json`; each plugin's own data lives in `<config dir>/plugins/<plugin>/`.

Before deploying to a remote server, read [Deployment and access control](docs/en/deployment.md). The web UI listens on `127.0.0.1` only by default. `exec_command` and `read_file` are off by default, but once you turn them on from the settings page, unauthorized access means more than someone reading your chat logs — those two run any command and read any file.

## Plugins

Forty-three built-in plugins, grouped by function, all toggleable and configurable from the settings page. Per-plugin documentation and settings are in the [plugin overview](docs/en/plugins/README.md).

| Group | Plugins |
|---|---|
| [Basic tools](docs/en/plugins/tools.md) | `read_file` `media` `web_fetch` `web_search` `exec_command` |
| [Memory and search](docs/en/plugins/memory.md) | `memory` `session_search` `skills` |
| [Roleplay](docs/en/plugins/roleplay.md) | `roleplay` `dual_persona` `growth` |
| [The character's life](docs/en/plugins/life.md) | `scene` `weather` `festival` `belongings` `people` `agenda` `life_event` `relationship` `unspoken` `bookshelf` `phone` `album` `voice` `body_sense` `mood` `health` `presence` `style_watch` |
| [Background work](docs/en/plugins/background.md) | `heartbeat` `scheduler` |
| [Chat channels](docs/en/plugins/im.md) | `qq_bot` `wechat_bot` `wecom_bot` `dingtalk_bot` `feishu_bot` `lark_bot` `telegram_bot` `discord_bot` `slack_bot` `reaction` |
| [Maintenance](docs/en/plugins/self-update.md) | `self_update` |
| [External bundles](docs/en/plugins/external.md) | `bundles` |

## Documentation

- [CLI](docs/en/cli.md) — the subcommands, and how to change plugin settings on a headless machine
- [Configuration and models](docs/en/configuration.md) — the setup wizard, every option in config.yaml, and provider/model management
- [Usage and budget](docs/en/usage.md) — what the ledger records, how prices become amounts, and who gets blocked at the limit
- [Plugin overview](docs/en/plugins/README.md) — what each of the forty-three plugins does, with its settings, and which are on out of the box
- [Deployment and access control](docs/en/deployment.md) — the authentication model, a start/stop script, and systemd
- [Docker deployment](docs/en/docker.md) — building the image, compose variables, data volumes and upgrades
- [Backup and restore](docs/en/backup.md) — what `wen export` / `wen import` include, and their safety boundaries
- [Replay evaluation (wen eval)](docs/en/evaluation.md) — turning "does the character feel better after that prompt change?" into a repeatable script, and letting the character live through several days before you judge whether it is still the same person
- [How the context is organized](docs/en/context.md) — what one request is made of, and why the current time is not in the system message
- [HTTP API](docs/en/http-api.md) — the endpoints shared by the web UI and any external program
- [Project layout and writing plugins](docs/en/architecture.md) — a tour of the tree, the `Plugin` interface and its optional companions, and visibility scopes

## Development

```bash
go build ./...   # build
go test ./...    # test
go vet ./...     # vet
```

## License

Released under the [MIT License](LICENSE).
