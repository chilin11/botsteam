package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.Arrays;
import java.util.Collections;
import java.util.List;

import static org.junit.Assert.*;

public final class TaskPageTest {
    private static JSONObject root(int n) throws Exception {
        return new JSONObject().put("id", "r" + n).put("project_id", "p").put("conversation_id", "c").put("status", "completed")
                .put("created_at", String.format("2026-01-01T00:%02d:%02dZ", n / 60, n % 60));
    }
    /** Turns first..last (1-based) of a chat with total turns, as the server pages them. */
    private static JSONObject page(int first, int last, int total, String... active) throws Exception {
        JSONArray tasks = new JSONArray();
        for (int n = first; n <= last; n++) tasks.put(root(n));
        return new JSONObject().put("tasks", tasks)
                .put("page", new JSONObject().put("first_root_id", "r" + first).put("last_root_id", "r" + last).put("first_ordinal", first)
                        .put("root_count", last - first + 1).put("has_before", first > 1).put("has_after", last < total))
                .put("scope", new JSONObject().put("latest_root_id", "r" + total).put("total_roots", total).put("has_team_history", false)
                        .put("active_task_ids", new JSONArray(Arrays.asList(active))).put("cleanup_task_ids", new JSONArray()));
    }

    @Test public void queriesCoverConversationsDirectChatsAndAnchors() {
        assertEquals("project_id=p%201&conversation_id=c&tail_roots=20", TaskPage.query("p 1", "c", "", false, "", "", TaskPage.PAGE));
        assertEquals("project_id=direct_x&conversation_id=&direct_employee_id=bot&tail_roots=1&around_task_id=t%2F1",
                TaskPage.query("direct_x", "", "bot", true, TaskPage.AROUND_TASK, "t/1", 1));
        assertEquals("project_id=p&conversation_id=c&tail_roots=100&before_root_id=r5", TaskPage.query("p", "c", "", false, TaskPage.BEFORE, "r5", 500));
        assertNull("a project-wide view is read in full", TaskPage.query("p", "", "", false, "", "", 20));
        assertNull("a direct page needs a directoryless direct project", TaskPage.query("p", "", "bot", true, "", "", 20));
        assertNull("unknown anchors are refused", TaskPage.query("p", "c", "", false, "since", "r1", 20));
        assertNull("an anchor needs an ID", TaskPage.query("p", "c", "", false, TaskPage.AFTER, "", 20));
    }

    @Test public void onlyBoundedAnswersAreTreatedAsPages() throws Exception {
        assertTrue(TaskPage.isPage(page(131, 150, 150)));
        assertFalse("an older computer's full list", TaskPage.isPage(new JSONArray()));
        assertFalse(TaskPage.isPage(new JSONObject().put("tasks", new JSONArray())));
    }

    @Test public void tailThenEarlierKeepsAbsoluteNumbersAndCountsWhatIsLeft() throws Exception {
        TaskPage window = new TaskPage();
        window.apply(page(131, 150, 150));
        assertEquals(130, window.before()); assertEquals("r131", window.firstRoot()); assertEquals(150, window.ordinal("r150"));
        assertEquals(20, window.list().length());
        window.apply(page(111, 130, 150));
        assertEquals(110, window.before()); assertEquals(40, window.list().length()); assertEquals(111, window.ordinal("r111"));
        assertNull("contiguous turns have no gap", window.gapBefore("r131"));
        assertTrue(window.gaps().isEmpty());
    }

    @Test public void farJumpLeavesAGapThatCanBeFilledFromItsStart() throws Exception {
        TaskPage window = new TaskPage();
        window.apply(page(131, 150, 150));
        window.apply(page(10, 20, 150));
        assertEquals(9, window.before());
        assertArrayEquals(new int[]{110, 20}, window.gapBefore("r131"));
        assertEquals("r20", window.rootAt(20));
        assertEquals(1, window.gaps().size()); assertArrayEquals(new int[]{21, 130}, window.gaps().get(0));
    }

    @Test public void activeWorkOutsideTheTailIsReadAndRewrittenHistoryStartsOver() throws Exception {
        TaskPage window = new TaskPage();
        List<String> fresh = window.apply(page(131, 150, 150, "r40", "r140"));
        assertEquals("only work outside the tail needs its own read", Collections.singletonList("r40"), window.needs(fresh));
        // A turn held as running from an earlier read is re-read once it is no longer reported active.
        JSONObject running = page(40, 40, 150); running.getJSONArray("tasks").getJSONObject(0).put("status", "running");
        window.apply(running);
        assertEquals(Collections.singletonList("r40"), window.needs(window.apply(page(131, 150, 150))));
        // The same turn at another ordinal means history changed under us (a turn was deleted): keep only the new page.
        JSONObject shifted = page(131, 150, 150);
        shifted.getJSONObject("page").put("first_ordinal", 130); shifted.getJSONObject("scope").put("total_roots", 149);
        window.apply(shifted);
        assertEquals(20, window.list().length()); assertEquals(130, window.ordinal("r131")); assertEquals(0, window.ordinal("r40"));
        // A shorter history drops turns beyond its end.
        window.apply(page(2, 3, 3));
        assertEquals(2, window.list().length()); assertEquals(1, window.before()); assertEquals(0, window.ordinal("r150"));
    }

