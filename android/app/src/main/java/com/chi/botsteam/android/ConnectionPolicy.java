package com.chi.botsteam.android;

import java.io.IOException;
import java.io.InterruptedIOException;
import java.net.ConnectException;
import java.net.NoRouteToHostException;
import java.net.SocketTimeoutException;
import java.net.UnknownHostException;

/** UI-thread-owned foreground connection policy, independent of Android/networking. */
final class ConnectionPolicy {
    enum State { PAUSED, RECONNECTING, LIVE, FAILED }

    /** Why a sign-in or request failed; decides the message and whether waiting can help. */
    enum Problem {
        /** The server answered and refused (Token, remote access switch, pairing, 4xx). */
        REJECTED,
        /** TLS certificate or hostname verification failed. Never retried automatically. */
        CERTIFICATE,
        /** DNS could not resolve the name (often: no network yet). */
        NO_ADDRESS,
        /** Nothing accepted the connection: computer asleep, App closed, other network. */
        UNREACHABLE,
        /** Connected or connecting, but no answer in time. */
        TIMEOUT,
        /** A tunnel/proxy answered for a computer that is offline (502/503/504/52x/530). */
        SERVER_DOWN,
        /** Any other network interruption (reset, closed, lost). */
        NETWORK
    }

    private static final long[] BACKOFF_MS = {1000, 2000, 4000, 8000, 15000, 30000};
    private static final long[] RESTORE_MS = {2000, 4000, 8000, 15000, 30000};
    private int failures;
    private State state = State.PAUSED;

    State state() { return state; }
    void reset() { failures = 0; state = State.PAUSED; }
    void starting() { if (state != State.FAILED) state = State.RECONNECTING; }
    void ready() { failures = 0; state = State.LIVE; }
    void pause() { if (state != State.FAILED) state = State.PAUSED; }
    void fail() { state = State.FAILED; }
    long disconnected() {
        state = State.RECONNECTING;
        long delay = BACKOFF_MS[Math.min(failures, BACKOFF_MS.length - 1)];
        if (failures < BACKOFF_MS.length - 1) failures++;
        return delay;
    }
    /** The device got (another) network: the next reconnect starts from the shortest delay. */
    void networkReturned() { failures = 0; }
    long pollDelay(boolean running) { return snapshotDelay(state == State.LIVE, running); }
    static long snapshotDelay(boolean live, boolean running) { return live ? (running ? 15000 : 60000) : 6000; }

    /** Delay before automatic sign-in attempt number {@code attempt} (1-based) with saved credentials. */
    static long restoreDelay(int attempt) { return RESTORE_MS[Math.max(0, Math.min(attempt - 1, RESTORE_MS.length - 1))]; }

    static Problem classify(Throwable error) {
        if (error instanceof ApiClient.Failure) {
            ApiClient.Failure failure = (ApiClient.Failure) error;
            if (failure.status > 0) return serverStatus(failure.status);
            if (failure.transport) return failure.getMessage() != null && failure.getMessage().contains("timed out") ? Problem.TIMEOUT : Problem.NETWORK;
            return failure.getMessage() != null && failure.getMessage().startsWith("HTTPS certificate") ? Problem.CERTIFICATE : Problem.REJECTED;
        }
        if (error instanceof NativeClient.PairRejected) return serverStatus(((NativeClient.PairRejected) error).status);
        if (error instanceof NativeClient.Failure) {
            int status = ((NativeClient.Failure) error).status;
            if (status > 0) return serverStatus(status);
            return error.getMessage() != null && error.getMessage().startsWith("The request timed out") ? Problem.TIMEOUT : Problem.REJECTED;
        }
        if (error instanceof javax.net.ssl.SSLHandshakeException || error instanceof javax.net.ssl.SSLPeerUnverifiedException) return Problem.CERTIFICATE;
        if (error instanceof UnknownHostException) return Problem.NO_ADDRESS;
        if (error instanceof ConnectException || error instanceof NoRouteToHostException) return Problem.UNREACHABLE;
        if (error instanceof SocketTimeoutException) return Problem.TIMEOUT;
        if (error instanceof InterruptedIOException && error.getMessage() != null && error.getMessage().contains("timeout")) return Problem.TIMEOUT;
        if (error instanceof IOException) return Problem.NETWORK;
        return Problem.REJECTED;
    }

    private static Problem serverStatus(int status) {
        return status == 502 || status == 503 || status == 504 || (status >= 520 && status <= 530) ? Problem.SERVER_DOWN : Problem.REJECTED;
    }

    /** Waiting and trying again can fix it without the user changing anything. */
    static boolean retryable(Problem problem) {
        return problem != Problem.REJECTED && problem != Problem.CERTIFICATE;
    }
}
