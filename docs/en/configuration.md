# Configuration and models

[← Back to README](../../README.en.md)　·　[中文](../configuration.md)　·　English

## First run

A fresh install needs no config file. The first time you run `wen` without a usable model, a terminal wizard comes up first:

1. Pick a language. It is used for the interface, the prompts sent to the model and the runtime log.
2. Pick a model provider. The list is the same preset table as "Add provider" on the settings page (see [Adding a provider](#adding-a-provider) below), with "Custom" as the last entry.
3. Enter the API key and choose a model. Providers pointing at your own machine, such as Ollama, need no key.
4. The connection is tested once. If it fails you can fill it in again, pick another provider, or save it anyway.
5. Confirm the listen port. It defaults to 8080. If another program is using that port, the next free one is suggested instead.

Once you answer, the service starts. To switch models or add providers later, use the settings page or `wen config models`. To go through the wizard again, run `wen onboard`. It adds another provider and switches to it, leaving existing ones alone.

Each answer goes where that kind of setting already lives. No new file is introduced:

- The model goes into `<config dir>/models.json`, the same file the settings page and `wen config` edit.
- The port and language are written only when they **differ from the defaults** and the config directory has no `config.yaml` yet. In that case the wizard creates a `config.yaml` holding just those options. If both are left at their defaults, there is no config file at all.
- The wizard never rewrites an existing `config.yaml`.

When not running in a terminal (systemd, containers, `nohup`), there is nobody to ask. Without a configured model the program prints a hint and exits. For such deployments, run `wen onboard` once in a terminal first, or write the `model:` and `providers:` sections in `config.yaml` as shown below.

In two other cases the wizard does not start even in a terminal. The program reports an error instead, because the wizard cannot fix them:

- The current provider is defined in `config.yaml` but its `api_key` is empty. This almost always means the environment variable behind `${VAR}` is not set, and the error names the provider. The wizard could only add another provider and store a plaintext key in `models.json`.
- An instance using the same config directory is already running. Use `wen onboard` or the settings page instead, and the change takes effect at once through the running instance.

**The config directory** is `~/.wen/` by default. If the current directory contains a `config.yaml`, the current directory is used instead. With `-c`, the directory of the given file is the config directory. The model configuration, sessions, plugin state and access password all live there.

## config.yaml (optional)

You only need it to change the start-up settings below. Put it in the config directory and write just the options you are changing. The rest take their defaults. An existing full `config.yaml` keeps working as before.

| Option | Description |
|---|---|
| `lang` | Which language this service speaks: `zh` / `en`. Left empty it follows the system locale (see below) |
| `server.host` | The listen address, `127.0.0.1` by default. Set an access password before changing it to an external address (see [Deployment and access control](deployment.md)) |
| `server.port` | The listen port, `8080` by default. The `-p` command-line flag takes precedence |
| `server.trust_loopback` | Whether requests from loopback skip authentication, on by default. It **must** be turned off behind a reverse proxy (see [Deployment and access control](deployment.md)) |
| `model.provider` / `model.name` | The provider and model id to start with (the settings page's "Models" section takes over from here; see below). If they are omitted and `providers` has an entry named `deepseek`, it is selected, with the model `deepseek-flash` (the old default `deepseek-v4-flash` has been retired) |
| `model.temperature` | `0.7` by default. It has no effect while thinking is on |
| `model.max_tokens` | The output cap for one reply, `4096` by default |
| `model.thinking` | Thinking effort: `off` / `low` / `medium` / `high` / `xhigh` / `max`, `high` by default (the reasoning is shown as a collapsible block in the web UI) |
| `model.context_length` | The model's context window in tokens, 1000000 by default. Over budget, whole turns are trimmed starting from the oldest; once measured usage reaches 90% of it, the session is compacted into a summary |
| `providers.<name>` | The provider registry: `type` (`openai_compat` / `anthropic`), `base_url`, `api_key`, and optionally `thinking_dialect`, `protocol` and `prompt_cache` (see below) |
| `agent.system_prompt` | The system prompt, empty by default (at runtime a `[system environment]` block — OS, shell, working directory, locale — is injected in front of it) |
| `agent.max_turns` | The cap on tool-loop iterations within one request, `20` by default |
| `agent.workdir` | The working directory shared by the plugins and the environment block; empty means the process's current directory |
| `session.dir` | Where sessions are stored, `<config dir>/sessions` by default |

`model.temperature`, `max_tokens`, `thinking` and `context_length` are also the global defaults. A model entry without its own override falls back to them.

Values may contain `${VAR}`, which is replaced with the environment variable at load time. Deployments without a terminal, such as containers, can configure the model this way instead of using the wizard:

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

**Plugin toggles and settings are not in config.yaml.** They are maintained from the settings page and stored only in `<config dir>/plugins.state.json`. On a first run every plugin is enabled with the defaults it declares, except for these nineteen:

- `read_file` and `exec_command` — they can read any file and run any command. You want them when you are using this as an agent that does work for you; turn them on from the settings page, where it is a visible choice.
- `dual_persona` (without trigger phrases there is nothing to switch on), `weather` (it needs a city, and network access), `web_search` (search terms are sent to Tavily; the key is optional and leaving it empty still gets a free quota), `phone` (it needs feeds, and network access), `skills` (the skills directory is empty, so all it adds is two tools with nothing to do), `bookshelf` (the shelf is empty, so there is nothing to read), `album` (the album starts empty, so add photos before enabling it), `voice` (it needs a TTS service to work, and once on, spoken text is sent to a third-party speech provider).
- `qq_bot`, `wechat_bot`, `wecom_bot`, `dingtalk_bot`, `feishu_bot`, `lark_bot`, `telegram_bot`, `discord_bot`, `slack_bot` — they need credentials, or a code scanned, before they can do anything.

Everything else is on, **the whole roleplay group and `heartbeat` included** — out of the box it should be what this project actually is; see [Out of the box](plugins/README.md). Heartbeat being on means it spends quota on a fixed rhythm from the moment you install it; turn it off on the settings page if you do not want that. Each plugin's own data lives in `<config dir>/plugins/<plugin>/`.

(Early versions accepted a `plugins:` section in config.yaml. When something can be configured in two places, you have to remember a precedence rule to know which one is in effect — and since the settings page never writes back to the config file, what is written there slowly turns into a lie. That section no longer has any effect; the program says so once at start-up, and you can delete it.)

## Language

`lang:` decides which language **this service** speaks: the prompts and tool descriptions sent to the model, the plugins' status lines, the notes written into sessions, the runtime log, and the output of commands like `wen status` and `wen plugins`. It takes `zh` or `en`; left empty it follows the system locale, and falls back to Chinese when that cannot be read. A language name it does not recognise is treated as if you had left it empty rather than stopping the service. The start-up log and `wen status` each print a line saying which language is in use and whether it was configured or guessed.

If the language you pick in the setup wizard differs from the system locale, the wizard writes it into the `config.yaml` it creates. After that it can only be changed by editing that file — the settings page does not write this one, for the opposite reason to the model settings: `lang` has a single value that almost never changes, and the config file is never written back to (writing back would freeze the plaintext behind `${VAR}` into the file and lose every comment).

**The browser interface's language is a separate thing**, chosen at the top right of the settings page (`Follow browser / 中文 / English`) and stored only in that browser. One service may be open on a computer and a phone in two different languages, while `lang:` is shared — so the two are kept apart: one governs this web page, the other governs what is sent to the model and written to the log.

**Changing the language does not rewrite anything already stored.** Old compaction summaries, memory entries, agenda items and session notes stay in the language they were written in — they are a record of what happened, not interface copy.

## Models (settings page → Models)

Providers and models can be added, edited and removed on the settings page, and the combination in use switched there, with **the next request** picking up the change — no restart.

- Changes are written to `<config dir>/models.json` (mode 0600, already in `.gitignore`) and **never back to config.yaml** — `${VAR}` in an `api_key` is expanded before parsing, so writing back would freeze the plaintext key into the file and lose every comment.
- The `providers:` and `model:` sections of config.yaml, if you wrote them, are initial values: an entry of the same name is fully overridden by models.json, while a provider **newly added** to config.yaml still shows up in the list (marked "from the config file"). Deleting it in the UI records a tombstone, so it does not come back after a restart; an entry you have never touched in the UI is not written to models.json at all and keeps following the config file.
- Each model entry can override `context_length` / `max_tokens` / `thinking` / `temperature` on its own; left empty, the global values from the `model:` section apply.
- **Note**: once a key that came from `${VAR}` has been written into models.json it is fixed there, and changing the environment variable afterwards has no effect.
- Each model can carry prices (input / output / cache read / cache write, per million tokens, with a currency); the usage report and the monthly budget turn tokens into money with them. Prices live only in models.json — the config.yaml side has no model entries and therefore no prices; leaving all four empty means the model is not priced and its usage counts as unpriced. See [Usage and budget](usage.md).
- `protocol` only applies to `openai_compat`: `chat` (`/v1/chat/completions`) by default, or `responses` (`/v1/responses`). **Switch it only after confirming the service really implements the Responses API** — "OpenAI-compatible" does not imply `/v1/responses`. Responses mode always uses `store: false` and replays each turn's output items from the local session instead of leaving conversation state on the provider side; it does not send `temperature`, which reasoning models generally reject. The trade-off is larger session files: each turn keeps its raw output items, including encrypted reasoning.

### Backup models

On the settings page under Models you can add an ordered chain of backup models below the main model. It is used only for transient failures: rate limiting (429), provider 5xx, request timeouts and network problems. Configuration errors (401/403/404), content filters and ordinary 4xx do not switch — those need the original text seen or the request itself fixed.

When the chain is exhausted, the existing failure handling takes over: on interactive turns `FailureTranslator` turns the failure into a roleplay reply and the original error goes only into a session notice (visible in the web UI, never in the model context); background turns are not translated and report the failure to their initiator. With roleplay off, or when no plugin takes over, the original error is shown as before.

The chain lives in `models.json` as `fallbacks` and takes effect on the next request. `wen config models` preserves it but does not edit it; add, remove and reorder in the web UI.

### Model routing (optional)

Open Settings → Models and look below the backup chain. Choose a provider and then a model. Each change saves automatically to `models.json`. Select **Use primary model** to clear either choice. With both choices clear, all requests use the primary model and its backups.

| Setting | Field | Requests sent here first |
|---|---|---|
| Helper and summaries | `helper` | Non-interactive one-off calls such as memory extraction and daily timelines, plus manual and automatic session summaries |
| Background turns | `background` | Unattended turns with tools, including heartbeats and scheduled jobs |

Live web and messaging conversations and interactive failure translation always start on the primary chain. Switching the primary model preserves explicit choices, even if they match the primary model. Both fields reference existing providers, as in `"helper": {"provider":"local","model":"small"}`. Choose a background model that supports tools.

A transient failure sends the request back to the primary model and then its backups, skipping duplicates. Configuration errors and failures after streaming output stop the retry sequence. The ledger attributes each reported usage record to the provider and model that handled that attempt.

A smaller background window trims only the history sent with that request. The primary window still determines when to compact a session. Trimming preserves the system message, pinned summaries, and the current turn with its tool calls and results. For each summary request, Wen estimates the full input and skips any candidate whose window is too small. If every candidate appears too small, Wen still tries the primary chain.

### Adding a provider

"Add provider" on the settings page opens a list of presets first: pick one and the endpoint, thinking-parameter dialect and common models are all filled in — the only thing left is an API key, and the form links you to the page that issues it. If the vendor you want is not there, the last entry is "Custom" and takes you to the manual form as before. The `wen config` terminal interface follows the same flow.

A preset is only a **set of starting values for the form**, not a third source of configuration: what you save is an ordinary entry of your own, with no further connection to the preset table. A later release that adds a model to the table will not grow one in your entry, and will not change yours back. That is deliberate, for the same reason as the config.yaml / models.json override rule: as soon as two places can configure the same thing, "which one wins" becomes a rule you have to remember.

Where a vendor runs separate accounts inside and outside mainland China (Zhipu, Kimi, Qwen, MiniMax, SiliconFlow), the list carries both, and the China one has `(CN)` in its name. The keys are not interchangeable — a China key will not authenticate against the international host.

The Qwen presets use the two general `dashscope` domains. Alibaba Cloud now recommends workspace-specific domains (`{WorkspaceId}.{region}.maas.aliyuncs.com`). The general domains get no new features after 2026-09-30 but keep working. A workspace domain contains your own workspace ID, so it cannot be a preset. To use one, change the Base URL of that provider to the address your console shows.

The `Ollama` entry points at your own machine and therefore asks for no key; no provider whose `base_url` points at `localhost` / `127.0.0.1` does. It also deliberately ships without models: only your machine knows which ones you have. Run `ollama pull` first, then add the model under that provider. Its thinking-parameter dialect is "send nothing": Ollama answers a thinking parameter sent to a model without thinking support with a 400 (`does not support thinking`), while models that do support thinking think by default without one. If every model you have is a thinking model and you want to set the effort, change this entry's dialect to "generic reasoning_effort".

Model IDs in the presets do expire — vendors retire old models fairly often — so they are reviewed against the changelog at release time. If one stops working, edit it in the UI.

### Thinking-parameter dialects

The OpenAI-compatible protocol only standardises the messages / tools / stream layer. **Thinking parameters are each vendor's own extension** and are mutually incompatible, so a "dialect" is chosen per provider. Presets already pick one; only a custom provider needs you to choose:

| Dialect | On the wire | Levels accepted |
|---|---|---|
| `deepseek` | `thinking:{enabled\|disabled}` + `reasoning_effort` | all five |
| `glm` | same as above | `low` / `high` / `max` |
| `minimax` | `thinking:{adaptive}` + `reasoning_split`; uses `max_completion_tokens` | no levels, and thinking cannot be turned off (`off` is sent as on, because M3.1-Flash rejects `disabled` with a 400) |
| `qwen` | `enable_thinking` boolean | on/off only |
| `kimi` | `reasoning_effort`; no sampling parameters, uses `max_completion_tokens` | `low` / `high` / `max` (`off` is sent as `low`, because the K3 generation cannot turn thinking off) |
| `openai` | `reasoning_effort`; no sampling parameters, uses `max_completion_tokens` | all six (`off` is sent as `none`) |
| `gemini` | `reasoning_effort` | `low` / `medium` / `high` |
| `xai` | `reasoning_effort` | `low` / `medium` / `high` / `xhigh` |
| `effort` | `reasoning_effort` | all five, sent as-is |
| `none` | no thinking parameters sent | — |

The six levels in the UI (`off` / `low` / `medium` / `high` / `xhigh` / `max`) come from Anthropic, and no other vendor accepts all of them. When you pick a level the provider does not have, it is **rounded up**: the lowest level that is not below your choice, or the highest one available if there is none. Someone who picks `medium` wants "a bit more thought than low", and giving them low gives less than asked. So `medium` under the `glm` dialect goes out as `high`, and `max` under `gemini` goes out as `high`.

One case rounding cannot save: `glm-5.3` always thinks, and setting the level to "off" makes it fail outright. The preset pins `high` on that model — leave it alone.

Two API modes are supported:

| Mode | Description |
|---|---|
| `openai_compat` | The OpenAI-compatible protocol (DeepSeek and others) |
| `anthropic` | The Anthropic Messages API. Thinking effort maps to `thinking:{type:"adaptive"}` plus `output_config.effort`, with the thinking summary requested (newer models return no thinking text by default). `off` is sent as `disabled` first. If the model rejects it, the error decides the fallback: `between_tools` on Sonnet 5.5, or the lowest effort, `low`, on always-thinking models such as Fable 5.1 and Opus 5.5. On those models "off" still thinks and is still billed, just as little as possible. The working form is remembered for the rest of the process. current-generation Claude models do not accept sampling parameters, so `temperature` is not sent and that field of a model entry has no effect here |

Anthropic mode has one extra switch: **prompt caching** (on by default). With it on, the unchanging parts of a request (tools, system, the history so far) are marked cacheable, and whatever hits the cache is billed at roughly a tenth of the price. The cost is that a miss pays about a quarter extra for the write, and the cache only lives a few minutes — if your conversation moves more slowly than that (chatting on and off through an IM channel, say), turning it off is cheaper. OpenAI-compatible mode has no such switch: caching at DeepSeek and OpenAI is maintained server-side, and whether you hit it depends only on how stable your request prefix is (see [How the context is organized](context.md)).

Anthropic mode sends back thinking blocks from the **current** turn only. Finished turns keep their text and tool calls. Newer models (Fable 5.1, Opus 5.5, Sonnet 5.5) accept a thinking block only if everything before it is unchanged, and this project's history does change between turns: the per-turn status block is attached to that turn's input only, one-time inputs such as the heartbeat prompt are removed afterwards, day markers are added later, and there is compaction. Sending an earlier turn's thinking blocks back would make the whole request fail with a 400. Stripping them is one of the fixes the official docs give. The cost is that Opus 4.5 and later and Sonnet 4.6 and later, which keep earlier turns' thinking by default, no longer see it. Haiku 4.5 and earlier models only ever kept the last turn's thinking. If the prefix changes within the current turn too (budget trimming, or the tool list changing mid-turn), that 400 triggers one automatic retry with every thinking block stripped.

### Embedding service

Embedding (turning text into vectors) is a separate matter from chat: Anthropic has no embedding model, and someone who chats through it may still embed with OpenAI, Voyage or Ollama on their own machine. So it is its **own block** under Models in the settings page and does not reuse a chat provider. For now only [semantic recall in memory](plugins/memory.md) uses it.

**Off by default, and it has to be enabled explicitly.** Once on, the title, summary and opening of each memory, and every message you send, go to the service you chose — a decision that has to be visible. To keep memories on this machine, choose Ollama running locally.

- **Interface**: `openai_compat` (`POST {address}/embeddings`; OpenAI, Voyage, SiliconFlow, Zhipu, Qwen and others all take this shape, and the address stops at `/v1`); `ollama` (Ollama's native `POST {address}/api/embed`, with the address `http://localhost:11434` and no `/v1`; run `ollama pull` for the model first).
- **Quick fill**: pick a service from the dropdown and the interface, address and a common model are filled in, leaving only the API key. Like the chat presets, this is only a set of starting values for the form; what you save is an ordinary configuration. The addresses and model IDs in the presets come from each vendor's documentation and have not yet been verified one by one with real keys, so if one does not connect, change it in the UI. For Chinese, prefer a multilingual model such as `bge-m3`.
- **Dimensions**: optional; blank uses the model's default. Only models that support reducing dimensions honor it (OpenAI's third-generation models, for example). After changing the model or dimensions, the existing memory vectors are rebuilt in the background, since vectors from different models cannot be mixed.
- **Test connection**: makes one real embedding request and reports the actual vector dimensions. It tests what is in the form, saved or not, so you can confirm it works before turning it on.
- **Key**: like a chat provider's, shown only masked, and blank means "keep the saved one". **Once the service address changes the saved key is no longer reused** and has to be entered again, so an old key is never sent to a different owner. A local address needs no key.
- **Saving takes effect immediately**, with no restart and no need to re-enable the memory plugin.
- It lives in the `embedding` section of `models.json`, with the same permissions and handling as chat providers (plaintext key included, never written back to config.yaml). Saving providers does not touch it. `wen config` has no screen for it yet; use the web UI.

When an embedding request fails, whatever uses it falls back to the approach without vectors and stops asking for a few minutes; it is an enhancement that is off by default and must never become a failure point of the conversation.

### Speech services (TTS and ASR)

Text-to-speech (TTS, turning spoken lines into audio) and speech recognition (ASR, turning voice messages into text) also live in their **own block** under Models in the settings page, independent of the chat model. Each has its own `enabled` switch, **off by default and requiring an explicit opt-in**: TTS sends the lines the character speaks aloud to your speech provider, and ASR sends incoming voice audio to your recognition provider. Output is fixed to MP3, with no opus/wav option and no ffmpeg dependency.

The `speech` section in `models.json` has this shape (JSON keys are authoritative). `tts.type` can be `openai_chat_audio` (this project's recommended OpenAI setup) or `openai_compat` (third-party or self-hosted compatible endpoints); `asr.type` only accepts `openai_compat`. Dropdown options and server-side validation are separate for the two. The example below shows a currently supported OpenAI official setup:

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

- **TTS fields and shared limits**: `type`, `base_url`, `model` and `voice` are required (`voice` is the provider's voice name; OpenAI offers alloy, marin, etc.). Usually stop `base_url` at `/v1` (a trailing slash is trimmed), and requests carry `Authorization: Bearer <key>` when a key is set (local unauthenticated servers may leave it blank). Input is capped at 2000 characters and output audio at 20 MB. Native voice bubbles work on the web UI and Telegram; the `voice` plugin is off by default and must be enabled for `send_voice`.
- **`tts.type: "openai_chat_audio"` (this project's recommended OpenAI setup)**: to be clear about attribution, OpenAI's official deprecation table recommends the Realtime API model `gpt-realtime-2.1-mini` (a WebSocket session returning PCM audio that OpenAI notes may not match your text word for word). To get MP3 in a single non-streaming response without ffmpeg or format loss on Telegram native voice bubbles, this project uses `gpt-audio-1.5` (a GA Chat Completions audio model that is not on the retirement list) as its recommended setup rather than OpenAI's designated TTS replacement. It sends a non-streaming `POST {base_url}/chat/completions` request (`stream:false`, `store:false`) with `modalities:["text","audio"]`, `audio:{voice, format:"mp3"}`, and a system instruction telling the model to read the text verbatim without adding, omitting or answering anything (the instruction follows the process language from the model-side locale). It base64-decodes `choices[0].message.audio.data` into MP3. Use `model: "gpt-audio-1.5"` by default, or another audio-output model supported by your provider. This is a chat-audio model rather than a pure reader model: despite the strict verbatim instruction, keep spoken lines short and conversational (the `voice` plugin's `max_chars` limit still applies). If `finish_reason` is anything other than `stop` (such as `length` truncation or `content_filter`), the incomplete clip is **rejected** with an error so the plugin falls back to text (an omitted/empty `finish_reason` from a compatible provider is allowed). Whenever the response JSON carries real `usage` — including failures from an unexpected `finish_reason`, missing/empty audio or broken base64 — that usage is recorded as `helper` rather than lost (with the base URL host as `provider` and the model name as `model`; cost only matches a price entry under a provider in `models.json` whose name equals that host, and audio token rates differ from text rates so treat cost as an estimate and prefer token caps for exact budgeting).
- **`tts.type: "openai_compat"` (compatible endpoint)**: sends `POST {base_url}/audio/speech` with `{model, voice, input, response_format: "mp3"}` and receives raw `audio/mpeg` bytes (no token usage is returned or invented). OpenAI's own `tts-1`, `tts-1-hd` and `gpt-4o-mini-tts` (including dated snapshots) shut down on **2027-01-06**. With an official OpenAI key, switch the API type in Settings to `openai_chat_audio` (only exact retiring names and `gpt-4o-mini-tts-YYYY-MM-DD` dated snapshots such as `tts-1` or `gpt-4o-mini-tts-2025-12-15` are replaced with `gpt-audio-1.5`; custom names like `tts-1-local` or `gpt-4o-mini-tts-custom` are untouched. An empty base URL is filled with `https://api.openai.com/v1`). Within one form session, each API type keeps its own unsaved draft so switching back restores its previous model, URL, voice and entered key; drafts reset on save or reload. Third-party or self-hosted `/audio/speech`-compatible services with their own models can keep using `openai_compat`.
- **ASR fields and endpoint**: `base_url` and `model` are required (no `voice`). Requests are multipart `POST {base_url}/audio/transcriptions` with `file` (keeping its real extension such as `.oga`, `.ogg`, `.mp3` or `.webm`), `model` and `response_format: "json"`. `language` is omitted so the service detects the language automatically. Audio is capped at 25 MB. Once on, Telegram `voice` messages, Discord voice-message attachments and Slack voice clips are transcribed; ordinary audio uploaded as a file is untouched.
- **ASR provider compatibility and retiring models**: your provider needs OpenAI-compatible `/audio/transcriptions` returning JSON with a `text` field in `json` format. `response_format` is fixed to `json` rather than `verbose_json`: OpenAI's recommended file transcription model `gpt-transcribe` explicitly requires `json` (it does not support `verbose_json`), and the legacy `gpt-4o-mini-transcribe` / `gpt-4o-transcribe` models also only accept `json`. `whisper-1`, `gpt-4o-transcribe` and `gpt-4o-mini-transcribe` shut down on **2027-02-26**; use `gpt-transcribe` for official OpenAI. If the ASR response includes `usage` (`input_tokens`/`output_tokens` are supported) it is recorded, and its absence is fine. Telegram voice notes are usually ogg/opus (`.oga` in `file_path`), so your ASR provider must accept that extension (`gpt-transcribe` lists `ogg` in its official format table; if a provider rejects the `.oga` suffix, pick a compatible service that accepts it). Outbound Telegram MP3 goes straight to `sendVoice` with no local transcoding.
- **Test buttons**: the TTS test synthesizes a sample line with the unsaved form values (custom preview text or a built-in sample) and plays it right in the page. The ASR test takes a local audio file you pick and shows the returned `text`. Neither checks `enabled` nor changes saved settings; an empty API key field uses the inheritance rule below. TTS preview calls are treated as tests and are never written to the usage ledger even if the server returns `usage`.
- **Key inheritance**: like embedding, the UI only receives a mask, never the plaintext `api_key`. On save or test, a blank `api_key` reuses the saved one **only if the matching sub-configuration's** (`tts` and `asr` are checked independently) `base_url` is unchanged. Address equality compares parsed URLs: scheme and hostname case-insensitively, default ports normalized (`http:80` / `https:443`), and **case-sensitive paths** with trailing slashes trimmed (`/TenantA` and `/tenanta` differ and never share a key); query strings and fragments are ignored. Changing the address requires entering the key again so it is never sent to a different owner. Non-key fields in the ASR test request always come from the form's current values: clearing `base_url` explicitly returns 400 without making any request. `models.json` is written with mode 0600, and saving the whole chat-provider document (`PUT /api/models`) never touches `speech`.
- **Saving takes effect immediately**: closures re-read the configuration on every call, so no restart or plugin toggle is needed.
- **Budget and usage accounting**: both TTS and ASR pass through the monthly budget gate before calling out (blocked calls send no HTTP request and report the budget limit). TTS with `openai_compat` (`/audio/speech`) returns MP3 bytes only with no token usage, so no token usage is fabricated; `openai_chat_audio` (`/chat/completions`) and ASR record returned real `usage` as `helper` in the ledger whenever it is present — including failed TTS calls whose `usage` was returned alongside truncated/filtered output, missing audio or broken base64 — and record nothing when `usage` is absent. Speech synthesis ledger `Origin` follows the calling turn's origin (falling back to `internal` for non-interactive calls with no origin), while ASR `Origin` is the calling channel's plugin name injected by `Manager.initCtxFor` (such as `telegram_bot`, never mixed with a blank web-UI origin). Speech test buttons on the settings page are not billed into the ledger, matching model and embedding connection tests.

## Usage ledger and budget

Every model call the provider reports usage for — including background turns such as the heartbeat and scheduled jobs — appends a line to `<config dir>/usage/`, with amounts estimated from the prices entered in models.json. Budget settings live in `<config dir>/usage.json`; the form is under settings → Usage, and the file can also be written by hand (key names are strict, so a typo is an error rather than something ignored). Exceeding either the token or the cost limit blocks — background work by default, with the foreground continuing. The ledger is side data: failing to write it never keeps the service from starting. In the worse cases — startup could not read this month's history — the budget lets requests through until a full-month rescan succeeds; a write lost at runtime is reported only by the running service (the web and IM status output, and `budget.write_failed` from `GET /api/usage`), while `wen usage` and `wen status` recompute from disk and cannot see it. The details are in [Usage and budget](usage.md), which also has every field and the three places to look.
