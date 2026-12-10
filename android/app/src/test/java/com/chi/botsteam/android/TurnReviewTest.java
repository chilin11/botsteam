package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.assertEquals;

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
}
