package com.chi.botsteam.android;

import java.util.function.UnaryOperator;

/** Words for what a task or one of its Runs is doing. The computer reports the phase; nothing is inferred. */
final class ChatPhase {
    private ChatPhase() {}

    /** clock turns an ISO time into the phone's short local time; empty when there is nothing to say. */
    static String label(String phase, String status, ChatState.Run run, UnaryOperator<String> clock, boolean zh) {
        switch (phase) {
            case "waiting_children": return zh ? "等待成员交付" : "Waiting for members";
            case "resting": return zh ? "休息中 · 等待下次检查" : "Resting · awaiting next check";
            case "run_slot_queue": return zh ? "排队等待执行位" : "Queued for a run slot";
            case "cleanup_unknown": return zh ? "远端清理未确认，请在电脑上核验" : "Remote cleanup unconfirmed; check on the computer";
            case "waiting_cleanup": return zh ? "正在等待清理完成" : "Waiting for cleanup";
            case "saving_attachments": return zh ? "正在把附件保存到工程" : "Saving attachments to the project";
            case "compacting": return zh ? "正在压缩上下文，完成后自动继续" : "Compacting context; continues automatically";
            case "waiting_input": case "waiting_question": case "question": return zh ? "等待你的回答" : "Waiting for your answer";
            case "waiting_approval": return zh ? "等待授权" : "Waiting for approval";
            case "awaiting_confirmation": return zh ? "方案待你确认" : "Plan waiting for your approval";
            case ChatState.QUOTA_PHASE: {
                LoopViews.QuotaWait wait = run == null ? null : run.resetWait;
                return LoopViews.quotaLabel(wait, wait == null ? "" : clock.apply(wait.at.toString()), zh);
            }
            default: return ChatState.startupLabel(run, zh, status.equals("pending") ? (zh ? "等待执行" : "Queued") : "");
        }
    }
    /** What is not up to date about a chat on screen; empty when the connection state says enough. */
    static String sync(ChatState chat, boolean streaming, boolean zh) {
        if (chat.gone()) return zh ? "会话已不在电脑上" : "Chat no longer on the computer";
        if (chat.sync != null && chat.sync.restored()) return zh ? "正在同步 · 先显示本机副本" : "Syncing · Showing this phone’s copy";
        if (chat.summaryOnly) return zh ? "内容过大 · 仅显示摘要" : "Too large · Summaries only";
        if (chat.sync != null && chat.loaded && !chat.replayComplete && streaming) return zh ? "正在连接实时更新…" : "Connecting live updates…";
        return chat.loaded && !chat.replayed && streaming ? zh ? "正在补全正文…" : "Filling in full replies…" : "";
    }
    static String status(String status, boolean zh) {
        switch (status) {
            case "completed": return zh ? "已完成" : "Completed";
            case "failed": return zh ? "执行失败" : "Failed";
            case "cancelled": case "interrupted": return zh ? "已停止 · 未完成内容" : "Stopped · Work in progress";
            case "pending": return zh ? "等待执行" : "Queued";
            default: return zh ? "执行中" : "Running";
        }
    }
}
