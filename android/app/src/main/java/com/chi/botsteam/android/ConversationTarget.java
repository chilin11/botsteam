package com.chi.botsteam.android;

/**
 * A project conversation's default send target, as the desktop app picks it
 * (web/app.js conversationTarget): the newest root round decides. A single-Bot
 * (direct-mode) round keeps that Bot; any other round means Team. With no root
 * round known yet there is no default, so the caller never guesses Team for a
 * thread whose history has not loaded. Pure Java so it is JVM-testable.
 */
final class ConversationTarget {
    static final String TEAM = "team";

    /** One task row as the phone receives it from /api/tasks. */
    static final class Round {
        final String parentId, channel, conversationId, createdAt, mode, employee;
        Round(String parentId, String channel, String conversationId, String createdAt, String mode, String employee) {
            this.parentId = nz(parentId); this.channel = nz(channel); this.conversationId = nz(conversationId);
            this.createdAt = nz(createdAt); this.mode = nz(mode); this.employee = nz(employee);
        }
    }

    private ConversationTarget() {}

    static boolean stillSelected(String anchor, String latest, boolean draft) {
        return draft || anchor == null || latest.isEmpty() || anchor.equals(latest);
    }

    static String continuation(String original, String choice, boolean direct, String fork) {
        if (direct || !fork.isEmpty() || choice == null || choice.isEmpty() || TEAM.equals(choice)) return original;
        return choice;
    }

    /** @return the Bot ID, {@link #TEAM}, or null when the conversation has no known root round. */
    static String latest(Iterable<Round> rounds, String conversation) {
        Round latest = null;
        for (Round round : rounds) {
            if (!round.parentId.isEmpty() || "direct".equals(round.channel)) continue; // members and direct-channel chats
            if (!nz(conversation).isEmpty() && !conversation.equals(round.conversationId)) continue;
            // RFC 3339 timestamps from one host order lexically; on a tie the later row wins.
            if (latest == null || round.createdAt.compareTo(latest.createdAt) >= 0) latest = round;
        }
        if (latest == null) return null;
        return "direct".equals(latest.mode) && !latest.employee.isEmpty() ? latest.employee : TEAM;
    }

    private static String nz(String value) { return value == null ? "" : value; }
}
