package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

public final class MobileSyncProtocolTest {
    private static JSONObject session(String versions, String features) { return ChatState.json("{\"mobile_sync\":{\"server_instance_id\":\"ins\",\"history_epoch\":\"e1\",\"versions\":" + versions + ",\"features\":" + features + "}}"); }
    private static ApiClient.Failure failure(int status, String code) { return new ApiClient.Failure(status, "x", code.isEmpty() ? "" : "{\"code\":\"" + code + "\"}"); }

    @Test public void capabilityNeedsTheVersionAndTheParts() {
        assertNotNull(MobileSyncProtocol.Host.of(session("[1,2]", "[\"turn_snapshot\",\"scoped_stream\"]")));
        for (JSONObject other : new JSONObject[]{null, new JSONObject(), session("[2]", "[\"turn_snapshot\",\"scoped_stream\"]"), session("[1]", "[\"turn_snapshot\"]"), session("null", "null"),
                ChatState.json("{\"mobile_sync\":{\"versions\":[1],\"features\":[\"turn_snapshot\",\"scoped_stream\"],\"server_instance_id\":\"\",\"history_epoch\":\"e\"}}")}) assertNull(MobileSyncProtocol.Host.of(other));
    }
    @Test public void aScopeIsOneChatOrNothing() throws Exception {
        assertEquals("v=1&project_id=p&channel=project&conversation_id=c%201", ChatScope.of("p", "c 1", "").query());
        assertEquals("v=1&project_id=direct_b&channel=direct&conversation_id=&direct_employee_id=b", ChatScope.of("direct_b", "ignored", "b").query());
        assertNull("never the whole project", ChatScope.of("p", "", "")); assertNull(ChatScope.of("", "c", "")); assertNull(ChatScope.of("p", " c", "")); assertNull(ChatScope.of("p", null, null));
        assertTrue(SyncFixture.SCOPE.matches(SyncFixture.key())); assertFalse(SyncFixture.SCOPE.matches(SyncFixture.key().put("channel", "direct"))); assertFalse(SyncFixture.SCOPE.matches(null));
        assertEquals("project_id=p&conversation_id=c&tail_roots=1&around_task_id=t", SyncFixture.SCOPE.taskQuery(TaskPage.AROUND_TASK, "t", 1));
    }
    @Test public void requestsNameOneAnchorAndBoundedRefreshes() {
        assertEquals("/api/mobile/sync?v=1&project_id=p&channel=project&conversation_id=c&history_epoch=e1&tail_roots=20&before_root_id=t1", MobileSyncProtocol.sync(SyncFixture.SCOPE, SyncFixture.HOST, TaskPage.BEFORE, "t1", 20, Collections.emptyList()));
        List<String> many = new ArrayList<>(); for (int i = 0; i < 40; i++) many.add("r" + i);
        assertEquals(32, MobileSyncProtocol.sync(SyncFixture.SCOPE, SyncFixture.HOST, "", "", 1, many).split("refresh_root_id=").length - 1);
        assertEquals("/api/mobile/events?v=1&project_id=p&channel=project&conversation_id=c&history_epoch=e1&project_updates=1&after_id=7", MobileSyncProtocol.events(SyncFixture.SCOPE, SyncFixture.HOST, 7, null));
        assertTrue("the known folder binding goes along, 0 included", MobileSyncProtocol.events(SyncFixture.SCOPE, SyncFixture.HOST, 7, 0L).endsWith("&project_updates=1&binding_revision=0&after_id=7"));
        assertTrue(MobileSyncProtocol.thinking(SyncFixture.SCOPE, SyncFixture.HOST, "t", "r", 3, 9, 0).endsWith("&task_id=t&run_id=r&first_event_id=3&last_event_id=9&after_id=0"));
    }
    @Test public void onlyAMissingRouteOrVersionGoesBackToTheOldApi() {
        for (ApiClient.Failure failure : Arrays.asList(failure(404, ""), failure(405, ""), failure(501, ""), failure(400, "unsupported_sync_version"))) assertEquals(MobileSyncProtocol.Fault.UNSUPPORTED, MobileSyncProtocol.fault(failure));
        assertEquals(MobileSyncProtocol.Fault.GONE, MobileSyncProtocol.fault(failure(404, "scope_not_found"))); assertEquals(MobileSyncProtocol.Fault.NO_ANCHOR, MobileSyncProtocol.fault(failure(404, "anchor_not_found")));
        for (ApiClient.Failure failure : Arrays.asList(failure(409, "history_epoch_changed"), failure(409, "cursor_ahead"), failure(410, ""))) assertEquals(MobileSyncProtocol.Fault.RESET, MobileSyncProtocol.fault(failure));
        for (ApiClient.Failure failure : Arrays.asList(failure(401, ""), failure(403, ""), failure(400, "invalid_sync_query"), failure(400, "cursor_mismatch"), failure(404, "something_new"), failure(500, "sync_unavailable"), failure(503, ""), failure(0, ""), failure(422, "other")))
            assertEquals(String.valueOf(failure.status), MobileSyncProtocol.Fault.OTHER, MobileSyncProtocol.fault(failure));
        assertTrue(TaskPage.tooLarge(failure(422, "turn_too_large")) && TaskPage.tooLarge(failure(422, "active_window_too_large"))); assertFalse(TaskPage.tooLarge(failure(422, "other")));
        assertEquals(MobileSyncProtocol.Fault.OTHER, MobileSyncProtocol.fault(new java.net.SocketTimeoutException()));
    }
    @Test public void snapshotsMustBeWholeAndCarryRuntimeState() throws Exception {
        SyncFixture host = new SyncFixture(); host.task("t", "", "running"); host.event("t", "text_delta", "a"); JSONObject answer = host.tail(1);
        answer.getJSONObject("runtime_overlay").put("tasks", new JSONArray().put(new JSONObject().put("task_id", "t").put("run_id", "r-t").put("phase", "waiting_approval").put("plan_state", "")));
        MobileSyncProtocol.Snapshot snapshot = SyncFixture.read(answer).snapshots.get(0); assertTrue(snapshot.ours && snapshot.has("t")); assertFalse(snapshot.has("x"));
        assertEquals("waiting_approval", snapshot.window.getJSONArray("tasks").getJSONObject(0).getString("phase")); assertTrue(snapshot.turns.get(0).complete);
        answer.getJSONObject("runtime_overlay").getJSONArray("tasks").getJSONObject(0).put("run_id", "older"); assertFalse(SyncFixture.read(answer).snapshots.get(0).window.getJSONArray("tasks").getJSONObject(0).has("phase"));
        for (String part : new String[]{"window", "turns", "pinned_turns", "runtime_overlay", "through_event_id"}) { JSONObject broken = new JSONObject(answer.toString()); broken.remove(part); assertThrows(part, ApiClient.Failure.class, () -> SyncFixture.read(broken)); }
    }

