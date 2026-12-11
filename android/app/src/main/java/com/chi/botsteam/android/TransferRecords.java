package com.chi.botsteam.android;

import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONObject;

import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * This phone's recent download outcomes, private to the app: what a result notification or the
 * in-app notice opens (the saved content:// document) or retries (the original source). They are
 * local only — never written to the computer's task journal or shared with another device.
 */
final class TransferRecords {
    private TransferRecords() {}

    private static final String PREFS = "botsteam_transfers";
    private static final int KEEP = 10;
    private static final SecureRandom RANDOM = new SecureRandom();

    static final class Record {
        String id = "", uri = "", name = "", origin = "", project = "", source = "", kind = "", size = "";
        boolean saved, deleted;
        long bytes, at;

        /** The original request for {@code beginSave}: project, source, kind, name, size. */
        String[] request() { return new String[]{project, source, kind, name, size}; }
    }

    static String newId() {
        byte[] bytes = new byte[8]; RANDOM.nextBytes(bytes);
        StringBuilder out = new StringBuilder();
        for (byte b : bytes) out.append(String.format(Locale.ROOT, "%02x", b & 0xff));
        return out.toString();
    }

    private static SharedPreferences prefs(Context context) { return context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE); }

    @android.annotation.SuppressLint("ApplySharedPref") // transfer executor; the record must exist before its notification
    static synchronized void save(Context context, Record record) {
        try {
            JSONObject value = new JSONObject().put("id", record.id).put("uri", record.uri).put("name", record.name).put("origin", record.origin)
                    .put("project", record.project).put("source", record.source).put("kind", record.kind).put("size", record.size)
                    .put("saved", record.saved).put("deleted", record.deleted).put("bytes", record.bytes).put("at", record.at);
            SharedPreferences values = prefs(context);
            SharedPreferences.Editor edit = values.edit().putString(record.id, value.toString());
            List<String[]> all = new ArrayList<>();
            for (java.util.Map.Entry<String, ?> entry : values.getAll().entrySet()) {
                if (entry.getKey().equals(record.id) || !(entry.getValue() instanceof String)) continue;
                long at = 0; String uri = "";
                try { JSONObject old = new JSONObject((String) entry.getValue()); at = old.optLong("at"); uri = old.optString("uri"); } catch (Exception corrupt) { /* oldest */ }
                all.add(new String[]{entry.getKey(), String.valueOf(at), uri});
            }
            all.sort((a, b) -> Long.compare(Long.parseLong(a[1]), Long.parseLong(b[1])));
            for (int i = 0; i < all.size() - (KEEP - 1); i++) { edit.remove(all.get(i)[0]); release(context, all.get(i)[2]); }
            edit.commit();
        } catch (Exception ignored) { /* the transfer result itself is unaffected */ }
    }

    static Record load(Context context, String id) {
        String text = id == null ? null : prefs(context).getString(id, null);
        if (text == null) return null;
        try {
            JSONObject value = new JSONObject(text);
            Record record = new Record();
            record.id = value.optString("id"); record.uri = value.optString("uri"); record.name = value.optString("name");
            record.origin = value.optString("origin"); record.project = value.optString("project"); record.source = value.optString("source");
            record.kind = value.optString("kind"); record.size = value.optString("size"); record.saved = value.optBoolean("saved");
            record.deleted = value.optBoolean("deleted"); record.bytes = value.optLong("bytes"); record.at = value.optLong("at");
            return record.id.equals(id) ? record : null;
        } catch (Exception corrupt) { return null; }
    }

    @android.annotation.SuppressLint("ApplySharedPref") // sign-out runs on the notification executor
    static void clear(Context context) {
        for (Object value : prefs(context).getAll().values()) {
            try { release(context, new JSONObject((String) value).optString("uri")); } catch (Exception corrupt) { /* nothing held */ }
        }
        prefs(context).edit().clear().commit();
    }

    /** Gives back the persisted read grant taken when the file was saved (bounded per app by Android). */
    private static void release(Context context, String uri) {
        if (uri == null || uri.isEmpty()) return;
        try { context.getContentResolver().releasePersistableUriPermission(android.net.Uri.parse(uri), android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION); }
        catch (RuntimeException notHeld) { /* never granted or already gone */ }
    }
}
