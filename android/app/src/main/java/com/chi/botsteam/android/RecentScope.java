package com.chi.botsteam.android;

/** Navigation keys are server IDs, never the row title, position or current project. */
final class RecentScope {
    private RecentScope() {}
    static boolean valid(String pid, String cid, String employee, String channel) {
        if (pid.isEmpty()) return false;
        if ("direct".equals(channel)) return cid.isEmpty() && !employee.isEmpty();
        return "project".equals(channel) && !cid.isEmpty() && employee.isEmpty();
    }
    static boolean matchesTarget(String pid, String cid, String employee, boolean solo, String owner,
                                 String defaultBot, String chat, String chatProject, boolean archived) {
        if (!pid.equals(owner)) return false;
        if (solo) return cid.isEmpty() && !employee.isEmpty() && (!pid.startsWith("direct_") || employee.equals(defaultBot));
        return !cid.isEmpty() && cid.equals(chat) && pid.equals(chatProject) && !archived;
    }
}
