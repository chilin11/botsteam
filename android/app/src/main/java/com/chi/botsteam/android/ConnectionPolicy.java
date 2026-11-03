package com.chi.botsteam.android;

/** UI-thread-owned foreground connection policy, independent of Android/networking. */
final class ConnectionPolicy {
    enum State { PAUSED, RECONNECTING, LIVE, FAILED }
    private static final long[] BACKOFF_MS = {1000, 2000, 4000, 8000, 15000, 30000};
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
    long pollDelay(boolean running) { return snapshotDelay(state == State.LIVE, running); }
    static long snapshotDelay(boolean live, boolean running) { return live ? (running ? 15000 : 60000) : 6000; }
}
