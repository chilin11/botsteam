package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONException;
import org.json.JSONObject;
import org.junit.Test;

public final class StreamEventTest {
    private static String frame(String type, String payload) throws Exception {
        return new JSONObject().put("id", 7).put("task_id", "t").put("run_id", "r").put("created_at", "2026-01-01T00:00:00Z").put("type", type).put("payload", payload).toString();
    }
    @Test public void parsesTheEventAndItsPayloadOnce() throws Exception {
        StreamEvent event = StreamEvent.frame("message", frame("task_phase", "{\"phase\":\"running\"}"));
        assertEquals(7, event.id); assertEquals("t", event.task); assertEquals("r", event.run); assertEquals("2026-01-01T00:00:00Z", event.time);
        assertEquals("running", event.data.optString("phase")); assertFalse(event.control()); assertTrue(event.listsChanged());
    }
    @Test public void textIsNeverReadAsJson() throws Exception {
        StreamEvent delta = StreamEvent.frame("", frame("text_delta", "{\"phase\":1}"));
        assertEquals("{\"phase\":1}", delta.payload); assertEquals(0, delta.data.length()); assertFalse(delta.listsChanged());
        assertEquals(0, StreamEvent.frame("", frame("task_phase", "not json")).data.length());
    }
    @Test public void namedHintsHaveNoTranscriptId() throws Exception {
        StreamEvent ready = StreamEvent.frame("stream_ready", "{\"after_id\":42}");
        assertTrue(ready.control()); assertEquals(0, ready.id); assertEquals(42, ChatState.through(ready.data));
        assertTrue(StreamEvent.frame("project_update", "{}").control());
        assertEquals("p", StreamEvent.frame("project_path_changed", "{\"project_id\":\"p\"}").data.optString("project_id"));
    }
    @Test public void aBrokenFrameEndsTheStream() { assertThrows(JSONException.class, () -> StreamEvent.frame("", "{")); }
}
