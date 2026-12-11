package com.chi.botsteam.android;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Pure model of the unified notification inbox (GET /api/notifications, contract v1). No Android
 * or org.json types, so the page/receipt/persistence rules run as plain JVM unit tests.
 *
 * One {@link State} per logical server database (server_id): L2 task results with their unread /
 * ignored sets, the cursor, and the current complete L1 snapshot. A page is applied to a copy and
 * the whole copy is committed at once; system delivery is decided only after that commit.
 */
final class NotificationModel {
    private NotificationModel() {}

    static final int VERSION = 1;
    /** L2 results kept locally; never more than the server retains. */
    static final int KEEP = 1000;
    /** Rows the inbox paints per batch; older kept rows (unread included) stay stored. */
    static final int SHOWN = 100;
    /** System notifications per sync round; the rest stay in the inbox only. */
    static final int DELIVER_LIMIT = 5;

    private static final Pattern CURSOR = Pattern.compile("^[a-f0-9]{32}:(0|[1-9][0-9]{0,18})$");
    private static final Pattern SERVER = Pattern.compile("^[a-f0-9]{32}$");
    private static final Pattern REF = Pattern.compile("^[A-Za-z0-9_.-]{0,192}$");
    private static final Pattern ACTION_ID = Pattern.compile("^(?:[pqc]:[A-Za-z0-9_.-]{1,192}|l:[A-Za-z0-9_.-]{1,192}:[A-Za-z0-9_.-]{1,192})$");
    static final Set<String> STATUSES = Collections.unmodifiableSet(new HashSet<>(java.util.Arrays.asList("completed", "failed", "interrupted")));
    static final Set<String> KINDS = Collections.unmodifiableSet(new HashSet<>(java.util.Arrays.asList(
            "permission_pending", "question_pending", "credential_pending", "loop_waiting")));

    // ------------------------------------------------------------------ Values

    /** One L2 task result: routing references only (no title, body, command or path). */
    static final class Result {
        final String id, status, createdAt, taskId, projectId, conversationId, employeeId;
        /** Local receive order (monotonic per state). */
        final long order;

        Result(String id, String status, String createdAt, String taskId, String projectId, String conversationId, String employeeId, long order) {
            this.id = nz(id); this.status = nz(status); this.createdAt = nz(createdAt); this.taskId = nz(taskId);
            this.projectId = nz(projectId); this.conversationId = nz(conversationId); this.employeeId = nz(employeeId); this.order = order;
        }

        Result withOrder(long next) { return new Result(id, status, createdAt, taskId, projectId, conversationId, employeeId, next); }

        boolean valid() {
            return validCursor(id) && seq(id) > 0 && STATUSES.contains(status) && !taskId.isEmpty() && createdAt.length() <= 64
                    && ref(taskId) && ref(projectId) && ref(conversationId) && ref(employeeId);
        }
    }

    /** One live L1 item from the complete pending snapshot. */
    static final class Action {
        final String id, kind, sourceId, taskId, runId, projectId, conversationId, employeeId, loopId;
        final boolean read;

        Action(String id, String kind, String sourceId, String taskId, String runId, String projectId, String conversationId,
               String employeeId, String loopId, boolean read) {
            this.id = nz(id); this.kind = nz(kind); this.sourceId = nz(sourceId); this.taskId = nz(taskId); this.runId = nz(runId);
            this.projectId = nz(projectId); this.conversationId = nz(conversationId); this.employeeId = nz(employeeId); this.loopId = nz(loopId);
            this.read = read;
        }

        Action withRead(boolean value) { return new Action(id, kind, sourceId, taskId, runId, projectId, conversationId, employeeId, loopId, value); }

        boolean valid() {
            return validActionId(id) && KINDS.contains(kind) && ref(sourceId) && ref(taskId) && ref(runId) && ref(projectId)
                    && ref(conversationId) && ref(employeeId) && ref(loopId);
        }
    }

    /** A conversation shown in the foreground somewhere (presence) or on this phone. */
    static final class View {
        final String projectId, conversationId, employeeId;
        View(String projectId, String conversationId, String employeeId) {
            this.projectId = nz(projectId); this.conversationId = nz(conversationId); this.employeeId = nz(employeeId);
        }
    }

