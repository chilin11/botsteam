package com.chi.botsteam.android;

import org.json.JSONObject;
import org.junit.Test;

import static org.junit.Assert.*;

public final class ChatStatusTest {
    @Test public void recentRowsUseTheComputersStatus() throws Exception {
        assertEquals(ChatStatus.Kind.ATTENTION, ChatStatus.recent(new JSONObject().put("status", "needs_attention").put("attention_type", "permission")));
        assertEquals(ChatStatus.Kind.FAILED, ChatStatus.recent(new JSONObject().put("status", "failed")));
        assertEquals(ChatStatus.Kind.RUNNING, ChatStatus.recent(new JSONObject().put("status", "running")));
        assertEquals("removed needs_review status maps to NONE", ChatStatus.Kind.NONE, ChatStatus.recent(new JSONObject().put("status", "needs_review")));
        assertEquals(ChatStatus.Kind.NONE, ChatStatus.recent(new JSONObject().put("status", "idle")));
        assertEquals("an older computer sends no status", ChatStatus.Kind.NONE, ChatStatus.recent(new JSONObject().put("project_id", "p")));
        assertEquals("等你授权", ChatStatus.label(ChatStatus.Kind.ATTENTION, "permission", true));
        assertEquals("Failed", ChatStatus.label(ChatStatus.Kind.FAILED, "", false));
        assertEquals("", ChatStatus.label(ChatStatus.Kind.NONE, "", true));
    }

    @Test public void conversationsPreferActivityCounts() throws Exception {
        assertEquals(ChatStatus.Kind.RUNNING, ChatStatus.conversation(new JSONObject().put("running_count", 1).put("cleanup_count", 1)));
        assertEquals(ChatStatus.Kind.CLEANUP, ChatStatus.conversation(new JSONObject().put("running_count", 0).put("cleanup_count", 2)));
        assertEquals("activity counts override the older active_count", ChatStatus.Kind.NONE,
                ChatStatus.conversation(new JSONObject().put("running_count", 0).put("cleanup_count", 0).put("active_count", 3)));
        assertEquals(ChatStatus.Kind.RUNNING, ChatStatus.conversation(new JSONObject().put("active_count", 1)));
        assertEquals(ChatStatus.Kind.NONE, ChatStatus.conversation(new JSONObject().put("title", "x")));
    }
}
