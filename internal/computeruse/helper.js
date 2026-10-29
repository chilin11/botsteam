// BotsTeam Computer Use helper (macOS JXA). Invoked by Go with one JSON argument.
// Coordinates are global screen points; Go converts from screenshot pixels.
ObjC.import('AppKit');
ObjC.import('CoreGraphics');
ObjC.bindFunction('CGPreflightScreenCaptureAccess', ['bool', []]);
ObjC.bindFunction('AXIsProcessTrusted', ['bool', []]);
ObjC.bindFunction('CGRequestScreenCaptureAccess', ['bool', []]);
ObjC.bindFunction('AXIsProcessTrustedWithOptions', ['bool', ['id']]);

const TAP = 0; // kCGHIDEventTap
const pt = (x, y) => $.CGPointMake(x, y);
const post = e => $.CGEventPost(TAP, e);
const mouse = (type, x, y, button) => $.CGEventCreateMouseEvent(null, type, pt(x, y), button);

function move(x, y) { post(mouse(5, x, y, 0)); }

function click(x, y, button, count) {
  const right = button === 'right';
  const down = right ? 3 : 1, up = right ? 4 : 2, btn = right ? 1 : 0;
  move(x, y);
  delay(0.05);
  for (let i = 1; i <= count; i++) {
    const d = mouse(down, x, y, btn), u = mouse(up, x, y, btn);
    $.CGEventSetIntegerValueField(d, 1, i); // kCGMouseEventClickState
    $.CGEventSetIntegerValueField(u, 1, i);
    post(d); post(u);
    if (i < count) delay(0.06);
  }
}

function drag(x, y, x2, y2) {
  move(x, y);
  delay(0.05);
  post(mouse(1, x, y, 0));
  const steps = 12;
  for (let i = 1; i <= steps; i++) {
    post(mouse(6, x + (x2 - x) * i / steps, y + (y2 - y) * i / steps, 0)); // left dragged
    delay(0.015);
  }
  post(mouse(2, x2, y2, 0));
}

function scroll(x, y, dx, dy) {
  move(x, y);
  delay(0.05);
  // Line units; positive model dy scrolls content down (wheel moves "up" in CG terms).
  post($.CGEventCreateScrollWheelEvent(null, 1, 2, -dy, -dx));
}

function key(code, flags) {
  const d = $.CGEventCreateKeyboardEvent(null, code, true), u = $.CGEventCreateKeyboardEvent(null, code, false);
  $.CGEventSetFlags(d, flags); $.CGEventSetFlags(u, flags);
  post(d); post(u);
}

// Unicode-safe typing via paste; the previous plain-text clipboard is restored.
function paste(text) {
  const pb = $.NSPasteboard.generalPasteboard;
  const previous = pb.stringForType($.NSPasteboardTypeString);
  const hadText = previous && !previous.isNil() && typeof previous.js === 'string';
  pb.clearContents;
  pb.setStringForType($(text), $.NSPasteboardTypeString);
  delay(0.05);
  key(9, 1 << 20); // cmd+v
  delay(0.35);
  pb.clearContents;
  if (hadText) pb.setStringForType(previous, $.NSPasteboardTypeString);
  return hadText;
}

function run(argv) {
  const a = JSON.parse(argv[0] || '{}');
  switch (a.op) {
    case 'info': {
      const s = $.NSScreen.mainScreen, f = s.frame;
      return JSON.stringify({ width: f.size.width, height: f.size.height, scale: s.backingScaleFactor,
        screen_recording: $.CGPreflightScreenCaptureAccess(), accessibility: $.AXIsProcessTrusted() });
    }
    case 'request': {
      // Shows the system consent alert (macOS only shows it until the user answers once).
      const granted = a.kind === 'screen' ? $.CGRequestScreenCaptureAccess()
        : $.AXIsProcessTrustedWithOptions($({ AXTrustedCheckOptionPrompt: true }));
      return JSON.stringify({ ok: true, granted: granted });
    }
    case 'move': move(a.x, a.y); break;
    case 'click': click(a.x, a.y, a.button, a.count || 1); break;
    case 'drag': drag(a.x, a.y, a.x2, a.y2); break;
    case 'scroll': scroll(a.x, a.y, a.dx || 0, a.dy || 0); break;
    case 'key': key(a.code, a.flags || 0); break;
    case 'paste': return JSON.stringify({ ok: true, clipboard_restored: paste(a.text) });
    default: throw new Error('unknown op');
  }
  return JSON.stringify({ ok: true });
}
