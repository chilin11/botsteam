package com.chi.botsteam.android;

import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.IBinder;
import android.os.PowerManager;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Keeps a user-started download alive while the app is in the background or the screen is off:
 * a dataSync foreground service (so the process is not frozen), a partial CPU wake lock and a
 * Wi-Fi lock, with a low-importance progress notification. The copy itself runs on
 * {@link #EXECUTOR}, which is process-scoped, so it is not interrupted when the Activity is
 * destroyed. Nothing is resumed or replayed after the process dies.
 *
 * The outcome is reported exactly one way, decided when the copy ends: in the app when it is on
 * screen, else as one system result notification (if allowed). System text never contains the
 * file name or a path.
 */
public final class TransferService extends Service {
    /** One transfer at a time, independent of any Activity's lifecycle. */
    static final ExecutorService EXECUTOR = Executors.newSingleThreadExecutor();
    private static final int ONGOING = 7, RESULT = 8;
    private static final long LOCK_LIMIT_MS = 3 * 60 * 60 * 1000L; // safety net; released as soon as the copy ends
    private static volatile long done, total = -1;
    private static volatile boolean active;
    /** Started (visible) app screens; the result goes in-app while this is above zero. */
    private static int visible;
    /** A client whose owner (the Activity) went away mid-transfer; closed once the copy ends. */
    private static ApiClient closeAfter;

    /** The running service, so a finished copy stops it after (never before) startForeground. */
    private static volatile TransferService instance;
    private PowerManager.WakeLock wake;
    private WifiManager.WifiLock wifi;

    static boolean active() { return active; }
    /** For checks: the service is up and in the foreground. */
    static boolean running() { return instance != null; }

    /** MainActivity onStart/onStop. */
    static synchronized void visible(boolean shown) { visible = Math.max(0, visible + (shown ? 1 : -1)); }
    static synchronized boolean appVisible() { return visible > 0; }

    /** Starts the keep-alive before the first byte; a refused start only loses background protection. */
    static void begin(Context context) {
        done = 0; total = -1; active = true;
        try {
            Intent intent = new Intent(context, TransferService.class);
            context.startForegroundService(intent);
        } catch (RuntimeException refused) { /* e.g. ForegroundServiceStartNotAllowedException: the copy still runs in the foreground */ }
    }

    static void progress(Context context, long bytes, long size) {
        done = bytes; total = size;
        if (active) notify(context.getApplicationContext(), ONGOING, ongoing(context.getApplicationContext()));
    }

    /**
     * Ends the keep-alive, keeps the local record (open / share / retry) and picks the one way to
     * report it. Returns true when a system result notification was posted (the app was not on
     * screen); false means the caller reports it in the app. Safe from any thread.
     */
    static boolean end(Context context, TransferRecords.Record record) {
        Context app = context.getApplicationContext();
        active = false;
        ApiClient pending;
        synchronized (TransferService.class) { pending = closeAfter; closeAfter = null; }
        if (pending != null) pending.close();
        TransferService running = instance;
        if (running != null) running.stopSelf(); // not yet started: onStartCommand stops it after startForeground
        NotificationManager manager = app.getSystemService(NotificationManager.class);
        if (manager != null) manager.cancel(ONGOING);
        record.at = System.currentTimeMillis();
        TransferRecords.save(app, record);
        if (appVisible()) return false;
        NotificationModel.Prefs prefs = AppNotifications.settings(app);
        if (!prefs.system || !prefs.transfer) return false;
        AppNotifications.ensureChannels(app);
        if (!AppNotifications.systemAllowed(app) || !AppNotifications.channelAllowed(app, NotificationModel.CHANNEL_TRANSFER_RESULT)) return false;
        boolean zh = app.getResources().getBoolean(R.bool.ui_chinese);
        String title = record.saved ? NotificationModel.savedLabel(zh) : NotificationModel.downloadFailedLabel(zh);
        String text = record.saved ? MobileFeatures.size(record.bytes) + (zh ? " · 点按打开或分享" : " · Tap to open or share")
                : NotificationModel.cleanupText(record.deleted, zh) + (zh ? " · 点按重试" : " · Tap to retry");
        Intent open = new Intent(app, MainActivity.class).setAction(AppNotifications.OPEN_TRANSFER)
                .setData(Uri.parse("botsteam-local://transfer/" + record.id)).putExtra(AppNotifications.EXTRA_TRANSFER, record.id)
                .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP);
        PendingIntent tap = PendingIntent.getActivity(app, RESULT, open, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        Notification notification = new Notification.Builder(app, NotificationModel.CHANNEL_TRANSFER_RESULT)
                .setSmallIcon(record.saved ? android.R.drawable.stat_sys_download_done : android.R.drawable.stat_notify_error)
                .setContentTitle(title).setContentText(text).setContentIntent(tap).setAutoCancel(true)
                .setCategory(record.saved ? Notification.CATEGORY_STATUS : Notification.CATEGORY_ERROR)
                .setVisibility(Notification.VISIBILITY_PUBLIC).build();
        return notify(app, RESULT, notification);
    }

    /** The Activity is going away while a copy runs: keep its client open until the copy ends. */
    static boolean closeWhenDone(ApiClient client) {
        synchronized (TransferService.class) {
            if (!active) return false;
            closeAfter = client; return true;
        }
    }

    /** The result notification for a record the user has just opened from the app. */
    static void clearResult(Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        if (manager != null) manager.cancel(RESULT);
    }

    @Override public void onCreate() {
        super.onCreate(); instance = this;
        PowerManager power = getSystemService(PowerManager.class);
        if (power != null) { wake = power.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "BotsTeam:transfer"); wake.setReferenceCounted(false); wake.acquire(LOCK_LIMIT_MS); }
        WifiManager manager = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
        if (manager != null) {
            int mode = Build.VERSION.SDK_INT >= 29 ? WifiManager.WIFI_MODE_FULL_LOW_LATENCY : WifiManager.WIFI_MODE_FULL_HIGH_PERF;
            wifi = manager.createWifiLock(mode, "BotsTeam:transfer"); wifi.setReferenceCounted(false); wifi.acquire();
        }
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        Notification notification = ongoing(this);
        try {
            if (Build.VERSION.SDK_INT >= 29) startForeground(ONGOING, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
            else startForeground(ONGOING, notification);
        } catch (RuntimeException refused) { stopSelf(); return START_NOT_STICKY; }
        if (!active) stopSelf(); // the copy already ended before the service came up
        return START_NOT_STICKY; // never restarted or replayed by the system
    }

    /** Android 15+: the dataSync time budget ran out. Stop protecting; the copy continues if it can. */
    @Override public void onTimeout(int startId, int type) { stopSelf(); }

    @Override public void onDestroy() {
        if (instance == this) instance = null;
        if (wake != null && wake.isHeld()) wake.release();
        if (wifi != null && wifi.isHeld()) wifi.release();
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }

    /** "Downloading · 1.2 MB / 3 MB": no file name, so nothing private reaches the lock screen. */
    private static Notification ongoing(Context context) {
        AppNotifications.ensureChannels(context);
        boolean zh = context.getResources().getBoolean(R.bool.ui_chinese);
        long bytes = done, size = total;
        String text = MobileFeatures.size(bytes) + (size > 0 ? " / " + MobileFeatures.size(size) : "");
        Intent open = new Intent(context, MainActivity.class).setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_NEW_TASK);
        PendingIntent tap = PendingIntent.getActivity(context, 0, open, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        Notification.Builder builder = new Notification.Builder(context, NotificationModel.CHANNEL_TRANSFERS).setContentIntent(tap)
                .setCategory(Notification.CATEGORY_PROGRESS).setSmallIcon(android.R.drawable.stat_sys_download).setOngoing(true).setOnlyAlertOnce(true)
                .setContentTitle(zh ? "正在下载" : "Downloading").setContentText(text).setVisibility(Notification.VISIBILITY_PUBLIC);
        if (size > 0) builder.setProgress(1000, (int) Math.min(1000, bytes * 1000 / size), false); else builder.setProgress(0, 0, true);
        if (Build.VERSION.SDK_INT >= 31) builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        return builder.build();
    }

    private static boolean notify(Context context, int id, Notification notification) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        try { if (manager != null) { manager.notify(id, notification); return true; } } catch (SecurityException denied) { /* notifications off: the transfer is unaffected */ }
        return false;
    }
}
