package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** One project's in-memory event projection. Cursor is never persisted without its text. */
final class ChatState {
    final String project;
    long cursor;
    boolean streamLimited;
    final LinkedHashMap<String, JSONObject> tasks = new LinkedHashMap<>();
    final LinkedHashMap<String, Run> runs = new LinkedHashMap<>();
    final LinkedHashMap<String, JSONObject> permissions = new LinkedHashMap<>();
    final LinkedHashMap<String, JSONObject> questions = new LinkedHashMap<>();
    ChatState(String project) { this.project = project; }

    static String string(JSONObject object, String key) {
        return object == null || object.isNull(key) ? "" : object.optString(key, "");
    }
    static JSONObject json(String value) {
        try { return new JSONObject(value); } catch (Exception ignored) { return new JSONObject(); }
    }
    static boolean terminal(String status) {
        return status.equals("completed") || status.equals("failed") || status.equals("cancelled") || status.equals("interrupted");
    }
    void tasks(JSONArray values) {
        LinkedHashMap<String, JSONObject> replacement = new LinkedHashMap<>();
        for (int i = 0; i < values.length(); i++) {
            JSONObject task = values.optJSONObject(i);
            if (task != null && project.equals(string(task, "project_id")) && !string(task, "id").isEmpty()) replacement.put(string(task, "id"), task);
        }
        tasks.clear(); tasks.putAll(replacement);
    }
    boolean belongs(JSONObject task, String conversation, String bot, boolean direct) {
        if (task == null) return false;
        return direct ? string(task, "channel").equals("direct") && string(task, "assigned_employee_id").equals(bot)
                : !string(task, "channel").equals("direct") && string(task, "conversation_id").equals(conversation);
    }
    String root(String id) {
        String current = id;
        for (int i = 0; i < 40; i++) {
            JSONObject task = tasks.get(current);
            String parent = string(task, "parent_id");
            if (parent.isEmpty() || parent.equals(current) || !tasks.containsKey(parent)) return current;
            current = parent;
        }
        return current;
    }
    void event(JSONObject event) {
        long id = event.optLong("id");
        if (id <= cursor) return;
        cursor = id;
        String type = string(event, "type"), task = string(event, "task_id"), runId = string(event, "run_id"), payload = string(event, "payload");
        if (type.startsWith("permission_")) {
            JSONObject value = json(payload); if (!string(value, "id").isEmpty()) permissions.put(string(value, "id"), value); return;
        }
        if (type.startsWith("question_")) {
            JSONObject value = json(payload); if (!string(value, "id").isEmpty()) questions.put(string(value, "id"), value); return;
        }
        if (task.isEmpty() || runId.isEmpty()) return;
        String key = task + ":" + runId;
        Run run = runs.get(key);
        if (run == null) { run = new Run(key, task, runId, id); runs.put(key, run); }
        switch (type) {
            case "text_delta": run.append(run.text, payload); break;
            case "thinking_delta": run.append(run.thinking, payload); break;
            case "run_starting": run.employee = payload; break;
            case "task_phase": run.phase = string(json(payload), "phase"); break;
            case "tool_execution_start": case "tool_execution_end":
                JSONObject tool = json(payload); String call = string(tool, "toolCallId");
                if (!call.isEmpty()) run.tools.put(call, tool); break;
            case "task_completed": case "task_failed": case "task_cancelled": case "task_interrupted":
                JSONObject result = json(payload); run.status = string(result, "status");
                String reply = string(result, "reply");
                if (!reply.isEmpty()) run.reply = reply;
                run.summary = string(result, "summary"); break;
            default: break;
        }
    }
    List<JSONObject> active(String conversation, String bot, boolean direct) {
        List<JSONObject> result = new ArrayList<>();
        for (JSONObject task : tasks.values()) if (belongs(task, conversation, bot, direct) && !terminal(string(task, "status"))) result.add(task);
        return result;
    }
    List<Message> messages(String conversation, String bot, boolean direct) {
        List<Message> out = new ArrayList<>();
        List<JSONObject> ordered = new ArrayList<>(tasks.values());
        ordered.sort(Comparator.comparing((JSONObject task) -> string(task, "created_at")).thenComparing(task -> string(task, "id")));
        for (JSONObject task : ordered) {
            if (!string(task, "parent_id").isEmpty() || !belongs(task, conversation, bot, direct)) continue;
            String taskId = string(task, "id");
            String request = string(task, "description"); if (request.isEmpty()) request = string(task, "title");
            out.add(new Message("user:" + taskId, taskId, "", true, request, "", "", null).at(string(task, "created_at")));
            List<Run> turn = new ArrayList<>();
            for (Run run : runs.values()) if (root(run.task).equals(taskId)) turn.add(run);
            turn.sort(Comparator.comparingLong(run -> run.firstId));
            for (Run run : turn) {
                JSONObject owner = tasks.get(run.task);
                if (owner == null) continue;
                String status = run.status.isEmpty() ? string(owner, "status") : run.status;
                String text = run.reply.isEmpty() ? run.text.toString() : run.reply;
                if (text.isEmpty() && !run.summary.isEmpty()) text = run.summary;
                if (text.isEmpty() && terminal(status) && run.tools.isEmpty() && run.thinking.length() == 0) continue;
                out.add(new Message(run.key, run.task, run.id, false, text, string(owner, "assigned_employee_id"), status, run)
                        .member(!run.task.equals(taskId)).at(string(owner, "created_at")));
            }
            for (JSONObject member : ordered) {
                String id = string(member, "id");
                if (!root(id).equals(taskId)) continue;
                boolean exists = false;
                for (Run run : turn) if (run.task.equals(id)) { exists = true; break; }
                if (!exists) out.add(new Message("task:" + id, id, string(member, "run_id"), false,
                        string(member, "result_summary"), string(member, "assigned_employee_id"), string(member, "status"), null)
                        .member(!id.equals(taskId)).at(string(member, "created_at")));
            }
        }
        return out;
    }
    static final class Run {
        final String key, task, id;
        final long firstId;
        String employee = "", phase = "", status = "", reply = "", summary = "";
        final StringBuilder text = new StringBuilder(), thinking = new StringBuilder();
        final Map<String, JSONObject> tools = new LinkedHashMap<>();
        boolean truncated;
        Run(String key, String task, String id, long firstId) { this.key = key; this.task = task; this.id = id; this.firstId = firstId; }
        void append(StringBuilder builder, String delta) {
            if (builder.length() + delta.length() <= 4 * 1024 * 1024) builder.append(delta);
            else truncated = true;
        }
    }
    static final class Message {
        final String key, task, runId, text, employee, status;
        final boolean user;
        final Run run;
        boolean member;
        String time = "";
        Message member(boolean value) { member = value; return this; }
        Message at(String value) { time = value; return this; }
        Message(String key, String task, String runId, boolean user, String text, String employee, String status, Run run) {
            this.key = key; this.task = task; this.runId = runId; this.user = user; this.text = text;
            this.employee = employee; this.status = status; this.run = run;
        }
    }
}
