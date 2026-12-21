# macOS Computer Use native driver

`New()` executes only the bundled sibling `BotsTeam-computer-use` next to the backend. Each screenshot or input is one subprocess (JSON over stdin/stdout); `wait` launches none. Screenshots are JPEGs in memory. The service retains the display geometry and observed foreground PID, not the image. Quartz Unicode input leaves the clipboard alone. An acknowledgement means submitted, not verified.

Live user input wins. When an action runs under a standing grant (project policy or "allow for this run") rather than an approval of that exact action, Go sends `user_idle_ms` (1000) and, after any earlier input, `own_input_ago_ms`. The helper reads the hardware-only HID clock and refuses with `user_active` when a person moved, clicked or typed inside the window and after this helper's own previous delivery. Nothing is posted; Go drops the frame so the model must wait and re-observe. The check runs once before an operation, not between the characters of one `type`.

`Status(ctx)` is a passive TCC preflight. After broker approval a missing system permission can trigger `RequestPermissionOnce` once per backend session. An explicit settings click uses `RequestPermission` and may reopen the missing pane. All paths re-read real state, never infer grants or replay input. A missing helper or malformed response is an error, not a denial. Unsupported hosts advertise `supported:false` and never invoke the helper.

## Build and safe checks (no installation or GUI operations)

From the repository root on macOS with Command Line Tools and a macOS 14+ SDK:

```sh
out=$(mktemp -d)
compile() {
  xcrun --sdk macosx clang -O2 -fobjc-arc -Wall -Wextra -Werror -mmacosx-version-min=12.0 \
    "$1" -framework AppKit -framework ApplicationServices -framework ImageIO -weak_framework ScreenCaptureKit -o "$2"
}
compile internal/computeruse/native/helper.m "$out/BotsTeam-computer-use"
printf '%s' '{"op":"status"}' | "$out/BotsTeam-computer-use"; printf '\n'
compile internal/computeruse/native/tests/events.m "$out/events"
"$out/events"
go test -race -c -o "$out/cu.test" ./internal/computeruse
BOTSTEAM_TEST_NATIVE_STATUS=1 "$out/cu.test" -test.v
go test -race ./internal/api -run TestComputerUseRequiresApprovalAndReturnsScreenshotImage
```

The event test constructs real CGEvents and inspects them in-process. Only that test binary replaces `CGEventPost` at compile time; it has no OS delivery path. It requires display metadata, but never reads screen pixels, requests permissions, launches apps, or posts input. Its Unicode, modifier, click-count, drag and scroll assertions are **not** evidence of delivery to another app.

For a source build, `go build -o "$out/BotsTeam-backend" .` puts both executables together. A plain `go run .` uses a transient executable directory and will not find a project-local helper. The normal release build `./scripts/build-app.sh` compiles the helper, stages it as `BotsTeam.app/Contents/Resources/BotsTeam-computer-use` (macOS only), and explicitly signs/verifies it as `com.chi.botsteam.computer-use`. End users need no compiler or separate tool. macOS 14+ uses ScreenCaptureKit single-image capture; earlier systems use the legacy CoreGraphics display capture. App/OS minimums are separate from the helper's deployment target. A signature is not a TCC grant. Preflighting from a shell can report the terminal/IDE's permissions rather than the packaged app's.

## Real desktop acceptance (manual, only with explicit authorization)

1. Use a disposable macOS VM with its **own logged-in GUI session**, no shared clipboard/folders, a blank unsaved TextEdit document and no sensitive windows. A separate `TMPDIR`, Go test process or application data directory does **not** isolate the desktop.
2. Launch the packaged app normally **inside the VM**. Use its settings to check status, request **only Screen Recording**, and confirm the Accessibility switch is untouched. If macOS requests a restart, relaunch and read status again. Approve observation through the normal broker and verify the main display JPEG (long edge ≤1440 px) against a known screen marker. Repeat for Accessibility with an explicit user click. Denial must submit no input; approving later must not replay it.
3. In the same test run, use `open_app` for TextEdit, then a fresh screenshot to locate the blank document. Approve **one** click and one `type` of `BotsTeam 你好🙂`. Inspect the document locally; the string must appear exactly once and the clipboard must remain unchanged. Test `key` with `cmd+a` and verify selection. Verify double-click selects a word, right-click opens its menu, drag selects a range and scroll moves a long document. Do not use save, quit, security dialogs or destructive shortcuts.
4. On a second display, verify capture still shows the main display. Changing main display, resolution, rotation or foreground app must invalidate input from the old frame. Try switching to System Settings after capture: no click or key should reach it. Within one application a changed layout still requires a new observation; process identity alone does not prove the control is unchanged.
5. Verify the actual result after every input. If a process times out or the response is lost, treat delivery as unknown: observe; **do not retry the input**. End the VM session without saving the document. Do not reset TCC, request grants, launch a target, capture or issue HID events on a daily-use desktop as a build check.
