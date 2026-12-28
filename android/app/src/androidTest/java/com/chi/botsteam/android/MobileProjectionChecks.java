package com.chi.botsteam.android;

import android.app.Activity;
import android.os.SystemClock;
import android.view.View;
import android.view.ViewGroup;
import org.json.JSONArray;
import org.json.JSONObject;
import java.util.List;

/** Native runtime checks (real Android JSON/views), without networking or a physical vibrator. */
final class MobileProjectionChecks {
    private static void check(boolean ok, String message) { if (!ok) throw new AssertionError(message); }
    private static JSONObject obj(Object... values) {
        JSONObject out = new JSONObject();
        try { for (int i = 0; i < values.length; i += 2) out.put((String) values[i], values[i + 1]); }
        catch (Exception impossible) { throw new IllegalArgumentException(impossible); }
        return out;
    }
    private static String at(int second) { return "2026-11-16T10:00:" + String.format(java.util.Locale.ROOT, "%02d", second) + "Z"; }
    private static JSONObject task(String id, String status, int second) {
        return obj("id", id, "project_id", "p", "conversation_id", "c", "channel", "project", "mode", "leader", "assigned_employee_id", "leader", "status", status, "created_at", at(second), "description", id);
    }
    private static JSONObject event(int id, String task, String type, Object data) {
        return obj("id", id, "task_id", task, "run_id", "run_" + task, "type", type, "payload", data.toString(), "created_at", at(id));
    }
    /** The end event carries empty args: the start's command/path must survive (remote and local runs alike). */
    static void toolArgsSurviveEnd() {
        ChatState state = new ChatState("p");
        state.tasks(new JSONArray().put(task("t", "running", 0)));
        state.event(event(1, "t", "tool_execution_start", obj("toolCallId", "c1", "toolName", "bash", "type", "tool_execution_start", "args", obj("command", "go test ./..."))));
        state.event(event(2, "t", "tool_execution_end", obj("toolCallId", "c1", "toolName", "bash", "type", "tool_execution_end", "args", new JSONObject(), "exitCode", 0)));
        state.event(event(3, "t", "tool_execution_end", obj("toolCallId", "c2", "toolName", "read", "type", "tool_execution_end", "args", new JSONObject())));
        state.event(event(4, "t", "tool_execution_start", obj("toolCallId", "c2", "toolName", "read", "type", "tool_execution_start", "args", obj("path", "web/app.js"))));
        ChatState.Run run = state.runs.get("t:run_t");
        JSONObject bash = run.tools.get("c1"), read = run.tools.get("c2");
        check("tool_execution_end".equals(bash.optString("type")) && "go test ./...".equals(bash.optJSONObject("args").optString("command")), "Command lost when the call ended: " + bash);
        check("tool_execution_end".equals(read.optString("type")) && "web/app.js".equals(read.optJSONObject("args").optString("path")), "Late start reopened or lost the path: " + read);
    }
    static void providerEvents() {
        ChatState state = new ChatState("p");
        state.tasks(new JSONArray().put(task("finished", "completed", 0)).put(task("failed", "failed", 2)).put(task("legacy", "failed", 3)));
        JSONObject retry = obj("category", "quota", "attempt", 1, "max_attempts", 3, "delay_ms", 0);
        state.event(event(1, "finished", "auto_retry_start", retry));
        state.event(event(2, "finished", "task_completed", obj("reply", "Done")));
        state.event(event(3, "failed", "text_delta", "Before steer"));
        state.event(event(4, "failed", "steer_queued", obj("id", "s", "message", "New direction")));
        state.event(event(5, "failed", "auto_retry_start", retry));
        state.event(event(6, "failed", "auto_retry_start", obj("category", "rate_limit", "attempt", 2, "max_attempts", 3, "delay_ms", 1500)));
        JSONObject failed = event(7, "failed", "task_failed", obj("pi_failure", obj("source", "agent", "code", "network", "detail", "connection_reset")));
        state.event(failed); state.event(failed);
        state.event(event(8, "legacy", "task_failed", obj("summary", "RAW_FIXTURE_SECRET 503")));
        int notices = 0;
        for (ChatState.Message m : state.messages("c", "", false, true)) {
            String notice = m.notice(true);
            check(!notice.contains("HTTP") && !m.text.contains("RAW_FIXTURE_SECRET") && !notice.contains("RAW_FIXTURE_SECRET"), "Inferred HTTP or leaked raw summary");
            if (m.task.equals("finished")) check(notice.isEmpty(), "Completed run kept retry");
            if (m.task.equals("failed") && !notice.isEmpty()) {
                notices++;
                check(m.order > 4 && notice.contains("连接被重置") && notice.contains("最近一次重试 2/3") && notice.contains("1500 毫秒") && !notice.contains("1/3"), "Lost last retry or attached failure to historical slice");
            }
            if (m.task.equals("legacy") && !m.user) { notices++; check(m.text.isEmpty() && notice.contains("原因未知"), "Failed run without speech was suppressed or unsafe"); }
        }
        check(notices == 2 && state.runs.get("finished:run_finished").retry == null, "Missing/duplicate failure or stale successful retry");
        startupEvents();
    }
    private static void startupEvents() {
        ChatState state = new ChatState("p");
        String secret = "RAW_FIXTURE_SECRET";
        JSONObject known = obj("id", 1, "task_id", "known", "type", "task_failed", "payload", obj("summary", secret,
                "pre_run_failure", obj("stage", "workspace", "reason", "prepare_failed", "detail", secret)).toString());
        state.event(known); state.event(known);
        state.event(obj("id", 2, "task_id", "future", "type", "task_failed", "payload", obj("pre_run_failure", obj("stage", "workspace", "reason", secret)).toString()));
        state.event(obj("id", 3, "task_id", "legacy", "type", "task_failed", "payload", obj("summary", secret).toString()));
        state.event(obj("id", 4, "task_id", "cancel", "type", "task_cancelled", "payload", obj("pre_run_failure", obj("stage", "workspace", "reason", "prepare_failed")).toString()));
        state.tasks(new JSONArray().put(task("known", "failed", 0)).put(task("future", "failed", 1)).put(task("legacy", "failed", 2)).put(task("cancel", "cancelled", 3)));
        int count = 0;
        for (ChatState.Message m : state.messages("c", "", false, false)) {
            if (m.user) continue;
            String en = m.notice(false), zh = m.notice(true);
            check(!en.contains(secret) && !zh.contains(secret) && !m.text.contains(secret), "Startup notice exposed raw data");
            if (m.task.equals("known")) check(en.equals("Task did not start: Could not prepare the task’s working directory.") && zh.equals("任务未启动：无法准备任务的工作目录。"), "Missing bilingual startup notice");
            if (m.task.equals("future")) check(en.equals("Task did not start: Cause unknown."), "Unrecognized startup reason was inferred");
            if (m.task.equals("legacy")) check(!en.contains("did not start") && zh.contains("原因未知"), "Legacy failure was reclassified");
            if (m.task.equals("cancel")) check(en.isEmpty(), "Cancellation became a startup failure");
            count++;
        }
        check(count == 4 && state.runs.isEmpty(), "Startup failure invented a Run or duplicated a row");
        check(state.messages("other", "", false, false).isEmpty(), "Startup notice crossed conversations");
        startupEvent("session", "handover_failed", "无法核验此前的对话历史，请新建对话，以免丢失上下文。", "Could not verify the previous conversation history. Start a new conversation to avoid losing context.");
        startupEvent("session", "busy", "对话正忙，请等待清理完成后重试。", "The conversation is busy. Wait for cleanup to finish, then retry.");
        startupEvent("runtime", "check_failed", "运行环境检查未通过，请检查所选 Bot 和工作区。", "Runtime checks failed. Check the selected Bot and workspace.");
        startupEvent("prompt", "prepare_failed", "无法准备任务提示词，请检查对话输入后重试。", "Could not prepare the task prompt. Check the conversation inputs and retry.");
        startupEvent("session", secret, "原因未知。", "Cause unknown.");
        startupEvent("runtime", "busy", "原因未知。", "Cause unknown.");
    }
    private static void startupEvent(String stage, String reason, String zh, String en) {
        ChatState state = new ChatState("p");
        String secret = "RAW_FIXTURE_SECRET";
        state.event(obj("id", 1, "task_id", "t", "type", "task_failed", "payload", obj("summary", secret, "pre_run_failure", obj("stage", stage, "reason", reason, "detail", secret)).toString()));
        state.tasks(new JSONArray().put(task("t", "failed", 0)));
        int count = 0;
        for (ChatState.Message m : state.messages("c", "", false, false)) {
            if (m.user) continue;
            check(m.notice(true).equals("任务未启动：" + zh) && m.notice(false).equals("Task did not start: " + en) && !m.text.contains(secret), "Wrong startup notice for " + stage + "/" + reason);
            count++;
        }
        check(count == 1, "Missing startup notice for " + stage + "/" + reason);
    }
    private static void memberTimeline() {
        ChatState state = new ChatState("p");
        JSONObject a = obj("id", "a", "parent_id", "root", "project_id", "p", "status", "completed", "handoff", obj("headline", "Saved conclusion."));
        JSONObject b = obj("id", "b", "parent_id", "root", "project_id", "p", "status", "running");
        JSONObject dm = obj("id", "dm", "project_id", "p", "channel", "direct", "assigned_employee_id", "member", "status", "completed");
        state.tasks(new JSONArray().put(task("root", "completed", 0)).put(a).put(b).put(dm));
        String full = "CHANGES_REQUESTED\nFix the parser.\n\nA longer explanation.";
        state.event(event(1, "a", "assistant_message_start", obj("index", 1)));
        state.event(event(2, "a", "text_delta", "Checking ")); state.event(event(3, "a", "text_delta", "the parser."));
        state.event(event(4, "a", "assistant_message_end", obj("index", 1)));
        state.event(event(5, "b", "text_delta", "Reading docs."));
        state.event(event(6, "root", "steer_queued", obj("id", "s", "message", "Prioritize this.")));
        state.event(event(7, "a", "assistant_message_start", obj("index", 2)));
        state.event(event(8, "a", "text_delta", "Found the issue."));
        state.event(event(9, "a", "assistant_message_end", obj("index", 2)));
        state.event(event(10, "a", "tool_execution_start", obj("toolCallId", "check")));
        state.event(event(11, "a", "tool_execution_end", obj("toolCallId", "check")));
        JSONObject done = event(12, "a", "task_completed", obj("reply", full)); state.event(done); state.event(done);
        state.event(event(13, "root", "task_completed", obj("reply", full)));
        state.event(event(14, "dm", "task_completed", obj("reply", full)));
        java.util.ArrayList<String> visible = new java.util.ArrayList<>();
        for (ChatState.Message row : state.messages("c", "", false, false)) {
            if (row.user && row.steer == null) continue;
            visible.add(row.conclusion == null ? row.text : row.conclusion);
            if (row.conclusion != null) check(full.equals(row.text), "Member lost the saved full reply");
        }
        check(visible.equals(java.util.Arrays.asList("Checking the parser.", "Reading docs.", "Prioritize this.", "Found the issue.", "CHANGES_REQUESTED Saved conclusion.", full)), "Bad member/leader chronology: " + visible);
        List<ChatState.Message> direct = state.messages("", "member", true, false);
        check(direct.size() == 2 && direct.get(1).conclusion == null && full.equals(direct.get(1).text), "Shortened direct answer");
    }
    private static void silentTools() {
        ChatState state = new ChatState("p");
        JSONObject member = obj("id", "m", "parent_id", "root", "project_id", "p", "status", "running");
        state.tasks(new JSONArray().put(task("root", "running", 0)).put(member));
        state.event(event(1, "root", "text_delta", "Starting."));
        for (int i = 0; i < 10; i++) {
            String owner = i % 2 == 0 ? "m" : "root";
            state.event(event(2 + i * 2, owner, "tool_execution_start", obj("toolCallId", "call" + i)));
            state.event(event(3 + i * 2, owner, "tool_execution_end", obj("toolCallId", "call" + i)));
            List<ChatState.Message> chat = state.messages("c", "", false, false);
            check(chat.size() == 2 && chat.get(1).text.equals("Starting."), "Live tools split the main chat");
        }
        state.event(event(22, "root", "text_delta", "Finished."));
        state.event(event(23, "root", "task_completed", obj("reply", "Finished.")));
        List<ChatState.Message> chat = state.messages("c", "", false, false);
        check(chat.size() == 2 && chat.get(1).text.equals("Starting.\n\nFinished."), "Tool-only member split the reply");
        check(state.inspectionRun(member).tools.size() == 5 && chat.get(1).run.tools.size() == 5, "Missing execution records");
        ChatState steered = new ChatState("p");
        steered.tasks(new JSONArray().put(task("root", "running", 0)));
        steered.event(event(1, "root", "tool_execution_start", obj("toolCallId", "silent")));
        steered.event(event(2, "root", "steer_queued", obj("id", "s", "message", "Adjust.")));
        List<ChatState.Message> pending = steered.messages("c", "", false, false);
        check(pending.size() == 3 && pending.get(1).steer != null && !pending.get(2).historical
                && pending.get(2).run.tools.size() == 1, "Steer left an empty tool row or lost the active run");
    }
    private static void runProgress() {
        ChatState state = new ChatState("p");
        JSONObject owner = task("a", "running", 0);
        state.tasks(new JSONArray().put(owner));
        state.event(event(1, "a", "todo_update", obj("todos", new JSONArray()
                .put(obj("status", "completed", "content", "First"))
                .put(obj("status", "cancelled", "content", "Dropped"))
                .put(obj("status", "in_progress", "content", "Second")))));
        RunProgress p = state.inspectionRun(owner).progress;
        check(p.fraction().equals("1/2"), "Cancelled work changed checklist progress");
        state.event(event(2, "a", "todo_update", obj("todos", new JSONArray())));
        state.event(event(1, "a", "todo_update", obj("todos", new JSONArray().put(obj("status", "pending", "content", "Replay")))));
        check(p.steps.isEmpty(), "Cleared checklist reappeared");
        state.event(event(3, "a", "model_observation", obj("run_speed", obj("output_tokens", 400, "duration_ms", 4000, "measured_calls", 2, "partial", true))));
        state.event(event(4, "a", "model_observation", obj("run_speed", obj("output_tokens", 400, "duration_ms", 1000, "measured_calls", 1))));
        check(p.speed.partial && p.speed.perSecond == 100, "Late cumulative snapshot changed speed");
        JSONObject counts = obj("input", 100, "output", 400, "cacheRead", 500, "cacheWrite", 0);
        state.event(event(5, "a", "context_usage", obj("tokens", counts)));
        check(p.tokens.isEmpty(), "Session tokens leaked into a Run");
        state.event(event(6, "a", "context_usage", obj("usage_scope", "run", "tokens", counts)));
        check(p.tokens.equals("~1K"), "Live usage not marked partial");
        state.event(event(7, "a", "context_usage", obj("usage_scope", "unknown", "tokens", counts)));
        check(p.tokens.isEmpty(), "Reset baseline retained a number");
        check(state.inspectionRun(obj("id", "a", "status", "running", "run_id", "new")) == null, "Fresh run inherited old speed");
    }
    static void steerFollowup() {
        ChatState state = new ChatState("p");
        JSONObject child = obj("id", "child", "project_id", "p", "conversation_id", "c", "parent_id", "root", "assigned_employee_id", "ui", "status", "completed");
        JSONObject other = obj("id", "other", "project_id", "p", "conversation_id", "another", "status", "completed");
        state.tasks(new JSONArray().put(task("root", "running", 1)).put(child).put(other));
        state.event(event(1, "root", "steer_queued", obj("id", "change", "message", "Style")));
        JSONObject copy = obj("id", "change", "employee_id", "ui", "recipient_task_id", "child", "recipient_steer_id", "copy");
        state.event(event(5, "child", "task_completed", obj("reply", "done", "steer_reports", obj("copy", "pending"))));
        state.event(event(6, "other", "task_completed", obj("reply", "not in this chat")));
        JSONObject receipt = obj("id", 3, "task_id", "root", "run_id", "run_child", "type", "steer_recipient_delivered", "payload", copy.toString());
        state.event(receipt); state.event(receipt); state.event(event(2, "root", "steer_recipient_queued", copy));
        SteerState.Recipient r = state.steering.entries.get("change").recipients.get("child");
        check(r.report(state, "root").equals("pending") && r.report(state, "other").isEmpty(), "Out-of-order or cross-scope receipt");
        ChatCatchup window = new ChatCatchup("p|c:c", 1);
        check(!window.update(state, "c", "", false) && !window.matches("p|c:another"), "Premature or cross-chat catch-up");
        window.replayed(6); window.replayed(8);
        state.event(event(7, "root", "task_completed", obj("reply", "live")));
        check(window.update(state,"c","",false) && window.completed == 1 && window.reports == 1 && window.pending == 1, "Wrong catch-up boundary");
        r.run = "replaced"; check(r.report(state,"root").isEmpty(), "Stale run credited"); r.run = "run_child";
        r.copy = "other"; check(r.report(state,"root").isEmpty(), "Cross-copy credit"); r.copy = "copy";
        state.runs.get("child:run_child").steerReports = obj("copy", "verified");
        check(r.report(state,"root").isEmpty(), "Unknown state became verification");
        state.runs.get("child:run_child").steerReports = null;
        check(r.report(state,"root").isEmpty(), "Legacy delivery became implementation");
    }
    static void run(Activity activity) {
        steerFollowup();
        runProgress();
        providerEvents();
        memberTimeline();
        silentTools();
        ChatState state = new ChatState("p");
        state.tasks(new JSONArray().put(task("old", "completed", 0)).put(task("active", "running", 2)).put(task("new", "pending", 4)));
        state.event(event(1, "old", "task_completed", obj("status", "completed", "reply", "OLD")));
        state.event(event(3, "active", "text_delta", "Before"));
        JSONObject queued = event(5, "active", "steer_queued", obj("id", "s1", "message", "Change direction"));
        state.event(event(4, "active", "thinking_delta", "First step"));
        state.event(queued); state.event(event(6, "active", "text_delta", "After"));
        JSONObject lateThought = event(10, "active", "thinking_delta", "Still working");
        lateThought.remove("created_at"); state.event(lateThought); state.event(lateThought);
        // Published below the ordinary SSE cursor, then replayed queue must not downgrade delivery.
        state.event(event(8, "active", "steer_delivered", obj("id", "s1"))); state.event(queued);
        state.event(event(11, "active", "steer_recipient_failed", obj("id", "s1", "recipient_task_id", "child", "employee_id", "frontend")));
        List<ChatState.Message> messages = state.messages("c", "", false, false);
        int next = -1, steer = -1, before = -1, after = -1, thoughtRows = 0, copies = 0;
        for (int i = 0; i < messages.size(); i++) {
            ChatState.Message message = messages.get(i);
            if (message.user && message.task.equals("new")) next = i;
            if (message.steer != null) { steer = i; copies++; check(message.steer.status.equals("delivered") && message.steer.failed(), "Steer receipt/recipient status lost or downgraded"); }
            if (!message.user && message.text.equals("Before")) before = i;
            if (!message.user && message.text.equals("After")) after = i;
            if (message.text.contains("First step") || message.text.contains("Still working")) thoughtRows++;
        }
        check(copies == 1 && before < next && next < steer && steer < after, "Steer was duplicated, inserted into an old round, or did not split the reply");
        // Thinking stays in execution details, in event order around the steer, never as chat rows.
        check(thoughtRows == 0, "Thinking became chat rows");
        List<String> kinds = new java.util.ArrayList<>();
        for (ChatState.Segment segment : state.runs.get("active:run_active").segments) kinds.add(segment.kind.name());
        check(kinds.equals(java.util.Arrays.asList("SPEECH", "THOUGHT", "SPEECH", "THOUGHT")), "Detail timeline lost event order: " + kinds);
        check(ChatState.string(state.steerRoot("c", "", false), "id").equals("active"), "Steer chose a queued root over the active root");
        check(state.messages("other", "", false, false).isEmpty() && state.steerRoot("other", "", false) == null, "Steer crossed conversations");
        state.event(event(12, "active", "task_completed", obj("status", "completed", "reply", "BeforeAfter")));
        StringBuilder finalText = new StringBuilder();
        for (ChatState.Message message : state.messages("c", "", false, false)) if (!message.user && message.task.equals("active")) finalText.append(message.text);
        check(finalText.toString().equals("BeforeAfter"), "Terminal reply duplicated or lost a steer slice: " + finalText);
        ChatState loop = new ChatState("p"); loop.tasks(new JSONArray().put(obj("id", "loop", "project_id", "p", "conversation_id", "c", "channel", "project", "status", "running", "loop_id", "scheduled")));
        check(loop.steerRoot("c", "", false) == null, "Loop became steerable");
        ChatState handover = new ChatState("p");
        JSONObject directRoot = obj("id", "direct", "project_id", "p", "conversation_id", "c", "channel", "project", "mode", "direct", "status", "running");
        handover.tasks(new JSONArray().put(directRoot)); check(handover.teamHandover("c"), "Direct-only roots cannot hand over");
        handover.tasks(new JSONArray().put(directRoot).put(task("team", "pending", 2))); check(!handover.teamHandover("c"), "Mixed roots incorrectly trigger a handover");
        handover.tasks(new JSONArray().put(directRoot).put(task("team", "completed", 2))); check(handover.teamHandover("c"), "Completed team history blocks a direct handover");

        boolean previous = NativeHaptics.enabled(activity);
        ViewGroup parent = (ViewGroup) activity.getWindow().getDecorView();
        final int[] count = {0};
        View probe = new View(activity) { @Override public boolean performHapticFeedback(int constant) { count[0]++; return true; } };
        parent.addView(probe, new ViewGroup.LayoutParams(1, 1));
        try {
            NativeHaptics.setEnabled(activity, false); NativeHaptics.tick(probe); NativeHaptics.confirm(probe); NativeHaptics.reject(probe);
            check(count[0] == 0, "Haptics ignored phone preference");
            SystemClock.sleep(170); NativeHaptics.setEnabled(activity, true); NativeHaptics.tick(probe); NativeHaptics.tick(probe);
            check(count[0] == 1, "Nested click haptics were not coalesced");
            NativeHaptics.confirm(probe); check(count[0] == 2, "Acknowledgement was swallowed by the earlier click");
            NativeHaptics.reject(probe); check(count[0] == 2, "Duplicate outcome was not coalesced");
        } finally { parent.removeView(probe); NativeHaptics.setEnabled(activity, previous); }
    }
}