    /** A decoded response page. readIds == null marks the legacy journal (local reads, no L1). */
    static final class Page {
        String serverId = "", cursor = "", retainedFrom = "";
        boolean more, reset, gap, desktopActive;
        final List<Result> items = new ArrayList<>();
        List<String> readIds, ignoredIds;
        List<Action> pending;
        final List<View> viewing = new ArrayList<>();
    }

    /** Everything persisted for one server database (or one legacy origin), committed as one record. */
    static final class State {
        String serverId = "", cursor = "", retainedFrom = "";
        boolean gap, initialized, legacy;
        /**
         * A gap (or baseline) catch-up is still paging. The server flags gap only on the first page
         * (later cursors are inside the retained window), so the following pages, including the
         * 200 ms follow-up rounds, stay quiet until a page reports !more. Cleared by a reset; a new
         * server identity starts from a fresh State.
         */
        boolean catchUp;
        long nextOrder = 1, touched;
        /** Newest first (by journal sequence). */
        final List<Result> items = new ArrayList<>();
        final Set<String> unread = new LinkedHashSet<>(), ignored = new LinkedHashSet<>();
        final List<Action> pending = new ArrayList<>();

        State() {}
        State(String serverId) { this.serverId = nz(serverId); }

        State copy() {
            State out = new State(serverId);
            out.cursor = cursor; out.retainedFrom = retainedFrom; out.gap = gap; out.initialized = initialized; out.legacy = legacy; out.catchUp = catchUp;
            out.nextOrder = nextOrder; out.touched = touched;
            out.items.addAll(items); out.unread.addAll(unread); out.ignored.addAll(ignored); out.pending.addAll(pending);
            return out;
        }

        Result result(String id) { for (Result item : items) if (item.id.equals(id)) return item; return null; }
        Action action(String id) { for (Action item : pending) if (item.id.equals(id)) return item; return null; }

        /** Results the inbox lists: ignored ones are hidden on every device. */
        List<Result> visible() {
            List<Result> out = new ArrayList<>();
            for (Result item : items) if (!ignored.contains(item.id)) out.add(item);
            return out;
        }

        int unreadResults() { int n = 0; for (Result item : items) if (unread.contains(item.id) && !ignored.contains(item.id)) n++; return n; }
        int unreadActions() { int n = 0; for (Action item : pending) if (!item.read) n++; return n; }
        /** The prominent count: unread L1 + unread L2. */
        int unreadCount() { return unreadResults() + unreadActions(); }
        boolean isUnread(String id) {
            Action action = action(id);
            return action != null ? !action.read : unread.contains(id) && !ignored.contains(id) && result(id) != null;
        }
        /** Cheap change signature, so a quiet poll does not rebuild the inbox under the user's finger. */
        String signature() {
            StringBuilder out = new StringBuilder(serverId).append('|').append(cursor).append('|').append(gap).append('|');
            for (Result item : items) out.append(item.id).append(unread.contains(item.id) ? '*' : ignored.contains(item.id) ? '-' : '.');
            out.append('|');
            for (Action item : pending) out.append(item.id).append(item.read ? '.' : '*').append(item.taskId).append(',');
            return out.toString();
        }
    }

    /** The committed state plus what is new in it (for system delivery after the commit). */
    static final class Outcome {
        final State state;
        final List<Result> freshResults = new ArrayList<>();
        final List<Action> freshActions = new ArrayList<>();
        /** L1 ids that vanished from a complete snapshot: withdraw cards and system notifications. */
        final Set<String> goneActions = new LinkedHashSet<>();
        /** This page was a baseline or part of a gap catch-up: its results go to the inbox only. */
        boolean quiet;
        Outcome(State state) { this.state = state; }
    }

    // ------------------------------------------------------------------ Cursors and references

    static String nz(String value) { return value == null ? "" : value; }
    static boolean validCursor(String value) { return value != null && CURSOR.matcher(value).matches() && seq(value) >= 0; }
    static boolean validServer(String value) { return value != null && SERVER.matcher(value).matches(); }
    static boolean validActionId(String value) { return value != null && ACTION_ID.matcher(value).matches(); }
    static boolean ref(String value) { return value != null && REF.matcher(value).matches(); }
    static boolean isActionId(String id) { return id != null && id.length() > 2 && id.charAt(1) == ':' && "pqcl".indexOf(id.charAt(0)) >= 0; }

