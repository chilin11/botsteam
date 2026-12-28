package com.chi.botsteam.android;

import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONObject;

import java.util.List;

/** Navigation and follow-up controls for the current chat. No per-run telemetry or extra reads. */
final class ChatWorkStrip {
    final TextView stop, queue;
    private final NativeUi ui;
    private final boolean zh;
    private final LinearLayout strip, details;
    private final TextView title, subtitle;
    private final RowStamp stamp = new RowStamp();

    ChatWorkStrip(LinearLayout dock, NativeUi ui, boolean zh, Runnable inspect, Runnable toggle, Runnable cancel) {
        this.ui = ui; this.zh = zh;
        strip = ui.row(); strip.setPadding(ui.dp(4), ui.dp(2), ui.dp(5), ui.dp(2)); strip.setVisibility(View.GONE);
        strip.setBackground(ui.pillBackground(20)); ui.floating(strip, 2);
        details = ui.row(); details.setMinimumHeight(ui.dp(46)); details.setPadding(ui.dp(9), ui.dp(4), ui.dp(4), ui.dp(4));
        ui.press(details, 0, 16); details.setOnClickListener(v -> { NativeHaptics.tick(v); inspect.run(); });
        details.addView(ui.dot(ui.running, 7, false));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(8), 0, ui.dp(3), 0);
        title = ui.single("", 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); labels.addView(title);
        subtitle = ui.single("", 12, ui.muted); subtitle.setPadding(0, ui.dp(2), 0, 0); labels.addView(subtitle);
        details.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        details.addView(ui.glyph("chevron_right", ui.dim, 14));
        strip.addView(details, new LinearLayout.LayoutParams(0, -2, 1));
        queue = ui.chip(t("下一轮", "Next turn"), null, toggle); queue.setGravity(Gravity.CENTER);
        strip.addView(queue, new LinearLayout.LayoutParams(-2, ui.dp(40)));
        stop = ui.single(t("停止", "Stop"), 13.5f, ui.rose); stop.setTypeface(NativeUi.medium()); stop.setGravity(Gravity.CENTER);
        stop.setPadding(ui.dp(10), 0, ui.dp(10), 0); stop.setCompoundDrawablePadding(ui.dp(5)); ui.setStartIcon(stop, "stop", ui.rose, 14);
        ui.press(stop, NativeUi.alpha(ui.rose, ui.dark ? .16f : .10f), 18); stop.setOnClickListener(v -> cancel.run());
        stop.setContentDescription(t("停止此会话的执行", "Stop work in this chat"));
        LinearLayout.LayoutParams button = new LinearLayout.LayoutParams(-2, ui.dp(40)); button.leftMargin = ui.dp(4); strip.addView(stop, button);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(2), ui.dp(3), ui.dp(2), ui.dp(6));
        dock.addView(strip, params);
    }
    private String t(String chinese, String english) { return zh ? chinese : english; }

    static String count(List<JSONObject> active, boolean zh) {
        int queued = 0;
        for (JSONObject task : active) if ("pending".equals(ChatState.string(task, "status"))) queued++;
        int total = active.size();
        if (queued == total) return zh ? total + " 项排队中" : total + " queued";
        String text = zh ? total + " 项任务" : total + (total == 1 ? " task" : " tasks");
        return queued == 0 ? text : text + " · " + queued + (zh ? " 项排队" : " queued");
    }

    void update(List<JSONObject> active, String owner, String phase, String mode, String action, boolean allowQueue, boolean explicitQueue) {
        strip.setVisibility(active.isEmpty() ? View.GONE : View.VISIBLE);
        if (active.isEmpty()) return;
        String heading = active.size() > 1 ? count(active, zh) : phase.isEmpty() ? owner + t(" · 执行中", " · Working") : phase;
        String line = active.size() > 1 && !phase.isEmpty() && !explicitQueue ? phase : mode;
        if (line.isEmpty()) line = t("查看后台任务", "View background tasks");
        if (!stamp.changed(heading, line, action, allowQueue, explicitQueue)) return;
        title.setText(heading); subtitle.setText(line);
        String description = heading + " · " + line;
        if (!action.isEmpty() && !line.equals(action)) description += " · " + action;
        details.setContentDescription(description + t("，查看后台任务", ", view background tasks")); details.setTooltipText(description);
        queue.setVisibility(allowQueue ? View.VISIBLE : View.GONE); queue.setSelected(explicitQueue);
        queue.setText(explicitQueue ? t("✓ 下一轮", "✓ Next turn") : t("下一轮", "Next turn"));
        queue.setTextColor(explicitQueue ? ui.accent : ui.muted);
        ui.press(queue, explicitQueue ? NativeUi.alpha(ui.accent, .13f) : 0, 16);
    }
}
