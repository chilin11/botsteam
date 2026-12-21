package com.chi.botsteam.android;

import org.json.JSONObject;

import java.time.Instant;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Read-only projection of the same durable steer receipts as the desktop client. */
final class SteerState {
    static final class Recipient {
        String employee = "", status = "queued", task = "", run = "", copy = "";
        long version;

        // Never infer compliance from transport, a successful task, or text in a reply.
        String report(ChatState state, String root) {
            if (!status.equals("delivered") || copy.isEmpty() || run.isEmpty()) return "";
            JSONObject owner = state.tasks.get(task);
            if (!root.equals(state.root(task)) || !employee.equals(ChatState.string(owner, "assigned_employee_id"))
                    || !"completed".equals(ChatState.string(owner, "status"))) return "";
            ChatState.Run source = state.runs.get(task + ":" + run);
            if (source == null || source.unconfirmed || !source.status.equals("completed") || source.settledOrder <= version) return "";
            String result = ChatState.string(source.steerReports, copy);
            switch (result) {
                case "applied": case "pending": case "unaffected": case "superseded": return result;
                default: return "";
            }
        }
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
            if (seq > recipient.version) {
                recipient.version = seq; recipient.status = status; recipient.employee = ChatState.string(data, "employee_id");
                recipient.task = recipientTask; recipient.copy = ChatState.string(data, "recipient_steer_id"); recipient.run = ChatState.string(event, "run_id");
            }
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
            out.add(message);
            // The Run is already projected by event ID. Keep a live placeholder after an
            // instruction until the next real output, without moving any earlier thought.
            if (message.user || message.member || message.run == null || message.historical || ChatState.terminal(message.status)) continue;
            Entry pending = null;
            for (Entry entry : visible) if (entry.task.equals(message.task) && entry.order > message.order) pending = entry;
            if (pending == null) continue;
            message.historical = true;
            ChatState.Message waiting = new ChatState.Message(message.run.key + ":steer:" + pending.order, message.task, message.runId,
                    false, "", message.employee, message.status, message.run).at(pending.time);
            waiting.order = pending.order; out.add(waiting);
        }
        for (Entry entry : visible) {
            String time = entry.time.isEmpty() ? ChatState.string(state.tasks.get(entry.task), "created_at") : entry.time;
            ChatState.Message message = new ChatState.Message("steer:" + entry.id, entry.task, "", true, entry.text, "", entry.status, null).at(time);
            message.steer = entry; message.order = entry.order; out.add(message);
        }
        // SSE IDs, not wall clocks, order actual events (including when a legacy clock is missing).
        // Only snapshot-only rows such as the original request need time to find their place.
        List<ChatState.Message> events = new ArrayList<>(), snapshots = new ArrayList<>();
        for (ChatState.Message m : out) (m.order > 0 ? events : snapshots).add(m);
        events.sort(Comparator.comparingLong((ChatState.Message m) -> m.order).thenComparing(m -> m.steer == null));
        snapshots.sort(Comparator.comparingLong(m -> timestamp(m.time)));
        Map<String, Integer> first = new LinkedHashMap<>();
        for (int i = 0; i < events.size(); i++) first.putIfAbsent(state.root(events.get(i).task), i);
        Map<Integer, List<ChatState.Message>> before = new LinkedHashMap<>();
        int pos = 0;
        for (ChatState.Message snapshot : snapshots) {
            long time = timestamp(snapshot.time);
            if (time > 0) while (pos < events.size() && timestamp(events.get(pos).time) < time) pos++;
            int slot = snapshot.user ? Math.min(pos, first.getOrDefault(snapshot.task, pos)) : pos;
            before.computeIfAbsent(slot, ignored -> new ArrayList<>()).add(snapshot);
        }
        out.clear();
        for (int i = 0; i <= events.size(); i++) {
            if (before.containsKey(i)) out.addAll(before.get(i));
            if (i < events.size()) out.add(events.get(i));
        }
        return out;
    }
    private static long timestamp(String value) { try { return Instant.parse(value).toEpochMilli(); } catch (Exception ignored) { return 0; } }
}
