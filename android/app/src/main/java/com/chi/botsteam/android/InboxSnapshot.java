package com.chi.botsteam.android;

import java.util.LinkedHashMap;
import java.util.Map;

/** UI-thread owned, one per project and kind. Event replay and delayed GETs may interleave. */
final class InboxSnapshot<T> {
    final Map<String, T> rows = new LinkedHashMap<>();
    boolean confirmed, failed;
    private boolean reading, queued, invalidated;
    /** How long an answer is good for when nothing says it changed: the shortest ordinary poll. */
    static final long FRESH_MS = 15_000;
    /** The two clocks may disagree by this much (the computer's is only known to the second). */
    private static final long SKEW_MS = 5_000;
    private long asked, answered = Long.MIN_VALUE / 2;

    boolean begin(boolean force) { return begin(force, 0); }
    /** serverNow is the computer's time as this read is sent. */
    boolean begin(boolean force, long serverNow) {
        if (reading) { queued |= force; return false; }
        reading = true; invalidated = false; asked = serverNow; return true;
    }
    /**
     * Whether opening another chat of this project needs a new read. Age counts from the answer: a
     * slow first read must not look old the moment it arrives. A read under way is joined.
     */
    boolean due(long now) { return !reading && (!confirmed || failed || now - answered >= FRESH_MS); }

    /**
     * One prompt event, live or replayed. History older than the read we hold or await is already in
     * it, so replaying another chat does not ask again. Returns whether the event is news.
     */
    boolean event(java.time.Instant at) {
        if ((reading || confirmed) && at != null && at.toEpochMilli() < asked - SKEW_MS) return false;
        changed(); return true;
    }

    /** A newer event or mutation result makes a previously started GET unsafe to apply. */
    void changed() {
        confirmed = false;
        if (reading) { invalidated = true; queued = true; }
    }

    /** The read under way will not be applied (its project was left): the next visit must be able to read again. */
    void abort() { reading = queued = invalidated = false; confirmed = false; }

    /** Null means unavailable, never an authoritative empty list. Returns whether to re-read. */
    boolean finish(Map<String, T> replacement) { return finish(replacement, 0); }
    boolean finish(Map<String, T> replacement, long now) {
        reading = false; if (replacement != null) answered = now; failed = replacement == null;
        if (failed) confirmed = false;
        else if (!invalidated) {
            rows.clear(); rows.putAll(replacement); confirmed = true;
        }
        boolean again = queued; queued = false; return again;
    }
}
