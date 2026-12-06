package com.chi.botsteam.android;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

import java.util.Arrays;
import java.util.Collections;

public final class UsageModelTest {
    private static UsageModel.Tokens tokens(long n) { return new UsageModel.Tokens(n, 2 * n, 3 * n, 4 * n); }
    private static UsageModel.Round round(String id, String status, boolean ready, boolean complete, UsageModel.Tokens tokens) {
        return new UsageModel.Round(id, status, ready, complete, tokens, 1, tokens == null || tokens.total == 0 ? 0 : 1, complete ? 0 : 1, 0, null);
    }

    @Test public void tokensRejectInconsistentOrImpossibleCounts() {
        UsageModel.Tokens ok = UsageModel.Tokens.of(30, 5, 200, 2, 237);
        assertEquals(237, ok.total); assertEquals(200, ok.cacheRead);
        assertNull("parts must add up to the reported total", UsageModel.Tokens.of(30, 5, 200, 2, 238));
        assertNull(UsageModel.Tokens.of(-1, 0, 0, 0, -1));
        assertNull(UsageModel.Tokens.of(1_000_000_000_001L, 0, 0, 0, 1_000_000_000_001L));
        assertEquals(0, UsageModel.Tokens.of(0, 0, 0, 0, 0).total);
    }

    @Test public void conversationTotalIsExactlyTheSumOfCountedRounds() {
        UsageModel.Conversation all = new UsageModel.Conversation(Arrays.asList(
                round("r1", "completed", true, true, tokens(1)),
                round("r2", "cancelled", true, true, tokens(2)),      // a stopped round still spent tokens
                round("r3", "interrupted", true, false, tokens(3)),   // partial sample
                round("r4", "failed", true, false, null),             // settled without any usage record
                round("r5", "running", false, false, tokens(99))));   // live: its number is never used
        assertEquals(5, all.rounds.size()); assertEquals(3, all.counted); assertEquals(1, all.live); assertEquals(1, all.unknown);
        assertEquals(60, all.tokens.total); assertEquals(6, all.tokens.input); assertEquals(24, all.tokens.cacheWrite);
        assertFalse(all.complete);
        assertNull("an unsettled round exposes no number", all.rounds.get(4).tokens);
        assertEquals(2, all.index("r3")); assertEquals(-1, all.index("absent")); assertNull(all.round("absent"));
    }

    @Test public void cacheRateIsCacheReadOverPromptTokens() {
        assertEquals(95, new UsageModel.Tokens(258_140, 123_980, 10_530_000, 252_190).cacheRate());
        assertEquals(86, new UsageModel.Tokens(30, 5, 200, 2).cacheRate());
        assertEquals("output is not part of the rate", 86, new UsageModel.Tokens(30, 5_000_000, 200, 2).cacheRate());
        assertEquals(0, new UsageModel.Tokens(100, 9, 0, 0).cacheRate());
        assertEquals(100, new UsageModel.Tokens(0, 9, 500, 0).cacheRate());
        assertEquals("a partial hit never rounds to 100", 99, new UsageModel.Tokens(1, 0, 99_999, 0).cacheRate());
        assertEquals("a partial hit never rounds to 0", 1, new UsageModel.Tokens(99_999, 0, 1, 0).cacheRate());
        assertEquals("no prompt tokens: unknown, not 0%", -1, new UsageModel.Tokens(0, 12, 0, 0).cacheRate());
        assertEquals("93%", UsageModel.cache(new UsageModel.Tokens(181_376, 25_528, 2_516_224, 0)));
        assertEquals("", UsageModel.cache(UsageModel.Tokens.ZERO)); assertEquals("", UsageModel.cache(null));
    }

    @Test public void completeOnlyWhenEveryRoundIsSettledAndExact() {
        UsageModel.Conversation exact = new UsageModel.Conversation(Arrays.asList(round("a", "completed", true, true, tokens(1)), round("b", "cancelled", true, true, tokens(2))));
        assertTrue(exact.complete); assertEquals(30, exact.tokens.total);
        assertFalse(new UsageModel.Conversation(Collections.<UsageModel.Round>emptyList()).complete);
        assertNull(new UsageModel.Conversation(Collections.<UsageModel.Round>emptyList()).tokens);
        UsageModel.Conversation live = new UsageModel.Conversation(Collections.singletonList(round("a", "running", false, false, null)));
        assertFalse(live.complete); assertNull(live.tokens); assertEquals(1, live.live);
    }

    @Test public void roundsThatNeverRanHaveNoUsageLine() {
        UsageModel.Round idle = round("a", "failed", true, true, UsageModel.Tokens.ZERO);
        UsageModel.Round spent = round("b", "cancelled", true, true, tokens(1));
        UsageModel.Round empty = round("c", "completed", true, true, UsageModel.Tokens.ZERO);
        assertTrue(idle.idle()); assertFalse(spent.idle());
        assertFalse("a completed round with a real zero is still reported", empty.idle());
        assertTrue(spent.counted()); assertTrue("a real zero is still a settled number", idle.counted());
        UsageModel.Round ran = new UsageModel.Round("d", "failed", true, true, UsageModel.Tokens.ZERO, 1, 1, 0, 0, null);
        UsageModel.Round missing = new UsageModel.Round("e", "interrupted", true, false, null, 1, 0, 1, 0, null);
        assertFalse("a Run that reported zero is not an unstarted round", ran.idle());
        assertFalse("a missing Run snapshot is not a zero", missing.idle()); assertNull(missing.tokens);
    }

    @Test public void labelsNeverTurnUnknownIntoANumber() {
        assertEquals("—", UsageModel.label(null, true));
        assertEquals("—", UsageModel.label(null, false));
        assertEquals("0", UsageModel.label(UsageModel.Tokens.ZERO, true));
        assertEquals("2.72M", UsageModel.label(new UsageModel.Tokens(181_376, 25_528, 2_516_224, 0), true));
        assertEquals("~2.72M", UsageModel.label(new UsageModel.Tokens(181_376, 25_528, 2_516_224, 0), false));
    }

    @Test public void speedUsesOnlyPairedObservations() {
        UsageModel.Speed speed = UsageModel.Speed.of(100, 4_000, 2, true);
        assertEquals("25 tok/s", speed.rate()); assertTrue(speed.partial);
        assertEquals("<1 tok/s", UsageModel.Speed.of(1, 4_000, 1, false).rate());
        assertNull(UsageModel.Speed.of(0, 1_000, 1, false));
        assertNull(UsageModel.Speed.of(2, 0, 1, false));
        assertNull(UsageModel.Speed.of(2, 100, 0, false));
        assertNull(new UsageModel.Round("work", "running", false, false, null, 1, 0, 0, 0, speed).speed);
    }

    @Test public void exactCountsKeepEveryDigit() {
        assertEquals("0", Formats.exact(0)); assertEquals("999", Formats.exact(999)); assertEquals("1,000", Formats.exact(1_000));
        assertEquals("2,723,128", Formats.exact(2_723_128)); assertEquals("1,000,000,000,000", Formats.exact(1_000_000_000_000L));
        assertEquals("", Formats.exact(-1));
    }
}
