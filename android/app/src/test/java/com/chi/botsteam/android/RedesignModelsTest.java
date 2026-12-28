package com.chi.botsteam.android;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

public class RedesignModelsTest {
    @Test public void tokensUseDecimalUnitsInEveryLanguageAndPromote() {
        assertEquals("0", Formats.tokens(0));
        assertEquals("999", Formats.tokens(999));
        assertEquals("1K", Formats.tokens(1_000));
        assertEquals("1.5K", Formats.tokens(1_500));
        assertEquals("10K", Formats.tokens(10_000));
        assertEquals("608K", Formats.tokens(608_000));
        assertEquals("1M", Formats.tokens(999_999));
        assertEquals("2.56M", Formats.tokens(2_557_000));
        assertEquals("125M", Formats.tokens(125_000_000));
        assertEquals("1B", Formats.tokens(999_999_999));
        assertEquals("1.2B", Formats.tokens(1_200_000_000));
        assertEquals("", Formats.tokens(-1));
    }

    @Test public void durations() {
        assertEquals("1小时31分钟", Formats.duration(5_460, true));
        assertEquals("48分钟8秒", Formats.duration(2_888, true));
        assertEquals("3小时", Formats.duration(10_800, true));
        assertEquals("12秒", Formats.duration(12, true));
        assertEquals("1h 31m", Formats.duration(5_460, false));
        assertEquals("48m 8s", Formats.duration(2_888, false));
        assertEquals("0s", Formats.duration(0, false));
        assertEquals("", Formats.duration(-5, false));
    }

    @Test public void activitySummaryCountsOnlyRecordedTools() {
        List<ActivitySummary.Tool> tools = Arrays.asList(
                new ActivitySummary.Tool("bash", "", false, false, -1, -1),
                new ActivitySummary.Tool("bash", "", false, true, -1, -1),
                new ActivitySummary.Tool("bash", "", true, false, -1, -1),
                new ActivitySummary.Tool("edit", "a.java", false, false, 20, 3),
                new ActivitySummary.Tool("edit", "a.java", false, false, 4, 0),
                new ActivitySummary.Tool("write", "b.java", false, false, -1, -1),
                new ActivitySummary.Tool("delegate_tasks", "", false, false, -1, -1));
        ActivitySummary summary = ActivitySummary.of(tools);
        assertEquals(3, summary.commands); assertEquals(2, summary.edits); assertEquals(1, summary.others);
        assertEquals(1, summary.running); assertEquals(1, summary.failed);
        assertTrue(summary.lines); assertEquals(24, summary.added); assertEquals(3, summary.removed);
        assertEquals("运行了 3 条命令，编辑了 2 个文件，使用了 1 个工具", summary.text(true));
        assertEquals("Ran 3 commands, edited 2 files, used 1 tool", summary.text(false));
    }

    @Test public void activitySummaryHasNoLineChipsWithoutData() {
        ActivitySummary summary = ActivitySummary.of(Collections.singletonList(new ActivitySummary.Tool("read", "README.md", false, false, -1, -1)));
        assertFalse(summary.lines);
        assertEquals("Read 1 file", summary.text(false));
        assertEquals("", ActivitySummary.of(new ArrayList<>()).text(true));
    }

    private static TeamStages.Work work(String key, String kind, String... deps) {
        return new TeamStages.Work(key, "task_" + key, "bot", key, kind, Arrays.asList(deps));
    }

    @Test public void stagesFollowDependencyDepthWithReviewLast() {
        List<List<TeamStages.Work>> stages = TeamStages.stages(Arrays.asList(
                work("api", ""), work("ui", ""), work("wire", "", "api", "ui"), work("review", "review"), work("docs", "", "wire")));
        assertEquals(4, stages.size());
        assertEquals(2, stages.get(0).size());
        assertEquals("wire", stages.get(1).get(0).key);
        assertEquals("docs", stages.get(2).get(0).key);
        assertEquals("review", stages.get(3).get(0).key);
    }

    @Test public void malformedCycleDoesNotLoop() {
        List<List<TeamStages.Work>> stages = TeamStages.stages(Arrays.asList(work("a", "", "b"), work("b", "", "a")));
        int total = 0; for (List<TeamStages.Work> stage : stages) total += stage.size();
        assertEquals(2, total);
    }

    @Test public void powershellIsACommandAndToolsHaveReadableNames() {
        ActivitySummary summary = ActivitySummary.of(java.util.Arrays.asList(
                new ActivitySummary.Tool("powershell", "", false, false, -1, -1), new ActivitySummary.Tool("PowerShell", "", false, false, -1, -1)));
        assertEquals(2, summary.commands); assertEquals("运行了 2 条命令", summary.text(true));
        for (String name : new String[]{"powershell", "get_task_result", "task_status", "task_stop", "memory_list", "memory_update", "skill_search", "loop_create", "ssh_command", "apply_patch"})
            assertFalse(name, ActivitySummary.title(name, true).equals(name));
        assertEquals("unknown_tool", ActivitySummary.title("unknown_tool", true));
    }
}
