// One request on stdin, one response on stdout. Never log payloads or capture to disk.
#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ImageIO/ImageIO.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#include <unistd.h>

static NSDictionary *fail(NSString *reason) { return @{@"ok": @NO, @"error": reason}; }
static NSDictionary *ok(void) { return @{@"ok": @YES}; }
// AXIsProcessTrusted returns Carbon Boolean (UInt8), not a JSON boolean.
static bool canPost(void) { return AXIsProcessTrusted() && CGPreflightPostEventAccess(); }
static NSDictionary *status(void) {
    return @{@"ok": @YES, @"supported": @YES, @"screen_recording": @(CGPreflightScreenCaptureAccess()),
             @"accessibility": @(canPost())};
}
static NSDictionary *request(NSString *kind, BOOL prompt) {
    NSString *pane = nil;
    if ([kind isEqual:@"screen"]) {
        if (!CGPreflightScreenCaptureAccess()) {
            if (prompt) CGRequestScreenCaptureAccess();
            if (!CGPreflightScreenCaptureAccess()) pane = @"Privacy_ScreenCapture";
        }
    } else if ([kind isEqual:@"accessibility"]) {
        if (!canPost()) {
            if (prompt) AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)@{(__bridge NSString *)kAXTrustedCheckOptionPrompt: @YES});
            if (!canPost()) pane = @"Privacy_Accessibility";
        }
    } else return fail(@"unknown permission");
    if (pane) {
        NSString *url = [@"x-apple.systempreferences:com.apple.preference.security?" stringByAppendingString:pane];
        if (![NSWorkspace.sharedWorkspace openURL:[NSURL URLWithString:url]]) return fail(@"unable to open the selected Privacy & Security pane");
    }
    return status(); // Requested != granted. Never synthesize a grant from the request result.
}

// No AX permission is needed to observe the active app. Query synchronously: this
// short-lived CLI has no AppKit main run loop to refresh cached activation notifications.
static pid_t liveForeground(void) {
    ProcessSerialNumber psn;
    pid_t pid = -1;
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    if (GetFrontProcess(&psn) != noErr || GetProcessPID(&psn, &pid) != noErr) return -1;
#pragma clang diagnostic pop
    return pid;
}
static NSString *liveBundle(pid_t pid) {
    return [NSRunningApplication runningApplicationWithProcessIdentifier:pid].bundleIdentifier;
}
// AX hit-testing respects input-transparent overlays; CG window bounds do not.
// With no point, query the actual keyboard-focused UI element's owner instead.
static pid_t liveInputOwner(const CGPoint *p) {
    AXUIElementRef system = AXUIElementCreateSystemWide();
    if (!system) return -1;
    CFTypeRef element = NULL;
    AXError e = p ? AXUIElementCopyElementAtPosition(system, p->x, p->y, (AXUIElementRef *)&element)
                  : AXUIElementCopyAttributeValue(system, kAXFocusedUIElementAttribute, &element);
    pid_t pid = -1;
    if (e == kAXErrorSuccess && element && CFGetTypeID(element) == AXUIElementGetTypeID())
        if (AXUIElementGetPid((AXUIElementRef)element, &pid) != kAXErrorSuccess) pid = -1;
    if (element) CFRelease(element);
    CFRelease(system);
    return pid;
}
// Hardware-only input clock: milliseconds since the user last moved, clicked or typed.
static double liveHIDIdleMS(void) {
    return CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateHIDSystemState, kCGAnyInputEventType) * 1000.0;
}
// Swapped only in the standalone event-construction test, never from request data.
static double (*hidIdleMS)(void) = liveHIDIdleMS;
static pid_t (*foreground)(void) = liveForeground;
static NSString *(*bundleForPID)(pid_t) = liveBundle;
static pid_t (*inputOwner)(const CGPoint *) = liveInputOwner;

