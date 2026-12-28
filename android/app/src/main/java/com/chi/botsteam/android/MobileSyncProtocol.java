package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** Wire format of /api/mobile/{sync,events,thinking} version 1 (internal/api/mobile_*.go). No state, no Android. */
final class MobileSyncProtocol {
    static final int VERSION = 1, MAX_REFRESH = 32;
    private MobileSyncProtocol() {}

    /** The history a computer advertised at sign-in. Cursors and cached text are valid for exactly this one. */
    static final class Host {
        final String instance, epoch;
        Host(String instance, String epoch) { this.instance = instance; this.epoch = epoch; }
        /** Null for an older computer, or one without the parts this phone relies on. */
        static Host of(JSONObject session) {
            JSONObject value = session == null ? null : session.optJSONObject("mobile_sync");
            if (value == null || !offers(value.optJSONArray("versions"), VERSION) || !offers(value.optJSONArray("features"), "turn_snapshot") || !offers(value.optJSONArray("features"), "scoped_stream")) return null;
            String instance = ChatState.string(value, "server_instance_id"), epoch = ChatState.string(value, "history_epoch");
            return bounded(instance) && bounded(epoch) ? new Host(instance, epoch) : null;
        }
        private static boolean bounded(String value) { return !value.isEmpty() && value.length() <= 512 && value.trim().equals(value); }
        private static boolean offers(JSONArray values, Object wanted) {
            for (int i = 0; values != null && i < values.length(); i++) if (wanted.equals(values.opt(i))) return true;
            return false;
        }
        boolean matches(JSONObject answer) {
            return answer.optInt("sync_version") == VERSION && instance.equals(ChatState.string(answer, "server_instance_id")) && epoch.equals(ChatState.string(answer, "history_epoch"));
        }
        @Override public boolean equals(Object other) { return other instanceof Host && ((Host) other).instance.equals(instance) && ((Host) other).epoch.equals(epoch); }
        @Override public int hashCode() { return instance.hashCode() * 31 + epoch.hashCode(); }
    }

    static String sync(ChatScope scope, Host host, String anchor, String id, int turns, Collection<String> refresh) {
        StringBuilder out = new StringBuilder("/api/mobile/sync?").append(scope.query()).append("&history_epoch=").append(TaskPage.encode(host.epoch))
                .append("&tail_roots=").append(Math.max(1, Math.min(TaskPage.MAX_ROOTS, turns)));
        if (!anchor.isEmpty()) out.append('&').append(anchor).append('=').append(TaskPage.encode(id));
        int count = 0;
        for (String root : refresh) { if (count++ == MAX_REFRESH) break; out.append("&refresh_root_id=").append(TaskPage.encode(root)); }
        return out.toString();
    }
    /** binding: the last known binding_revision of the project folder, so a missed change is reported once; null when unknown. */
    static String events(ChatScope scope, Host host, long after, Long binding) {
        return "/api/mobile/events?" + scope.query() + "&history_epoch=" + TaskPage.encode(host.epoch) + "&project_updates=1" + (binding == null ? "" : "&binding_revision=" + binding) + "&after_id=" + after;
    }
    static String thinking(ChatScope scope, Host host, String task, String run, long first, long last, long after) {
        return "/api/mobile/thinking?" + scope.query() + "&history_epoch=" + TaskPage.encode(host.epoch) + "&task_id=" + TaskPage.encode(task) + "&run_id=" + TaskPage.encode(run)
                + "&first_event_id=" + first + "&last_event_id=" + last + "&after_id=" + after;
    }

    /** What a failed request means for the sync, never guessed from anything but a definite answer. */
    enum Fault {
        /** The route or version does not exist there: this sign-in goes back to the older API. */ UNSUPPORTED,
        /** The history behind our cursor is gone: start over. */ RESET,
        /** This chat no longer exists. */ GONE,
        /** The named turn or task is not in this chat. */ NO_ANCHOR,
        /** The turns that must be sent do not fit one answer. */ OVERSIZED,
        /** Sign-in, network, server trouble and everything unrecognized: report or retry, same scope. */ OTHER
    }
    static Fault fault(Exception error) {
        if (!(error instanceof ApiClient.Failure)) return Fault.OTHER;
        ApiClient.Failure failure = (ApiClient.Failure) error; String code = ChatState.string(ChatState.json(failure.body), "code");
        switch (failure.status) {
            case 400: return code.equals("unsupported_sync_version") ? Fault.UNSUPPORTED : Fault.OTHER;
            case 404: return code.equals("scope_not_found") ? Fault.GONE : code.equals("anchor_not_found") ? Fault.NO_ANCHOR : code.isEmpty() ? Fault.UNSUPPORTED : Fault.OTHER;
            case 405: case 501: return Fault.UNSUPPORTED;
            case 409: case 410: return Fault.RESET;
            case 422: return code.equals("turn_too_large") || code.equals("active_window_too_large") ? Fault.OVERSIZED : Fault.OTHER;
            default: return Fault.OTHER;
        }
    }
    /** Turns named by 422 active_window_too_large; empty for turn_too_large. */
    static List<String> oversizedRoots(Exception error) {
        List<String> out = new ArrayList<>();
        JSONArray roots = error instanceof ApiClient.Failure ? ChatState.json(((ApiClient.Failure) error).body).optJSONArray("roots") : null;
        for (int i = 0; roots != null && i < roots.length(); i++) { String id = ChatState.string(roots.optJSONObject(i), "root_id"); if (!id.isEmpty()) out.add(id); }
        return out;
    }

