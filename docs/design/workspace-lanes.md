# Workspace scheduling and concurrency

Independent conversations can run concurrently in the same canonical local workspace or on the same SSH authority. Normal workspace reservations are accounting, not exclusive locks. Same-conversation turn ordering, task dependencies and the global execution-slot limit still apply. Interval Loop ticks reserve a free slot without queueing or replaying missed ticks, even when another run uses the same workspace.

SSH cleanup is separate: an unknown remote process is fenced in memory as soon as cleanup cannot be confirmed, and in persistent storage when the state update succeeds. The authority remains quarantined and its slot retained until a confirmed receipt or an audited external cleanup acknowledgement. If persistence fails, restart recovery treats unfinished remote executions as unknown. Runs already admitted before an unknown state is observed are not automatically stopped.

## Concurrency is not authorization

This scheduling change does not grant permission or classify requests as read-only. Native file writes still use per-file ownership and version checks; permission prompts follow existing project grants. A conflict is rejected, not silently overwritten. Shell, plugins and MCP retain their existing grants, run with host privileges, and are not an OS sandbox or covered by native per-file claims. In particular, deletion through shell is not automatically subject to a per-file prompt or claim. An inspection request is not consent to delete files.

Concurrent scans are live observations, not atomic snapshots; files changing during a scan may affect its results.
