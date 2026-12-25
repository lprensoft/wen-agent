# Project layout and writing plugins

[← Back to README](../../README.en.md)　·　[中文](../architecture.md)　·　English

## Project layout

```
cmd/wen/                 entry point (registers the built-in plugins, wires the layers together)
internal/config/         config loading (YAML plus ${VAR} substitution from the environment)
internal/llm/            the Provider interface plus the OpenAI-compatible (Chat / Responses) and Anthropic implementations
internal/modelcfg/       model and provider configuration (the models.json overlay, hot switching)
internal/agent/          the agent loop (tool calls / thinking / compaction / context budget)
internal/usage/          the usage ledger (daily shards) and the monthly budget decision, dated by local calendar
internal/backup/         packing and restoring the configuration directory (wen export / wen import)
internal/plugin/         the plugin protocol (Plugin / Tool / Configurable / observers / visibility
                         scopes / dependencies) plus Manager (toggles and aggregation)
internal/plugin/builtin/ the built-in plugins (registration order lives in builtinPlugins in
                         cmd/wen/main.go)
internal/agentplugin/    the Agent Plugins 1.0 client (reads external bundles, skills and MCP declarations)
internal/imbot/          the shared skeleton for chat channels (dispatch / commands / session
                         binding / confirmation proxy / channel routing)
internal/atomicfile/     "write a temp file, then rename": a crash never leaves half a file, and
                         renames retry past a brief lock on Windows
internal/clock/          a replaceable "what time is it": carried by the context; the evaluator
                         advances it
internal/cue/            the "reason to speak" board: producers post events, the heartbeat takes by readable domain
                         them before it opens its mouth
internal/availability/   the "busy" board: the agenda writes while an activity is under way, the
                         heartbeat and the chat channels read
internal/stylecheck/     assistant-speak rules plus the length / sentence-count / narration-share
                         metrics; pure functions, shared by style_watch and wen eval
internal/mdtext/         markdown segmentation and conversion to plain text, shared by every
                         channel's format fallback
internal/textclip/       budget-aware truncation of plugin-injected text, shared by every plugin
internal/statustext/     the wording of status output, shared by every channel's /status
internal/i18n/           the UI locale pack (Chinese source text lives in code, other languages are looked up)
internal/prompt/         the locale pack for model-side prompts and tool text
internal/oslocale/       the operating system's locale setting
internal/pathsafe/       path containment checks (symbolic links and directory junctions)
internal/skillroots/     the process-wide registry of skill directories (user skills and bundle skills share one list)
internal/runlock/        the run right for a config directory (wen.runlock, an exclusive lock) and
                         the instance record (wen.lock) that wen config uses to decide online vs offline
internal/updater/        self-update: find releases, download and verify, replace the executable,
                         restart (each platform its own way)
internal/session/        JSONL session storage
internal/server/         HTTP API + SSE + the embedded web UI
internal/version/        the single source of the version number (UI, /status, the start-up log
                         and the exe's properties all read it)
tools/                   build-time generators: genicon (favicon), genwinres (Windows version resource)
```

Each built-in plugin is described in the [plugin overview](plugins/README.md).

## Writing a plugin

