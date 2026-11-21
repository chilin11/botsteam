package com.chi.botsteam.android;

import org.junit.Test;
import java.io.IOException;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
import static org.junit.Assert.*;

public class MobileExperienceTest {
    @Test public void acceptsPortableFolderNamesAndUnicodeByteBoundary() {
        for (String name : new String[]{"my-app", "项目 with spaces", ".hidden", "开发🚀", "a".repeat(255), "中".repeat(85), "COM10"}) assertTrue(name, FolderNames.valid(name));
    }
    @Test public void rejectsPathsControlsDevicesAndMalformedNames() {
        for (String name : new String[]{"", ".", "..", "../escape", "a/b", "a\\b", "a:b", "a?b", "a|b", "x\n", "x\u0000", "x\u0085", "trailing.", "trailing ", "CON", "nul.txt", "COM1", "LPT².txt", "a".repeat(256), "中".repeat(86), "\ud800"}) assertFalse(name, FolderNames.valid(name));
        assertFalse(FolderNames.valid(null));
    }
    @Test public void steerPostsToObservedRootAndRunNotNewTask() {
        TaskCommands.Request command = TaskCommands.steer("task/a b", "run_1", "  keep the draft 🦉  ");
        assertEquals("/api/tasks/task%2Fa+b/steer", command.path);
        assertEquals(Map.of("message", "keep the draft 🦉", "expected_run_id", "run_1"), command.payload);
        assertEquals("", TaskCommands.steer("task", null, "guide").payload.get("expected_run_id"));
    }
    @Test public void steerUsesServerUtf8ByteLimit() {
        TaskCommands.steer("task", "run", "中".repeat(5333));
        for (String text : new String[]{" ", "a".repeat(16001), "中".repeat(5334)}) {
            try { TaskCommands.steer("task", "run", text); fail("Oversized/empty steer accepted"); }
            catch (IllegalArgumentException expected) { /* Keep draft, no POST. */ }
        }
    }
    @Test public void ambiguousSteerWriteIsNeverReplayed() throws Exception {
        AtomicInteger writes = new AtomicInteger();
        try { TaskCommands.steer("task", "run", "guide").execute((method, path, body) -> { writes.incrementAndGet(); throw new IOException("response lost"); }); fail("Expected IO failure"); }
        catch (IOException expected) { assertEquals(1, writes.get()); }
    }
}
