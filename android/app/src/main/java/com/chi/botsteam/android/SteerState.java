package com.chi.botsteam.android;

import org.json.JSONObject;

import java.time.Instant;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/** Read-only projection of the same durable steer receipts as the desktop client. */
final class SteerState {
    static final class Recipient {
        String employee = "", status = "queued";
        long version;
    }
    static final class Entry {
        final String id;
        String task = "", text = "", time = "", status = "queued";
        long order, version;
        final Map<String, Recipient> recipients = new LinkedHashMap<>();
        Entry(String id) { this.id = id; }
        boolean failed() {
            if (status.equals("failed")) return true;
            for (Recipient recipient : recipients.values()) if (recipient.status.equals("failed")) return true;
            return false;
        }
    }
    final Map<String, Entry> entries = new LinkedHashMap<>();
    /** Status events may race publication with newer ordinary SSE events; deduplicate per receipt. */
    boolean event(JSONObject event) {
        String type = ChatState.string(event, "type"); JSONObject data = ChatState.json(ChatState.string(event, "payload"));
        if (!(type.equals("steer_queued") || type.equals("steer_delivered") || type.equals("steer_failed")
                || type.equals("steer_recipient_queued") || type.equals("steer_recipient_delivered") || type.equals("steer_recipient_failed"))) return false;
        String id = ChatState.string(data, "id"), task = ChatState.string(event, "task_id");
        if (id.isEmpty() || task.isEmpty()) return false;
        Entry entry = entries.get(id); if (entry == null) { entry = new Entry(id); entries.put(id, entry); }
        if (!entry.task.isEmpty() && !entry.task.equals(task)) return false;
        entry.task = task; long seq = event.optLong("id");
        String status = type.endsWith("_delivered") ? "delivered" : type.endsWith("_failed") ? "failed" : "queued";
        if (type.startsWith("steer_recipient_")) {
            String recipientTask = ChatState.string(data, "recipient_task_id"); if (recipientTask.isEmpty()) return false;
            Recipient recipient = entry.recipients.get(recipientTask);
            if (recipient == null) { recipient = new Recipient(); entry.recipients.put(recipientTask, recipient); }
            if (seq > recipient.version) { recipient.version = seq; recipient.status = status; recipient.employee = ChatState.string(data, "employee_id"); }
            return false;
        }
        boolean fresh = type.equals("steer_queued") && entry.order == 0;
        if (type.equals("steer_queued")) { entry.order = seq; entry.time = ChatState.string(event, "created_at"); entry.text = ChatState.string(data, "message"); }
        if (seq > entry.version) { entry.version = seq; entry.status = status; }
        return fresh;
    }
    List<ChatState.Message> messages(ChatState state, List<ChatState.Message> original, String conversation, String bot, boolean direct) {
        List<Entry> visible = new ArrayList<>();
        for (Entry entry : entries.values()) if (entry.order > 0 && !entry.text.isEmpty() && state.belongs(state.tasks.get(entry.task), conversation, bot, direct)) visible.add(entry);
        if (visible.isEmpty()) return original;
        visible.sort(Comparator.comparingLong(entry -> entry.order));
        List<ChatState.Message> out = new ArrayList<>();
        for (ChatState.Message message : original) {
            // Member rows already follow segment/steer boundaries. Re-projecting their shared Run would duplicate them.
            if (message.run == null || message.user || message.member) { out.add(message); continue; }
            ChatState.Run source = message.run;
            TreeMap<Long, List<ChatState.Segment>> groups = new TreeMap<>();
            for (ChatState.Segment segment : source.segments) groups.computeIfAbsent(boundary(visible, segment.order), ignored -> new ArrayList<>()).add(segment);
            long lastBoundary = boundary(visible, source.lastId);
            if (!ChatState.terminal(message.status)) groups.computeIfAbsent(Math.max(lastBoundary, visible.get(visible.size() - 1).order), ignored -> new ArrayList<>());
            else if (source.failure != null) groups.computeIfAbsent(lastBoundary, ignored -> new ArrayList<>());
            if (groups.isEmpty()) groups.put(lastBoundary, new ArrayList<>());
            int index = 0;
            for (Map.Entry<Long, List<ChatState.Segment>> group : groups.entrySet()) {
                boolean last = ++index == groups.size();
                long order = group.getValue().isEmpty() ? Math.max(source.lastId, group.getKey() + 1) : group.getValue().get(0).order;
                ChatState.Run part = new ChatState.Run(source.key, source.task, source.id, order);
                part.phase = source.phase; part.status = source.status;
                if (last) { part.retry = source.retry; part.retryActive = source.retryActive; part.failure = source.failure; }
                part.segments.addAll(group.getValue());
                for (ChatState.Segment segment : group.getValue()) {
                    if (segment.calls == null) part.text.append(segment.text);
                    else for (String call : segment.calls) if (source.tools.containsKey(call)) part.tools.put(call, source.tools.get(call));
                }
                if (last) {
                    part.thinking.append(source.thinking); part.summary = source.summary;
                    if (!source.reply.isEmpty()) part.reply = source.reply.equals(source.text.toString()) ? part.text.toString() : source.reply;
                }
                String text = part.reply.isEmpty() ? part.text.toString() : part.reply;
                if (text.isEmpty() && last && !message.status.equals("failed")) text = source.summary;
                String time = group.getValue().isEmpty() ? source.lastTime : group.getValue().get(0).time;
                if (group.getValue().isEmpty() && group.getKey() >= source.lastId) for (Entry entry : visible) if (entry.order == group.getKey() && !entry.time.isEmpty()) time = entry.time;
                if (time.isEmpty()) time = message.time;
                ChatState.Message split = new ChatState.Message(group.getKey() == 0 ? message.key : message.key + ":steer:" + group.getKey(), message.task, message.runId, false,
                        text, message.employee, message.status, part).member(message.member).at(time);
                split.historical = message.historical || !last; split.failure = last ? message.failure : null;
                split.order = order; out.add(split);
            }
        }
        for (Entry entry : visible) {
            String time = entry.time.isEmpty() ? ChatState.string(state.tasks.get(entry.task), "created_at") : entry.time;
            ChatState.Message message = new ChatState.Message("steer:" + entry.id, entry.task, "", true, entry.text, "", entry.status, null).at(time);
            message.steer = entry; message.order = entry.order; out.add(message);
        }
        out.sort(Comparator.comparingLong((ChatState.Message message) -> timestamp(message.time)).thenComparingLong(message -> message.order));
        return out;
    }
    private static long boundary(List<Entry> entries, long order) {
        long boundary = 0;
        for (Entry entry : entries) if (entry.order < order) boundary = entry.order;
        return boundary;
    }
    private static long timestamp(String value) { try { return Instant.parse(value).toEpochMilli(); } catch (Exception ignored) { return 0; } }
}
