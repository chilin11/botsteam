# Computer Use（macOS 桌面观察与操作）

Use this only when the task genuinely needs a desktop GUI: verifying a native app window, operating an app with no CLI/API, or reproducing a visual bug outside the workbench preview. Prefer files, shell, tests and the workbench browser preview whenever they can answer the question — they are faster, cheaper and reproducible.

## Tools
- `computer_screenshot` — main display as a JPEG (long edge ≤1440 px). Returns `width/height` of the image and the real screen size in points. Requires the user's **Desktop observation** grant.
- `computer_action` — one real input step, each approved by the user (**Desktop control**) unless the project already granted it:
  - `click` / `double_click` / `right_click` / `move` — `x`, `y`
  - `drag` — `x`, `y` → `to_x`, `to_y`
  - `scroll` — `x`, `y`, `dy` (positive scrolls content down) / `dx`, lines ±50
  - `type` — `text` is pasted into the focused field (Unicode safe; plain-text clipboard is restored)
  - `key` — `keys` such as `cmd+s`, `return`, `esc`, `tab`, `cmd+shift+4`, `left`
  - `open_app` — `app` name, e.g. `Safari`, `TextEdit` (no paths)
  - `wait` — `ms` 50–5000 for loading/animations

## Loop: observe → act → verify
1. `computer_screenshot` first. Coordinates are **pixels of the latest screenshot in this run**, origin top-left; the engine converts to screen points. Pointer actions fail until a screenshot exists.
2. Locate the target precisely (center of the button/field). If unsure, take a fresh screenshot instead of guessing.
3. Do one action at a time. Focus the right window first (`open_app` or click its title bar) before `type`/`key`.
4. After every meaningful action take a new screenshot and check the actual result. "Input delivered" is not success.
5. Re-screenshot after scrolling, window switches, dialogs or anything that may move the layout — old coordinates go stale.
6. Stop after 3 failed attempts at the same step and report what you saw instead of looping.

## Safety
- Act only on apps/windows the user's request involves. Do not read or summarize unrelated private content visible on screen (mail, chats, notifications).
- Never type passwords, tokens or payment data; never accept system security prompts, purchases, deletions or sends on the user's behalf unless explicitly requested.
- Real input affects whatever is frontmost — the user may be using the machine. Keep sessions short.
- Screenshots go to the model provider. Mention this if the screen may contain sensitive data.

## Permissions & failures
- macOS permissions cannot be granted by an app itself. On the first miss per launch BotsTeam automatically shows the system consent prompt and opens the matching System Settings pane — tell the user exactly which switch to turn on, then stop and wait; do not retry in a loop.
  - "Screen Recording permission is not granted" → Privacy & Security → Screen Recording → BotsTeam, then restart BotsTeam.
  - "Accessibility permission is not granted" → Privacy & Security → Accessibility → BotsTeam (effective immediately; retry once).
- Denied approval means the user declined: do not retry the same action; explain and continue without it.
- Only the main display is captured. Report honestly what you could and could not verify.
