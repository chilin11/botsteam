package com.chi.botsteam.android;

import android.content.Context;
import android.content.SharedPreferences;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.Switch;
import android.widget.TextView;
import java.util.function.IntConsumer;

/** Phone-only reading preferences. Values are SP offsets and still honor Android font scaling. */
final class PhoneSettings {
    private static final String PREFS = "botsteam_reading";
    private static final String CHAT_SIZE = "chat_size", CODE_SIZE = "code_size", FOLD = "fold_long", USAGE = "show_usage";
    private static final int DEFAULT = 1;
    final int chatSize, codeSize;
    final boolean foldLong, showUsage;

    PhoneSettings(Context context) {
        SharedPreferences values = prefs(context);
        chatSize = sizeIndex(values.getInt(CHAT_SIZE, DEFAULT));
        codeSize = sizeIndex(values.getInt(CODE_SIZE, DEFAULT));
        foldLong = values.getBoolean(FOLD, true);
        showUsage = values.getBoolean(USAGE, true);
    }

    static int sizeIndex(int value) { return value >= 0 && value <= 2 ? value : DEFAULT; }
    static float sized(float base, int value) { return base + (sizeIndex(value) - DEFAULT) * 2f; }
    float chat(float base) { return sized(base, chatSize); }
    float code(float base) { return sized(base, codeSize); }
    private static SharedPreferences prefs(Context context) { return context.getSharedPreferences(PREFS, Context.MODE_PRIVATE); }

