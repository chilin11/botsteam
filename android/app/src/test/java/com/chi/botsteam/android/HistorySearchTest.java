package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

/** Same paging rule as web/history-search.js: the cursor, not the hits so far, picks the next request. */
public class HistorySearchTest {
    @Test public void scopeChangeInvalidatesTheOldCursorAndRequestOnlyOnce() {
        HistorySearch.Paging paging = at(40);
        int previous = paging.begin();
        assertFalse(paging.changeScope(""));
        assertTrue(paging.loading());
        assertTrue(paging.changeScope("project-a"));
        assertFalse(paging.continues());
        int current = paging.begin();
        assertFalse(paging.settle(previous, true));
        assertFalse(paging.changeScope("project-a"));
        assertTrue(paging.loading());
        assertTrue(paging.settle(current, true));
        paging.advance(15);
        assertTrue(paging.changeScope("project-b"));
        assertFalse(paging.continues());
    }

    @Test public void literalHighlightKeepsOriginalUnicodeAndPunctuation() {
        java.util.regex.Matcher matches = HistorySearch.literal("中文.*[x]").matcher("🐈中文.*[X] & 中文.*[x]");
        assertTrue(matches.find()); assertEquals("中文.*[X]", matches.group());
        assertTrue(matches.find()); assertEquals("中文.*[x]", matches.group());
        assertFalse(matches.find());
    }
    private static HistorySearch.Paging at(long before) {
        HistorySearch.Paging paging = new HistorySearch.Paging();
        paging.restart();
        assertTrue(paging.settle(paging.begin(), true));
        paging.advance(before);
        return paging;
    }

    @Test public void remainingCursorContinuesEvenWithoutHits() {
        assertTrue(at(40).continues());
        assertTrue(at(1).continues());
        assertFalse(at(0).continues());
    }

    @Test public void failedFirstPageRestartsTheSearch() {
        HistorySearch.Paging paging = new HistorySearch.Paging();
        paging.restart();
        assertTrue(paging.settle(paging.begin(), true));
        assertFalse(paging.loading());
        assertFalse(paging.continues());
    }

    @Test public void responseAfterLeavingThePanelFreesPagingAndKeepsTheCursor() {
        HistorySearch.Paging paging = at(40);
        int ticket = paging.begin();
        assertTrue(paging.loading());
        assertFalse("the panel is gone, its views stay untouched", paging.settle(ticket, false));
        assertFalse("the next tap must not be ignored", paging.loading());
        assertEquals("the same batch is requested again", 40, paging.before());
    }

    @Test public void responseAfterReturningToThePanelStillApplies() {
        HistorySearch.Paging paging = at(40);
        int ticket = paging.begin();
        assertTrue("reopened while in flight: no second request", paging.loading());
        assertTrue(paging.settle(ticket, true));
        assertFalse(paging.loading());
    }

    @Test public void lateResponseNeverTouchesANewerSearch() {
        HistorySearch.Paging paging = at(40);
        int old = paging.begin();
        paging.restart();
        assertFalse(paging.loading());
        assertEquals(0, paging.before());
        int current = paging.begin();
        assertFalse(paging.settle(old, true));
        assertFalse(paging.settle(old, false));
        assertTrue("the newer search is still in flight", paging.loading());
        assertTrue(paging.settle(current, true));
        assertFalse(paging.loading());
    }
}
