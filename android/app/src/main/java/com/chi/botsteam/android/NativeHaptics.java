package com.chi.botsteam.android;

import android.content.Context;
import android.os.Build;
import android.os.SystemClock;
import android.view.HapticFeedbackConstants;
import android.view.View;

/** Deliberate gestures and acknowledged outcomes only; never stream/poll/replay notifications. */
final class NativeHaptics {
    private static final String PREFS = "native_interactions", KEY = "haptics";
    private static long lastTick = -1000, lastOutcome = -1000;
    private NativeHaptics() {}

    static boolean enabled(Context context) { return context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean(KEY, true); }
    static void setEnabled(Context context, boolean enabled) { context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean(KEY, enabled).apply(); }

    static void tick(View view) {
        emit(view, Build.VERSION.SDK_INT >= 34 ? HapticFeedbackConstants.SEGMENT_TICK : HapticFeedbackConstants.CLOCK_TICK, false);
    }
    static void confirm(View view) {
        emit(view, Build.VERSION.SDK_INT >= 30 ? HapticFeedbackConstants.CONFIRM : HapticFeedbackConstants.CONTEXT_CLICK, true);
    }
    static void reject(View view) {
        emit(view, Build.VERSION.SDK_INT >= 30 ? HapticFeedbackConstants.REJECT : HapticFeedbackConstants.LONG_PRESS, true);
    }
    private static void emit(View view, int feedback, boolean outcome) {
        if (view == null || !view.isAttachedToWindow() || !view.isShown() || view.getWindowVisibility() != View.VISIBLE || !enabled(view.getContext())) return;
        long now = SystemClock.uptimeMillis();
        // Coalesce nested click handlers, not the later server acknowledgement of that click.
        if (outcome ? now - lastOutcome < 140 : now - lastTick < 60) return;
        // No IGNORE_* flags and no Vibrator permission: Android's system setting remains authoritative.
        if (view.performHapticFeedback(feedback)) {
            if (outcome) lastOutcome = now; else lastTick = now;
        }
    }
}
