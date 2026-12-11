package com.chi.botsteam.android;

import org.junit.Test;

import java.io.IOException;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.Assert.*;

/** Rules the phone shares with the desktop web client (settings.js, attachments.js, context.js, workbench.js). */
public class DesktopParityTest {
    @Test public void thinkingLevelsFollowDesktopRules() {
        assertEquals(Collections.singletonList("off"), MobileFeatures.supportedThinking(false, Arrays.asList("low", "high"), null));
        assertEquals(Arrays.asList("low", "high"), MobileFeatures.supportedThinking(true, Arrays.asList("low", "high"), null));
        // Undeclared: every level not mapped to null; xhigh/max only when explicitly mapped.
        assertEquals(Arrays.asList("off", "minimal", "low", "medium", "high"), MobileFeatures.supportedThinking(null, null, null));
        Map<String, Boolean> map = new HashMap<>(); map.put("minimal", false); map.put("xhigh", true);
        assertEquals(Arrays.asList("off", "low", "medium", "high", "xhigh"), MobileFeatures.supportedThinking(true, Collections.emptyList(), map));
    }

    @Test public void preferredThinkingKeepsCurrentOnlyOnSameModel() {
        List<String> levels = Arrays.asList("low", "medium", "high");
        assertEquals("high", MobileFeatures.preferredThinking(levels, "", true, "high"));
        assertEquals("medium", MobileFeatures.preferredThinking(levels, "", false, "high"));
        assertEquals("low", MobileFeatures.preferredThinking(levels, "low", false, "high"));
        assertEquals("off", MobileFeatures.preferredThinking(Collections.singletonList("off"), "", false, "high"));
        assertEquals("超高", MobileFeatures.thinkingLabel("xhigh", true));
        assertEquals("Default", MobileFeatures.thinkingLabel("", false));
    }

    @Test public void geminiPickerUsesOffOrRequiresAnExplicitChoice() {
        assertEquals("off", MobileFeatures.geminiSelection("google/Gemini-flash", Arrays.asList("off", "high")));
        assertEquals("", MobileFeatures.geminiSelection("gemini-pro", Arrays.asList("low", "high")));
        assertNull(MobileFeatures.geminiSelection("gemini-host/claude", Arrays.asList("off", "high")));
    }

    @Test public void attachmentScopeAndLimitsMatchServer() {
        assertEquals("/api/attachments?project_id=p+1&conversation_id=c&channel=project&employee_id=bot_leader&name=a_b.png",
                MobileFeatures.uploadPath("p 1", "c", false, "bot_leader", "a/b.png"));
        assertEquals("/api/attachments?project_id=direct_x&conversation_id=&channel=direct&employee_id=bot_a&name=n.txt",
                MobileFeatures.uploadPath("direct_x", "ignored", true, "bot_a", "n.txt"));
        assertEquals("/api/attachments/att_1?project_id=p&download=1", MobileFeatures.readPath("att_1", "p", true));
        assertNull(MobileFeatures.attachmentProblem(3, 100L * 1024 * 1024, true));
        assertNotNull(MobileFeatures.attachmentProblem(4, 1, true));
        assertNotNull(MobileFeatures.attachmentProblem(0, 100L * 1024 * 1024 + 1, false));
        assertNotNull(MobileFeatures.attachmentProblem(0, 0, false));
        assertEquals("attachment", MobileFeatures.cleanName(" \u0000 ".trim()));
        assertTrue(MobileFeatures.cleanName("中".repeat(100)).getBytes(java.nio.charset.StandardCharsets.UTF_8).length <= 200);
    }

    @Test public void taskCreateCarriesAttachmentIdsOnlyWhenPresent() {
        TaskCommands.Request plain = TaskCommands.create("p", "c", "bot", false, true, "hi");
        assertFalse(plain.payload.containsKey("attachment_ids"));
        TaskCommands.Request withFiles = TaskCommands.create("p", "c", "bot", false, true, "请查看附件。", Arrays.asList("att_1", "att_2"));
        assertEquals(Arrays.asList("att_1", "att_2"), withFiles.payload.get("attachment_ids"));
        try { TaskCommands.create("p", "c", "bot", false, true, "x", Arrays.asList("1", "2", "3", "4", "5")); fail("Five attachments accepted"); }
        catch (IllegalArgumentException expected) { /* server allows four */ }
    }

    @Test public void continueIsRevisionFencedAndNeverReplayed() throws Exception {
        TaskCommands.Request command = TaskCommands.retry("task/1", 3, "bot_a", "  only tests  ");
        assertEquals("/api/tasks/task%2F1/retry", command.path);
        assertEquals(3, command.payload.get("revision"));
        assertEquals("bot_a", command.payload.get("assigned_employee_id"));
        assertEquals("only tests", command.payload.get("instructions"));
        try { TaskCommands.retry("t", 0, "b", "x".repeat(12001)); fail("Oversized instructions accepted"); } catch (IllegalArgumentException expected) { /* kept */ }
        AtomicInteger writes = new AtomicInteger();
        try { command.execute((method, path, body) -> { writes.incrementAndGet(); throw new IOException("lost"); }); fail(); }
        catch (IOException expected) { assertEquals(1, writes.get()); }
    }