    @Test public void copyIsIndependent() throws Exception {
        TaskPage window = new TaskPage(); window.apply(page(131, 150, 150));
        TaskPage probe = window.copy(); probe.apply(page(100, 110, 150));
        assertEquals(130, window.before()); assertEquals(99, probe.before());
        window.clear(); assertEquals(0, window.list().length()); assertEquals("idle", window.earlier);
    }

    @Test public void chatStateUsesTheWindowOrTheFullList() throws Exception {
        ChatState chat = new ChatState("p", "c", new ChatState.ProjectData());
        chat.pages(Collections.singletonList(page(131, 150, 150)));
        assertTrue(chat.paged); assertEquals(20, chat.tasks.size()); assertEquals(131, chat.turnNumber("r131"));
        JSONArray full = new JSONArray(); for (int n = 1; n <= 3; n++) full.put(root(n));
        chat.legacy(full);
        assertFalse(chat.paged); assertEquals(3, chat.tasks.size()); assertEquals(0, chat.turnNumber("r1"));
    }

    @Test public void sameSecondStampsSortByInstantNotText() throws Exception {
        // Go drops trailing fractional zeros: as text "…:00.05Z" < "…:00.1Z" < "…:00Z", which is backwards.
        JSONObject whole = root(1).put("id", "a").put("created_at", "2026-11-02T10:00:00Z");
        JSONObject tenth = root(2).put("id", "b").put("created_at", "2026-11-02T10:00:00.1Z");
        JSONObject twentieth = root(3).put("id", "c").put("created_at", "2026-11-02T10:00:00.05Z");
        List<JSONObject> order = new java.util.ArrayList<>(Arrays.asList(tenth, whole, twentieth));
        order.sort(TaskPage.ORDER);
        assertEquals(Arrays.asList(whole, twentieth, tenth), order);
        assertTrue("offsets compare as instants", TaskPage.ORDER.compare(root(4).put("created_at", "2026-11-02T18:00:00.5+08:00"), whole) > 0);
        assertTrue("unparsable stamps fall back to text", TaskPage.ORDER.compare(root(5).put("created_at", "later"), root(6).put("created_at", "earlier")) > 0);

        JSONArray tasks = new JSONArray().put(tenth).put(whole).put(twentieth);
        JSONObject page = new JSONObject().put("tasks", tasks)
                .put("page", new JSONObject().put("first_ordinal", 1).put("root_count", 3))
                .put("scope", new JSONObject().put("latest_root_id", "b").put("total_roots", 3));
        TaskPage window = new TaskPage();
        window.apply(page);
        assertEquals(1, window.ordinal("a")); assertEquals(2, window.ordinal("c")); assertEquals(3, window.ordinal("b"));
        window.apply(page);
        assertEquals("a re-read of the same history is not a conflict", 3, window.list().length());
        assertEquals("a", window.list().getJSONObject(0).getString("id"));
    }

    @Test public void loopThreadsArePagedByTheirOwnConversation() {
        ChatState loop = new ChatState("p", "conv_loop", new ChatState.ProjectData());
        assertEquals("project_id=p&conversation_id=conv_loop&tail_roots=20", loop.pageQuery("", "", TaskPage.PAGE));
    }

    @Test public void onlyAnOversizedTurnIsPermanent() {
        assertTrue(TaskPage.tooLarge(new ApiClient.Failure(422, "", "{\"code\":\"turn_too_large\",\"error\":\"x\"}")));
        assertFalse(TaskPage.tooLarge(new ApiClient.Failure(422, "", "{\"code\":\"other\"}")));
        assertFalse(TaskPage.tooLarge(new ApiClient.Failure(422, "")));
        assertFalse(TaskPage.tooLarge(new ApiClient.Failure(500, "", "{\"code\":\"turn_too_large\"}")));
        assertFalse(TaskPage.tooLarge(new java.io.IOException("down")));
    }

    @Test public void pagingContinuesFromTheMainWindowNotFromAFarPinnedTurn() throws Exception {
        SyncFixture host = new SyncFixture(); for (int i = 1; i <= 50; i++) host.task("t" + i, "", i == 5 ? "running" : "completed");
        JSONObject answer = host.tail(20); TaskPage page = new TaskPage(); page.apply(answer.getJSONObject("window"), false);
        page.apply(new JSONObject().put("tasks", answer.getJSONArray("pinned_turns").getJSONObject(0).getJSONArray("tasks")).put("page", new JSONObject().put("first_ordinal", 5)).put("scope", answer.getJSONObject("window").getJSONObject("scope")), true);
        assertTrue(page.pinned("t5")); assertEquals("the gap after it is loaded first", 0, page.before()); assertArrayEquals(new int[]{25, 5}, page.gapBefore("t31")); assertArrayEquals(new String[]{TaskPage.BEFORE, "t31"}, page.gapAnchor("t31"));
        page.apply(host.snapshot(11, 30).getJSONObject("window"), false); assertArrayEquals(new String[]{TaskPage.BEFORE, "t11"}, page.gapAnchor("t11"));
        page.apply(host.snapshot(6, 10).getJSONObject("window"), false); assertNull(page.gapBefore("t6")); assertEquals(4, page.before()); assertEquals("t5", page.firstRoot());
        TaskPage jumped = new TaskPage(); jumped.apply(host.tail(20).getJSONObject("window")); jumped.apply(host.snapshot(5, 9).getJSONObject("window")); assertEquals(4, jumped.before()); assertArrayEquals("a stretch jumped to goes on", new String[]{TaskPage.AFTER, "t9"}, jumped.gapAnchor("t31"));
    }
}
