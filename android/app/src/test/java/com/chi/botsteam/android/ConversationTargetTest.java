package com.chi.botsteam.android;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNull;

import java.util.Arrays;
import java.util.Collections;
import org.junit.Test;

public class ConversationTargetTest {
    private static ConversationTarget.Round root(String conversation, String at, String mode, String bot) {
        return new ConversationTarget.Round("", "project", conversation, at, mode, bot);
    }

    @Test public void singleBotRoundOnDesktopOpensWithThatBotOnThePhone() {
        // The reported case: the app's last round in this thread was a single-Bot chat.
        assertEquals("bot_frontend", ConversationTarget.latest(Arrays.asList(
                root("c1", "2026-12-07T09:00:00Z", "leader", "bot_leader"),
                root("c1", "2026-12-07T10:00:00Z", "direct", "bot_frontend")), "c1"));
    }

    @Test public void newestRoundWinsAndTeamRoundsMeanTeam() {
        assertEquals(ConversationTarget.TEAM, ConversationTarget.latest(Arrays.asList(
                root("c1", "2026-12-07T10:00:00Z", "direct", "bot_frontend"),
                root("c1", "2026-12-07T11:00:00Z", "leader", "bot_leader")), "c1"));
    }

    @Test public void membersOtherThreadsAndDirectChannelDoNotDecide() {
        assertEquals("bot_backend", ConversationTarget.latest(Arrays.asList(
                root("c1", "2026-12-07T10:00:00Z", "direct", "bot_backend"),
                new ConversationTarget.Round("root", "project", "c1", "2026-12-07T12:00:00Z", "direct", "bot_qa"),
                root("c2", "2026-12-07T13:00:00Z", "leader", "bot_leader"),
                new ConversationTarget.Round("", "direct", "", "2026-12-07T14:00:00Z", "direct", "bot_other")), "c1"));
    }

    @Test public void continuationHonoursAChangedBotButNeverMovesPrivateChats() {
        assertEquals("new", ConversationTarget.continuation("old", "new", false, ""));
        assertEquals("old", ConversationTarget.continuation("old", "new", true, ""));
        assertEquals("old", ConversationTarget.continuation("old", "new", false, "old"));
        assertEquals("old", ConversationTarget.continuation("old", "team", false, ""));
        assertEquals("old", ConversationTarget.continuation("old", null, false, ""));
    }

    @Test public void newerRootReleasesStaleChoiceUnlessThereIsADraft() {
        assertEquals(true, ConversationTarget.stillSelected("a", "a", false));
        assertEquals(false, ConversationTarget.stillSelected("a", "b", false));
        assertEquals(true, ConversationTarget.stillSelected("a", "b", true));
        assertEquals(true, ConversationTarget.stillSelected(null, "a", false));
    }

    @Test public void unknownHistoryHasNoDefault() {
        assertNull(ConversationTarget.latest(Collections.emptyList(), "c1"));
        assertEquals(ConversationTarget.TEAM, ConversationTarget.latest(Collections.singletonList(root("c1", "2026-12-07T10:00:00Z", "direct", "")), "c1"));
    }
}