    static String epoch(String cursor) { int colon = cursor == null ? -1 : cursor.indexOf(':'); return colon < 0 ? "" : cursor.substring(0, colon); }

    /** Lossless decimal sequence; -1 when malformed or beyond int64 (never compared as strings). */
    static long seq(String cursor) {
        int colon = cursor == null ? -1 : cursor.indexOf(':');
        if (colon < 0) return -1;
        try { return Long.parseLong(cursor.substring(colon + 1)); } catch (NumberFormatException overflow) { return -1; }
    }

    // ------------------------------------------------------------------ Applying a page

    /**
     * Applies one successfully decoded page to a copy of prior. Results and L1 are merged by id,
     * receipts reconciled, the window bounded, and the cursor advanced, all in the returned state
     * that the caller commits as one record. No new item counts as fresh in a baseline (first
     * contact or server reset); gap catch-up pages never deliver results one by one either.
     */
    static Outcome apply(State prior, Page page) {
        if (!validCursor(page.cursor)) throw new IllegalArgumentException("cursor");
        State next = prior == null ? new State(page.serverId) : prior.copy();
        if (!page.serverId.isEmpty()) next.serverId = page.serverId;
        boolean baseline = !next.initialized || page.reset;
        // Gap flags only the first page of a catch-up; the pages after it are just as old.
        boolean quiet = baseline || page.gap || !page.reset && next.catchUp;
        String epoch = epoch(page.cursor);
        long high = seq(page.cursor);
        long low = validCursor(page.retainedFrom) && epoch(page.retainedFrom).equals(epoch) ? seq(page.retainedFrom) : -1;
        Set<String> priorActions = new HashSet<>();
        for (Action action : next.pending) priorActions.add(action.id);

        // Another epoch (or a rolled back journal) invalidates old receipts: rebuild the window.
        List<Result> kept = new ArrayList<>();
        for (Result item : next.items) {
            if (!epoch(item.id).equals(epoch)) continue;
            long at = seq(item.id);
            if (page.reset && at > high) continue;
            if (low == 0 || low > 0 && at < low) continue; // no longer retained by the server
            kept.add(item);
        }
        next.items.clear(); next.items.addAll(kept);
        Set<String> known = new HashSet<>();
        for (Result item : kept) known.add(item.id);

        Outcome outcome = new Outcome(next);
        if (!page.reset) for (Result item : page.items) {
            if (item == null || !item.valid() || !epoch(item.id).equals(epoch)) continue;
            long at = seq(item.id);
            if (at > high || low > 0 && at < low || !known.add(item.id)) continue;
            Result stored = item.withOrder(next.nextOrder++);
            next.items.add(stored); next.unread.add(stored.id);
            outcome.freshResults.add(stored);
        }
        next.items.sort((a, b) -> Long.compare(seq(b.id), seq(a.id)));
        while (next.items.size() > KEEP) next.items.remove(next.items.size() - 1);

        if (page.readIds != null) {
            // Server receipts are complete for the retained window and only move forward.
            Set<String> read = new HashSet<>(page.readIds), ignored = new HashSet<>(page.ignoredIds == null ? Collections.emptyList() : page.ignoredIds);
            next.ignored.clear();
            for (Result item : next.items) {
                if (ignored.contains(item.id)) { next.ignored.add(item.id); next.unread.remove(item.id); }
                else if (read.contains(item.id)) next.unread.remove(item.id);
                else next.unread.add(item.id);
            }
        }
        Set<String> ids = new HashSet<>();
        for (Result item : next.items) ids.add(item.id);
        next.unread.retainAll(ids); next.ignored.retainAll(ids);

        if (page.pending != null) {
            List<Action> live = new ArrayList<>();
            Set<String> now = new HashSet<>();
            for (Action action : page.pending) if (action != null && action.valid() && now.add(action.id)) live.add(action);
            for (String id : priorActions) if (!now.contains(id)) outcome.goneActions.add(id);
            if (!baseline) for (Action action : live) if (!priorActions.contains(action.id) && !action.read) outcome.freshActions.add(action);
            next.pending.clear(); next.pending.addAll(live);
        }
        next.cursor = page.cursor;
        next.retainedFrom = validCursor(page.retainedFrom) ? page.retainedFrom : "";
        next.gap = !page.reset && (next.gap || page.gap);
        next.initialized = true;
        next.catchUp = quiet && page.more;
        outcome.quiet = quiet;
        // A baseline is history, not news; a gap catch-up (every page of it) stays in the inbox
        // (unread) without popups.
        if (quiet) outcome.freshResults.clear();
        outcome.freshResults.removeIf(item -> !next.unread.contains(item.id)); // read or ignored elsewhere already
        return outcome;
    }

