package com.chi.botsteam.android;

import org.json.JSONObject;
import org.junit.Test;
import static org.junit.Assert.*;

public class ProviderNoticeTest {
    private static final String POOL = "upstream_auth_unavailable";
    private static ProviderNotice retry(String category, Object status, String detail) {
        return ProviderNotice.retry(category, status, detail, 2, 10, 1250);
    }
    @Test public void startupPhaseTracksOnlyTheActiveRunAndClearsOnReadyOrFailure() throws Exception {
        ChatState chat = new ChatState("p");
        JSONObject task = new JSONObject().put("id", "task").put("status", "running").put("run_id", "r");
        JSONObject event = new JSONObject().put("task_id", "task").put("run_id", "r").put("type", "startup_phase");
        chat.event(event.put("id", 1).put("payload", "{\"phase\":\"resuming_session\"}"));
        assertEquals("正在恢复历史会话…", ChatState.startupLabel(chat.inspectionRun(task), true, ""));
        assertEquals("Queued", ChatState.startupLabel(chat.inspectionRun(task.put("run_id", "other")), false, "Queued"));
        task.put("run_id", "r");
        chat.event(event.put("id", 2).put("payload", "{\"phase\":\"private\"}"));
        assertEquals("", ChatState.startupLabel(chat.inspectionRun(task), false, ""));
        chat.event(event.put("id", 3).put("payload", "{\"phase\":\"creating_session\"}"));
        assertEquals("Creating new session…", ChatState.startupLabel(chat.inspectionRun(task), false, ""));
        chat.event(event.put("id", 4).put("type", "run_ready"));
        assertEquals("", ChatState.startupLabel(chat.inspectionRun(task), false, ""));
        chat.event(event.put("id", 5).put("type", "startup_phase"));
        chat.event(event.put("id", 6).put("type", "task_failed").put("payload", "{\"pi_failure\":{\"source\":\"agent\",\"code\":\"acp_no_progress\"}}"));
        assertEquals("", ChatState.startupLabel(chat.inspectionRun(task), false, ""));
        assertTrue(chat.inspectionRun(task).failure.failureText(true, null).contains("长时间没有响应"));
    }
    @Test public void acpStallUsesFixedAgentDiagnosisOnly() {
        ProviderNotice failure = ProviderNotice.failure("agent", "acp_no_progress", 503, "private", 60);
        assertTrue(failure.failureText(true, null).contains("未自动重发"));
        String english = failure.failureText(false, null);
        assertTrue(english.contains("Check completed actions before retrying"));
        assertFalse(english.contains("private") || english.contains("503") || english.contains("resets"));
        assertTrue(ProviderNotice.failure("model", "acp_no_progress", null, "").failureText(false, null).contains("Cause unknown"));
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
    @Test public void longPoolCooldownIsDifferentFromQuotaOrGeneric429() {
        String detail = "upstream_pool_cooldown";
        String text = ProviderNotice.failure("model", "rate_limit", 429, detail).failureText(true, null);
        assertTrue(text.contains("上游账号均在冷却 · HTTP 429"));
        assertTrue(text.contains("本次未等待"));
        assertFalse(text.contains("Last retry"));
        assertFalse(ProviderNotice.failure("model", "rate_limit", 503, detail).failureText(false, null).contains("cooling"));
        assertFalse(ProviderNotice.failure("model", "quota", 429, detail).failureText(false, null).contains("cooling"));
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

    @Test public void quotaShowsProviderResetHintOnlyWhenBounded() {
        String zh = ProviderNotice.failure("model", "quota", 429, "", 282).failureText(true, null);
        assertTrue(zh, zh.contains("服务商提示约 4 分钟42 秒后重置。"));
        String en = ProviderNotice.failure("model", "rate_limit", 429, "", 7260L).failureText(false, null);
        assertTrue(en, en.contains("Provider says it resets in about 2 h 1 min."));
        assertFalse(ProviderNotice.failure("model", "quota", 429, "", "282").failureText(false, null).contains("resets"));
        assertFalse(ProviderNotice.failure("model", "quota", 429, "", 999_999_999).failureText(false, null).contains("resets"));
        assertFalse(ProviderNotice.failure("model", "network", null, "", 60).failureText(false, null).contains("resets"));
    }
}
