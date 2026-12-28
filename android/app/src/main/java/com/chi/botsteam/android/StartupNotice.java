package com.chi.botsteam.android;

import org.json.JSONObject;

/** Fixed task-level diagnostics, never provider responses, raw summaries or workspace paths. */
enum StartupNotice {
    PROJECT_READ("project", "read_failed", "无法读取项目配置。", "Could not load the project settings."),
    PROJECT_MISSING("project", "not_found", "找不到此项目。", "Project not found."),
    MEMBER_READ("member", "read_failed", "无法读取所选成员的配置。", "Could not load the assigned member’s settings."),
    MEMBER_MISSING("member", "not_found", "找不到所选成员。", "Assigned member not found."),
    MEMBER_DISABLED("member", "disabled", "所选成员已停用。", "The assigned member is disabled."),
    MODEL_RESOLVE("model", "resolve_failed", "无法读取此任务的模型配置。", "Could not load this task’s model settings."),
    MODEL_MISSING("model", "not_configured", "成员尚未配置模型，请在设置中选择模型。", "No model is configured for this member. Select one in Settings."),
    WORKSPACE_TARGET("workspace", "target_check_failed", "未能确认任务的工作区，请检查所选工作区。", "Could not verify the task’s workspace. Check the selected workspace."),
    WORKSPACE_PREPARE("workspace", "prepare_failed", "无法准备任务的工作目录。", "Could not prepare the task’s working directory."),
    SSH_OFFLINE("workspace", "ssh_offline", "远端工作区未连接，请重新连接 SSH。", "Remote workspace is offline. Reconnect SSH."),
    SESSION_HANDOVER("session", "handover_failed", "无法核验此前的对话历史，请新建对话，以免丢失上下文。", "Could not verify the previous conversation history. Start a new conversation to avoid losing context."),
    SESSION_BUSY("session", "busy", "对话正忙，请等待清理完成后重试。", "The conversation is busy. Wait for cleanup to finish, then retry."),
    RUNTIME_CHECK("runtime", "check_failed", "运行环境检查未通过，请检查所选 Bot 和工作区。", "Runtime checks failed. Check the selected Bot and workspace."),
    PROMPT_PREPARE("prompt", "prepare_failed", "无法准备任务提示词，请检查对话输入后重试。", "Could not prepare the task prompt. Check the conversation inputs and retry."),
    UNKNOWN("unknown", "unknown", "原因未知。", "Cause unknown.");

    final String stage, reason, zh, en;
    StartupNotice(String stage, String reason, String zh, String en) {
        this.stage = stage; this.reason = reason; this.zh = zh; this.en = en;
    }
    static StartupNotice from(JSONObject value) {
        if (value == null) return null; // Old server or a different kind of terminal failure.
        for (StartupNotice cause : values())
            if (cause.stage.equals(value.opt("stage")) && cause.reason.equals(value.opt("reason"))) return cause;
        return UNKNOWN;
    }
    String text(boolean chinese) { return chinese ? "任务未启动：" + zh : "Task did not start: " + en; }
}
