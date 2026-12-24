# HTTP API

[← Back to README](../../README.en.md)　·　[中文](../http-api.md)　·　English


| Method | Path | Description |
|---|---|---|
| GET | `/api/sessions` | List sessions |
| POST | `/api/sessions` | Create a session |
| GET | `/api/sessions/{id}` | The session's message history (images carry only `name` / `media_type` / `size`) |
| GET | `/api/sessions/{id}/images/{name}` | Returns the raw bytes of one chat image in the session |
| DELETE | `/api/sessions/{id}` | Delete a session |
| POST | `/api/chat` | `{"session_id","message","images"}` → an SSE stream (`delta` / `thinking` / `tool_start` / `tool_result` / `confirm_request` / `confirm_done` / `compact_*` / `done` / `error`). `images` is optional; each item is `{"media_type","data"}` with `data` in base64 |
| POST | `/api/sessions/{id}/compact` | Compact that session's history by hand (an SSE stream; the frames are the `compact_*` ones from `/api/chat`) |
| POST | `/api/confirmations/{id}` | `{"approved": bool}` answers one confirmation request (the id comes from the `confirm_request` frame). Returns 409 if it has already timed out or been answered |
| GET | `/api/plugins` | The plugin list and their state (including the `source`, the `config_fields` declarations and the `config` values currently in effect) |
| PUT | `/api/plugins/{name}` | `{"enabled": bool}` toggles a plugin at runtime |
| PUT | `/api/plugins/{name}/config` | `{"config": {...}}` saves a plugin's settings; once validated they take effect immediately and are persisted |
| POST | `/api/plugins/{name}/actions/{key}` | Triggers an action a plugin declares (binding WeChat by QR code, say). Returns immediately; the work runs in the background. The body is optional: `{"config": {...}, "token": "..."}`. `config` holds unsaved values from the config dialog, and `token` echoes back the action's `token` from the listing (which thing the button refers to, such as which proposal is being approved) |
| GET | `/api/plugins/{name}/actions/{key}` | Polls that action's progress: its state, its explanatory text and an optional PNG (delivered from memory, never written to disk) |
| POST | `/api/plugins/{name}/state/edit` | One correction from the Character state page: `{"domain","section","row","op","values","originals"}`. `originals` holds each field's value when the form was opened, so the server writes only the fields the user actually changed (clients that send no `originals` are treated as submitting everything, though a plugin may ask the page to refresh when intent cannot be determined). Every field is client input; a plugin accepts only visible domains that really exist on disk, matches the row against its own data, and writes through its own store API. Errors come back as-is in the request language. The body is capped at 64 KB |
| GET | `/api/status` | The model configuration and the plugins' status lines; with a `session_id` query parameter, that session's usage as well |
| GET | `/api/state` | State snapshot of enabled plugins (memory index, diary, today's plan, presence, ...), grouped by category; accepts a `lang` query parameter; `pinned=1` returns only pinned sections. Supplying `plugin` / `domain` / `section` / `row` narrows the query to those dimensions (`domain` is limited as soon as it is present, an empty string meaning the shared domain), filtered before the core caps so a record can still be located when the snapshot is truncated. Combined with `pinned`, the pinned rules still apply: non-pinned sections are dropped and `edits` / `id` are stripped. Rows and sections may carry `edits` (what can be changed) and `id` (row identity), both stripped from pinned responses. The content includes memories, plans, relationships, mood, health, presence and unspoken thoughts, so the response carries `Cache-Control: no-store` and never enters the model context |
| GET | `/api/day` | One day's entries (settled diary, life events, agenda, mood and health history, ...) contributed by enabled plugins through `DayTimelineReporter`; `date=YYYY-MM-DD` (defaults to today in the server's local time, 400 on bad format), plus the `lang` query parameter. The response is `{date, today, events[], truncated}` (`today` is the server's local calendar day, which the UI uses for the date limit and for deciding what counts as today rather than guessing from the browser's time zone); entries without a time (the diary) come first and the rest are sorted by time; `source` is the contributing plugin's name and `ref` points at the editable row on the Character state page (omitted when there is no edit entry). The content holds private text such as memories, life events, plans and personal state, so the response carries `Cache-Control: no-store` and never enters the model context |
| GET | `/api/events` | A long-lived SSE stream carrying two kinds of event: `notice` (the lines background work leaves in a session that the model never sees) and `turn` (a turn just finished; it carries only the session id, the time and a short preview, which the UI uses to mark unread sessions and to raise a desktop notification while the page is hidden) |
| GET | `/api/models` | Provider and model configuration (`api_key` is returned masked) |
| PUT | `/api/models` | Saves the whole document; an empty `api_key` in the request means "leave it alone" |
| PUT | `/api/models/current` | `{"provider","model"}` switches the current model, effective immediately |
| POST | `/api/models/test` | Tests a connection with one very small real request |
| GET | `/api/embedding` | Embedding-service configuration (`api_key` is returned masked), with the interface types and presets |
| PUT | `/api/embedding` | Saves the embedding-service configuration, effective immediately; an empty `api_key` with an unchanged address means "leave it alone" |
| POST | `/api/embedding/test` | Tests the configuration in the form with one real embedding request, returning `{"ok":true,"dimensions":N}` |
| GET | `/api/usage` | Usage report for one calendar month, `month=YYYY-MM` (the current month by default): totals, by day, by source and by model (the model key is "provider / model", matching the price table row for row), together with the live budget status and the settings in `usage.json`. `degraded`, `settings_error` and `settings_stale` say, respectively, that the report is incomplete, that the settings cannot be read, and that the settings on disk differ from the running budget. `degraded` only means this run has no ledger attached or cannot read the settings; a partially read shard does not set it — watch `totals.skipped_files` on the totals row instead, since a non-zero value means the total may be low |
| PUT | `/api/usage/settings` | Saves budget settings, effective immediately; send only the fields that changed (omitted ones keep their current values); unknown keys and `null` are rejected, and the body is capped at 64 KB. Returns `{"settings","budget"}`; 409 when `usage.json` was written by a newer version |
| GET | `/api/auth/status` | Access-control state (whether a password is set, whether this request is authenticated, whether the server listens beyond localhost); reachable before signing in |
| POST | `/api/auth/login` | `{"password"}` signs in and issues a session cookie |
| POST | `/api/auth/logout` | Signs out |
| PUT | `/api/auth/password` | `{"current","new"}` sets or clears the access password; an empty `new` clears it (allowed only while listening on localhost alone) |