Implement the `Plugin` interface from `internal/plugin` (`Name` / `Description` / `Init` / `SystemPrompt` / `Tools`) and register it in `buildPlugins` in `cmd/wen/main.go`. The conventions: prompts and descriptions are written in Chinese and then read through `prompt.T(lang, "key", chinese)` (see [Configuration and models](configuration.md#language); Chinese never goes into a locale pack — it is both the source language and the fallback), describe the capability only, and carry no identity information; returning an empty string from `SystemPrompt()` injects nothing; a plugin name may contain only lowercase letters, digits and underscores (it is used to build a persistence directory).

The optional interfaces cost nothing if you do not implement them:

- `Configurable` (`ConfigFields()`) — declares config fields, from which the settings page generates a form and which it persists. Field types are `int` / `bool` / `string` / `select` / `text` (multi-line, rendered as a textarea).
- `CompactObserver` (`OnCompact()`) — notified **before** a session's history is replaced by a summary, which is the moment to archive or distil. The note you return is appended to the summary, so it lands only in that session's history. The event is broadcast to every subscriber (`memory` and `session_search` both take it and do their own thing); returning an error is only logged and never blocks compaction. When the history carries visibility tags it is grouped by tag, one event per group.
- `CompactPrompter` (`CompactPrompt()`) — adds a requirement to the prompt that generates a compaction summary (`roleplay` uses it to keep the relationship state, emotional direction and unfinished threads). Same contract as `SystemPrompt`: cheap, side-effect free, no model call; called once per visibility-scope group during a scoped compaction.
- `ScopeDecider` (`DecideScope()`) and `TurnPrompter` (`TurnPrompt()`) — see "Visibility scopes" below.
- Operation confirmation: take the confirmation channel with `plugin.ConfirmerFrom(ctx)` and ask once before doing something irreversible. A second return value of false means there is no interactive user right now — **do not read it as consent**; the same goes for an error. Not getting an answer is not permission.
- `Dependent` (`Requires()`) — declares plugins that must be enabled alongside it. Enabling is refused while a dependency is unmet (the toggle is greyed out in the UI), and a plugin cannot be turned off while something that depends on it is still on.
- `Conflicting` (`Conflicts()`) — declares plugins whose capabilities work against each other. It warns but does not block.
- `Stoppable` (`Stop()`) — stops whatever background activity the plugin started. Called in three places: on disable, on re-`Init` with new settings, and on process exit. Do cancellation and a bounded wait only; never wait for a whole conversation turn to finish. A plugin that starts goroutines must implement it, and must make `Init` re-entrant.
- `TurnObserver` (`OnTurnEnd()`) — observes the end of each turn. It is broadcast on the synchronous wind-down path, so implementations must return quickly and do anything slow in their own goroutine.
- `StatusReporter` (`StatusLines()`) — contributes one line of runtime state to the status command. Same contract as `SystemPrompt`: cheap and side-effect free.
- `StateReporter` (`State(q)`) — contributes a read-only snapshot to the web UI's Character state page (memory index, today's plan, presence, ...). The core collects, groups and caps it without interpreting anything; sections are per visible domain, and the UI collapses the other personas' domains. A section can set `Pinned` (its summary goes into the strip at the top of the chat), `Collapsed` (closed by default) and `Global` (like the heartbeat: shown under every persona), with `PinnedOrder` deciding the order; `Manager.State(lang, pinnedOnly)` keeps only pinned sections. Same contract as `StatusLines` (cheap, side-effect free), plus read-only, no model calls, no disk writes, and the content never enters the model context.
- `StateEditor` (`EditState(req)`) — the write side of the state page (optional). A plugin attaches `Edits` to rows or sections from `State()` (an operation, a static translated button label, typed fields and an optional confirmation sentence) plus a row identity in `ID`; `Manager.EditState` hands the submitted {domain, section, row, operation, values} straight back to the plugin, which accepts only domains that really exist on disk, matches the row against its own data, and writes through its own store API. Pinned queries strip edit metadata and row identities, and edit fields count towards the section byte caps; errors come back in the request language for the person at the panel and never enter the model context or the session log.
- `DayTimelineReporter` (`DayEvents(q)`) — contributes one day's entries to the web UI's Her day page. `Manager.DayTimeline(lang, date)` asks only enabled plugins, sorts by time, and enforces entry and byte caps; entries without a time (such as the settled diary) come first, and the UI expands only the current visible domain, folding the rest. Same contract as `StateReporter` (read-only, no model calls, no disk writes, its own locking, never enters the model context); an entry with a `Ref` can jump to that row on the Character state page for editing.
- `DayReporter` (`DayFacts(date)`) — adds one objective fact about a given day (the weather and festival plugins answer what the weather, festival or solar term was that day). Whoever wants the aggregate reads it through `InitContext.DayFacts` — that is how the daily journal gets its heading. Same cheap, side-effect-free contract; return nil when you have nothing to say rather than making something up.
- `BackgroundWorker` (`NextBackgroundAt()` / `RunBackground()`) — declares that the plugin does time-driven background work and can be driven synchronously from outside. Production still runs the same logic from the plugin's own loop; under `ManualTime` the evaluation advances a virtual clock and calls it at each due instant, and the plugin starts no goroutines of its own. `RunBackground` must propagate `plugin.ErrTurnNotStarted` (a turn not started because of a budget or limit).
- `TurnSettler` (`Settle()`) — performs the work registered during `OnTurnEnd` after the turn has fully returned (planning, reflection, memory extraction). Production still starts a goroutine; under `ManualTime` the evaluation settles synchronously, in a topological order derived from each plugin's `Requires` (for example `growth` requires `memory`, so memory settles first and the reflection sees yesterday's timeline). Manual pending work must not count against a WaitGroup, and `Stop` must still return promptly.
- `BackgroundObserver` (`ObserveBackground()`) — called by the evaluation before each timeline advance under `ManualTime`, so a plugin can record external state (the heartbeat uses it to remember the grace period after a busy spell). It only updates observations: it schedules nothing and starts no turns, while `NextBackgroundAt` stays side-effect free.
- `Actionable` (`Actions()` / `StartAction()` / `ActionState()`) — declares a flow that can be triggered from the settings page (binding by QR code, say), whose state carries explanatory text and an optional PNG. `StartAction` must return immediately, with any long flow in the background under its own timeout.
- `Categorized` (`Category()`) — declares a functional group (basic tools / memory and search / roleplay / background work / chat channels / maintenance), which the settings page uses to arrange its sections. It affects presentation only, never registration order.
- `FailureTranslator` (`TranslateFailure()`) — a chance to turn a failed turn into an ordinary-looking reply (`roleplay` uses it to play a blocked response as the character drifting off). Single owner, asked in reverse registration order, attempted only on turns with a human present; the translated text is stored as a normal assistant message and the original error goes into a session notice. Configuration errors (`llm.IsConfigError`) must be let through verbatim.
- `NoticeObserver` (`OnNotice()`) — broadcast after a session notice has been written and delivered to the web UI (chat channels use it to push what background work did to the bound user). The event carries the already-truncated stored text.

