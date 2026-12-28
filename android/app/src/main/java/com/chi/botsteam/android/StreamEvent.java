package com.chi.botsteam.android;

import org.json.JSONException;
import org.json.JSONObject;

/** One event-stream frame, parsed completely on the stream thread; the UI thread only applies it. */
final class StreamEvent {
    static final String READY = "stream_ready", PROJECT_UPDATE = "project_update", PATH_CHANGED = "project_path_changed";
    /** Version 1 streams only. */
    static final String OPEN = "sync_open", CHECKPOINT = "checkpoint", RESET = "sync_reset";

    final long id;
    /** First stored event of a merged one; the event itself when nothing was merged. */
    final long first;
    final String firstTime;
    final String type, task, run, time, payload;
    /** The payload as JSON; empty for plain text (deltas) and for anything malformed. Never null. */
    final JSONObject data;

    private StreamEvent(long id, long first, String type, String task, String run, String time, String firstTime, String payload, JSONObject data) {
        this.id = id; this.first = first; this.firstTime = firstTime; this.type = type; this.task = task; this.run = run; this.time = time; this.payload = payload; this.data = data;
    }
    /** Named hints carry no transcript ID; every other frame is one stored event. */
    static StreamEvent frame(String name, String data) throws JSONException {
        switch (name) {
            case READY: case PROJECT_UPDATE: case PATH_CHANGED: case OPEN: case CHECKPOINT: case RESET:
                return new StreamEvent(0, 0, name, "", "", "", "", data, ChatState.json(data));
            default: return of(new JSONObject(data));
        }
    }
    static StreamEvent of(JSONObject event) {
        long id = event.optLong("id"), first = event.optLong("first_id"); String time = ChatState.string(event, "created_at"), firstTime = ChatState.string(event, "first_created_at");
        return of(id, first <= 0 || first > id ? id : first, ChatState.string(event, "type"), ChatState.string(event, "task_id"), ChatState.string(event, "run_id"),
                time, firstTime.isEmpty() ? time : firstTime, ChatState.string(event, "payload"));
    }
    static StreamEvent of(long id, long first, String type, String task, String run, String time, String firstTime, String payload) {
        boolean text = type.equals("text_delta") || type.equals("thinking_delta") || type.equals("reasoning_delta") || type.equals("run_starting") || payload.isEmpty();
        return new StreamEvent(id, first, type, task, run, time, firstTime, payload, text ? new JSONObject() : ChatState.json(payload));
    }
    boolean control() { return id == 0 && task.isEmpty() && (type.equals(READY) || type.equals(PROJECT_UPDATE) || type.equals(PATH_CHANGED) || type.equals(OPEN) || type.equals(CHECKPOINT) || type.equals(RESET)); }
    boolean inbox() { return type.startsWith("permission_") || type.startsWith("question_"); }
    /** Safe to report again although a snapshot already covers it: it asks for a fresh read or replaces a value. */
    boolean notifies() { return listsChanged() || type.equals("plan_decision") || type.equals("context_usage"); }
    /** This event can change what the sidebar shows; streamed text and tool output cannot. */
    boolean listsChanged() { return type.startsWith("task_") || type.equals("run_starting") || inbox(); }
}
