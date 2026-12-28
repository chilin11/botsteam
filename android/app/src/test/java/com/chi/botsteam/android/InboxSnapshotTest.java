package com.chi.botsteam.android;

import org.junit.Test;
import java.util.Collections;
import static org.junit.Assert.*;

public final class InboxSnapshotTest {
    @Test public void failureKeepsLastConfirmedCardsButDisablesSubmission() {
        InboxSnapshot<String> inbox = new InboxSnapshot<>();
        assertTrue(inbox.begin(false)); assertFalse(inbox.finish(Collections.singletonMap("id", "pending")));
        assertTrue(inbox.confirmed); assertTrue(inbox.begin(false)); assertFalse(inbox.finish(null));
        assertFalse(inbox.confirmed); assertTrue(inbox.failed); assertEquals("pending", inbox.rows.get("id"));
        assertTrue(inbox.begin(false)); assertFalse(inbox.finish(Collections.emptyMap()));
        assertTrue(inbox.confirmed); assertFalse(inbox.failed); assertTrue(inbox.rows.isEmpty());
    }

    @Test public void lateSnapshotCannotEraseAnEventOrResurrectAnAcknowledgedPrompt() {
        InboxSnapshot<String> inbox = new InboxSnapshot<>();
        assertTrue(inbox.begin(false)); inbox.changed(); inbox.rows.put("id", "new event");
        assertTrue(inbox.finish(Collections.emptyMap())); assertFalse(inbox.confirmed);
        assertEquals("new event", inbox.rows.get("id"));
        assertTrue(inbox.begin(false)); inbox.changed(); inbox.rows.remove("id");
        assertTrue(inbox.finish(Collections.singletonMap("id", "stale"))); assertFalse(inbox.confirmed);
        assertTrue(inbox.rows.isEmpty());
    }

    @Test public void navigationJoinsAndForcedReadCoalesces() {
        InboxSnapshot<String> inbox = new InboxSnapshot<>();
        assertTrue(inbox.begin(false)); assertFalse(inbox.begin(false)); assertFalse(inbox.finish(Collections.emptyMap()));
        assertTrue(inbox.begin(false)); assertFalse(inbox.begin(true)); assertFalse(inbox.begin(true));
        assertTrue(inbox.finish(Collections.emptyMap()));
        assertTrue(inbox.begin(false)); assertFalse(inbox.finish(Collections.emptyMap()));
    }

    private static java.time.Instant at(long millis) { return java.time.Instant.ofEpochMilli(millis); }
    @Test public void aSlowFirstReadIsFreshFromItsAnswer() {
        InboxSnapshot<String> inbox = new InboxSnapshot<>(); assertTrue("never read", inbox.due(0));
        assertTrue(inbox.begin(false, 1_000_000)); assertFalse("joined, not doubled", inbox.due(1_000)); inbox.finish(Collections.emptyMap(), 12_000); // took 12 seconds
        assertFalse("switching chats right after", inbox.due(12_100)); assertFalse(inbox.due(12_000 + InboxSnapshot.FRESH_MS - 1)); assertTrue(inbox.due(12_000 + InboxSnapshot.FRESH_MS));
        inbox.begin(false, 1_000_000); inbox.finish(null, 30_000); assertTrue("a failure is read again", inbox.due(30_001));
    }
    @Test public void replayedHistoryDoesNotReadTheInboxAgain() {
        InboxSnapshot<String> inbox = new InboxSnapshot<>(); assertTrue("nothing read yet", inbox.event(at(1)));
        inbox.begin(false, 1_000_000); assertFalse("already in the answer under way", inbox.event(at(900_000))); assertFalse(inbox.finish(Collections.emptyMap(), 5)); assertTrue(inbox.confirmed);
        assertFalse(inbox.event(at(990_000))); assertTrue(inbox.confirmed); assertTrue("too close to tell apart", inbox.event(at(998_000))); assertFalse(inbox.confirmed);
        assertTrue("unconfirmed: everything counts", inbox.event(at(1))); inbox.begin(false, 1_000_000); inbox.finish(Collections.emptyMap(), 6); assertTrue("no time given", inbox.event(null));
    }
    /** SmokeTestRunner chatRead: A opens with a stalled questions read, then B of the same project opens and replays its history. */
    @Test public void openingAnotherChatOfTheProjectReusesItsInbox() throws Exception {
        ChatCache chats = new ChatCache(); ChatState a = chats.open("p", "a"); int[] reads = {0};
        java.util.function.LongConsumer join = now -> { if (a.questions.due(now) && a.questions.begin(false, 1_800_000_000_000L)) reads[0]++; };
        join.accept(0); a.questions.finish(Collections.emptyMap(), 9_000); join.accept(9_000); // stream_ready of A
        ChatState b = chats.open("p", "b"); assertSame(a.questions, b.questions); join.accept(9_400); // enterChat
        b.event(new org.json.JSONObject().put("id", 1).put("task_id", "t").put("run_id", "r").put("type", "question_requested").put("payload", "{\"id\":\"old\"}").put("created_at", "2026-01-01T00:00:00Z"));
        join.accept(9_800); assertEquals("Switch duplicated project inbox", 1, reads[0]); assertTrue(b.questions.rows.isEmpty());
        b.event(new org.json.JSONObject().put("id", 2).put("task_id", "t").put("run_id", "r").put("type", "question_requested").put("payload", "{\"id\":\"new\"}").put("created_at", "2027-02-01T00:00:00Z"));
        join.accept(9_900); assertEquals("a real new question is read", 2, reads[0]); assertTrue(b.questions.rows.containsKey("new"));
    }

    /** Project A's read is under way, project B opens, the answer arrives there, then A opens again (ChatCache keeps A's inbox). */
    @Test public void leavingTheProjectDuringAReadDoesNotLockItsInbox() {
        ChatCache chats = new ChatCache(); ChatState a = chats.open("a", "c"); InboxSnapshot<org.json.JSONObject> inbox = a.permissions;
        inbox.rows.put("p", new org.json.JSONObject()); assertTrue(inbox.begin(false)); inbox.changed(); chats.open("b", "c"); inbox.abort();
        assertFalse(inbox.confirmed); assertTrue("cards stay, undecidable", inbox.rows.containsKey("p")); assertSame(inbox, chats.open("a", "c").permissions);
        inbox.changed(); assertTrue(inbox.due(0)); assertTrue("read again", inbox.begin(false)); assertFalse("nothing left over from the first read", inbox.finish(Collections.emptyMap(), 1));
        assertTrue(inbox.confirmed && inbox.rows.isEmpty());
    }
    @Test public void onlyACompleteAnswerOfThisProjectIsAnInbox() throws Exception {
        assertTrue(ChatState.ProjectData.rows(new org.json.JSONArray(), "p").isEmpty());
        assertEquals(1, ChatState.ProjectData.rows(new org.json.JSONArray("[{\"id\":\"1\",\"task_id\":\"t\",\"status\":\"pending\",\"project_id\":\"p\"}]"), "p").size());
        for (String bad : new String[]{"[{\"id\":\"1\",\"task_id\":\"t\",\"status\":\"pending\",\"project_id\":\"q\"}]", "[{\"id\":\"1\",\"status\":\"pending\"}]", "[{\"id\":\"1\",\"task_id\":\"t\",\"status\":\"a\"},{\"id\":\"1\",\"task_id\":\"t\",\"status\":\"a\"}]"})
            assertThrows(java.io.IOException.class, () -> ChatState.ProjectData.rows(new org.json.JSONArray(bad), "p"));
    }
}
