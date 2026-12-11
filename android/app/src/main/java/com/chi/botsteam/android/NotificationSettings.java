package com.chi.botsteam.android;

import android.content.Context;
import android.os.Build;
import android.widget.LinearLayout;
import android.widget.Switch;
import android.widget.TextView;

import java.util.function.Consumer;

/**
 * Settings → Notifications. Phone-local preferences only (not the operator's global settings).
 * The master switch controls optional system alerts; the inbox, read sync, pending cards and the
 * download progress service always work. Rebuilt on every resume, so it shows what Android
 * actually allows right now (runtime permission, app switch, each channel).
 */
final class NotificationSettings {
    private NotificationSettings() {}

    /** One-line state for the Settings entry. */
    static String summary(Context context, boolean zh) {
        if (!AppNotifications.systemAllowed(context)) return zh ? "系统通知已关闭 · 去开启" : "System notifications off · Turn on";
        if (!AppNotifications.settings(context).system) return zh ? "仅应用内提醒" : "In-app only";
        return zh ? "待处理、任务结果和下载提醒" : "Needs you, task results and downloads";
    }

    /**
     * @param openSystem opens Android's notification settings for this app
     * @param request    asks for the runtime permission (Android 13+, never asked before)
     * @param changed    re-renders the panel after a switch
     */
    static void render(NativeUi ui, LinearLayout body, boolean zh, Runnable openSystem, Runnable request, Runnable changed) {
        Context context = ui.context;
        AppNotifications.ensureChannels(context);
        boolean allowed = AppNotifications.systemAllowed(context);
        NotificationModel.Prefs prefs = AppNotifications.settings(context);

        LinearLayout status = PhoneSettings.card(ui, body, 14);
        LinearLayout line = ui.row();
        line.addView(ui.glyph(allowed ? "bell" : "warning", allowed ? ui.emerald : ui.amber, 20));
        TextView state = ui.strong(allowed ? (zh ? "系统通知已开启" : "System notifications on") : (zh ? "系统通知已关闭" : "System notifications off"), 15);
        state.setPadding(ui.dp(10), 0, 0, 0); line.addView(state, new LinearLayout.LayoutParams(0, -2, 1));
        status.addView(line);
        if (!allowed) {
            TextView why = ui.text(zh ? "收件箱、未读数与下载照常工作；只是不会在通知栏提醒。"
                    : "The inbox, unread counts and downloads keep working; you just won't get system alerts.", 12.5f, ui.dim);
            why.setPadding(0, ui.dp(6), 0, ui.dp(10)); status.addView(why);
            boolean askable = Build.VERSION.SDK_INT >= 33 && !AppNotifications.runtimeGranted(context) && !AppNotifications.asked(context);
            TextView go = ui.button(askable ? (zh ? "允许通知" : "Allow notifications") : (zh ? "去系统设置开启" : "Turn on in system settings"),
                    NativeUi.Kind.PRIMARY, askable ? request : openSystem);
            status.addView(go, new LinearLayout.LayoutParams(-1, ui.dp(44)));
        }

        body.addView(ui.sectionTitle(zh ? "本机系统提醒" : "System alerts on this phone"));
        LinearLayout card = PhoneSettings.card(ui, body, 14);
        toggle(ui, card, zh ? "系统通知提醒" : "System alerts",
                zh ? "总开关只控制通知栏提醒；收件箱、已读同步与待处理卡片不受影响。" : "Only controls system alerts; the inbox, read sync and pending cards are unaffected.",
                prefs.system, true, null, on -> { AppNotifications.set(context, AppNotifications.SYSTEM, on); changed.run(); });
        boolean master = prefs.system;
        category(ui, card, zh, zh ? "需要你处理" : "Needs you", zh ? "等待授权、回答、凭据或 Loop 处理" : "Approval, answers, credentials or a waiting Loop",
                AppNotifications.ACTION, NotificationModel.CHANNEL_ACTION, prefs.action, master, changed);
        category(ui, card, zh, zh ? "任务失败与中断" : "Task failed or interrupted", zh ? "根任务失败或被中断" : "A root task failed or was interrupted",
                AppNotifications.PROBLEM, NotificationModel.CHANNEL_PROBLEM, prefs.problem, master, changed);
        category(ui, card, zh, zh ? "任务完成" : "Task completed", zh ? "默认关闭；完成仍会进入收件箱" : "Off by default; completions still reach the inbox",
                AppNotifications.COMPLETED, NotificationModel.CHANNEL_COMPLETED, prefs.completed, master, changed);
        category(ui, card, zh, zh ? "下载结果" : "Download results", zh ? "仅在 App 不在前台时提醒；在前台时只在应用内提示" : "Only when the app is not on screen; otherwise shown in the app",
                AppNotifications.TRANSFER, NotificationModel.CHANNEL_TRANSFER_RESULT, prefs.transfer, master, changed);
        card.addView(ui.rule());
        toggle(ui, card, zh ? "在电脑前时，手机静默任务结果" : "Quiet task results while I'm at the computer",
                zh ? "电脑端 BotsTeam 正在使用时，手机不弹任务完成、失败或中断；需要你处理的事项照常提醒。"
                        : "While BotsTeam is in active use on the computer, the phone skips task result alerts. Items that need you still alert.",
                prefs.quietWhenDesktop, master, null, on -> AppNotifications.set(context, AppNotifications.QUIET, on));

        TextView note = ui.text(zh ? "仅在 App 打开并能连接电脑时同步任务提醒；App 退出后不会推送。正在看的会话不会弹通知（仍记入收件箱）。锁屏只显示“状态 · 项目 · 会话”，不含回复、命令、密码或文件路径。下载进行中会保留一条低优先级的进度通知。"
                : "Task alerts sync only while the app is open and can reach the computer; nothing is pushed after you leave it. The chat you are viewing never alerts (it still reaches the inbox). The lock screen shows only “status · project · chat” — no replies, commands, passwords or file paths. A low-priority progress notification stays while a download runs.",
                12.5f, ui.dim);
        note.setLineSpacing(0, 1.3f); note.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); body.addView(note);
        if (allowed) {
            TextView system = ui.button(zh ? "系统通知设置" : "System notification settings", NativeUi.Kind.SUBTLE, openSystem);
            body.addView(system, new LinearLayout.LayoutParams(-1, -2));
        }
    }

    private static void category(NativeUi ui, LinearLayout card, boolean zh, String title, String detail, String key, String channel,
                                 boolean checked, boolean master, Runnable changed) {
        card.addView(ui.rule());
        boolean blocked = !AppNotifications.channelAllowed(ui.context, channel);
        toggle(ui, card, title, detail, checked, master, blocked ? (zh ? "此类通知已在系统设置中关闭" : "Blocked in system settings") : null,
                on -> { AppNotifications.set(ui.context, key, on); changed.run(); });
    }

    @SuppressWarnings("UseSwitchCompatOrMaterialCode") // This native client has no AndroidX dependencies.
    private static void toggle(NativeUi ui, LinearLayout card, String title, String description, boolean checked, boolean enabled,
                               String warning, Consumer<Boolean> write) {
        Switch toggle = new Switch(ui.context);
        toggle.setText(title); toggle.setTextSize(15); toggle.setTextColor(ui.ink); toggle.setMinHeight(ui.dp(48));
        toggle.setChecked(checked); toggle.setEnabled(enabled);
        card.addView(toggle, new LinearLayout.LayoutParams(-1, -2));
        TextView detail = ui.text(description, 12.5f, ui.dim); detail.setPadding(0, 0, 0, ui.dp(warning == null ? 9 : 2)); card.addView(detail);
        if (warning != null) { TextView blocked = ui.text(warning, 12.5f, ui.amber); blocked.setPadding(0, 0, 0, ui.dp(9)); card.addView(blocked); }
        toggle.setOnCheckedChangeListener((button, on) -> write.accept(on));
    }
}
