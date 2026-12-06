package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;

/**
 * Token usage of one conversation as reported by GET /api/tasks/{root}/conversation-usage.
 * Pure data and arithmetic (no JSON, no views): the server decides what counts; this class only
 * adds up rounds the server reported as settled and never turns "unknown" into a number.
 * Round speed is a separate measurement; it never changes the token and cache figures.
 */
final class UsageModel {
    private UsageModel() {}

    /** Usage, never context-window occupancy or a bill. Every field is a real non-negative count. */
    static final class Tokens {
        static final Tokens ZERO = new Tokens(0, 0, 0, 0);
        final long input, output, cacheRead, cacheWrite, total;
        Tokens(long input, long output, long cacheRead, long cacheWrite) {
            this.input = input; this.output = output; this.cacheRead = cacheRead; this.cacheWrite = cacheWrite;
            this.total = input + output + cacheRead + cacheWrite;
        }
        /** Null unless all four parts are valid counts and agree with the reported total. */
        static Tokens of(long input, long output, long cacheRead, long cacheWrite, long total) {
            long limit = 1_000_000_000_000L;
            if (input < 0 || output < 0 || cacheRead < 0 || cacheWrite < 0 || input > limit || output > limit || cacheRead > limit || cacheWrite > limit) return null;
            return input + output + cacheRead + cacheWrite == total ? new Tokens(input, output, cacheRead, cacheWrite) : null;
        }
        Tokens plus(Tokens other) {
            return new Tokens(input + other.input, output + other.output, cacheRead + other.cacheRead, cacheWrite + other.cacheWrite);
        }
        /**
         * Cache rate in percent: cache read ÷ (input + cache read + cache write), the same rule as the
         * desktop app. -1 without prompt tokens; a partial hit never rounds to 0 or 100.
         */
        int cacheRate() {
            long prompt = input + cacheRead + cacheWrite;
            if (prompt <= 0) return -1;
            int percent = (int) Math.round(cacheRead * 100.0 / prompt);
            return cacheRead > 0 && cacheRead < prompt ? Math.max(1, Math.min(99, percent)) : percent;
        }
    }

    /** Paired output tokens / model time, not the elapsed time of the round. */
    static final class Speed {
        final long perSecond;
        final boolean partial;
        private Speed(long rate, boolean partial) { this.perSecond = rate; this.partial = partial; }
        static Speed of(long output, long durationMs, long calls, boolean partial) {
            if (output <= 0 || durationMs <= 0 || calls <= 0 || calls > output || calls > durationMs) return null;
            return new Speed(Math.round((double) output / durationMs * 1000), partial);
        }
        String rate() { return (perSecond == 0 ? "<1" : Long.toString(perSecond)) + " tok/s"; }
    }

    /** One root round. {@code tokens} is null while unsettled or when no Run of it is known. */
    static final class Round {
        final String task, status;
        final boolean ready, complete;
        final Tokens tokens;
        final int bots, knownRuns, missingRuns, partialRuns;
        final Speed speed;
        Round(String task, String status, boolean ready, boolean complete, Tokens tokens, int bots, int knownRuns, int missingRuns, int partialRuns, Speed speed) {
            this.speed = ready ? speed : null;
            this.task = task; this.status = status; this.ready = ready; this.tokens = ready ? tokens : null;
            this.complete = ready && complete && tokens != null; this.bots = bots; this.knownRuns = knownRuns; this.missingRuns = missingRuns; this.partialRuns = partialRuns;
        }
        /** Settled with a usable number. */
        boolean counted() { return ready && tokens != null; }
        /** Match desktop: hide a stopped/failed round only if no Run started, not merely if it spent zero. */
        boolean idle() { return counted() && tokens.total == 0 && knownRuns == 0 && missingRuns == 0 && partialRuns == 0 && !"completed".equals(status); }
    }

    static final class Conversation {
        final List<Round> rounds;
        final int live, unknown, counted, missingRuns, partialRuns;
        /** Null when no round is counted yet. Always the sum of the counted rounds. */
        final Tokens tokens;
        final boolean complete;
        Conversation(List<Round> rounds) {
            this.rounds = Collections.unmodifiableList(new ArrayList<>(rounds));
            int live = 0, unknown = 0, counted = 0, missing = 0, partial = 0; Tokens sum = Tokens.ZERO;
            for (Round round : this.rounds) {
                if (!round.ready) { live++; continue; }
                missing += round.missingRuns; partial += round.partialRuns;
                if (round.tokens == null) { unknown++; continue; }
                counted++; sum = sum.plus(round.tokens);
            }
            this.live = live; this.unknown = unknown; this.counted = counted; this.missingRuns = missing; this.partialRuns = partial;
            this.tokens = counted == 0 ? null : sum;
            this.complete = !this.rounds.isEmpty() && live == 0 && unknown == 0 && missing == 0 && partial == 0;
        }
        /** Position of a round (0-based), or -1 when the server did not report it. */
        int index(String task) {
            for (int i = 0; i < rounds.size(); i++) if (rounds.get(i).task.equals(task)) return i;
            return -1;
        }
        Round round(String task) { int index = index(task); return index < 0 ? null : rounds.get(index); }
    }

    /** "2.72M" / "~2.72M" (inexact) / "—" (unknown). Never an empty string for a settled round. */
    static String label(Tokens tokens, boolean exact) {
        if (tokens == null) return "—";
        return (exact ? "" : "~") + Formats.tokens(tokens.total);
    }
    /** "93%", or empty when the tokens are unknown or had no prompt side. */
    static String cache(Tokens tokens) {
        int rate = tokens == null ? -1 : tokens.cacheRate();
        return rate < 0 ? "" : rate + "%";
    }
}
