package com.chi.botsteam.android;

import java.util.HashSet;
import java.util.Set;

/** Replaces one turn's transcript with a snapshot's, keeping the live events that are newer than it. */
final class ReplayProjection {
    private ReplayProjection() {}

    static void replace(ChatState chat, TurnCoverage coverage, MobileSyncProtocol.Turn next) {
        TurnCoverage.Turn old = coverage.get(next.root), turn = new TurnCoverage.Turn();
        if (old != null && next.through < old.base) return; // an older answer that arrived late
        turn.complete = next.complete;
        for (StreamEvent event : next.events) turn.add(event);
        turn.base = next.through;
        if (old != null && old.lost > next.through) turn.lost = old.lost;
        if (old != null) for (StreamEvent event : old.events) {
            if (event.id <= next.through) continue;
            // Merged text cannot be cut at the snapshot's edge: read the turn once more instead of repeating or losing words.
            if (event.first <= next.through) turn.lost = Math.max(turn.lost, event.id); else turn.add(event);
        }
        turn.through = Math.max(next.through, old == null ? 0 : old.through);
        Set<String> owned = new HashSet<>();
        for (String task : chat.tasks.keySet()) if (chat.root(task).equals(next.root)) owned.add(task);
        for (StreamEvent event : turn.events) owned.add(event.task);
        if (old != null) for (StreamEvent event : old.events) owned.add(event.task);
        chat.replay(owned, turn.events);
        coverage.put(next.root, turn);
    }
}
