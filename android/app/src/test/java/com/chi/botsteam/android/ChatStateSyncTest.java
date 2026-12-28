package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.List;

import static org.junit.Assert.*;

/** Snapshot-first rendering, the replay cursor and quota waits. */
public class ChatStateSyncTest {
    private static JSONObject task(String id, String status, String summary) throws Exception {
        return new JSONObject().put("id", id).put("project_id", "p").put("conversation_id", "c").put("channel", "project").put("mode", "direct")
                .put("assigned_employee_id", "bot").put("status", status).put("created_at", "2026-12-01T10:00:00Z").put("description", "ask " + id).put("result_summary", summary);
    }
    private static JSONObject event(long id, String task, String run, String type, Object data) throws Exception {
        return new JSONObject().put("id", id).put("task_id", task).put("run_id", run).put("type", type).put("payload", data.toString()).put("created_at", "2026-12-01T10:00:01Z");
    }
    private static ChatState chat(JSONObject... tasks) throws Exception {
        ChatState state = new ChatState("p", "c", new ChatState.ProjectData());
        JSONArray list = new JSONArray(); for (JSONObject task : tasks) list.put(task);
        state.tasks(list); return state;
    }

    @Test public void replayReplacesOnlyTheOwnedRunIndexAndItsPlan() throws Exception {
        ChatState state = chat(task("a", "completed", ""), task("b", "running", ""));
        state.event(event(1, "a", "r1", "text_delta", "before"));
        state.event(event(2, "b", "other", "run_starting", "bot"));
        state.event(event(3, "a", "r2", "run_starting", "bot"));
        state.event(event(4, "a", "", "team_plan", new JSONObject().put("tasks", new JSONArray())));
        long plan = state.planVersion;
        assertEquals(2, state.taskRuns("a").size()); assertEquals("r2", state.inspectionRun(state.tasks.get("a")).id);
        ChatState.Run kept = state.inspectionRun(state.tasks.get("b"));
        state.replay(java.util.Set.of("a"), List.of(StreamEvent.of(event(5, "a", "replacement", "text_delta", "after"))));
        assertTrue(state.planVersion > plan); assertTrue(state.plans.isEmpty());
        assertEquals(1, state.taskRuns("a").size()); assertSame(state.runs.get("a:replacement"), state.taskRuns("a").get(0));
        assertSame(kept, state.inspectionRun(state.tasks.get("b")));
        state.replay(java.util.Set.of("a"), List.of()); assertTrue(state.taskRuns("a").isEmpty()); assertNull(state.inspectionRun(state.tasks.get("a")));
    }

    @Test public void issueFilterDistinguishesOutstandingCallsFromReportedProblems() throws Exception {
        assertFalse(ExecutionDetail.issue(new JSONObject().put("type", "tool_execution_start").put("batchItems", 2)));
        JSONObject end = new JSONObject().put("type", "tool_execution_end").put("exitCode", 0);
        assertFalse(ExecutionDetail.issue(end));
        for (String field : List.of("isError", "resultIncomplete", "outcomeUnconfirmed")) {
            assertTrue(ExecutionDetail.issue(end.put(field, true))); end.remove(field);
        }
        assertTrue(ExecutionDetail.issue(end.put("exitCode", 1)));
        assertTrue(ExecutionDetail.issue(end.put("exitCode", 0).put("batchItems", 3).put("batchComplete", 2)));
        assertFalse(ExecutionDetail.issue(end.put("batchComplete", 3)));
    }

