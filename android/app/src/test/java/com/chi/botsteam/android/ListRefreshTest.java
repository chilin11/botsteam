package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

public final class ListRefreshTest {
    private final ListRefresh refresh = new ListRefresh();

    @Test public void theFirstReadCoversEverythingThenOnlyASlowFallback() {
        ListRefresh.Plan plan = refresh.begin(0, ListRefresh.RECENT);
        assertTrue(plan.projects && plan.bots && plan.status); assertFalse(plan.conversations);
        assertEquals(ListRefresh.FALLBACK_MS - 200, refresh.next(200, false));
        plan = refresh.begin(30_000, ListRefresh.PROJECTS); assertTrue(plan.projects && plan.conversations && plan.status); assertFalse("the Bot list is large and rarely changes", plan.bots);
        assertTrue(refresh.begin(300_000, ListRefresh.PROJECTS).bots);
    }
    @Test public void eventsAreJoinedAndSpaced() {
        refresh.begin(0, ListRefresh.PROJECTS);
        assertEquals("not sooner than the gap after the last read", 4_000, refresh.hint(1_000)); assertEquals("a second event does not push it back", 3_000, refresh.hint(2_000));
        ListRefresh.Plan plan = refresh.begin(5_000, ListRefresh.PROJECTS); assertTrue(plan.projects && plan.conversations); assertFalse(plan.bots);
        assertEquals(ListRefresh.SETTLE_MS, refresh.hint(20_000));
    }
    @Test public void anEventOnRecentReadsOnlyRecent() {
        refresh.begin(0, ListRefresh.RECENT); refresh.hint(6_000); assertTrue(refresh.begin(6_500, ListRefresh.RECENT).empty());
        assertEquals("the fallback keeps its own time", 23_500, refresh.next(6_500, false));
    }
    @Test public void constantEventsCannotStarveTheFallback() {
        refresh.begin(0, ListRefresh.RECENT); int full = 0;
        for (long now = 1_000; now <= 61_000; now += 5_000) { refresh.hint(now); if (refresh.begin(now, ListRefresh.RECENT).projects) full++; }
        assertEquals(2, full);
    }
    @Test public void anEventDuringAReadIsNotLost() {
        refresh.begin(0, ListRefresh.PROJECTS); refresh.hint(100); assertEquals(4_700, refresh.next(300, false));
    }
    @Test public void aFailedReadIsRetriedSoonWithTheBots() {
        refresh.begin(0, ListRefresh.BOTS); assertEquals(ListRefresh.RETRY_MS, refresh.next(100, true)); assertTrue(refresh.begin(8_100, ListRefresh.BOTS).bots);
    }

    private final List<String> asked = new ArrayList<>();
    private Object answer(String path) throws ApiClient.Failure {
        asked.add(path);
        if (path.contains("project_id=gone") || path.equals("/api/status")) throw new ApiClient.Failure(404, "gone");
        if (path.equals("/api/projects")) return new JSONArray().put(ChatState.json("{\"id\":\"p\"}")).put(ChatState.json("{\"id\":\"direct_b\"}"));
        return new JSONArray();
    }
    @Test public void readsOnlyWhatThePlanNames() throws Exception {
        ListUpdate update = ListUpdate.read(this::answer, new ListRefresh.Plan(true, true, false, true), Arrays.asList("p", "gone", "direct_b"));
        assertEquals(1, update.projects.rows.length()); assertNull("not read is not empty", update.bots);
        assertEquals(java.util.Collections.singleton("p"), update.conversations.keySet()); assertTrue(update.statusRead); assertNull(update.status);
        assertFalse(asked.contains("/api/employees"));
        asked.clear(); assertFalse(ListUpdate.read(this::answer, new ListRefresh.Plan(false, false, true, false), new ArrayList<>()).statusRead); assertEquals(Arrays.asList("/api/employees"), asked);
    }
    @Test public void anExpiredSignInIsReported() {
        ListUpdate.Source source = path -> { if (path.equals("/api/status")) throw new ApiClient.Failure(401, "expired"); return new JSONObject(); };
        assertThrows(ApiClient.Failure.class, () -> ListUpdate.read(source, new ListRefresh.Plan(false, false, false, true), new ArrayList<>()));
    }
}
