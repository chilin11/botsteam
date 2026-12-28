package com.chi.botsteam.android;

import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.View;
import android.view.WindowInsets;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.List;
import java.util.Locale;
import java.util.function.BiFunction;
import java.util.function.Consumer;
import java.util.function.IntConsumer;
import java.util.function.Supplier;

final class Sidebar extends LinearLayout {
    final DrawerList list;
    private final NativeUi ui;
    private final boolean zh;
    private final LinearLayout header, tabs, shortcuts;
    private final FrameLayout notifications;
    private final TextView badge;
    private final EditText input;
    private final Runnable search;
    private String needle;

    Sidebar(NativeUi ui, String origin, String query, Runnable filter, Consumer<String> history, Consumer<String> panel) {
        super(ui.context);
        this.ui = ui;
        zh = getResources().getBoolean(R.bool.ui_chinese);
        setOrientation(VERTICAL); setClickable(true); setElevation(ui.dp(12));
        GradientDrawable shape = new GradientDrawable(); shape.setColor(ui.dark ? ui.surface : ui.canvas); float corner = ui.dp(26);
        shape.setCornerRadii(new float[]{0, 0, corner, corner, corner, corner, 0, 0}); setBackground(shape);
        header = ui.row(); header.setPadding(ui.dp(18), ui.dp(8), ui.dp(8), ui.dp(4));
        header.addView(ui.glyph("mark", ui.ink, 23));
        LinearLayout brand = ui.column(0); brand.setPadding(ui.dp(10), 0, ui.dp(4), 0);
        TextView name = ui.strong(label(R.string.app_name), 17); name.setTypeface(android.graphics.Typeface.DEFAULT_BOLD); brand.addView(name);
        TextView host = ui.single(origin.replaceFirst("^https?://", ""), 12, ui.dim); host.setPadding(0, ui.dp(2), 0, 0); brand.addView(host);
        header.addView(brand, new LayoutParams(0, -2, 1));
        notifications = new FrameLayout(getContext()); ui.press(notifications, 0, 24);
        notifications.setOnClickListener(v -> { NativeHaptics.tick(v); panel.accept("notifications"); });
        notifications.addView(ui.glyph("bell", ui.ink, 20), new FrameLayout.LayoutParams(ui.dp(20), ui.dp(20), Gravity.CENTER));
        badge = ui.countChip("", ui.rose); badge.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        badge.setTextColor(ui.canvas); badge.setBackground(ui.shape(ui.rose, 10)); badge.setPadding(ui.dp(4), 0, ui.dp(4), 0);
        badge.setGravity(Gravity.CENTER); badge.setMinWidth(ui.dp(17)); badge.setMinHeight(ui.dp(17));
        notifications.addView(badge, new FrameLayout.LayoutParams(-2, -2, Gravity.TOP | Gravity.END));
        header.addView(notifications, new LayoutParams(ui.dp(46), ui.dp(46)));
        header.addView(ui.iconButton("settings", label(R.string.nav_settings), () -> panel.accept("settings")));
        addView(header);

        list = new DrawerList(getContext()); list.setPadding(ui.dp(10), 0, ui.dp(10), ui.dp(12));
        LinearLayout box = ui.row(); box.setBackground(ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 22) : ui.shape(ui.hover, 22));
        box.setPadding(ui.dp(14), 0, 0, 0); box.addView(ui.glyph("search", ui.dim, 16));
        input = new EditText(getContext()); input.setBackground(null); input.setHint(t("搜索会话、项目或 Bot", "Search chats, projects or Bots"));
        input.setTextSize(15); input.setSingleLine(true); input.setSaveEnabled(false); input.setPadding(ui.dp(8), 0, ui.dp(4), 0);
        input.setTextColor(ui.ink); input.setHintTextColor(ui.dim); input.setText(query); input.setSelection(input.length());
        input.setImeOptions(EditorInfo.IME_ACTION_SEARCH | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        search = () -> history.accept(query().trim());
        input.setOnEditorActionListener((v, action, event) -> {
            if (action != EditorInfo.IME_ACTION_SEARCH && (event == null || event.getKeyCode() != KeyEvent.KEYCODE_ENTER)) return false;
            if (event == null || event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0) search.run();
            return true;
        });
        ImageView clear = ui.iconButton("close", t("清空搜索", "Clear search"), () -> { input.setText(""); input.requestFocus(); });
        clear.setVisibility(query.isEmpty() ? GONE : VISIBLE);
        needle = query.trim().toLowerCase(Locale.ROOT);
        input.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) {
                clear.setVisibility(text.length() == 0 ? GONE : VISIBLE);
                needle = text.toString().trim().toLowerCase(Locale.ROOT);
                filter.run(); list.setSelection(0);
            }
            @Override public void afterTextChanged(Editable text) {}
        });
        box.addView(input, new LayoutParams(0, -1, 1)); box.addView(clear);
        LayoutParams boxParams = new LayoutParams(-1, ui.dp(44)); boxParams.setMargins(ui.dp(14), ui.dp(6), ui.dp(14), ui.dp(8)); addView(box, boxParams);
        tabs = ui.row(); tabs.setPadding(ui.dp(12), 0, ui.dp(12), ui.dp(3)); addView(tabs);
        addView(list, new LayoutParams(-1, 0, 1));
        shortcuts = ui.column(0); shortcuts.addView(ui.rule());
        LinearLayout first = shortcutRow(), second = shortcutRow();
        shortcut(first, "search", R.string.nav_search, search);
        shortcut(first, "folder", R.string.nav_files, () -> panel.accept("files"));
        shortcut(second, "refresh", R.string.nav_loops, () -> panel.accept("loops"));
        shortcut(second, "list", R.string.nav_workflows, () -> panel.accept("workflows"));
        shortcuts.setPadding(ui.dp(10), 0, ui.dp(10), ui.dp(6)); addView(shortcuts);
    }

    private String label(int id) { return getResources().getString(id); }
    private String t(String chinese, String english) { return zh ? chinese : english; }
    private LinearLayout shortcutRow() { LinearLayout row = ui.row(); shortcuts.addView(row); return row; }
    private void shortcut(LinearLayout row, String icon, int id, Runnable action) {
        TextView item = ui.text(label(id), 13.5f, ui.ink); item.setContentDescription(label(id)); item.setGravity(Gravity.CENTER_VERTICAL);
        item.setMinHeight(ui.dp(48)); item.setPadding(ui.dp(9), ui.dp(5), ui.dp(4), ui.dp(5)); item.setLineSpacing(0, 1.08f);
        ui.setStartIcon(item, icon, ui.muted, 18); item.setCompoundDrawablePadding(ui.dp(8)); ui.press(item, 0, 12);
        item.setOnClickListener(v -> { NativeHaptics.tick(v); action.run(); }); row.addView(item, new LayoutParams(0, -2, 1));
    }
    @Override protected void onMeasure(int width, int height) {
        WindowInsets insets = getRootWindowInsets();
        boolean typing = input.hasFocus() && (Build.VERSION.SDK_INT >= 30 && insets != null
                ? insets.isVisible(WindowInsets.Type.ime()) : MeasureSpec.getSize(height) < getResources().getDisplayMetrics().heightPixels * .75f);
        shortcuts.setVisibility(typing ? GONE : VISIBLE);
        header.setVisibility(typing && MeasureSpec.getSize(height) < ui.dp(420) ? GONE : VISIBLE);
        super.onMeasure(width, height);
    }
    void unread(int count) {
        String description = label(R.string.nav_notifications) + (count > 0 ? t("，" + count + " 条未读", ", " + count + " unread") : "");
        notifications.setContentDescription(description); notifications.setTooltipText(description);
        badge.setText(count > 99 ? "99+" : String.valueOf(count)); badge.setVisibility(count > 0 ? VISIBLE : GONE);
    }
    void tabs(int selected, IntConsumer select, Runnable addProject) {
        tabs.removeAllViews();
        LinearLayout group = ui.segments(new String[]{t("最近", "Recent"), t("项目", "Projects"), "Bots"}, selected, select);
        for (int i = 0; i < group.getChildCount(); i++) {
            View option = group.getChildAt(i); option.setPadding(ui.dp(2), 0, ui.dp(2), 0); option.getLayoutParams().height = ui.dp(42);
        }
        tabs.addView(group, new LayoutParams(0, -2, 1));
        if (selected == 1) tabs.addView(ui.iconButton("plus", t("添加工程", "Add project"), addProject));
    }
    String query() { return input.getText().toString(); }
    boolean searching() { return !needle.isEmpty(); }
    boolean matches(String... values) {
        if (!searching()) return true;
        for (String value : values) if (value != null && value.toLowerCase(Locale.ROOT).contains(needle)) return true;
        return false;
    }
    void searchRow(List<Supplier<View>> rows) {
        if (searching()) rows.add(() -> {
            TextView find = ui.single(t("搜索聊天记录：", "Search history: ") + query().trim(), 14, ui.accent);
            find.setPadding(ui.dp(10), 0, ui.dp(10), 0); find.setMinHeight(ui.dp(46)); find.setGravity(Gravity.CENTER_VERTICAL);
            ui.setEndIcon(find, "chevron_right", ui.accent, 16); ui.press(find, 0, 12); find.setOnClickListener(v -> search.run()); return find;
        });
    }
    void hint(List<Supplier<View>> rows, String message) {
        rows.add(() -> { TextView label = ui.text(message, 13, ui.muted); label.setPadding(ui.dp(10), ui.dp(12), ui.dp(10), ui.dp(8)); return label; });
    }
    interface RecentRow {
        View create(JSONObject item, String pid, String cid, String employee, boolean solo, String scope, String title, ChatStatus.Kind status, String attention);
    }
    void recents(List<Supplier<View>> rows, JSONArray recents, boolean recentsUnsupported, boolean recentsFailed, boolean runningRecentsOnly,
                 BiFunction<String, String, String> displayName, RecentRow recentRow, Runnable toggle) {
        if (recentsUnsupported) { hint(rows, t("更新电脑端 BotsTeam 后即可查看最近会话，也可以从「项目」或「Bots」打开聊天。", "Update BotsTeam on the computer for Recent, or open chats from Projects or Bots.")); return; }
        if (recentsFailed) hint(rows, t("暂时未能更新最近会话，将自动重试。", "Couldn’t refresh recent chats. Retrying automatically."));
        if (recents == null) { if (!recentsFailed) hint(rows, t("正在读取最近会话…", "Loading recent chats…")); return; }
        int visible = 0, running = 0;
        boolean canFilter = !recentsFailed && (recents.length() == 0 || recents.optJSONObject(0) != null && recents.optJSONObject(0).has("status"));
        int header = rows.size();
        for (int i = 0; i < recents.length(); i++) {
            JSONObject item = recents.optJSONObject(i);
            String pid = ChatState.string(item, "project_id"), cid = ChatState.string(item, "conversation_id"), employee = ChatState.string(item, "employee_id"), channel = ChatState.string(item, "channel");
            boolean solo = "direct".equals(channel);
            if (!RecentScope.valid(pid, cid, employee, channel)) continue;
            String scope = pid.startsWith("direct_") ? t("私聊", "Direct chat") : ChatState.string(item, "project_name");
            String title = solo ? displayName.apply(employee, ChatState.string(item, "title")) : ChatState.string(item, "title");
            if (title.isEmpty()) title = solo ? t("Bot 私聊", "Direct chat") : t("会话", "Chat");
            if (!matches(title, scope)) continue;
            String labelText = title; ChatStatus.Kind status = recentsFailed ? ChatStatus.Kind.NONE : ChatStatus.recent(item); String attention = ChatState.string(item, "attention_type");
            if (status == ChatStatus.Kind.RUNNING) running++;
            else if (canFilter && runningRecentsOnly) continue;
            rows.add(() -> recentRow.create(item, pid, cid, employee, solo, scope, labelText, status, attention)); visible++;
        }
        // A full page may leave older running chats out, so the filter is offered even when none is listed.
        if (canFilter && (running > 0 || runningRecentsOnly || recents.length() >= RecentFeed.LIMIT)) {
            String count = running > 0 || runningRecentsOnly ? " · " + running : "";
            rows.add(header, () -> {
                LinearLayout bar = ui.row(); bar.setPadding(ui.dp(8), ui.dp(4), 0, ui.dp(6));
                TextView filter = ui.chip(t("运行中", "Running") + count, null, toggle);
                filter.setSelected(runningRecentsOnly); filter.setTextColor(runningRecentsOnly ? ui.running : ui.muted);
                ui.press(filter, runningRecentsOnly ? NativeUi.alpha(ui.running, .14f) : ui.active, 12);
                bar.addView(filter, new LinearLayout.LayoutParams(-2, ui.dp(36))); return bar;
            });
        }
        if (visible == 0 && canFilter && runningRecentsOnly) hint(rows, t("没有匹配的运行中会话。", "No matching running chats."));
        else if (visible == 0 && !recentsFailed) hint(rows, !searching() ? t("还没有最近会话。从「项目」或「Bots」开始聊天。", "No recent chats yet. Start one in Projects or Bots.") : t("没有匹配的最近会话。", "No matching recent chats."));
    }
    TextView chatStateBadge(ChatStatus.Kind status, String state) {
        TextView badge = ui.countChip(state, statusColor(status));
        badge.setMaxWidth((getWidth() > 0 ? getWidth() : ui.dp(320)) * 2 / 5);
        return badge;
    }
    private int statusColor(ChatStatus.Kind kind) {
        switch (kind) {
            case ATTENTION: return ui.amber;
            case FAILED: return ui.rose;
            case RUNNING: return ui.running;
            default: return ui.dim;
        }
    }
}
