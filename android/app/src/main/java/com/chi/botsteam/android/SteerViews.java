package com.chi.botsteam.android;

import android.text.SpannableStringBuilder;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.function.Function;

/** Presentation only. Delivery and outcome are independent, never an approval or a resend. */
final class SteerViews {
    private SteerViews() {}
    static String receipt(String status, boolean zh) {
        switch (status) {
            case "delivered": return zh ? "已送达 Bot 上下文" : "Delivered to Bot context";
            case "failed": return zh ? "送达未确认 · 不会自动重发" : "Delivery unconfirmed · not automatically resent";
            default: return zh ? "已排队 · 尚未送达" : "Queued · not yet delivered";
        }
    }

    static void bind(TextView view, NativeUi ui, boolean zh, ChatState chat, SteerState.Entry entry,
                     SpannableStringBuilder receipt, boolean expanded, Function<String, String> names,
                     LineWriter lines) {
        int total = entry.recipients.size(), reports = 0, pending = 0, failed = 0;
        SpannableStringBuilder details = new SpannableStringBuilder();
        for (SteerState.Recipient recipient : entry.recipients.values()) {
            String report = recipient.report(chat, entry.task);
            if (!report.isEmpty()) reports++;
            if (report.equals("pending")) pending++;
            if (recipient.status.equals("failed")) failed++;
            if (!expanded) continue;
            details.append("\n");
            String who = names.apply(recipient.employee);
            if (report.isEmpty()) {
                lines.append(details, who, recipient.status);
                if (recipient.status.equals("delivered")) details.append(zh ? " · 未确认落实" : " · Outcome unknown");
            } else {
                details.append(who).append(" · ").append(label(report, zh));
            }
        }
        if (total > 0) {
            receipt.append(zh ? "  ·  反馈 " : "  ·  Reports ").append(reports + "/" + total);
            if (pending > 0) receipt.append(zh ? " · 待处理 " : " · Pending ").append(String.valueOf(pending));
            if (failed > 0) receipt.append(zh ? " · 未确认送达 " : " · Unconfirmed ").append(String.valueOf(failed));
            receipt.append(expanded ? "  ▴" : "  ▾").append(details);
        }
        view.setClickable(total > 0); view.setFocusable(total > 0);
        view.setMinHeight(total > 0 ? ui.dp(44) : 0);
        String action = expanded ? (zh ? "，收起" : ", collapse") : (zh ? "，展开成员反馈" : ", expand member reports");
        view.setContentDescription(total == 0 ? null : receipt + action);
        view.setText(receipt);
    }

    interface LineWriter { void append(SpannableStringBuilder out, String who, String status); }

    private static String label(String report, boolean zh) {
        switch (report) {
            case "applied": return zh ? "成员自报已落实" : "Reported applied";
            case "pending": return zh ? "成员自报待处理" : "Reported pending";
            case "unaffected": return zh ? "成员自报不受影响" : "Reported unaffected";
            case "superseded": return zh ? "成员自报已被后续要求替代" : "Reported superseded";
            default: return zh ? "未确认落实" : "Outcome unknown";
        }
    }

    static final class Strip {
        final LinearLayout row;
        final TextView text;
        private final boolean zh;
        Strip(LinearLayout dock, NativeUi ui, boolean zh, Runnable open, Runnable dismiss) {
            this.zh = zh;
            row = ui.row(); row.setVisibility(View.GONE); row.setBackground(ui.shape(ui.userBubble, 18));
            text = ui.text("", 13, ui.ink); text.setGravity(Gravity.CENTER_VERTICAL);
            text.setMinHeight(ui.dp(44)); text.setPadding(ui.dp(14), ui.dp(5), ui.dp(4), ui.dp(5));
            text.setOnClickListener(v -> open.run());
            row.addView(text, new LinearLayout.LayoutParams(0, -2, 1));
            row.addView(ui.iconButton("close", zh ? "收起离开后的进展" : "Dismiss catch-up", () -> {
                dismiss.run(); row.setVisibility(View.GONE);
            }));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
            params.bottomMargin = ui.dp(6); dock.addView(row, params);
        }
        void bind(ChatCatchup c) {
            if (c == null) { row.setVisibility(View.GONE); return; }
            String label = zh ? "离开后" : "While away";
            if (c.completed > 0) label += zh ? " · 完成 " + c.completed + " 项" : " · " + c.completed + " completed";
            if (c.problems > 0) label += zh ? " · 异常 " + c.problems + " 项" : " · " + c.problems + (c.problems == 1 ? " issue" : " issues");
            if (c.reports > 0) label += zh ? " · 成员反馈 " + c.reports + " 条" : " · " + c.reports + (c.reports == 1 ? " report" : " reports");
            if (c.pending > 0) label += zh ? "（待处理 " + c.pending + "）" : " (" + c.pending + " pending)";
            if (!label.contentEquals(text.getText())) {
                text.setText(label);
                text.setContentDescription(label + (zh ? "，查看后台任务" : ", view background tasks"));
            }
            row.setVisibility(View.VISIBLE);
        }
    }
}
