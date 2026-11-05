package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class ConnectionPolicyTest {
    @Test public void cappedBackoffAndReadyReset() {
        ConnectionPolicy policy = new ConnectionPolicy(); policy.starting();
        for (long expected : new long[]{1000, 2000, 4000, 8000, 15000, 30000, 30000, 30000}) assertEquals(expected, policy.disconnected());
        assertEquals(ConnectionPolicy.State.RECONNECTING, policy.state());
        policy.ready(); assertEquals(ConnectionPolicy.State.LIVE, policy.state()); assertEquals(1000, policy.disconnected());
    }
    @Test public void liveAdaptiveSnapshotAndFallback() {
        ConnectionPolicy policy = new ConnectionPolicy(); assertEquals(6000, policy.pollDelay(false));
        policy.starting(); assertEquals(6000, policy.pollDelay(true));
        policy.ready(); assertEquals(15000, policy.pollDelay(true)); assertEquals(60000, policy.pollDelay(false));
        policy.disconnected(); assertEquals(6000, policy.pollDelay(false));
    }
    @Test public void pauseKeepsBackoffAndTerminalFailureCannotRestart() {
        ConnectionPolicy policy = new ConnectionPolicy(); assertEquals(1000, policy.disconnected());
        policy.pause(); policy.starting(); assertEquals(2000, policy.disconnected());
        policy.fail(); policy.pause(); policy.starting(); assertEquals(ConnectionPolicy.State.FAILED, policy.state());
        assertEquals(6000, policy.pollDelay(true)); policy.reset(); policy.starting(); assertEquals(1000, policy.disconnected());
    }
}