static BOOL protectedBundle(NSString *identifier) {
    NSString *bid = identifier.lowercaseString;
    if (!bid.length) return YES; // unknown identity is not a safe input target
    for (NSString *prefix in @[@"com.chi.botsteam", @"com.apple.systempreferences", @"com.apple.systemsettings",
         @"com.apple.security", @"com.apple.coreservices.securityagent", @"com.apple.authorization",
         @"com.apple.coreservices.uiagent", @"com.apple.escrowsecurityalert", @"com.apple.netauthagent",
         @"com.apple.coreauth", @"com.apple.localauthentication", @"com.apple.loginwindow", @"com.apple.tcc",
         @"com.apple.usernotification", @"com.apple.notificationcenter", @"com.apple.authenticationservices"]) {
        if ([bid hasPrefix:prefix]) return YES;
    }
    return NO;
}
static NSString *unsafeInput(pid_t expected, const CGPoint *p) {
    if (expected <= 0 || foreground() != expected) return @"focus";
    if (protectedBundle(bundleForPID(expected))) return @"protected";
    return inputOwner(p) == expected && foreground() == expected ? nil : @"focus";
}

static NSDictionary *geometry(void) {
    CGDirectDisplayID did = CGMainDisplayID(); // menu-bar display, not the focused window's NSScreen
    CGRect rect = CGDisplayBounds(did);
    if (!did || !CGDisplayIsActive(did) || !CGPointEqualToPoint(rect.origin, CGPointZero) || CGRectIsEmpty(rect)) return nil;
    CGDisplayModeRef mode = CGDisplayCopyDisplayMode(did);
    if (!mode) return nil;
    size_t pw = CGDisplayModeGetPixelWidth(mode), ph = CGDisplayModeGetPixelHeight(mode);
    CGDisplayModeRelease(mode);
    pid_t pid = foreground();
    if (!pw || !ph || pid <= 0) return nil;
    return @{@"foreground_pid": @(pid), @"display_id": @(did), @"width": @(rect.size.width), @"height": @(rect.size.height),
             @"pixel_width": @(pw), @"pixel_height": @(ph), @"rotation": @(CGDisplayRotation(did))};
}

// macOS 14+: ask the compositor for one already downsampled image of this display.
API_AVAILABLE(macos(14.0))
static CGImageRef copyScreen(CGDirectDisplayID did, size_t w, size_t h) {
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    __block CGImageRef result = NULL;
    [SCShareableContent getShareableContentExcludingDesktopWindows:NO onScreenWindowsOnly:YES completionHandler:^(SCShareableContent *content, NSError *err) {
        for (SCDisplay *display in content.displays) {
            if (display.displayID != did || err) continue;
            SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:display excludingWindows:@[]];
            SCStreamConfiguration *cfg = [SCStreamConfiguration new];
            cfg.width = w; cfg.height = h; cfg.showsCursor = NO; cfg.scalesToFit = YES;
            [SCScreenshotManager captureImageWithFilter:filter configuration:cfg completionHandler:^(CGImageRef image, NSError *error) {
                if (image && !error) result = CGImageRetain(image);
                dispatch_semaphore_signal(sem);
            }];
            return;
        }
        dispatch_semaphore_signal(sem);
    }];
    if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 12 * NSEC_PER_SEC))) return NULL;
    return result;
}

// Only used before SCScreenshotManager existed; never retry capture using a different API.
static CGImageRef copyLegacyScreen(CGDirectDisplayID did, size_t w, size_t h) {
    CGImageRef full = CGDisplayCreateImage(did);
    if (!full) return NULL;
    CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    CGContextRef ctx = CGBitmapContextCreate(NULL, w, h, 8, 0, space, (CGBitmapInfo)kCGImageAlphaNoneSkipLast);
    CGColorSpaceRelease(space);
    CGImageRef result = NULL;
    if (ctx) {
        CGContextSetInterpolationQuality(ctx, kCGInterpolationHigh);
        CGContextDrawImage(ctx, CGRectMake(0, 0, w, h), full);
        result = CGBitmapContextCreateImage(ctx);
        CGContextRelease(ctx);
    }
    CGImageRelease(full);
    return result;
}

