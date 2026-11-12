# Local workspace scheduling

A workspace lane identifies one canonical execution root, not the whole directory tree beneath it. Local roots are resolved with `Abs` and `EvalSymlinks` before admission.

- Distinct local project roots may run concurrently, including a parent root (for example Documents) and a project inside it. A child Run waiting for user input does not prevent the parent project from starting an inspection.
- The exact same canonical root still serializes separate conversations/turns. Sibling tasks in the same Leader dispatch group keep their existing parallel lane.
- The global execution-slot limit still applies. Timer-based Loop admission uses the same lane identity; it does not queue missed busy ticks.
- Directoryless chat keys remain chat-specific. SSH keys remain authority-wide and conservative, including retained unknown-cleanup reservations. This change does not relax remote quarantine.

## Concurrency is not authorization

This is a scheduling correction, not a new permission grant or a claim that a task is read-only. It does not classify natural-language requests or Shell commands.

- Native file writes still use global absolute-path ownership across live Runs, including different projects, and the existing file/version checks.
- Shell, plugins and MCP still use their existing explicit/persistent grants. They run as the host account and are not an OS sandbox; arbitrary command effects are not covered by native per-file ownership.
- An inspection request is not consent to delete files. This change neither writes permission policy nor automatically answers approvals/questions.
- Concurrent scans are live observations, not an atomic filesystem snapshot. Files changing during the scan may affect its totals.

## Bounded offline verification

The new parent/child admission regression fails under the former nested-root exclusion. An isolated Engine fixture confirms both projects reach execution preparation while the child remains active, without a model or real disk scan. The permission regression confirms that separate project IDs cannot bypass a live Run's claim on the same absolute file.

```sh
go test -race ./internal/engine ./internal/permissions -run 'Test(Nested|WorkspaceLocks|TeamSiblings|IntervalBusyFire|IntervalReservationReleased|ParallelRunsOwn|AbortedWrite|FailedWrite|Policy)' -count=1
```
