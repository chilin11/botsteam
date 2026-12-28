package com.chi.botsteam.android;

import android.graphics.Typeface;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.TextPaint;
import android.text.method.LinkMovementMethod;
import android.text.style.BackgroundColorSpan;
import android.text.style.ClickableSpan;
import android.text.style.ForegroundColorSpan;
import android.text.style.LeadingMarginSpan;
import android.text.style.QuoteSpan;
import android.text.style.RelativeSizeSpan;
import android.text.style.StrikethroughSpan;
import android.text.style.StyleSpan;
import android.text.style.TypefaceSpan;
import android.view.View;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Native, non-executable Markdown renderer building platform views (no HTML, no WebView).
 * Raw HTML stays literal text. Links are always confirmed or resolved by the caller: http(s)
 * opens after confirmation; any other target (a project path) is offered as a file action.
 */
final class MessageText {
    interface Links { void open(String url); }

    private static final Pattern INLINE = Pattern.compile(
            "(`[^`\\n]+`)|(\\*\\*([^*\\n]+)\\*\\*)|(__([^_\\n]+)__)|(~~([^~\\n]+)~~)|(?<![\\w*])\\*([^*\\s][^*\\n]*?)\\*(?![\\w*])"
                    + "|\\[([^\\]\\n]+)]\\(([^\\s)]+)\\)|(https?://[^\\s<>()\\[\\]`]+[^\\s<>()\\[\\]`.,;:!?'\"])");
    private MessageText() {}

    /** The view of one block, with its layout parameters. */
    static View view(NativeUi ui, MarkdownBlocks.Block block, boolean first, float size, int color, Links links) {
        View view; LinearLayout.LayoutParams params = blockParams(ui); List<String> lines = block.lines;
        switch (block.kind) {
            case CODE: view = code(ui, codeText(block), language(block)); break;
            case TABLE: {
                List<String[]> rows = new ArrayList<>(); rows.add(cells(lines.get(0)));
                for (String line : lines.subList(2, lines.size())) rows.add(cells(line));
                view = table(ui, rows, size, color, links); break;
            }
            case RULE:
                view = ui.rule(); params = new LinearLayout.LayoutParams(-1, Math.max(1, ui.dp(1))); params.setMargins(0, ui.dp(10), 0, ui.dp(10)); break;
            case HEADING: {
                int level = MarkdownBlocks.heading(lines.get(0));
                SpannableStringBuilder text = new SpannableStringBuilder(); inline(ui, text, lines.get(0).substring(level + 1).trim(), links);
                span(text, new StyleSpan(Typeface.BOLD), 0, text.length());
                span(text, new RelativeSizeSpan(level == 1 ? 1.24f : level == 2 ? 1.14f : level == 3 ? 1.05f : 1f), 0, text.length());
                view = textView(ui, text, size, level >= 5 ? ui.muted : color, links);
                params.topMargin = first ? 0 : ui.dp(level <= 2 ? 14 : 10); break;
            }
            case QUOTE: view = textView(ui, quote(ui, lines, links), size, ui.muted, links); break;
            default: view = textView(ui, paragraph(ui, lines, links), size, color, links);
        }
        view.setLayoutParams(params); return view;
    }
    /** Puts a grown block into the view it already has; false when that needs another view. */
    static boolean refill(NativeUi ui, View view, MarkdownBlocks.Block before, MarkdownBlocks.Block block, Links links) {
        if (before.kind != block.kind) return false;
        switch (block.kind) {
            case TEXT: fill((TextView) view, paragraph(ui, block.lines, links)); return true;
            case QUOTE: fill((TextView) view, quote(ui, block.lines, links)); return true;
            case CODE:
                if (!language(before).equals(language(block))) return false;
                ((TextView) view.getTag()).setText(codeText(block)); return true;
            default: return false;
        }
    }
    private static String language(MarkdownBlocks.Block block) { return block.lines.get(0).trim().substring(3).trim(); }
    /** Without the fences; the closing one is missing while the block is still being written. */
    static String codeText(MarkdownBlocks.Block block) {
        List<String> lines = block.lines; int last = lines.size() - 1;
        boolean closed = last > 0 && lines.get(last).trim().startsWith(MarkdownBlocks.fence(lines.get(0).trim()));
        StringBuilder code = new StringBuilder();
        for (int i = 1; i < (closed ? last : last + 1); i++) { if (i > 1) code.append('\n'); code.append(lines.get(i)); }
        return code.toString();
    }
    private static SpannableStringBuilder quote(NativeUi ui, List<String> lines, Links links) {
        SpannableStringBuilder quote = new SpannableStringBuilder();
        for (String line : lines) {
            if (quote.length() > 0) quote.append('\n');
            String body = line.trim().substring(1); inline(ui, quote, body.startsWith(" ") ? body.substring(1) : body, links);
        }
        span(quote, android.os.Build.VERSION.SDK_INT >= 28 ? new QuoteSpan(ui.borderMedium, ui.dp(3), ui.dp(12)) : new QuoteSpan(ui.borderMedium), 0, quote.length());
        return quote;
    }
    /** Plain lines or list items (a block never mixes them). */
    private static SpannableStringBuilder paragraph(NativeUi ui, List<String> lines, Links links) {
        SpannableStringBuilder paragraph = new SpannableStringBuilder();
        for (String line : lines) {
            if (paragraph.length() > 0) paragraph.append('\n');
            Matcher list = MarkdownBlocks.LIST.matcher(line);
            if (!list.matches()) { inline(ui, paragraph, line, links); continue; }
            int level = Math.min(4, list.group(1).replace("\t", "    ").length() / 2);
            String marker = list.group(2), body = list.group(3);
            String bullet = marker.matches("\\d.*") ? marker.replace(")", ".") : level % 2 == 0 ? "•" : "◦";
            if (body.startsWith("[ ] ")) { bullet = "☐"; body = body.substring(4); }
            else if (body.startsWith("[x] ") || body.startsWith("[X] ")) { bullet = "☑"; body = body.substring(4); }
            int start = paragraph.length();
            paragraph.append(bullet).append('\u2002');
            inline(ui, paragraph, body, links);
            int indent = ui.dp(6 + level * 16), hanging = ui.dp(6 + level * 16 + (bullet.length() > 1 ? 22 : 16));
            span(paragraph, new LeadingMarginSpan.Standard(indent, hanging), start, paragraph.length());
        }
        return paragraph;
    }

