package com.chi.botsteam.android;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.IOException;

/** Navigation keys are server IDs, never the row title, position or current project. */
final class RecentScope {
    private RecentScope() {}
    /** A project row's employee is the owner of a forked single-Bot thread; ordinary threads have none. */
    static boolean valid(String pid, String cid, String employee, String channel) {
        if (pid.isEmpty()) return false;
        if ("direct".equals(channel)) return cid.isEmpty() && !employee.isEmpty();
        return "project".equals(channel) && !cid.isEmpty();
    }
    static boolean matchesTarget(String pid, String cid, String employee, boolean solo, String owner,
                                 String defaultBot, String chat, String chatProject, String forkBot, boolean archived) {
        if (!pid.equals(owner)) return false;
        if (solo) return cid.isEmpty() && !employee.isEmpty() && (!pid.startsWith("direct_") || employee.equals(defaultBot));
        return !cid.isEmpty() && cid.equals(chat) && pid.equals(chatProject) && !archived
                && (employee.isEmpty() || forkBot.isEmpty() || employee.equals(forkBot));
    }

    interface Source { JSONObject get(String path) throws IOException; }

    /**
     * A chat opened straight from its row. The row's own fields stand in for the project and the
     * conversation until the computer confirms both; nothing may be sent before that.
     */
    static final class Entry {
        final String pid, cid, employee;
        final boolean solo;
        final JSONObject project, conversation;
        boolean reading, failed;

        /** knownProject/knownChat: the full objects this phone already holds, or null. */
        Entry(JSONObject row, JSONObject knownProject, JSONObject knownChat) {
            pid = ChatState.string(row, "project_id"); cid = ChatState.string(row, "conversation_id"); employee = ChatState.string(row, "employee_id");
            solo = "direct".equals(ChatState.string(row, "channel"));
            try {
                project = knownProject != null ? knownProject : new JSONObject().put("id", pid).put("name", ChatState.string(row, "project_name"))
                        .put("default_employee_id", employee);
                conversation = solo ? null : knownChat != null ? knownChat : new JSONObject().put("id", cid).put("project_id", pid)
                        .put("title", ChatState.string(row, "title")).put("loop_id", ChatState.string(row, "loop_id")).put("fork_employee_id", employee);
            } catch (JSONException impossible) { throw new IllegalArgumentException(impossible); }
        }
        /** {project, conversation or null} as the computer has them now; IllegalStateException when the row is out of date. */
        JSONObject[] read(Source source) throws IOException {
            JSONObject owner = source.get("/api/history/projects/" + encode(pid));
            JSONObject chat = solo ? null : source.get("/api/conversations/" + encode(cid) + "?project_id=" + encode(pid));
            if (!matchesTarget(pid, cid, employee, solo, ChatState.string(owner, "id"), ChatState.string(owner, "default_employee_id"),
                    ChatState.string(chat, "id"), ChatState.string(chat, "project_id"), ChatState.string(chat, "fork_employee_id"),
                    chat != null && chat.optBoolean("archived"))) throw new IllegalStateException("stale chat");
            return new JSONObject[]{owner, chat};
        }
        static boolean gone(Exception error) {
            return error instanceof IllegalStateException || error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 404;
        }
        /** Whether the confirmed objects put something else on screen than the ones it was opened with. */
        static boolean sameView(JSONObject project, JSONObject chat, JSONObject confirmedProject, JSONObject confirmedChat) {
            return view(project, chat).equals(view(confirmedProject, confirmedChat));
        }
        private static String view(JSONObject project, JSONObject chat) {
            StringBuilder out = new StringBuilder(SshState.workRoot(project));
            if (chat == null) return out.toString();
            String fork = ChatState.string(chat, "fork_employee_id");
            for (String value : new String[]{ChatState.string(project, "name"), ChatState.string(chat, "title"), ChatState.string(chat, "loop_id"), fork,
                    fork.isEmpty() ? ChatState.string(project, "mode") : "", fork.isEmpty() ? ChatState.string(project, "leader_employee_id") : "",
                    fork.isEmpty() ? ChatState.string(project, "default_employee_id") : ""}) out.append('\n').append(value);
            return out.toString();
        }
        private static String encode(String value) {
            try { return java.net.URLEncoder.encode(value, "UTF-8"); } catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
        }
    }
}
