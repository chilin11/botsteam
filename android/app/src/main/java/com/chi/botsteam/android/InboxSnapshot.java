package com.chi.botsteam.android;

import java.util.LinkedHashMap;
import java.util.Map;

/** UI-thread owned, one per project and kind. Event replay and delayed GETs may interleave. */
final class InboxSnapshot<T> {
    final Map<String, T> rows = new LinkedHashMap<>();
    boolean confirmed, failed;
    private boolean reading, queued, invalidated;

    boolean begin(boolean force) {
        if (reading) { queued |= force; return false; }
        reading = true; invalidated = false; return true;
    }

    /** A newer event or mutation result makes a previously started GET unsafe to apply. */
    void changed() {
        confirmed = false;
        if (reading) { invalidated = true; queued = true; }
    }

    /** Null means unavailable, never an authoritative empty list. Returns whether to re-read. */
    boolean finish(Map<String, T> replacement) {
        reading = false; failed = replacement == null;
        if (failed) confirmed = false;
        else if (!invalidated) {
            rows.clear(); rows.putAll(replacement); confirmed = true;
        }
        boolean again = queued; queued = false; return again;
    }
}
