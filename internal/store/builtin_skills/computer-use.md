# Computer Use（macOS 桌面观察与操作）

Use this only when the task genuinely needs a desktop GUI: verifying a native app window, operating an app with no CLI/API, or reproducing a visual bug outside the workbench preview. Prefer files, shell, tests and the workbench browser preview whenever they can answer the question — they are faster, cheaper and reproducible.

## Tools
- `computer_screenshot` — main display as a JPEG (long edge ≤1440 px). Returns `width/height` of the image and the real screen size in points. Requires the user's **Desktop observation** grant.
- `computer_action` — one real input step. The user can grant **Desktop control** once, for this run only, or for the project. Observation is a separate grant.
  - `click` / `double_click` / `right_click` / `move` — `x`, `y`
  - `drag` — `x`, `y` → `to_x`, `to_y`
  - `scroll` — `x`, `y`, `dy` (positive scrolls content down) / `dx`, lines ±50
  - `type` — `text` to enter in the focused field (Unicode)
  - `key` — `keys` such as `cmd+s`, `return`, `esc`, `tab`, `cmd+shift+4`, `left`
  - `open_app` — `app` name, e.g. `Safari`, `TextEdit` (no paths)
  - `wait` — `ms` 50–5000 for loading/animations

## Loop: observe → act → verify
1. Use `open_app` to bring the requested application forward if necessary, then `computer_screenshot`. Mouse and keyboard input must target the app observed in this run. Pointer coordinates are screenshot pixels (origin top-left).
2. Aim at the actual control. If an approval window took focus, do not type into it. Bring the intended app forward and re-observe. For a multi-step task the user may choose run-only observation and control instead of switching back for each step.
3. Perform one grounded action. Do not use Computer Use to approve permissions, including BotsTeam's own prompts.
4. After every meaningful action take a new screenshot and check the actual result. "Input delivered" is not success.
5. Re-screenshot after scrolling, window switches, dialogs or anything that may move the layout — old coordinates go stale.
6. If delivery or focus is uncertain, do not repeat the action. Observe its effect before deciding what to do next. Never replay a send, paste, purchase or delete on a guess.

## Safety
- Act only on apps/windows the user's request involves. Do not read or summarize unrelated private content visible on screen (mail, chats, notifications).
- Never type passwords, tokens or payment data or approve your own access. The user must handle security dialogs. Confirm destructive or externally visible actions with the user.
- Real input affects whatever is frontmost — the user may be using the machine. Keep sessions short.
- Screenshots go to the model provider. Mention this if the screen may contain sensitive data.

## Permissions & failures
- Use a local macOS project with a directory, a Bot with Computer Use enabled, and a model that accepts images. SSH does not control the local desktop.
- macOS consent is independent of project approval. If blocked, ask the user to open the local BotsTeam permission settings, check Screen Recording (observation) or Accessibility (input), and enable the missing item in System Settings. Recheck status after returning; restart BotsTeam if macOS asks. A request or opened pane does NOT mean access was granted. Do not retry in a loop.
- Denied approval means the user declined: do not retry the same action; explain and continue without it.
- Only the main display is captured. Report honestly what you could and could not verify.
