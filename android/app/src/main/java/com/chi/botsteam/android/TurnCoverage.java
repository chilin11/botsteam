package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Predicate;

/**
 * What is held of each turn, and up to which event: K[root]. The chat's own cursor C only says what
 * the stream delivered; a turn read on its own (load earlier, a refresh) may be ahead of it.
 */
final class TurnCoverage {
    static final class Turn {
        /** K at the last snapshot, and now with the live events applied since. */
        long base, through;
        boolean complete = true;
        /** Last event that spanned a snapshot's edge: its text is missing until a read reaches this far. 0 when none is. */
        long lost;
        List<StreamEvent> events = new ArrayList<>();
        private long bytes;
        void add(StreamEvent event) {
            events.add(event); bytes += 256 + 2L * event.payload.length(); through = Math.max(through, event.id);
            if (event.type.equals("mobile_event_omitted")) complete = false;
        }
    }
    private final Map<String, Turn> turns = new HashMap<>();

    Turn get(String root) { return turns.get(root); }
    /** A turn that began after the cursor has no earlier events, so the stream alone covers it. */
    Turn open(String root) { return turns.computeIfAbsent(root, ignored -> new Turn()); }
    void put(String root, Turn turn) { turns.put(root, turn); }
    void retain(Predicate<String> held) { turns.keySet().removeIf(root -> !held.test(root)); }
    boolean complete(String root) { Turn turn = turns.get(root); return turn == null || turn.complete; }
    boolean incomplete() { for (Turn turn : turns.values()) if (!turn.complete) return true; return false; }
    List<String> stale() { List<String> out = new ArrayList<>(); for (Map.Entry<String, Turn> turn : turns.entrySet()) if (turn.getValue().lost > 0) out.add(turn.getKey()); return out; }
    long bytes() { long total = 0; for (Turn turn : turns.values()) total += turn.bytes; return total; }
}
