package com.chi.botsteam.android;

import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;

/** Look only in the open drawer's visible view tree; a lookup never changes tabs. */
final class DrawerViews {
    private DrawerViews() {}

    static TextView text(View root, String label) {
        if (root == null || !root.isShown()) return null;
        if (root instanceof TextView && label.contentEquals(((TextView) root).getText())) return (TextView) root;
        if (root instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) root;
            for (int i = 0; i < group.getChildCount(); i++) {
                TextView match = text(group.getChildAt(i), label);
                if (match != null) return match;
            }
        }
        return null;
    }

    static View clickable(View label) {
        while (label != null && !label.isClickable() && label.getParent() instanceof View) label = (View) label.getParent();
        if (label == null || !label.isClickable() || !label.isEnabled()) throw new AssertionError("Drawer row is not clickable");
        return label;
    }
}
