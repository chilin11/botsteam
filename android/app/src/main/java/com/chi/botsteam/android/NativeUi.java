package com.chi.botsteam.android;

import android.content.Context;
import android.content.res.Configuration;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.content.res.ColorStateList;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Small, platform-native visual system. No browser, HTML or runtime UI dependency. */
final class NativeUi {
    final Context context;
    final boolean dark;
    final int background, surface, ink, muted, line, accent, tint, danger;

    NativeUi(Context context) {
        this.context = context;
        dark = (context.getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK)
                == Configuration.UI_MODE_NIGHT_YES;
        background = dark ? 0xFF111317 : 0xFFF7F8FA;
        surface = dark ? 0xFF1B1E24 : 0xFFFFFFFF;
        ink = dark ? 0xFFF2F4F8 : 0xFF17212E;
        muted = dark ? 0xFF9AA5B5 : 0xFF6F7B8C;
        line = dark ? 0xFF2B303A : 0xFFE6EAF0;
        accent = dark ? 0xFF8EABFF : 0xFF315ED1;
        tint = dark ? 0xFF242F49 : 0xFFEDF2FE;
        danger = dark ? 0xFFFF9797 : 0xFFBF3B43;
    }

    int dp(float value) { return Math.round(value * context.getResources().getDisplayMetrics().density); }
    TextView text(String value, float size, int color) {
        TextView view = new TextView(context);
        view.setText(value); view.setTextSize(size); view.setTextColor(color);
        view.setFontFeatureSettings("kern"); view.setIncludeFontPadding(false);
        view.setLineSpacing(dp(3), 1.05f);
        return view;
    }
    TextView strong(String value, float size) {
        TextView view = text(value, size, ink);
        view.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        return view;
    }
    LinearLayout column(int padding) {
        LinearLayout view = new LinearLayout(context); view.setOrientation(LinearLayout.VERTICAL);
        view.setPadding(dp(padding), dp(padding), dp(padding), dp(padding));
        return view;
    }
    LinearLayout row() {
        LinearLayout view = new LinearLayout(context); view.setGravity(Gravity.CENTER_VERTICAL);
        view.setOrientation(LinearLayout.HORIZONTAL); return view;
    }
    GradientDrawable shape(int color, int radius) {
        GradientDrawable shape = new GradientDrawable(); shape.setColor(color); shape.setCornerRadius(dp(radius));
        return shape;
    }
    void clickable(View view, int color, int radius) {
        view.setBackground(new RippleDrawable(ColorStateList.valueOf(dark ? 0x228DA9FF : 0x22315ED1),
                shape(color, radius), shape(0xFFFFFFFF, radius)));
        view.setClickable(true); view.setFocusable(true);
    }
    TextView button(String value, boolean primary, Runnable click) {
        TextView button = text(value, 14, primary ? (dark ? 0xFF111317 : 0xFFFFFFFF) : accent);
        button.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        button.setGravity(Gravity.CENTER); button.setPadding(dp(14), dp(12), dp(14), dp(12));
        button.setMinHeight(dp(48)); clickable(button, primary ? accent : tint, 14);
        button.setOnClickListener(view -> click.run()); return button;
    }
    View iconButton(String kind, String description, Runnable action) {
        Glyph view = new Glyph(context, kind, ink); view.setContentDescription(description);
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(48), dp(48)));
        clickable(view, 0x00000000, 24); view.setOnClickListener(v -> action.run()); return view;
    }
    View rule() { View view = new View(context); view.setBackgroundColor(line); view.setLayoutParams(new LinearLayout.LayoutParams(-1, dp(1))); return view; }
    void gap(LinearLayout parent, int height) { View space = new View(context); parent.addView(space, new LinearLayout.LayoutParams(1, dp(height))); }
    TextView avatar(String name, int size) {
        String initial = name == null || name.isEmpty() ? "B" : new String(Character.toChars(name.codePointAt(0)));
        TextView view = strong(initial, size > 40 ? 21 : 16); view.setTextColor(accent);
        view.setGravity(Gravity.CENTER); view.setBackground(shape(tint, size / 3));
        view.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size))); return view;
    }

    static final class Glyph extends View {
        private final String kind;
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        Glyph(Context context, String kind, int color) {
            super(context); this.kind = kind; paint.setColor(color); paint.setStyle(Paint.Style.STROKE);
            paint.setStrokeWidth(1.7f); paint.setStrokeCap(Paint.Cap.ROUND); paint.setStrokeJoin(Paint.Join.ROUND);
        }
        private void path(Canvas c, float... points) {
            Path p = new Path(); p.moveTo(points[0], points[1]);
            for (int i = 2; i < points.length; i += 2) p.lineTo(points[i], points[i + 1]);
            c.drawPath(p, paint);
        }
        @Override protected void onDraw(Canvas canvas) {
            super.onDraw(canvas);
            canvas.save(); float size = Math.min(getWidth(), getHeight()) * .5f;
            canvas.translate((getWidth() - size) / 2, (getHeight() - size) / 2); canvas.scale(size / 24, size / 24);
            switch (kind) {
                case "back": path(canvas, 14, 5, 7, 12, 14, 19); break;
                case "send": path(canvas, 5, 12, 12, 5, 19, 12); path(canvas, 12, 5, 12, 20); break;
                case "plus": path(canvas, 5, 12, 19, 12); path(canvas, 12, 5, 12, 19); break;
                case "close": path(canvas, 6, 6, 18, 18); path(canvas, 18, 6, 6, 18); break;
                case "chevron": path(canvas, 9, 6, 15, 12, 9, 18); break;
                case "stop": canvas.drawRoundRect(5, 5, 19, 19, 3, 3, paint); break;
                case "more":
                    paint.setStyle(Paint.Style.FILL); for (int x : new int[]{5, 12, 19}) canvas.drawCircle(x, 12, 1.5f, paint); paint.setStyle(Paint.Style.STROKE); break;
                case "search": canvas.drawCircle(10, 10, 6, paint); path(canvas, 14.5f, 14.5f, 20, 20); break;
                case "refresh": path(canvas, 19, 4, 19, 10, 13, 10); canvas.drawArc(4, 4, 20, 20, 40, 285, false, paint); break;
                case "bots":
                    canvas.drawRoundRect(3, 7, 21, 20, 4, 4, paint); path(canvas, 12, 3, 12, 7);
                    canvas.drawCircle(8, 13, .9f, paint); canvas.drawCircle(16, 13, .9f, paint); path(canvas, 9, 17, 15, 17); break;
                case "projects": path(canvas, 3, 7, 3, 20, 21, 20, 21, 7, 12, 7, 9, 4, 3, 4, 3, 7); break;
                case "files": path(canvas, 6, 3, 14, 3, 19, 8, 19, 21, 6, 21, 6, 3); path(canvas, 14, 3, 14, 8, 19, 8); path(canvas, 9, 12, 16, 12); path(canvas, 9, 16, 16, 16); break;
                case "settings":
                    canvas.drawCircle(12, 12, 7, paint); canvas.drawCircle(12, 12, 2.5f, paint);
                    for (int i = 0; i < 8; i++) { canvas.save(); canvas.rotate(i * 45, 12, 12); path(canvas, 12, 2, 12, 5); canvas.restore(); } break;
                case "copy": canvas.drawRoundRect(8, 7, 20, 21, 2, 2, paint); path(canvas, 5, 17, 4, 17, 4, 3, 16, 3, 16, 4); break;
                default: canvas.drawRoundRect(3, 4, 21, 18, 4, 4, paint); path(canvas, 7, 18, 7, 22, 12, 18); path(canvas, 7, 9, 17, 9); path(canvas, 7, 13, 13, 13); break;
            }
            canvas.restore();
        }
    }
}
