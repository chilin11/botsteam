package com.chi.botsteam.android;

import android.graphics.Typeface;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.style.BackgroundColorSpan;
import android.text.style.ForegroundColorSpan;
import android.text.style.RelativeSizeSpan;
import android.text.style.StyleSpan;
import android.text.style.TypefaceSpan;

import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Native, non-executable Markdown subset. Raw HTML is always literal text. */
final class MessageText {
    private static final Pattern INLINE = Pattern.compile("(`[^`\\n]+`)|(\\*\\*([^*\\n]+)\\*\\*)|(__([^_\\n]+)__)|\\[([^]\\n]+)]\\((https?://[^\\s)]+)\\)");
    private MessageText() {}

    static CharSequence render(String source, int accent, int codeBackground) {
        SpannableStringBuilder out = new SpannableStringBuilder();
        boolean code = false;
        for (String line : source.split("\n", -1)) {
            if (line.trim().startsWith("```")) { code = !code; continue; }
            int start = out.length();
            if (code) {
                out.append(line).append('\n');
                span(out, new TypefaceSpan("monospace"), start, out.length());
                span(out, new RelativeSizeSpan(.88f), start, out.length());
                span(out, new BackgroundColorSpan(codeBackground), start, out.length());
                continue;
            }
            String content = line;
            int heading = 0;
            while (heading < Math.min(6, line.length()) && line.charAt(heading) == '#') heading++;
            if (heading > 0 && line.length() > heading && line.charAt(heading) == ' ') content = line.substring(heading + 1);
            else heading = 0;
            if (content.startsWith("- ") || content.startsWith("* ")) content = "•  " + content.substring(2);
            if (content.startsWith("> ")) content = "│  " + content.substring(2);
            inline(out, content, accent, codeBackground);
            if (heading > 0) {
                span(out, new StyleSpan(Typeface.BOLD), start, out.length());
                span(out, new RelativeSizeSpan(heading == 1 ? 1.28f : 1.12f), start, out.length());
            }
            out.append('\n');
        }
        if (out.length() > 0) out.delete(out.length() - 1, out.length());
        return out;
    }

    private static void inline(SpannableStringBuilder out, String content, int accent, int background) {
        Matcher matcher = INLINE.matcher(content);
        int position = 0;
        while (matcher.find()) {
            out.append(content, position, matcher.start());
            int start = out.length();
            if (matcher.group(1) != null) {
                out.append(matcher.group(1), 1, matcher.group(1).length() - 1);
                span(out, new TypefaceSpan("monospace"), start, out.length());
                span(out, new BackgroundColorSpan(background), start, out.length());
            } else if (matcher.group(3) != null || matcher.group(5) != null) {
                out.append(matcher.group(3) != null ? matcher.group(3) : matcher.group(5));
                span(out, new StyleSpan(Typeface.BOLD), start, out.length());
            } else {
                out.append(matcher.group(6)).append(" (URL: ").append(matcher.group(7)).append(')');
                span(out, new ForegroundColorSpan(accent), start, out.length());
            }
            position = matcher.end();
        }
        out.append(content, position, content.length());
    }

    private static void span(SpannableStringBuilder text, Object span, int start, int end) {
        if (end > start) text.setSpan(span, start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }
}