    @Test public void snapshotShowsSummariesUntilTheReplayEnds() throws Exception {
        ChatState state = chat(task("t", "completed", "Bounded summary"));
        assertTrue(state.loaded); assertFalse(state.replayed);
        state.event(event(1, "t", "r", "text_delta", "Half of the"));
        List<ChatState.Message> preview = state.preview("c", "", false, true);
        assertEquals(2, preview.size()); assertEquals("ask t", preview.get(0).text); assertFalse(preview.get(0).preview);
        assertEquals("the partial replay is never shown as the reply", "Bounded summary", preview.get(1).text); assertTrue(preview.get(1).preview);

        state.event(event(2, "t", "r", "task_completed", new JSONObject().put("reply", "Half of the full reply")));
        state.ready(2);
        assertTrue(state.replayed); assertTrue(state.replayComplete);
        List<ChatState.Message> full = state.messages("c", "", false, true);
        assertEquals("Half of the full reply", full.get(1).text); assertFalse(full.get(1).preview);
        assertEquals("the request keeps its row", preview.get(0).key, full.get(0).key);
    }
    @Test public void previewHidesInternalMarkersAndUnconfirmedReasons() throws Exception {
        ChatState state = chat(task("a", "cancelled", "[WIP; unverified streaming preview]\nPartial answer"), task("b", "cancelled", "[WIP] Cancelled before execution"),
                task("c", "completed", ""), task("d", "failed", "raw 503 secret"), task("e", "running", ""));
        StringBuilder shown = new StringBuilder();
        for (ChatState.Message row : state.preview("c", "", false, true)) if (!row.user) shown.append(row.task).append('=').append(row.text).append('/').append(row.notice(true)).append(';');
        assertEquals("a=Partial answer/;d=/执行失败，正在读取原因…;e=/;", shown.toString());
    }

    @Test public void readyMovesTheCursorPastOtherChats() throws Exception {
        ChatState state = chat(task("t", "running", ""));
        state.event(event(5, "t", "r", "text_delta", "a"));
        state.ready(ChatState.through(ChatState.json("{\"after_id\":900}"))); assertEquals(900, state.cursor);
        state.ready(ChatState.through(ChatState.json("{}"))); assertEquals("a computer that sends no ID never moves it back", 900, state.cursor);
        state.event(event(700, "t", "r", "text_delta", "again")); assertEquals("a", state.runs.get("t:r").text.toString());
        state.event(event(901, "t", "r", "text_delta", "b")); assertEquals("ab", state.runs.get("t:r").text.toString());
    }
    @Test public void steerReceiptsAdvanceTheCursorButStillDeduplicateThemselves() throws Exception {
        ChatState state = chat(task("t", "running", ""));
        state.event(event(5, "t", "r", "text_delta", "a"));
        state.event(event(8, "t", "r", "steer_queued", new JSONObject().put("id", "s").put("message", "Change")));
        assertEquals(8, state.cursor);
        state.event(event(6, "t", "r", "steer_delivered", new JSONObject().put("id", "s")));
        assertEquals(8, state.cursor); assertEquals("queued", state.steering.entries.get("s").status);
        state.event(event(9, "t", "r", "steer_delivered", new JSONObject().put("id", "s")));
        assertEquals("delivered", state.steering.entries.get("s").status); assertEquals(9, state.cursor);
    }

