package com.chi.botsteam.android;

import org.junit.Test;

import java.io.IOException;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.Assert.*;

public class TaskCommandsTest {
    private static TaskCommands.TaskScope root(String project, String conversation, String mode, boolean loop) {
        return new TaskCommands.TaskScope(project, conversation, "", mode, loop);
    }

    @Test public void persistentCommandIsScopedToOneTask() {
        for (String prefix : List.of("/persist ", "/persistent ", "/goal\n")) {
            Map<String,Object> body = TaskCommands.create("p", "c", "bot", false, true, prefix + "verify changes").payload;
            assertEquals(true, body.get("persist"));
            assertEquals("verify changes", body.get("title"));
            assertEquals("verify changes", body.get("description"));
        }
        assertNull(TaskCommands.persistentGoal("/goals example"));
        assertFalse(TaskCommands.create("p", "c", "bot", false, true, "ordinary").payload.containsKey("persist"));
    }

    @Test public void activeAcpQueuesOnlyToSameTargetAndWaitingTeamCanSteer() {
        assertEquals(TaskCommands.Followup.QUEUE, TaskCommands.followup(true, false, true, true, true));
        assertEquals(TaskCommands.Followup.KEEP_DRAFT, TaskCommands.followup(true, false, true, false, true));
        assertEquals(TaskCommands.Followup.KEEP_DRAFT, TaskCommands.followup(true, false, false, false, false));
        assertEquals(TaskCommands.Followup.QUEUE, TaskCommands.followup(true, false, false, false, true));
        assertEquals(TaskCommands.Followup.STEER, TaskCommands.followup(false, false, true, true, true));
        assertEquals(TaskCommands.Followup.KEEP_DRAFT, TaskCommands.followup(false, false, true, false, false));
        assertEquals(TaskCommands.Followup.KEEP_DRAFT, TaskCommands.followup(false, false, false, false, false));
        assertEquals(TaskCommands.Followup.HANDOVER, TaskCommands.followup(true, true, false, true, false));
    }

    @Test public void multiTaskStandaloneDirectIssuesExactlyOneScopedPost() throws Exception {
        List<TaskCommands.TaskScope> history = Arrays.asList(
                root("p", "", "direct", false), root("p", "", "direct", false),
                root("p", "other", "leader", false), root("p", "loop", "direct", true));
        TaskCommands.Request stop = TaskCommands.stop("p", "stale-conversation", "bot_b", true, history);
        AtomicInteger writes = new AtomicInteger();
        String response = stop.execute((method, path, body) -> {
            writes.incrementAndGet();
            assertEquals("POST", method);
            assertEquals("/api/direct/stop", path);
            assertEquals(Map.of("project_id", "p", "assigned_employee_id", "bot_b"), body);
            return "stopped";
        });
        assertEquals("stopped", response);
        assertEquals(1, writes.get());
    }

    @Test public void conversationDirectKeepsConversationAcrossBotChanges() {
        List<TaskCommands.TaskScope> history = Arrays.asList(
                root("p", "c", "direct", false), root("p", "c", "direct", false));
        TaskCommands.Request before = TaskCommands.stop("p", "c", "bot_a", false, history);
        TaskCommands.Request after = TaskCommands.stop("p", "c", "bot_b", false, history);
        assertEquals("/api/direct/stop", before.path);
        assertEquals(before.path, after.path);
        assertEquals("c", before.payload.get("conversation_id"));
        assertEquals(Map.of("project_id", "p", "conversation_id", "c", "assigned_employee_id", "bot_b"), after.payload);
        assertFalse(after.payload.containsKey("task_ids"));
        assertFalse(after.payload.containsKey("expected_run_id"));
    }

    @Test public void teamHistoryKeepsTeamEndpointEvenWhenCurrentTargetIsDirect() {
        // History includes completed roots too, not merely the currently active Direct turn.
        TaskCommands.Request stop = TaskCommands.stop("p", "c", "bot_b", false, Arrays.asList(
                root("p", "c", "leader", false), root("p", "c", "direct", false)));
        assertEquals("/api/team/stop", stop.path);
        assertEquals(Map.of("project_id", "p", "conversation_id", "c"), stop.payload);
    }

