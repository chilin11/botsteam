package com.chi.botsteam.android;

import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.util.function.Consumer;
import java.util.function.Supplier;

/** Task and execution sheets only. No chat rows, timers or network requests. */
final class RunProgressViews {
    private RunProgressViews() {}

    /** Retain the row and its touch target as snapshots arrive, including the first Run event. */
    static Runnable bind(NativeUi ui, boolean zh, LinearLayout row, LinearLayout labels, boolean running,
                         Supplier<ChatState.Run> current, Consumer<String> inspect) {
        TextView info = ui.text("", 12, ui.muted);
        info.setPadding(0, ui.dp(2), 0, 0); labels.addView(info);
        View arrow = ui.glyph("chevron_right", ui.dim, 14); row.addView(arrow);
        row.setMinimumHeight(ui.dp(48)); ui.press(row, 0, 8);
        row.setOnClickListener(v -> {
            ChatState.Run run = current.get();
            if (run != null) inspect.accept(run.key);
        });
        Runnable update = () -> {
            ChatState.Run run = current.get();
            row.setClickable(run != null); row.setFocusable(run != null);
            arrow.setVisibility(run == null ? View.GONE : View.VISIBLE);
            String text = "";
            if (running && run != null) {
                RunProgress p = run.progress;
                if (!p.steps.isEmpty()) text = p.fraction() + (zh ? " 步" : " steps");
                if (p.speed != null) text += (text.isEmpty() ? "" : " · ") + speedText(p.speed, zh);
            }
            if (!text.contentEquals(info.getText())) info.setText(text);
            info.setVisibility(text.isEmpty() ? View.GONE : View.VISIBLE);
        };
        update.run();
        return update;
    }

    static String speedText(UsageModel.Speed speed, boolean zh) {
        return speed == null ? "" : speed.rate() + (speed.partial ? (zh ? "（部分）" : " (partial)") : "");
    }

    /** Show only the active step by default. The remaining checklist is one tap away. */
    static boolean detail(NativeUi ui, boolean zh, LinearLayout body, RunProgress p, boolean live,
                          boolean expanded, Runnable toggle) {
        String metrics = p.tokens.isEmpty() ? "" : p.tokens + " tokens";
        if (p.speed != null) metrics += (metrics.isEmpty() ? "" : " · ") + speedText(p.speed, zh);
        if (!metrics.isEmpty()) {
            body.addView(ui.text((zh ? "本次运行 · " : "This run · ") + metrics, 13, ui.muted));
            ui.gap(body, 10);
        }
        if (p.steps.isEmpty()) return !metrics.isEmpty();
        LinearLayout box = ui.column(0);
        box.setPadding(ui.dp(12), ui.dp(6), ui.dp(12), ui.dp(6)); box.setMinimumHeight(ui.dp(48));
        LinearLayout head = ui.row();
        String label = (zh ? "任务清单 " : "Checklist ") + p.fraction();
        head.addView(ui.strong(label, 14), new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(ui.glyph(expanded ? "chevron_down" : "chevron_right", ui.dim, 14)); box.addView(head);
        ui.press(box, ui.cardSubtle, 12); box.setOnClickListener(v -> toggle.run());
        for (RunProgress.Step step : p.steps) {
            boolean current = live && step.status.equals("in_progress"), done = step.status.equals("completed");
            if (!expanded && !current) continue;
            TextView line = ui.text((done ? "✓  " : current ? "●  " : "○  ") + step.content, 13, current ? ui.ink : ui.muted);
            line.setPadding(0, ui.dp(5), 0, ui.dp(3));
            if (!expanded) { line.setMaxLines(2); line.setEllipsize(android.text.TextUtils.TruncateAt.END); }
            box.addView(line);
            if (!expanded) break;
        }
        body.addView(box); ui.gap(body, 10);
        return true;
    }
}