    private static JSONObject resetWait() throws Exception { return new JSONObject().put("code", "quota").put("reset_seconds", 60).put("resume_at", "2026-12-01T10:01:00Z"); }
    @Test public void quotaWaitIsAWaitNotAFailure() throws Exception {
        ChatState state = chat(task("t", "running", "").put("run_id", "r1"));
        state.event(event(1, "t", "r1", "text_delta", "Round one."));
        state.event(event(2, "t", "r1", "auto_retry_start", new JSONObject().put("category", "quota").put("attempt", 1).put("max_attempts", 3).put("delay_ms", 0)));
        state.event(event(3, "t", "r1", "loop_reset_wait", resetWait()));
        state.event(event(4, "t", "r1", "task_phase", new JSONObject().put("phase", "waiting_quota_reset")));
        List<ChatState.Message> rows = state.messages("c", "", false, true); ChatState.Message last = rows.get(rows.size() - 1);
        assertEquals("", last.notice(true)); assertFalse(last.historical);
        assertEquals("等待额度重置后继续 · 预计 HH:mm 恢复", ChatPhase.label(last.run.phase, last.status, last.run, iso -> "HH:mm", true));
        assertFalse(last.run.thinkingNow(last.run.segments.get(0)));

        // The computer starts the next Run itself: the closed one is history and no longer waits.
        state.tasks.get("t").put("run_id", "r2");
        state.event(event(5, "t", "r2", "text_delta", "Round two."));
        rows = state.messages("c", "", false, true);
        assertEquals(3, rows.size()); assertTrue(rows.get(1).historical); assertEquals("Round one.", rows.get(1).text);
        assertFalse(rows.get(2).historical); assertEquals("Round two.", rows.get(2).text);
    }
    @Test public void unknownResetDetailsStillReadAsAWait() throws Exception {
        assertEquals("Waiting for quota reset", ChatPhase.label(ChatState.QUOTA_PHASE, "running", null, iso -> "x", false));
        assertEquals("等待成员交付", ChatPhase.label("waiting_children", "running", null, iso -> "x", true));
        assertEquals("等待执行", ChatPhase.label("", "pending", null, iso -> "x", true));
    }
    private static void startupNotice(Object stage, Object reason, String zh, String en) throws Exception {
        JSONObject cause = new JSONObject().put("stage", stage).put("reason", reason).put("detail", "RAW_FIXTURE_SECRET");
        ChatState state = chat(task("t", "failed", "RAW_FIXTURE_SECRET"));
        state.event(event(1, "t", "", "task_failed", new JSONObject().put("summary", "RAW_FIXTURE_SECRET").put("pre_run_failure", cause)));
        int count = 0;
        for (ChatState.Message m : state.messages("c", "", false, false)) {
            if (m.user) continue;
            assertEquals("任务未启动：" + zh, m.notice(true));
            assertEquals("Task did not start: " + en, m.notice(false));
            assertFalse(m.text.contains("RAW_FIXTURE_SECRET"));
            count++;
        }
        assertEquals(1, count);
    }
    @Test public void sessionRuntimeAndPromptStartupFailuresHaveFixedCopy() throws Exception {
        startupNotice("session", "handover_failed", "无法核验此前的对话历史，请新建对话，以免丢失上下文。", "Could not verify the previous conversation history. Start a new conversation to avoid losing context.");
        startupNotice("session", "busy", "对话正忙，请等待清理完成后重试。", "The conversation is busy. Wait for cleanup to finish, then retry.");
        startupNotice("runtime", "check_failed", "运行环境检查未通过，请检查所选 Bot 和工作区。", "Runtime checks failed. Check the selected Bot and workspace.");
        startupNotice("prompt", "prepare_failed", "无法准备任务提示词，请检查对话输入后重试。", "Could not prepare the task prompt. Check the conversation inputs and retry.");
    }
    @Test public void unrecognizedStartupPairsStayUnknown() throws Exception {
        Object[][] pairs = {{"session", "RAW_FIXTURE_SECRET"}, {"RAW_FIXTURE_SECRET", "busy"}, {"session", "check_failed"}, {"runtime", "busy"}, {"prompt", "handover_failed"}, {"session", 1}};
        for (Object[] pair : pairs) startupNotice(pair[0], pair[1], "原因未知。", "Cause unknown.");
    }
    @Test public void startupFailureOutsideTheSnapshotDoesNotAskForAnotherRead() throws Exception {
        JSONObject failure = new JSONObject().put("pre_run_failure", new JSONObject().put("stage", "workspace").put("reason", "prepare_failed"));
        ChatState state = chat(task("t", "running", ""));
        state.event(event(1, "old", "", "task_failed", failure)); assertFalse(state.startupSnapshotPending);
        state.event(event(2, "t", "", "task_failed", failure)); assertTrue(state.startupSnapshotPending);
    }
}
