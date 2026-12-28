package com.chi.botsteam.android;

import org.junit.Test;

import java.time.Instant;

import static org.junit.Assert.*;

public class ApprovalTimerTest {
    private static final long NOW = Instant.parse("2026-12-01T10:00:00Z").toEpochMilli();
    @Test public void countsDownFromTheComputersDeadline() {
        assertEquals(120, ApprovalTimer.secondsLeft("2026-12-01T10:02:00Z", NOW));
        assertEquals("a started second still counts", 2, ApprovalTimer.secondsLeft("2026-12-01T10:00:01.2Z", NOW));
        assertEquals("offset times", 60, ApprovalTimer.secondsLeft("2026-12-01T18:01:00.000+08:00", NOW));
        assertEquals(0, ApprovalTimer.secondsLeft("2026-12-01T10:00:00Z", NOW));
        assertEquals(0, ApprovalTimer.secondsLeft("2026-12-01T09:00:00Z", NOW));
    }
    @Test public void missingDeadlineIsNeverShownAsExpired() {
        for (String value : new String[]{null, "", "garbage", "0001-01-01T00:00:00Z"}) assertEquals(ApprovalTimer.NONE, ApprovalTimer.secondsLeft(value, NOW));
        assertEquals("", ApprovalTimer.text(ApprovalTimer.NONE, true)); assertEquals("", ApprovalTimer.note(ApprovalTimer.NONE, true));
    }
    @Test public void wording() {
        assertEquals("剩余 2:00", ApprovalTimer.text(120, true)); assertEquals("0:09 left", ApprovalTimer.text(9, false));
        assertEquals("已过期", ApprovalTimer.text(0, true));
        assertEquals("", ApprovalTimer.note(11, true)); assertTrue(ApprovalTimer.note(10, true).contains("即将过期")); assertTrue(ApprovalTimer.note(0, false).contains("will not run"));
    }
    @Test public void clockOffsetNarrowsWithEveryAnswerAndSurvivesAClockChange() {
        ApprovalTimer.Clock clock = new ApprovalTimer.Clock();
        assertEquals(0, clock.offset());
        clock.sample(0, NOW, NOW); assertEquals("no Date header", 0, clock.offset());
        // The computer is 90 s ahead; Date drops the milliseconds.
        clock.sample(NOW + 90_000, NOW, NOW + 400);
        assertEquals(90_000, clock.offset(), 700);
        clock.sample(NOW + 95_000, NOW + 4_100, NOW + 4_200);
        assertEquals(90_000, clock.offset(), 1_000);
        clock.sample(NOW, NOW + 100_000, NOW + 100_100);
        assertEquals(-100_000, clock.offset(), 1_000);
    }
}
