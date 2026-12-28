package com.chi.botsteam.android;

import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import java.util.function.BooleanSupplier;

/** Owns scroll intent for one mounted transcript, not for the activity or the network session. */
final class TranscriptScroll extends ScrollView {
    private final NativeUi ui;
    private final LinearLayout timeline;
    private final BooleanSupplier restore;
    private final String latest, reply;
    final TextView jump;
    boolean moved;
    private boolean following = true, touching, layingOut, fresh;
    private View prependAnchor;

    TranscriptScroll(NativeUi ui, FrameLayout stage, LinearLayout timeline, BooleanSupplier restore) {
        super(ui.context);
        this.ui = ui; this.timeline = timeline; this.restore = restore;
        setFillViewport(true); setClipToPadding(false);
        setPadding(ui.dp(20), ui.dp(6), ui.dp(20), ui.dp(16));
        addView(timeline, new LayoutParams(-1, -2));
        stage.addView(this, new FrameLayout.LayoutParams(-1, -1));
        boolean zh = getResources().getBoolean(R.bool.ui_chinese);
        latest = zh ? "滚动到最新消息" : "Scroll to latest";
        reply = zh ? "有新回复" : "New reply";
        jump = ui.single("", 13, ui.accent); jump.setTypeface(NativeUi.medium());
        jump.setGravity(Gravity.CENTER); jump.setMinimumHeight(ui.dp(44));
        jump.setPadding(ui.dp(12), 0, ui.dp(12), 0);
        ui.press(jump, ui.pillBackground(22), 22); ui.floating(jump, 3);
        jump.setVisibility(GONE);
        FrameLayout.LayoutParams params = new FrameLayout.LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
        params.bottomMargin = ui.dp(3); stage.addView(jump, params); badge(false);
    }

    private int end() { return Math.max(0, timeline.getHeight() + getPaddingTop() + getPaddingBottom() - getHeight()); }
    boolean following() { return following; }
    void latest() {
        prependAnchor = null; following = true;
        if (!touching) scrollTo(0, end());
        if (fresh) badge(false);
        jump.setVisibility(GONE);
    }
    void newReply() { if (!following && !fresh) badge(true); }
    private void badge(boolean changed) {
        fresh = changed;
        FrameLayout.LayoutParams viewport = (FrameLayout.LayoutParams) getLayoutParams();
        viewport.bottomMargin = changed ? ui.dp(50) : 0;
        setLayoutParams(viewport);
        jump.setText(changed ? reply : "");
        jump.setCompoundDrawablePadding(changed ? ui.dp(6) : 0);
        ui.setStartIcon(jump, "arrow_down", changed ? ui.accent : ui.ink, 20);
        jump.setContentDescription(changed ? reply + " · " + latest : latest);
    }
    private void sync() {
        following = end() - getScrollY() <= ui.dp(8);
        if (following && fresh) badge(false);
        jump.setVisibility(following ? GONE : VISIBLE);
    }
    @Override protected void onScrollChanged(int x, int y, int oldX, int oldY) {
        super.onScrollChanged(x, y, oldX, oldY);
        if (!layingOut) sync();
    }
    @Override public boolean dispatchTouchEvent(MotionEvent event) {
        int action = event.getActionMasked();
        if (action == MotionEvent.ACTION_DOWN) touching = true;
        if (action == MotionEvent.ACTION_MOVE) moved = true;
        boolean handled = super.dispatchTouchEvent(event);
        if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL || !handled) {
            touching = false;
            if (following) latest();
        }
        return handled;
    }
    private View visibleRow(View skip) {
        int y = getScrollY() - timeline.getTop();
        for (int i = 0; i < timeline.getChildCount(); i++) {
            View row = timeline.getChildAt(i);
            if (row != skip && row.getHeight() > 0 && row.getBottom() > y) return row;
        }
        return null;
    }
    void beforePrepend(View earlier) { prependAnchor = visibleRow(earlier); }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        // Read the old bounds immediately before layout. A delayed scrollTo(oldY) can undo a newer swipe.
        View anchor = prependAnchor != null ? prependAnchor : following || touching ? null : visibleRow(null);
        prependAnchor = null;
        int y = getScrollY(), before = anchor == null ? 0 : anchor.getTop();
        layingOut = true;
        try {
            super.onLayout(changed, left, top, right, bottom);
            if (!restore.getAsBoolean() && !touching) {
                if (anchor != null && anchor.getParent() == timeline) scrollTo(0, y + anchor.getTop() - before);
                else if (following) scrollTo(0, end());
            }
        } finally { layingOut = false; }
        if (!touching) sync();
    }
}
