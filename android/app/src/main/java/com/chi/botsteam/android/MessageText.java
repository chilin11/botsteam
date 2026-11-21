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
import android.widget.TableLayout;
import android.widget.TableRow;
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
    private static final Pattern LIST = Pattern.compile("^(\\s*)([-*+]|\\d{1,3}[.)])\\s+(.*)$");
    private static final Pattern RULE = Pattern.compile("^\\s{0,3}([-*_])(\\s*\\1){2,}\\s*$");
    private static final Pattern TABLE_SEPARATOR = Pattern.compile("^\\s*\\|?\\s*:?-{2,}:?\\s*(\\|\\s*:?-{2,}:?\\s*)*\\|?\\s*$");
    private MessageText() {}

    static LinearLayout render(NativeUi ui, String source, float size, int color, Links links) {
        LinearLayout out = ui.column(0);
        String[] lines = source.replace("\r\n", "\n").split("\n", -1);
        SpannableStringBuilder paragraph = new SpannableStringBuilder();
        int i = 0;
        while (i < lines.length) {
            String line = lines[i];
            String trimmed = line.trim();
            if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
                flush(ui, out, paragraph, size, color, links);
                String fence = trimmed.substring(0, 3), language = trimmed.substring(3).trim();
                StringBuilder code = new StringBuilder(); i++;
                while (i < lines.length && !lines[i].trim().startsWith(fence)) { if (code.length() > 0) code.append('\n'); code.append(lines[i]); i++; }
                i++; // closing fence (or end of streamed text)
                out.addView(code(ui, code.toString(), language, size), blockParams(ui));
                continue;
            }
            if (trimmed.startsWith("|") && i + 1 < lines.length && TABLE_SEPARATOR.matcher(lines[i + 1]).matches()) {
                flush(ui, out, paragraph, size, color, links);
                List<String[]> rows = new ArrayList<>(); rows.add(cells(line)); i += 2;
                while (i < lines.length && lines[i].trim().startsWith("|")) { rows.add(cells(lines[i])); i++; }
                out.addView(table(ui, rows, size, color, links), blockParams(ui));
                continue;
            }
            if (trimmed.isEmpty()) { flush(ui, out, paragraph, size, color, links); i++; continue; }
            if (RULE.matcher(line).matches()) {
                flush(ui, out, paragraph, size, color, links);
                View rule = ui.rule(); LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, Math.max(1, ui.dp(1)));
                params.setMargins(0, ui.dp(10), 0, ui.dp(10)); out.addView(rule, params); i++; continue;
            }
            int heading = 0;
            while (heading < Math.min(6, line.length()) && line.charAt(heading) == '#') heading++;
            if (heading > 0 && line.length() > heading && line.charAt(heading) == ' ') {
                flush(ui, out, paragraph, size, color, links);
                SpannableStringBuilder text = new SpannableStringBuilder(); inline(ui, text, line.substring(heading + 1).trim(), links);
                span(text, new StyleSpan(Typeface.BOLD), 0, text.length());
                span(text, new RelativeSizeSpan(heading == 1 ? 1.24f : heading == 2 ? 1.14f : heading == 3 ? 1.05f : 1f), 0, text.length());
                TextView view = textView(ui, text, size, heading >= 5 ? ui.muted : color, links);
                LinearLayout.LayoutParams params = blockParams(ui); params.topMargin = out.getChildCount() == 0 ? 0 : ui.dp(heading <= 2 ? 14 : 10);
                out.addView(view, params); i++; continue;
            }
            Matcher list = LIST.matcher(line);
            if (list.matches()) {
                if (paragraph.length() > 0 && !isListParagraph(paragraph)) flush(ui, out, paragraph, size, color, links);
                int level = Math.min(4, list.group(1).replace("\t", "    ").length() / 2);
                String marker = list.group(2), body = list.group(3);
                String bullet = marker.matches("\\d.*") ? marker.replace(")", ".") : level % 2 == 0 ? "•" : "◦";
                if (body.startsWith("[ ] ")) { bullet = "☐"; body = body.substring(4); }
                else if (body.startsWith("[x] ") || body.startsWith("[X] ")) { bullet = "☑"; body = body.substring(4); }
                if (paragraph.length() > 0) paragraph.append('\n');
                int start = paragraph.length();
                paragraph.append(bullet).append('\u2002');
                inline(ui, paragraph, body, links);
                int indent = ui.dp(6 + level * 16), hanging = ui.dp(6 + level * 16 + (bullet.length() > 1 ? 22 : 16));
                span(paragraph, new LeadingMarginSpan.Standard(indent, hanging), start, paragraph.length());
                span(paragraph, new ListMarker(), start, start + 1);
                i++; continue;
            }
            if (trimmed.startsWith(">")) {
                flush(ui, out, paragraph, size, color, links);
                SpannableStringBuilder quote = new SpannableStringBuilder();
                while (i < lines.length && lines[i].trim().startsWith(">")) {
                    if (quote.length() > 0) quote.append('\n');
                    String body = lines[i].trim().substring(1); inline(ui, quote, body.startsWith(" ") ? body.substring(1) : body, links); i++;
                }
                span(quote, android.os.Build.VERSION.SDK_INT >= 28 ? new QuoteSpan(ui.borderMedium, ui.dp(3), ui.dp(12)) : new QuoteSpan(ui.borderMedium), 0, quote.length());
                out.addView(textView(ui, quote, size, ui.muted, links), blockParams(ui));
                continue;
            }
            if (isListParagraph(paragraph)) flush(ui, out, paragraph, size, color, links);
            if (paragraph.length() > 0) paragraph.append('\n');
            inline(ui, paragraph, line, links);
            i++;
        }
        flush(ui, out, paragraph, size, color, links);
        return out;
    }

    /** Marks list paragraphs so a following plain line starts a new block. */
    private static final class ListMarker {}
    private static boolean isListParagraph(SpannableStringBuilder text) { return text.length() > 0 && text.getSpans(0, text.length(), ListMarker.class).length > 0; }

    private static LinearLayout.LayoutParams blockParams(NativeUi ui) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(8); return params;
    }
    private static void flush(NativeUi ui, LinearLayout out, SpannableStringBuilder text, float size, int color, Links links) {
        if (text.length() == 0) return;
        out.addView(textView(ui, new SpannableStringBuilder(text), size, color, links), blockParams(ui));
        text.clear(); text.clearSpans();
    }
    private static TextView textView(NativeUi ui, CharSequence text, float size, int color, Links links) {
        TextView view = ui.text("", size, color); view.setText(text); view.setLineSpacing(0, size >= 15.5f ? 1.44f : 1.42f);
        view.setTextIsSelectable(true);
        if (text instanceof Spanned && ((Spanned) text).getSpans(0, text.length(), ClickableSpan.class).length > 0) view.setMovementMethod(LinkMovementMethod.getInstance());
        view.setLinkTextColor(ui.accent);
        return view;
    }
    private static View code(NativeUi ui, String code, String language, float size) {
        LinearLayout card = ui.column(0); card.setBackground(ui.dark ? ui.outline(ui.surface, ui.borderSubtle, 12) : ui.shape(ui.cardSubtle, 12));
        if (!language.isEmpty()) {
            TextView label = ui.single(language, 11, ui.dim); label.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), 0); card.addView(label);
        }
        HorizontalScrollView scroll = new HorizontalScrollView(ui.context); scroll.setHorizontalScrollBarEnabled(false); scroll.setFillViewport(true);
        TextView text = ui.mono(code, Math.max(11.5f, size - 2.5f), ui.ink); text.setTextIsSelectable(true);
        text.setPadding(ui.dp(12), ui.dp(language.isEmpty() ? 10 : 6), ui.dp(12), ui.dp(10));
        scroll.addView(text); card.addView(scroll, new LinearLayout.LayoutParams(-1, -2));
        return card;
    }
    private static String[] cells(String line) {
        String value = line.trim();
        if (value.startsWith("|")) value = value.substring(1);
        if (value.endsWith("|")) value = value.substring(0, value.length() - 1);
        String[] parts = value.split("\\|", -1);
        for (int i = 0; i < parts.length; i++) parts[i] = parts[i].trim();
        return parts;
    }
    private static View table(NativeUi ui, List<String[]> rows, float size, int color, Links links) {
        HorizontalScrollView scroll = new HorizontalScrollView(ui.context); scroll.setHorizontalScrollBarEnabled(false);
        TableLayout table = new TableLayout(ui.context); table.setBackground(ui.outline(0, ui.borderSubtle, 12)); table.setPadding(ui.dp(1), ui.dp(1), ui.dp(1), ui.dp(1));
        for (int r = 0; r < rows.size(); r++) {
            TableRow row = new TableRow(ui.context); if (r == 0) row.setBackground(ui.shape(ui.hover, 11));
            for (String cell : rows.get(r)) {
                SpannableStringBuilder text = new SpannableStringBuilder(); inline(ui, text, cell, links);
                if (r == 0) span(text, new StyleSpan(Typeface.BOLD), 0, text.length());
                TextView view = textView(ui, text, size - 1.5f, color, links); view.setPadding(ui.dp(10), ui.dp(6), ui.dp(10), ui.dp(6)); view.setMaxWidth(ui.dp(260));
                row.addView(view);
            }
            table.addView(row);
            if (r < rows.size() - 1) { View rule = ui.rule(); table.addView(rule, new TableLayout.LayoutParams(-1, Math.max(1, ui.dp(.7f)))); }
        }
        scroll.addView(table); return scroll;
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
