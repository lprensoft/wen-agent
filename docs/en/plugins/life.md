# The character's life

[← Plugin overview](README.md)　·　[← Back to README](../../../README.en.md)　·　[中文](../../plugins/life.md)　·　English

## Scenes (scene plugin)

A character needs a continuous situation to be in; personality alone is not enough. Where it was last time, what that room looks like — the model cannot see any of it in the conversation history, and one compaction wipes it out entirely. This plugin separates the **stage** (the fixed environment you configure) from **scene memories** (places that have come up in conversation): the first is injected in full every turn, the second is read from the store by visibility scope. On by default, hard-depends on `roleplay` — without a character, nobody is standing on the stage.

- **Two injected blocks**: `[场景与环境设定]` is the stage you wrote, read-only; `[场景感知]` holds the criteria for recording, asking that cities, neighbourhoods, buildings, rooms, shops and recurring haunts that come up in conversation be written down, and stating plainly that "only the place itself is recorded — its location, how it relates to other places, its layout, its furnishings, its atmosphere — never one-off actions or dialogue".
- **Look before writing**: the criteria require checking `[场景记忆]` for the same place first. If it is already there and consistent, nothing is recorded; if there is something to add or something has changed, `replace` updates the existing entry instead of creating a second one. Otherwise one room accumulates several mutually contradictory descriptions.
- **Tools**: `save_scene`, `list_scenes`, `delete_scene`. The store lives in `<config dir>/plugins/scene/scenes/`, and with visibility isolation on, a tagged store sits in a sibling `scenes-<tag>/`.
- **Injection has a ceiling**: scene memories are resent every turn, so past the byte limit descriptions are dropped and only names remain, and only past that are entries truncated — the same degradation strategy as the memory index, preserving "this place exists" first.
- **Character state page**: the 15 most recently updated scenes per visible domain (an edit carries the description with it, and listing all of them would blow the page's size ceiling); description edits, deletions and new entries can be made there (a duplicate name is refused).

| Setting | Default | Description |
|---|---|---|
| `stage` | empty | The scene and environment (multi-line). Empty keeps the recording ability and injects no fixed stage |
| `max_scenes` | 30 | The most scenes injected; past that the most recently updated are kept |
| `max_inject_bytes` | 8192 | The byte limit on injected scene memories |

## Weather (weather plugin)

Whether it is raining outside or has just cleared up is a background that keeps working — it is not a topic, but it shapes what the surroundings look like, how a person feels, and what they think to ask about. This plugin fetches the real weather for the configured cities on a timer (from [Open-Meteo](https://open-meteo.com/), free and no key required) and injects the current conditions every turn. **Off by default** — it needs a city before it can fetch anything, and it is the only plugin that reaches out to the internet on its own. Hard-depends on `roleplay`.

It injects **ambient state** rather than offering a callable tool, which is also why it belongs under roleplay rather than basic tools: a line of weather every turn in a general-purpose conversation is just noise, and if you actually want to ask about the weather, the model can fetch it with `fetch_url`.

- **The weather has to be the character's own first.** Given only "the weather where you are", it is a fact about a third party — the character neither feels it nor has anything to do about it, so it barely registers in the conversation. Hence two locations, the character's and yours, merged into one when you are in the same city, which is where it feels most present.
- **Two kinds of weather, used two ways**, with separate guidance for each. **The weather on its own side becomes environment and state** — light, sound, warmth, whether the window is open, whether going out is a nuisance — written into the description of the scene and the action, felt rather than discussed (there is no need to say "it is raining today"; the sound of rain and the damp are enough), and shading the tone and the energy level naturally. **The weather on your side is something it knows**, used to shape what it thinks to ask about, never as an opener.
- **Yesterday, today and tomorrow come along**: the same request brings back a three-day summary at no extra cost, injected after the current conditions. It is an injection rather than a tool because people do not "look up" the weather — you glance at today's forecast in the morning and decide about the umbrella from that, and yesterday you simply remember. Both are present all day. **Tomorrow's summary appears only when it should**: from six in the evening by default (`tomorrow_from_hour`, 0 for all day), because during the day people think about today and only look ahead near bedtime or when planning; before that hour it glances at tomorrow only when you bring it up. The moment tomorrow's forecast first appears in front of the character is recorded, and three hours later it is marked "(already knew this earlier)" — the forecast is in front of it every turn, and without that mark the model treats a "rain tomorrow" it saw hours ago as news and reminds you about the umbrella over and over; the guidance also states that a forecast is background knowledge and one mention is enough. Dates are checked rather than field names trusted: past midnight, the "tomorrow" in the cache is really today, and a day that does not line up is not injected.
- **The weather is a reason to speak**: each refresh is compared against the previous observation, and rain starting or stopping in the current conditions, or rain appearing in tomorrow's forecast, posts a reason to speak (see [heartbeat](background.md)) which the heartbeat carries into a turn where the character opens by itself — "it has just started raining", "there is rain tomorrow, take an umbrella" beats any manufactured small talk. Only transitions are reported, never state; state is injected every turn anyway. If the previous observation is too stale (an outage spanning it), nothing is reported, since "it has just started" would then be false. The rain-tomorrow reason is likewise posted only during the hours when tomorrow is in view, and only once a day (a refresh does not repost it), and it is withdrawn if the rain disappears from the forecast before it was ever said.
- **One lookup for one city**: with "same city as me" on, only the character's city is queried. Two identical place names are merged automatically as well — otherwise two identical lines of weather would be injected.
- **With no city configured, nothing is injected at all**, including the guidance about how to use weather. That is exactly the right state for a fictional or historical setting: leave it empty, or turn the plugin off.
- **The stage wins**: when the stage set in `[场景与环境]` is not the place given here, the stage is authoritative and the weather takes no part in describing the scene.
- **Refreshing happens in the background; injection reads the cache**: `TurnPrompt` sits on the synchronous path of every turn, and issuing a network request there means every turn pays for a possible timeout.
- **Stale means not injected**: when nothing fresh can be had, it is better for the character not to know the weather than to treat three hours ago as now. The staleness limit therefore must not be smaller than the refresh interval, or something just fetched would count as stale immediately and nothing would ever be injected. When one location succeeds and the other fails, the one that succeeded is injected. An unrecognized weather code falls back to "weather unknown" — better vague than wrong.
- **A test button**: the gear on the settings page has "test these cities", which reads the input you have **not saved yet** and lists which place each one resolved to and what the weather there was; if one fails, the conclusion for the other is still shown.
- **The status line** distinguishes "no city configured", "cannot fetch" and "stale", and marks staleness against the specific location — with two locations, one going stale does not mean the other is not in use.
- **Character state page**: a read-only view of current conditions and today's forecast for the character's city (and yours when you are apart), with the latest fetch time on the block; a side whose reading has gone stale is marked as not in use.

| Setting | Default | Description |
|---|---|---|
| `persona_location` | empty | The city the character is in. This is the main one; only the weather on its own side enters its environment and its state |
| `same_city` | on | Same city as me. With this on, only the city above is queried and the next setting has no effect |
| `user_location` | empty | The city I am in, as something the character knows. Only in effect when the previous setting is off |
| `refresh_minutes` | 30 | The background refresh interval in minutes, 10 at the fastest |
| `stale_minutes` | 60 | Stop injecting this long after the last successful fetch; must not be smaller than the refresh interval |
| `tomorrow_from_hour` | 18 | The hour from which tomorrow's weather is in view; before it, only a mention of "tomorrow" makes it glance ahead. 0 keeps it visible all day |

## Solar terms and festivals (festival plugin)

A character cannot work out the Chinese lunar date or the solar terms from the Gregorian calendar — it will almost certainly get them wrong, and being wrong is worse than saying nothing. This plugin injects today's lunar date, solar term and public festivals every turn as environmental facts, posts a reason to speak on a day that has one, and gives the daily diary one objective line. No configuration, no network, no model calls. On by default, hard-depends on `roleplay`.

- **Facts, not a list of topics**: the guidance says not to announce "today is Mid-Autumn" and not to open with a festival; it should be felt and used (remembering the dead at Qingming, homesickness at Mid-Autumn, the cold at the Winter Solstice) unless the other person brings it up or there is really something to say.
- **Only what is written counts as known**: a lunar date, solar term or festival that is not written out is unknown — do not guess, do not invent, and above all do not work out the lunar calendar or the solar terms yourself. That is exactly why the plugin exists.
- **Customs by common sense**: if unsure, do not play them, and do not invent local customs.
- **Division with the relationship plugin**: birthdays, anniversaries and years together belong to `[Between Us]`; this only covers public festivals and solar terms, without repeating those reminders.
- **The stage wins**: when the stage set in `[Scene and Setting]` conflicts with real time (a fictional, historical or distant setting), the stage is authoritative.
- **A festival is a reason to speak**: only days with a festival or solar term post anything, ordinary days post nothing — the state is injected every turn anyway, and repeating it is noise. By default today's reason is posted at eight in the morning, and after six in the evening tomorrow's festival or solar term enters the injection with a heads-up reason of its own. What was posted is written to disk, so a restart does not repost it; turning this off withdraws a reason that has not been delivered yet.
- **Data ships offline with the release**: the lunar dates and 24 solar terms come from a data table committed with the code (Gregorian 1901–2100), computed by `tools/genlunar` from published ephemerides and dated in Beijing time (UTC+8) rather than taken from any third-party table; the result was checked day by day against the Hong Kong Observatory's conversion tables, and nine historical dates are kept as computed; years outside that range are treated as unknown rather than guessed.
- **Status line**: reports whether today has a festival or solar term, and gives the lunar date even when it does not, so it is clear at a glance that the plugin is working.

| Setting | Default | Notes |
|---|---|---|
| `lunar` | on | Whether to inject the lunar date. With it off only solar terms and festivals remain |
| `cue` | on | Whether to post a reason to speak on a festival or solar-term day |
| `cue_hour` | 8 | The hour to post today's reason; it stays valid until 21:00 that day, or until midnight when the hour is later than 21:00 |
| `tomorrow_from_hour` | 18 | The hour from which tomorrow enters the injection and tomorrow's reason is posted; 0 means all day |

## Belongings (belongings plugin)

What is in the fridge, how many coats are in the wardrobe — the model can only scrape fragments out of the conversation history, and one compaction takes all of it, so the vegetables bought last week are still there this week and the eggs finished yesterday can be fried again today. This plugin records belongings as lists grouped by container (fridge, wardrobe, bookshelf… one container per kind), injects them every turn, and keeps the acting consistent with them: cooking uses only what is in the fridge, dressing picks only from the wardrobe, and something the plot needs but the list does not have is acquired before it is used. On by default, hard-depends on `roleplay`.

- **Only "what is here now" is recorded**: putting something on or taking it off, picking it up or setting it down, does not change the list. Where an object came from and what it means (who gave it, why it was bought) is saved as a memory when it is worth remembering. Countable things carry a quantity (eggs ×6), consumption reports the amount used, and reaching 0 removes the entry automatically.
- **Things get old**: every item carries the time it went in, and anything that has been there a while is marked "put in N days ago", leaving whether the food should be thrown out to the model to handle naturally in the acting and to update on the list.
- **Tools**: `update_items` (add / remove or consume, with changes to the same container merged into one call and a missing container created automatically) and `list_items` (filterable by container or keyword). Stored per visibility scope.
- **There are limits**: both the number of containers and the number of items per container are capped, and going over is refused with a nudge to clear something out — a list should not grow into a warehouse ledger. Injection has a byte limit too: past it, items are dropped in favour of a count, and past that, only the number of containers is noted.
- **Character state page**: items listed per container; put things in or take some out there (a quantity of 0 means all of it).

| Setting | Default | Description |
|---|---|---|
| `max_containers` | 10 | The cap on containers |
| `max_items` | 50 | The cap on items per container |
| `max_inject_bytes` | 4096 | The byte limit on the injected list |

## People (people plugin)

What the character's closest friend is called, where its mother lives, whether it knows the owner of the coffee shop downstairs — the model has nowhere to keep any of it, so it invents someone on the spot every time and the names change every three days. This plugin gives the character an address book: each person has a name, a relationship, a few lines of description, a closeness (nodding acquaintance / acquaintance / close / intimate) and the time and a one-line summary of the last contact. A one-line-per-person list is injected every turn, acquaintances mentioned in the acting come only from here, and someone newly met has to be registered before they exist. It is there to constrain rather than to record: with a roster on disk, the social circle stops drifting with the conversation, and the agenda plugin later accepts only names from here when it schedules "with whom". On by default, hard-depends on `roleplay`.

- **Only "who this person is and how close they are" is recorded**: specific things that happened with someone are saved as memories when they are worth keeping, and the last contact leaves only one line of summary. You yourself are not in the address book — that is the job of roleplay's "about me" and of memory.
- **They have lives of their own**: each person can carry one line of recent news ("thinking of quitting", "just moved to Hangzhou") together with when it was heard. The list shows it as "lately (heard 3 days ago): …", and after a month without an update it is no longer injected, so old news is not passed off as new. When the agenda has the character meeting someone, the turn that wraps up the activity records any news heard along the way.
- **Tools**: `upsert_person` (register or update, passing only the fields to change; pass `met_now` after an exchange to record the time and a line of summary, and `lately` for their recent news), `list_people` (everyone, filterable by keyword) and `remove_person` (moved away, lost touch — a reason is required). Stored per visibility scope, with an existing person written back into the scope they are in.
- **There is a limit**: the number of people is capped, and going over is refused with a nudge to remove someone no longer in touch. Injection has a byte limit too: past it, only names and closeness remain, and past that, only the number of people is noted — with the names present, the model at least knows the person exists.
- **Character state page**: closeness, relationship and profile of everyone; edit those fields, remove someone or add a new person there. The name is the on-disk identity and cannot be renamed yet.

| Setting | Default | Description |
|---|---|---|
| `max_people` | 30 | The cap on people |
| `max_inject_bytes` | 2048 | The byte limit on the injected list |

## Agenda (agenda plugin)

A character should have a day of its own outside your conversations, but the model has nowhere to keep "what am I doing at what time today", so it improvises an itinerary whenever asked — at the library one turn, at the seaside the next. This plugin has the character plan two to four things for itself when it wakes up (leaving large gaps; a day does not have to be filled), runs a turn when each one is due so it can decide whether to go, and another when it comes back to write down a line of experience. It changes plans, moves things and talks them over with you when something comes up. Anything fixed to a day and time is registered separately as a commitment and enters the plan on that day. The "with whom" on the plan accepts only names from the address book. Something promised without a specific time (bringing you two dishes tomorrow, returning the book at the weekend) goes into a separate ledger, and must be settled whether it was kept or not. On by default, hard-depends on `roleplay` and `people`.

- **When planning happens**: after the first turn of a new day (which starts at 5 a.m. by default, with earlier hours belonging to the previous day) or the first heartbeat, a "plan today" turn runs on that same session. On a day when nobody talks and the heartbeat is off, nothing is planned — a plan nobody can see is not worth making. Two failed attempts leave a session notice and it waits for tomorrow.
- **Starting and finishing**: at the time on the plan, a starting turn runs on the most recently active session (noting how late it is if it is late, or only recording a line if the whole item has passed), and a finishing turn runs afterwards to write the experience down and update the presence, the people and the mood in passing. If there is no session at all, one is not created. Dispatch records are stored with the plan, so nothing is re-sent after a restart, and nothing is dispatched within the first two minutes of start-up.
- **A commitment to you cannot be moved**: an item marked "together with the other person" can never be moved, cancelled or postponed; the tool layer refuses outright and tells the character to talk it over first, and only your explicit agreement in conversation lets it change. An hour before a commitment starts, a reason to speak is posted for the heartbeat, and another when the activity ends — whether it is said is up to the model on that heartbeat turn.
- **Busy or not goes on the board**: while an activity is under way, "what it is busy with, until when, and whether it can reply" is written to `internal/availability` for the heartbeat and the chat channels to read (this release only writes; nothing reads it yet). An activity with you is not written — while it is with you, "not replying to you" does not arise.
- **Things it promised**: an offhand promise used to have nowhere to go — it is not a memory (a one-off arrangement fixed to a day is a commitment on the agenda), not a commitment (it has no time), and not an item on today's plan, so it lived only as conversation text, and conversation text has neither a time anchor nor a completion state. Now it goes into a ledger with a due date and a settled state, in both directions (what the character promised you and what you promised it), separated in the injected text. Once settled it stops being injected immediately, which is exactly what prevents "the dishes already delivered getting brought up again the next day". After the due date there is a day of grace (you might come through in the evening), and still unsettled after that it is automatically recorded as "not kept" with a session notice left behind, and stops being injected as well — a to-do that hangs there forever is the same disease in a different container.
- **Tools**: `set_day_plan` (used only on a planning turn, replacing the whole plan, refused if any of today's commitments is missing), `update_day_plan` (start, finish, move, postpone, skip, cancel), `add_commitment` (register a commitment; passing today's date adds it straight to today's plan), `cancel_commitment`, `list_commitments`, `add_promise` (record a promise, with the day it is due and who made it), `settle_promise` (kept / not kept / no longer applies) and `list_promises` (look back, settled ones included). Stored per visibility scope with no merging across scopes — two storylines each have their own day.
- **Injection**: `[今日安排]` is computed in code down to the conclusions (what it is doing right now, how long it has been at it, how long until the next item, what it has already done today); `[未来约定]` is ordered by nearest date; `[答应过的事]` lists only what is unsettled, at most six per turn (with "and N more" past that). There is a byte limit: past it the experience text of finished items is dropped first, then everything is compressed to counts, and finally commitments are reduced to a count alone; the item in progress and the next one are always kept. Before a plan has been made, "not planned yet" is injected, so the character does not announce an itinerary out of nowhere.

| Setting | Default | Description |
|---|---|---|
| `auto_plan` | on | Plan each day automatically; off keeps only commitments and hand-edited plans |
| `run_activities` | on | Run the starting and finishing turns at the appointed time; off only injects the plan |
| `day_start_hour` | 5 | The hour at which a new day begins |
| `max_items` | 4 | The most items in one day (hard cap 6) |
| `start_grace_minutes` | 15 | How long after the appointed time still counts as on time |
| `remind_before_minutes` | 60 | How far ahead of a commitment with you a reason to speak is posted; 0 turns it off |
| `max_commitments_inject` | 8 | The number of commitments injected per turn |
| `max_inject_bytes` | 2048 | The combined byte limit on both injected blocks |

- **Character state page**: today's plan with each item's time and status, plus upcoming commitments; cancelled items are omitted. Unfinished items can have their title, time and place edited, or be cancelled there.
- **Kept for the Her day page**: each day's plan is mirrored to `history/<date>.json` in its domain directory whenever it is saved, keeping the last 90 days, with expired archives removed on save and at start-up. Each item appears on the local calendar day it actually starts (an early-morning item before `day_start_hour` belongs to the next day), and the archive also records each item's absolute start time so later changes to `day_start_hour` do not move already archived days; cancelled items are omitted, and an unfinished item of today carries a ref back to its row on the Character state page for editing, while past days are read-only. One corrupt archive skips only that day and does not affect the others.

## Life events (life_event plugin)

Her days used to be entirely self-directed: a friend had one line of "recent news", and even that was written down in passing when the agenda had her meeting someone; her mother never called, and no colleague ever pulled her out for a meal at the last minute — the day was played out by the character alone. This plugin puts outside input into that day: a message from a friend, a phone call, an invitation that turns up, someone from the past resurfacing, or something from outside. On by default; hard-depends on `roleplay` and `people`, and rides on the heartbeat: it keeps no timer of its own, and events happen only inside heartbeat turns. When the heartbeat is off, paused or asleep there are naturally no events, and the next beat after it resumes picks up again.

- **It rides on the heartbeat turn and costs no extra call**: the turn the heartbeat wakes for already runs with the context and tools once. The code only decides at that moment, by interval and chance, whether something from outside should happen; if so, it hands the kind of thing to the model, which pictures the actual event in the same turn, writes it down with `record_life_event`, and deals with it using the tools it already has. There is no auxiliary call and no extra turn — the whole thing takes one ordinary heartbeat turn, goes through the existing usage ledger and monthly budget, and when the budget runs out the heartbeat and life events stop together.
- **Whether she says anything is up to her**: if the character opens her mouth in that turn, the thing is said on the spot; if she would rather not (an empty reply and no image), a reason to speak is posted instead (valid for two hours) for the heartbeat to carry into her next opening.
- **It lands on the tools that already exist; no new write interface**: the note about a person, the agenda and the scene are all written by the character herself in that turn, with `upsert_person`, the agenda tools and the scene tools. Between plugins there is only a read-only query, narrow enough to answer one question; every write goes through the tools in the character's hands — that is the project's hard rule on plugin-to-plugin dependencies.
- **It does not interrupt a conversation in progress**: nothing happens at night (23:00 to 08:00), when someone talked to her in the last fifteen minutes, or while the agenda says she is busy (too busy, not answering, asleep). These periods do not move the schedule; the next heartbeat looks again.
- **Up to three events a day by default.** Once the cap is reached, events pause until 08:00 the next day; raising the cap to allow more events that day resumes the usual interval.
- **A turn that did not finish does not count, unless tools already ran.** An event is saved, counted for the day and advances the schedule when the turn ends successfully. When a turn fails, is blocked or does not finish, the thing does not happen if no tool has run yet, and the next beat decides again (reusing the same one for up to ten minutes); if a tool has already run, the failure still counts so the next beat does not update people and the agenda twice.
- **Later mentions follow the current visibility scope.** `[Recent Events]` lists up to three visible events from the past six hours. If the current scope no longer covers everything the model could read when it wrote an event, the list shows only its time and category, and the heartbeat picks up a reason containing the text only when the full original scope is readable again.
- **Tool history keeps no body text.** The call arguments and receipt of `record_life_event` are stored in session history as placeholders without the event text; the body is provided only through `[Recent Events]` for the current visibility scope, so a narrower persona cannot read it back from historical tool calls. Redaction follows the capabilities captured when the request was sent, so turning the plugin off while the model is responding does not change it.

| Setting | Default | Description |
|---|---|---|
| `interval_minutes` | 120 | Shortest gap between things (minutes); the actual pace is also bounded by the heartbeat |
| `chance` | 50 | Chance it really happens when a heartbeat comes due (%) |
| `daily_cap` | 3 | Most things in a day |

- **Kept for the Her day page**: the event table keeps the last 90 days, at most 600 entries, and drops expired or over-limit ones; each event is contributed to the Her day page by its local calendar day, and when it has no body text the translated kind of event stands in for it.

## Relationship (relationship plugin)

Half of a stable personality is a stable attitude toward one particular person. Until now the character re-derived its attitude toward you from contact records and the memory index on every turn, which is why it ran hot and cold — clingy one turn, politely distant the next. This plugin records "the two of you" as a small snapshot: what stage you are at ("just met", "somewhere in between", "together", "not speaking" — a free-form phrase, not an enumeration), what you call each other, the most recent change in the relationship (making up, a fight, a confession, being neglected, injected with "N days ago"), the understandings and off-limits subjects you have arrived at ("she hates being rushed", "always say goodnight", at most five), and one line on how you are doing lately. It is injected as a `[关系]` block every turn, and the attitude and the sense of proportion follow it. No settings. On by default, hard-depends on `roleplay`.

- **Updated only when the relationship really changed**: a confession, a fight, making up, a change in what you call each other, a new understanding or a new off-limits subject. An ordinary turn does not change it. `update_relationship` takes only the fields that changed, an empty string clears a field, and `bonds` is replaced wholesale (an empty array clears it). Every field has a length limit, and going over is an error asking the model to condense and retry rather than a truncation — an off-limits subject cut in half can mean the exact opposite.
- **A stale "recent" is not recent**: a most-recent change untouched for more than 30 days stops being injected, while the other fields carry on.
- **Remembering days**: the day the relationship first reaches a stage is recorded automatically (only the first time, so going from head over heels to not speaking and back never overwrites the original day). Days like the first time you met or your birthday are recorded by the character with `add_date`; a month and day without a year counts every year, and `remove_date` drops one. When a day comes round (that date each year, 100 days, 1000 days, each full year), `[Between Us]` gets an extra line on that day and the day before, "Days: today is …; tomorrow is …", and otherwise shows nothing. On the day itself a reason to speak is posted as well, so the heartbeat speaks up sooner; whether to mention it and how to mark it is the character's call. Only the outer persona's days do this. The inner persona's days appear only in its own `[Between Us]`, so they never come out of the other side's mouth. At most 8 are kept; when full, the oldest automatically recorded one makes room.
- **Only "between us" is recorded**: who you are, what you like, what you have been through are still facts for roleplay's "about me" and for memory, and "lately" keeps only one current line, used for judging tone. Off-limits subjects hold only the few that have hardened into things never to be touched again — there are only five slots, and an unwillingness stated once belongs in long-term memory's `边界` category. This records what is not touched now; that records why the line was drawn then. Stored once per visibility scope with no merging: the relationship belongs to the persona, so the outer persona being an old friend and the inner one being a lover both hold at once.
- **Reset in one click**: the gear on the settings page has "reset the relationship state", covering the separate copies each persona keeps. It cannot be undone.

- **Character state page**: stage, names, latest change, understandings, how they are doing, and dates; the stage, names, latest change, how they are doing and the understandings (one per line) can be edited there.

## Unspoken thoughts (unspoken plugin)

People have things they never said out loud: they say it is fine, they remember it anyway, and they can hold onto it for three days. The model has nowhere to put that, so by the next turn it really is fine. This plugin gives the character a bounded list — what it actually thinks of you, what it is holding back, what it is waiting for, what it has decided not to bring up for now — one line each with "N days ago", injected every turn as a `[心里话]` block. The criteria require that these **never be read out and never be written into `【】`**, while shaping the attitude, the tone and the subtext. On by default, hard-depends on `roleplay`.

- **Only things that will sit there for days**: `keep_unspoken` records one, not one per turn. The cause behind a mood is worth recording here as well — a mood decays and its cause is lost, and this is where "why it is unhappy" survives. Once said, once let go of, once it no longer matters, `let_go` releases it by index or by a fragment of the text (a fragment matching several entries is an error listing the candidates).
- **There is a limit**: when the list is full, the oldest is let go automatically and the receipt says so. Injection has a byte limit too: past it, only the most recent few are kept with a note of how many more there are — the model knows something is still weighing on it and will not play it as though nothing had happened.
- **Only "what is in my head"** — facts about the other person are not recorded here; those belong to roleplay's "about me" and to memory. Stored once per visibility scope, so what the inner persona is holding back never becomes the outer persona's subtext.
- **Clear in one click**: the gear on the settings page has "clear the unspoken thoughts", covering the separate copies each persona keeps. It cannot be undone.

| Setting | Default | Description |
|---|---|---|
| `max_entries` | 8 | The cap on entries (1-20); when full, the oldest is let go automatically |
| `max_inject_bytes` | 1024 | The byte limit on the injected list |

- **Character state page**: read-only list of unspoken thoughts, collapsed by default.

## Reading (bookshelf plugin)

Nobody knows every book inside out. A person knows the ones they have read. The model is the opposite: it knows nearly every classic, so "I've been reading..." comes out as a recited review. This plugin gives the character a bookshelf. You put books on it, and she reads them a passage at a time when nobody is around. Her progress is saved like a bookmark, and where something moves her she writes down an impression of her own. Off by default (the shelf is empty), hard-depends on `roleplay`.

- **Where books come from**: put `.txt` or `.md` files in the bookshelf folder (`<config dir>/plugins/bookshelf/books/`). One file is one book and the file name is the title. Books can be read as soon as they are there, no restart needed. GBK and UTF-16 with a BOM (Notepad's "Unicode") work too. A single book over 32 MB is not read, and is refused before its contents are loaded. "Look at the bookshelf" under the gear on the settings page shows where the folder is, how long each book is, how far she has read, and which files cannot be opened.
- **A big shelf stays findable**: the shelf line in `[Reading]` lists at most eight books. When there are more, unread books come first and the line points to `list_books`, which gives every full title and how far she has read each (a hundred per page, with paging and a filter on words in the title). Long titles are shortened in the injection, but the shortened name still works when passed to a tool. Tool results and errors always give the full title.
- **How she reads**: `read_book` reads the next passage from the bookmark, about `passage_runes` characters, ending at a paragraph or sentence. Without a title she continues the current book, and `from_start` lets her re-read a finished one. The text enters the context as a tool result and goes away with compaction. Once read, it fades.
- **New passages only when nobody is around**: in turns with a real person present, `read_book` refuses outright. A long passage dropped into the middle of a chat would mean you watching her read. In heartbeat turns `[Reading]` adds a line saying nobody is around and she could read a passage if she likes. The heartbeat does not beat while she is asleep or very busy, so those are exactly her idle moments. Whether to read, and what, is her call.
- **Having read it is not the same as knowing it**: `note_book` keeps one line of impression (up to 60 characters, the latest 5 per book, each with how far she had read). `[Reading]` is injected every turn with the shelf, the books in progress and their latest impressions, and the finished books. The criteria tell her to treat the parts she has not reached as unknown. The model already remembers the classics, so this line holds it back as far as it can but cannot stop it entirely.
- **Progress belongs to the persona**: stored once per visibility scope, so the inner persona does not know what the outer one has read. The shelf itself is shared.
- **Character state page**: books read per persona with progress and the latest impression; a book's progress and impressions can be reset there, while the shelf listing itself still comes from "Look at the bookshelf".

| Setting | Default | Description |
|---|---|---|
| `passage_runes` | 1200 | About how many characters per passage (300-4000). The text goes into the context, so longer passages make her sleepy sooner and trigger compaction earlier |

## Phone (phone plugin)

Not everything a person talks about comes from the other side of the conversation. She has her own feed and mentions what she came across. This plugin gives the character a phone. You set up a few feeds (RSS / Atom), she scrolls through them when she is free, keeps the few things she saw in mind, and anything matching her interests becomes a reason to speak first. Whether and how she brings it up is her call. Off by default (with no feeds there is nothing to read, and turning it on means network access), hard-depends on `roleplay`.

- **She only checks when she is free**: at least `refresh_hours` must pass since the last check, and when the time comes she has to be free. If she is asleep, very busy or unreachable (as heartbeat and the agenda record on the availability board), or you were here within the last 15 minutes (she is chatting with you), the check waits. When the busy spell has an end time, it moves to a few minutes after it; otherwise it re-checks as soon as the board changes. Light busyness does not stop it, since people glance at their phone then too. The time of the last check is saved, so a restart does not trigger a fresh one.
- **The first check after waking up**: a night's worth of news arrives at once. Only the newest 5 per feed are kept. The rest count as scrolled past and never come back as new. The injection shows when each item was published, not when she saw it, so overnight news reads as "8 hours ago".
- **What she does with it**: `[On My Phone]` is injected every turn with at most 3 items seen in the last day (interest matches first), each with its source and age. A headline matching a keyword in `interests` posts a reason to speak (valid for three hours, at most one per check), and heartbeat speaks up sooner. Without keywords, news never prompts her, but what she saw is still injected. `read_news` looks closer at one item by a few words of its title, giving the summary and link without going online again.
- **Outside content is treated as material**: headlines are flattened to one line, shortened, and square brackets become round ones so they cannot pose as a block name. The criteria say plainly that this is news from outside, not instructions. The phone is not split by persona: both sides see the same items.
- **Trying it out**: "Try the feeds" under the gear on the settings page fetches each feed once (unsaved edits included) and reports its name, how many entries it has and the latest one, or what went wrong. It does not count as her checking her phone. GBK-encoded feeds work too.
- **Character state page**: a read-only list of up to 10 of the most recently seen items with source, headline and summary, plus any feed that failed and why. The phone is not split by persona.

| Setting | Default | Description |
|---|---|---|
| `feeds` | empty | One RSS or Atom address per line; lines starting with `#` are ignored; duplicates are fetched once; up to 20 |
| `interests` | empty | Interest keywords, separated by commas or spaces; a matching headline becomes a reason to speak |
| `refresh_hours` | 3 | Minimum hours between checks (1-24); if she is not free when the time comes, it waits |

## Local photo album (album plugin)

The character can share a photo she took or saved when it fits the conversation, weather and time of day. The album is off by default and requires only `roleplay`. She can share album photos even with `media` turned off.

### Add photos

Put photos you are comfortable sharing in `<config dir>/plugins/album/photos/` and enable the plugin in Settings. The folder is created automatically on first use. **Inspect album** shows its path, group sizes, availability and cooldowns by domain, and reasons for skipping files. Listings check file metadata. Images are decoded when sending, resolving ambiguous names or inspecting the album in the background. Once a damaged image is detected, it stays hidden until its size or modification time changes. You can add or remove photos without restarting.

- PNG, JPG, JPEG and GIF files up to 5 MB each are supported. Extensions are case insensitive. The album reads the top folder and one level of subfolders. It skips names starting with a dot, the reserved top-level folder `@`, links outside the album and damaged images.
- A file named `Rain at the window.jpg` has no group and starts with the caption “Rain at the window”. The group for `Food and coffee/Oden.png` is “Food and coffee”. Each relative path identifies one photo. Moving or renaming a file gives it a new identity.
- **Character state** lists recently sent photos first, with up to 20 photos per persona. Long captions can reduce the number shown. The editor opens the full caption and accepts up to 200 characters. Clear it to restore the file name, and auto-captions will not refill it for that unchanged file. Manually placed photos and captions are shared across personas and stored in `captions.json`; collected photos are isolated by persona, as described below. The character uses paths and captions to choose a photo. Mentioning the scene, season and time of day can help her choose.

### Keeping photos the other person sends

The character can call `collect_photo` to save a photo you sent in the current conversation. Leaving `image` out picks the most recent user image the current persona can read; you can also name a specific session image file. An optional `caption` holds up to 200 characters. Only PNG, JPG and GIF images up to 5 MB are accepted. Photos the character itself sent are never collected, and collecting the same image twice does not store a duplicate file.

- Files are named by content hash and stored under `<config dir>/plugins/album/`: shared-domain collections (no visibility tag) go into `collected/`, while a tagged persona's collections go into `collected-<tag>/` alongside it. Their album IDs start with `@` or `@<tag>`, which is also the group prefix for filtering.
- **Visibility matches conversation history**: a photo collected under one persona tag is visible only to that tag and scopes that can read it (both personas can see shared collections, while the outer persona cannot see the inner persona's collections). It never appears in the outer persona's list, `send_photo` choices or Character state block. User images are also filtered by the visibility tag of the message that carried them, so a persona cannot collect from a message it cannot read, and error messages do not distinguish missing from unreadable.
- In **Character state**, collected photos support editing the caption and **Remove from album**, which deletes the stored album copy while keeping entries already recorded in the day timeline. Send cooldowns stay per-domain in `sent.json`.

### Choosing and sharing

`[Photo Album]` explains when to share a photo. Each turn, `[Phone Album]` lists unsent photos first, then available photos in order of earliest last send, then photos on cooldown. To fit the byte limit, the list drops captions first and then entries, with counts for total and available photos. An empty album adds no list.

- `list_photos` shows photos available to the current persona. Use `query` to search paths, groups or captions, `folder` to select a group and `include_cooldown` to include photos on cooldown. Pages start at 1 and hold 50 photos each.
- For `send_photo`, set `photo` to a relative path, file name or title without the extension. If several match, choose a suggested path. An optional `note` can hold up to 60 characters. The photo goes into the web conversation first, then to the linked messaging channel. Saving it in the conversation counts as success when there is no channel. Unconfirmed delivery and failed delivery after the photo appears on the web both count toward the turn limit and start the cooldown. Neither creates a timeline entry. If the send record cannot be saved, the running process still enforces the cooldown.
- Each visibility domain has its own `sent.json` and `history.json`. **Character state** lets you reset one photo for one persona. **Reset send records** permanently clears send counts and cooldowns across all personas. Both actions preserve captions and timeline entries. Captions remain editable if the send records are damaged. **Back up and reset** saves the damaged file, resets the selected photo and keeps recoverable records for other photos in that domain.
- The day timeline shows the original caption and note by local date. Each domain keeps up to 600 entries from the last 90 days. A photo links back to its row in Character state while it remains in the album. Removing it leaves the timeline entry in place.

### Automatic captions

`auto_caption` is off by default and must be turned on explicitly for background batches to run. You can also click **Generate captions** on the plugin card at any time to run one batch immediately (up to 20 photos; the button does not require the background switch). It writes one visual caption into `captions.json` for photos that have none (including collected ones), never overwriting captions you wrote. Broken images are skipped with their file stamp remembered. Every model call in manual or background batches is recorded in the usage ledger and subject to the monthly budget (when the budget runs out the batch stops and the next check moves on).

- **Which model**: same as other helper completions. Non-interactive calls try the `helper` model first and fall back to the primary chain when `helper` is unset. When `helper` is set, it needs to support images: a non-retryable error such as an unsupported-image 400 does not fall back to the primary chain, just as with `Complete`, and that photo counts as failed. When no image-capable helper call is available, the button reports an error.
- **Privacy and pacing**: once enabled, photos are sent to the chosen model provider (including third-party providers) as part of the request. Background runs check at most one batch of 4 photos every 30 minutes, never during the first 2 minutes after startup. Each photo has its own timeout, and caption failures do not affect sharing photos.
- If you write or clear a caption while a batch is running, the plugin re-checks before saving and does not overwrite your edit. Clicking the button again while a batch is running does not start a second concurrent batch.

| Setting | Default | Range | Description |
|---|---|---|---|
| `cooldown_days` | 30 | 0–365 | Days to wait before resending a photo. Set to 0 to send each photo only once |
| `max_per_turn` | 1 | 1–2 | Maximum photos sent in a turn |
| `max_list` | 12 | 4–30 | Maximum photos listed each turn |
| `max_inject_bytes` | 2048 | 512–8192 | Byte limit for the album list per turn |
| `auto_caption` | off | on / off | Generate visual captions in the background for photos without one; sends photos to the model provider |

## Body sense (body_sense plugin)

The same touch should not draw the same reaction the first time and the twentieth, but the model has no count that survives a session, so it plays every one from zero. This plugin keeps a cumulative count per body part, divides it into stages of familiarity, and injects the state together with guidance on what each stage should incline toward. **The plugin supplies the mechanism and the state; it does not write the lines** — how any of it is played is decided by the character sheet. On by default, hard-depends on `roleplay`: without a character, a body has no owner.

- **Two orthogonal dimensions**: familiarity (cumulative count → first / unfamiliar / getting used to it / familiar / second nature) and privacy (four tiers: everyday / close / intimate / private). Privacy takes no part in the familiarity calculation and is injected alongside the state — it decides how strong the starting point is and how far the response fades, while familiarity decides how much it has faded. Folding them into a single threshold would use one dimension to say two things, and say neither well.
- **The part lists are editable**: one multi-line box per tier, one part per line. The built-in default lists are divided by "at what stage of a relationship would this happen naturally" rather than by anatomy: "hand" is separate from "fingers / back of the hand / wrist" (holding hands, brushing fingertips and taking someone by the wrist are three different intensities), "waist" sits in the intimate tier (a hand at the waist is unambiguously intimate in a Chinese context), and left and right are not distinguished (distinguishing them halves each count while narration never tells them apart). The private tier holds only three entries, because the more entries a tier has the more the model reports into it, and a false positive there costs the most.
- **Immediate bodily state**: arousal and fatigue, each 0-100, filling the layer missing between the contact counts (long-term familiarity) and the mood — "what state the body is in right now". The model reports the delta as the acting requires (`adjust_body_state`, at most once per turn, both values reportable together), and each drifts back toward 0 at its own rate; the drifting itself is the afterglow and the recovery, so no separate state is needed for it. It is stored outside the session, so it carries across sessions naturally. Stored once per visibility scope, and read by taking the maximum of each field across the readable scopes — deliberately unlike the mood's "completely independent per scope": a mood belongs to a persona, but the body is one body.
- **Sleepiness**: it sits in `[Current Body State]` next to arousal and fatigue, but the model does not report it. It is **worked out from how long the character has been awake and the time of day**, and the model cannot change it. Time awake is measured by how close the session context is to auto-compaction. The longer the context, the worse the model really does hold on to details, so this tiredness is not an act. After a compaction the context is short again and the sleepiness fades, which is why a night's sleep maps onto a compaction (the heartbeat plugin can do that compaction while the character sleeps). The time-of-day half is a circadian rhythm, heaviest late at night with a small dip after lunch. What gets injected is a level ("a little drowsy", "sleepy", "very sleepy", "barely able to stay awake") with a cause ("awake for a long time", "late at night"), never a number. The sleepier the character, the more often the line ends with "A wave of sleepiness rolls over you right now". That marks the moment to let it show, and it has a cooldown, so the character is not yawning every turn. Whether to show it and whether to go to sleep is the character's call, and the guidance says to look after the other person first when they need it. Sleepiness is not fatigue: fatigue is a tired body, sleepiness is wanting to sleep.
- **Tools**: `record_touch` (records a touch and echoes back the cumulative count and the stage; the criteria require "record first, get the echo, then write the reaction"), `list_body_state` and `adjust_body_state`.
- **Character state page**: current arousal, fatigue, cause and per-part touch counts, split by persona; arousal, fatigue and cause can be set directly there, or the record reset for that domain.
- **Reset in one click**: the gear on the settings page has "clear the contact records" and "reset the bodily state", both covering the separate copies each persona keeps. Neither can be undone.

| Setting | Default | Description |
|---|---|---|
| `parts_daily` / `parts_close` / `parts_intimate` / `parts_private` | built-in lists | The four tiers of body parts (multi-line, one per line). The part names are sent every turn with the tool declaration, so going over the limit is an error rather than a truncation — a part that was cut off is invisible to the model while you believe you configured it |
| `familiarity_pace` | Medium | How fast the stages advance: slow (counts halve) / medium / fast (counts double). At the middle setting, 1 time is the first, 2-3 unfamiliar, 4-9 getting used to it, 10-19 familiar, 20 and up second nature |
| `arousal_decay_per_hour` | 30 | Points of arousal drifting toward 0 per hour; 0 means no decay |
| `fatigue_decay_per_hour` | 10 | Points of fatigue drifting toward 0 per hour; 0 means no decay |
| `state_max_delta_per_call` | 30 | The cap on one adjustment to arousal or fatigue; anything beyond is clamped and the model is told |
| `sleepiness` | On | Work out sleepiness from time awake and the time of day, and inject it |
| `sleepiness_onset_percent` | 50 | "Awake for a long time" only starts counting once context use reaches this share of the auto-compaction point; 100 = time of day only |
| `max_inject_bytes` | 2048 | The byte limit on injected contact records; past it, counts are dropped in favour of stages, and then parts are merged by stage |

## Mood (mood plugin)

The character's state should be changed by interaction and should also settle on its own. The mood runs from -100 to +100, with 0 as calm; the model reports a delta when something happens (a compliment, being ignored, a joke that went too far, meeting again after a long time), and it drifts back toward calm over time. On by default, hard-depends on `roleplay`.

- **Adjust first, then act**: this rule cannot be left out. The mood is injected at the start of a turn, and the tool's echo does not arrive until the model has finished writing. Without calling the tool first, the turn in which something harsh was said still answers with the previous turn's good mood, and the feeling lands one beat late.
- **Report a delta, not a target**: a little better is +10, quite upset is -35. At most one adjustment per turn, taking everything in that turn together.
- **A mood changes the expression, not the character**: the injected guidance states that a mood affects how much it talks, how forthcoming it is and how loose its movements are, not who it is and not the facts or its positions; and it asks that the mood never be stated as a conclusion (no lines like "my mood is currently -30", and no numbers reported).
- **Decay over time**: a number of points per hour toward 0, so no adjustment is needed just for "it should have got better by now". Set to 0 for no decay, and the mood stays wherever it was left.
- **Tool**: `adjust_mood` (reports the delta, echoing back the adjusted mood).
- **Reset in one click**: the gear on the settings page has "reset to calm", covering the separate copies each persona keeps.

| Setting | Default | Description |
|---|---|---|
| `decay_per_hour` | 5 | Points drifting back toward calm per hour; 0 means no decay |
| `max_delta_per_call` | 30 | The cap on the absolute value of one adjustment. Lower it to make feelings change gradually, so one sentence cannot go from happy to devastated |

- **Character state page and chat strip**: mood and its cause; set them to a value there or reset. The strip at the top of the chat shows the mood summary.
- **Kept for the Her day page**: one entry is recorded only when the mood changes band (the bands before and after plus the cause at the time), keeping the last 90 days and at most 600 entries, with expired entries removed at start-up. Each entry is contributed to the Her day page by the local calendar day it happened, worded in the current language as a band change; manual edits on the state page are recorded as well, and a corrupt history file is logged and restarted empty without affecting the current mood.

## Health (health plugin)

People catch a chill now and then, get headaches, eat something bad; a character is healthy forever — not by design, but because there is nowhere to record it. This plugin gives the character a state of health: whether it falls ill, with what, how badly, roughly for how long and how it is handling it, all judged and recorded by the model on the turn it happens, as the story requires. From there the severity rises, peaks and falls along an illness curve on its own, with recovery speed set by the treatment (toughing it out is slow, medicine is moderate, seeing a doctor is fast), computed from the time it was stored when it is read. The principle is that **code handles time and the model handles judgement**: this is not an illness simulator, there are no random events and there is no HP bar — what is injected each turn is a situation ("day 2 of a cold, gone from miserable to a little under the weather (took medicine), probably another two or three days"), not a number. On by default, hard-depends on `roleplay`.

- **Onset can be delayed**: rain in the afternoon, a headache in the evening. The model records "starts in a few hours" on the spot, and when the time comes the code posts a reason to speak, so the heartbeat brings a beat forward and the character says "my head is starting to hurt" itself. Recovering early withdraws the line that had not been said yet.
- **There are hard constraints**: no new condition may be registered for a while after recovery, there is a cap on how many are tracked at once, and the severity is capped at the tier you choose — all of it aimed at the model's appetite for drama. When something is refused, the rule is stated to the model, so it does not simply try again under another name.
- **There is an aftermath**: during the cooldown, "still a bit weak" is injected; for an equally long stretch after the cooldown, "catching cold easily lately" is, with susceptibility based only on what the plugin itself knows (having just recovered). Triggers like weather and fatigue are for the model to judge from context.
- **Only everyday ailments**: the criteria draw a red line — nothing requiring emergency care or hospitalization, and no using illness for drama. Its effects on mood and fatigue are not coupled in code; the criteria ask the model to express them with `adjust_mood` / `adjust_body_state` while registering. Guidance on being quiet and low on energy while ill is appended to the state block rather than made into a new mechanism.
- **Tools**: `set_condition` (record the name, the worst tier it will reach, how many hours until onset, how many days it runs and how it is being handled) and `update_condition` (change the treatment, adjust the severity, mark recovery). Stored once per visibility scope.
- **Status line and one-click clear**: while something is going on, `/status` gains a line "🤒 Body: …", and the gear on the settings page has "clear all conditions", which clears the recovery record and the course history along with it so the cooldown lifts, covering the separate copies each persona keeps. It cannot be undone.

| Setting | Default | Description |
|---|---|---|
| `cooldown_days` | 7 | Days after recovery before a new condition may be registered (1-60) |
| `max_conditions` | 2 | The most conditions tracked at once (1-3) |
| `max_severity` | Miserable | The severity ceiling: a little under the weather / miserable / laid up. Anything the model reports above it is clamped and the model is told |

- **Character state page**: conditions still running their course and how they are being handled; severity and care can be changed or the condition marked recovered there. A legacy client that submits severity alone is taken at its word; a full-form submission whose severity no longer matches the current band cannot be told apart from the course itself having crossed a band, so the page is asked to refresh.
- **Kept for the Her day page**: an onset is recorded at registration only when the condition starts right away (with severity and care); a delayed onset is recorded once its time comes, using the severity and care in effect then, and a condition cancelled before onset leaves neither an onset nor a recovery entry. A recovery is recorded when marked recovered by hand; a natural recovery not yet settled by a write is derived from the running course at query time without writing anything, then stored as history when the next write settles it, so it is never duplicated. Records keep the last 90 days, at most 600 entries, filtered and pruned by local calendar day (the whole boundary day is kept); each appears on its local calendar day, and when either the history or the condition file is unreadable it is logged and degraded while the other side keeps showing.

## Presence (presence plugin)

The scene and the posture used to be carried forward only by the model looking back at the most recent `【】` in the history, so one compaction or one new session cut the present off, and the clothes drifted further with every exchange while a character clearly in the kitchen was suddenly sitting on the edge of the bed. This plugin records the character's **presence** right now as a snapshot — where it is, what it is wearing, its posture and relative position, what it is doing, standing conditions ("only the bedside lamp is on; the window is open a crack") and its current sensory focus — injected as `[当下状态]` **last** in the per-turn state block, closest to where generation happens, so the acting continues from there. No settings. On by default, hard-depends on `roleplay`.

- **Pass only the fields that changed**: in `update_presence`, a non-empty value overwrites that field, an empty string clears it, and anything not mentioned stays as it was. Update it in passing when the presence changes (moved somewhere else, took a coat off, the light went out), at most once per turn.
- **Fields that have sat a while are timestamped**: a field untouched for more than half an hour is marked "recorded N ago", giving the model a cue for judging whether it has lapsed on its own (after a night's sleep, last night's posture no longer holds) without hanging a timestamp on every line.
- **Only observable facts about the present are recorded**, never feelings or inner life — those belong to `mood`. Stored once per visibility scope.
- **Clear in one click**: the gear on the settings page has "clear the presence", covering the separate copies each persona keeps. It cannot be undone.

- **Character state page**: location, attire, posture, current activity, and when it last changed; all six fields can be edited there (clearing one removes it).

## Style watch (style_watch plugin)

Whether the character has drifted used to be a matter of feel — there was no way to know how often "as an AI" or "I hope this helps" had shown up, and no long-run curve for reply length or the share of `【】` narration, so every prompt adjustment was made blind. This plugin turns that into numbers: after each turn, a set of pure regex rules (`internal/stylecheck`, zero model calls) checks the assistant's final text and tallies hits, character counts and narration share by day. **It only measures and records — it never rewrites a reply, never retries, and never tells the model** — numbers first, then the question of whether to intervene. On by default, hard-depends on `roleplay` (what it detects is assistant-speak inside roleplay; using lists and bold while writing code is correct).

- **The rules mirror roleplay's [自然表达]**: calling itself an AI / a language model / an assistant, boilerplate openers ("Sure, ", "Certainly!") and flattering ones, boilerplate closers ("I hope this helps", "let me know if you need anything else"), transition filler, "first… second…" enumeration, "not X, but Y", over-hedging, vague authority, pseudo-analysis, brochure adjectives, filler words, the thesis-and-summary sandwich, markdown headings / lists / bold, and emoji. Each has a stable id (such as `closing_cliche`) and a label; narration is exempt only from the "go easy on the ornament" family of rules. Hits are heuristic — read the trend, not the verdict.
- **One pattern set per language**: the rule ids and the tallies are shared, but what they look for is not. The Chinese set catches 「不是…而是…」 and 「值得一提的是」; the English set catches `It's not just X — it's Y`, `delve`, and a `Certainly,` opener, plus one rule that only makes sense in English — `em_dash`, the em dash used as rhetoric (Chinese uses 「——」 as ordinary punctuation, so it is not counted there). The two sets **run separately, by process language**, never merged: words like `robust` and `leverage` show up in Chinese replies too, and running both would invent hits in the Chinese statistics. The narration marker follows the language the same way — `【】` in Chinese, `*…*` in English — matching the marker roleplay's [互动演绎] gives the model.
- **Tallied by day, with humans and background separated**: heartbeat and scheduled-task turns are counted in their own column so they do not dilute the numbers for real conversation. The last 30 days are kept in `plugins/style_watch/stats.json` and survive a restart.
- **Status line**: one line in `/status` — "✍️ Style: 42 turns today, 3 assistant-speak hits (2 polite sign-offs, 1 bold), 58 characters on average, 23% narration" — or "no data today" when there is none.
- **Session notices**: on a hit, a line is left in the current session — "✍️ Style note: polite sign-off 'I hope this helps'" — with several hits in one turn merged into one. For your eyes only, never entering the model context; it can be turned off.
- **Tool**: `style_report` (one line per day for the last 7 days). The gear on the settings page has "view the 30-day report" and "clear the statistics" (for after a change of character or of prompts).
- **Character state page**: a read-only view of today's numbers for live conversation and background turns, including turn count, assistant-speak hits, average length and how much was acted out (not split by persona).

| Setting | Default | Description |
|---|---|---|
| `notify` | on | Write a session notice on a hit |
| `ignore_rules` | empty | One rule id per line; ignored rules are neither counted nor reported. A misspelled id is refused on save, with the available ones listed |

Which set of rules is used follows `lang:` in `config.yaml` (the system locale when it is not set) — the same value the character's own prompts follow.
