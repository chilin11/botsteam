package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.Assert.*;

public class RecentFeedTest {
    private static final String STATUS = RecentFeed.PATH + "?include_status=1", RUNNING = STATUS + "&running=1";
    private static JSONArray rows(String... states) {
        JSONArray out = new JSONArray(); for (String state : states) out.put(ChatState.json("{\"status\":\"" + state + "\"}")); return out;
    }
    @Test public void runningFilterAsksTheComputerFirst() throws Exception {
        List<String> paths = new ArrayList<>();
        RecentFeed feed = RecentFeed.read(path -> { paths.add(path); return rows("running", "running"); }, true);
        assertTrue(feed.running); assertEquals(2, feed.rows.length()); assertEquals(List.of(RUNNING), paths);
        assertTrue("nothing running is an answer too", RecentFeed.read(path -> rows(), true).running);
    }
    @Test public void olderComputerIgnoresTheParameterSoThePhoneFilters() throws Exception {
        assertFalse(RecentFeed.read(path -> rows("running", "idle"), true).running);
        assertFalse("rows without a status", RecentFeed.read(path -> new JSONArray().put(new JSONObject()), true).running);
    }
    @Test public void failedRunningReadFallsBackToTheOrdinaryList() throws Exception {
        List<String> paths = new ArrayList<>();
        RecentFeed feed = RecentFeed.read(path -> {
            paths.add(path);
            if (!path.equals(RecentFeed.PATH)) throw new ApiClient.Failure(503, "unavailable");
            return rows("");
        }, true);
        assertFalse(feed.running); assertEquals(List.of(RUNNING, STATUS, RecentFeed.PATH), paths);
    }
    @Test public void ordinaryListNeverAsksForRunningAndRealFailuresSurface() throws Exception {
        List<String> paths = new ArrayList<>();
        assertFalse(RecentFeed.read(path -> { paths.add(path); return rows("running"); }, false).running);
        assertEquals(List.of(STATUS), paths);
        for (ApiClient.Failure failure : new ApiClient.Failure[]{new ApiClient.Failure(401, ""), new ApiClient.Failure(404, ""), new ApiClient.Failure(0, "", "", true)}) {
            int[] reads = {0};
            try { RecentFeed.read(path -> { reads[0]++; throw failure; }, true); fail("swallowed " + failure.status); }
            catch (ApiClient.Failure expected) { assertSame(failure, expected); assertEquals(1, reads[0]); }
        }
    }
}