    private final List<String> asked = new ArrayList<>();
    private static ChatSyncCoordinator.Plan plan(boolean cold, List<String> refresh, String focus) { return new ChatSyncCoordinator.Plan(SyncFixture.SCOPE, SyncFixture.HOST, cold, refresh, focus); }
    @Test public void aDeletedTurnIsDroppedFromTheRefresh() throws Exception {
        SyncFixture host = new SyncFixture(); host.task("t", "", "completed");
        TaskReads.Result read = TaskReads.sync(path -> { asked.add(path); if (path.contains("refresh_root_id")) throw failure(404, "anchor_not_found"); return host.tail(1); }, plan(false, Collections.singletonList("gone"), ""));
        assertEquals(1, read.snapshots.size()); assertEquals(2, asked.size()); assertTrue(asked.get(0).contains("tail_roots=1&"));
        assertThrows(ApiClient.Failure.class, () -> TaskReads.sync(path -> { throw failure(404, "scope_not_found"); }, plan(true, Collections.emptyList(), "")));
    }
    @Test public void aSearchTargetIsReadToo() throws Exception {
        SyncFixture host = new SyncFixture(); for (int i = 0; i < 30; i++) host.task("t" + i, "", "completed");
        TaskReads.Source source = path -> { asked.add(path); return path.contains("around_task_id=t2") ? host.around("t2") : host.tail(20); };
        assertEquals(2, TaskReads.sync(source, plan(true, Collections.emptyList(), "t2")).snapshots.size()); assertTrue(asked.get(1).contains("tail_roots=11&around_task_id=t2"));
        asked.clear(); assertEquals(1, TaskReads.sync(source, plan(true, Collections.emptyList(), "t29")).snapshots.size()); assertEquals(1, asked.size());
    }
    @Test public void oversizedTurnsAreReadOneByOneInTheSameChat() throws Exception {
        SyncFixture host = new SyncFixture(); for (int i = 0; i < 40; i++) host.task("t" + i, "", i < 3 ? "running" : "completed");
        TaskReads.Source source = path -> {
            asked.add(path);
            if (path.startsWith("/api/mobile/sync")) throw new ApiClient.Failure(422, "x", "{\"code\":\"active_window_too_large\",\"roots\":[{\"root_id\":\"t0\"},{\"root_id\":\"t1\"},{\"root_id\":\"t2\"}]}");
            String around = path.contains("around_task_id=") ? path.substring(path.indexOf("around_task_id=") + 15) : "";
            if (around.equals("t1")) throw failure(404, "");
            return around.isEmpty() ? host.tail(20).getJSONObject("window") : host.around(around).getJSONObject("window");
        };
        TaskReads.Result read = TaskReads.sync(source, plan(true, Collections.emptyList(), "")); assertTrue(read.oversized); assertEquals(3, read.pages.size());
        for (String path : asked) assertTrue("never the whole project: " + path, path.contains("conversation_id=c"));
        ChatState chat = SyncFixture.chat(); chat.sync.accept(read); assertTrue(chat.tasks.containsKey("t0") && chat.tasks.containsKey("t2") && chat.tasks.containsKey("t39"));
    }
    @Test public void olderComputersKeepTheirOwnRead() throws Exception {
        ChatState chat = new ChatState("p", "c", new ChatState.ProjectData());
        assertNotNull(TaskReads.legacy(path -> { asked.add(path); return new JSONArray(); }, chat, new TaskPage(), "").full); assertEquals("/api/tasks?project_id=p&conversation_id=c&tail_roots=20", asked.get(0));
        assertNull(TaskReads.legacy(path -> { throw failure(400, ""); }, chat, new TaskPage(), "")); assertThrows(ApiClient.Failure.class, () -> TaskReads.legacy(path -> { throw failure(500, ""); }, chat, new TaskPage(), ""));
    }
}
