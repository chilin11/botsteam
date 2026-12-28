package com.chi.botsteam.android;

import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.Assert.*;

public class RecentScopeTest {
    private static boolean thread(String owner, String chat, String chatProject, boolean archived) throws Exception {
        return RecentScope.matchesTarget("p", "c", "", false, owner, "", chat, chatProject, "", archived);
    }
    @Test public void rejectsMissingAndAmbiguousKeys() throws Exception {
        assertTrue(RecentScope.valid("p", "thread", "", "project"));
        assertTrue(RecentScope.valid("p", "", "bot", "direct"));
        assertFalse(RecentScope.valid("p", "thread", "bot", "direct"));
        assertFalse(RecentScope.valid("p", "", "", "project"));
        assertFalse(RecentScope.valid("", "thread", "", "project"));
        assertFalse(RecentScope.valid("p", "thread", "", "unknown"));
    }
    @Test public void forkedThreadsCarryTheirBotAndStayListed() throws Exception {
        assertTrue(RecentScope.valid("p", "thread", "bot", "project"));
        assertTrue(RecentScope.matchesTarget("p", "c", "bot", false, "p", "", "c", "p", "bot", false));
        assertTrue("an older computer omits the fork's Bot", RecentScope.matchesTarget("p", "c", "bot", false, "p", "", "c", "p", "", false));
        assertFalse(RecentScope.matchesTarget("p", "c", "bot", false, "p", "", "c", "p", "other", false));
    }
    @Test public void projectAndChatMustBothMatchRegardlessOfTitle() throws Exception {
        assertTrue(thread("p", "c", "p", false));
        assertFalse(thread("q", "c", "p", false));
        assertFalse(thread("p", "c", "q", false));
        assertFalse(thread("p", "same-title-different-id", "p", false));
        assertFalse(thread("p", "c", "p", true));
    }
    @Test public void directChatsUseTheirOwnBotAndProject() throws Exception {
        assertTrue(RecentScope.matchesTarget("direct_x", "", "b", true, "direct_x", "b", "", "", "", false));
        assertFalse(RecentScope.matchesTarget("direct_x", "", "b", true, "direct_x", "other", "", "", "", false));
        assertTrue(RecentScope.matchesTarget("p", "", "b", true, "p", "other", "", "", "", false));
    }

    private static JSONObject row(String project, String chat, String employee, String channel) throws Exception {
        return new JSONObject().put("project_id", project).put("project_name", "Name").put("conversation_id", chat)
                .put("employee_id", employee).put("title", "Title").put("channel", channel).put("loop_id", "");
    }
    @Test public void opensFromTheRowAloneAndKeepsTheForksBot() throws Exception {
        RecentScope.Entry fork = new RecentScope.Entry(row("direct_x", "c", "bot", "project"), null, null);
        assertFalse(fork.solo);
        assertEquals("bot", ChatState.string(fork.conversation, "fork_employee_id"));
        assertEquals("Title", ChatState.string(fork.conversation, "title"));
        assertEquals("direct_x", ChatState.string(fork.project, "id"));
        RecentScope.Entry solo = new RecentScope.Entry(row("direct_x", "", "bot", "direct"), null, null);
        assertTrue(solo.solo); assertNull(solo.conversation);
        JSONObject known = new JSONObject().put("id", "p");
        assertSame(known, new RecentScope.Entry(row("p", "c", "", "project"), known, null).project);
    }
    @Test public void confirmationReadsBothOwnersAndRejectsAMovedChat() throws Exception {
        List<String> paths = new ArrayList<>();
        JSONObject project = new JSONObject().put("id", "p"), chat = new JSONObject().put("id", "c").put("project_id", "p");
        RecentScope.Entry entry = new RecentScope.Entry(row("p", "c", "", "project"), null, null);
        JSONObject[] confirmed = entry.read(path -> { paths.add(path); return path.startsWith("/api/history/") ? project : chat; });
        assertSame(project, confirmed[0]); assertSame(chat, confirmed[1]);
        assertEquals(List.of("/api/history/projects/p", "/api/conversations/c?project_id=p"), paths);
        chat.put("archived", true);
        try { entry.read(path -> path.startsWith("/api/history/") ? project : chat); fail("archived chat accepted"); }
        catch (IllegalStateException stale) { assertTrue(RecentScope.Entry.gone(stale)); }
        assertTrue(RecentScope.Entry.gone(new ApiClient.Failure(404, "gone")));
        assertFalse("a network failure is tried again", RecentScope.Entry.gone(new ApiClient.Failure(0, "down", "", true)));
    }
    @Test public void onlyVisibleDifferencesReopenTheChat() throws Exception {
        JSONObject project = new JSONObject().put("id", "p").put("name", "P").put("mode", "leader").put("root_path", "/p");
        JSONObject chat = new JSONObject().put("id", "c").put("title", "T");
        assertTrue(RecentScope.Entry.sameView(project, chat, new JSONObject(project.toString()).put("updated_at", "now"), new JSONObject(chat.toString()).put("turn_count", 3)));
        assertFalse(RecentScope.Entry.sameView(project, chat, project, new JSONObject(chat.toString()).put("loop_id", "loop")));
        assertFalse(RecentScope.Entry.sameView(project, chat, project, new JSONObject(chat.toString()).put("fork_employee_id", "bot")));
        assertFalse(RecentScope.Entry.sameView(new JSONObject().put("id", "p").put("name", "P"), chat, project, chat));
        assertTrue("a direct chat shows only its folder", RecentScope.Entry.sameView(new JSONObject().put("id", "direct_x"), null, new JSONObject().put("id", "direct_x").put("name", "N"), null));
    }
}