    /** One item read (after the server acknowledged it, or locally for the legacy journal). */
    static State markRead(State prior, String id) {
        State next = prior.copy();
        next.unread.remove(id);
        for (int i = 0; i < next.pending.size(); i++) if (next.pending.get(i).id.equals(id)) next.pending.set(i, next.pending.get(i).withRead(true));
        return next;
    }

    /** "Mark all read" as acknowledged: results up to the cursor the user saw, and the listed L1 only. */
    static State markAllRead(State prior, String through, Collection<String> actionIds) {
        State next = prior.copy();
        String epoch = epoch(through); long limit = seq(through);
        for (Result item : next.items) if (epoch(item.id).equals(epoch) && seq(item.id) <= limit) next.unread.remove(item.id);
        Set<String> listed = new HashSet<>(actionIds);
        for (int i = 0; i < next.pending.size(); i++) if (listed.contains(next.pending.get(i).id)) next.pending.set(i, next.pending.get(i).withRead(true));
        return next;
    }

    /** L2 only: hidden on every device and no longer counted. */
    static State ignore(State prior, String id) {
        State next = prior.copy();
        if (next.result(id) != null) { next.ignored.add(id); next.unread.remove(id); }
        return next;
    }

    /** Unread L1 ids currently listed, in display order (for an explicit "mark all read"). */
    static List<String> unreadActionIds(State state) {
        List<String> out = new ArrayList<>();
        for (Action action : state.pending) if (!action.read) out.add(action.id);
        return out;
    }

    // ------------------------------------------------------------------ Delivery policy

    /** Matches the backend: (project, conversation); legacy direct chats only by (project, employee). */
    static boolean sameChat(String projectId, String conversationId, String employeeId, View view) {
        if (view == null || nz(projectId).isEmpty() || !projectId.equals(view.projectId)) return false;
        if (!nz(conversationId).isEmpty()) return conversationId.equals(view.conversationId);
        return !nz(employeeId).isEmpty() && view.conversationId.isEmpty() && employeeId.equals(view.employeeId);
    }

    static boolean viewed(String projectId, String conversationId, String employeeId, Collection<View> views) {
        for (View view : views) if (sameChat(projectId, conversationId, employeeId, view)) return true;
        return false;
    }

    /** Phone-local preferences (Settings → Notifications). */
    static final class Prefs {
        boolean system = true, action = true, problem = true, completed = false, transfer = true, quietWhenDesktop = true;
    }

    static final String CHANNEL_ACTION = "action_required", CHANNEL_PROBLEM = "task_problem", CHANNEL_COMPLETED = "task_completed",
            CHANNEL_TRANSFERS = "transfers", CHANNEL_TRANSFER_RESULT = "transfer_result";

    static String channel(String statusOrKind) {
        if (KINDS.contains(statusOrKind)) return CHANNEL_ACTION;
        return "completed".equals(statusOrKind) ? CHANNEL_COMPLETED : CHANNEL_PROBLEM;
    }

    /**
     * Whether a fresh, unread item may become a system notification on this phone. The desktop
     * being in active use quiets L2 results only, never a new L1 elsewhere.
     */
    static boolean deliverable(String statusOrKind, Prefs prefs, boolean desktopActive, boolean viewed) {
        if (prefs == null || !prefs.system || viewed) return false;
        if (KINDS.contains(statusOrKind)) return prefs.action;
        if (prefs.quietWhenDesktop && desktopActive) return false;
        if ("completed".equals(statusOrKind)) return prefs.completed;
        return ("failed".equals(statusOrKind) || "interrupted".equals(statusOrKind)) && prefs.problem;
    }

