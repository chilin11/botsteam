package com.chi.botsteam.android;

import android.annotation.SuppressLint;
import android.view.View;
import android.widget.LinearLayout;

import java.util.ArrayList;
import java.util.List;

/** One message text. New text keeps the views of every unchanged block, so a streaming reply redraws only its open end. */
@SuppressLint("ViewConstructor")
final class MarkdownView extends LinearLayout {
    private final NativeUi ui;
    private final float size;
    private final MessageText.Links links;
    private final MarkdownBlocks source = new MarkdownBlocks();
    private List<MarkdownBlocks.Block> shown = new ArrayList<>();

    private MarkdownView(NativeUi ui, float size, MessageText.Links links) {
        super(ui.context); setOrientation(VERTICAL); this.ui = ui; this.size = size; this.links = links;
    }
    /** Shows texts one below the other in body, reusing the views already there. */
    static void bind(LinearLayout body, List<String> texts, NativeUi ui, float size, MessageText.Links links) {
        for (int i = 0; i < texts.size(); i++) {
            if (i == body.getChildCount()) {
                LayoutParams params = new LayoutParams(-1, -2); params.topMargin = ui.dp(2); body.addView(new MarkdownView(ui, size, links), params);
            }
            ((MarkdownView) body.getChildAt(i)).set(texts.get(i));
        }
        if (body.getChildCount() > texts.size()) body.removeViews(texts.size(), body.getChildCount() - texts.size());
    }
    private void set(String text) {
        List<MarkdownBlocks.Block> next = source.update(text);
        for (int i = 0; i < next.size(); i++) {
            MarkdownBlocks.Block block = next.get(i), before = i < shown.size() ? shown.get(i) : null;
            if (block.same(before)) continue;
            if (before != null) {
                if (MessageText.refill(ui, getChildAt(i), before, block, links)) continue;
                removeViewAt(i);
            }
            View view = MessageText.view(ui, block, i == 0, size, ui.ink, links); addView(view, i, view.getLayoutParams());
        }
        if (getChildCount() > next.size()) removeViews(next.size(), getChildCount() - next.size());
        shown = next;
    }
}