static NSDictionary *capture(int edge) {
    if (edge < 1 || edge > 1440) return fail(@"invalid capture size");
    if (!CGPreflightScreenCaptureAccess()) return fail(@"screen");
    NSDictionary *g = geometry();
    if (!g) return fail(@"main display unavailable");
    double w = [g[@"width"] doubleValue], h = [g[@"height"] doubleValue];
    double longest = MIN(edge, MAX([g[@"pixel_width"] doubleValue], [g[@"pixel_height"] doubleValue]));
    size_t iw = MAX(1, lround(w * longest / MAX(w,h))), ih = MAX(1, lround(h * longest / MAX(w,h)));
    CGDirectDisplayID did = [g[@"display_id"] unsignedIntValue];
    CGImageRef image;
    if (@available(macOS 14.0, *)) image = copyScreen(did, iw, ih);
    else image = copyLegacyScreen(did, iw, ih);
    if (!image) return fail(CGPreflightScreenCaptureAccess() ? @"native screen capture failed or timed out" : @"screen");
    NSDictionary *after = geometry();
    if (![g[@"foreground_pid"] isEqual:after[@"foreground_pid"]]) { CGImageRelease(image); return fail(@"focus"); }
    if (![g isEqual:after] || CGImageGetWidth(image) != iw || CGImageGetHeight(image) != ih) {
        CGImageRelease(image);
        return fail(@"geometry");
    }
    NSMutableData *jpeg = [NSMutableData data];
    CGImageDestinationRef dst = CGImageDestinationCreateWithData((__bridge CFMutableDataRef)jpeg, CFSTR("public.jpeg"), 1, NULL);
    BOOL saved = NO;
    if (dst) {
        CGImageDestinationAddImage(dst, image, (__bridge CFDictionaryRef)@{(__bridge NSString *)kCGImageDestinationLossyCompressionQuality: @0.7});
        saved = CGImageDestinationFinalize(dst);
        CFRelease(dst);
    }
    CGImageRelease(image);
    if (!saved || !jpeg.length) return fail(@"JPEG encoding failed");
    return @{@"ok": @YES, @"geometry": g, @"accessibility": @(canPost()), @"jpeg": [jpeg base64EncodedStringWithOptions:0]};
}