    /** At most {@link #DELIVER_LIMIT} newest results of one round. */
    static List<Result> newestForDelivery(List<Result> fresh) {
        List<Result> out = new ArrayList<>(fresh);
        out.sort((a, b) -> Long.compare(seq(b.id), seq(a.id)));
        return out.size() > DELIVER_LIMIT ? new ArrayList<>(out.subList(0, DELIVER_LIMIT)) : out;
    }

    // ------------------------------------------------------------------ Wording (unified status vocabulary)

    static String label(String statusOrKind, String loopId, boolean zh) {
        switch (nz(statusOrKind)) {
            case "permission_pending": return zh ? "需要你授权" : "Needs your approval";
            case "question_pending": return zh ? "需要你回答" : "Needs your answer";
            case "credential_pending": return zh ? "需要凭据" : "Credentials needed";
            case "loop_waiting": return zh ? "Loop 等待处理" : "Loop needs attention";
            case "completed": return zh ? "已完成" : "Completed";
            case "failed": return zh ? "失败" : "Failed";
            case "interrupted": return zh ? "已中断" : "Interrupted";
            default: return zh ? "通知" : "Notification";
        }
    }

    static String savedLabel(boolean zh) { return zh ? "已保存到手机" : "Saved to phone"; }
    static String downloadFailedLabel(boolean zh) { return zh ? "下载失败" : "Download failed"; }
    static String cleanupText(boolean deleted, boolean zh) {
        return deleted ? (zh ? "下载失败，已删除不完整文件" : "Download failed; the incomplete file was deleted")
                : (zh ? "下载失败，可能留有不完整文件，请检查保存位置" : "Download failed; an incomplete file may remain. Check the save location");
    }

    /** Short, stable code for a reference: lets the lock screen tell places apart without names. */
    static String shortCode(String reference) {
        try {
            byte[] hash = MessageDigest.getInstance("SHA-256").digest(nz(reference).getBytes(StandardCharsets.UTF_8));
            return String.format(Locale.ROOT, "%02X%02X", hash[0] & 0xff, hash[1] & 0xff);
        } catch (java.security.NoSuchAlgorithmException impossible) { throw new IllegalStateException(impossible); }
    }

    /**
     * Lock-screen safe place: "Project #3F9A · Chat #81C2". Conversation titles may be cut from the
     * first message and file names/paths are never used; the unlocked inbox shows real names.
     */
    static String safePlace(String projectId, String conversationId, String employeeId, boolean zh) {
        if (nz(projectId).isEmpty()) return "";
        if (projectId.startsWith("direct_")) return (zh ? "单聊 #" : "Direct chat #") + shortCode(employeeId.isEmpty() ? projectId : employeeId);
        String out = (zh ? "项目 #" : "Project #") + shortCode(projectId);
        if (!nz(conversationId).isEmpty()) out += " · " + (zh ? "会话 #" : "Chat #") + shortCode(conversationId);
        else if (!nz(employeeId).isEmpty()) out += " · " + (zh ? "单聊 #" : "Direct chat #") + shortCode(employeeId);
        return out;
    }

    // ------------------------------------------------------------------ Persistence (versioned JSON record)

    static String encode(State state) {
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("v", (long) VERSION); out.put("server_id", state.serverId); out.put("cursor", state.cursor);
        out.put("retained_from", state.retainedFrom); out.put("gap", state.gap); out.put("initialized", state.initialized);
        out.put("legacy", state.legacy); out.put("catch_up", state.catchUp); out.put("next_order", state.nextOrder); out.put("touched", state.touched);
        List<Object> items = new ArrayList<>();
        for (Result item : state.items) {
            Map<String, Object> value = new LinkedHashMap<>();
            value.put("id", item.id); value.put("status", item.status); value.put("created_at", item.createdAt); value.put("task_id", item.taskId);
            value.put("project_id", item.projectId); value.put("conversation_id", item.conversationId); value.put("employee_id", item.employeeId);
            value.put("order", item.order); items.add(value);
        }
        out.put("items", items);
        out.put("unread_ids", new ArrayList<Object>(state.unread));
        out.put("ignored_ids", new ArrayList<Object>(state.ignored));
        List<Object> pending = new ArrayList<>();
        for (Action item : state.pending) {
            Map<String, Object> value = new LinkedHashMap<>();
            value.put("id", item.id); value.put("kind", item.kind); value.put("source_id", item.sourceId); value.put("task_id", item.taskId);
            value.put("run_id", item.runId); value.put("project_id", item.projectId); value.put("conversation_id", item.conversationId);
            value.put("employee_id", item.employeeId); value.put("loop_id", item.loopId); value.put("read", item.read); pending.add(value);
        }
        out.put("pending", pending);
        return Json.write(out);
    }

