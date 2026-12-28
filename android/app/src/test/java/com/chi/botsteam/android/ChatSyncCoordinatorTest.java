package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Random;

public final class ChatSyncCoordinatorTest {
    private final SyncFixture host = new SyncFixture();
    private final ChatState chat = SyncFixture.chat();
    private final ChatSyncCoordinator sync = chat.sync;

    private void turns(int count) throws Exception {
        for (int i = 1; i <= count; i++) { host.task("t" + i, "", "completed"); host.event("t" + i, "text_delta", "Reply "); host.event("t" + i, "text_delta", String.valueOf(i)); host.event("t" + i, "task_completed", "{\"status\":\"completed\",\"reply\":\"Reply " + i + "\"}"); }
    }
    private List<StreamEvent> read(JSONObject answer) throws Exception { return sync.accept(SyncFixture.read(answer)); }
    private void connect() throws Exception { sync.connect(); sync.offer(SyncFixture.open()); }
    private List<StreamEvent> send(long id) throws Exception { for (JSONObject event : host.log) if (event.getLong("id") == id) return sync.offer(SyncFixture.frame(event)); throw new AssertionError(id); }
    private String expected() throws Exception { ChatState whole = SyncFixture.chat(); whole.sync.accept(SyncFixture.read(host.tail(100))); return SyncFixture.text(whole); }

