package com.chi.botsteam.android;

import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONObject;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Iterator;

/** Bounded native drafts, scoped by exact HTTPS origin/project/conversation. No credentials. */
final class DraftStore {
    private final SharedPreferences preferences;
    private final JSONObject drafts;
    DraftStore(Context context) {
        preferences = context.getSharedPreferences("native_drafts", Context.MODE_PRIVATE);
        JSONObject loaded;
        try { loaded = new JSONObject(preferences.getString("drafts", "{}")); }
        catch (Exception error) { loaded = new JSONObject(); }
        drafts = loaded;
    }
    static String key(String origin, String project, String conversation) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest((origin + "\n" + project + "\n" + conversation).getBytes(StandardCharsets.UTF_8));
            StringBuilder out = new StringBuilder(); for (byte value : digest) out.append(String.format(java.util.Locale.ROOT, "%02x", value & 255));
            return out.toString();
        } catch (Exception impossible) { throw new IllegalStateException(impossible); }
    }
    String get(String key) { return drafts.optString(key, ""); }
    void put(String key, String value) {
        try {
            drafts.remove(key);
            if (!value.isEmpty()) drafts.put(key, value);
            while (drafts.length() > 50 || drafts.toString().length() > 131072) {
                Iterator<String> keys = drafts.keys(); if (!keys.hasNext()) break;
                String oldest = keys.next();
                // Do not truncate the current input: oversized drafts remain in memory only.
                drafts.remove(oldest);
            }
            preferences.edit().putString("drafts", drafts.toString()).apply();
        } catch (Exception ignored) { /* Input remains in the live composer. */ }
    }
    /** Last visible scope per origin (IDs only, no content); cleared together with drafts. */
    JSONObject lastView(String origin) {
        try { return new JSONObject(preferences.getString("view:" + key(origin, "", ""), "{}")); }
        catch (Exception error) { return new JSONObject(); }
    }
    void setLastView(String origin, JSONObject view) {
        preferences.edit().putString("view:" + key(origin, "", ""), view == null ? "{}" : view.toString()).apply();
    }
    void clear() { while (drafts.keys().hasNext()) drafts.remove(drafts.keys().next()); preferences.edit().clear().apply(); }
}
