package com.chi.botsteam.android;

import android.app.Activity;
import android.os.Handler;
import android.text.Editable;
import android.text.SpannableString;
import android.text.Spanned;
import android.text.style.BackgroundColorSpan;
import android.text.TextWatcher;
import android.view.View;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ImageView;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.net.URLEncoder;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.function.Consumer;
import java.util.function.Supplier;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Chat history search panel: query, paged hits and their rows. Opening a hit stays with the Activity. */
final class HistorySearch {
    interface Host {
        NativeUi ui();
        ApiClient api();
        JSONObject project();
        /** The search panel is the one on screen. */
        boolean showing();
        LinearLayout frame(String title, String subtitle);
        void request(Callable<JSONObject> request, Consumer<JSONObject> done, Consumer<Exception> failed);
        String serverError(Exception error);
        String displayName(String employee, String stored);
        void hideKeyboard();
        void open(String task, String project, String conversation, String source);
    }
    /** Which search is current, whether a batch is in flight and where the next one starts. */
    static final class Paging {
        private int generation;
        private boolean loading;
        private String scope = "";
        private long before; // cursor of the next older batch; 0 when nothing older remains

        boolean loading() { return loading; }
        boolean changeScope(String next) {
            if (scope.equals(next)) return false;
            scope = next; restart(); return true;
        }
        long before() { return before; }
        /** The cursor alone decides: a sparse batch can have no hits yet still leave older history to search. */
        boolean continues() { return before > 0; }
        /** Drops the current search: its late response no longer counts. */
        void restart() { generation++; loading = false; before = 0; }
        /** Marks a batch as in flight; its response hands the returned ticket to settle. */
        int begin() { loading = true; return generation; }
        /** Whether this response may touch the panel. A current one ends loading even after the panel was left. */
        boolean settle(int ticket, boolean showing) {
            if (ticket != generation) return false;
            loading = false;
            return showing;
        }
        void advance(long next) { before = next; }
    }
    private final Activity activity;
    private final Handler main;
    private final Host host;
    private final Runnable debounce = () -> run(false);
    private final List<JSONObject> found = new ArrayList<>();
    private final List<Supplier<View>> rows = new ArrayList<>();
    private DrawerList list;
    private Pattern highlight;
    private TextView status, more;
    private String query = "";
    private boolean projectOnly;
    private final Paging paging = new Paging();

    HistorySearch(Activity activity, Handler main, Host host) { this.activity = activity; this.main = main; this.host = host; }

