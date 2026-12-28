package com.chi.botsteam.android;

/**
 * When the visible sidebar reads its lists again and which ones. Events ask for the open tab only,
 * coalesced and spaced; a slow full read covers what no event reaches (other projects, the desktop
 * app's own changes). The Bot list is large and rarely changes, so it has its own, slower pace.
 */
final class ListRefresh {
    static final long FALLBACK_MS = 30_000, RETRY_MS = 8_000, SETTLE_MS = 500, MIN_GAP_MS = 5_000, BOTS_MS = 300_000, BOTS_TAB_MS = 25_000;
    static final int RECENT = 0, PROJECTS = 1, BOTS = 2;
    private static final long NEVER = Long.MIN_VALUE / 2;

    static final class Plan {
        final boolean projects, conversations, bots, status;
        Plan(boolean projects, boolean conversations, boolean bots, boolean status) { this.projects = projects; this.conversations = conversations; this.bots = bots; this.status = status; }
        boolean empty() { return !projects && !conversations && !bots && !status; }
    }
    private long started = NEVER, fullAt = NEVER, botsAt = NEVER, hintAt = NEVER;

    void reset() { started = fullAt = botsAt = hintAt = NEVER; }
    /** An event may have changed a list. Returns the delay of the read it asks for; later events join it. */
    long hint(long now) {
        if (hintAt == NEVER) hintAt = Math.max(now + SETTLE_MS, started + MIN_GAP_MS);
        return Math.max(0, hintAt - now);
    }
    /** A read starts now: everything when it was asked for directly or is due anyway, else the open tab. */
    Plan begin(long now, int tab) {
        boolean full = hintAt == NEVER || now - fullAt >= FALLBACK_MS;
        hintAt = NEVER; started = now;
        if (full) fullAt = now;
        boolean bots = (full || tab == BOTS) && now - botsAt >= (tab == BOTS ? BOTS_TAB_MS : BOTS_MS);
        if (bots) botsAt = now;
        return new Plan(full || tab == PROJECTS, tab == PROJECTS, bots, full || tab != RECENT);
    }
    /** Delay until the next read after one ended. Events seen meanwhile come first. */
    long next(long now, boolean failed) {
        if (failed) botsAt = NEVER;
        if (hintAt != NEVER) return hint(now);
        return failed ? RETRY_MS : Math.max(RETRY_MS, fullAt + FALLBACK_MS - now);
    }
}
