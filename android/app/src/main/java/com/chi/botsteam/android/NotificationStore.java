package com.chi.botsteam.android;

import android.content.Context;
import android.content.SharedPreferences;

import java.io.IOException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Private, versioned notification records: one per server_id ("s:<id>"), plus "a:<origin>" →
 * server_id aliases and "o:<origin>" records for a legacy (journal-only) computer. Every method
 * runs on {@link #EXECUTOR}, the single writer, and a page is written with one synchronous
 * {@code commit()} whose result is checked: items, unread set, cursor and L1 snapshot can never
 * be persisted apart, and a failed write leaves the previous record in place.
 */
final class NotificationStore {
    /** Process-wide single writer for inbox network rounds, receipts and their commits. */
    static final ExecutorService EXECUTOR = Executors.newSingleThreadExecutor();
    private static final String PREFS = "botsteam_notifications_v1";
    /** The pre-v1 cursor-only file: cursors without items cannot be restored as history. */
    private static final String OLD_PREFS = "botsteam_notifications";
    private static final int MAX_RECORDS = 4;
    private static NotificationStore instance;

    private final SharedPreferences prefs;
    private final Map<String, NotificationModel.State> cache = new HashMap<>();

    @android.annotation.SuppressLint("ApplySharedPref") // executor thread; the old file must really be gone
    private NotificationStore(Context context) {
        Context app = context.getApplicationContext();
        prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        SharedPreferences old = app.getSharedPreferences(OLD_PREFS, Context.MODE_PRIVATE);
        if (!old.getAll().isEmpty()) old.edit().clear().commit();
    }

    /** Executor thread only. */
    static synchronized NotificationStore get(Context context) {
        if (instance == null) instance = new NotificationStore(context);
        return instance;
    }

    static String serverKey(String serverId) { return "s:" + serverId; }
    static String legacyKey(String origin) { return "o:" + origin; }
    private static String aliasKey(String origin) { return "a:" + origin; }

    String alias(String origin) {
        String id = prefs.getString(aliasKey(origin), "");
        return NotificationModel.validServer(id) ? id : "";
    }

    /** A copy of the committed record, or null when absent or unreadable. */
    NotificationModel.State load(String key) {
        NotificationModel.State cached = cache.get(key);
        if (cached == null) {
            cached = NotificationModel.decode(prefs.getString(key, null));
            if (cached == null) return null;
            cache.put(key, cached);
        }
        return cached.copy();
    }

    /** Writes one record (and the origin alias for a server record) atomically; throws when not persisted. */
    void commit(String origin, NotificationModel.State state) throws IOException {
        String key = state.legacy ? legacyKey(origin) : serverKey(state.serverId);
        if (!state.legacy && !NotificationModel.validServer(state.serverId)) throw new IOException("invalid server id");
        long now = System.currentTimeMillis();
        NotificationModel.State cached = cache.get(key);
        if (cached != null && now - cached.touched < 6 * 60 * 60 * 1000L && (state.legacy || state.serverId.equals(alias(origin)))) {
            // A quiet poll changes nothing: do not rewrite the same record every few seconds.
            NotificationModel.State probe = state.copy(); probe.touched = cached.touched;
            if (NotificationModel.encode(probe).equals(NotificationModel.encode(cached))) return;
        }
        NotificationModel.State stored = state.copy();
        stored.touched = now;
        SharedPreferences.Editor edit = prefs.edit().putString(key, NotificationModel.encode(stored));
        if (!state.legacy) edit.putString(aliasKey(origin), state.serverId);
        for (String stale : evictable(key)) edit.remove(stale);
        if (!edit.commit()) throw new IOException("notification state not saved");
        cache.put(key, stored);
    }

    /** Oldest records beyond the limit (other databases this phone once used). */
    private List<String> evictable(String keep) {
        List<String> records = new ArrayList<>();
        Map<String, ?> all = prefs.getAll();
        for (String key : all.keySet()) if ((key.startsWith("s:") || key.startsWith("o:")) && !key.equals(keep)) records.add(key);
        List<String> out = new ArrayList<>();
        if (records.size() < MAX_RECORDS) return out;
        Map<String, Long> touched = new HashMap<>();
        for (String key : records) {
            NotificationModel.State state = load(key);
            touched.put(key, state == null ? 0L : state.touched);
        }
        records.sort((a, b) -> Long.compare(touched.get(a), touched.get(b)));
        for (int i = 0; i <= records.size() - MAX_RECORDS; i++) {
            String key = records.get(i); out.add(key); cache.remove(key);
            if (key.startsWith("s:")) {
                String server = key.substring(2);
                for (Map.Entry<String, ?> entry : all.entrySet()) if (entry.getKey().startsWith("a:") && server.equals(entry.getValue())) out.add(entry.getKey());
            }
        }
        return out;
    }

    /** Sign-out / cleared connection: no workspace's inbox stays on the phone. */
    @android.annotation.SuppressLint("ApplySharedPref") // executor thread; sign-out must not leave a pending write
    void clear() {
        cache.clear();
        prefs.edit().clear().commit();
    }
}
