package com.chi.botsteam.android;

import org.json.JSONObject;
import org.junit.Test;

import java.util.HashMap;
import java.util.Map;

import static org.junit.Assert.*;

public class ReplayCheckTest {
    private static String at(int second) throws Exception { return String.format("2026-12-01T10:00:%02dZ", second); }
    private static JSONObject event(String task, String type, int second) throws Exception {
        return new JSONObject().put("task_id", task).put("type", type).put("created_at", at(second));
    }
    private static Map<String, JSONObject> tasks(String status, int updated) throws Exception {
        Map<String, JSONObject> out = new HashMap<>();
        out.put("t", new JSONObject().put("status", status).put("created_at", at(10)).put("updated_at", at(updated)));
        return out;
    }
    private static ReplayCheck seen(JSONObject... events) throws Exception {
        ReplayCheck out = new ReplayCheck(); for (JSONObject event : events) out.add(StreamEvent.of(event)); return out;
    }
    @Test public void ordinaryColdReplayNeedsNoSecondRead() throws Exception {
        assertFalse(seen(event("t", "run_starting", 11), event("t", "task_phase", 12), event("t", "task_completed", 20)).stale(tasks("completed", 20)));
        assertFalse("nothing replayed", new ReplayCheck().stale(tasks("running", 10)));
    }
    @Test public void turnsOutsideTheWindowAreExpectedToBeUnknown() throws Exception {
        assertFalse(seen(event("old", "task_completed", 5)).stale(tasks("completed", 20)));
        assertTrue("created after the snapshot", seen(event("new", "run_starting", 21)).stale(tasks("completed", 20)));
        assertTrue("an empty snapshot knows no task", seen(event("new", "text_delta", 1)).stale(new HashMap<>()));
    }
    @Test public void olderSnapshotIsReadAgain() throws Exception {
        assertTrue(seen(event("t", "task_completed", 30)).stale(tasks("running", 12)));
        assertTrue("restarted since", seen(event("t", "task_failed", 20), event("t", "run_starting", 30)).stale(tasks("failed", 20)));
    }
    @Test public void newerSnapshotWinsOverTheReplay() throws Exception {
        assertFalse("its end follows live", seen(event("t", "run_starting", 11)).stale(tasks("completed", 40)));
        assertFalse(seen(event("t", "text_delta", 50)).stale(tasks("completed", 40)));
    }
    @Test public void aReadAfterTheReplayStartsClean() throws Exception {
        ReplayCheck check = seen(event("new", "run_starting", 30)); check.clear();
        assertFalse(check.stale(tasks("completed", 20)));
    }
}
