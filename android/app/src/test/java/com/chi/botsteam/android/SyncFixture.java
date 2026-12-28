package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** One project's history as the computer keeps it, answering in the version 1 wire format. */
final class SyncFixture {
    static final MobileSyncProtocol.Host HOST = new MobileSyncProtocol.Host("ins", "e1");
    static final ChatScope SCOPE = ChatScope.of("p", "c", "");
    private static final String CLOCK = "2026-01-01T00:%02d:%02dZ";
    final Map<String, JSONObject> tasks = new LinkedHashMap<>();
    final List<JSONObject> log = new ArrayList<>();
    long next = 1, revision;
    boolean dirty;

    private static String time(long id) { return String.format(CLOCK, id / 60 % 60, id % 60); }
    JSONObject task(String id, String parent, String status) throws Exception {
        JSONObject task = new JSONObject().put("id", id).put("project_id", "p").put("conversation_id", "c").put("channel", "project").put("run_id", "r-" + id).put("status", status)
                .put("assigned_employee_id", "b").put("description", "Ask " + id).put("created_at", String.format("2025-01-01T%02d:%02d:00Z", tasks.size() / 60, tasks.size() % 60));
        if (!parent.isEmpty()) task.put("parent_id", parent);
        tasks.put(id, task); return task;
    }
    long event(String task, String type, String payload) throws Exception {
        log.add(new JSONObject().put("id", next).put("first_id", next).put("merged_count", 1).put("task_id", task).put("run_id", "r-" + task).put("type", type).put("payload", payload)
                .put("created_at", time(next)).put("first_created_at", time(next)));
        return next++;
    }
    /** An event of another chat: only its ID is ever seen here. */
    long elsewhere() { return next++; }
    long through() { return next - 1; }
    String root(String id) { String at = id; while (tasks.get(at).has("parent_id")) at = tasks.get(at).optString("parent_id"); return at; }
    List<String> roots() { List<String> out = new ArrayList<>(); for (String id : tasks.keySet()) if (root(id).equals(id)) out.add(id); return out; }

    /** Merges neighbouring text like the computer does, in one batch. */
    static List<JSONObject> project(List<JSONObject> events) throws Exception {
        List<JSONObject> out = new ArrayList<>();
        for (JSONObject event : events) {
            JSONObject last = out.isEmpty() ? null : out.get(out.size() - 1);
            if (last != null && last.getString("type").equals("text_delta") && event.getString("type").equals("text_delta") && last.getString("run_id").equals(event.getString("run_id")) && last.getLong("id") + 1 == event.getLong("id"))
                last.put("id", event.getLong("id")).put("payload", last.getString("payload") + event.getString("payload")).put("merged_count", last.getInt("merged_count") + 1).put("created_at", event.getString("created_at"));
            else out.add(new JSONObject(event.toString()));
        }
        return out;
    }
    private JSONObject turn(String root) throws Exception {
        List<JSONObject> events = new ArrayList<>(); for (JSONObject event : log) if (root(event.getString("task_id")).equals(root)) events.add(event);
        return new JSONObject().put("root_id", root).put("through_event_id", through()).put("complete", true).put("events", new JSONArray(project(events))).put("gaps", new JSONArray());
    }
    private JSONArray tasks(List<String> roots) throws Exception {
        JSONArray out = new JSONArray(); for (Map.Entry<String, JSONObject> task : tasks.entrySet()) if (roots.contains(root(task.getKey()))) out.put(new JSONObject(task.getValue().toString())); return out;
    }
    /** GET /api/mobile/sync: roots from..to (1-based) as the window, turns with work outside it pinned. */
    JSONObject snapshot(int from, int to) throws Exception {
        List<String> all = roots(), window = all.isEmpty() ? new ArrayList<>() : all.subList(from - 1, to); JSONArray pins = new JSONArray(), turns = new JSONArray();
        for (String id : window) turns.put(turn(id));
        for (String id : all) {
            boolean active = false; for (Map.Entry<String, JSONObject> task : tasks.entrySet()) active |= root(task.getKey()).equals(id) && !ChatState.terminal(task.getValue().getString("status"));
            if (!active || window.contains(id)) continue;
            pins.put(new JSONObject().put("root_id", id).put("ordinal", all.indexOf(id) + 1).put("reasons", new JSONArray().put("active")).put("tasks", tasks(Collections.singletonList(id)))); turns.put(turn(id));
        }
        JSONObject scope = new JSONObject().put("total_roots", all.size()).put("latest_root_id", all.isEmpty() ? "" : all.get(all.size() - 1)).put("has_team_history", false);
        return new JSONObject().put("sync_version", 1).put("server_instance_id", HOST.instance).put("history_epoch", HOST.epoch).put("scope_key", key()).put("through_event_id", through())
                .put("window", new JSONObject().put("tasks", tasks(window)).put("page", new JSONObject().put("first_ordinal", window.isEmpty() ? 0 : from)).put("scope", scope))
                .put("pinned_turns", pins).put("turns", turns).put("reset", false)
                .put("runtime_overlay", new JSONObject().put("epoch", "run1").put("revision", ++revision).put("dirty", dirty).put("tasks", new JSONArray()));
    }
    JSONObject tail(int count) throws Exception { int size = roots().size(); return snapshot(Math.max(1, size - count + 1), size); }
    JSONObject around(String task) throws Exception { int at = roots().indexOf(root(task)) + 1; return snapshot(at, at); }

    static JSONObject key() throws Exception { return new JSONObject().put("project_id", "p").put("channel", "project").put("conversation_id", "c").put("direct_employee_id", ""); }
    static TaskReads.Result read(JSONObject answer) throws Exception { TaskReads.Result out = new TaskReads.Result(); out.snapshots.add(new MobileSyncProtocol.Snapshot(new JSONObject(answer.toString()), SCOPE, HOST)); return out; }
    static StreamEvent open() throws Exception { return StreamEvent.frame("sync_open", new JSONObject().put("sync_version", 1).put("server_instance_id", HOST.instance).put("history_epoch", HOST.epoch).put("scope_key", key()).toString()); }
    static StreamEvent named(String name, long after) throws Exception { return StreamEvent.frame(name, "{\"after_id\":" + after + "}"); }
    static StreamEvent frame(JSONObject event) throws Exception { return StreamEvent.frame("message", event.toString()); }
    static ChatState chat() { ChatState chat = new ChatState("p", "c", new ChatState.ProjectData()); chat.sync = new ChatSyncCoordinator(SCOPE, HOST, chat); return chat; }
    /** Everything the transcript shows, for comparison. */
    static String text(ChatState chat) {
        StringBuilder out = new StringBuilder(); for (ChatState.Message message : chat.messages("c", "b", false, false)) out.append(message.user ? "> " : "< ").append(message.task).append(' ').append(message.text).append('\n'); return out.toString();
    }
}
