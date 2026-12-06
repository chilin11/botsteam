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
}