    /** Null for a missing, corrupt or other-version record (it is rebuilt, never guessed). */
    @SuppressWarnings("unchecked")
    static State decode(String text) {
        if (text == null || text.isEmpty()) return null;
        try {
            Object parsed = Json.parse(text);
            if (!(parsed instanceof Map)) return null;
            Map<String, Object> in = (Map<String, Object>) parsed;
            if (!Long.valueOf(VERSION).equals(in.get("v"))) return null;
            State state = new State(str(in, "server_id"));
            state.cursor = str(in, "cursor"); state.retainedFrom = str(in, "retained_from");
            state.gap = bool(in, "gap"); state.initialized = bool(in, "initialized"); state.legacy = bool(in, "legacy");
            state.catchUp = bool(in, "catch_up");
            state.nextOrder = Math.max(1, num(in, "next_order")); state.touched = num(in, "touched");
            if (!state.cursor.isEmpty() && !validCursor(state.cursor)) return null;
            for (Object value : list(in, "items")) {
                if (!(value instanceof Map)) continue;
                Map<String, Object> item = (Map<String, Object>) value;
                Result result = new Result(str(item, "id"), str(item, "status"), str(item, "created_at"), str(item, "task_id"),
                        str(item, "project_id"), str(item, "conversation_id"), str(item, "employee_id"), num(item, "order"));
                if (result.valid()) state.items.add(result);
            }
            state.items.sort((a, b) -> Long.compare(seq(b.id), seq(a.id)));
            Set<String> ids = new HashSet<>();
            for (Result item : state.items) ids.add(item.id);
            for (Object value : list(in, "unread_ids")) if (value instanceof String && ids.contains(value)) state.unread.add((String) value);
            for (Object value : list(in, "ignored_ids")) if (value instanceof String && ids.contains(value)) state.ignored.add((String) value);
            for (Object value : list(in, "pending")) {
                if (!(value instanceof Map)) continue;
                Map<String, Object> item = (Map<String, Object>) value;
                Action action = new Action(str(item, "id"), str(item, "kind"), str(item, "source_id"), str(item, "task_id"), str(item, "run_id"),
                        str(item, "project_id"), str(item, "conversation_id"), str(item, "employee_id"), str(item, "loop_id"), bool(item, "read"));
                if (action.valid()) state.pending.add(action);
            }
            return state;
        } catch (IllegalArgumentException corrupt) {
            return null;
        }
    }

    private static String str(Map<String, Object> in, String key) { Object value = in.get(key); return value instanceof String ? (String) value : ""; }
    private static boolean bool(Map<String, Object> in, String key) { return Boolean.TRUE.equals(in.get(key)); }
    private static long num(Map<String, Object> in, String key) { Object value = in.get(key); return value instanceof Long ? (Long) value : 0; }
    private static List<?> list(Map<String, Object> in, String key) { Object value = in.get(key); return value instanceof List ? (List<?>) value : Collections.emptyList(); }

    /** Minimal JSON for the record above: objects, arrays, strings, booleans, null and integers. */
    static final class Json {
        private Json() {}

        static String write(Object value) { StringBuilder out = new StringBuilder(); write(out, value); return out.toString(); }

