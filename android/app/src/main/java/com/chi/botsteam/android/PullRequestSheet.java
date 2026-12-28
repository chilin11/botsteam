package com.chi.botsteam.android;

import android.app.Dialog;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONObject;

import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;

/** Read-only pull request and checks of one chat. Asks GitHub once per opening or Refresh; nothing polls. */
final class PullRequestSheet {
    interface Host {
        void request(ExecutorService executor, Callable<JSONObject> request, Consumer<JSONObject> done, Consumer<Exception> failed);
        /** Asks before leaving the app. */
        void openLink(String url);
        /** The computer no longer accepts this sign-in; the sheet is closed. */
        void signedOut(Exception error);
    }
    /** The computer may try three lookups of up to 20 seconds each. */
    private static final int TIMEOUT_MS = 65_000;
    /** Its own threads: a slow lookup never holds up the chat's requests. */
    private static final ExecutorService EXECUTOR = Executors.newFixedThreadPool(2, work -> { Thread thread = new Thread(work, "BotsTeam-pull-request"); thread.setDaemon(true); return thread; });

    private final NativeUi ui;
    private final boolean zh;
    private final ApiClient client;
    private final String path;
    private final Host host;
    private final LinearLayout body;
    private final Dialog sheet;
    private boolean loading;

    PullRequestSheet(NativeUi ui, boolean zh, ApiClient client, String path, Host host) {
        this.ui = ui; this.zh = zh; this.client = client; this.path = path; this.host = host;
        body = ui.column(0); body.setPadding(ui.dp(22), ui.dp(4), ui.dp(22), ui.dp(12));
        sheet = ui.sheet(t("Pull Request 与检查", "Pull request and checks"), body, false);
    }
    void show() { sheet.show(); load(); }
    private String t(String chinese, String english) { return zh ? chinese : english; }

    private void load() {
        if (loading) return;
        loading = true; body.removeAllViews();
        TextView state = ui.text(t("正在向 GitHub 查询…", "Asking GitHub…"), 14, ui.muted); state.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); body.addView(state);
        host.request(EXECUTOR, () -> client.getObject(path, TIMEOUT_MS), answer -> fill(PullRequestInfo.parse(answer)), error -> {
            PullRequestInfo info = PullRequestInfo.failed(error);
            if (info != null) { fill(info); return; }
            loading = false; sheet.dismiss(); host.signedOut(error);
        });
    }
    private void fill(PullRequestInfo info) {
        loading = false; if (!sheet.isShowing()) return;
        body.removeAllViews();
        if (!info.found()) {
            body.addView(ui.text(PullRequestInfo.reasonText(info.reason, zh), 14, ui.muted));
            if (!info.detail.isEmpty()) { TextView detail = ui.mono(info.detail, 12, ui.dim); detail.setTextIsSelectable(true); detail.setPadding(0, ui.dp(8), 0, 0); body.addView(detail); }
        } else {
            TextView title = ui.strong("#" + info.number + " " + info.title, 16); link(title, info.url); body.addView(title);
            TextView facts = ui.text(info.facts(zh), 13, ui.muted); facts.setPadding(0, ui.dp(6), 0, 0); body.addView(facts);
            int failed = info.count("fail", "cancel"), pending = info.count("pending");
            TextView summary = ui.text(info.summary(zh), 14, failed > 0 ? ui.rose : pending > 0 ? ui.amber : info.checks.isEmpty() ? ui.muted : ui.emerald);
            summary.setTypeface(NativeUi.medium()); summary.setPadding(0, ui.dp(14), 0, ui.dp(4)); body.addView(summary);
            for (PullRequestInfo.Check check : info.checks) body.addView(row(check));
        }
        TextView again = ui.button(t("刷新", "Refresh"), NativeUi.Kind.SUBTLE, this::load);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(16); body.addView(again, params);
    }
    private View row(PullRequestInfo.Check check) {
        LinearLayout row = ui.row(); row.setMinimumHeight(ui.dp(44)); row.setGravity(Gravity.CENTER_VERTICAL);
        int color = check.failed() ? ui.rose : check.bucket.equals("pending") ? ui.amber : check.bucket.equals("pass") ? ui.emerald : ui.dim;
        TextView state = ui.single(check.label(zh), 12.5f, color); row.addView(state, new LinearLayout.LayoutParams(ui.dp(68), -2));
        TextView name = ui.text(check.name, 14, ui.ink); row.addView(name, new LinearLayout.LayoutParams(0, -2, 1));
        if (!check.link.isEmpty()) row.addView(ui.glyph("chevron_right", ui.dim, 14));
        link(row, check.link); row.setContentDescription(check.name + " · " + state.getText()); return row;
    }
    private void link(View view, String url) {
        if (url.isEmpty()) return;
        ui.press(view, 0, 10); view.setOnClickListener(tapped -> host.openLink(url));
        if (view instanceof TextView) ((TextView) view).setTextColor(ui.accent);
    }
}