    @Test public void continueOnlyForRecoverableLatestRoot() {
        assertTrue(MobileFeatures.canContinue(true, "interrupted", false, "", false));
        assertTrue(MobileFeatures.canContinue(true, "cancelled", true, null, false));
        assertTrue(MobileFeatures.canContinue(true, "failed", false, "", false));
        assertFalse(MobileFeatures.canContinue(true, "completed", true, "", false));
        assertFalse(MobileFeatures.canContinue(true, "cancelled", false, "", false));
        assertFalse(MobileFeatures.canContinue(true, "running", true, "", false));
        assertFalse(MobileFeatures.canContinue(false, "interrupted", false, "", false));
        assertFalse(MobileFeatures.canContinue(true, "interrupted", false, "task_next", false));
        assertFalse(MobileFeatures.canContinue(true, "interrupted", false, "", true));
    }

    @Test public void continuationBriefShowsOnlyTheUserPart() {
        String brief = "Build it" + MobileFeatures.CONTINUATION_MARKER + "task_1. Inspect current files.\nPrior WIP (unverified):\nhalf\nUser changes:\nonly tests";
        assertEquals("继续未完成的工作\nonly tests", MobileFeatures.requestDisplay(brief, true));
        assertEquals("Continue the unfinished work", MobileFeatures.requestDisplay("Goal" + MobileFeatures.CONTINUATION_MARKER + "t.\nUser changes:\n", false));
        assertEquals("plain", MobileFeatures.requestDisplay("plain", true));
    }

    @Test public void contextIsUnknownNotZeroAndEstimatesAreMarked() {
        MobileFeatures.Context none = MobileFeatures.context(-1, -1, -1, 200000, -1);
        assertFalse(none.known()); assertEquals("—", MobileFeatures.tokens(none.used));
        MobileFeatures.Context seen = MobileFeatures.context(50000, 200000, -1, -1, -1);
        assertEquals(25, seen.percent); assertFalse(seen.estimated);
        MobileFeatures.Context estimated = MobileFeatures.context(-1, 200000, -1, -1, 20000);
        assertEquals(10, estimated.percent); assertTrue(estimated.estimated);
        assertEquals(100, MobileFeatures.context(300000, 200000, -1, -1, -1).percent);
        assertEquals("52.1K", MobileFeatures.tokens(52100));
    }

    @Test public void compactIsALocalCommandOnlyWhenExact() {
        assertEquals("", MobileFeatures.compactInstructions("/compact"));
        assertEquals("keep the API notes", MobileFeatures.compactInstructions("  /COMPACT   keep the API notes "));
        assertNull(MobileFeatures.compactInstructions("/compacted"));
        assertNull(MobileFeatures.compactInstructions("please /compact"));
    }

    @Test public void fileLinksStayInsideTheProject() {
        assertEquals("build/app.apk", MobileFeatures.localPath("./build/app.apk", "/work/p"));
        assertEquals("src/a b.go", MobileFeatures.localPath("/work/p/src/a%20b.go#L3", "/work/p/"));
        assertEquals("c++/x.h", MobileFeatures.localPath("c++/x.h", ""));
        assertEquals("out/a b.apk", MobileFeatures.localPath("file:///work/p/out/a%20b.apk", "/work/p"));
        assertEquals("out/app.apk", MobileFeatures.localPath("FILE://localhost/work/p/out/app.apk", "/work/p"));
        assertEquals(java.util.Collections.singletonList("sango/out/hd.apk"), ReplyArtifacts.paths("新包：[hd.apk](file:///work/p/sango/out/hd.apk)", "/work/p"));
        // A real Mac-project reply (root /Users/chi/Documents): bold label, size note and a CJK file name.
        assertEquals(java.util.Arrays.asList("sango2-port/out/Sango2_arm64_HD.apk", "三国群英传2威力加强版V2.11.4.apk"), ReplyArtifacts.paths(
                "- **唯一成品 APK**：[Sango2_arm64_HD.apk](file:///Users/chi/Documents/sango2-port/out/Sango2_arm64_HD.apk)（705 MiB）\n"
                + "- **校验文件**：[Sango2_arm64_HD.apk.sha256](file:///Users/chi/Documents/sango2-port/out/Sango2_arm64_HD.apk.sha256)\n"
                + "原始 [三国群英传2威力加强版V2.11.4.apk](file:///Users/chi/Documents/三国群英传2威力加强版V2.11.4.apk) 未动。", "/Users/chi/Documents"));
        for (String bad : new String[]{"/etc/passwd", "../x", "a/../../x", "mailto:a@b", "javascript:x", "C:\\x", "a?b", "", "file:///etc/passwd", "file://host/work/p/a.apk", "file:///work/pX/a.apk"})
            assertNull(bad, MobileFeatures.localPath(bad, "/work/p"));
        assertTrue(MobileFeatures.downloadableArtifact("dist/app-release.APK"));
        assertTrue(MobileFeatures.downloadableArtifact("out/site.tar.gz"));
        assertFalse(MobileFeatures.downloadableArtifact("src/main.go"));
        assertEquals("app.apk", MobileFeatures.fileName("build/out/app.apk"));
    }
}
