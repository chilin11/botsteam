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
    @Test public void networkReturnRestartsBackoffWithoutChangingState() {
        ConnectionPolicy policy = new ConnectionPolicy();
        policy.disconnected(); policy.disconnected(); policy.disconnected();
        policy.networkReturned(); assertEquals(ConnectionPolicy.State.RECONNECTING, policy.state());
        assertEquals(1000, policy.disconnected());
        policy.fail(); policy.networkReturned(); assertEquals("network return must not clear a terminal failure", ConnectionPolicy.State.FAILED, policy.state());
    }
    @Test public void restoreBackoffIsBoundedAndPositive() {
        assertEquals(2000, ConnectionPolicy.restoreDelay(0));
        assertEquals(2000, ConnectionPolicy.restoreDelay(1));
        assertEquals(4000, ConnectionPolicy.restoreDelay(2));
        assertEquals(30000, ConnectionPolicy.restoreDelay(5));
        assertEquals(30000, ConnectionPolicy.restoreDelay(500));
    }
    @Test public void classifiesNetworkFailuresAsRetryable() {
        assertProblem(ConnectionPolicy.Problem.UNREACHABLE, new java.net.ConnectException("refused"));
        assertProblem(ConnectionPolicy.Problem.UNREACHABLE, new java.net.NoRouteToHostException("route"));
        assertProblem(ConnectionPolicy.Problem.NO_ADDRESS, new java.net.UnknownHostException("bots.example.com"));
        assertProblem(ConnectionPolicy.Problem.TIMEOUT, new java.net.SocketTimeoutException("read"));
        assertProblem(ConnectionPolicy.Problem.NETWORK, new java.io.EOFException());
        assertProblem(ConnectionPolicy.Problem.NETWORK, new ApiClient.Failure(0, "The HTTPS API connection failed.", "", true));
        assertProblem(ConnectionPolicy.Problem.TIMEOUT, new ApiClient.Failure(0, "The API request timed out.", "", true));
        // A tunnel/proxy answering for an offline computer.
        for (int status : new int[]{502, 503, 504, 521, 522, 530}) assertProblem(ConnectionPolicy.Problem.SERVER_DOWN, new ApiClient.Failure(status, "x"));
        assertProblem(ConnectionPolicy.Problem.SERVER_DOWN, new NativeClient.Failure(502, "x"));
        for (ConnectionPolicy.Problem problem : new ConnectionPolicy.Problem[]{ConnectionPolicy.Problem.UNREACHABLE, ConnectionPolicy.Problem.NO_ADDRESS,
                ConnectionPolicy.Problem.TIMEOUT, ConnectionPolicy.Problem.NETWORK, ConnectionPolicy.Problem.SERVER_DOWN}) assertTrue(problem.name(), ConnectionPolicy.retryable(problem));
    }
    @Test public void rejectionsAndCertificatesAreNeverRetried() {
        assertProblem(ConnectionPolicy.Problem.REJECTED, new ApiClient.Failure(401, "x"));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new ApiClient.Failure(403, "x"));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new ApiClient.Failure(500, "x"));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new NativeClient.Failure(401, "x"));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new NativeClient.Failure(429, "x"));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new NativeClient.PairRejected(409));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new NativeClient.Failure("The server did not return a JSON login response."));
        assertProblem(ConnectionPolicy.Problem.REJECTED, new ApiClient.Failure(0, "The server returned an invalid JSON response."));
        assertProblem(ConnectionPolicy.Problem.CERTIFICATE, new javax.net.ssl.SSLHandshakeException("untrusted"));
        assertProblem(ConnectionPolicy.Problem.CERTIFICATE, new javax.net.ssl.SSLPeerUnverifiedException("hostname"));
        assertProblem(ConnectionPolicy.Problem.CERTIFICATE, new ApiClient.Failure(0, "HTTPS certificate verification failed.", "", false));
        assertFalse(ConnectionPolicy.retryable(ConnectionPolicy.Problem.REJECTED));
        assertFalse(ConnectionPolicy.retryable(ConnectionPolicy.Problem.CERTIFICATE));
    }
    private static void assertProblem(ConnectionPolicy.Problem expected, Exception error) {
        assertEquals(error.getClass().getSimpleName() + ": " + error.getMessage(), expected, ConnectionPolicy.classify(error));
    }
    @Test public void failedRequestsAreExplained() {
        assertTrue(ConnectionPolicy.message(new ApiClient.Failure(404, "x", "{\"code\":\"scope_not_found\"}"), false, false, false).contains("no longer exists")); assertEquals("Server rejected the request (HTTP 502)", ConnectionPolicy.message(new ApiClient.Failure(502, "x"), false, false, false));
        assertTrue(ConnectionPolicy.message(new ApiClient.Failure(403, "x"), false, true, false).startsWith("操作被拒绝")); assertTrue(ConnectionPolicy.message(new ApiClient.Failure(422, "x", "{\"code\":\"turn_too_large\"}"), false, false, false).contains("8 MB"));
        assertTrue(ConnectionPolicy.message(new java.io.IOException("reset"), false, false, false).contains("syncs again")); assertTrue(ConnectionPolicy.message(new java.io.IOException("reset"), true, false, false).endsWith("before retrying."));
    }
}
