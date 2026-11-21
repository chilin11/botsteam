# Subscription sign-in (OAuth providers)

Settings → Providers → add → **用订阅登录 / Sign in with a subscription** lets a
user connect ChatGPT Plus/Pro (`openai-codex`), Claude Pro/Max (`anthropic`),
GitHub Copilot, Kimi Code and Grok (`xai`) without an API key. It follows
PI-Desktop: the bundled Pi owns every provider's OAuth flow; BotsTeam relays
the steps and decides which models Bots may use.

## Flow

1. `POST /api/subscriptions/{id}/login` starts native `pi auth login <id>` on a
   pseudo-terminal (`internal/piruntime/oauth_login.go`, `pty_*.go`). Pi needs
   an interactive terminal; there is no RPC login.
2. The backend parses Pi's terminal output into steps: sign-in URL, device code
   (`Open <uri> and enter code: <code>`) and the open prompt (pasted code or
   redirect URL, Copilot Enterprise domain). `GET /api/subscription-logins/{id}`
   is polled by the UI; `…/input` answers the prompt; `…/cancel` sends Ctrl-C,
   then SIGTERM/SIGKILL. A sign-in times out after 10 minutes. One sign-in per
   agent directory at a time (loopback callback ports would collide).
3. Pi never opens a browser itself: a no-op `open`/`xdg-open` shim is first on
   `PATH`. The desktop app opens the page once via `openWebExternal`; a plain
   browser shows the link (pop-up blocking). If the loopback callback cannot be
   reached (remote browser), the user pastes the address-bar URL.
4. Success = exit 0 **and** an `oauth` credential for the provider in
   `<agentDir>/auth.json`. The UI then lists the subscription's models
   (`GET /api/subscriptions/{id}/catalog`, RPC `get_available_models` with
   `PI_OFFLINE=1`, i.e. the bundled catalog Runs also use), pre-selects up to
   three models that have catalog hints, and saves only on an explicit
   **保存模型** (`POST /api/subscriptions/{id}/models` → `subscriptions.json`).

## Credentials and refresh

- Tokens live only in `<agentDir>/auth.json` (0600), written by Pi.
  `subscriptions.json` holds model metadata, never tokens; API responses expose
  only `signedIn`.
- Pi refreshes OAuth tokens itself inside `credentials.modify`, under a
  proper-lockfile lock that resolves symlinks, re-reading the file and
  refreshing only if still expiring, then writing **in place**.
- Every Pi process BotsTeam starts therefore gets `auth.json` as a **symlink**
  to the central file (Run snapshots in `isolation.go`; login, catalog and
  sign-out in throwaway dirs). A refresh — which may rotate the refresh token —
  is never lost in a private copy, and parallel Runs share one lock. Where a
  symlink cannot be created the Run falls back to the old copy.
- Sign-out runs `pi auth logout <id>`; it removes the local credential, does not
  revoke the grant at the provider, and keeps the model selection for the next
  sign-in. Signed-out subscriptions disappear from `/api/models` and Bot pickers.

## Safety rules

- A `models.json` provider with the same ID would receive the OAuth token at
  its own base URL (Pi prefers the stored credential). Sign-in is refused (409)
  while such a provider exists, the chooser tile is disabled, and saving a key
  provider under a signed-in subscription ID is refused (409).
- Subscription providers are excluded from image generation (no HTTP key path).
- Anthropic: third-party harness usage of a Claude subscription is billed as
  per-token "extra usage", not plan limits (Pi's own warning); the panel says so.

## Limits

- Windows: no ConPTY yet (os/exec cannot pass a pseudo-console attribute), so
  sign-in reports unsupported there; already stored credentials still work.
- Real provider sign-ins and refreshes need real accounts; tests cover the Pi
  prompts, cancel, catalog, sign-out and the symlinked write path with fakes.
