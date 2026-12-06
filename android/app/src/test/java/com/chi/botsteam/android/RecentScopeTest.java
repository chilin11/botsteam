package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class RecentScopeTest {
    @Test public void rejectsMissingAndAmbiguousKeys() {
        assertTrue(RecentScope.valid("p", "thread", "", "project"));
        assertTrue(RecentScope.valid("p", "", "bot", "direct"));
        assertFalse(RecentScope.valid("p", "thread", "bot", "direct"));
        assertFalse(RecentScope.valid("p", "", "", "project"));
        assertFalse(RecentScope.valid("", "thread", "", "project"));
        assertFalse(RecentScope.valid("p", "thread", "", "unknown"));
    }
    @Test public void projectAndChatMustBothMatchRegardlessOfTitle() {
        assertTrue(RecentScope.matchesTarget("p", "c", "", false, "p", "", "c", "p", false));
        assertFalse(RecentScope.matchesTarget("p", "c", "", false, "q", "", "c", "p", false));
        assertFalse(RecentScope.matchesTarget("p", "c", "", false, "p", "", "c", "q", false));
        assertFalse(RecentScope.matchesTarget("p", "c", "", false, "p", "", "same-title-different-id", "p", false));
        assertFalse(RecentScope.matchesTarget("p", "c", "", false, "p", "", "c", "p", true));
    }
    @Test public void directChatsUseTheirOwnBotAndProject() {
        assertTrue(RecentScope.matchesTarget("direct_x", "", "b", true, "direct_x", "b", "", "", false));
        assertFalse(RecentScope.matchesTarget("direct_x", "", "b", true, "direct_x", "other", "", "", false));
        assertTrue(RecentScope.matchesTarget("p", "", "b", true, "p", "other", "", "", false));
    }
}
