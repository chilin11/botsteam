package com.chi.botsteam.android;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.style.ReplacementSpan;

/** A metric wraps as one unit. Reserve the same numeric column for short and long rounds. */
final class UsageMetricSpan extends ReplacementSpan {
    private static final String SEPARATOR = " · ";
    private final String prefix, value, suffix, sample;
    private final int color;
    private final boolean separated;

    private UsageMetricSpan(String prefix, String value, String suffix, String sample, int color, boolean separated) {
        this.prefix = prefix;
        this.value = value;
        this.suffix = suffix;
        this.sample = sample;
        this.color = color;
        this.separated = separated;
    }

    static void append(SpannableStringBuilder out, String prefix, String value, String suffix, String sample, int color, boolean separated) {
        int start = out.length();
        if (separated) out.append(SEPARATOR);
        out.append(prefix).append(value).append(suffix);
        out.setSpan(new UsageMetricSpan(prefix, value, suffix, sample, color, separated), start, out.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }

    @Override public int getSize(Paint paint, CharSequence text, int start, int end, Paint.FontMetricsInt fm) {
        if (fm != null) paint.getFontMetricsInt(fm);
        float width = paint.measureText(prefix) + paint.measureText(suffix) + (separated ? paint.measureText(SEPARATOR) : 0);
        return (int) Math.ceil(width + Math.max(paint.measureText(value), paint.measureText(sample)));
    }

    @Override public void draw(Canvas canvas, CharSequence text, int start, int end, float x, int top, int y, int bottom, Paint paint) {
        if (separated && x > 0) {
            canvas.drawText(SEPARATOR, x, y, paint);
            x += paint.measureText(SEPARATOR);
        }
        canvas.drawText(prefix, x, y, paint);
        x += paint.measureText(prefix);
        int original = paint.getColor();
        boolean bold = paint.isFakeBoldText();
        paint.setColor(color);
        paint.setFakeBoldText(true);
        canvas.drawText(value, x, y, paint);
        paint.setFakeBoldText(bold);
        paint.setColor(original);
        canvas.drawText(suffix, x + paint.measureText(value), y, paint);
    }
}
