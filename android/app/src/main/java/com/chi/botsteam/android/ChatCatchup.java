package com.chi.botsteam.android;

import org.json.JSONObject;

/** An in-memory, single-scope interval of settled events, not an unread counter.
 * The first replay after a pause closes the interval; live work never grows it.
 * No saved cursor without its corresponding transcript, no network or alerts. */
final class ChatCatchup {
    private final String scope;
    private final long after;
    private long through = -1;
    int completed, problems, reports, pending;
    private boolean counted;

    ChatCatchup(String scope, long after) { this.scope = scope; this.after = after; }
    boolean matches(String key) { return scope.equals(key); }
    void replayed(long cursor) { if (through < 0) through = cursor; }
    private boolean inside(long event) { return event > after && event <= through; }

    boolean update(ChatState state, String conversation, String bot, boolean direct) {
        if (through <= after) return false;
        if (!counted) {
            counted = true;
            for (JSONObject task : state.tasks.values()) {
                if (!state.belongs(task, conversation, bot, direct)) continue;
                ChatState.Run run = state.inspectionRun(task);
                if (run == null || !inside(run.settledOrder)) continue;
                if (run.status.equals("completed")) completed++;
                else if (run.status.equals("failed") || run.status.equals("interrupted")) problems++;
            }
            for (SteerState.Entry entry : state.steering.entries.values()) {
                if (entry.order == 0 || !state.belongs(state.tasks.get(entry.task), conversation, bot, direct)) continue;
                for (SteerState.Recipient recipient : entry.recipients.values()) {
                    String report = recipient.report(state, entry.task);
                    if (report.isEmpty() || !inside(state.runs.get(recipient.task + ":" + recipient.run).settledOrder)) continue;
                    reports++;
                    if (report.equals("pending")) pending++;
                }
            }
        }
        return completed + problems + reports > 0;
    }
}