    @Test public void loopRootNeverUsesDirectStop() {
        TaskCommands.Request stop = TaskCommands.stop("p", "c", "bot_b", false,
                Collections.singletonList(root("p", "c", "direct", true)));
        assertEquals("/api/team/stop", stop.path);
    }

    @Test public void unrelatedRootsAndChildrenDoNotWidenConversationScope() {
        TaskCommands.Request stop = TaskCommands.stop("p", "c", "bot_b", false, Arrays.asList(
                root("p", "other", "leader", false), root("other-project", "c", "leader", false),
                new TaskCommands.TaskScope("p", "c", "parent", "leader", true),
                root("p", "c", "direct", false)));
        assertEquals("/api/direct/stop", stop.path);
        assertEquals("c", stop.payload.get("conversation_id"));
    }

    @Test public void conflictIsPropagatedWithoutRetryOrCancelFallback() throws Exception {
        TaskCommands.Request stop = TaskCommands.stop("p", "c", "bot_b", false, Arrays.asList(
                root("p", "c", "direct", false), root("p", "c", "direct", false)));
        AtomicInteger writes = new AtomicInteger();
        IOException conflict = new IOException("HTTP 409: cleanup incomplete");
        try {
            stop.execute((method, path, body) -> { writes.incrementAndGet(); throw conflict; });
            fail("Expected conflict");
        } catch (IOException actual) { assertSame(conflict, actual); }
        assertEquals(1, writes.get());
    }

    @Test public void createsRetainDirectAndTeamContracts() {
        TaskCommands.Request direct = TaskCommands.create("p", "ignored", "bot_b", true, true, "hello");
        assertEquals("/api/tasks", direct.path);
        assertEquals("direct", direct.payload.get("mode"));
        assertEquals("direct", direct.payload.get("channel"));
        assertFalse(direct.payload.containsKey("conversation_id"));
        TaskCommands.Request team = TaskCommands.create("p", "c", "leader", false, true, "x".repeat(80));
        assertEquals("leader", team.payload.get("mode"));
        assertEquals("project", team.payload.get("channel"));
        assertEquals("c", team.payload.get("conversation_id"));
        assertEquals(60, ((String) team.payload.get("title")).length());
        TaskCommands.Request bot = TaskCommands.create("p", "c", "bot_b", false, false, "hello");
        assertEquals("direct", bot.payload.get("mode"));
        assertEquals("c", bot.payload.get("conversation_id"));
    }

    @Test public void singleTaskCancelRetainsRunFenceAndEncodesId() {
        TaskCommands.Request cancel = TaskCommands.cancel("task/a b", "run_2");
        assertEquals("/api/tasks/task%2Fa+b/cancel", cancel.path);
        assertEquals(Map.of("expected_run_id", "run_2", "reason", "Stopped from Android"), cancel.payload);
    }

    @Test public void directStopRejectsMissingRequiredScopeAndPayloadIsFrozen() {
        for (String[] scope : new String[][]{{"", "bot"}, {"p", ""}}) {
            try {
                TaskCommands.stop(scope[0], "", scope[1], true, Collections.emptyList());
                fail("Missing scope accepted");
            } catch (IllegalArgumentException expected) { /* Must never widen a stop. */ }
        }
        try {
            TaskCommands.stop("p", "", "bot", false, Collections.emptyList());
            fail("Missing conversation accepted");
        } catch (IllegalArgumentException expected) { /* Project stops require a conversation. */ }
        TaskCommands.Request stop = TaskCommands.stop("p", "", "bot", true, Collections.emptyList());
        try {
            stop.payload.put("conversation_id", "other");
            fail("Mutable payload");
        } catch (UnsupportedOperationException expected) { /* Captured before asynchronous dispatch. */ }
    }
}
