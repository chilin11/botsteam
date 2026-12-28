package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.zip.GZIPInputStream;
import java.util.zip.GZIPOutputStream;

/**
 * One chat as this phone may keep it: whole turns with their K[root], and the C they belong to.
 * Copied on the UI thread, encoded on the cache's own. Never holds approvals, questions, credential
 * requests, runtime state, command input or output, thinking text or attachment bytes.
 */
final class SyncCheckpoint {
    static final int SCHEMA = 1, MAX_PLAIN = 32 << 20;
    /** This record's own keys; the others are named as on the wire. */
    private static final String VERSION = "schema_version", PINNED = "pinned";
    static final class Root {
        final String id; final int ordinal; final boolean pinned; final long through; final List<JSONObject> tasks; final List<StreamEvent> events;
        Root(String id, int ordinal, boolean pinned, long through, List<JSONObject> tasks, List<StreamEvent> events) {
            this.id = id; this.ordinal = ordinal; this.pinned = pinned; this.through = through; this.tasks = tasks; this.events = events;
        }
        boolean settled() {
            for (JSONObject task : tasks) if (!ChatState.terminal(ChatState.string(task, "status")) || ChatState.string(task, "phase").contains("cleanup")) return false;
            return true;
        }
    }
    final ChatScope scope; final MobileSyncProtocol.Host host;
    final long through;
    final int total; final String latest; final boolean team;
    /** Oldest turn first. */
    final List<Root> roots = new ArrayList<>();

    SyncCheckpoint(ChatScope scope, MobileSyncProtocol.Host host, long through, TaskPage window) { this(scope, host, through, window.total, window.latest, window.team); }
    private SyncCheckpoint(ChatScope scope, MobileSyncProtocol.Host host, long through, int total, String latest, boolean team) {
        this.scope = scope; this.host = host; this.through = through; this.total = total; this.latest = latest; this.team = team;
    }
    void add(String id, TaskPage window, TurnCoverage.Turn turn) {
        roots.add(new Root(id, window.ordinal(id), window.pinned(id), turn.through, window.turn(id), new ArrayList<>(turn.events)));
    }
    /** The turn as a one-turn task page, the form the window takes. */
    JSONObject page(Root root) {
        try {
            return new JSONObject().put("tasks", new JSONArray(root.tasks)).put("page", new JSONObject().put("first_ordinal", root.ordinal))
                    .put("scope", new JSONObject().put("total_roots", total).put("latest_root_id", latest).put("has_team_history", team));
        } catch (JSONException impossible) { throw new IllegalStateException(impossible); }
    }

    // ---------------------------------------------------------------- What may be kept

    private static final String[] TASK_FIELDS = {"id", "project_id", "parent_id", "title", "description", "assigned_employee_id", "mode", "channel", "conversation_id", "kind", "read_only",
            "loop", "loop_id", "persist", "plan_first", "steer_after_turn", "status", "result_summary", "handoff", "control", "run_id", "dependency_task_ids", "attachments", "created_at", "updated_at"};
    private static final String[] TOOL_FIELDS = {"toolCallId", "toolName", "type", "isError", "outcomeUnconfirmed", "exitCode"};

    /** Fields the transcript shows; phase and plan state belong to the running computer. */
    private static JSONObject only(JSONObject value, String[] fields) throws JSONException {
        JSONObject out = new JSONObject();
        for (String field : fields) if (value.has(field) && !value.isNull(field)) out.put(field, value.get(field));
        return out;
    }
    /** The payload to keep; an unknown or private event keeps its place in the order but nothing else. */
    static String payload(StreamEvent event) throws JSONException {
        switch (event.type) {
            case "tool_execution_start": case "tool_execution_end": return only(event.data, TOOL_FIELDS).toString();
            case "text_delta": case "thinking_summary": case "run_starting": case "startup_phase": case "assistant_message_start": case "assistant_message_end":
            case "team_plan": case "todo_update": case "model_observation": case "context_usage": case "persist_round": case "loop_reset_wait":
            case "model_fallback": case "model_fallback_skipped": case "auto_retry_start": case "auto_retry_end": case "image_generated":
            case "task_phase": case "task_completed": case "task_failed": case "task_cancelled": case "task_interrupted":
            case "steer_queued": case "steer_delivered": case "steer_failed": case "steer_recipient_queued": case "steer_recipient_delivered": case "steer_recipient_failed":
                return event.payload;
            default: return "{}";
        }
    }

    // ---------------------------------------------------------------- Encoding

