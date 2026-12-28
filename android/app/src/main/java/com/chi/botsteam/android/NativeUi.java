package com.chi.botsteam.android;

import android.animation.ObjectAnimator;
import android.animation.ValueAnimator;
import android.app.Dialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.content.res.ColorStateList;
import android.content.res.Configuration;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.RectF;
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
import android.view.MotionEvent;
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
 * Platform-native visual system. DAY is a near-white canvas with white floating pills and a
 * coral primary (after the Claude mobile reference); NIGHT keeps the original low-glare dark
 * tokens mirrored from web/style.css. No browser or runtime UI dependency.
 */
final class NativeUi {
    enum Kind { PRIMARY, SUBTLE, GHOST, DANGER }
    static final String THEME_SYSTEM = "system", THEME_DAY = "day", THEME_NIGHT = "night";
    private static final String PREFS = "botsteam_appearance", THEME_KEY = "theme_mode";

    final Context context;
    final boolean dark;
    final PhoneSettings reading;
    final int canvas, surface, card, cardSubtle, input, hover, active, borderSubtle, borderMedium,
            ink, muted, dim, accent, emerald, amber, rose, buttonBg, buttonText, scrim;
    /** Floating pill fill, user bubble, send (enabled / idle), running ring. */
    final int pill, userBubble, send, sendIdle, sendIcon, running;

    NativeUi(Context context) { this(context, themeMode(context)); }

    NativeUi(Context context, String mode) {
        this.context = context;
        reading = new PhoneSettings(context);
        boolean system = (context.getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK)
                == Configuration.UI_MODE_NIGHT_YES;
        dark = THEME_NIGHT.equals(mode) || (!THEME_DAY.equals(mode) && system);
        if (dark) {
            // Unchanged night palette.
            canvas = 0xFF1B1C1E; surface = 0xFF161719; card = 0xFF222326; cardSubtle = 0xFF1E1F21;
            input = 0xFF202124; hover = 0xFF292B2E; active = 0xFF303236;
            borderSubtle = 0xFF2D2F32; borderMedium = 0xFF414449;
            ink = 0xFFECECEE; muted = 0xFFA8A9AE; dim = 0xFF8B8E95;
            accent = 0xFFACBFD5; emerald = 0xFFA0C5AD; amber = 0xFFD4B98C; rose = 0xFFDFA9A6;
            buttonBg = 0xFFE8E8EA; buttonText = 0xFF202124; scrim = 0x85000000;
            pill = card; userBubble = active; send = buttonBg; sendIdle = alpha(buttonBg, .30f); sendIcon = buttonText; running = accent;
        } else {
            canvas = 0xFFFAF9F7; surface = 0xFFF5F4F1; card = 0xFFFFFFFF; cardSubtle = 0xFFF3F2F0;
            input = 0xFFFFFFFF; hover = 0xFFEFEEEC; active = 0xFFEAE8E4;
            borderSubtle = 0xFFE9E7E2; borderMedium = 0xFFD8D5CF;
            ink = 0xFF1F1E1D; muted = 0xFF5F5B55; dim = 0xFF6B665F;
            accent = 0xFF2F68A8; emerald = 0xFF256B43; amber = 0xFF8A5410; rose = 0xFFA33A35;
            // Text buttons use a deeper coral so white labels keep >= 4.5:1 contrast.
            buttonBg = 0xFFB85A3A; buttonText = 0xFFFFFFFF; scrim = 0x47000000;
            pill = 0xFFFFFFFF; userBubble = 0xFFEFEEEC; send = 0xFFD97757; sendIdle = 0xFFEDB9A6; sendIcon = 0xFFFFFFFF; running = 0xFF3478C6;
        }
    }