static BOOL post(CGEventRef event) {
    if (!event) return NO;
    CGEventPost(kCGHIDEventTap, event);
    CFRelease(event);
    return YES;
}
static BOOL mouse(CGEventType type, CGPoint p, CGMouseButton button, int count) {
    CGEventRef event = CGEventCreateMouseEvent(NULL, type, p, button);
    if (!event) return NO;
    CGEventSetFlags(event, 0);
    if (count) CGEventSetIntegerValueField(event, kCGMouseEventClickState, count);
    return post(event);
}
static BOOL number(id n) {
    return [n isKindOfClass:NSNumber.class] && CFGetTypeID((__bridge CFTypeRef)n) != CFBooleanGetTypeID() && isfinite([n doubleValue]);
}
static BOOL integer(id n, int min, int max) {
    return number(n) && [n doubleValue] == [n intValue] && [n intValue] >= min && [n intValue] <= max;
}
static BOOL point(id x, id y, NSDictionary *g, CGPoint *out) {
    if (!number(x) || !number(y)) return NO;
    *out = CGPointMake([x doubleValue], [y doubleValue]);
    return out->x >= 0 && out->x < [g[@"width"] doubleValue] && out->y >= 0 && out->y < [g[@"height"] doubleValue];
}
static NSDictionary *pointer(NSDictionary *a, NSString *op) {
    NSDictionary *g = geometry();
    NSDictionary *observed = a[@"geometry"];
    if (![observed isKindOfClass:NSDictionary.class] || !g) return fail(@"geometry");
    pid_t pid = [g[@"foreground_pid"] intValue];
    if (![g[@"foreground_pid"] isEqual:observed[@"foreground_pid"]]) return fail(@"focus");
    if (![g isEqual:observed]) return fail(@"geometry");
    CGPoint p, end = CGPointZero;
    if (!point(a[@"x"], a[@"y"], g, &p) || ([op isEqual:@"drag"] && !point(a[@"x2"], a[@"y2"], g, &end))) return fail(@"invalid coordinates");
    if ([op isEqual:@"click"] && (!integer(a[@"count"], 1, 2) || ![@[@"left", @"right"] containsObject:a[@"button"]])) return fail(@"invalid click");
    if ([op isEqual:@"scroll"] && (!integer(a[@"dx"], -50, 50) || !integer(a[@"dy"], -50, 50) || !([a[@"dx"] intValue] || [a[@"dy"] intValue]))) return fail(@"invalid scroll");
    if (!canPost()) return fail(@"accessibility");
    NSString *unsafe = unsafeInput(pid, &p);
    if (!unsafe && [op isEqual:@"drag"]) unsafe = unsafeInput(pid, &end);
    if (unsafe) return fail(unsafe);
    if (![g isEqual:geometry()]) return fail(@"geometry");
    if (!mouse(kCGEventMouseMoved, p, kCGMouseButtonLeft, 0)) return fail(@"move failed");
    if ([op isEqual:@"move"]) return ok();
    usleep(20000);
    if ((unsafe = unsafeInput(pid, &p))) return fail(unsafe); // hover may expose a new target
    if ([op isEqual:@"click"]) {
        BOOL right = [a[@"button"] isEqual:@"right"];
        CGMouseButton btn = right ? kCGMouseButtonRight : kCGMouseButtonLeft;
        for (int i = 1; i <= [a[@"count"] intValue]; ++i) {
            if (i > 1 && (unsafe = unsafeInput(pid, &p))) return fail(unsafe);
            if (!mouse(right ? kCGEventRightMouseDown : kCGEventLeftMouseDown, p, btn, i) ||
                !mouse(right ? kCGEventRightMouseUp : kCGEventLeftMouseUp, p, btn, i)) return fail(@"click incomplete");
            if (i < [a[@"count"] intValue]) usleep(50000);
        }
    } else if ([op isEqual:@"drag"]) {
        if (!mouse(kCGEventLeftMouseDown, p, kCGMouseButtonLeft, 1)) return fail(@"drag failed");
        BOOL complete = YES;
        CGPoint q = p;
        for (int i = 1; i <= 12; ++i) {
            q = CGPointMake(p.x + (end.x-p.x)*i/12, p.y + (end.y-p.y)*i/12);
            if ((unsafe = unsafeInput(pid, &q))) { complete = NO; break; }
            if (!mouse(kCGEventLeftMouseDragged, q, kCGMouseButtonLeft, 1)) { complete = NO; break; }
            usleep(12000);
        }
        if (unsafe || (unsafe = unsafeInput(pid, &q))) {
            // End only the original app's gesture; do not deliver mouse-up to a new owner.
            CGEventRef up = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseUp, q, kCGMouseButtonLeft);
            if (up) { CGEventPostToPid(pid, up); CFRelease(up); }
            return fail(unsafe);
        }
        if (!mouse(kCGEventLeftMouseUp, q, kCGMouseButtonLeft, 1) || !complete) return fail(@"drag incomplete");
    } else {
        CGEventRef e = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 2, -[a[@"dy"] intValue], -[a[@"dx"] intValue]);
        if (!e) return fail(@"scroll failed");
        CGEventSetLocation(e, p);
        CGEventSetFlags(e, 0);
        post(e);
    }
    return ok();
}
static BOOL key(pid_t pid, CGKeyCode code, CGEventFlags flags, const UniChar *chars, size_t n) {
    CGEventRef down = CGEventCreateKeyboardEvent(NULL, code, true), up = CGEventCreateKeyboardEvent(NULL, code, false);
    if (!down || !up) {
        if (down) CFRelease(down);
        if (up) CFRelease(up);
        return NO;
    }
    CGEventSetFlags(down, flags); CGEventSetFlags(up, flags);
    if (n) { CGEventKeyboardSetUnicodeString(down, n, chars); CGEventKeyboardSetUnicodeString(up, n, chars); }
    // A PID-addressed CGEvent can be accepted without reaching an AppKit field.
    // Use one foreground HID delivery after a final live focus check; never replay.
    if (foreground() != pid || inputOwner(NULL) != pid) { CFRelease(down); CFRelease(up); return NO; }
    post(down);
    if (!n) usleep(25000);
    post(up);
    if (!n) usleep(25000);
    return YES;
}
// Live user input wins over a standing grant. Input newer than this helper's own
// previous delivery (own_input_ago_ms) and inside the window means a person is active.
static BOOL userActive(NSDictionary *a) {
    if (!integer(a[@"user_idle_ms"], 1, 10000)) return NO;
    double idle = hidIdleMS();
    if (!isfinite(idle) || idle < 0 || idle >= [a[@"user_idle_ms"] doubleValue]) return NO;
    return !integer(a[@"own_input_ago_ms"], 0, INT_MAX) || idle + 100 < [a[@"own_input_ago_ms"] doubleValue];
}
static NSDictionary *run(NSDictionary *a) {
    NSString *op = a[@"op"];
    if ([@[@"open_app", @"move", @"click", @"drag", @"scroll", @"key", @"type"] containsObject:op] && userActive(a)) return fail(@"user_active");
    if ([op isEqual:@"status"]) return status();
    if ([op isEqual:@"request"]) return request(a[@"kind"], ![a[@"prompt"] isEqual:@NO]);
    if ([op isEqual:@"capture"] && integer(a[@"max_edge"], 1, 1440)) return capture([a[@"max_edge"] intValue]);
    if ([op isEqual:@"open_app"]) {
        NSString *name = a[@"app"];
        if (![name isKindOfClass:NSString.class] || !name.length || [name rangeOfString:@"\\A[\\p{L}\\p{N} ._()&+'-]{1,64}\\z" options:NSRegularExpressionSearch].location == NSNotFound) return fail(@"invalid application name");
        // App-name lookup (the public replacement API only accepts bundle identifiers).
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        NSString *path = [NSWorkspace.sharedWorkspace fullPathForApplication:name];
#pragma clang diagnostic pop
        if (![path.pathExtension.lowercaseString isEqual:@"app"]) return fail(@"application could not be opened");
        if (protectedBundle([NSBundle bundleWithPath:path].bundleIdentifier)) return fail(@"protected");
        if (![NSWorkspace.sharedWorkspace openURL:[NSURL fileURLWithPath:path]]) return fail(@"application could not be opened");
        return ok();
    }
    if ([@[@"move", @"click", @"drag", @"scroll"] containsObject:op]) return pointer(a, op);
    if ([op isEqual:@"key"] || [op isEqual:@"type"]) {
        if (!canPost()) return fail(@"accessibility");
        NSDictionary *observed = a[@"geometry"];
        if (![observed isKindOfClass:NSDictionary.class] || !integer(observed[@"foreground_pid"], 1, INT_MAX)) return fail(@"focus");
        pid_t pid = [observed[@"foreground_pid"] intValue];
        NSString *unsafe = unsafeInput(pid, NULL);
        if (unsafe) return fail(unsafe);
        if (![observed isEqual:geometry()]) return fail(@"geometry");
        if ([op isEqual:@"key"]) {
            if (!integer(a[@"code"], 0, 127) || !integer(a[@"flags"], 0, 0x9e0000) || ([a[@"flags"] intValue] & ~0x9e0000)) return fail(@"invalid key combination");
            return key(pid, [a[@"code"] intValue], [a[@"flags"] intValue], NULL, 0) ? ok() : fail(@"key failed");
        }
        NSString *text = a[@"text"];
        if (![text isKindOfClass:NSString.class] || !text.length || text.length > 4000) return fail(@"invalid text");
        // Unicode events avoid reading, replacing, or restoring the user's pasteboard.
        // Keep UTF-16 surrogate pairs together; long event strings are truncated by some apps.
        for (NSUInteger i = 0; i < text.length;) {
            UniChar chars[2] = {[text characterAtIndex:i++], 0};
            size_t n = 1;
            if (CFStringIsSurrogateHighCharacter(chars[0]) && i < text.length) chars[n++] = [text characterAtIndex:i++];
            if (foreground() != pid) return fail(@"focus");
            if (!key(pid, 0, 0, chars, n)) return fail(@"text delivery incomplete");
            usleep(1500);
        }
        return ok();
    }
    return fail(@"unknown operation");
}
int main(void) { @autoreleasepool {
    unsigned char buf[32768];
    size_t n = fread(buf, 1, sizeof(buf), stdin);
    id a = n < sizeof(buf) ? [NSJSONSerialization JSONObjectWithData:[NSData dataWithBytes:buf length:n] options:0 error:nil] : nil;
    NSDictionary *reply = [a isKindOfClass:NSDictionary.class] ? run(a) : fail(@"invalid request");
    NSData *data = [NSJSONSerialization dataWithJSONObject:reply options:0 error:nil];
    return data && fwrite(data.bytes, 1, data.length, stdout) == data.length ? 0 : 1;
} }
