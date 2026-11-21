package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class ProviderNoticeTest {
    private static final String POOL = "upstream_auth_unavailable";
    private static ProviderNotice retry(String category, Object status, String detail) {
        return ProviderNotice.retry(category, status, detail, 2, 10, 1250);
    }
    @Test public void displaysObservedAttemptAndIntervalInBothLanguages() {
        ProviderNotice r = retry("overloaded", 503L, POOL);
        assertEquals("模型请求重试中 2/10 · 服务商上游凭据池暂时不可用 · HTTP 503 · 该次间隔 1250 毫秒", r.retryText(true, true));
        assertEquals("Last retry 2/10 · Upstream credential pool unavailable · HTTP 503 · Retry interval: 1250 ms", r.retryText(false, false));
    }
    @Test public void poolIsNotInferredFrom503OrDetailAlone() {
        assertFalse(retry("overloaded", 503, "").retryText(false, true).contains("credential"));
        assertFalse(retry("network", 503, POOL).retryText(false, true).contains("credential"));
        assertFalse(retry("overloaded", 502, POOL).retryText(false, true).contains("credential"));
        assertFalse(ProviderNotice.failure("agent", "rate_limit", 503, POOL).failureText(false, null).contains("pool"));
        assertFalse(ProviderNotice.failure("model", "unavailable", 502, POOL).failureText(true, null).contains("凭据池"));
        assertTrue(ProviderNotice.failure("model", "unavailable", 503, POOL).failureText(true, null).contains("请检查服务商上游凭据池状态"));
    }
    @Test public void legacyRateLimitDoesNotImply429AndLastRetryIsNotTheTerminalCause() {
        ProviderNotice r = retry("rate_limit", null, "");
        assertFalse(r.retryText(true, true).contains("HTTP"));
        String text = ProviderNotice.failure("agent", "network", 408, "timeout").failureText(false, r);
        assertTrue(text.startsWith("Task failed: Model request network error · Connection timed out · HTTP 408\nLast retry 2/10 · Provider rate limit"));
        assertTrue(text.contains("Check the computer"));
    }
    @Test public void rejectsUntrustedFieldsAndOutOfBoundsNumbers() {
        String secret = "RAW_FIXTURE_SECRET: 503";
        for (Object invalid : new Object[]{"503", 503.5, 529, -1, Long.MAX_VALUE, null}) {
            String line = ProviderNotice.retry(secret, invalid, secret, 101, 100, -1).retryText(false, true);
            assertEquals("Retrying model request · Cause unknown", line);
            assertFalse(ProviderNotice.failure(secret, secret, invalid, secret).failureText(true, null).contains(secret));
        }
        assertFalse(ProviderNotice.retry("network", null, "", 1, 101, 3_600_001).retryText(true, true).contains("间隔"));
        assertTrue(ProviderNotice.retry("network", null, "", 1, 1, 0).retryText(true, true).endsWith("该次间隔 0 秒"));
        assertFalse(ProviderNotice.failure("model", "unknown", 429, secret).failureText(false, null).contains("rate limit"));
        assertFalse(ProviderNotice.failure("process", "process_exit", 503, POOL).failureText(false, null).contains("HTTP"));
        assertFalse(ProviderNotice.failure("process", "unavailable", 503, POOL).failureText(false, null).contains("pool"));
    }
}