A few pieces of shared infrastructure sit between plugins, and the core knows about none of them: `internal/imbot` (the chat-channel skeleton, below); `internal/cue` (the "reason to speak" board — producers post **events** rather than state, idempotent per (Source, Key) and always with an expiry; each reason may carry a visible domain, and the heartbeat takes only those the target turn can read after scoping, leaving the rest queued. Memory only: the authority on the detected state is the producer's own persistence); and `internal/availability` (the "busy" board — state rather than events, one record per writer, not cleared by reads and expiring on its own deadline; the agenda writes while an activity is under way, and the heartbeat and the chat channels use it to push the next beat back or to hold an inbound message. Memory only as well; after a restart the agenda rebuilds it from the day's plan). `internal/skillroots` puts skills written by the user and skills inside external bundles into one list; `internal/clock` makes "what time is it" travel with the context — timestamps, day boundaries and decay read it, the default is the system clock, and the evaluator swaps in a timeline it advances itself, while elapsed durations still use real time.

`InitContext` supplies the runtime environment: `Workdir` (the working directory); `StateDir` (the plugin's own persistence directory, `<config dir>/plugins/<plugin>/`, which may not exist yet); `Sessions` (a narrow read-only query over sessions: the most recently active one, whether a given session still exists); `SessionDir` (the session directory, given only to plugins that must read session bodies or their attachments, such as search, archival or saving photos); `Complete` / `CompleteImages` (a one-off text or image-and-text call without tools or session writes. Interactive calls, including failure translation, use the primary chain. Non-interactive calls try `helper` first and use the primary chain if it is unset or encounters a retryable transient error; `CompleteImages` sends images with the request, so plugins must gate it behind an explicit user opt-in); `RunTurn` / `RunTurnImages` / `RunTurnMedia` / `NewSession` / `Compact` (run a full turn as the plugin, run one with images, run one with images and files, create a session, compact a history); `Status` (a snapshot of the model configuration and session usage); `DayFacts` (ask what there is to say about a given day, aggregating every plugin's answer); `Embed` / `EmbedModel` (turn a batch of texts into vectors, and read the current vector identity; the service is enabled explicitly by the user in the settings page and is off by default, `Embed` returns `ErrEmbedUnavailable` while it is off so a plugin degrades silently, and a plugin must store the vectors together with `Model` — vectors of different identities cannot be compared); `Notice` (leave a line in a session for the human only); `Lang` (this process's language, which a plugin stores in `Init` and thereafter uses for its prompts, tool descriptions, status lines and log output); `Clock` (the process's "now"; nil means system time); and `ManualTime` (when true, time is advanced from outside and the plugin must not start its own timers — background work is driven explicitly through `BackgroundWorker` / `TurnSettler`). Anything but `Workdir` being empty or nil means it is unavailable right now, and the plugin should refuse to start or degrade rather than falling back to writing in the process's current directory. Every call to `Complete`, `CompleteImages` and `RunTurn` costs a real model request, so keep them on low-frequency paths.

