package com.chi.botsteam.android;

import org.junit.Test;

import java.util.Arrays;
import java.util.Collections;
import java.util.List;

import static org.junit.Assert.*;

public class SshStateTest {
    private static SshState.Connection row(String authority, String stage) {
        return new SshState.Connection("conn_" + stage, "profile_1", authority, stage, "dev@host:22");
    }

    @Test public void connectedOnlyForThisAuthorityInStageReady() {
        List<SshState.Connection> rows = Arrays.asList(row("other", "ready"), row("mine", "ready"));
        assertEquals(SshState.Link.CONNECTED, SshState.link("mine", rows, false));
        assertEquals(SshState.Link.OFFLINE, SshState.link("mine", Collections.singletonList(row("other", "ready")), false));
        assertEquals(SshState.Link.OFFLINE, SshState.link("mine", Collections.singletonList(row("mine", "error")), false));
        assertEquals(SshState.Link.OFFLINE, SshState.link("mine", Collections.emptyList(), false));
        // A missing authority_id on the row (omitempty) never matches.
        assertEquals(SshState.Link.OFFLINE, SshState.link("mine", Collections.singletonList(row(null, "ready")), false));
    }

    @Test public void unknownUntilReadAndConnectingWhileInProgress() {
        assertEquals(SshState.Link.UNKNOWN, SshState.link("mine", null, false));
        assertEquals(SshState.Link.UNKNOWN, SshState.link("", Collections.singletonList(row("", "ready")), false));
        assertEquals(SshState.Link.CONNECTING, SshState.link("mine", null, true));
        assertEquals(SshState.Link.CONNECTING, SshState.link("mine", Collections.emptyList(), true));
        assertEquals(SshState.Link.CONNECTING, SshState.link("mine", Collections.singletonList(row("mine", "authenticating")), false));
        // A decision is waiting: not connected, and nothing is progressing by itself.
        assertEquals(SshState.Link.OFFLINE, SshState.link("mine", Collections.singletonList(row("mine", "awaiting_host_key")), false));
        // Ready wins over a local busy flag.
        assertEquals(SshState.Link.CONNECTED, SshState.link("mine", Collections.singletonList(row("mine", "ready")), true));
    }

    @Test public void matchPrefersTheReadyRow() {
        List<SshState.Connection> rows = Arrays.asList(row("mine", "error"), row("mine", "ready"), row("other", "ready"));
        assertEquals("conn_ready", SshState.match("mine", rows).id);
        assertEquals("conn_error", SshState.match("mine", rows.subList(0, 1)).id);
        assertNull(SshState.match("absent", rows));
        assertNull(SshState.match("", rows));
        assertNull(SshState.match("mine", null));
    }

    @Test public void pollingStopsAtResultsAndDecisions() {
        for (String stage : new String[]{"ready", "awaiting_host_key", "awaiting_install", "error", "blocked", "lost", "disconnected"}) assertTrue(stage, SshState.settled(stage));
        for (String stage : new String[]{"verifying", "authenticating", "checking", "installing", "", null}) assertFalse(String.valueOf(stage), SshState.settled(stage));
        assertTrue(SshState.failed("blocked"));
        assertFalse(SshState.failed("ready"));
        assertFalse(SshState.failed("awaiting_install"));
    }

    @Test public void hostKeyChangedOnlyWhenAPinnedKeyDiffers() {
        assertFalse(SshState.hostKeyChanged("SHA256:new", Collections.emptyList()));
        assertFalse(SshState.hostKeyChanged("SHA256:new", null));
        assertFalse(SshState.hostKeyChanged("SHA256:a", Arrays.asList("SHA256:b", "SHA256:a")));
        assertTrue(SshState.hostKeyChanged("SHA256:new", Collections.singletonList("SHA256:old")));
        assertTrue(SshState.hostKeyChanged(null, Collections.singletonList("SHA256:old")));
        // No normalisation: a near match is still a change.
        assertTrue(SshState.hostKeyChanged("sha256:old", Collections.singletonList("SHA256:old")));
    }

