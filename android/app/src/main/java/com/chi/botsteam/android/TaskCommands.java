package com.chi.botsteam.android;

import java.io.IOException;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/** Task write contracts only; transport, threading and UI state stay with the caller. */
final class TaskCommands {
    private TaskCommands() {}

    private static final java.util.regex.Pattern PERSIST = java.util.regex.Pattern.compile("(?i)^\\s*/(?:persistent|persist|goal)(?:\\s+|$)");
    static String persistentGoal(String draft) {
        java.util.regex.Matcher match = PERSIST.matcher(draft);
        return match.find() ? draft.substring(match.end()) : null;
    }

    interface Sender<T> {
        T send(String method, String path, Map<String, Object> payload) throws IOException;
    }

    static final class Request {
        final String method = "POST";
        final String path;
        final Map<String, Object> payload;

        private Request(String path, Map<String, Object> payload) {
            this.path = path;
            this.payload = Collections.unmodifiableMap(new LinkedHashMap<>(payload));
        }

        /** Exactly one write, including on conflict or an ambiguous transport failure. */
        <T> T execute(Sender<T> sender) throws IOException {
            return sender.send(method, path, payload);
        }
    }

    /** Minimal history snapshot, including completed roots, to choose a safe stop scope. */
    static final class TaskScope {
        final String project, conversation, parent, mode;
        final boolean loop;

        TaskScope(String project, String conversation, String parent, String mode, boolean loop) {
            this.project = project;
            this.conversation = conversation;
            this.parent = parent;
            this.mode = mode;
            this.loop = loop;
        }
    }

    enum Followup { STEER, QUEUE, KEEP_DRAFT, HANDOVER }
    static Followup followup(boolean afterTurn, boolean handover, boolean rootTeam, boolean targetTeam, boolean sameBot) {
        if (handover) return Followup.HANDOVER;
        if (!sameBot || rootTeam != targetTeam) return Followup.KEEP_DRAFT;
        return afterTurn ? Followup.QUEUE : Followup.STEER;
    }

    static Request create(String project, String conversation, String bot, boolean directoryless,
                          boolean team, String text) {
        return create(project, conversation, bot, directoryless, team, text, Collections.emptyList());
    }

    /** attachmentIds are uploaded drafts of exactly this scope; the server binds them in the same transaction. */
    static Request create(String project, String conversation, String bot, boolean directoryless,
                          boolean team, String text, java.util.List<String> attachmentIds) {
        String goal = persistentGoal(text);
        if (goal != null) text = required(goal);
        Map<String, Object> payload = payload("project_id", required(project),
                "channel", directoryless ? "direct" : "project",
                "mode", team && !directoryless ? "leader" : "direct",
                "assigned_employee_id", required(bot),
                "title", text.substring(0, Math.min(60, text.length())), "description", text);
        if (goal != null) payload.put("persist", true);
        if (!directoryless) payload.put("conversation_id", required(conversation));
        if (attachmentIds != null && !attachmentIds.isEmpty()) {
            if (attachmentIds.size() > 4) throw new IllegalArgumentException("At most four attachments.");
            payload.put("attachment_ids", Collections.unmodifiableList(new java.util.ArrayList<>(attachmentIds)));
        }
        return new Request("/api/tasks", payload);
    }

    /**
     * Explicit continuation of a stopped root (desktop "Continue" / "Adjust and continue"):
     * revision-fenced, a new root linked by retry_of; never disguised as a new message.
     */
    static Request retry(String task, int revision, String bot, String instructions) {
        String extra = instructions == null ? "" : instructions.trim();
        if (extra.length() > 12000) throw new IllegalArgumentException("Continuation instructions exceed 12000 characters.");
        String id;
        try { id = URLEncoder.encode(required(task), StandardCharsets.UTF_8.name()); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
        return new Request("/api/tasks/" + id + "/retry", payload("revision", Math.max(0, revision), "assigned_employee_id", required(bot), "instructions", extra));
    }

    static Request steer(String task, String run, String text) {
        String message = text == null ? "" : text.trim();
        if (message.isEmpty() || message.getBytes(StandardCharsets.UTF_8).length > 16000)
            throw new IllegalArgumentException("Steer requires 1–16000 UTF-8 bytes.");
        String id;
        try { id = URLEncoder.encode(required(task), StandardCharsets.UTF_8.name()); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
        return new Request("/api/tasks/" + id + "/steer", payload("message", message, "expected_run_id", run == null ? "" : run));
    }

    static Request stop(String project, String conversation, String bot, boolean directoryless,
                        Iterable<TaskScope> history) {
        Map<String, Object> payload = payload("project_id", required(project));
        if (!directoryless) {
            payload.put("conversation_id", required(conversation));
            // Dispatch target may have changed since a root ran. Team/Loop history wins,
            // but Direct-only conversations stop all Bots, not just the selected target.
            for (TaskScope task : history) {
                if (project.equals(task.project) && conversation.equals(task.conversation)
                        && task.parent.isEmpty() && (!task.mode.equals("direct") || task.loop)) {
                    return new Request("/api/team/stop", payload);
                }
            }
        }
        payload.put("assigned_employee_id", required(bot));
        // No conversation means this Bot's independent Direct queue only.
        return new Request("/api/direct/stop", payload);
    }

    /** The execution sheet intentionally offers a single-task, run-fenced cancel. */
    static Request cancel(String task, String run) {
        String id;
        try { id = URLEncoder.encode(required(task), StandardCharsets.UTF_8.name()); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
        return new Request("/api/tasks/" + id + "/cancel",
                payload("expected_run_id", run, "reason", "Stopped from Android"));
    }

    private static String required(String value) {
        if (value == null || value.isEmpty()) throw new IllegalArgumentException("A command scope ID is required.");
        return value;
    }

    private static Map<String, Object> payload(Object... values) {
        Map<String, Object> payload = new LinkedHashMap<>();
        for (int i = 0; i < values.length; i += 2) payload.put((String) values[i], values[i + 1]);
        return payload;
    }
}