    private static JSONObject encode(Root root) throws JSONException {
        JSONArray tasks = new JSONArray(), events = new JSONArray();
        for (JSONObject task : root.tasks) tasks.put(only(task, TASK_FIELDS));
        for (int i = 0; i < root.events.size(); i++) {
            StreamEvent event = root.events.get(i), last = event; StringBuilder text = null;
            // Neighbouring pieces of one reply are one piece for a later start.
            while (event.type.equals("text_delta") && i + 1 < root.events.size() && root.events.get(i + 1).type.equals("text_delta") && root.events.get(i + 1).run.equals(event.run) && root.events.get(i + 1).task.equals(event.task)) {
                if (text == null) text = new StringBuilder(event.payload);
                last = root.events.get(++i); text.append(last.payload);
            }
            events.put(new JSONArray().put(last.id).put(event.first).put(event.type).put(event.task).put(event.run).put(last.time).put(event.firstTime).put(text == null ? payload(event) : text.toString()));
        }
        return new JSONObject().put("root_id", root.id).put("ordinal", root.ordinal).put(PINNED, root.pinned).put("through_event_id", root.through).put("tasks", tasks).put("events", events);
    }
    /**
     * Compressed text of at most limit bytes. Too large: the oldest finished turns leave whole, never
     * a part of one. Null when even the turns that must stay do not fit, so nothing is written.
     */
    byte[] encode(int limit) throws JSONException, IOException {
        List<String> parts = new ArrayList<>(); List<Boolean> required = new ArrayList<>(); long plain = 1024;
        for (Root root : roots) { String part = encode(root).toString(); parts.add(part); required.add(!root.settled() || root.id.equals(latest) || root == roots.get(roots.size() - 1)); plain += 3L * part.length(); }
        while (true) {
            if (plain <= 3L * MAX_PLAIN) {
                byte[] out = pack(parts);
                if (out != null && out.length <= limit) return out;
                // Drop about as much as it is over, then measure again.
                long excess = out == null ? plain / 4 : Math.max(1, (long) (plain * (1 - (double) limit / out.length)));
                long dropped = drop(parts, required, excess); if (dropped == 0) return null; plain -= dropped;
            } else { long dropped = drop(parts, required, plain - 3L * MAX_PLAIN); if (dropped == 0) return null; plain -= dropped; }
        }
    }
    private static long drop(List<String> parts, List<Boolean> required, long wanted) {
        long dropped = 0;
        for (int i = 0; i < parts.size() && dropped < wanted; ) {
            if (required.get(i)) { i++; continue; }
            dropped += 3L * parts.remove(i).length(); required.remove(i);
        }
        return dropped;
    }
    private byte[] pack(List<String> parts) throws IOException, JSONException {
        String head = new JSONObject().put(VERSION, SCHEMA).put("sync_version", MobileSyncProtocol.VERSION).put("server_instance_id", host.instance).put("history_epoch", host.epoch)
                .put("scope_key", new JSONObject().put("project_id", scope.project).put("channel", scope.channel).put("conversation_id", scope.conversation).put("direct_employee_id", scope.employee))
                .put("through_event_id", through).put("total_roots", total).put("latest_root_id", latest).put("has_team_history", team).toString();
        ByteArrayOutputStream out = new ByteArrayOutputStream(); long size = 0;
        try (GZIPOutputStream zip = new GZIPOutputStream(out)) {
            for (int i = -1; i < parts.size(); i++) {
                byte[] text = (i < 0 ? head.substring(0, head.length() - 1) + ",\"turns\":[" : (i == 0 ? "" : ",") + parts.get(i)).getBytes(StandardCharsets.UTF_8);
                if ((size += text.length) > MAX_PLAIN - 2) return null;
                zip.write(text);
            }
            zip.write("]}".getBytes(StandardCharsets.UTF_8));
        }
        return out.toByteArray();
    }

    /** Null unless this is a whole checkpoint of exactly this chat and history. */
    static SyncCheckpoint decode(byte[] packed, ChatScope scope, MobileSyncProtocol.Host host) throws IOException, JSONException {
        ByteArrayOutputStream text = new ByteArrayOutputStream();
        try (GZIPInputStream zip = new GZIPInputStream(new ByteArrayInputStream(packed))) {
            byte[] buffer = new byte[16 << 10]; int count;
            while ((count = zip.read(buffer)) != -1) { if (count > MAX_PLAIN - text.size()) return null; text.write(buffer, 0, count); }
        }
        JSONObject value = new JSONObject(new String(text.toByteArray(), StandardCharsets.UTF_8));
        long through = value.optLong("through_event_id", -1); JSONArray turns = value.optJSONArray("turns");
        if (value.optInt(VERSION) != SCHEMA || !host.matches(value) || !scope.matches(value.optJSONObject("scope_key")) || through < 0 || turns == null || turns.length() == 0) return null;
        SyncCheckpoint out = new SyncCheckpoint(scope, host, through, value.optInt("total_roots"), ChatState.string(value, "latest_root_id"), value.optBoolean("has_team_history"));
        for (int i = 0; i < turns.length(); i++) {
            JSONObject row = turns.getJSONObject(i); JSONArray taskRows = row.getJSONArray("tasks"), rows = row.getJSONArray("events");
            List<JSONObject> tasks = new ArrayList<>(); for (int t = 0; t < taskRows.length(); t++) tasks.add(taskRows.getJSONObject(t));
            List<StreamEvent> events = new ArrayList<>();
            for (int e = 0; e < rows.length(); e++) {
                JSONArray event = rows.getJSONArray(e);
                events.add(StreamEvent.of(event.getLong(0), event.getLong(1), event.getString(2), event.getString(3), event.getString(4), event.getString(5), event.getString(6), event.getString(7)));
            }
            out.roots.add(new Root(row.getString("root_id"), row.getInt("ordinal"), row.optBoolean(PINNED), row.getLong("through_event_id"), Collections.unmodifiableList(tasks), events));
        }
        return out;
    }
}
