package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.List;

public final class GeneratedImageTest {
    private static final String ID = "image_0123456789abcdef0123456789abcdef";
    private static JSONObject receipt(String id, String task, String run) throws Exception {
        return new JSONObject().put("id", id).put("task_id", task).put("run_id", run).put("url", "/api/tasks/" + task + "/images/" + id).put("file_name", id + ".png")
                .put("mime_type", "image/png").put("provider_id", "p").put("model_id", "m").put("width", 1024).put("height", 512);
    }
    private static GeneratedImage read(JSONObject value) { return GeneratedImage.from(value, "t", "r"); }

    @Test public void acceptsExactlyItsOwnFile() throws Exception {
        GeneratedImage image = read(receipt(ID, "t", "r"));
        assertEquals("/api/tasks/t/images/" + ID, image.path); assertEquals(1024, image.width); assertEquals("m", image.model);
        assertNull(read(receipt("image_zz", "t", "r"))); assertNull("another task's", read(receipt(ID, "other", "r"))); assertNull("another Run's", read(receipt(ID, "t", "r2")));
        assertNull(read(receipt(ID, "t", "r").put("url", "https://provider.example/x.png")));
        assertNull(read(receipt(ID, "t", "r").put("mime_type", "image/svg+xml"))); assertNull(read(receipt(ID, "t", "r").put("file_name", "../x.png")));
        assertNull(read(receipt(ID, "t", "r").put("model_id", ""))); assertNull(read(new JSONObject()));
        assertNull(GeneratedImage.from(receipt(ID, "a/b", "r"), "a/b", "r"));
    }
    @Test public void onlyItsOwnPathCanBeSaved() {
        assertEquals("/api/tasks/t/images/" + ID + "?download=1", GeneratedImage.download("/api/tasks/t/images/" + ID));
        assertNull(GeneratedImage.download("/api/tasks/t/images/../../x")); assertNull(GeneratedImage.download(null));
    }
    @Test public void thumbnailsKeepTheShapeAndDecodingIsBounded() throws Exception {
        assertArrayEquals(new int[]{260, 130}, read(receipt(ID, "t", "r")).fit(260, 300));
        assertArrayEquals("size not stated", new int[]{260, 195}, read(receipt(ID, "t", "r").put("width", 0)).fit(260, 300));
        assertEquals(1, GeneratedImage.sample(900, 400, 900)); assertEquals(8, GeneratedImage.sample(8192, 100, 1024)); assertEquals(8, GeneratedImage.sample(100, 8191, 1024));
    }

    private static JSONObject event(long id, String type, String payload) throws Exception {
        return new JSONObject().put("id", id).put("task_id", "t").put("run_id", "r").put("created_at", "2026-01-01T00:00:0" + id + "Z").put("type", type).put("payload", payload);
    }
    private static ChatState chat() throws Exception {
        ChatState chat = new ChatState("p");
        chat.tasks(new JSONArray().put(new JSONObject().put("id", "t").put("project_id", "p").put("conversation_id", "c").put("run_id", "r").put("status", "running")
                .put("assigned_employee_id", "b").put("description", "Draw").put("created_at", "2026-01-01T00:00:00Z")));
        return chat;
    }
    @Test public void showsOnceUnderTheLastReplyOfItsRun() throws Exception {
        ChatState chat = chat();
        chat.event(event(1, "text_delta", "Drawing."));
        chat.event(event(2, "tool_execution_start", "{\"toolCallId\":\"x\"}"));
        chat.event(event(3, "image_generated", receipt(ID, "t", "r").toString())); chat.event(event(4, "image_generated", receipt(ID, "t", "r").toString()));
        chat.event(event(5, "image_generated", receipt("image_ffffffffffffffffffffffffffffffff", "t", "other").toString()));
        chat.event(event(6, "text_delta", "Done."));
        List<ChatState.Message> rows = chat.messages("c", "b", false, false);
        assertEquals(2, rows.size()); assertTrue(rows.get(0).images.isEmpty());
        assertEquals(1, rows.get(1).images.size()); assertEquals(ID, rows.get(1).images.get(0).id);
    }
    @Test public void aRunThatOnlyMadeAnImageStillShowsIt() throws Exception {
        ChatState chat = chat();
        chat.event(event(1, "image_generated", receipt(ID, "t", "r").toString())); chat.event(event(2, "task_completed", "{\"status\":\"completed\"}"));
        List<ChatState.Message> rows = chat.messages("c", "b", false, false);
        assertEquals(2, rows.size()); assertEquals(1, rows.get(1).images.size());
    }
}
