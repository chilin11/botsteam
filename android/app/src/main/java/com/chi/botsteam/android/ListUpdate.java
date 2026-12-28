package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** One read of the sidebar's lists. A part the plan leaves out stays null (or absent), which is not "empty". */
final class ListUpdate {
    /** Exact signatures are taken on the network worker, never by serializing cached lists on the UI thread. */
    static final class Rows {
        final JSONArray rows; final String stamp;
        Rows(JSONArray rows) { this.rows = rows; this.stamp = rows.toString(); }
    }
    interface Source { Object get(String path) throws IOException; }

    Rows projects, bots;
    JSONObject status;
    /** /api/status was asked for; it is optional, so status may still be null. */
    boolean statusRead;
    final Map<String, Rows> conversations = new HashMap<>();

    static ListUpdate read(Source source, ListRefresh.Plan plan, List<String> expanded) throws IOException {
        ListUpdate out = new ListUpdate();
        if (plan.projects) {
            JSONArray all = array(source.get("/api/projects")), visible = new JSONArray();
            for (int i = 0; i < all.length(); i++) { JSONObject value = all.optJSONObject(i); if (value != null && !ChatState.string(value, "id").startsWith("direct_")) visible.put(value); }
            out.projects = new Rows(visible);
        }
        if (plan.bots) out.bots = new Rows(array(source.get("/api/employees")));
        if (plan.conversations) for (String id : expanded) {
            if (id.startsWith("direct_")) continue;
            // A project deleted elsewhere must not stall the whole sync; keep its last list.
            try { out.conversations.put(id, new Rows(array(source.get("/api/conversations?project_id=" + java.net.URLEncoder.encode(id, "UTF-8") + "&include_activity=1")))); }
            catch (ApiClient.Failure gone) { if (gone.status == 401) throw gone; }
        }
        if (plan.status) {
            out.statusRead = true;
            try { Object value = source.get("/api/status"); out.status = value instanceof JSONObject ? (JSONObject) value : null; }
            catch (ApiClient.Failure optional) { if (optional.status == 401) throw optional; }
        }
        return out;
    }
    private static JSONArray array(Object value) throws IOException {
        if (value instanceof JSONArray) return (JSONArray) value;
        throw new ApiClient.Failure(0, "Expected a JSON array response.");
    }
}
