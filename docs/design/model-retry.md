# Model request retries

Pi remains the only owner of the model/tool loop and model request retries. Go does not restart a task or create another Run to recover a transient provider error.

- All Runs, including delegated members, receive a private native Pi retry policy: **up to ten additional retries**, with **2/4/8 seconds then 8 seconds maximum** backoff for consecutive retryable model failures. A successful response resets Pi's consecutive-error counter; there is no cumulative task or SSH connection usage quota.
- Inner provider/SDK retries are disabled in that private policy so they cannot multiply the native attempt limit. Existing unrelated provider timeout and compaction settings are retained; the user's source settings and credentials are not modified.
- The pinned Pi classifies transient network errors, overload and temporary rate limits. Authentication/invalid-request errors and terminal billing/quota exhaustion are not reasons to repeat a paid request.
- A narrow extension compatibility hook makes CPA's `connection reset by peer` / `ECONNRESET` wording recognizable to this Pi's native `connection error` matcher. The hook does not implement a loop, change the error outcome to success or grant tool permissions.
- Retrying the incomplete model response retains successful tool results in the same Pi session. Already executed SSH Bash/file operations are **not replayed**. Uncertain tool delivery or missing remote cleanup proof still follows its existing quarantine/receipt rules; it is not a provider-retry case.
- Cancellation interrupts native backoff. After attempts are exhausted, the member fails normally and the existing Leader takeover policy applies.
- Chat displays attempt, maximum, delay and a fixed safe category only when Pi emits an actual retry event. Events are persisted for replay without raw provider messages, URLs or credentials.
- Failed partial assistant text is never promoted to a final successful reply. Task errors include only an allowlisted provider error kind and fixed recognized transport cause; raw provider responses, URLs, headers and echoed secrets are not copied into task errors.
- Retried requests may still incur provider charges, including any partial generation before the connection failed. This is bounded recovery, not a free retry guarantee.

Verification uses `TestBundledPiNativeTransientRetry`: the real bundled Pi with a loopback fake Anthropic endpoint and fake SSH-tool bridge checks successful recovery, exact exhaustion, non-retryable auth/quota, cancellation, retained tool results and exactly one tool execution. It does not contact a VPS or paid provider.
