package com.chi.botsteam.android;

import org.junit.Test;

import java.time.Instant;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

import static org.junit.Assert.*;

/** Loop/workflow display rules shared with web/loops.js and web/workflows.js. */
public class LoopViewsTest {
    private static final Instant NOW = Instant.parse("2026-11-21T10:00:00Z");

    @Test public void resumeFollowsDesktopRules() {
        assertTrue(LoopViews.resumable("paused", false, "interval", 9, 0, "", NOW));
        assertFalse("running iteration must finish stopping first", LoopViews.resumable("paused", true, "interval", 9, 0, "", NOW));
        assertFalse("count budget exhausted", LoopViews.resumable("paused", false, "count", 3, 3, "", NOW));
        assertTrue(LoopViews.resumable("paused", false, "count", 2, 3, "2026-11-21T11:00:00Z", NOW));
        assertFalse("end time passed", LoopViews.resumable("paused", false, "interval", 1, 0, "2026-11-21T09:59:00Z", NOW));
        assertFalse(LoopViews.resumable("active", false, "interval", 1, 0, "", NOW));
        assertFalse("unparseable end time is not treated as ended", LoopViews.ended("garbage", NOW));
    }

    @Test public void onlyKnownPauseReasonsAreLocalized() {
        String old = "Project workspace or Leader changed; create a new Loop for the new target.";
        assertEquals(old.replace("Leader", "coordinator"), LoopViews.pauseReason(old, false));
        assertTrue(LoopViews.pauseReason(old, true).contains("工作区或协调员已更换"));
        assertEquals("Unknown Leader message", LoopViews.pauseReason("Unknown Leader message", true));
    }

    @Test public void usageLimitReadsLikeDesktop() {
        assertEquals("2.61M of 2.5M tokens used", LoopViews.usage(2_610_000, 2_500_000, false));
        assertEquals("已用 0 / 10K Token", LoopViews.usage(0, 10_000, true));
        assertTrue(LoopViews.pauseReason("Usage limit reached. Resuming allows the same amount again.", true).contains("用量上限"));
    }

    @Test public void statusAndScheduleLabels() {
        assertEquals("正在执行", LoopViews.status("active", true, "", NOW, true));
        assertEquals("Waiting", LoopViews.status("active", false, "", NOW, false));
        assertEquals("已到结束时间", LoopViews.status("completed", false, "2026-11-21T09:00:00Z", NOW, true));
        assertEquals("Completed", LoopViews.status("completed", false, "", NOW, false));
        assertEquals("Runs exhausted", LoopViews.status("exhausted", false, "", NOW, false));
        assertEquals("运行 2/5", LoopViews.progress("count", 2, 5, true));
        assertEquals("7 runs so far", LoopViews.progress("interval", 7, 0, false));
        assertEquals("每 1 小时 · 到结束时间为止", LoopViews.repeat("interval", 3600, false, true, true));
        assertEquals("Every 5 min · until stopped manually", LoopViews.repeat("interval", 300, false, false, false));
        assertEquals("By count · can finish early", LoopViews.repeat("count", 0, true, false, false));
    }

    @Test public void workflowStepsShowOrderAndParallelStarts() {
        assertEquals("2. Reviewer · Check the build · after step 1", LoopViews.step(2, "Reviewer", "Check the build", Collections.singletonList("1"), false));
        assertEquals("3. 审查 · 合并 · 等第 1, 2 步", LoopViews.step(3, "审查", "合并", Arrays.asList("1", "2"), true));
        List<List<String>> deps = Arrays.asList(Collections.emptyList(), null, Collections.singletonList("1"));
        assertEquals(Arrays.asList(true, true, false), LoopViews.parallelStarts(deps));
        assertEquals(Arrays.asList(false, false), LoopViews.parallelStarts(Arrays.asList(Collections.emptyList(), Collections.singletonList("1"))));
    }

    @Test public void quotaWaitIsReadFromThePlanAndTheEvent() {
        LoopViews.QuotaWait plan = LoopViews.planWait("Waiting for rate_limit reset (3600s); next iteration at 2026-11-21T11:00:00Z.");
        assertEquals(Instant.parse("2026-11-21T11:00:00Z"), plan.at);
        assertEquals("等待限流解除后继续 · 预计 11:00 恢复", LoopViews.quotaLabel(plan, "11:00", true));
        assertEquals("Waiting for quota reset · resumes around 11:00",
                LoopViews.quotaLabel(LoopViews.planWait("Waiting for quota reset (60s); next iteration at 2026-11-21T19:00:00+08:00."), "11:00", false));
        for (String other : new String[]{null, "", "Stopped by user.", "Waiting for tokens reset (60s); next iteration at 2026-11-21T11:00:00Z.", "Waiting for quota reset (60s); next iteration at soon."})
            assertNull(other, LoopViews.planWait(other));
        assertNull(LoopViews.quotaWait("network", 60, "2026-11-21T11:00:00Z")); assertNull(LoopViews.quotaWait("quota", 0, "2026-11-21T11:00:00Z"));
        assertEquals("等待额度重置后继续", LoopViews.quotaLabel(null, "", true));
    }
}
