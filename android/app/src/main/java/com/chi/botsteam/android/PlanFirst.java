package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.List;

/**
 * 「先出方案」 on the phone (same contract as web/plan-first.js): a root turn waiting at
 * {@code awaiting_confirmation} is decided, never steered. {@code GET /api/tasks/{id}/plan}
 * reads the current draft; one decision is one {@code POST .../plan/decision} with its own
 * request ID. An older computer without the route answers 404 and the card says so.
 */
final class PlanFirst {
    private PlanFirst() {}
    static final int MAX_CHARS = 12000;
    private static final SecureRandom RANDOM = new SecureRandom();

    static boolean awaiting(JSONObject task) {
        return task != null && ChatState.string(task, "parent_id").isEmpty() && !ChatState.terminal(ChatState.string(task, "status"))
                && ("awaiting_confirmation".equals(ChatState.string(task, "phase")) || "awaiting_confirmation".equals(ChatState.string(task, "plan_state")));
    }

    static final class Row {
        final String key, title, employee, acceptance;
        final boolean readOnly;
        Row(String key, String title, String employee, String acceptance, boolean readOnly) {
            this.key = key; this.title = title; this.employee = employee; this.acceptance = acceptance; this.readOnly = readOnly;
        }
    }
    static final class Draft {
        final String root, id, digest, state, summary;
        final int revision;
        final List<Row> rows = new ArrayList<>();
        final List<String> actions = new ArrayList<>();
        Draft(String root, String id, int revision, String digest, String state, String summary) {
            this.root = root; this.id = id; this.revision = revision; this.digest = digest; this.state = state; this.summary = summary;
        }
        boolean allows(String action) { return actions.contains(action); }
        /** Comments are keyed to plan rows; an overall note goes to the first row (as the desktop does). */
        String firstKey() { for (Row row : rows) if (!row.key.isEmpty()) return row.key; return ""; }
    }

    /**
     * The draft of exactly this root, or null for a malformed or foreign answer. A draft still being written
     * ({@code drafting}) has no digest yet; only one waiting for confirmation must carry it.
     */
    static Draft parse(String root, JSONObject value) {
        if (value == null || !root.equals(ChatState.string(value, "root_task_id")) || ChatState.string(value, "draft_id").isEmpty()
                || value.optInt("revision", 0) < 1) return null;
        if ("awaiting_confirmation".equals(ChatState.string(value, "state")) && ChatState.string(value, "plan_digest").isEmpty()) return null;
        JSONObject plan = value.optJSONObject("plan");
        Draft draft = new Draft(root, ChatState.string(value, "draft_id"), value.optInt("revision"), ChatState.string(value, "plan_digest"),
                ChatState.string(value, "state"), ChatState.string(plan, "summary"));
        JSONArray tasks = plan == null ? null : plan.optJSONArray("tasks");
        for (int i = 0; tasks != null && i < tasks.length() && i < 64; i++) {
            JSONObject work = tasks.optJSONObject(i); if (work == null) continue;
            draft.rows.add(new Row(ChatState.string(work, "key"), ChatState.string(work, "title"), ChatState.string(work, "assigned_employee_id"),
                    ChatState.string(work, "acceptance"), work.optBoolean("read_only")));
        }
        JSONArray actions = value.optJSONArray("allowed_actions");
        for (int i = 0; actions != null && i < actions.length(); i++) {
            String action = actions.optString(i, "");
            if ((action.equals("approve") || action.equals("revise") || action.equals("cancel")) && !draft.actions.contains(action)) draft.actions.add(action);
        }
        return draft;
    }

    /** A decision whose answer was lost: nothing is re-sent until its receipt (or a newer plan) settles it. */
    static final class Lock {
        final String requestId, action, draftId;
        final int revision;
        Lock(String requestId, String action, String draftId, int revision) { this.requestId = requestId; this.action = action; this.draftId = draftId; this.revision = revision; }
    }
    static String decided(String action) {
        switch (action) { case "approve": return "approved"; case "cancel": return "cancelled"; case "revise": return "superseded"; default: return ""; }
    }
    /** The receipt is this request's: same root, request, revision and action, in the state that action produces. */
    static boolean validReceipt(JSONObject data, String root, Lock lock) {
        if (data == null || lock == null || !lock.requestId.equals(ChatState.string(data, "request_id")) || !root.equals(ChatState.string(data, "root_task_id"))
                || !lock.action.equals(ChatState.string(data, "action")) || decided(lock.action).isEmpty()) return false;
        if (!(data.opt("revision") instanceof Number) || data.optInt("revision") != lock.revision || !decided(lock.action).equals(ChatState.string(data, "state"))) return false;
        int next = data.optInt("next_revision", 0);
        return lock.action.equals("revise") ? next == lock.revision + 1 : next == 0;
    }
    /** A newer read proves the locked draft can no longer be decided: it moved on, or that draft is closed. */
    static boolean closed(Draft latest, Lock lock) {
        if (latest == null || lock == null) return false;
        if (latest.revision > lock.revision && !latest.id.equals(lock.draftId)) return true;
        return latest.id.equals(lock.draftId) && !latest.state.equals("awaiting_confirmation") && !latest.state.equals("drafting");
    }
    /** Error answers that prove nothing ran (the same table as the desktop). */
    static boolean definite(int status, String code) {
        switch (code == null ? "" : code) {
            case "invalid_plan_decision": return status == 400;
            case "csrf_required": return status == 403;
            case "plan_stale": case "plan_revision_conflict": case "plan_request_conflict": case "plan_busy": case "plan_first_readonly_unavailable": return status == 409;
            default: return false;
        }
    }
    /**
     * The code of a decision POST failure that proves nothing ran, or null when the outcome is unknown
     * (lock the card). Every 403 is a rejection before the decision: the phone never reads a 403 body
     * and the computer's remote-access CSRF answer carries no code, so it maps to csrf_required.
     */
    static String rejected(int status, String code) {
        if (status == 403) return "csrf_required";
        return definite(status, code) ? code : null;
    }

