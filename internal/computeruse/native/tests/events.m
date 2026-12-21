// Standalone test executable, never bundled. Inspect real Quartz events at the post boundary.
// The post call is replaced at compile time, so no event can reach the WindowServer via it.
#import <ApplicationServices/ApplicationServices.h>
#include <assert.h>
static CGEventRef recorded[32];
static int count;
static void recordEvent(CGEventTapLocation tap, CGEventRef event) {
    assert(tap == kCGHIDEventTap && count < 32);
    recorded[count++] = CGEventCreateCopy(event);
}
static void recordToPID(pid_t pid, CGEventRef e) { assert(pid == 74); recordEvent(kCGHIDEventTap, e); }
#define CGEventPostToPid recordToPID
#define CGEventPost recordEvent
#define CGPreflightPostEventAccess() true
#define AXIsProcessTrusted() true
#define main unusedDriverMain
#include "../helper.m"
#undef main

static pid_t front = 74, hit = 74, keyOwner = 74;
static double idleMS = 1e9;
static double fakeIdle(void) { return idleMS; }
static NSString *bundle = @"test.event-fixture";
static pid_t fakeFront(void) { return front; }
static pid_t fakeOwner(const CGPoint *p) { return p ? hit : keyOwner; }
static NSString *fakeBundle(pid_t pid) { assert(pid == front); return bundle; }
static void reset(void) { while (count) CFRelease(recorded[--count]); }
static void check(NSDictionary *payload) { assert([run(payload)[@"ok"] isEqual:@YES]); }
int main(void) { @autoreleasepool {
    foreground = fakeFront; bundleForPID = fakeBundle; inputOwner = fakeOwner; hidIdleMS = fakeIdle;
    NSDictionary *g = geometry(); // Only display metadata is real; no AX queries or screen pixels.
    assert([g[@"foreground_pid"] intValue] == 74);
    NSDictionary *k = @{@"op":@"key", @"code":@1, @"flags":@(kCGEventFlagMaskCommand | kCGEventFlagMaskShift), @"geometry":g};
    check(k);
    assert(count == 2 && CGEventGetType(recorded[0]) == kCGEventKeyDown && CGEventGetType(recorded[1]) == kCGEventKeyUp);
    assert(CGEventGetIntegerValueField(recorded[0], kCGKeyboardEventKeycode) == 1);
    assert(CGEventGetFlags(recorded[0]) == (kCGEventFlagMaskCommand | kCGEventFlagMaskShift)); reset();

    NSDictionary *text = @{@"op":@"type", @"text":@"桌🙂", @"geometry":g};
    check(text);
    NSMutableString *typed = [NSMutableString new];
    for (int i = 0; i < count; i += 2) {
        UniChar chars[8]; UniCharCount len = 0;
        CGEventKeyboardGetUnicodeString(recorded[i], 8, &len, chars);
        [typed appendString:[NSString stringWithCharacters:chars length:len]];
    }
    assert(count == 4 && [typed isEqual:@"桌🙂"]); reset();

    assert(g && [g[@"width"] doubleValue] > 20 && [g[@"height"] doubleValue] > 20);
    NSMutableDictionary *a = [@{@"op":@"click", @"button":@"left", @"count":@2, @"x":@10, @"y":@15, @"geometry":g} mutableCopy];
    check(a);
    assert(count == 5 && CGEventGetType(recorded[0]) == kCGEventMouseMoved && CGEventGetType(recorded[4]) == kCGEventLeftMouseUp);
    assert(CGEventGetIntegerValueField(recorded[4], kCGMouseEventClickState) == 2 && CGPointEqualToPoint(CGEventGetLocation(recorded[4]), CGPointMake(10, 15))); reset();
    a[@"button"] = @"right"; a[@"count"] = @1; check(a);
    assert(count == 3 && CGEventGetType(recorded[1]) == kCGEventRightMouseDown && CGEventGetType(recorded[2]) == kCGEventRightMouseUp); reset();
    a[@"op"] = @"drag"; a[@"x2"] = @19; a[@"y2"] = @20; check(a);
    assert(count == 15 && CGEventGetType(recorded[2]) == kCGEventLeftMouseDragged && CGPointEqualToPoint(CGEventGetLocation(recorded[14]), CGPointMake(19, 20))); reset();
    a[@"op"] = @"scroll"; a[@"dx"] = @-2; a[@"dy"] = @3; check(a);
    assert(count == 2 && CGEventGetType(recorded[1]) == kCGEventScrollWheel);
    assert(CGEventGetIntegerValueField(recorded[1], kCGScrollWheelEventDeltaAxis1) == -3 && CGEventGetIntegerValueField(recorded[1], kCGScrollWheelEventDeltaAxis2) == 2); reset();
    // Same geometry, changed active process or foreign AX target: zero posts, including move.
    a[@"op"] = @"click";
    front++; assert([run(a)[@"error"] isEqual:@"focus"] && [run(k)[@"error"] isEqual:@"focus"] && [run(text)[@"error"] isEqual:@"focus"] && !count); front--;
    hit++; assert([run(a)[@"error"] isEqual:@"focus"] && !count); hit--;
    keyOwner++; assert([run(k)[@"error"] isEqual:@"focus"] && !count); keyOwner--;
    for (NSString *blocked in @[@"com.chi.botsteam", @"com.apple.systempreferences", @"com.apple.SecurityAgent", @"com.apple.CoreAuthUI", @"com.apple.tcc.AuthorizationPromptService", @"com.apple.coreservices.uiagent"]) {
        bundle = blocked;
        assert([run(k)[@"error"] isEqual:@"protected"] && [run(text)[@"error"] isEqual:@"protected"] && [run(a)[@"error"] isEqual:@"protected"] && !count);
    }
    assert([run(@{@"op":@"type", @"text":@"x"})[@"error"] isEqual:@"focus"] && !count);
    // Live user input inside the window wins over a standing grant; this helper's own
    // previous delivery (as old as the HID clock) does not count as the user.
    bundle = @"test.event-fixture";
    NSMutableDictionary *guarded = [k mutableCopy]; guarded[@"user_idle_ms"] = @1000;
    idleMS = 200; assert([run(guarded)[@"error"] isEqual:@"user_active"] && !count);
    guarded[@"own_input_ago_ms"] = @900; assert([run(guarded)[@"error"] isEqual:@"user_active"] && !count);
    guarded[@"own_input_ago_ms"] = @250; check(guarded); assert(count == 2); reset();
    idleMS = 1500; [guarded removeObjectForKey:@"own_input_ago_ms"]; check(guarded); reset();
    idleMS = 200; check(k); reset(); // an individually approved action is not gated
    idleMS = 1e9;
    a[@"op"] = @"move"; a[@"geometry"] = @{@"foreground_pid":@74};
    assert([run(a)[@"error"] isEqual:@"geometry"] && !count);
    puts("Native events, PID binding, foreign hit and protected-target rejection, user-activity yield passed; zero OS posts.");
    return 0;
} }