    private String t(String zh, String en) { return activity.getResources().getBoolean(R.bool.ui_chinese) ? zh : en; }
    private static String s(JSONObject value, String key) { return ChatState.string(value, key); }
    private static String q(String value) {
        try { return URLEncoder.encode(value, "UTF-8"); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
    }

    /** Forgets the query and hits of the previous session. */
    void reset() {
        pause(); found.clear(); rows.clear(); query = ""; projectOnly = false; paging.restart();
        highlight = null; list = null; status = more = null;
    }
    /** The app went to the background: do not start the pending search. */
    void pause() { main.removeCallbacks(debounce); }
    /** Starts the next panel with this query; an empty or unchanged one keeps the current hits. */
    void prefill(String wanted) {
        pause();
        if (!wanted.isEmpty() && !wanted.equals(query)) { query = wanted; found.clear(); paging.restart(); }
    }

    private String scope() {
        String id = s(host.project(), "id");
        return projectOnly && !id.startsWith("direct_") ? id : "";
    }
    static Pattern literal(String query) {
        return Pattern.compile(Pattern.quote(query), Pattern.CASE_INSENSITIVE | Pattern.UNICODE_CASE);
    }

    void show() {
        NativeUi ui = host.ui(); JSONObject project = host.project();
        LinearLayout frame = host.frame(activity.getString(R.string.nav_search), t("含已归档 · 不含工具日志", "Archived included · no tool logs"));
        LinearLayout box = ui.row(); box.setBackground(ui.pillBackground(22)); ui.floating(box, 2); box.setPadding(ui.dp(14), 0, ui.dp(8), 0);
        box.addView(ui.glyph("search", ui.dim, 17));
        EditText input = ui.field(t("搜索消息与最终回复", "Search messages and final replies"), 400); input.setTextSize(15); input.setBackground(null); input.setPadding(ui.dp(10), 0, 0, 0);
        input.setImeOptions(EditorInfo.IME_ACTION_SEARCH | EditorInfo.IME_FLAG_NO_EXTRACT_UI); input.setText(this.query); input.setSelection(input.length());
        box.addView(input, new LinearLayout.LayoutParams(0, ui.dp(44), 1));
        ImageView clear = ui.iconButton("close", t("清空搜索", "Clear search"), () -> {
            input.setText(""); input.requestFocus(); activity.getSystemService(InputMethodManager.class).showSoftInput(input, 0);
        });
        clear.setVisibility(query.isEmpty() ? View.GONE : View.VISIBLE); box.addView(clear);
        LinearLayout.LayoutParams boxParams = new LinearLayout.LayoutParams(-1, ui.dp(44)); boxParams.setMargins(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(4)); frame.addView(box, boxParams);
        if (project != null && !s(project, "id").startsWith("direct_")) {
            CheckBox scoped = new CheckBox(activity); scoped.setText(activity.getString(R.string.search_project_only, s(project, "name"))); scoped.setTextColor(ui.muted); scoped.setTextSize(13);
            scoped.setChecked(projectOnly); scoped.setPadding(ui.dp(6), 0, 0, 0);
            scoped.setOnCheckedChangeListener((button, checked) -> { projectOnly = checked; run(false); });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, ui.dp(40)); params.setMargins(ui.dp(16), 0, ui.dp(16), 0); frame.addView(scoped, params);
        } else projectOnly = false;
        if (paging.changeScope(scope())) found.clear();
        status = ui.text("", 12.5f, ui.dim); status.setPadding(ui.dp(22), ui.dp(4), ui.dp(22), ui.dp(6)); status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        frame.addView(status);
        list = new DrawerList(activity); list.setPadding(ui.dp(12), 0, ui.dp(12), ui.dp(24));
        LinearLayout holder = ui.column(0);
        more = ui.button(t("继续搜索较早记录", "Search older history"), NativeUi.Kind.SUBTLE, () -> run(paging.continues()));
        more.setVisibility(View.GONE); LinearLayout.LayoutParams moreParams = new LinearLayout.LayoutParams(-1, -2); moreParams.setMargins(ui.dp(4), ui.dp(10), ui.dp(4), 0);
        holder.addView(more, moreParams);
        list.addFooterView(holder, null, false); frame.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
        rows.clear(); for (JSONObject hit : found) rows.add(() -> row(hit));
        list.submit(rows);
        input.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) {
                if (text.toString().equals(HistorySearch.this.query)) return;
                HistorySearch.this.query = text.toString(); main.removeCallbacks(debounce); found.clear(); paging.restart();
                rows.clear(); list.submit(rows); more.setVisibility(View.GONE); status.setText("");
                clear.setVisibility(text.length() == 0 ? View.GONE : View.VISIBLE);
                if (!HistorySearch.this.query.trim().isEmpty()) main.postDelayed(debounce, 350);
            }
            @Override public void afterTextChanged(Editable text) {}
        });
        input.setOnEditorActionListener((view, action, event) -> {
            if (event == null || event.getAction() == android.view.KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0) {
                run(false); host.hideKeyboard();
            }
            return true;
        });
        if (paging.loading()) status.setText(t("正在搜索…", "Searching…"));
        else if (found.isEmpty() && !this.query.trim().isEmpty() && !paging.continues()) run(false);
        else if (found.isEmpty() && paging.continues()) status.setText(t("本批未命中，可继续搜索较早记录。", "No match in this batch. Continue into older history."));
        else if (found.isEmpty()) {
            input.requestFocus();
            main.postDelayed(() -> { if (input.isAttachedToWindow() && input.hasFocus()) activity.getSystemService(InputMethodManager.class).showSoftInput(input, 0); }, 200);
        }
        else status.setText(t("找到 " + found.size() + " 条", found.size() + (found.size() == 1 ? " result" : " results")));
        more.setVisibility(paging.continues() && found.size() < 200 ? View.VISIBLE : View.GONE); more.setEnabled(!paging.loading());
    }
    private void run(boolean append) {
        pause();
        String query = this.query.trim(); ApiClient client = host.api();
        if (client == null || query.isEmpty() || !host.showing() || status == null) return;
        if (query.codePointCount(0, query.length()) > 200) { status.setText(t("关键词最多 200 个字符", "Use at most 200 characters")); return; }
        String scope = scope();
        if (paging.changeScope(scope)) append = false;
        if (paging.loading()) return;
        if (!append) {
            paging.restart(); found.clear(); rows.clear(); list.submit(rows); list.setSelection(0);
            more.setVisibility(View.GONE); highlight = literal(query);
        }
        long before = paging.before();
        int ticket = paging.begin(); status.setText(t("正在搜索…", "Searching…")); more.setEnabled(false);
        host.request(() -> client.getObject("/api/history/search?q=" + q(query) + "&before=" + before + (scope.isEmpty() ? "" : "&project_id=" + q(scope))), page -> {
            if (!paging.settle(ticket, host.showing())) return;
            more.setEnabled(true);
            JSONArray hits = page.optJSONArray("hits"); long next = page.has("next_before") ? page.optLong("next_before", -1) : -1;
            if (hits == null || next < 0 || (before > 0 && next >= before)) {
                status.setText(t("搜索结果格式无效", "Invalid search result")); more.setText(t("重试搜索", "Retry search")); more.setVisibility(View.VISIBLE); return;
            }
            Set<String> known = new HashSet<>(); for (JSONObject hit : found) known.add(s(hit, "task_id"));
            for (int i = 0; i < hits.length() && found.size() < 200; i++) {
                JSONObject hit = hits.optJSONObject(i);
                if (hit == null || s(hit, "task_id").isEmpty() || !known.add(s(hit, "task_id"))) continue;
                found.add(hit); rows.add(() -> row(hit));
            }
            list.submit(rows);
            paging.advance(next);
            more.setText(t("继续搜索较早记录", "Search older history")); more.setVisibility(next > 0 && found.size() < 200 ? View.VISIBLE : View.GONE);
            int count = found.size();
            status.setText(count >= 200 ? t("已显示 200 条，请缩小关键词或项目范围。", "200 results shown; narrow your query or project scope.")
                    : count > 0 ? t("找到 " + count + " 条" + (next > 0 ? "，还有较早记录可查" : ""), count + (count == 1 ? " result" : " results") + (next > 0 ? "; older history remains" : ""))
                    : next > 0 ? t("本批未命中，可继续搜索较早记录。", "No match in this batch. Continue into older history.") : t("没有匹配的记录。", "No matching history."));
        }, error -> {
            if (!paging.settle(ticket, host.showing())) return;
            more.setEnabled(true); String reason = host.serverError(error);
            status.setText(activity.getString(R.string.search_error, reason == null ? t("连接中断", "connection lost") : reason));
            more.setText(t("重试搜索", "Retry search")); more.setVisibility(View.VISIBLE);
        });
    }
    private View row(JSONObject hit) {
        NativeUi ui = host.ui(); LinearLayout row = ui.column(0); row.setPadding(ui.dp(14), ui.dp(10), ui.dp(14), ui.dp(10));
        String source = s(hit, "source"); String sourceLabel = source.equals("user") ? t("用户消息", "User message") : source.equals("steer") ? t("补充指令", "Follow-up")
                : source.equals("reply") ? t("最终回复", "Final reply") : source.equals("summary") ? t("历史摘要 · 非完整回复", "Legacy summary · not full reply") : "";
        String employee = host.displayName(s(hit, "employee_id"), s(hit, "employee_name"));
        String title = !s(hit, "conversation_title").isEmpty() ? s(hit, "conversation_title") : !s(hit, "title").isEmpty() ? s(hit, "title") : employee;
        TextView heading = ui.single(title, 15, ui.ink); heading.setTypeface(NativeUi.medium()); row.addView(heading);
        StringBuilder meta = new StringBuilder();
        for (String part : new String[]{s(hit, "project_id").startsWith("direct_") ? t("单聊", "Direct chat") : s(hit, "project_name"), employee, sourceLabel,
                s(hit, "loop_id").isEmpty() ? "" : "Loop", hit.optBoolean("archived") ? t("已归档 · 恢复并打开", "Archived · restore and open") : ""})
            if (!part.isEmpty()) meta.append(meta.length() == 0 ? "" : " · ").append(part);
        TextView detail = ui.text(meta.toString(), 12, ui.dim); detail.setPadding(0, ui.dp(3), 0, ui.dp(6)); row.addView(detail);
        SpannableString text = new SpannableString(s(hit, "snippet")); Matcher matches = highlight.matcher(text);
        while (matches.find()) text.setSpan(new BackgroundColorSpan(NativeUi.alpha(ui.amber, .24f)), matches.start(), matches.end(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        TextView snippet = ui.text("", 14, ui.ink); snippet.setText(text); row.addView(snippet);
        row.setContentDescription(title + " · " + meta + " · " + s(hit, "snippet"));
        ui.press(row, 0, 16); row.setOnClickListener(view -> { NativeHaptics.tick(view); host.open(s(hit, "task_id"), s(hit, "project_id"), s(hit, "conversation_id"), source); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(2); row.setLayoutParams(params);
        return row;
    }
}
