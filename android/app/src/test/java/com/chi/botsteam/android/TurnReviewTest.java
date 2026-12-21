package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class TurnReviewTest {
    @Test public void onlyProjectRelativeLiteralPathsPass() {
        assertEquals("docs/a#b%.md", TurnReview.path("/work/project/docs/a#b%.md", "/work/project"));
        assertEquals("", TurnReview.path("/work/project-other/docs/x", "/work/project"));
        assertEquals("", TurnReview.path("../outside", "/work/project"));
        assertEquals("", TurnReview.path("docs/../private", "/work/project"));
        assertEquals("", TurnReview.path("docs/[redacted]", "/work/project"));
        assertEquals("docs/file", TurnReview.path("c:\\WORK\\Project\\docs\\file", "C:\\work\\project"));
        assertEquals("docs/file", TurnReview.path("\\\\NAS\\Repo\\docs\\file", "\\\\nas\\repo"));
    }

    @Test public void reviewFilesMustBelongToTheTurnAndStayInTheProject() throws Exception {
        org.json.JSONArray files = new org.json.JSONArray()
                .put(new org.json.JSONObject().put("path", "src/a.go").put("status", "modified").put("additions", 3).put("deletions", 1).put("stats_known", true)
                        .put("authors", new org.json.JSONArray().put(new org.json.JSONObject().put("employee_id", "e1")).put(new org.json.JSONObject().put("employee_id", "e1"))))
                .put(new org.json.JSONObject().put("path", "../escape").put("status", "added"));
        org.json.JSONObject data = new org.json.JSONObject().put("task_id", "t").put("project_id", "p").put("files", files);
        java.util.List<TurnReview.File> out = TurnReview.files(data, "t", "p");
        assertEquals(1, out.size()); assertEquals("src/a.go", out.get(0).path); assertEquals("e1", out.get(0).authors); assertEquals(3, out.get(0).additions);
        assertNull("another turn's answer", TurnReview.files(data, "x", "p"));
        assertNull("no file list", TurnReview.files(new org.json.JSONObject().put("task_id", "t").put("project_id", "p"), "t", "p"));
    }

    @Test public void reviewDiffPrefersTheSnapshotAndHidesPrivateFiles() throws Exception {
        String snapshot = TurnReview.reviewDiff(new org.json.JSONObject().put("diff", "@@ -1 +1 @@\n-a\n+b\n").put("drifted", true), false);
        assertTrue(snapshot.contains("Before/after this turn")); assertTrue(snapshot.contains("changed again")); assertTrue(snapshot.contains("+b"));
        assertTrue(TurnReview.reviewDiff(new org.json.JSONObject().put("reason", "private").put("diff", "secret"), true).contains("敏感"));
        assertTrue("no snapshot falls back to recorded writes", TurnReview.reviewDiff(new org.json.JSONObject().put("operations", new org.json.JSONArray()), false).contains("No retained diff"));
        assertEquals("", TurnReview.reason("unknown", true));
    }

    @Test public void authorsAreDistinctWholeIdsNotSubstrings() throws Exception {
        org.json.JSONArray authors = new org.json.JSONArray();
        for (String id : new String[]{"bot_backend_senior", "bot_backend", "bot_backend_senior", ""}) authors.put(new org.json.JSONObject().put("employee_id", id));
        org.json.JSONObject data = new org.json.JSONObject().put("task_id", "t").put("project_id", "p")
                .put("files", new org.json.JSONArray().put(new org.json.JSONObject().put("path", "a.go").put("authors", authors)));
        assertEquals("bot_backend_senior,bot_backend", TurnReview.files(data, "t", "p").get(0).authors);
    }
}
