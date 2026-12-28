package com.chi.botsteam.android;

import java.time.Instant;

/**
 * Time left on an approval, from the computer's {@code expires_at} (same rules as web/prompts.js).
 * The computer alone expires a request; the phone only stops offering an approval that is over.
 */
final class ApprovalTimer {
    private ApprovalTimer() {}
    /** An unset Go time (year 1) means no deadline, like a missing field on an older computer. */
    private static final long UNSET = 946_684_800_000L; // 2000-01-01
    static final int NONE = -1;

    /** Whole seconds left, 0 once expired, NONE without a deadline. now is the computer's clock. */
    static int secondsLeft(String expiresAt, long now) {
        Instant at = TaskPage.instant(expiresAt);
        if (at == null || at.toEpochMilli() <= UNSET) return NONE;
        long left = at.toEpochMilli() - now;
        return left <= 0 ? 0 : (int) Math.min(Integer.MAX_VALUE, (left + 999) / 1000);
    }
    static String text(int seconds, boolean zh) {
        if (seconds < 0) return "";
        if (seconds == 0) return zh ? "已过期" : "Expired";
        String clock = seconds / 60 + ":" + (seconds % 60 < 10 ? "0" : "") + seconds % 60;
        return zh ? "剩余 " + clock : clock + " left";
    }
    static String note(int seconds, boolean zh) {
        if (seconds < 0 || seconds > 10) return "";
        if (seconds == 0) return zh ? "授权时间已到，正在向电脑核对；本次操作不会执行。" : "Approval time is up; checking with the computer. This operation will not run.";
        return zh ? "即将过期，过期后本次操作不会执行。" : "About to expire; after that this operation will not run.";
    }

    /** Offset of the computer's clock from this phone's, narrowed by every answer's Date header. */
    static final class Clock {
        private long low = Long.MIN_VALUE, high = Long.MAX_VALUE;
        /** date has whole seconds; sent/received are this phone's clock around the request. */
        synchronized void sample(long date, long sent, long received) {
            if (date <= 0 || received < sent) return;
            long lo = date - received, hi = date + 1000 - sent;
            // Contradicting samples mean one of the clocks was changed: start over from this one.
            if (Math.max(lo, low) > Math.min(hi, high)) { low = lo; high = hi; }
            else { low = Math.max(lo, low); high = Math.min(hi, high); }
        }
        synchronized long offset() { return low == Long.MIN_VALUE || high == Long.MAX_VALUE ? 0 : low + (high - low) / 2; }
    }
}
