package com.chi.botsteam.android;

import org.json.JSONObject;

/**
 * Exactly one chat, as the computer names it: a project conversation (forks and Loop chats
 * included) or one Bot's direct chat. There is no wider value: a chat that cannot be named has no scope.
 */
final class ChatScope {
    static final String PROJECT = "project", DIRECT = "direct";
    final String project, channel, conversation, employee;

    private ChatScope(String project, String channel, String conversation, String employee) {
        this.project = project; this.channel = channel; this.conversation = conversation; this.employee = employee;
    }
    /** A conversation, or with directBot set that Bot's direct chat; null when neither is named properly. */
    static ChatScope of(String project, String conversation, String directBot) {
        boolean direct = directBot != null && !directBot.isEmpty();
        if (!named(project) || !named(direct ? directBot : conversation)) return null;
        return direct ? new ChatScope(project, DIRECT, "", directBot) : new ChatScope(project, PROJECT, conversation, "");
    }
    private static boolean named(String value) { return value != null && !value.isEmpty() && value.length() <= 512 && value.trim().equals(value); }

    boolean direct() { return channel.equals(DIRECT); }
    boolean matches(JSONObject key) {
        return project.equals(ChatState.string(key, "project_id")) && channel.equals(ChatState.string(key, "channel"))
                && conversation.equals(ChatState.string(key, "conversation_id")) && employee.equals(ChatState.string(key, "direct_employee_id"));
    }
    /** The part every /api/mobile request shares. */
    String query() {
        return "v=" + MobileSyncProtocol.VERSION + "&project_id=" + TaskPage.encode(project) + "&channel=" + channel + "&conversation_id=" + TaskPage.encode(conversation)
                + (direct() ? "&direct_employee_id=" + TaskPage.encode(employee) : "");
    }
    /** The same chat on the older bounded task list, which carries no transcript. */
    String taskQuery(String anchor, String id, int count) {
        return "project_id=" + TaskPage.encode(project) + "&conversation_id=" + TaskPage.encode(conversation) + (direct() ? "&direct_employee_id=" + TaskPage.encode(employee) : "")
                + "&tail_roots=" + count + (anchor.isEmpty() ? "" : "&" + anchor + "=" + TaskPage.encode(id));
    }
    @Override public boolean equals(Object other) {
        return other instanceof ChatScope && ((ChatScope) other).query().equals(query());
    }
    @Override public int hashCode() { return query().hashCode(); }
}