        @SuppressWarnings("unchecked")
        private static void write(StringBuilder out, Object value) {
            if (value == null) out.append("null");
            else if (value instanceof String) quote(out, (String) value);
            else if (value instanceof Boolean || value instanceof Long || value instanceof Integer) out.append(value);
            else if (value instanceof Map) {
                out.append('{'); boolean first = true;
                for (Map.Entry<String, Object> entry : ((Map<String, Object>) value).entrySet()) {
                    if (!first) out.append(','); first = false;
                    quote(out, entry.getKey()); out.append(':'); write(out, entry.getValue());
                }
                out.append('}');
            } else if (value instanceof Collection) {
                out.append('['); boolean first = true;
                for (Object item : (Collection<Object>) value) { if (!first) out.append(','); first = false; write(out, item); }
                out.append(']');
            } else throw new IllegalArgumentException("unsupported");
        }

        private static void quote(StringBuilder out, String text) {
            out.append('"');
            for (int i = 0; i < text.length(); i++) {
                char c = text.charAt(i);
                if (c == '"' || c == '\\') out.append('\\').append(c);
                else if (c < 0x20 || c == 0x2028 || c == 0x2029) out.append(String.format(Locale.ROOT, "\\u%04x", (int) c));
                else out.append(c);
            }
            out.append('"');
        }

        static Object parse(String text) {
            Reader reader = new Reader(text);
            Object value = reader.value(0);
            reader.space();
            if (reader.at != text.length()) throw new IllegalArgumentException("trailing");
            return value;
        }

        private static final class Reader {
            final String text; int at;
            Reader(String text) { this.text = text; }

            void space() { while (at < text.length() && " \t\r\n".indexOf(text.charAt(at)) >= 0) at++; }
            char peek() { if (at >= text.length()) throw new IllegalArgumentException("end"); return text.charAt(at); }
            void expect(String word) { if (!text.startsWith(word, at)) throw new IllegalArgumentException("token"); at += word.length(); }

            Object value(int depth) {
                if (depth > 16) throw new IllegalArgumentException("depth");
                space();
                char c = peek();
                if (c == '{') {
                    at++; Map<String, Object> out = new HashMap<>(); space();
                    if (peek() == '}') { at++; return out; }
                    while (true) {
                        space(); if (peek() != '"') throw new IllegalArgumentException("key");
                        String key = string(); space(); expect(":");
                        out.put(key, value(depth + 1)); space();
                        if (peek() == ',') { at++; continue; }
                        expect("}"); return out;
                    }
                }
                if (c == '[') {
                    at++; List<Object> out = new ArrayList<>(); space();
                    if (peek() == ']') { at++; return out; }
                    while (true) {
                        out.add(value(depth + 1)); space();
                        if (peek() == ',') { at++; continue; }
                        expect("]"); return out;
                    }
                }
                if (c == '"') return string();
                if (c == 't') { expect("true"); return Boolean.TRUE; }
                if (c == 'f') { expect("false"); return Boolean.FALSE; }
                if (c == 'n') { expect("null"); return null; }
                int start = at;
                if (c == '-') at++;
                while (at < text.length() && Character.isDigit(text.charAt(at))) at++;
                if (start == at || at < text.length() && ".eE".indexOf(text.charAt(at)) >= 0) throw new IllegalArgumentException("number");
                try { return Long.parseLong(text.substring(start, at)); } catch (NumberFormatException overflow) { throw new IllegalArgumentException("number"); }
            }

            String string() {
                expect("\"");
                StringBuilder out = new StringBuilder();
                while (true) {
                    char c = peek(); at++;
                    if (c == '"') return out.toString();
                    if (c != '\\') { out.append(c); continue; }
                    char escape = peek(); at++;
                    switch (escape) {
                        case '"': case '\\': case '/': out.append(escape); break;
                        case 'b': out.append('\b'); break;
                        case 'f': out.append('\f'); break;
                        case 'n': out.append('\n'); break;
                        case 'r': out.append('\r'); break;
                        case 't': out.append('\t'); break;
                        case 'u':
                            if (at + 4 > text.length()) throw new IllegalArgumentException("escape");
                            try { out.append((char) Integer.parseInt(text.substring(at, at + 4), 16)); } catch (NumberFormatException bad) { throw new IllegalArgumentException("escape"); }
                            at += 4; break;
                        default: throw new IllegalArgumentException("escape");
                    }
                }
            }
        }
    }
}