## Model routing

`GET /api/models` includes the optional top-level fields `helper` (non-interactive one-off calls and summaries) and `background` (unattended turns with tools). Each takes the same shape as `current`, for example `{"provider":"local","model":"small"}`. Live conversations and interactive failure translation always use the primary chain.

Successful responses from `GET /api/models`, `PUT /api/models` and `PUT /api/models/current` include an opaque `revision` string. Send the revision you edited as the top-level `base_revision` in `PUT /api/models`. A stale, nonempty value returns HTTP 409 and leaves the saved configuration intact. The web UI reloads the latest settings and shows the conflict. Other clients should fetch the latest document and review their changes before retrying. Omitting `base_revision` or sending an empty string skips this check. Revisions live in memory and expire on server restart.

`PUT /api/models` replaces the whole document. Send both selections back to preserve them. Omitting a field, sending `null`, or leaving both values blank clears that selection. An incomplete pair, unknown provider or model, or missing required key returns HTTP 400. Clear or revise references in the same request when removing or renaming entries. `PUT /api/models/current` preserves explicit selections.

`GET /api/status` includes `helper_model` and `background_model` only for configured roles. Each is a `provider / model ID` string. The primary model supplies `context_length`.

## Chat attachments

A chat message carries at most 4 images, each up to 5 MB and 10 MB in total; only PNG, JPEG and GIF are accepted, and both the type and decodability are decided from the bytes rather than the declared MIME. Images live under `<session dir>/<session id>/images/`; the JSONL stores only file references, and deleting the session removes them too.
