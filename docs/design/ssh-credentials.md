# SSH credentials and managed sudo

## User experience

- Successful SSH passwords and private-key passphrases are automatically saved locally. Reconnect defaults to saved credentials with its input hidden and disabled; only an explicit “Use different credentials” choice allows an entered value to override the vault. Saved credentials are read only after SSH host-key verification. A key passphrase is not the login password; App-managed keys use their stored random passphrase. No automatic connection retry occurs after an authentication failure.
- Records live in `Desktop/ssh-credentials.json`. **macOS** encrypts new records with a random AES-256-GCM key in the owner-only `Desktop/ssh-vault.key` (user decision, 2026-11): reading saved credentials never raises a Keychain prompt, so reconnect also works when nobody is at the Mac (e.g. from the phone). This is file-permission protection, comparable to an unencrypted `~/.ssh` key: other processes of the same OS account, or a backup containing both files, can recover the secrets. Older Keychain (`safeStorage`) records still decrypt; the first successful read re-encrypts all of them locally, after which the Keychain is no longer used for SSH credentials. The key file is never regenerated over existing data; a missing or unsafe key is reported as unavailable storage. **Windows** keeps Electron `safeStorage` (DPAPI) and **Linux** accepts only a recognized secure synchronous backend, never `basic_text` or `unknown`.
- If the desktop vault is unavailable, a successful credential is retained only in backend memory for this App session. Connection status distinguishes `saved`, `session`, and `forgotten`. No plaintext credential file is written. Private key contents are not persisted.
- Settings can forget all credentials for a saved host account, even while disconnected. Existing SSH connections stay alive. Account deletion invalidates pending input and fences in-flight authentication from saving an old password again. Failure to delete the desktop ciphertext is reported, never called success.
- App updates must retain the signing identity and the existing vault/key files. An older macOS Keychain item may still require one explicit **Always Allow** for `BotsTeam Safe Storage` after moving from ad-hoc to stable signing. Allow it with the Mac login password, then reconnect with the passphrase field blank; do not delete the item or regenerate the SSH key. A vault read failure is reported as a storage/unlock problem, not a wrong private-key passphrase.
- App-owned passwordless keys require a durably saved random passphrase before creation. Existing locked/invalid identities are preserved on read failures; setup never silently replaces them or downgrades a new key to unencrypted storage. Plain imported/legacy keys do not need a vault lookup.

## Managed sudo

The SSH `bash` tool accepts optional `sudo: true`. `command` is the entire root command, without an embedded `sudo` prefix. Normal Bash execution remains unchanged and does not accept arbitrary interactive stdin.

- Go asks for the separate `sudo` capability, scoped by project and the existing remote root identity. The default trusted/Shell preset does not include sudo. The user can explicitly persist this capability through the normal approval UI. This is not a sandbox or a general sudo restriction: approved Shell commands can already use any privileges available to their OS account (including NOPASSWD).
- The helper directly launches absolute `/usr/bin/sudo -k -S ... -u root -H -- <installed-helper> sudo-exec ...`; it does not rewrite arbitrary shell syntax or intercept generic `password:` output. The operation requires a sudo policy permitting this root helper/command, not merely a narrow allowlist for e.g. `/usr/bin/apt`.
- Only the helper's random, process-bound sudo prompt triggers credential delivery. A saved sudo credential is preferred; otherwise the SSH login password is tried once. An explicitly rejected credential can be replaced once through a dedicated masked input. The command is not restarted. Policies allowing only one password attempt may terminate sudo before replacement; the user must start a new approved tool call.
- The password travels through the authenticated, frozen Run/nonce/epoch-bound SSH helper protocol and an anonymous pipe to sudo. It is not an argument, environment variable or temporary file. Secret bytes are bounded; sudo passwords with NUL/newlines or more than 1024 UTF-8 bytes are unsupported.
- After authentication the elevated helper waits for START from its unprivileged parent, then owns and supervises the root command group. The command has null stdin and does not inherit the lifetime/password pipe. EOF or termination stops the group. Only an explicit elevated cleanup marker plus outer supervision permits `confirmed`; missing proof stays `unknown` and retains existing quarantine. Escaped setsid processes, daemons/services and external side effects are not rolled back or covered by group cleanup.
- NOPASSWD needs no credential lookup or prompt. Authentication success is distinct from command exit status. Successful passwords are saved even if the root command exits nonzero, provided the result carries authentication proof.
- The dedicated credential UI is not `ask_user`. It shows the host/account and command, preserves input during polling, clears submitted text, and never automatically resubmits after a lost acknowledgement. Run cancellation, timeout or disconnection removes the prompt; old answers are rejected. Waiting for input counts toward the tool timeout (120 seconds by default).

## Secret boundary

The `/api/credential-host/*` mailbox is independent of Browser command queues and does not cache replies or persist requests. It requires the private desktop host token and real loopback/non-proxied access; UI cookies, Bot run tokens and remote HTTPS/LAN identities cannot use it. Only pending metadata and input/cancel routes are available to the authenticated UI. No API returns stored plaintext to the renderer or model. Submitted passwords are not task events, chat messages, SQLite rows or localStorage entries.

Credentials are scoped to hostname/port/user/verified host-key fingerprint/purpose (plus selected key path for passphrases). The encrypted payload includes and checks its scope to reject swapped ciphertext. A supplied password is persisted only after a successful SSH handshake. Ordinary project profile records remain nonsecret.

This protects against accidental disclosure through the model, task history, logs and insecure storage. It does not defend against a compromised trusted SSH host, an administrator, arbitrary approved root commands, or other same-user processes that can inspect application memory. Immutable JS/Go strings cannot be guaranteed to be erased immediately.

## Deliberate first-version limits

No full PTY, requiretty bypass, interactive installer, MFA/OTP cache, generic password sniffing, remote credential export, or server sudo-policy edits. Unknown outcomes are not retried. Other credential protocols require their own explicit integration; they must never reuse the ordinary model question path.

## References

Design patterns were compared with PI-Desktop 0.21's SSH login askpass and safeStorage persistence, Git Credential Manager's platform credential stores, Ansible's managed sudo/password prompt flow and limited authentication retries, and Cline's terminal integration. No external implementation was copied into this module.