`RunTurn`, `RunTurnImages` and `Notice` are wrapped by the Manager so that the originating plugin is recorded automatically; a plugin cannot pass itself off as the foreground. `RunTurn` returns `ErrSessionBusy` immediately rather than queueing when the session is busy — background tasks piling up on a lock only produce a barrage the instant it is released. What `Notice` writes is stored and shown in the UI in real time, but never enters the model context and never enters a compaction summary: background work finishes after the turn has wound down, when the event stream is already closed, and its result would otherwise only reach the log.

To write another chat channel, note that everything channel-independent (inbound dispatch and deduplication, the command set, per-user serialization, session binding, the confirmation proxy, channel routing) lives in `internal/imbot`. A plugin only implements `imbot.Sender` (send a piece of text to a user) and normalizes inbound messages into `imbot.Message` (images in `Images`, ordinary files in `Files`; the session layer stores them, persists only a relative reference, and adds a path note against the current session directory each time the context is assembled). To send media to the other side during a conversation, also implement the optional `imbot.ImageSender` / `imbot.FileSender`: the `send_image` / `send_file` tools go through `imbot.SendTurnImage` / `imbot.SendTurnFile`, whose outlet follows this turn's text — a foreground IM turn uses the originating channel (or the one the router names), background turns such as heartbeats and scheduled tasks push to the users bound to the session, and a web UI turn has no external exit; if delivery fails they report an error instead of falling back. Images are also recorded into the session by the core (`StoredMessage.Media`, shown in the UI only and never in the model context), so the web UI can show the photos she sent.

### Visibility scopes

Messages within one session can be partitioned so that some of them are invisible to some turns. What a tag *means* is entirely up to the plugin; the core does exactly three things — tag messages, filter history by tag, and group compaction by tag. It has never heard of "personas". **An empty tag is always visible to every scope**, so history from before the upgrade keeps working, and "shared" holds without any plugin being involved.

There are two stages. `ScopeDecider.DecideScope` settles the scope first (single owner: the first plugin in registration order to return a non-zero `Scope` wins), and `TurnPrompter.TurnPrompt` then injects one-shot prompts for the scope already decided. They are separate because `memory` has to filter its index by readable scope while another plugin decides the scope, and a single broadcast stage gives no ordering between the two. The scope then travels to tool execution through the `context`; take it with `plugin.ScopeFrom(ctx)`.

The signature of `SystemPrompt()` does not change: its contract is to be cheap, side-effect free and callable at any time (the plugin-list endpoint calls it even for **disabled** plugins), so anything that needs session context goes through `TurnPrompt`.

To keep data separated by scope, use `plugin.DomainDir` and `plugin.ReadDomains`: the empty tag uses the base directory itself, and every other scope uses a sibling `<base>-<tag>`. Because a tag ends up in a path, it is validated against the same character set as a plugin name, and a decision that fails validation is discarded entirely.

Scopes can also be bound to channels: once a plugin installs `imbot.SetRouter`, each channel delivers according to "which channel should this session's replies go to", regardless of which channel this turn came in on (`dual_persona` uses it to give the outer and inner personas one IM channel each). That part lives in `internal/imbot`; the core takes no part in it, and `imbot` itself only knows channel names.

**A visibility scope is context isolation, not a sandbox** — any plugin offering a general file or command channel can go around it.
