package com.chi.botsteam.android;

import org.json.JSONArray;

import java.io.IOException;

/**
 * One read of Recent. The "Running" filter asks the computer for its complete running list
 * ({@code running=1}); one that predates the parameter answers with the ordinary latest 50,
 * which the phone then filters itself, as it does when that read fails.
 */
final class RecentFeed {
    static final String PATH = "/api/conversations/recent";
    /** The computer's cap on the ordinary list: at this size running chats may be missing from it. */
    static final int LIMIT = 50;
    interface Source { JSONArray get(String path) throws IOException; }

    final JSONArray rows;
    final String stamp;
    /** These rows are the computer's own running list, not the ordinary latest chats. */
    final boolean running;

    private RecentFeed(JSONArray rows, boolean running) { this.rows = rows; this.stamp = rows.toString(); this.running = running; }

    static RecentFeed read(Source source, boolean running) throws IOException {
        if (running) {
            try { JSONArray rows = source.get(PATH + "?include_status=1&running=1"); return new RecentFeed(rows, onlyRunning(rows)); }
            catch (ApiClient.Failure failure) { if (decisive(failure)) throw failure; }
        }
        // Live status per row; when the computer cannot read it (or predates it) the plain list shows without dots.
        try { return new RecentFeed(source.get(PATH + "?include_status=1"), false); }
        catch (ApiClient.Failure failure) { if (decisive(failure)) throw failure; }
        return new RecentFeed(source.get(PATH), false);
    }
    private static boolean decisive(ApiClient.Failure failure) {
        return failure.status == 401 || failure.status == 404 || failure.status == 405 || failure.transport;
    }
    private static boolean onlyRunning(JSONArray rows) {
        for (int i = 0; i < rows.length(); i++) if (ChatStatus.recent(rows.optJSONObject(i)) != ChatStatus.Kind.RUNNING) return false;
        return true;
    }
}