    @Test public void theSnapshotIsTheTranscriptAndTheCursor() throws Exception {
        turns(3); assertFalse(sync.started()); assertTrue(sync.plan("").cold);
        read(host.tail(20));
        assertTrue(chat.replayed && chat.loaded && chat.paged); assertFalse("the stream has not confirmed it yet", chat.replayComplete);
        assertTrue(SyncFixture.text(chat).contains("< t3 Reply 3")); assertEquals(9, sync.through()); assertEquals(9, chat.cursor); assertFalse(sync.plan("").cold);
    }
    @Test public void replacingWindowAlsoReleasesRemovedRunsAndTheirIndexes() throws Exception {
        turns(2); read(host.tail(20));
        assertFalse(chat.taskRuns("t1").isEmpty());
        host.tasks.remove("t1"); host.log.removeIf(event -> event.optString("task_id").equals("t1"));
        read(host.tail(20));
        assertFalse(chat.tasks.containsKey("t1")); assertTrue(chat.taskRuns("t1").isEmpty());
        assertEquals(1, chat.runs.size()); assertFalse(chat.taskRuns("t2").isEmpty());
        assertEquals(expected(), SyncFixture.text(chat));
    }
    @Test public void streamFramesMoveTheCursorInOrder() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); read(host.tail(20)); connect();
        long id = host.event("t1", "text_delta", "b"); assertEquals(1, send(id).size()); assertTrue("again after a reconnect", send(id).isEmpty());
        host.elsewhere(); assertTrue(sync.offer(SyncFixture.named("checkpoint", 3)).isEmpty()); assertEquals("other chats only move the cursor", 3, sync.through());
        assertEquals("stream_ready", sync.offer(SyncFixture.named("stream_ready", 5)).get(0).type); assertEquals(5, sync.through());
        assertEquals("project_update", sync.offer(StreamEvent.frame("project_update", "{}")).get(0).type); assertEquals(5, sync.through());
        assertTrue(SyncFixture.text(chat).contains("< t1 ab\n"));
    }
    @Test public void pauseReleasesHeldFramesAndReplaysTheGapOnReturn() throws Exception {
        turns(1); read(host.tail(20)); connect(); long cursor = sync.through(), bytes = sync.bytes();
        host.task("new", "", "running"); long next = host.event("new", "text_delta", "late reply");
        assertTrue(send(next).isEmpty()); assertEquals("new", sync.missing()); assertTrue(sync.bytes() > bytes);
        sync.disconnect(); assertEquals(bytes, sync.bytes()); assertEquals("", sync.missing());
        assertEquals(cursor, sync.connect()); sync.offer(SyncFixture.open()); send(next); assertEquals("new", sync.missing());
        sync.filled("new", SyncFixture.read(host.around("new")));
        assertEquals(next, sync.through()); assertEquals(expected(), SyncFixture.text(chat));
    }
    @Test public void anotherHistoryIsNeverContinued() throws Exception {
        turns(1); read(host.tail(20)); sync.connect();
        send(1); assertTrue("events before sync_open", sync.reset());
        ChatState second = SyncFixture.chat(); second.sync.accept(SyncFixture.read(host.tail(20))); second.sync.connect();
        second.sync.offer(StreamEvent.frame("sync_open", SyncFixture.open().payload.replace("\"e1\"", "\"e2\""))); assertTrue(second.sync.reset());
        ChatState third = SyncFixture.chat(); third.sync.accept(SyncFixture.read(host.tail(20))); third.sync.connect(); third.sync.offer(SyncFixture.open());
        third.sync.offer(StreamEvent.frame("sync_reset", "{\"code\":\"history_epoch_changed\",\"reset\":true}")); assertTrue(third.sync.reset()); assertTrue(third.sync.offer(SyncFixture.named("checkpoint", 99)).isEmpty()); assertNull(third.sync.checkpoint());
        ChatState fourth = SyncFixture.chat(); fourth.sync.accept(SyncFixture.read(host.tail(20).put("history_epoch", "e2"))); assertTrue(fourth.sync.reset()); assertFalse(fourth.loaded);
        ChatState fifth = SyncFixture.chat(); fifth.sync.accept(SyncFixture.read(host.tail(20).put("scope_key", SyncFixture.key().put("conversation_id", "other")))); assertTrue("another chat's answer", fifth.sync.reset());
    }
    @Test public void loadingEarlierNeverMovesTheStreamCursor() throws Exception {
        turns(30); read(host.tail(20)); connect(); long cursor = sync.through(); assertEquals(10, chat.window.before()); assertEquals("t11", chat.window.firstRoot());
        host.elsewhere(); host.elsewhere(); read(host.snapshot(1, 10));
        assertEquals(cursor, sync.through()); assertEquals(0, chat.window.before()); assertEquals(expected(), SyncFixture.text(chat));
    }
    @Test public void aPageAheadOfTheStreamSwallowsWhatItAlreadyHolds() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); read(host.tail(20)); connect();
        long b = host.event("t1", "text_delta", "b"), c; host.elsewhere(); read(host.tail(1)); // K = 3, C = 1
        assertEquals(1, sync.through()); assertTrue(send(b).isEmpty()); assertEquals(b, sync.through());
        c = host.event("t1", "text_delta", "c"); assertEquals(1, send(c).size()); assertTrue(SyncFixture.text(chat).contains("< t1 abc\n"));
    }
    @Test public void aPageBehindTheStreamKeepsTheNewerText() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); read(host.tail(20)); connect();
        host.elsewhere(); JSONObject late = host.tail(1); host.elsewhere(); long b = host.event("t1", "text_delta", "b"); send(b); read(late);
        assertTrue(SyncFixture.text(chat).contains("< t1 ab\n")); assertTrue("still not repeated", send(b).isEmpty()); assertFalse(sync.takeRefresh());
    }
    @Test public void textCutByTheSnapshotEdgeIsReadAgain() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); read(host.tail(20)); connect();
        host.event("t1", "text_delta", "b"); JSONObject edge = host.tail(1); host.event("t1", "text_delta", "c");
        JSONObject merged = SyncFixture.project(host.log).get(0).put("first_id", 2).put("payload", "bc"); // one stream frame for both
        sync.offer(SyncFixture.frame(merged)); assertTrue(SyncFixture.text(chat).contains("< t1 abc\n"));
        read(edge); assertTrue("neither doubled nor trusted", sync.takeRefresh()); assertEquals(Collections.singletonList("t1"), sync.plan("").refresh); assertNull(sync.checkpoint());
        read(host.tail(1)); assertTrue(SyncFixture.text(chat).contains("< t1 abc\n")); assertFalse(sync.takeRefresh()); assertNotNull(sync.checkpoint());
        // The other way round: the snapshot is ahead, and a frame reaches past it.
        host.event("t1", "text_delta", "d"); read(host.tail(1)); host.event("t1", "text_delta", "e");
        sync.offer(SyncFixture.frame(new JSONObject(merged.toString()).put("id", 5).put("first_id", 4).put("payload", "de"))); assertTrue(sync.takeRefresh());
        read(host.tail(1)); assertTrue(SyncFixture.text(chat).contains("< t1 abcde\n")); assertEquals(5, sync.through());
    }
    @Test public void overtakenAnswersAreIgnored() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); JSONObject old = host.tail(20); host.tasks.get("t1").put("status", "completed"); read(host.tail(20)); read(old);
        assertEquals("completed", chat.tasks.get("t1").getString("status"));
    }
    @Test public void anUnknownTaskHoldsTheStreamUntilItsTurnIsRead() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); read(host.tail(20)); connect(); assertEquals("", sync.missing());
        host.task("child", "t1", "running"); long first = host.event("child", "text_delta", "x"); assertTrue(send(first).isEmpty());
        long known = host.event("t1", "text_delta", "b"); assertTrue("order is kept", send(known).isEmpty()); assertTrue(sync.offer(SyncFixture.named("checkpoint", known)).isEmpty());
        assertEquals("the cursor waits before the gap", 1, sync.through()); assertNull(sync.checkpoint());
        assertEquals("child", sync.missing()); assertEquals("asked once", "", sync.missing());
        long later = host.event("child", "text_delta", "y"); JSONObject answer = host.around("child"); long after = host.event("child", "text_delta", "z"); send(later); send(after);
        List<StreamEvent> released = sync.filled("child", SyncFixture.read(answer)); assertEquals("what the turn already holds is not repeated", 1, released.size()); assertEquals("z", released.get(0).payload);
        assertEquals(after, sync.through()); assertEquals(expected(), SyncFixture.text(chat));
    }
    @Test public void aTaskThatIsNotHereDoesNotBlockTheStream() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect(); host.task("gone", "", "running"); long id = host.event("gone", "text_delta", "x"), known = host.event("t1", "text_delta", "a");
        send(id); send(known); assertEquals("gone", sync.missing()); assertEquals(1, sync.filled("gone", null).size()); assertEquals(known, sync.through());
        assertTrue(send(host.event("gone", "text_delta", "y")).isEmpty()); assertEquals("", sync.missing());
    }
    @Test public void holdingIsBounded() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect(); JSONObject event = new JSONObject().put("task_id", "new").put("run_id", "r").put("type", "text_delta").put("payload", "x");
        for (int i = 1; i <= ChatSyncCoordinator.MAX_HELD; i++) sync.offer(SyncFixture.frame(event.put("id", i))); assertFalse(sync.overflowed());
        sync.offer(SyncFixture.frame(event.put("id", 5000))); assertTrue(sync.overflowed()); assertEquals("", sync.missing()); assertEquals(0, sync.through());
        sync.connect(); assertFalse("a new connection starts before the gap", sync.overflowed()); sync.offer(SyncFixture.open());
        event.put("payload", "x".repeat(600_000)); sync.offer(SyncFixture.frame(event.put("id", 1))); assertFalse(sync.overflowed()); sync.offer(SyncFixture.frame(event.put("id", 2))); assertTrue(sync.overflowed());
    }
    @Test public void incompleteTurnsAreMarkedAndNotKept() throws Exception {
        turns(2); JSONObject answer = host.tail(20); answer.getJSONArray("turns").getJSONObject(1).put("complete", false).put("gaps", new JSONArray().put(new JSONObject().put("first_id", 4).put("last_id", 6).put("reason", "snapshot_limit")));
        read(answer); assertTrue(chat.mobileGap); assertTrue(sync.incomplete("t2")); assertFalse(sync.incomplete("t1"));
        SyncCheckpoint kept = sync.checkpoint(); assertEquals(1, kept.roots.size()); assertEquals("t1", kept.roots.get(0).id);
        read(host.tail(20)); assertFalse(chat.mobileGap);
    }
    @Test public void anOmittedLiveEventMarksItsTurn() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect(); send(host.event("t1", "mobile_event_omitted", "{}")); assertTrue(chat.mobileGap && sync.incomplete("t1"));
    }
    @Test public void aMovingComputerIsReadOnceMoreNotForever() throws Exception {
        host.task("t1", "", "running"); host.dirty = true; read(host.tail(20)); assertTrue(sync.takeRefresh()); assertFalse(sync.takeRefresh()); read(host.tail(1)); assertFalse(sync.takeRefresh());
    }
    @Test public void refreshNamesTurnsStillOpenHere() throws Exception {
        host.task("t1", "", "running"); host.task("child", "t1", "pending"); turns(0); host.task("t2", "", "completed"); read(host.tail(20));
        assertEquals(Collections.singletonList("t1"), sync.plan("").refresh);
    }
    @Test public void historyDoesNotDisturbTheInboxOrOtherTurns() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "permission_requested", "{\"id\":\"p1\",\"status\":\"pending\"}"); chat.permissions.begin(false); chat.permissions.finish(Collections.emptyMap());
        read(host.tail(20)); assertTrue(chat.permissions.confirmed); assertTrue(chat.permissions.rows.isEmpty());
        connect(); send(host.event("t1", "permission_requested", "{\"id\":\"p2\",\"status\":\"pending\"}")); assertFalse(chat.permissions.confirmed); assertTrue(chat.permissions.rows.containsKey("p2"));
    }
    @Test public void steerReceiptsSurviveARebuild() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "Before."); host.event("t1", "steer_queued", "{\"id\":\"s\",\"message\":\"Turn\"}"); host.event("t1", "text_delta", "After.");
        read(host.tail(20)); String once = SyncFixture.text(chat); read(host.tail(1)); assertEquals(once, SyncFixture.text(chat)); assertTrue(once, once.contains("Before.\n> t1 Turn\n< t1 After."));
    }
    @Test public void thoughtsAreSummarizedAndToolsKeepTheirState() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect();
        send(host.event("t1", "thinking_summary", "{\"first_event_id\":1,\"last_event_id\":4,\"chars_utf16\":10,\"available\":true}")); send(host.event("t1", "thinking_summary", "{\"first_event_id\":5,\"last_event_id\":5,\"chars_utf16\":2,\"available\":true}"));
        send(host.event("t1", "tool_execution_start", "{\"toolCallId\":\"x\",\"toolName\":\"bash\",\"isError\":false}")); ChatState.Run run = chat.runs.get("t1:r-t1");
        assertEquals(12, run.thinkingChars); assertEquals(12, run.segments.get(0).chars); assertArrayEquals("neighbouring ranges are one", new long[]{1, 5, 1}, run.segments.get(0).ranges.get(0)); assertEquals(1, run.segments.get(0).ranges.size());
        assertEquals("tool_execution_start", run.tools.get("x").getString("type")); send(host.event("t1", "tool_execution_end", "{\"toolCallId\":\"x\",\"toolName\":\"bash\",\"isError\":false,\"exitCode\":0}")); assertEquals("tool_execution_end", run.tools.get("x").getString("type"));
    }
    @Test public void onlySummariesWhenTheComputerCannotFitTheTurns() throws Exception {
        turns(2); host.tasks.get("t2").put("result_summary", "Short"); TaskReads.Result read = new TaskReads.Result(); read.oversized = true; read.pages.add(host.tail(20).getJSONObject("window"));
        sync.accept(read); assertTrue(chat.loaded && chat.summaryOnly); assertFalse(sync.started() || chat.replayed); assertTrue(sync.plan("").cold); assertNull(sync.checkpoint());
        read(host.tail(20)); assertFalse(chat.summaryOnly); assertTrue(sync.started());
    }

    /** Any interleaving of stream frames, pages, refreshes and reconnects must end in exactly the computer's transcript. */
    @Test public void everyInterleavingConverges() throws Exception {
        for (int seed = 0; seed < 1500; seed++) {
            Random random = new Random(seed); SyncFixture host = new SyncFixture(); ChatState chat = SyncFixture.chat(); ChatSyncCoordinator sync = chat.sync;
            for (int i = 0; i < 4; i++) { host.task("t" + i, "", random.nextBoolean() ? "running" : "completed"); host.event("t" + i, "text_delta", "s" + i); }
            sync.accept(SyncFixture.read(host.tail(2))); long sent = sync.connect(); sync.offer(SyncFixture.open());
            List<JSONObject> inFlight = new ArrayList<>(); String filling = "";
            for (int step = 0; step < 60 || !sync.plan("").refresh.isEmpty() && step < 80; step++) {
                List<String> names = new ArrayList<>(host.tasks.keySet()); String any = names.get(random.nextInt(names.size()));
                switch (step >= 60 ? 9 : random.nextInt(9)) {
                    case 0: case 1: case 2: for (int i = random.nextInt(4); i >= 0; i--) host.event(any, "text_delta", "<" + host.next + ">"); break;
                    case 3: if (names.size() < 9) host.task("n" + names.size(), random.nextBoolean() ? any : "", "running"); break;
                    case 4: host.elsewhere(); break;
                    case 5: inFlight.add(random.nextBoolean() ? host.tail(1) : host.snapshot(1, 1 + random.nextInt(host.roots().size()))); break;
                    case 6: if (!inFlight.isEmpty()) sync.accept(SyncFixture.read(inFlight.remove(0))); break;
                    case 7: sent = sync.connect(); filling = ""; sync.offer(SyncFixture.open()); break;
                    default: break;
                }
                int size = random.nextInt(7); List<JSONObject> batch = new ArrayList<>(); for (JSONObject event : host.log) if (event.getLong("id") > sent && batch.size() < size) batch.add(event);
                for (JSONObject event : SyncFixture.project(batch)) { sync.offer(SyncFixture.frame(event)); sent = event.getLong("id"); }
                String missing = sync.missing(); if (!missing.isEmpty()) filling = missing;
                if (!filling.isEmpty() && random.nextInt(3) == 0) { sync.filled(filling, SyncFixture.read(host.around(filling))); filling = ""; }
                assertFalse("seed " + seed, sync.reset() || sync.overflowed()); assertTrue("cursor never passes what was sent", sync.through() <= host.through());
            }
            for (JSONObject event : host.log) if (event.getLong("id") > sent) sync.offer(SyncFixture.frame(event));
            for (int i = 0; i < 10; i++) { String missing = sync.missing(); if (missing.isEmpty()) missing = filling; filling = ""; if (missing.isEmpty()) break; sync.filled(missing, SyncFixture.read(host.around(missing))); }
            sync.offer(SyncFixture.named("checkpoint", host.through())); assertEquals("seed " + seed, host.through(), sync.through());
            sync.accept(SyncFixture.read(host.tail(1))); // the settled refresh, which also heals cut edges
            for (String root : sync.plan("").refresh) sync.accept(SyncFixture.read(host.around(root)));
            ChatState whole = SyncFixture.chat(); whole.sync.accept(SyncFixture.read(host.tail(100)));
            for (ChatState.Message message : whole.messages("c", "b", false, false)) if (chat.tasks.containsKey(message.task)) assertTrue("seed " + seed + " lost " + message.text + "\n" + SyncFixture.text(chat), SyncFixture.text(chat).contains(" " + message.task + " " + message.text + "\n"));
            sync.accept(SyncFixture.read(host.tail(100))); assertEquals("seed " + seed, SyncFixture.text(whole), SyncFixture.text(chat));
        }
    }

    private static List<String> types(List<StreamEvent> events) { List<String> out = new ArrayList<>(); for (StreamEvent event : events) out.add(event.type); return out; }
    @Test public void aFasterSnapshotDoesNotSwallowNotices() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect(); chat.permissions.begin(false); chat.permissions.finish(Collections.emptyMap());
        String[] notices = {"permission_requested", "question_pending", "plan_decision", "context_usage", "task_phase", "run_starting"}; List<Long> ids = new ArrayList<>();
        for (String type : notices) ids.add(host.event("t1", type, type.equals("run_starting") ? "b" : "{\"id\":\"" + type + "\",\"task_id\":\"t1\",\"status\":\"pending\"}"));
        long text = host.event("t1", "text_delta", "Once"), tool = host.event("t1", "tool_execution_start", "{\"toolCallId\":\"x\",\"toolName\":\"bash\"}");
        read(host.tail(1)); assertTrue("a snapshot alone leaves the inbox alone", chat.permissions.confirmed); String shown = SyncFixture.text(chat);
        for (int i = 0; i < notices.length; i++) assertEquals(Collections.singletonList(notices[i]), types(send(ids.get(i))));
        assertFalse(chat.permissions.confirmed); assertTrue(chat.permissions.rows.containsKey("permission_requested") && chat.questions.rows.containsKey("question_pending"));
        assertTrue("text and tools are not reported twice", send(text).isEmpty() && send(tool).isEmpty()); assertEquals(shown, SyncFixture.text(chat)); assertEquals(tool, sync.through());
        assertTrue("a repeated frame is not news", send(ids.get(0)).isEmpty());
    }
    @Test public void theFirstApprovalOfANewMemberIsReported() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect(); host.task("member", "t1", "running");
        send(host.event("member", "run_starting", "b")); send(host.event("member", "permission_requested", "{\"id\":\"p\",\"task_id\":\"member\",\"status\":\"pending\"}")); assertEquals("member", sync.missing());
        assertEquals(java.util.Arrays.asList("run_starting", "permission_requested"), types(sync.filled("member", SyncFixture.read(host.around("member"))))); assertTrue(chat.permissions.rows.containsKey("p"));
    }
    @Test public void aWaitingTaskWithoutItsCardAsksForTheInboxOncePerSnapshot() throws Exception {
        host.task("t1", "", "running").put("phase", "waiting_approval"); host.task("t2", "", "running").put("phase", "waiting_input"); host.task("t3", "", "completed").put("phase", "waiting_approval");
        assertFalse(sync.takePrompt(true)); read(host.tail(20)); assertTrue(sync.takePrompt(true)); assertTrue(sync.takePrompt(false)); assertFalse("not again for the same snapshot", sync.takePrompt(true) || sync.takePrompt(false));
        chat.permissions.rows.put("p", new JSONObject().put("task_id", "t1").put("status", "pending")); chat.questions.rows.put("q", new JSONObject().put("task_id", "t2").put("status", "answered"));
        read(host.tail(20)); assertFalse("it is there", sync.takePrompt(true)); assertTrue("an answered one is not what it waits for", sync.takePrompt(false));
        host.tasks.get("t1").put("phase", "running"); host.tasks.get("t2").put("phase", "waiting_children"); chat.permissions.rows.clear(); read(host.tail(20)); assertFalse(sync.takePrompt(true) || sync.takePrompt(false));
    }
    @Test public void aMovedProjectFolderIsPassedOn() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "a"); read(host.tail(20)); connect(); long before = sync.through();
        StreamEvent moved = StreamEvent.frame("project_path_changed", "{\"project_id\":\"p\",\"binding_revision\":3}"); assertEquals(Collections.singletonList(moved), sync.offer(moved));
        assertEquals(before, sync.through()); assertFalse(sync.reset());
    }
    @Test public void anAnswerForAnEarlierConnectionIsRecognized() throws Exception {
        host.task("t1", "", "running"); read(host.tail(20)); connect(); host.task("new", "", "running"); long id = host.event("new", "text_delta", "x");
        send(id); assertEquals("new", sync.missing()); long asked = sync.connection();
        connect(); assertNotEquals("the caller drops the old answer", asked, sync.connection()); send(id); assertEquals("asked for anew, once", "new", sync.missing()); assertEquals("", sync.missing());
        sync.filled("new", SyncFixture.read(host.tail(1))); assertEquals(id, sync.through()); assertTrue(SyncFixture.text(chat).endsWith("< new x\n"));
    }
    @Test public void readingAMissingTurnIsRetriedAFewTimesOnly() {
        ApiClient.Failure busy = new ApiClient.Failure(503, "x"); long total = 0;
        for (int attempt = 0; attempt < ChatSyncCoordinator.MAX_FILL_RETRIES; attempt++) { long delay = ChatSyncCoordinator.fillDelay(busy, attempt); assertEquals(1000L << attempt, delay); total += delay; }
        assertEquals(31_000, total); assertEquals(-1, ChatSyncCoordinator.fillDelay(busy, ChatSyncCoordinator.MAX_FILL_RETRIES)); assertEquals(1000, ChatSyncCoordinator.fillDelay(new java.net.SocketTimeoutException(), 0));
        assertEquals(-1, ChatSyncCoordinator.fillDelay(new ApiClient.Failure(403, "x"), 0)); assertEquals(-1, ChatSyncCoordinator.fillDelay(new ApiClient.Failure(404, "x", "{\"code\":\"scope_not_found\"}"), 0));
    }
    @Test public void aDeletedChatEndsAloneAChangedHistoryStartsOver() throws Exception {
        host.task("t1", "", "running"); host.event("t1", "text_delta", "Keep"); read(host.tail(20)); connect(); String shown = SyncFixture.text(chat);
        sync.offer(StreamEvent.frame("sync_reset", "{\"code\":\"scope_not_found\",\"reset\":true}")); assertTrue(sync.gone() && chat.gone()); assertFalse("not the whole history", sync.reset());
        assertNull("not kept again", sync.checkpoint()); assertEquals("", sync.missing()); assertTrue(send(host.event("t1", "text_delta", " more")).isEmpty()); assertTrue(read(host.tail(1)).isEmpty()); assertEquals("still readable", shown, SyncFixture.text(chat));
        assertEquals("Chat no longer on the computer", ChatPhase.sync(chat, true, false));
        ChatState other = SyncFixture.chat(); other.sync.accept(SyncFixture.read(host.tail(1))); other.sync.connect(); other.sync.offer(SyncFixture.open());
        other.sync.offer(StreamEvent.frame("sync_reset", "{\"code\":\"history_epoch_changed\",\"reset\":true}")); assertTrue(other.sync.reset()); assertFalse(other.gone());
        ChatState deleted = SyncFixture.chat(); deleted.sync.end(); assertTrue("a 404 ends it too", deleted.gone()); assertFalse(new ChatState("p").gone());
    }
}