    /** One turn's transcript as of `through`. Incomplete turns name their gaps on the computer; here only the fact matters. */
    static final class Turn {
        final String root; final long through; final boolean complete; final List<StreamEvent> events;
        Turn(String root, long through, boolean complete, List<StreamEvent> events) { this.root = root; this.through = through; this.complete = complete; this.events = events; }
    }
    /** One consistent read, fully parsed off the UI thread. */
    static final class Snapshot {
        final boolean ours, dirty; final long through, revision; final String runtime;
        final JSONObject window; final List<JSONObject> pins = new ArrayList<>(); final List<Turn> turns = new ArrayList<>();

        Snapshot(JSONObject answer, ChatScope scope, Host host) throws ApiClient.Failure {
            JSONObject overlay = answer.optJSONObject("runtime_overlay"); JSONArray turnRows = answer.optJSONArray("turns"), pinned = answer.optJSONArray("pinned_turns");
            window = answer.optJSONObject("window"); through = answer.optLong("through_event_id", -1);
            if (!TaskPage.isPage(window) || through < 0 || overlay == null || turnRows == null || pinned == null) throw new ApiClient.Failure(0, "Invalid sync snapshot");
            ours = host.matches(answer) && scope.matches(answer.optJSONObject("scope_key")) && !answer.optBoolean("reset");
            dirty = overlay.optBoolean("dirty"); revision = overlay.optLong("revision"); runtime = ChatState.string(overlay, "epoch");
            Map<String, JSONObject> states = new HashMap<>(); JSONArray live = overlay.optJSONArray("tasks");
            for (int i = 0; live != null && i < live.length(); i++) { JSONObject state = live.optJSONObject(i); if (state != null) states.put(ChatState.string(state, "task_id"), state); }
            try {
                overlay(window.optJSONArray("tasks"), states);
                for (int i = 0; i < pinned.length(); i++) {
                    JSONObject pin = pinned.getJSONObject(i); JSONArray tasks = pin.getJSONArray("tasks"); overlay(tasks, states);
                    pins.add(new JSONObject().put("tasks", tasks).put("page", new JSONObject().put("first_ordinal", pin.getInt("ordinal"))).put("scope", window.getJSONObject("scope")));
                }
                for (int i = 0; i < turnRows.length(); i++) {
                    JSONObject row = turnRows.getJSONObject(i); JSONArray rows = row.getJSONArray("events"), gaps = row.optJSONArray("gaps");
                    List<StreamEvent> events = new ArrayList<>(rows.length());
                    for (int e = 0; e < rows.length(); e++) events.add(StreamEvent.of(rows.getJSONObject(e)));
                    turns.add(new Turn(row.getString("root_id"), row.getLong("through_event_id"), row.optBoolean("complete") && (gaps == null || gaps.length() == 0), events));
                }
            } catch (JSONException malformed) { throw new ApiClient.Failure(0, "Invalid sync snapshot"); }
        }
        private static void overlay(JSONArray tasks, Map<String, JSONObject> states) throws JSONException {
            for (int i = 0; i < tasks.length(); i++) {
                JSONObject task = tasks.optJSONObject(i), state = states.get(ChatState.string(task, "id"));
                if (state != null && ChatState.string(state, "run_id").equals(ChatState.string(task, "run_id")))
                    task.put("phase", ChatState.string(state, "phase")).put("plan_state", ChatState.string(state, "plan_state"));
            }
        }
        boolean has(String task) {
            if (named(window, task)) return true;
            for (JSONObject pin : pins) if (named(pin, task)) return true;
            return false;
        }
        private static boolean named(JSONObject page, String task) {
            JSONArray tasks = page.optJSONArray("tasks");
            for (int i = 0; i < tasks.length(); i++) if (task.equals(ChatState.string(tasks.optJSONObject(i), "id"))) return true;
            return false;
        }
    }
}