    private static LinearLayout.LayoutParams blockParams(NativeUi ui) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(8); return params;
    }
    private static TextView textView(NativeUi ui, CharSequence text, float size, int color, Links links) {
        TextView view = ui.text("", size, color); view.setLineSpacing(0, size >= 15.5f ? 1.44f : 1.42f);
        view.setTextIsSelectable(true); view.setLinkTextColor(ui.accent); fill(view, text);
        return view;
    }
    private static void fill(TextView view, CharSequence text) {
        view.setText(text);
        if (text instanceof Spanned && ((Spanned) text).getSpans(0, text.length(), ClickableSpan.class).length > 0) view.setMovementMethod(LinkMovementMethod.getInstance());
    }
    private static View code(NativeUi ui, String code, String language) {
        LinearLayout card = ui.column(0); card.setBackground(ui.dark ? ui.outline(ui.surface, ui.borderSubtle, 12) : ui.shape(ui.cardSubtle, 12));
        LinearLayout head = ui.row(); head.setPadding(ui.dp(12), ui.dp(4), ui.dp(4), 0);
        boolean zh = ui.context.getResources().getBoolean(R.bool.ui_chinese);
        TextView label = ui.single(language.isEmpty() ? (zh ? "代码" : "Code") : language, 12, ui.dim); label.setTypeface(NativeUi.medium());
        head.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        TextView copy = ui.single(ui.context.getString(R.string.copy_code), 12, ui.muted); copy.setPadding(ui.dp(9), 0, ui.dp(9), 0);
        copy.setGravity(android.view.Gravity.CENTER); copy.setMinHeight(ui.dp(42)); ui.press(copy, 0, 14);
        copy.setContentDescription(ui.context.getString(R.string.copy_code));
        TextView text = ui.mono(code, ui.reading.code(14), ui.ink); card.setTag(text);
        Runnable reset = () -> copy.setText(R.string.copy_code);
        copy.setOnClickListener(view -> {
            android.content.ClipboardManager clipboard = (android.content.ClipboardManager) ui.context.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            if (clipboard == null) return;
            clipboard.setPrimaryClip(android.content.ClipData.newPlainText("code", text.getText().toString()));
            copy.removeCallbacks(reset); copy.setText(R.string.copied); copy.postDelayed(reset, 1500);
        });
        HorizontalScrollView scroll = overflowHint(ui, new HorizontalScrollView(ui.context) {
            @Override protected void onMeasure(int width, int height) {
                int limit = isSelected() ? MeasureSpec.getSize(width) : Integer.MAX_VALUE;
                if (text.getMaxWidth() != limit) text.setMaxWidth(limit);
                super.onMeasure(width, height);
            }
        });
        scroll.setFillViewport(true);
        TextView wrap = ui.single(zh ? "换行" : "Wrap", 12, ui.muted);
        wrap.setGravity(android.view.Gravity.CENTER); wrap.setPadding(ui.dp(10), 0, ui.dp(10), 0); wrap.setMinHeight(ui.dp(42)); ui.press(wrap, 0, 14);
        wrap.setOnClickListener(v -> {
            boolean on = !wrap.isSelected(); NativeHaptics.tick(v); wrap.setSelected(on);
            wrap.setText(on ? (zh ? "不换行" : "Unwrap") : (zh ? "换行" : "Wrap")); wrap.setTextColor(on ? ui.accent : ui.muted);
            scroll.scrollTo(0, 0); scroll.setSelected(on); scroll.requestLayout();
        });
        head.addView(wrap); head.addView(copy); card.addView(head);
        text.setBreakStrategy(android.graphics.text.LineBreaker.BREAK_STRATEGY_SIMPLE);
        text.setHyphenationFrequency(android.text.Layout.HYPHENATION_FREQUENCY_NONE);
        text.setTextIsSelectable(true);
        text.setPadding(ui.dp(12), ui.dp(2), ui.dp(12), ui.dp(12));
        scroll.addView(text); card.addView(scroll, new LinearLayout.LayoutParams(-1, -2));
        return card;
    }
    /** Content wider than the phone must look scrollable: a fading right edge plus a scrollbar while moving. */
    private static <T extends HorizontalScrollView> T overflowHint(NativeUi ui, T scroll) {
        scroll.setHorizontalScrollBarEnabled(true); scroll.setScrollbarFadingEnabled(true);
        scroll.setHorizontalFadingEdgeEnabled(true); scroll.setFadingEdgeLength(ui.dp(28));
        return scroll;
    }
    private static String[] cells(String line) {
        String value = line.trim();
        if (value.startsWith("|")) value = value.substring(1);
        if (value.endsWith("|")) value = value.substring(0, value.length() - 1);
        String[] parts = value.split("\\|", -1);
        for (int i = 0; i < parts.length; i++) parts[i] = parts[i].trim();
        return parts;
    }
    /** Column widths: natural when they fit (or too many columns to squeeze); else narrow columns keep theirs and the rest share the remainder. */
    static int[] fitColumns(int[] natural, int available, int minColumn) {
        int[] width = natural.clone(); long sum = 0; for (int w : natural) sum += w;
        if (available <= 0 || sum <= available || natural.length * minColumn > available) return width;
        boolean[] fixed = new boolean[natural.length]; int remaining = available, open = natural.length; boolean changed = true;
        while (changed && open > 0) {
            changed = false; int share = remaining / open;
            for (int c = 0; c < natural.length; c++) if (!fixed[c] && natural[c] <= share) { fixed[c] = true; remaining -= natural[c]; open--; changed = true; }
        }
        if (open > 0) { int share = remaining / open, last = -1; for (int c = 0; c < natural.length; c++) if (!fixed[c]) { width[c] = share; last = c; } width[last] += remaining - share * open; }
        return width;
    }
    /**
     * Markdown table as rows of fixed-width cells. Up to a few columns fit the screen: narrow
     * columns keep their natural width and the rest share what is left (cells wrap); a table
     * with too many columns keeps natural widths and scrolls sideways with a visible hint.
     */
    static final class GridTable extends LinearLayout {
        final List<List<TextView>> cells = new ArrayList<>(); final int columns, minColumn; int target = -1;
        GridTable(NativeUi ui, int columns) { super(ui.context); setOrientation(VERTICAL); this.columns = columns; minColumn = ui.dp(72); }
        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            int unspecified = MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED);
            int[] natural = new int[columns];
            for (List<TextView> row : cells) for (int c = 0; c < row.size(); c++) {
                TextView cell = row.get(c); cell.getLayoutParams().width = LayoutParams.WRAP_CONTENT; cell.measure(unspecified, unspecified);
                natural[c] = Math.max(natural[c], cell.getMeasuredWidth());
            }
            int[] width = fitColumns(natural, target - getPaddingLeft() - getPaddingRight(), minColumn);
            for (List<TextView> row : cells) for (int c = 0; c < row.size(); c++) row.get(c).getLayoutParams().width = width[c];
            super.onMeasure(widthSpec, heightSpec);
        }
    }
    private static final class TableScroll extends HorizontalScrollView {
        final GridTable grid;
        TableScroll(NativeUi ui, GridTable grid) { super(ui.context); this.grid = grid; }
        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            grid.target = MeasureSpec.getMode(widthSpec) == MeasureSpec.UNSPECIFIED ? -1 : MeasureSpec.getSize(widthSpec) - getPaddingLeft() - getPaddingRight();
            super.onMeasure(widthSpec, heightSpec);
        }
    }
    private static View table(NativeUi ui, List<String[]> rows, float size, int color, Links links) {
        int columns = 1; for (String[] row : rows) columns = Math.max(columns, row.length);
        GridTable grid = new GridTable(ui, columns); grid.setBackground(ui.outline(0, ui.borderSubtle, 12)); grid.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
        for (int r = 0; r < rows.size(); r++) {
            LinearLayout row = new LinearLayout(ui.context); row.setOrientation(LinearLayout.HORIZONTAL); if (r == 0) row.setBackground(ui.shape(ui.hover, 11));
            List<TextView> line = new ArrayList<>();
            for (int c = 0; c < columns; c++) {
                String cell = c < rows.get(r).length ? rows.get(r)[c] : "";
                SpannableStringBuilder text = new SpannableStringBuilder(); inline(ui, text, cell, links);
                if (r == 0) span(text, new StyleSpan(Typeface.BOLD), 0, text.length());
                TextView view = textView(ui, text, size - 1.5f, color, links); view.setPadding(ui.dp(10), ui.dp(6), ui.dp(10), ui.dp(6)); view.setMaxWidth(ui.dp(260));
                row.addView(view, new LinearLayout.LayoutParams(-2, -2)); line.add(view);
            }
            grid.cells.add(line); grid.addView(row, new LinearLayout.LayoutParams(-2, -2));
            if (r < rows.size() - 1) grid.addView(ui.rule(), new LinearLayout.LayoutParams(-1, Math.max(1, ui.dp(.7f))));
        }
        TableScroll scroll = overflowHint(ui, new TableScroll(ui, grid));
        scroll.addView(grid); return scroll;
    }

    static void inline(NativeUi ui, SpannableStringBuilder out, String content, Links links) {
        Matcher matcher = INLINE.matcher(content);
        int position = 0;
        while (matcher.find()) {
            out.append(content, position, matcher.start());
            int start = out.length();
            if (matcher.group(1) != null) {
                out.append(matcher.group(1), 1, matcher.group(1).length() - 1);
                span(out, new TypefaceSpan("monospace"), start, out.length());
                span(out, new RelativeSizeSpan(.9f), start, out.length());
                span(out, new BackgroundColorSpan(ui.hover), start, out.length());
                // A build artifact path in code (`build/app.apk`) is downloadable like on desktop.
                String code = matcher.group(1).substring(1, matcher.group(1).length() - 1).trim();
                if (links != null && MobileFeatures.downloadableArtifact(code)) span(out, new Link(code, links, ui.accent), start, out.length());
            } else if (matcher.group(3) != null || matcher.group(5) != null) {
                out.append(matcher.group(3) != null ? matcher.group(3) : matcher.group(5));
                span(out, new StyleSpan(Typeface.BOLD), start, out.length());
            } else if (matcher.group(7) != null) {
                out.append(matcher.group(7)); span(out, new StrikethroughSpan(), start, out.length());
            } else if (matcher.group(8) != null) {
                out.append(matcher.group(8)); span(out, new StyleSpan(Typeface.ITALIC), start, out.length());
            } else {
                String label = matcher.group(9) != null ? matcher.group(9) : matcher.group(11);
                String url = matcher.group(10) != null ? matcher.group(10) : matcher.group(11);
                out.append(label);
                if (links != null) span(out, new Link(url, links, ui.accent), start, out.length());
                else span(out, new ForegroundColorSpan(ui.accent), start, out.length());
            }
            position = matcher.end();
        }
        out.append(content, position, content.length());
    }

    private static final class Link extends ClickableSpan {
        private final String url; private final Links links; private final int color;
        Link(String url, Links links, int color) { this.url = url; this.links = links; this.color = color; }
        @Override public void onClick(View widget) { links.open(url); }
        @Override public void updateDrawState(TextPaint paint) { paint.setColor(color); paint.setUnderlineText(true); }
    }

    private static void span(SpannableStringBuilder text, Object span, int start, int end) {
        if (end > start) text.setSpan(span, start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }
}
