# Session continuity and cache diagnostics

## Preserve the BotsTeam architecture

Go remains the sole scheduling and permission authority, SQLite remains the durable task/event/handoff source, and the bundled Pi remains the sole coding/model-loop engine. Team and direct chats, configured per-Bot models/thinking, optional review, minimal delegation, parallel disjoint work and Leader takeover stay intact. There is no Claude CLI dependency, extra Router model, recursive delegation, automatic model switch, cache-warming inference, or second accounting ledger.

A session reuse decision is not proof of a provider cache hit. Cache reads/writes are still supplied by Pi's normalized usage. Final per-turn totals still use each Run's final run-scoped snapshot with continuation baselines; diagnostic events never contribute to those totals.

## Main chat survives Stop

Within one project conversation, Leader and the selected main Bot retain the main chat history across root tasks. A standalone Direct Bot retains its own project/Bot chat. Stop cancels the current execution (and its selected stop scope), not the conversation: it does not erase the JSONL, clear Context, or automatically resume stopped work. A subsequent user request starts a new task/Run while loading the existing native Pi history.

Root `c-` / `d-` histories, including local SSH `ssh-c-` / `ssh-d-`, do not expire through startup's idle-cache cleanup. The seven-day cleanup applies only to member/legacy caches; the one-hour member reuse ceiling is unchanged. Explicit new conversations remain isolated. Retained conversation history does not mean infinite model context: the configured model capacity and Pi's normal native compaction still apply.

Root chat history belongs to the **Bot**, not its model: `c-` is keyed by conversation + Bot and `d-` by project + Bot (plus the directoryless generation). Provider, model and reasoning are per-Run settings, so switching them — globally or via the conversation selector — continues the same Pi history with the newly selected model (and idle `/compact` compacts that Bot's history with the current selection). Earlier releases keyed these histories by Provider/model; on the first turn that needs one, the engine locates the previous turn's legacy checkpoint (probing its task snapshot, recorded Run models, the Bot's current setting and the catalog; newest checkpoint wins) and copies it once into the Bot location. Legacy files are never modified or deleted. If a project conversation's previous history truly cannot be found, the turn still fails explicitly rather than silently losing context; a standalone Direct chat, which has no "new conversation" escape, keeps the Bot's retained history instead. Member work-item histories remain bound to their exact Provider/model/system.

The explicitly opened right inspector presents a root chat as one continuous execution stream, appending its root tasks chronologically and retaining previous rows, tool expansion and reading position. Project/channel/conversation boundaries are enforced; standalone Direct histories are also bound to the Bot. Member inspection stays task-scoped and never includes a teammate's private execution stream. This display aggregation does not share mutable Pi sessions between Bots or change delivery/stop authority.

`TestBundledMainChatSurvivesStopAndNewTask` checks the shipped Pi with a loopback provider and isolated database for team, project-single-Bot and standalone Direct scopes: an actual tool-wait Stop, the same history file, prior user/assistant content in the next model request, a known native baseline and no old-work replay.

## Remote history must be verified on its host

A remote session has a local private checkpoint but its JSONL stays on the SSH host. Local JSONL absence must not turn a checkpointed remote session into a fresh prompt. A matching checkpoint selects a **candidate**, not proof of history.

For every resumed remote session, `SessionMustExist` is required. Before starting Pi the helper selects the exact `_<session_id>.jsonl`, rejects missing/ambiguous/nonregular histories, checks the native session header's ID and workspace, and requires a bounded confirmation that user history exists. Pi receives `--session <exact-file>`, not a broad ID lookup. A fresh remote session gets a new ID and cannot silently load an orphaned history. Failure is explicit: no local fallback, empty-history resume or automatic replay of work.

Only after startup succeeds does the engine read the real session statistics baseline, then append the incremental request. An unavailable baseline remains unknown rather than counting the previous session's cumulative usage as the new Run.

## Explicit work-item continuity

Ordinary independent Leader requests still isolate member histories. An explicit user **Continue** operation already creates an atomic `retry_of` / `replacement_task_id` pair. A member may reuse the original work-item key through that pair, with an eight-hop bound, only while all of these remain consistent:

- root Leader mode and identity;
- project, conversation and channel;
- frozen workspace identity, including SSH authority/root identity;
- member, Provider, model and fixed system prompt.

Every predecessor must be terminal, and both continuation links must agree. Broken, cyclic, overlong, reassigned or cross-scope chains remain isolated. This is not natural-language inference that every new message continues prior work.

The existing one-hour member idle ceiling remains a local reuse policy, not a provider TTL guarantee. Concurrent assignments retain task-private fallback and exclusive ownership of mutable JSONL through process teardown/event drain. Pi still owns native context compaction; no Go-generated compression loop is added. User stops and current permissions always override reuse.

## Incremental member deliveries

Leader resumes carry current child statuses, but only new/changed terminal delivery versions are injected again. Versions hash the persisted result/handoff; filtering occurs **before** the existing nine-delivery / 12 KiB prompt budget. Omitted items remain available through `task_result` and are not acknowledged.

A pending delivery cursor is not consumed when a prompt is merely accepted. The checkpoint advances only after the turn settles and local process/event cleanup and remote cleanup proof succeed. Cancellation, failure or unknown remote cleanup leaves it unchanged, preferring a possible duplicate over a lost delivery. Fresh history receives the bounded outcomes again. Takeover packets and user decisions retain their existing semantics and authorization boundaries.

## Diagnostics, not cache promises

`session_context` describes planned fresh/resume/delegation mode, bounded reason, work item, local/remote location, actual prompt byte count and baseline state. It contains no prompt body, private path or credential.

`model_observation` records bounded native request observations: protocol, system/tools hashes when known, request spacing, first-stream-event delay when observed, requested cache policy/breakpoint count, optional normalized usage and whether the response settled. The current Run capability owns attribution. Unknown observations are not zeros; duplicate/out-of-order reports cannot inflate usage or replace newer observations. The UI keeps one folded diagnostics item per Run and labels it as non-billing data.

The extensions do not rewrite provider payloads, force TTLs, retain denied permissions, or send inference to keep caches warm. OpenAI-style cache-key stability is not a substitute for checking Anthropic `cache_control`, content-block boundaries and gateway passthrough. A requested cache policy is not provider confirmation.

## Deliberately not included

- General active-Worker `steer` / durable inbox: requires separate input-consumption and result-attribution contracts; normal follow-ups retain existing queue semantics.
- Unconditional parent-context forks, cross-Bot/shared mutable history, global long TTL, or automatic model/effort changes.
- Automatic commits, generated progress files in user repositories, unbounded reviewer loops, or re-running unchanged full-project checks per member.

Verification uses temporary state, local fake providers and the bundled Pi where relevant. These checks do not establish live provider retention, actual gateway cache routing or a production SSH end-to-end result.

## Interleaved conversation turns

A task that yielded from its own private history keeps that history when another turn in the same conversation completes; it must not jump into that turn's shared history. A root task's private history follows its Bot across model changes; a member checkpoint's configuration key still binds it to the same Bot/Provider/model/system. If a new-turn prompt replaces an assembled prompt, its pending delivery cursor is cleared: only deliveries present in the actual sent prompt can later be acknowledged.