    @Test public void reconnectOutcomes() {
        assertEquals(SshState.Kind.READY, SshState.outcome(200, "ready", "", "", "", "").kind);
        SshState.Outcome credential = SshState.outcome(409, "needs_credential", "profile_9", "", "", "SSH not connected: SSH login needs your password");
        assertEquals(SshState.Kind.NEEDS_CREDENTIAL, credential.kind);
        assertEquals("profile_9", credential.profile);
        SshState.Outcome key = SshState.outcome(409, "needs_decision", "", "conn_1", "awaiting_host_key", "x");
        assertEquals(SshState.Kind.HOST_KEY, key.kind);
        assertEquals("conn_1", key.connection);
        assertEquals(SshState.Kind.INSTALL, SshState.outcome(409, "needs_decision", "", "conn_1", "awaiting_install", "x").kind);
        assertEquals(SshState.Kind.VAULT_UNAVAILABLE, SshState.outcome(502, "offline", "", "", "", "SSH not connected: secure desktop credential storage unavailable").kind);
        SshState.Outcome offline = SshState.outcome(502, "offline", "", "", "", "SSH not connected: dial tcp: timeout");
        assertEquals(SshState.Kind.OFFLINE, offline.kind);
        assertEquals("SSH not connected: dial tcp: timeout", offline.error);
    }

    @Test public void unexpectedReconnectAnswersAreNeverReady() {
        assertEquals(SshState.Kind.OFFLINE, SshState.outcome(200, "", "", "", "", "").kind);
        assertEquals(SshState.Kind.OFFLINE, SshState.outcome(409, "ready", "", "", "", "").kind);
        // A decision without a connection or with an unknown stage cannot be shown.
        assertEquals(SshState.Kind.OFFLINE, SshState.outcome(409, "needs_decision", "", "", "awaiting_host_key", "x").kind);
        assertEquals(SshState.Kind.OFFLINE, SshState.outcome(409, "needs_decision", "", "conn_1", "something_new", "x").kind);
        assertEquals("HTTP 502", SshState.outcome(502, "offline", "", "", "", null).error);
    }

    @Test public void failureTextClassification() {
        assertTrue(SshState.credentialReason("ssh: no saved SSH password for this host"));
        assertTrue(SshState.credentialReason("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password]"));
        assertFalse(SshState.credentialReason("dial tcp 10.0.0.2:22: i/o timeout"));
        assertFalse(SshState.credentialReason(null));
        assertTrue(SshState.vaultUnavailable("secure desktop credential storage unavailable"));
        assertFalse(SshState.vaultUnavailable("offline"));
        assertTrue(SshState.offlineSummary("SSH not connected: reconnect and continue"));
        assertTrue(SshState.offlineSummary("  SSH not connected"));
        assertFalse(SshState.offlineSummary("The SSH not connected case"));
        assertFalse(SshState.offlineSummary(null));
        assertTrue(SshState.remote("ssh"));
        assertFalse(SshState.remote("local"));
        assertFalse(SshState.remote(null));
    }

    @Test public void secretsAreBoundedInBytesAndNeverAltered() {
        assertFalse(SshState.secretFits("", SshState.SUDO_LIMIT));
        assertFalse(SshState.secretFits(null, SshState.SUDO_LIMIT));
        assertTrue(SshState.secretFits(" spaced ", SshState.SUDO_LIMIT));
        assertTrue(SshState.secretFits(new String(new char[1024]).replace('\0', 'a'), SshState.SUDO_LIMIT));
        assertFalse(SshState.secretFits(new String(new char[1025]).replace('\0', 'a'), SshState.SUDO_LIMIT));
        // 400 three-byte characters are 1200 bytes.
        assertFalse(SshState.secretFits(new String(new char[400]).replace('\0', '密'), SshState.SUDO_LIMIT));
        assertTrue(SshState.secretFits(new String(new char[400]).replace('\0', '密'), SshState.SECRET_LIMIT));
        assertEquals(64 * 1024, SshState.SECRET_LIMIT);
    }

    @Test public void displayTextIsBoundedAndPlain() {
        assertEquals("sudo apt\tupdate\nnext", SshState.bounded("sudo apt\tupdate\nnext", 100));
        assertEquals("ab", SshState.bounded("a\u0007\u001b\rb", 100));
        assertEquals("abc…", SshState.bounded("abcdef", 3));
        assertEquals("", SshState.bounded(null, 10));
        assertEquals("dev@host:2222", SshState.account("dev", "host", 2222));
        assertEquals("dev@host", SshState.account("dev", "host", 0));
    }
}
