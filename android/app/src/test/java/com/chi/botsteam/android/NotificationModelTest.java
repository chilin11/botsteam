package com.chi.botsteam.android;

import org.junit.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

import static org.junit.Assert.*;

public final class NotificationModelTest {
    private static final String SERVER = "0123456789abcdef0123456789abcdef";
    private static final String E = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", F = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";

    private static NotificationModel.Result result(String epoch, long seq, String status, String conversation) {
        return new NotificationModel.Result(epoch + ":" + seq, status, "2026-12-01T10:00:00Z", "task_" + seq, "proj", conversation, "", 0);
    }

    private static NotificationModel.Action action(String id, String conversation, boolean read) {
        String kind = id.startsWith("p:") ? "permission_pending" : id.startsWith("q:") ? "question_pending" : id.startsWith("c:") ? "credential_pending" : "loop_waiting";
        return new NotificationModel.Action(id, kind, id.substring(2), "task_q", "run", "proj", conversation, "", "", read);
    }

    private static NotificationModel.Page page(String cursor, boolean reset, List<NotificationModel.Result> items, List<String> read, List<NotificationModel.Action> pending) {
        NotificationModel.Page page = new NotificationModel.Page();
        page.serverId = SERVER; page.cursor = cursor; page.retainedFrom = cursor.substring(0, 33) + "1"; page.reset = reset;
        page.items.addAll(items); page.readIds = new ArrayList<>(read); page.ignoredIds = new ArrayList<>(); page.pending = new ArrayList<>(pending);
        return page;
    }

    private static NotificationModel.State baseline(String cursor) {
        return NotificationModel.apply(null, page(cursor, true, Collections.emptyList(), Collections.emptyList(), Collections.emptyList())).state;
    }

    @Test public void firstContactOnlyBuildsABaseline() {
        NotificationModel.Page first = page(E + ":41", true, Collections.emptyList(), Collections.emptyList(), Collections.singletonList(action("q:Q", "c", false)));
        NotificationModel.Outcome outcome = NotificationModel.apply(null, first);
        assertTrue(outcome.state.initialized);
        assertEquals(E + ":41", outcome.state.cursor);
        assertTrue(outcome.freshResults.isEmpty());
        assertTrue("a baseline never alerts its pending snapshot", outcome.freshActions.isEmpty());
        assertEquals(1, outcome.state.pending.size());
        assertEquals(1, outcome.state.unreadCount()); // still listed and counted in the app
    }

    @Test public void newResultIsUnreadAndFreshOnce() {
        NotificationModel.State state = baseline(E + ":41");
        NotificationModel.Outcome next = NotificationModel.apply(state, page(E + ":42", false, Collections.singletonList(result(E, 42, "failed", "c")), Collections.emptyList(), Collections.emptyList()));
        assertEquals(1, next.freshResults.size());
        assertTrue(next.state.isUnread(E + ":42"));
        // Seen again (e.g. a retry of the same page): not fresh a second time.
        NotificationModel.Outcome again = NotificationModel.apply(next.state, page(E + ":42", false, Collections.singletonList(result(E, 42, "failed", "c")), Collections.emptyList(), Collections.emptyList()));
        assertTrue(again.freshResults.isEmpty());
        assertEquals(1, again.state.unreadCount());
    }

