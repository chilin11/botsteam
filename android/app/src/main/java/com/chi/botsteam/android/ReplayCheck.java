package com.chi.botsteam.android;

import org.json.JSONObject;

import java.time.Instant;
import java.util.HashMap;
import java.util.Map;

/**
 * Whether the task snapshot is provably older than the events just replayed. A cold replay repeats
 * every old task_* event, and tasks outside the loaded turns are unknown by design: neither is a
 * reason to read the snapshot again. Times are the computer's own clock on both sides.
 */
final class ReplayCheck {
    private static final class Seen { String time = ""; /** null until a lifecycle event was seen. */ Boolean settled; }
    private final Map<String, Seen> seen = new HashMap<>();

    void add(StreamEvent event) {
        String task = event.task, type = event.type;
        if (task.isEmpty()) return;
        Seen entry = seen.get(task);
        if (entry == null) { entry = new Seen(); seen.put(task, entry); }
        entry.time = event.time;
        if (type.equals("run_starting")) entry.settled = false;
        else if (type.startsWith("task_") && ChatState.terminal(type.substring(5))) entry.settled = true;
    }
    /** A read that starts after the replay ended already reflects everything seen so far. */
    void clear() { seen.clear(); }

    boolean stale(Map<String, JSONObject> tasks) {
        if (seen.isEmpty()) return false;
        Instant newest = null;
        for (JSONObject task : tasks.values()) for (String key : new String[]{"created_at", "updated_at"}) {
            Instant at = TaskPage.instant(ChatState.string(task, key));
            if (at != null && (newest == null || at.isAfter(newest))) newest = at;
        }
        for (Map.Entry<String, Seen> entry : seen.entrySet()) {
            Seen last = entry.getValue(); JSONObject task = tasks.get(entry.getKey());
            if (task == null) {
                // Known to the computer when the snapshot was taken, so merely outside the loaded turns.
                if (after(last.time, newest)) return true;
                continue;
            }
            if (last.settled == null) continue;
            boolean ended = ChatState.terminal(ChatState.string(task, "status"));
            if (last.settled && !ended) return true;
            if (!last.settled && ended && after(last.time, TaskPage.instant(ChatState.string(task, "updated_at")))) return true;
        }
        return false;
    }
    private static boolean after(String time, Instant reference) {
        Instant at = TaskPage.instant(time);
        return at == null || reference == null || at.isAfter(reference);
    }
}
