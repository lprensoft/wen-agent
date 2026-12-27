# Documentation

[← Back to the project README](../../README.en.md)　·　[中文](../README.md)　·　English

## Using it

- [CLI](cli.md) — the `wen serve` / `wen config` / `wen status` / `wen update` subcommands
- [Configuration and models](configuration.md) — every option in config.yaml, and provider/model management on the settings page
- [Usage and budget](usage.md) — what the ledger records, how prices become amounts, and who gets blocked at the limit
- [Plugin overview](plugins/README.md) — what each of the forty-three built-in plugins does, with its settings
- [Deployment and access control](deployment.md) — the authentication model for remote access, a start/stop script, and systemd
- [Docker deployment](docker.md) — the image, compose, data volumes and upgrades
- [Backup and restore](backup.md) — packing and restoring the configuration directory, and its safety boundaries
- [Replay evaluation (wen eval)](evaluation.md) — turning "does the character feel better after that prompt change?" into a script you can run again, including multi-day runs

## Design and development

- [How the context is organized](context.md) — what one request is made of, and why the current time is not in the system message
- [HTTP API](http-api.md) — the endpoints shared by the web UI and any external program
- [Project layout and writing plugins](architecture.md) — a tour of the tree, the `Plugin` interface and its optional companions, and visibility scopes

## Decision records

One-off research and design decisions, kept as they stood at the time. They are not updated alongside the code, and they exist in Chinese only.

- [Plugin installation, ecosystem compatibility, and the choice of language](../decisions/agent-plugins-analysis.md) — why the project stays on Go, and why external plugins follow the Agent Plugins standard (2026-08-25, Chinese only)
- [P1 external protocol verification](../decisions/external-protocol-verification.md) — protocol status and implementation boundaries for Responses, vision, IM media, voice, and embeddings (2026-11-09, Chinese only)
- [The three web search services](../decisions/web-search-providers.md) — protocol status and integration trade-offs for Tavily, Brave and SearXNG (2026-11-19, Chinese only)


## Origins of the conventions (alongside CLAUDE.md)

`CLAUDE.md` keeps only the constraints themselves. The reasoning behind each group lives in the linked records and is updated together with the constraint, so these are not one-off conclusions. Chinese only.

- [Plugin core boundaries and configuration](../decisions/plugin-core.md) (Chinese only)
- [Release process and CHANGELOG writing](../decisions/release-process.md) (Chinese only)
- [Message channel protocols and push](../decisions/im-channels.md) (Chinese only)
- [Shared boards and clock](../decisions/coordination-boards.md) (Chinese only)
- [Character growth and self-update](../decisions/growth-and-selfupdate.md) (Chinese only)
- [Plugin persistence and initiated turns](../decisions/persistence-and-turns.md) (Chinese only)
- [Visibility scopes and channel routing](../decisions/scope-and-routing.md) (Chinese only)
- [Model configuration, thinking parameters and usage budget](../decisions/llm-and-usage.md) (Chinese only)
- [Context layout](../decisions/context-layout.md) (Chinese only)
- [Internationalization](../decisions/i18n.md) (Chinese only)
- [Documentation conventions](../decisions/docs-convention.md) (Chinese only)