    /** The two read-only lookups of a verification; never the decision itself. */
    interface Reads {
        JSONObject receipt() throws java.io.IOException;
        JSONObject plan() throws java.io.IOException;
    }
    /** Outcome of a verification: this request's receipt, or the latest plan and whether it proves the request moot. */
    static final class Check {
        final JSONObject receipt; final Draft latest; final boolean moved;
        Check(JSONObject receipt, Draft latest, boolean moved) { this.receipt = receipt; this.latest = latest; this.moved = moved; }
    }
    private static boolean noReceipt(ApiClient.Failure failure) {
        return failure.status == 404 && "plan_decision_not_found".equals(code(failure.body));
    }
    /**
     * GET only, as web/plan-first.js verify(): the receipt; when there is none yet, the latest plan; and
     * when that plan shows the locked revision closed, the receipt once more, since the decision may have
     * committed between the two reads. Only a second miss means another action handled the plan.
     */
    static Check verify(String root, Lock lock, Reads reads) throws java.io.IOException {
        try { return new Check(reads.receipt(), null, false); }
        catch (ApiClient.Failure failure) { if (!noReceipt(failure)) throw failure; }
        Draft latest = parse(root, reads.plan());
        if (!closed(latest, lock)) return new Check(null, latest, false);
        try { return new Check(reads.receipt(), latest, false); }
        catch (ApiClient.Failure failure) { if (!noReceipt(failure)) throw failure; }
        return new Check(null, latest, true);
    }
    static String code(String body) {
        if (body == null || body.isEmpty()) return "";
        try { return new JSONObject(body).optString("code", ""); } catch (org.json.JSONException ignored) { return ""; }
    }
    static String reason(String code, boolean zh) {
        switch (code == null ? "" : code) {
            case "plan_stale": return zh ? "方案依据的成员、模型或依赖已变化，没有执行；请让协调员重出方案或取消。" : "Members, models or dependencies behind this plan changed; nothing ran. Ask for a revised plan or cancel.";
            case "plan_revision_conflict": return zh ? "方案已更新或已被处理，没有执行；已刷新为最新状态。" : "The plan was updated or already handled; nothing ran. Refreshed to the latest state.";
            case "plan_request_conflict": return zh ? "请求编号冲突，没有执行；请刷新核实。" : "Request ID conflict; nothing ran. Refresh to check.";
            case "plan_busy": return zh ? "项目正在停止或服务正在关闭，没有执行；稍后再试。" : "The project is stopping or the service is closing; nothing ran. Try again later.";
            case "plan_first_readonly_unavailable": return zh ? "协调员未开启「规划」能力，无法先出方案。" : "The coordinator lacks the Planning capability; plan-first is unavailable.";
            case "invalid_plan_decision": return zh ? "请求无效（批注为空或超过 12000 字，或方案已变化），没有执行。" : "Invalid request (empty or over-long comment, or the plan changed); nothing ran.";
            case "csrf_required": return zh ? "登录校验已失效，没有执行；请重新登录后再试。" : "The session check expired and nothing ran; sign in again and retry.";
            case "plan_decision_not_found": return zh ? "尚未找到这次操作的回执，方案仍待确认；请求可能仍在处理中，不会重发。稍后可再次核实，或停止本轮来放弃。" : "No receipt for this decision yet; it may still be processing and nothing is re-sent. Check again later, or stop the turn to give up.";
            default: return zh ? "操作结果未确认，不会自动重发；请核实结果。" : "Operation result unknown; nothing is re-sent. Check the result.";
        }
    }

    static String requestId() {
        byte[] bytes = new byte[16]; RANDOM.nextBytes(bytes);
        StringBuilder out = new StringBuilder(32); for (byte b : bytes) out.append(String.format("%02x", b & 0xff));
        return out.toString();
    }
    /** The decision body, or null when it cannot be sent as asked (revise needs a non-empty, bounded note and a keyed row). */
    static JSONObject decision(Draft draft, String action, String note, String requestId) {
        if (draft == null || !draft.allows(action) || !draft.state.equals("awaiting_confirmation") || draft.digest.isEmpty()) return null;
        try {
            JSONObject body = new JSONObject().put("request_id", requestId).put("draft_id", draft.id).put("revision", draft.revision)
                    .put("plan_digest", draft.digest).put("action", action);
            if (action.equals("approve") && draft.rows.isEmpty()) return null;
            if (action.equals("revise")) {
                String text = note == null ? "" : note.trim(), key = draft.firstKey();
                if (text.isEmpty() || key.isEmpty() || text.codePointCount(0, text.length()) > MAX_CHARS) return null;
                body.put("comments", new JSONArray().put(new JSONObject().put("key", key).put("text", text)));
            }
            return body;
        } catch (org.json.JSONException impossible) { return null; }
    }
}