    static void appearance(NativeUi ui, LinearLayout body, boolean zh, Runnable apply) {
        Context context = ui.context;
        LinearLayout content = card(ui, body, 14);
        String mode = NativeUi.themeMode(context);
        String[] modes = {NativeUi.THEME_SYSTEM, NativeUi.THEME_DAY, NativeUi.THEME_NIGHT};
        int selected = mode.equals(NativeUi.THEME_DAY) ? 1 : mode.equals(NativeUi.THEME_NIGHT) ? 2 : 0;
        addChoice(ui, content, zh ? "主题" : "Theme", new String[]{zh ? "系统" : "System", zh ? "日间" : "Day", zh ? "夜间" : "Night"}, selected, choice -> {
            if (choice != selected) { NativeUi.setThemeMode(context, modes[choice]); apply.run(); }
        });
        String[] sizes = zh ? new String[]{"小", "默认", "大"} : new String[]{"Small", "Default", "Large"};
        addChoice(ui, content, zh ? "聊天字号" : "Chat text size", sizes, ui.reading.chatSize,
                choice -> setSize(context, CHAT_SIZE, ui.reading.chatSize, choice, apply));
        addChoice(ui, content, zh ? "代码字号" : "Code text size", sizes, ui.reading.codeSize,
                choice -> setSize(context, CODE_SIZE, ui.reading.codeSize, choice, apply));

        body.addView(ui.sectionTitle(zh ? "实时预览" : "Live preview"));
        LinearLayout preview = card(ui, body, 14);
        TextView example = ui.text(zh ? "修改已完成，相关检查通过。" : "The change is ready and the relevant checks passed.", ui.reading.chat(16.5f), ui.ink);
        preview.addView(example);
        ui.gap(preview, 10);
        TextView code = ui.mono("go test ./…", ui.reading.code(14), ui.ink);
        code.setPadding(ui.dp(10), ui.dp(8), ui.dp(10), ui.dp(8)); code.setBackground(ui.shape(ui.input, 10)); preview.addView(code);
        TextView note = ui.text(zh ? "仅在这台手机生效，仍遵循系统字体缩放。" : "Applies on this phone and respects the system font scale.", 12.5f, ui.dim);
        note.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); body.addView(note);
        body.addView(ui.button(zh ? "恢复默认外观" : "Reset appearance", NativeUi.Kind.SUBTLE, () -> {
            NativeUi.setThemeMode(context, NativeUi.THEME_SYSTEM);
            prefs(context).edit().remove(CHAT_SIZE).remove(CODE_SIZE).apply(); apply.run();
        }), new LinearLayout.LayoutParams(-1, -2));
    }

    private static void setSize(Context context, String key, int previous, int next, Runnable apply) {
        if (previous == next) return;
        prefs(context).edit().putInt(key, sizeIndex(next)).apply(); apply.run();
    }

    private static void addChoice(NativeUi ui, LinearLayout parent, String title, String[] labels, int selected, IntConsumer choose) {
        if (parent.getChildCount() != 0) ui.gap(parent, 14);
        TextView heading = ui.strong(title, 14.5f); heading.setPadding(0, 0, 0, ui.dp(6)); parent.addView(heading);
        LinearLayout choice = ui.segments(labels, selected, choose);
        choice.setContentDescription(title);
        for (int i = 0; i < labels.length; i++) {
            View option = choice.getChildAt(i);
            option.setPadding(ui.dp(6), 0, ui.dp(6), 0);
            option.getLayoutParams().height = ui.dp(44);
            option.setContentDescription(title + " · " + labels[i] + (i == selected ? " ✓" : ""));
        }
        parent.addView(choice, new LinearLayout.LayoutParams(-1, -2));
    }

    static void chat(NativeUi ui, LinearLayout body, boolean zh, Runnable apply) {
        Context context = ui.context;
        LinearLayout card = card(ui, body, 14);
        addSwitch(ui, card, zh ? "折叠长回复" : "Fold long replies",
                zh ? "收起已完成的长正文；团队成员的结论仍可点开看全文。" : "Keeps long, finished replies short. Member conclusions can still be opened.",
                ui.reading.foldLong, checked -> { prefs(context).edit().putBoolean(FOLD, checked).apply(); apply.run(); });
        card.addView(ui.rule());
        addSwitch(ui, card, zh ? "聊天中显示本轮用量" : "Show round usage in chat",
                zh ? "关闭后仍可在后台任务查看用量明细。" : "Usage details stay available in Background tasks.",
                ui.reading.showUsage, checked -> { prefs(context).edit().putBoolean(USAGE, checked).apply(); apply.run(); });
        card.addView(ui.rule());
        addSwitch(ui, card, zh ? "触觉反馈" : "Haptic feedback",
                zh ? "遵守系统设置；流式回复和同步不会振动。" : "Respects system haptics. Streaming and sync stay silent.",
                NativeHaptics.enabled(context), checked -> { NativeHaptics.setEnabled(context, checked); if (checked) NativeHaptics.tick(card); });
        card.addView(ui.rule());
        TranscriptCache cache = TranscriptCache.get(context);
        addSwitch(ui, card, zh ? "本地加密缓存聊天正文" : "Keep encrypted chat copies",
                zh ? "最近的会话先显示本机副本，再同步。只加密保存在这台手机，7 天未打开自动删除；关闭会立即清除全部副本和密钥。" : "Recent chats open from this phone’s copy, then sync. Encrypted, on this phone only, deleted after 7 days unopened. Turning this off removes every copy and its key at once.",
                cache.enabled(), checked -> TranscriptCache.run(() -> {
                    try { cache.setEnabled(checked); }
                    catch (Exception incomplete) { card.post(() -> android.widget.Toast.makeText(context, zh ? "聊天副本未能完全清除，请重新开关一次。" : "The chat copies could not be fully removed. Turn this on and off again.", android.widget.Toast.LENGTH_LONG).show()); }
                }));
    }

    static LinearLayout card(NativeUi ui, LinearLayout parent, int padding) {
        LinearLayout card = ui.card(padding);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.bottomMargin = ui.dp(6); parent.addView(card, params);
        return card;
    }

    @SuppressWarnings("UseSwitchCompatOrMaterialCode") // This native client has no AndroidX dependencies.
    private static void addSwitch(NativeUi ui, LinearLayout card, String title, String description, boolean checked,
                                  java.util.function.Consumer<Boolean> write) {
        Switch toggle = new Switch(ui.context);
        toggle.setText(title); toggle.setTextSize(15); toggle.setTextColor(ui.ink); toggle.setMinHeight(ui.dp(48));
        toggle.setChecked(checked);
        card.addView(toggle, new LinearLayout.LayoutParams(-1, -2));
        TextView detail = ui.text(description, 12.5f, ui.dim); detail.setPadding(0, 0, 0, ui.dp(9)); card.addView(detail);
        toggle.setOnCheckedChangeListener((button, on) -> write.accept(on));
    }
}
