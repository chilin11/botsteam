package com.chi.botsteam.android;

import org.json.JSONObject;

/**
 * Live status dot of a sidebar chat row. Recent rows read {@code /api/conversations/recent?include_status=1}
 * (status: needs_attention, failed, running, idle); project conversations read
 * {@code /api/conversations?include_activity=1} (running_count / cleanup_count, with the older
 * active_count as a running hint). An older computer omits the fields: no dot, never a guess.
 */
final class ChatStatus {
    private ChatStatus() {}
    enum Kind { NONE, ATTENTION, FAILED, RUNNING, CLEANUP }

    static Kind recent(JSONObject row) {
        switch (ChatState.string(row, "status")) {
            case "needs_attention": return Kind.ATTENTION;
            case "failed": return Kind.FAILED;
            case "running": return Kind.RUNNING;
            default: return Kind.NONE;
        }
    }
    static Kind conversation(JSONObject row) {
        if (row == null) return Kind.NONE;
        if (row.has("running_count") || row.has("cleanup_count")) {
            if (row.optInt("running_count") > 0) return Kind.RUNNING;
            return row.optInt("cleanup_count") > 0 ? Kind.CLEANUP : Kind.NONE;
        }
        return row.optInt("active_count") > 0 ? Kind.RUNNING : Kind.NONE;
    }
    /** Words for the dot (content description); empty for no dot. */
    static String label(Kind kind, String attention, boolean zh) {
        switch (kind) {
            case ATTENTION:
                switch (attention == null ? "" : attention) {
                    case "permission": return zh ? "等你授权" : "Needs your approval";
                    case "question": return zh ? "等你回答" : "Needs your answer";
                    case "credential": return zh ? "等你提供凭据" : "Needs credentials";
                    case "loop_waiting": return zh ? "Loop 等你处理" : "Loop needs you";
                    default: return zh ? "需要你" : "Needs you";
                }
            case FAILED: return zh ? "失败" : "Failed";
            case RUNNING: return zh ? "运行中" : "Running";
            case CLEANUP: return zh ? "清理待核验" : "Cleanup unconfirmed";
            default: return "";
        }
    }
}
