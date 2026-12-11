package com.chi.botsteam.android;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.service.notification.StatusBarNotification;

import java.util.Set;

/**
 * Phone system notifications: fixed channels, phone-local switches, the one-time runtime
 * permission request and lock-screen safe task notifications. Visible text comes only from the
 * status vocabulary and hashed place codes — never titles, replies, commands, file names or paths.
 */
final class AppNotifications {
    private AppNotifications() {}

    static final String OPEN_TASK = "com.chi.botsteam.android.OPEN_NOTIFICATION";
    static final String OPEN_TRANSFER = "com.chi.botsteam.android.OPEN_TRANSFER";
    static final String EXTRA_SERVER = "server_id", EXTRA_ID = "notification_id", EXTRA_TRANSFER = "transfer_id";
    /** Task notifications share one id and differ by tag; downloads use 7 (progress) and 8 (result). */
    static final int TASK_NOTIFICATION = 100;
    private static final String TAG_PREFIX = "bt|";

    private static final String PREFS = "botsteam_notify_settings";
    static final String SYSTEM = "system_enabled", ACTION = "action_required", PROBLEM = "task_problem", COMPLETED = "task_completed",
            TRANSFER = "transfer_result", QUIET = "quiet_results_when_desktop_active";
    static final String ASKED = "post_notifications_asked_v1";

