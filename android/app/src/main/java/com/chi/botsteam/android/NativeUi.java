package com.chi.botsteam.android;

import android.animation.ObjectAnimator;
import android.animation.ValueAnimator;
import android.app.Dialog;
import android.content.Context;
import android.content.res.ColorStateList;
import android.content.res.Configuration;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.os.Build;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowManager;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

/**
 * Platform-native visual system mirroring the desktop tokens in web/style.css
 * (warm low-glare neutrals, desaturated accents). No browser or runtime UI dependency.
 */
final class NativeUi {
    enum Kind { PRIMARY, SUBTLE, GHOST, DANGER }

    final Context context;
    final boolean dark;
    final int canvas, surface, card, cardSubtle, input, hover, active, borderSubtle, borderMedium,
            ink, muted, dim, accent, emerald, amber, rose, buttonBg, buttonText, scrim;

    NativeUi(Context context) {
        this.context = context;
        dark = (context.getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK)
                == Configuration.UI_MODE_NIGHT_YES;
        if (dark) {
            canvas = 0xFF1B1C1E; surface = 0xFF161719; card = 0xFF222326; cardSubtle = 0xFF1E1F21;
            input = 0xFF202124; hover = 0xFF292B2E; active = 0xFF303236;
            borderSubtle = 0xFF2D2F32; borderMedium = 0xFF414449;
            ink = 0xFFECECEE; muted = 0xFFA8A9AE; dim = 0xFF8B8E95;
            accent = 0xFFACBFD5; emerald = 0xFFA0C5AD; amber = 0xFFD4B98C; rose = 0xFFDFA9A6;
            buttonBg = 0xFFE8E8EA; buttonText = 0xFF202124; scrim = 0x85000000;
        } else {
            canvas = 0xFFE9E8E4; surface = 0xFFDCDED8; card = 0xFFF7F6F1; cardSubtle = 0xFFE2E4DE;
            input = 0xFFF3F3ED; hover = 0xFFD1D6CE; active = 0xFFC7D0C5;
            borderSubtle = 0xFFC6CCC2; borderMedium = 0xFFA9B4A6;
            ink = 0xFF292E29; muted = 0xFF4B584D; dim = 0xFF4E5B50;
            accent = 0xFF365F82; emerald = 0xFF316C48; amber = 0xFF826017; rose = 0xFFAD4244;
            buttonBg = 0xFF34483B; buttonText = 0xFFF7F6F1; scrim = 0x4D1F271F;
        }
    }

    int dp(float value) { return Math.round(value * context.getResources().getDisplayMetrics().density); }
    static int alpha(int color, float fraction) { return (Math.round(Color.alpha(color) * fraction) << 24) | (color & 0xFFFFFF); }
    static Typeface medium() { return Typeface.create("sans-serif-medium", Typeface.NORMAL); }