    static String themeMode(Context context) {
        String value = prefs(context).getString(THEME_KEY, THEME_SYSTEM);
        return THEME_DAY.equals(value) || THEME_NIGHT.equals(value) ? value : THEME_SYSTEM;
    }
    static void setThemeMode(Context context, String mode) { prefs(context).edit().putString(THEME_KEY, mode).apply(); }
    private static SharedPreferences prefs(Context context) { return context.getSharedPreferences(PREFS, Context.MODE_PRIVATE); }
    int themeStyle() { return dark ? R.style.AppTheme_Night : R.style.AppTheme_Day; }

    /** Status/navigation bar colour and icon contrast follow the active theme, not only the system. */
    @SuppressWarnings("deprecation")
    void applySystemBars(Window window) {
        if (window == null) return;
        window.setStatusBarColor(canvas); window.setNavigationBarColor(canvas);
        View decor = window.getDecorView();
        int flags = decor.getSystemUiVisibility() & ~(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
        if (!dark) flags |= View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        decor.setSystemUiVisibility(flags);
        if (Build.VERSION.SDK_INT >= 30 && window.getInsetsController() != null) {
            int mask = android.view.WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | android.view.WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
            window.getInsetsController().setSystemBarsAppearance(dark ? 0 : mask, mask);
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
        view.setBackground(new RippleDrawable(ColorStateList.valueOf(alpha(ink, dark ? .12f : .08f)), resting, shape(0xFFFFFFFF, radius)));
        view.setClickable(true); view.setFocusable(true);
    }
    void press(View view, int color, float radius) { press(view, color == 0 ? null : shape(color, radius), radius); }

    /**
     * Very soft float: a low ambient/spot shadow in DAY; in NIGHT shadows are invisible on the dark
     * canvas, so a hairline border separates the pill instead.
     */
    void floating(View view, float elevation) {
        view.setElevation(dp(elevation));
        if (Build.VERSION.SDK_INT >= 28) {
            view.setOutlineAmbientShadowColor(dark ? 0xFF000000 : 0x40000000);
            view.setOutlineSpotShadowColor(dark ? 0xFF000000 : 0x33000000);
        }
    }
    /** Floating surface background (pill or card) for the active theme. */
    Drawable pillBackground(float radius) { return dark ? outline(pill, borderSubtle, radius) : shape(pill, radius); }

    /** Icons are generated from web/appearance.js; see res/drawable/ic_*.xml. */
    private static int iconId(String name) {
        switch (name) {
            case "archive": return R.drawable.ic_archive;
            case "arrow_down": return R.drawable.ic_arrow_down;
            case "arrow_up": return R.drawable.ic_arrow_up;
            case "bell": return R.drawable.ic_bell;
            case "image": return R.drawable.ic_image;
            case "paperclip": return R.drawable.ic_paperclip;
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
            case "list": return R.drawable.ic_list;
            case "mark": return R.drawable.ic_mark;
            case "menu": return R.drawable.ic_menu;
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
            case "bolt": return R.drawable.ic_bolt;
            case "bolt_filled": return R.drawable.ic_bolt_filled;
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
    /** 44dp touch target with a 20dp glyph, matching the desktop icon-btn. */
    ImageView iconButton(String name, String description, Runnable action) {
        ImageView view = new ImageView(context); view.setImageDrawable(icon(name, muted));
        view.setScaleType(ImageView.ScaleType.CENTER_INSIDE); view.setPadding(dp(11), dp(11), dp(11), dp(11));
        view.setContentDescription(description); view.setLayoutParams(new LinearLayout.LayoutParams(dp(44), dp(44)));
        press(view, 0, 22); view.setOnClickListener(v -> { NativeHaptics.tick(v); action.run(); });
        view.setTooltipText(description);
        return view;
    }
    /** Floating white (night: card) circle with a soft shadow, as in the chat header. */
    ImageView circleButton(String name, String description, Runnable action) {
        ImageView view = new ImageView(context); view.setImageDrawable(icon(name, ink));
        view.setScaleType(ImageView.ScaleType.CENTER_INSIDE); view.setPadding(dp(12), dp(12), dp(12), dp(12));
        view.setContentDescription(description); view.setTooltipText(description);
        press(view, pillBackground(22), 22); floating(view, 3);
        view.setOnClickListener(v -> { NativeHaptics.tick(v); action.run(); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(dp(44), dp(44)); params.setMargins(dp(3), dp(4), dp(3), dp(6));
        view.setLayoutParams(params);
        return view;
    }
    TextView button(String value, Kind kind, Runnable click) {
        int fg = kind == Kind.PRIMARY ? buttonText : kind == Kind.DANGER ? rose : ink;
        TextView button = text(value, 14.5f, fg); button.setTypeface(medium());
        button.setGravity(Gravity.CENTER); button.setPadding(dp(18), dp(10), dp(18), dp(10)); button.setMinHeight(dp(44));
        button.setSingleLine(false); button.setMaxLines(3);
        Drawable resting = kind == Kind.PRIMARY ? shape(buttonBg, 22) : kind == Kind.GHOST ? null
                : kind == Kind.DANGER ? shape(alpha(rose, dark ? .14f : .09f), 22) : shape(dark ? hover : cardSubtle, 22);
        press(button, resting, 22);
        button.setOnClickListener(view -> { NativeHaptics.tick(view); click.run(); }); return button;
    }
    /** Compact chip, as in the desktop dispatcher bottom bar. */
    TextView chip(String value, String icon, Runnable click) {
        TextView chip = single(value, 12.5f, muted); chip.setGravity(Gravity.CENTER_VERTICAL);
        chip.setPadding(dp(9), 0, dp(8), 0); chip.setMinHeight(dp(32)); chip.setCompoundDrawablePadding(dp(6));
        if (icon != null) setStartIcon(chip, icon, muted, 15);
        press(chip, 0, 16); chip.setOnClickListener(view -> { NativeHaptics.tick(view); click.run(); });
        return chip;
    }
    /** Small tinted count chip (e.g. +1164 green / -0 red); only for real counts. */
    TextView countChip(String value, int color) {
        TextView chip = single(value, 11.5f, color); chip.setTypeface(medium());
        chip.setPadding(dp(6), dp(2), dp(6), dp(2)); chip.setBackground(shape(alpha(color, dark ? .18f : .13f), 6));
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
        TextView view = single(value, 12.5f, dim); view.setTypeface(medium()); view.setLetterSpacing(.02f);
        view.setPadding(dp(12), dp(16), dp(12), dp(7)); return view;
    }
    /** Rounded light-grey (night: card) container used for settings, files and task cards. */
    LinearLayout card(int padding) {
        LinearLayout card = column(padding); card.setBackground(dark ? outline(card(), borderSubtle, 20) : shape(cardSubtle, 20));
        return card;
    }
    private int card() { return card; }
    /** Status dot; pulsing when live. Animation is cancelled when detached. */
    View dot(int color, int size, boolean pulse) {
        View view = pulse ? new View(context) {
            private ObjectAnimator animation;
            private void sync() {
                if (!isShown() || !hasWindowFocus() || getWindowVisibility() != VISIBLE || !ValueAnimator.areAnimatorsEnabled()) { stop(); return; }
                if (animation != null) return;
                animation = ObjectAnimator.ofFloat(this, View.ALPHA, 1f, .3f);
                animation.setDuration(900); animation.setRepeatMode(ValueAnimator.REVERSE); animation.setRepeatCount(ValueAnimator.INFINITE); animation.start();
            }
            private void stop() { if (animation != null) { animation.cancel(); animation = null; setAlpha(1f); } }
            @Override public void onVisibilityAggregated(boolean visible) { super.onVisibilityAggregated(visible); if (visible) sync(); else stop(); }
            @Override public void onWindowFocusChanged(boolean focus) { super.onWindowFocusChanged(focus); sync(); }
            @Override protected void onDetachedFromWindow() { stop(); super.onDetachedFromWindow(); }
        } : new View(context);
        view.setBackground(shape(color, size)); view.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
        return view;
    }
    EditText field(String hint, int maximum) {
        EditText field = new EditText(context); field.setHint(hint); field.setTextColor(ink); field.setHintTextColor(dim); field.setTextSize(15);
        field.setSingleLine(true); field.setPadding(dp(14), dp(10), dp(14), dp(10));
        field.setBackground(dark ? outline(input, borderMedium, 14) : shape(cardSubtle, 14));
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        field.setSaveEnabled(false); field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(maximum)});
        return field;
    }
    /** Pill segment control; returns the container. Each option runs its action when tapped. */
    LinearLayout segments(String[] labels, int selected, java.util.function.IntConsumer choose) {
        LinearLayout group = row(); group.setPadding(dp(3), dp(3), dp(3), dp(3));
        group.setBackground(shape(dark ? cardSubtle : active, 20));
        for (int i = 0; i < labels.length; i++) {
            final int index = i; boolean on = i == selected;
            TextView option = single(labels[i], 13.5f, on ? ink : muted); option.setGravity(Gravity.CENTER);
            option.setPadding(dp(12), 0, dp(12), 0); if (on) option.setTypeface(medium());
            if (on) { press(option, dark ? outline(active, borderMedium, 17) : shape(card, 17), 17); floating(option, 1); }
            else press(option, 0, 17);
            option.setSelected(on); option.setContentDescription(labels[i] + (on ? " ✓" : ""));
            option.setOnClickListener(v -> { if (!on) NativeHaptics.tick(v); choose.accept(index); });
            group.addView(option, new LinearLayout.LayoutParams(0, dp(36), 1));
        }
        return group;
    }

    /** Bottom sheet: rounded top, grab handle, a close circle at the left and a centred title. */
    /** Runs whenever a bottom sheet is created (the Activity uses it to clear a lingering system toast). */
    Runnable onSheet;
    Dialog sheet(String title, View content, boolean tall) {
        if (onSheet != null) onSheet.run();
        Dialog dialog = new Dialog(context);
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);
        LinearLayout frame = column(0); frame.setBackground(topRounded(dark ? card : canvas, 26));
        LinearLayout grip = column(0); grip.setMinimumHeight(dp(28));
        View handle = new View(context); handle.setBackground(shape(borderMedium, 3));
        LinearLayout.LayoutParams handleParams = new LinearLayout.LayoutParams(dp(36), dp(5)); handleParams.gravity = Gravity.CENTER_HORIZONTAL;
        handleParams.topMargin = dp(8); grip.addView(handle, handleParams);
        if (title != null) {
            FrameLayout header = new FrameLayout(context); header.setPadding(dp(12), dp(4), dp(12), dp(4));
            TextView heading = single(title, 16.5f, ink); heading.setTypeface(medium()); heading.setGravity(Gravity.CENTER);
            if (Build.VERSION.SDK_INT >= 28) heading.setAccessibilityHeading(true);
            FrameLayout.LayoutParams headingParams = new FrameLayout.LayoutParams(-1, -2, Gravity.CENTER); headingParams.setMargins(dp(56), 0, dp(56), 0);
            header.addView(heading, headingParams);
            ImageView close = circleButton("close", context.getString(R.string.close), dialog::dismiss);
            close.setPadding(dp(13), dp(13), dp(13), dp(13)); close.setElevation(dp(dark ? 0 : 2));
            if (dark) press(close, shape(hover, 20), 20);
            header.addView(close, new FrameLayout.LayoutParams(dp(40), dp(40), Gravity.START | Gravity.CENTER_VERTICAL));
            grip.addView(header, new LinearLayout.LayoutParams(-1, dp(56)));
        }
        frame.addView(grip, new LinearLayout.LayoutParams(-1, -2));
        dragToDismiss(grip, frame, dialog);
        ScrollView scroll = new ScrollView(context); scroll.setFillViewport(false); scroll.addView(content);
        scroll.setClipToPadding(false);
        frame.addView(scroll, new LinearLayout.LayoutParams(-1, tall ? 0 : -2, tall ? 1 : 0));
        dialog.setContentView(frame);
        Window window = dialog.getWindow();
        if (window != null) {
            window.setBackgroundDrawable(new ColorDrawable(Color.TRANSPARENT));
            window.setGravity(Gravity.BOTTOM);
            int height = tall ? Math.round(context.getResources().getDisplayMetrics().heightPixels * .88f) : ViewGroup.LayoutParams.WRAP_CONTENT;
            window.setLayout(ViewGroup.LayoutParams.MATCH_PARENT, height);
            window.setWindowAnimations(android.R.style.Animation_InputMethod);
            window.addFlags(WindowManager.LayoutParams.FLAG_SECURE | WindowManager.LayoutParams.FLAG_DIM_BEHIND);
            window.setDimAmount(dark ? .55f : .28f);
            window.addFlags(WindowManager.LayoutParams.FLAG_DRAWS_SYSTEM_BAR_BACKGROUNDS); window.setNavigationBarColor(dark ? card : canvas);
            if (!dark) window.getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
            if (!tall) frame.setMinimumHeight(dp(120));
            frame.setPadding(0, 0, 0, dp(12));
        }
        dialog.setCanceledOnTouchOutside(true);
        return dialog;
    }
    /**
     * The grab handle is real: dragging the sheet's header down follows the finger and dismisses
     * past a short distance or on a downward fling; anything less springs back. The close circle
     * stays the accessible dismiss action, so no click is synthesised here.
     */
    @android.annotation.SuppressLint("ClickableViewAccessibility")
    private void dragToDismiss(View grip, View sheet, Dialog dialog) {
        final float[] origin = new float[1]; final boolean[] dragging = new boolean[1];
        final android.view.VelocityTracker[] tracker = new android.view.VelocityTracker[1];
        final int slop = android.view.ViewConfiguration.get(context).getScaledTouchSlop();
        grip.setOnTouchListener((view, event) -> {
            int action = event.getActionMasked();
            if (action == MotionEvent.ACTION_DOWN) {
                sheet.animate().cancel(); origin[0] = event.getRawY() - sheet.getTranslationY(); dragging[0] = false;
                if (tracker[0] != null) tracker[0].recycle();
                tracker[0] = android.view.VelocityTracker.obtain();
            }
            if (tracker[0] == null) return false;
            // Screen coordinates: the view itself moves with the sheet.
            MotionEvent absolute = MotionEvent.obtain(event); absolute.setLocation(event.getRawX(), event.getRawY());
            tracker[0].addMovement(absolute); absolute.recycle();
            if (action == MotionEvent.ACTION_MOVE) {
                float distance = Math.max(0, event.getRawY() - origin[0]);
                if (!dragging[0] && distance > slop) dragging[0] = true;
                if (dragging[0]) sheet.setTranslationY(distance);
            } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                tracker[0].computeCurrentVelocity(1000); float velocity = tracker[0].getYVelocity();
                tracker[0].recycle(); tracker[0] = null;
                boolean dismiss = action == MotionEvent.ACTION_UP && dragging[0] && (sheet.getTranslationY() > dp(110) || velocity > dp(900));
                if (dismiss) { NativeHaptics.tick(grip); sheet.animate().translationY(sheet.getHeight()).setDuration(160).withEndAction(dialog::dismiss).start(); }
                else sheet.animate().translationY(0).setDuration(180).start();
            }
            return true;
        });
    }
    GradientDrawable topRounded(int color, float radius) {
        GradientDrawable shape = new GradientDrawable(); shape.setColor(color);
        float r = dp(radius); shape.setCornerRadii(new float[]{r, r, r, r, 0, 0, 0, 0}); return shape;
    }
    /** One selectable sheet row: optional leading view, title, detail and trailing check. */
    LinearLayout sheetRow(View leading, String title, String detail, boolean selected, Runnable click) {
        LinearLayout row = row(); row.setPadding(dp(16), dp(10), dp(16), dp(10)); row.setMinimumHeight(dp(56));
        if (leading != null) {
            LinearLayout.LayoutParams params = leading.getLayoutParams() instanceof LinearLayout.LayoutParams
                    ? (LinearLayout.LayoutParams) leading.getLayoutParams() : new LinearLayout.LayoutParams(dp(30), dp(30));
            params.rightMargin = dp(14); row.addView(leading, params);
        }
        LinearLayout labels = column(0);
        TextView heading = single(title, 15.5f, ink); labels.addView(heading);
        if (detail != null && !detail.isEmpty()) { TextView sub = single(detail, 12.5f, dim); sub.setPadding(0, dp(3), 0, 0); labels.addView(sub); }
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (selected) row.addView(glyph("check", dark ? accent : send, 20));
        press(row, selected ? (dark ? active : hover) : 0, 16); row.setOnClickListener(view -> { NativeHaptics.tick(view); click.run(); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(dp(10), 0, dp(10), dp(2)); row.setLayoutParams(params);
        return row;
    }
    FrameLayout.LayoutParams frame(int width, int height, int gravity) { return new FrameLayout.LayoutParams(width, height, gravity); }

    /**
     * Thin blue ring shown only while the scope has live work. It rotates only while attached,
     * visible and animators are enabled (respects the system animator duration scale); otherwise
     * it draws a static arc.
     */
    @android.annotation.SuppressLint("ViewConstructor") // created in code only, with its colour
    static final class Ring extends View {
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG), track = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final RectF oval = new RectF();
        private boolean spinning;
        private final Runnable tick = new Runnable() {
            @Override public void run() {
                if (!spinning || !ValueAnimator.areAnimatorsEnabled()) { stop(); return; }
                float scale = Build.VERSION.SDK_INT >= 33 ? ValueAnimator.getDurationScale() : 1f;
                if (scale <= 0) { stop(); return; }
                double period = 1100.0 * scale;
                setRotation((float) (360 * (android.os.SystemClock.uptimeMillis() % period) / period));
                postDelayed(this, 50); // A 20dp status glyph does not need to drive a 120Hz window.
            }
        };
        Ring(Context context, int color, float stroke) {
            super(context);
            paint.setStyle(Paint.Style.STROKE); paint.setStrokeCap(Paint.Cap.ROUND); paint.setStrokeWidth(stroke); paint.setColor(color);
            track.setStyle(Paint.Style.STROKE); track.setStrokeWidth(stroke); track.setColor(alpha(color, .18f));
            setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        }
        @Override protected void onDraw(Canvas canvas) {
            float inset = paint.getStrokeWidth() / 2 + 1;
            oval.set(inset, inset, getWidth() - inset, getHeight() - inset);
            canvas.drawOval(oval, track);
            canvas.drawArc(oval, -90, 100, false, paint);
        }
        private void sync() {
            boolean run = isShown() && hasWindowFocus() && getWindowVisibility() == VISIBLE && ValueAnimator.areAnimatorsEnabled();
            if (run && !spinning) { spinning = true; tick.run(); }
            else if (!run) stop();
        }
        private void stop() {
            if (!spinning) return;
            spinning = false; removeCallbacks(tick); setRotation(0);
        }
        @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); sync(); }
        @Override protected void onDetachedFromWindow() { stop(); super.onDetachedFromWindow(); }
        @Override public void onWindowFocusChanged(boolean focus) { super.onWindowFocusChanged(focus); sync(); }
        @Override protected void onVisibilityChanged(View changed, int visibility) { super.onVisibilityChanged(changed, visibility); sync(); }
        @Override protected void onWindowVisibilityChanged(int visibility) { super.onWindowVisibilityChanged(visibility); sync(); }
    }
}
