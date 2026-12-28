# Loop scheduling and dedicated sessions

## Reference and scope

This design borrows semantics, not implementation code:

- [Claude Code scheduled tasks](https://code.claude.com/docs/en/scheduled-tasks): `/loop` repeats a prompt on a cadence; the process must be running, a busy session does not run overlapping turns, and missed intervals are not replayed as a backlog. Documentation inspected 2026-11-03. The current documentation also describes self-paced loops; BotsTeam implements explicit fixed intervals here, not that separate feature.
- [Anthropic's open-source Ralph Loop](https://github.com/anthropics/claude-plugins-official/blob/a2e251d9b97b909bf728b3e84fc8d17e6aba0063/plugins/ralph-loop/README.md): continuous goal-directed iterations, optional user-chosen `--max-iterations`, and a completion signal. There is no built-in three-iteration restriction. BotsTeam retains explicit `BLOCKED` and missing-marker handling instead of repeatedly retrying an uncertain action.

BotsTeam provides two explicit modes, rather than conflating periodic checks with working continuously toward completion:

| Mode | First iteration | Next iteration | End |
| --- | --- | --- | --- |
| `count` | Immediately | After the previous task and all its children/processes settle | User-selected maximum consumed, optional early-stop condition reported met, manual stop, or an execution/cleanup problem |
| `interval` | After the selected interval (minimum one minute) | Next future cadence slot; no overlapping or catch-up iterations | Manual stop or an execution/cleanup problem; a successful individual check does **not** end the schedule |

Both modes accept an optional end time (`ends_at`): no iteration starts at or after it (a late fire after busy/sleep is judged by its actual start time); an iteration already running finishes normally, then the plan becomes `completed`. Creation rejects an end time not after the first run; an expired plan cannot be resumed.

Both modes also accept an optional usage limit (`max_tokens`; the panel asks in millions). After each settled iteration the tokens of its whole turn, every member included and with the same total the turn's usage panel shows, are added to `tokens_used`. Once that reaches the limit the plan pauses before the next iteration and gives the usual "Loop needs attention" notification. The running iteration is never cut off, so the total can end above the limit by up to one iteration. Resuming allows the same amount again. Usage a provider does not report cannot be counted, and plans without a limit do not track it.

There is no hard-coded 3/100-round cap or hidden schedule expiry. Count is a positive integer selected by the user; interval mode has no count cap. A stopped/cancelled iteration consumes its admitted count. Increasing an exhausted plan's budget means creating a new plan, not silently rewriting a frozen one.

The default is simple repetition, not goal-seeking: choose a saved workflow and a count/interval, or give a single Bot one per-run task. Workflow plans need no extra goal text; the server derives their iteration instruction from the frozen workflow name and steps. Optional workflow context can still be supplied. No completion criteria are required. The count-mode advanced option “stop early when a condition is met” sends nonempty `criteria`; otherwise `criteria` is empty. The new UI never sends a hidden condition for interval mode. Existing plans keep their saved criteria and behavior.

The backend must be running and the machine awake. On macOS BotsTeam prevents idle sleep while an iteration is working, but not between scheduled iterations, and a closed lid still sleeps. Missed intervals while busy, asleep or offline are skipped. This is not a cloud service, OS wake timer, arbitrary cron parser or real GitHub event subscription.

## Ownership and persistence

- `loop_jobs` stores immutable per-run instruction (`goal`), optional completion criteria, target Bot or frozen workflow/workspace and mutable scheduling state with revision CAS; no schema migration is needed for empty criteria. `max_tokens` is part of the frozen configuration; `tokens_used` is a column added to existing databases on start.
- Creating a plan atomically creates a **new, dedicated project conversation**. It never reuses an ordinary empty chat. Repetitions keep their own session history, but never enter a Bot's independent direct-chat namespace.
- Every fire creates a new root task in that conversation. `loop_job_runs` links task, plan and iteration, with uniqueness on task and plan/iteration. Task creation, audit, pointer, count and revision update commit in one transaction.
- An iteration uses the existing Pi execution, workspace lanes, usage accounting, handoffs and cancellation paths. Loop and Persist work, and every member under it (local or SSH), never waits for confirmation: `Engine.AutoApproveTask` marks the Run and the permission broker grants each request at once (shell, sudo, credential files, publishing, desktop control), still recording it in the audit. `ask_user` returns an automatic "decide yourself" reply. Role tool groups, read-only/review runs, protected paths and file conflicts are enforced as before; a sudo or SSH password that was never saved still has to be typed. Waiting for a timer holds no Pi process, run slot or workspace lane.
- A workflow fire runs exactly one full frozen DAG. Go fixes members and dependencies; the Leader may give optional contextual notes but cannot substitute a different workflow or start overlapping rounds. Subsequent fires are owned by the scheduler, not model promises.
- Ordinary conversation lists/default latest selection exclude Loop ownership, and the backend rejects ordinary root requests and steer targeting a Loop conversation. Open a Loop session to inspect its history or stop work, not to send unrelated chat messages. The “Needs your input” indicator is for outstanding requests only; automatically approved permissions and automatic `ask_user` replies require no action. Android lists Loop sessions with a "Loop" tag, a read-only composer and no rename/archive actions.
- `POST /api/loops` accepts a UUID `request_id`, mapped to `loop-<UUID>`. The same request returns its existing plan without another conversation or execution. Changed input with the same ID conflicts. After an uncertain response the UI only queries the result; it does not blindly repeat the write.

## Bot-created plans

A conversation's main Bot (root task in a project with a workspace; Leader or single Bot, local or SSH) gets `loop_list`, `loop_create` and `loop_stop` runtime tools, registered only when Go sets `BOTSTEAM_LOOP_TOOLS=1` and rechecked in Go on every call. Delegated members and Loop iterations never get them, so a plan cannot replicate itself. `loop_create` uses the same `CreateLoopJob` path as the panel: a single Bot (default: the caller) with a per-run task, or a saved workflow (name/ID) that runs in full each time; `every_minutes` or `runs`; optional `ends_at` (local time without offset, or RFC 3339), `max_tokens` and `stop_when` (count only). The request ID is derived from task + arguments, so a replayed call returns the same plan. The plan records `created_by_task_id` (the panel shows "Created by a Bot"); the HTTP API cannot set it. `loop_stop` pauses and stops a plan of the same project; only the user resumes. The tool description tells the model to create plans only on explicit user request. Go checks authorization separately.

`authorizeLoopCreate` runs before the tool creates a plan. In an ordinary chat, a role with Shell access uses normal terminal authorization: an applicable grant suffices, otherwise the user must approve. A role without Shell access must get explicit approval for each call. `AskOnce` uses `network` as the prompt category but ignores existing grants and permits only one-time consent. Persist runs retain automatic approval, and creating a plan directly in the Loop panel does not invoke this tool gate.

## Outcome and control

A settled iteration emits a durable `loop_outcome` enum based on the exact final `LOOP_STATUS` line. Scheduling never relies on a truncated summary or a streamed preview:

- `COMPLETE`: the model reports this iteration finished (or the configured criteria met). A count plan ends early **only when it has nonempty criteria**; without them it continues until its count is consumed. An interval plan always waits for its next fire.
- `CONTINUE`: the pass ended but more work remains. Count continues within the user's budget; interval waits for the next fire.
- `BLOCKED`, missing/invalid marker, execution failure (except the bounded reset below) or cancellation: pause for inspection. No automatic replay of tools or partially executed releases.
- A workflow step that fails or is stopped: the Leader still finishes that iteration (failed scope via the normal Leader takeover; the scheduled prompt explicitly allows only this exception to "do not do the steps yourself"). The plan then pauses **before the next iteration** with a reason naming the failed step, even if the Leader reported `COMPLETE`. Resume is explicit and starts a new iteration.

**Provider reset exception.** Only a normalized model/agent `quota` or `rate_limit` failure with a positive provider-supplied delay (at most six hours, or a lower configured limit) qualifies. Insufficient AI credits alone do not supply a reset. After Run cleanup, a single-task Loop with budget left emits `loop_reset_wait` (`code`, `reset_seconds`, `resume_at`), enters `waiting_quota_reset` and uses a cancellable timer with up to five seconds of bounded jitter. No quota polling or tool replay. The wait does not survive a backend restart.

Scheduled Loops use the committed `loop_outcome`, not assistant text. They persist `next_run_at`, `last_outcome` and `last_error`; count mode consumes the failed iteration, and interval mode skips forward to the first regular slot at or after reset. A second consecutive interval limit or a failed workflow step does not trigger another automatic wait. Stop, usage, iteration and end-time limits still apply.

Model completion is explicitly **not independent verification**. A local fixture release is not evidence that a real GitHub release succeeded.

Stop first persists the paused state, then cancels and drains the complete conversation (Leader and workflow children). Ordinary conversation/project stop also pauses matching schedules, even while idle. Interrupting an individual workflow child pauses the plan's future fires. Stale control revisions cannot resume a changed plan. Individual task retry cannot bypass scheduling; resume the plan explicitly after cleanup.

A future iteration is admitted only after the prior job, children and remote cleanup settle. Unknown remote execution retains its current pointer and blocks resume. Project workspace or configured workflow Leader changes pause the plan rather than silently retargeting it. Workflow template changes/deletion do not change an already frozen plan; missing members pause it.

On backend restart, ordinary task recovery interrupts in-flight work; the Loop pauses rather than replaying it. Idle future schedules remain saved. An overdue idle interval is rebased to a future time, with no replay of missed fires. Shutdown fences the scheduler before draining tasks or closing SQLite.

Active plans protect their conversation/project from deletion or archiving even while waiting. Paused/completed/exhausted plans may be removed with the existing conversation-history deletion path; project files, SSH credentials and Bot long-term memory remain outside this deletion scope.

## API and verification

- `GET /api/loops[?project_id=...]`
- `POST /api/loops`: `{request_id, project_id, goal, criteria, assigned_employee_id|workflow_id, mode, max_runs|interval_seconds, ends_at?, max_tokens?}`
- `POST /api/loops/{id}`: `{revision, active}` for stop/resume.

For `/api/loops`, `goal` is required for a single Bot but optional with `workflow_id`; `criteria` is optional. Empty criteria never imply a model-chosen stopping condition. Omitted workflow instructions are normalized against the frozen snapshot, including request-ID reconciliation after a template rename. The older single-task `POST /api/tasks` Loop contract is unchanged.

Focused checks:

```sh
go test -race -count=1 ./internal/store ./internal/engine -run 'LoopJob|LoopSchedule|ScheduledIteration|LoopTools|LoopEndTime|LoopUsage|LoopJobsGain'
go test -race -count=1 ./internal/api -run TestBundledScheduled
node --test scripts/loops-regression.test.cjs
```

The bundled-Pi fixture uses an isolated SQLite database, loopback fake model and local project only: five real iterations, count exhaustion, retained/isolated session history, periodic success without ending the plan, non-overlap, stop/resume, bad-outcome pause, and an actual issue → file fix → shell check → local release artifact workflow. It never connects to GitHub, calls a paid provider or publishes a real release.