    static SharedPreferences prefs(Context context) { return context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE); }

    static NotificationModel.Prefs settings(Context context) {
        SharedPreferences values = prefs(context);
        NotificationModel.Prefs out = new NotificationModel.Prefs();
        out.system = values.getBoolean(SYSTEM, true); out.action = values.getBoolean(ACTION, true);
        out.problem = values.getBoolean(PROBLEM, true); out.completed = values.getBoolean(COMPLETED, false);
        out.transfer = values.getBoolean(TRANSFER, true); out.quietWhenDesktop = values.getBoolean(QUIET, true);
        return out;
    }

    static void set(Context context, String key, boolean value) { prefs(context).edit().putBoolean(key, value).apply(); }

    // ------------------------------------------------------------------ Permission

    static boolean runtimeGranted(Context context) {
        return Build.VERSION.SDK_INT < 33 || context.checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED;
    }

    /** The app may post at all: runtime permission (13+) and the app-level system switch. */
    static boolean systemAllowed(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        return runtimeGranted(context) && manager != null && manager.areNotificationsEnabled();
    }

    static boolean channelAllowed(Context context, String id) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        if (manager == null) return false;
        NotificationChannel channel = manager.getNotificationChannel(id);
        return channel == null || channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    static boolean asked(Context context) { return prefs(context).getBoolean(ASKED, false); }

    /** Persisted before the dialog so rotation, denial or restart never ask again; false = not saved, do not ask. */
    static boolean markAsked(Context context) { return prefs(context).edit().putBoolean(ASKED, true).commit(); }

    /** The app's notification page in Android Settings, else the app details page. */
    static void openSystemSettings(Context context) {
        Intent intent = new Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, context.getPackageName());
        try { context.startActivity(intent); return; }
        catch (RuntimeException unavailable) { /* fall back below */ }
        try { context.startActivity(new Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.getPackageName(), null))); }
        catch (RuntimeException ignored) { /* nothing more to offer */ }
    }

    // ------------------------------------------------------------------ Channels

    /**
     * Creates missing channels only. An existing channel (and the user's importance or silence) is
     * never deleted, recreated or reset. When the old "transfers" channel was already blocked, the
     * new download-result switch starts off instead of finding a way around that choice.
     */
    @android.annotation.SuppressLint("ApplySharedPref") // one-time upgrade flag, written before the channel exists
    static void ensureChannels(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        if (manager == null) return;
        boolean zh = context.getResources().getBoolean(R.bool.ui_chinese);
        NotificationChannel oldTransfers = manager.getNotificationChannel(NotificationModel.CHANNEL_TRANSFERS);
        if (manager.getNotificationChannel(NotificationModel.CHANNEL_TRANSFER_RESULT) == null && oldTransfers != null
                && oldTransfers.getImportance() == NotificationManager.IMPORTANCE_NONE && !prefs(context).contains(TRANSFER))
            prefs(context).edit().putBoolean(TRANSFER, false).commit();
        create(manager, NotificationModel.CHANNEL_ACTION, zh ? "需要你处理" : "Needs you", NotificationManager.IMPORTANCE_HIGH,
                zh ? "等待授权、回答、凭据或 Loop 处理" : "Waiting for approval, an answer, credentials or a Loop");
        create(manager, NotificationModel.CHANNEL_PROBLEM, zh ? "任务失败与中断" : "Task failed or interrupted", NotificationManager.IMPORTANCE_DEFAULT, null);
        create(manager, NotificationModel.CHANNEL_COMPLETED, zh ? "任务完成" : "Task completed", NotificationManager.IMPORTANCE_LOW, null);
        create(manager, NotificationModel.CHANNEL_TRANSFERS, zh ? "下载进度" : "Download progress", NotificationManager.IMPORTANCE_LOW, null);
        create(manager, NotificationModel.CHANNEL_TRANSFER_RESULT, zh ? "下载结果" : "Download results", NotificationManager.IMPORTANCE_LOW, null);
    }

    private static void create(NotificationManager manager, String id, String name, int importance, String description) {
        if (manager.getNotificationChannel(id) != null) return;
        NotificationChannel channel = new NotificationChannel(id, name, importance);
        if (description != null) channel.setDescription(description);
        channel.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
        manager.createNotificationChannel(channel);
    }

    // ------------------------------------------------------------------ Task notifications

    static String tag(String serverId, String id) { return TAG_PREFIX + serverId + "|" + id; }

    /**
     * Posts one task notification: "status" + "Project #code · Chat #code". Returns whether it was
     * handed to the system (permission and channel allowing).
     */
    static boolean postTask(Context context, String serverId, String id, String statusOrKind, String loopId,
                            String projectId, String conversationId, String employeeId, long when) {
        Context app = context.getApplicationContext();
        ensureChannels(app);
        String channel = NotificationModel.channel(statusOrKind);
        if (!systemAllowed(app) || !channelAllowed(app, channel)) return false;
        boolean zh = app.getResources().getBoolean(R.bool.ui_chinese);
        String title = NotificationModel.label(statusOrKind, loopId, zh);
        String place = NotificationModel.safePlace(projectId, conversationId, employeeId, zh);
        String tag = tag(serverId, id);
        Intent open = new Intent(app, MainActivity.class).setAction(OPEN_TASK)
                .setData(Uri.parse("botsteam-local://notification/" + Uri.encode(tag)))
                .putExtra(EXTRA_SERVER, serverId).putExtra(EXTRA_ID, id)
                .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP);
        PendingIntent tap = PendingIntent.getActivity(app, tag.hashCode(), open, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        boolean action = NotificationModel.KINDS.contains(statusOrKind);
        int icon = action ? R.drawable.ic_warning : statusOrKind.equals("completed") ? R.drawable.ic_check : R.drawable.ic_bell;
        Notification.Builder safe = new Notification.Builder(app, channel).setSmallIcon(icon).setContentTitle(title)
                .setContentText(place.isEmpty() ? "BotsTeam" : place).setShowWhen(true).setWhen(when > 0 ? when : System.currentTimeMillis());
        Notification notification = new Notification.Builder(app, channel).setSmallIcon(icon).setContentTitle(title)
                .setContentText(place.isEmpty() ? "BotsTeam" : place).setContentIntent(tap).setAutoCancel(true)
                .setOnlyAlertOnce(true).setShowWhen(true).setWhen(when > 0 ? when : System.currentTimeMillis())
                .setCategory(action ? Notification.CATEGORY_REMINDER : Notification.CATEGORY_STATUS)
                .setVisibility(Notification.VISIBILITY_PRIVATE).setPublicVersion(safe.build()).build();
        NotificationManager manager = app.getSystemService(NotificationManager.class);
        try { manager.notify(tag, TASK_NOTIFICATION, notification); return true; }
        catch (RuntimeException denied) { return false; }
    }

    static void cancelTask(Context context, String serverId, String id) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        if (manager != null) manager.cancel(tag(serverId, id), TASK_NOTIFICATION);
    }

    /**
     * Keeps only this server's task notifications that are still unread; withdraws the rest (L1
     * resolved or read elsewhere, results read elsewhere, another database's leftovers).
     */
    static void reconcile(Context context, String serverId, Set<String> stillUnread) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        if (manager == null) return;
        StatusBarNotification[] active;
        try { active = manager.getActiveNotifications(); } catch (RuntimeException unavailable) { return; }
        String prefix = serverId == null ? null : TAG_PREFIX + serverId + "|";
        for (StatusBarNotification item : active) {
            String tag = item.getTag();
            if (item.getId() != TASK_NOTIFICATION || tag == null || !tag.startsWith(TAG_PREFIX)) continue;
            if (prefix == null || !tag.startsWith(prefix) || !stillUnread.contains(tag.substring(prefix.length()))) manager.cancel(tag, TASK_NOTIFICATION);
        }
    }

    static void cancelAllTasks(Context context) { reconcile(context, null, java.util.Collections.emptySet()); }
}