    @Test public void readElsewhereAppliesWithoutNewItems() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"),
                page(E + ":42", false, Collections.singletonList(result(E, 42, "completed", "c")), Collections.emptyList(), Collections.emptyList())).state;
        NotificationModel.Outcome next = NotificationModel.apply(state, page(E + ":42", false, Collections.emptyList(), Collections.singletonList(E + ":42"), Collections.emptyList()));
        assertEquals(0, next.state.unreadCount());
        assertEquals(1, next.state.visible().size());
    }

    @Test public void freshButAlreadyReadElsewhereIsNotDelivered() {
        NotificationModel.Outcome next = NotificationModel.apply(baseline(E + ":41"),
                page(E + ":42", false, Collections.singletonList(result(E, 42, "failed", "c")), Collections.singletonList(E + ":42"), Collections.emptyList()));
        assertTrue(next.freshResults.isEmpty());
        assertEquals(0, next.state.unreadCount());
    }

    @Test public void markAllReadKeepsConcurrentNewItemsUnread() {
        NotificationModel.State seen = NotificationModel.apply(baseline(E + ":41"),
                page(E + ":42", false, Collections.singletonList(result(E, 42, "completed", "c")), Collections.emptyList(), Collections.singletonList(action("q:Q", "c", false)))).state;
        // The user marks all read at E:42 with q:Q on screen; meanwhile E:43 and a new question arrive.
        NotificationModel.State marked = NotificationModel.markAllRead(seen, seen.cursor, NotificationModel.unreadActionIds(seen));
        assertEquals(0, marked.unreadCount());
        NotificationModel.Outcome later = NotificationModel.apply(marked, page(E + ":43", false, Collections.singletonList(result(E, 43, "failed", "c")),
                Collections.singletonList(E + ":42"), Arrays.asList(action("q:Q", "c", true), action("q:R", "c", false))));
        assertTrue(later.state.isUnread(E + ":43"));
        assertTrue(later.state.isUnread("q:R"));
        assertFalse(later.state.isUnread("q:Q"));
        assertEquals(2, later.state.unreadCount());
        assertEquals(1, later.freshActions.size());
        assertEquals("q:R", later.freshActions.get(0).id);
    }

    @Test public void resolvedL1IsReportedGoneAndReadIsNotResolved() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"),
                page(E + ":41", false, Collections.emptyList(), Collections.emptyList(), Collections.singletonList(action("p:P", "c", false)))).state;
        NotificationModel.State read = NotificationModel.markRead(state, "p:P");
        assertEquals(1, read.pending.size()); // read but still pending
        assertEquals(0, read.unreadCount());
        NotificationModel.Outcome resolved = NotificationModel.apply(read, page(E + ":41", false, Collections.emptyList(), Collections.emptyList(), Collections.emptyList()));
        assertTrue(resolved.goneActions.contains("p:P"));
        assertTrue(resolved.state.pending.isEmpty());
    }

    @Test public void epochChangeRebuildsWithoutReplayingHistory() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"),
                page(E + ":42", false, Collections.singletonList(result(E, 42, "completed", "c")), Collections.emptyList(), Collections.emptyList())).state;
        NotificationModel.Outcome reset = NotificationModel.apply(state, page(F + ":7", true, Collections.emptyList(), Collections.emptyList(), Collections.emptyList()));
        assertTrue(reset.state.items.isEmpty());
        assertEquals(0, reset.state.unreadCount());
        assertEquals(F + ":7", reset.state.cursor);
        assertTrue(reset.freshResults.isEmpty());
    }

    @Test public void rolledBackJournalDropsEntriesAboveTheNewHighWater() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"), page(E + ":43", false,
                Arrays.asList(result(E, 42, "completed", "c"), result(E, 43, "failed", "c")), Collections.emptyList(), Collections.emptyList())).state;
        NotificationModel.Outcome reset = NotificationModel.apply(state, page(E + ":42", true, Collections.emptyList(), Collections.emptyList(), Collections.emptyList()));
        assertNotNull(reset.state.result(E + ":42"));
        assertNull(reset.state.result(E + ":43"));
    }

    @Test public void gapCatchUpStaysUnreadButNeverAlerts() {
        NotificationModel.Page gap = page(E + ":2000", false, Collections.singletonList(result(E, 1999, "failed", "c")), Collections.emptyList(), Collections.emptyList());
        gap.gap = true; gap.retainedFrom = E + ":1001";
        NotificationModel.Outcome outcome = NotificationModel.apply(baseline(E + ":41"), gap);
        assertTrue(outcome.freshResults.isEmpty());
        assertTrue(outcome.state.isUnread(E + ":1999"));
        assertTrue(outcome.state.gap);
    }

    /** Server shape: only the first catch-up page says gap; later pages (and follow-up rounds) say gap=false. */
    @Test public void multiPageGapCatchUpStaysQuietUntilTheLastPage() {
        NotificationModel.Page first = page(E + ":1050", false, Arrays.asList(result(E, 1001, "failed", "c"), result(E, 1050, "completed", "c")), Collections.emptyList(), Collections.emptyList());
        first.gap = true; first.more = true; first.retainedFrom = E + ":1001";
        NotificationModel.Outcome one = NotificationModel.apply(baseline(E + ":41"), first);
        assertTrue(one.quiet);
        assertTrue(one.freshResults.isEmpty());
        assertTrue("catch-up continues on the next page", one.state.catchUp);

        NotificationModel.Page second = page(E + ":1100", false, Collections.singletonList(result(E, 1100, "failed", "c")), Collections.emptyList(), Collections.emptyList());
        second.more = true; second.retainedFrom = E + ":1001"; // gap=false from here on
        NotificationModel.Outcome two = NotificationModel.apply(one.state, second);
        assertTrue(two.quiet);
        assertTrue("a later catch-up page never alerts", two.freshResults.isEmpty());
        assertTrue(two.state.isUnread(E + ":1100"));
        assertTrue(two.state.catchUp);

        // A 200 ms follow-up round starts from the persisted record: the flag survives it.
        NotificationModel.State reloaded = NotificationModel.decode(NotificationModel.encode(two.state));
        assertNotNull(reloaded);
        assertTrue(reloaded.catchUp);
        NotificationModel.Page last = page(E + ":1150", false, Collections.singletonList(result(E, 1150, "failed", "c")), Collections.emptyList(), Collections.emptyList());
        last.retainedFrom = E + ":1001"; // more=false ends the catch-up
        NotificationModel.Outcome three = NotificationModel.apply(reloaded, last);
        assertTrue(three.quiet);
        assertTrue(three.freshResults.isEmpty());
        assertTrue(three.state.isUnread(E + ":1150"));
        assertFalse(three.state.catchUp);
        assertEquals(4, three.state.unreadResults()); // every catch-up result is in the inbox, unread

        // Live again: the next new result alerts as usual.
        NotificationModel.Page live = page(E + ":1151", false, Collections.singletonList(result(E, 1151, "failed", "c")), Collections.emptyList(), Collections.emptyList());
        live.retainedFrom = E + ":1001";
        NotificationModel.Outcome after = NotificationModel.apply(three.state, live);
        assertFalse(after.quiet);
        assertEquals(1, after.freshResults.size());
    }

    @Test public void resetClearsAnUnfinishedGapCatchUp() {
        NotificationModel.Page first = page(E + ":1050", false, Collections.singletonList(result(E, 1050, "failed", "c")), Collections.emptyList(), Collections.emptyList());
        first.gap = true; first.more = true; first.retainedFrom = E + ":1001";
        NotificationModel.State catching = NotificationModel.apply(baseline(E + ":41"), first).state;
        assertTrue(catching.catchUp);
        NotificationModel.Outcome reset = NotificationModel.apply(catching, page(F + ":7", true, Collections.emptyList(), Collections.emptyList(), Collections.emptyList()));
        assertFalse(reset.state.catchUp);
        NotificationModel.Outcome fresh = NotificationModel.apply(reset.state, page(F + ":8", false, Collections.singletonList(result(F, 8, "failed", "c")), Collections.emptyList(), Collections.emptyList()));
        assertEquals(1, fresh.freshResults.size());
        // Another server identity starts from a new State, so nothing carries over.
        assertFalse(new NotificationModel.State("fedcba9876543210fedcba9876543210").catchUp);
    }

    @Test public void retainedFromPrunesEntriesTheServerNoLongerKeeps() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"), page(E + ":43", false,
                Arrays.asList(result(E, 42, "completed", "c"), result(E, 43, "failed", "c")), Collections.emptyList(), Collections.emptyList())).state;
        NotificationModel.Page later = page(E + ":43", false, Collections.emptyList(), Collections.emptyList(), Collections.emptyList());
        later.retainedFrom = E + ":43";
        NotificationModel.State pruned = NotificationModel.apply(state, later).state;
        assertNull(pruned.result(E + ":42"));
        assertFalse(pruned.unread.contains(E + ":42"));
        assertEquals(1, pruned.unreadCount());
    }

    @Test public void keepsAThousandAndUnreadBeyondTheFirstHundredSurvivesPersistence() {
        NotificationModel.State state = baseline(E + ":0");
        List<NotificationModel.Result> items = new ArrayList<>();
        for (long i = 1; i <= 1200; i++) items.add(result(E, i, i % 2 == 0 ? "completed" : "failed", "c"));
        NotificationModel.State next = NotificationModel.apply(state, page(E + ":1200", false, items, Collections.emptyList(), Collections.emptyList())).state;
        assertEquals(NotificationModel.KEEP, next.items.size());
        assertEquals(E + ":1200", next.items.get(0).id); // newest first
        assertEquals(NotificationModel.KEEP, next.unreadCount());
        NotificationModel.State restored = NotificationModel.decode(NotificationModel.encode(next));
        assertNotNull(restored);
        assertEquals(next.cursor, restored.cursor);
        assertEquals(next.unreadCount(), restored.unreadCount());
        assertTrue("the 150th row is still unread after a restart", restored.isUnread(E + ":1050"));
        assertEquals(next.signature(), restored.signature());
    }

    @Test public void codecRoundTripsEveryFieldAndRejectsCorruptRecords() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"), page(E + ":42", false,
                Collections.singletonList(new NotificationModel.Result(E + ":42", "interrupted", "2026-12-01T10:00:00.5Z", "task_x", "direct_bot", "", "bot_frontend", 0)),
                Collections.emptyList(), Arrays.asList(action("c:C", "", false), new NotificationModel.Action("l:loop1:task9", "loop_waiting", "loop1", "task9", "", "proj", "conv", "", "loop1", true)))).state;
        state = NotificationModel.ignore(state, E + ":42");
        NotificationModel.State restored = NotificationModel.decode(NotificationModel.encode(state));
        assertNotNull(restored);
        assertEquals(SERVER, restored.serverId);
        assertTrue(restored.ignored.contains(E + ":42"));
        assertEquals("bot_frontend", restored.items.get(0).employeeId);
        assertEquals("loop1", restored.action("l:loop1:task9").loopId);
        assertTrue(restored.action("l:loop1:task9").read);
        assertEquals(1, restored.unreadCount());
        assertNull(NotificationModel.decode("{\"v\":2}"));
        assertNull(NotificationModel.decode("{\"v\":1,"));
        assertNull(NotificationModel.decode("{\"v\":1,\"cursor\":\"E:1\"}"));
        assertEquals("a\"b\\c\nd\u2028", ((java.util.Map<?, ?>) NotificationModel.Json.parse(NotificationModel.Json.write(Collections.singletonMap("k", "a\"b\\c\nd\u2028")))).get("k"));
    }

    @Test public void ignoredIsHiddenAndNotCounted() {
        NotificationModel.State state = NotificationModel.apply(baseline(E + ":41"),
                page(E + ":42", false, Collections.singletonList(result(E, 42, "completed", "c")), Collections.emptyList(), Collections.emptyList())).state;
        NotificationModel.Page elsewhere = page(E + ":42", false, Collections.emptyList(), Collections.singletonList(E + ":42"), Collections.emptyList());
        elsewhere.ignoredIds = Collections.singletonList(E + ":42");
        NotificationModel.State next = NotificationModel.apply(state, elsewhere).state;
        assertTrue(next.visible().isEmpty());
        assertEquals(0, next.unreadCount());
    }

    @Test public void cursorsCompareAsIntegersAndRejectOverflow() {
        assertTrue(NotificationModel.validCursor(E + ":0"));
        assertFalse(NotificationModel.validCursor(E + ":01"));
        assertFalse(NotificationModel.validCursor(E + ":9999999999999999999"));
        assertFalse(NotificationModel.validCursor("E:1"));
        assertTrue(NotificationModel.seq(E + ":10") > NotificationModel.seq(E + ":9"));
        assertTrue(NotificationModel.validActionId("l:loop.1:task_2"));
        assertFalse(NotificationModel.validActionId("x:1"));
        assertFalse(NotificationModel.validActionId("q:/etc/passwd"));
    }

    @Test public void viewingMatchesOnlyTheSameConversation() {
        NotificationModel.View conv = new NotificationModel.View("proj", "c1", "");
        assertTrue(NotificationModel.sameChat("proj", "c1", "", conv));
        assertFalse("same project, other chat", NotificationModel.sameChat("proj", "c2", "", conv));
        NotificationModel.View direct = new NotificationModel.View("direct_x", "", "bot_a");
        assertTrue(NotificationModel.sameChat("direct_x", "", "bot_a", direct));
        assertFalse(NotificationModel.sameChat("direct_x", "", "bot_b", direct));
        assertFalse("no conversation and no employee never matches", NotificationModel.sameChat("proj", "", "", new NotificationModel.View("proj", "", "")));
    }

    @Test public void deliveryHonoursSwitchesDesktopQuietAndViewing() {
        NotificationModel.Prefs prefs = new NotificationModel.Prefs();
        assertTrue(NotificationModel.deliverable("failed", prefs, false, false));
        assertFalse("completed is off by default", NotificationModel.deliverable("completed", prefs, false, false));
        assertFalse("desktop in use quiets results", NotificationModel.deliverable("interrupted", prefs, true, false));
        assertTrue("but never a new L1", NotificationModel.deliverable("question_pending", prefs, true, false));
        assertFalse("viewed anywhere", NotificationModel.deliverable("permission_pending", prefs, false, true));
        prefs.quietWhenDesktop = false;
        assertTrue(NotificationModel.deliverable("failed", prefs, true, false));
        prefs.system = false;
        assertFalse(NotificationModel.deliverable("question_pending", prefs, false, false));
        assertEquals(NotificationModel.CHANNEL_ACTION, NotificationModel.channel("credential_pending"));
        assertEquals(NotificationModel.CHANNEL_PROBLEM, NotificationModel.channel("interrupted"));
        assertEquals(NotificationModel.CHANNEL_COMPLETED, NotificationModel.channel("completed"));
        List<NotificationModel.Result> many = new ArrayList<>();
        for (long i = 1; i <= 9; i++) many.add(result(E, i, "failed", "c"));
        List<NotificationModel.Result> newest = NotificationModel.newestForDelivery(many);
        assertEquals(NotificationModel.DELIVER_LIMIT, newest.size());
        assertEquals(E + ":9", newest.get(0).id);
    }

    @Test public void systemTextIsVocabularyAndHashedPlacesOnly() {
        String place = NotificationModel.safePlace("proj_secret_name", "conv_from_first_message", "", true);
        assertTrue(place.matches("^项目 #[0-9A-F]{4} · 会话 #[0-9A-F]{4}$"));
        assertFalse(place.contains("secret"));
        assertEquals(place, NotificationModel.safePlace("proj_secret_name", "conv_from_first_message", "", true));
        assertTrue(NotificationModel.safePlace("direct_bot", "", "bot_frontend", false).matches("^Direct chat #[0-9A-F]{4}$"));
        assertEquals("", NotificationModel.safePlace("", "", "", true));
        assertEquals("需要你授权", NotificationModel.label("permission_pending", "", true));
        assertEquals("需要你回答", NotificationModel.label("question_pending", "", true));
        assertEquals("需要凭据", NotificationModel.label("credential_pending", "", true));
        assertEquals("Loop 等待处理", NotificationModel.label("loop_waiting", "l", true));
        assertEquals("失败", NotificationModel.label("failed", "", true));
        assertEquals("已中断", NotificationModel.label("interrupted", "", true));
        assertEquals("已完成", NotificationModel.label("completed", "", true));
        assertEquals("已保存到手机", NotificationModel.savedLabel(true));
        assertEquals("下载失败，已删除不完整文件", NotificationModel.cleanupText(true, true));
        assertEquals("下载失败，可能留有不完整文件，请检查保存位置", NotificationModel.cleanupText(false, true));
    }

    @Test public void invalidItemsAndReferencesAreDropped() {
        NotificationModel.Result bad = new NotificationModel.Result(E + ":42", "cancelled", "", "t", "proj", "c", "", 0);
        NotificationModel.Result path = new NotificationModel.Result(E + ":43", "failed", "", "t", "/Users/me/project", "c", "", 0);
        NotificationModel.Outcome outcome = NotificationModel.apply(baseline(E + ":41"), page(E + ":43", false, Arrays.asList(bad, path), Collections.emptyList(), Collections.emptyList()));
        assertTrue(outcome.state.items.isEmpty());
        assertEquals(E + ":43", outcome.state.cursor);
    }
}