    TextView text(String value, float size, int color) {
        TextView view = new TextView(context);
        view.setText(value); view.setTextSize(size); view.setTextColor(color);
        view.setIncludeFontPadding(false); view.setLineSpacing(0, 1.32f);
        return view;
    }
    TextView strong(String value, float size) {
        TextView view = text(value, size, ink); view.setTypeface(medium()); return view;
    }
    TextView single(String value, float size, int color) {
        TextView view = text(value, size, color); view.setSingleLine(true); view.setEllipsize(TextUtils.TruncateAt.END);
        return view;
    }
    TextView mono(String value, float size, int color) {
        TextView view = text(value, size, color); view.setTypeface(Typeface.MONOSPACE); view.setLineSpacing(0, 1.45f);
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
    GradientDrawable shape(int color, float radius) {
        GradientDrawable shape = new GradientDrawable(); shape.setColor(color); shape.setCornerRadius(dp(radius));
        return shape;
    }
    GradientDrawable outline(int fill, int stroke, float radius) {
        GradientDrawable shape = shape(fill, radius); shape.setStroke(Math.max(1, dp(1)), stroke); return shape;
    }
    /** Ripple feedback on a resting background; transparent fills stay transparent. */
    void press(View view, Drawable resting, float radius) {
        view.setBackground(new RippleDrawable(ColorStateList.valueOf(alpha(ink, dark ? .12f : .10f)), resting, shape(0xFFFFFFFF, radius)));
        view.setClickable(true); view.setFocusable(true);
    }
    void press(View view, int color, float radius) { press(view, color == 0 ? null : shape(color, radius), radius); }

    /** Icons are generated from web/appearance.js; see res/drawable/ic_*.xml. */
    private static int iconId(String name) {
        switch (name) {
            case "archive": return R.drawable.ic_archive;
            case "arrow_up": return R.drawable.ic_arrow_up;
            case "bot": return R.drawable.ic_bot;
            case "chat": return R.drawable.ic_chat;
            case "check": return R.drawable.ic_check;
            case "chevron_down": return R.drawable.ic_chevron_down;
            case "chevron_left": return R.drawable.ic_chevron_left;
            case "chevron_right": return R.drawable.ic_chevron_right;
            case "close": return R.drawable.ic_close;
            case "code": return R.drawable.ic_code;
            case "copy": return R.drawable.ic_copy;
            case "download": return R.drawable.ic_download;
            case "eye": return R.drawable.ic_eye;
            case "eye_off": return R.drawable.ic_eye_off;
            case "file": return R.drawable.ic_file;
            case "folder": return R.drawable.ic_folder;
            case "globe": return R.drawable.ic_globe;
            case "mark": return R.drawable.ic_mark;
            case "more": return R.drawable.ic_more;
            case "pencil": return R.drawable.ic_pencil;
            case "plus": return R.drawable.ic_plus;
            case "refresh": return R.drawable.ic_refresh;
            case "search": return R.drawable.ic_search;
            case "settings": return R.drawable.ic_settings;
            case "shield": return R.drawable.ic_shield;
            case "sidebar": return R.drawable.ic_sidebar;
            case "stop": return R.drawable.ic_stop;
            case "warning": return R.drawable.ic_warning;
            default: return R.drawable.ic_bot;
        }
    }
    Drawable icon(String name, int color) {
        Drawable drawable = context.getDrawable(iconId(name)).mutate();
        drawable.setTint(color); return drawable;
    }
    ImageView glyph(String name, int color, int size) {
        ImageView view = new ImageView(context); view.setImageDrawable(icon(name, color));
        view.setScaleType(ImageView.ScaleType.FIT_CENTER); view.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
        view.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        return view;
    }
    /** 44dp touch target with an 20dp glyph, matching the desktop icon-btn. */
    ImageView iconButton(String name, String description, Runnable action) {
        ImageView view = new ImageView(context); view.setImageDrawable(icon(name, muted));
        view.setScaleType(ImageView.ScaleType.CENTER_INSIDE); view.setPadding(dp(11), dp(11), dp(11), dp(11));
        view.setContentDescription(description); view.setLayoutParams(new LinearLayout.LayoutParams(dp(44), dp(44)));
        press(view, 0, 22); view.setOnClickListener(v -> action.run());
        view.setTooltipText(description);
        return view;
    }
    TextView button(String value, Kind kind, Runnable click) {
        int fg = kind == Kind.PRIMARY ? buttonText : kind == Kind.DANGER ? rose : ink;
        TextView button = text(value, 14, fg); button.setTypeface(medium());
        button.setGravity(Gravity.CENTER); button.setPadding(dp(16), dp(10), dp(16), dp(10)); button.setMinHeight(dp(44));
        button.setSingleLine(false); button.setMaxLines(3);
        Drawable resting = kind == Kind.PRIMARY ? shape(buttonBg, 10) : kind == Kind.GHOST ? null : outline(kind == Kind.DANGER ? 0 : card, borderMedium, 10);
        press(button, resting, 10);
        button.setOnClickListener(view -> click.run()); return button;
    }
    /** Compact composer chip, as in the desktop dispatcher bottom bar. */
    TextView chip(String value, String icon, Runnable click) {
        TextView chip = single(value, 12.5f, muted); chip.setGravity(Gravity.CENTER_VERTICAL);
        chip.setPadding(dp(9), 0, dp(8), 0); chip.setMinHeight(dp(34)); chip.setCompoundDrawablePadding(dp(6));
        if (icon != null) setStartIcon(chip, icon, muted, 15);
        press(chip, 0, 9); chip.setOnClickListener(view -> click.run());
        return chip;
    }
    void setStartIcon(TextView view, String icon, int color, int size) {
        Drawable drawable = icon(icon, color); drawable.setBounds(0, 0, dp(size), dp(size));
        view.setCompoundDrawablesRelative(drawable, null, null, null);
    }
    void setEndIcon(TextView view, String icon, int color, int size) {
        Drawable start = view.getCompoundDrawablesRelative()[0];
        Drawable drawable = icon(icon, color); drawable.setBounds(0, 0, dp(size), dp(size));
        view.setCompoundDrawablesRelative(start, null, drawable, null);
    }
    View rule() {
        View view = new View(context); view.setBackgroundColor(borderSubtle);
        view.setLayoutParams(new LinearLayout.LayoutParams(-1, Math.max(1, dp(.7f)))); return view;
    }
    void gap(LinearLayout parent, int height) { View space = new View(context); parent.addView(space, new LinearLayout.LayoutParams(1, dp(height))); }
    View flex() { View space = new View(context); space.setLayoutParams(new LinearLayout.LayoutParams(0, 1, 1)); return space; }
    TextView sectionTitle(String value) {
        TextView view = single(value, 12, dim); view.setTypeface(medium()); view.setLetterSpacing(.02f);
        view.setPadding(dp(10), dp(14), dp(10), dp(6)); return view;
    }
    /** Status dot; pulsing when live. Animation is cancelled when detached. */
    View dot(int color, int size, boolean pulse) {
        View view = new View(context); view.setBackground(shape(color, size)); view.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
        if (pulse && ValueAnimator.areAnimatorsEnabled()) {
            ObjectAnimator animation = ObjectAnimator.ofFloat(view, View.ALPHA, 1f, .3f);
            animation.setDuration(900); animation.setRepeatMode(ValueAnimator.REVERSE); animation.setRepeatCount(ValueAnimator.INFINITE);
            view.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
                @Override public void onViewAttachedToWindow(View v) { animation.start(); }
                @Override public void onViewDetachedFromWindow(View v) { animation.cancel(); v.setAlpha(1f); }
            });
        }
        return view;
    }
    EditText field(String hint, int maximum) {
        EditText field = new EditText(context); field.setHint(hint); field.setTextColor(ink); field.setHintTextColor(dim); field.setTextSize(15);
        field.setSingleLine(true); field.setPadding(dp(12), dp(10), dp(12), dp(10));
        field.setBackground(outline(input, borderMedium, 10));
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        field.setSaveEnabled(false); field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(maximum)});
        return field;
    }

    /** Bottom sheet: rounded top card with a grab handle, dismissed by swipe-less tap outside/back. */
    Dialog sheet(String title, View content, boolean tall) {
        Dialog dialog = new Dialog(context);
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);
        LinearLayout frame = column(0); frame.setBackground(topRounded(card, 20));
        View handle = new View(context); handle.setBackground(shape(borderMedium, 3));
        LinearLayout.LayoutParams handleParams = new LinearLayout.LayoutParams(dp(36), dp(4)); handleParams.gravity = Gravity.CENTER_HORIZONTAL;
        handleParams.topMargin = dp(8); frame.addView(handle, handleParams);
        if (title != null) {
            LinearLayout header = row(); header.setPadding(dp(18), dp(6), dp(6), 0);
            TextView heading = single(title, 16, ink); heading.setTypeface(medium());
            header.addView(heading, new LinearLayout.LayoutParams(0, -2, 1));
            header.addView(iconButton("close", context.getString(R.string.close), dialog::dismiss));
            frame.addView(header);
        }
        ScrollView scroll = new ScrollView(context); scroll.setFillViewport(false); scroll.addView(content);
        frame.addView(scroll, new LinearLayout.LayoutParams(-1, tall ? 0 : -2, tall ? 1 : 0));
        dialog.setContentView(frame);
        Window window = dialog.getWindow();
        if (window != null) {
            window.setBackgroundDrawable(new ColorDrawable(Color.TRANSPARENT));
            window.setGravity(Gravity.BOTTOM);
            int height = tall ? Math.round(context.getResources().getDisplayMetrics().heightPixels * .86f) : ViewGroup.LayoutParams.WRAP_CONTENT;
            window.setLayout(ViewGroup.LayoutParams.MATCH_PARENT, height);
            window.setWindowAnimations(android.R.style.Animation_InputMethod);
            window.addFlags(WindowManager.LayoutParams.FLAG_SECURE | WindowManager.LayoutParams.FLAG_DIM_BEHIND);
            window.setDimAmount(dark ? .55f : .32f);
            window.addFlags(WindowManager.LayoutParams.FLAG_DRAWS_SYSTEM_BAR_BACKGROUNDS); window.setNavigationBarColor(card);
            if (!dark) window.getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
            if (!tall) frame.setMinimumHeight(dp(120));
            frame.setPadding(0, 0, 0, dp(12));
        }
        dialog.setCanceledOnTouchOutside(true);
        return dialog;
    }
    GradientDrawable topRounded(int color, float radius) {
        GradientDrawable shape = new GradientDrawable(); shape.setColor(color);
        float r = dp(radius); shape.setCornerRadii(new float[]{r, r, r, r, 0, 0, 0, 0}); return shape;
    }
    /** One selectable sheet row: optional leading view, title, detail and trailing check. */
    LinearLayout sheetRow(View leading, String title, String detail, boolean selected, Runnable click) {
        LinearLayout row = row(); row.setPadding(dp(18), dp(10), dp(16), dp(10)); row.setMinimumHeight(dp(56));
        if (leading != null) {
            LinearLayout.LayoutParams params = leading.getLayoutParams() instanceof LinearLayout.LayoutParams
                    ? (LinearLayout.LayoutParams) leading.getLayoutParams() : new LinearLayout.LayoutParams(dp(30), dp(30));
            params.rightMargin = dp(14); row.addView(leading, params);
        }
        LinearLayout labels = column(0);
        TextView heading = single(title, 15, ink); labels.addView(heading);
        if (detail != null && !detail.isEmpty()) { TextView sub = single(detail, 12, dim); sub.setPadding(0, dp(3), 0, 0); labels.addView(sub); }
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (selected) row.addView(glyph("check", accent, 20));
        press(row, selected ? active : 0, 12); row.setOnClickListener(view -> click.run());
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(dp(8), 0, dp(8), 0); row.setLayoutParams(params);
        return row;
    }
    FrameLayout.LayoutParams frame(int width, int height, int gravity) { return new FrameLayout.LayoutParams(width, height, gravity); }
}
