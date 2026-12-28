package com.chi.botsteam.android;

import org.junit.Test;
import java.util.ArrayList;
import java.util.List;
import static org.junit.Assert.*;

public class MemberTranscriptTest {
    private static ChatState.Run run() { return new ChatState.Run("t:r", "t", "r", 1); }
    private static void say(ChatState.Run r, int order, String text) { r.append(ChatState.Kind.SPEECH, text, order, "time" + order); }
    private static ChatState.Message source(ChatState.Run r, String status) {
        return new ChatState.Message("t:r", "t", "r", false, r == null ? "" : r.reply, "member", status, r).member(true);
    }
    private static List<ChatState.Message> rows(ChatState.Message m, String headline, String summary) {
        List<ChatState.Message> out = new ArrayList<>(); RunTranscript.add(out, m, headline, summary); return out;
    }
    @Test public void liveSpeechFollowsMessageBoundariesNotTokensOrRepeatedStarts() {
        ChatState.Run r = run(); r.boundary(1, false); say(r, 2, "开");
        r.boundary(1, false); r.boundary("2", false); r.boundary(0, true); say(r, 4, "工");
        r.boundary(1, true); r.boundary(2, false); say(r, 7, ""); say(r, 8, "查明原因");
        r.tool("c", 9, "t9"); r.tools.put("c", null); r.tool("c", 10, "t10"); say(r, 11, "开始修复");
        List<ChatState.Message> a = rows(source(r, "running"), "", "");
        assertEquals(3, a.size()); assertEquals("开工", a.get(0).text); assertEquals(2, a.get(0).order);
        assertEquals("查明原因", a.get(1).text); assertEquals("t:r:part:8", a.get(1).key);
        assertEquals(List.of("c"), r.segments.get(2).calls); assertEquals("开始修复", a.get(2).text); assertNull(a.get(2).conclusion);
        assertTrue(a.get(0).historical); assertFalse(a.get(2).historical);
    }
    @Test public void thoughtsStayInExecutionDetailsNotChatRows() {
        for (boolean member : List.of(true, false)) {
            ChatState.Run r = run();
            r.append(ChatState.Kind.THOUGHT, "First", 2, "t2"); r.append(ChatState.Kind.THOUGHT, " phase", 3, "t3");
            say(r, 4, "Checking."); r.tool("read", 5, "t5"); r.tools.put("read", null);
            r.append(ChatState.Kind.THOUGHT, "Second", 6, "t6"); r.tool("grep", 7, "t7");
            r.append(ChatState.Kind.THOUGHT, "Third", 8, "t8"); say(r, 9, "Done.");
            r.reply = "Checking.Done.";
            List<ChatState.Message> a = rows(source(r, "completed").member(member), "", "");
            assertEquals(2, a.size()); assertEquals("Checking.", a.get(0).text); assertEquals(4, a.get(0).order);
            assertEquals("Done.", member ? a.get(1).conclusion : a.get(1).text); assertEquals("Checking.Done.", r.text.toString());
            assertFalse(a.get(1).historical);
            List<String> timeline = new ArrayList<>();
            for (ChatState.Segment s : r.segments) timeline.add(s.kind + "@" + s.time);
            assertEquals(List.of("THOUGHT@t2", "SPEECH@time4", "TOOLS@t5", "THOUGHT@t6", "TOOLS@t7", "THOUGHT@t8", "SPEECH@time9"), timeline);
            assertEquals("First phase", r.segments.get(0).text.toString()); assertEquals("t7", r.callTimes.get("grep"));
        }
    }
    @Test public void toolsStayOutOfChatEvenAcrossSpeechAndSteer() {
        ChatState.Run r = run();
        r.tool("r1", 2, "t2"); r.tool("r2", 3, "t3"); r.tool("r3", 4, "t4");
        r.append(ChatState.Kind.THOUGHT, "Now write.", 5, "t5"); r.tool("w", 6, "t6");
        say(r, 7, "Wrote it."); r.tool("b", 8, "t8");
        r.speechBreak = true; r.append(ChatState.Kind.THOUGHT, "After steer.", 9, "t9"); r.tool("b2", 10, "t10");
        List<ChatState.Message> a = rows(source(r, "running").member(false), "", "");
        assertEquals(1, a.size()); assertEquals("Wrote it.", a.get(0).text); assertEquals(7, a.get(0).order);
        assertEquals(List.of("b"), r.segments.get(4).calls); assertEquals(List.of("b2"), r.segments.get(6).calls);
        assertEquals(List.of("r1", "r2", "r3"), r.segments.get(0).calls); // The details timeline keeps its own segments.
    }
    @Test public void silentMemberDoesNotInterruptButFailureStillSurfaces() {
        ChatState.Run r = run(); r.tool("read", 2, "t2"); r.tools.put("read", null);
        assertTrue(rows(source(r, "running"), "", "").isEmpty());
        assertTrue(rows(source(r, "completed"), "", "").isEmpty());
        assertEquals("Saved.", rows(source(r, "completed"), "Saved.", "").get(0).conclusion);
        assertTrue(rows(source(r, "failed"), "", "").get(0).notice(false).contains("Task failed"));
        assertEquals(1, rows(source(r, "running").member(false), "", "").size());
    }
    @Test public void mainBotRunIsOneMessageUntilAnotherSpeakerCutsIn() {
        ChatState.Run r = run(); r.append(ChatState.Kind.THOUGHT, "Plan", 2, "t2");
        say(r, 3, "I'll check."); r.tool("read", 4, "t4"); r.tools.put("read", null); say(r, 6, "Delegating.");
        r.tool("later", 20, "t20"); r.tools.put("later", null); say(r, 21, "All done.");
        List<ChatState.Message> rows = rows(source(r, "running").member(false), "", "");
        ChatState.Message other = new ChatState.Message("m:r", "m", "r", false, "Member report.", "member", "completed", null).member(true);
        other.order = 10; rows.add(other); rows.sort(java.util.Comparator.comparingLong(m -> m.order));
        List<ChatState.Message> chat = ChatState.stretches(rows);
        assertEquals(3, chat.size());
        ChatState.Message head = chat.get(0), tail = chat.get(2);
        assertEquals(2, head.parts.size()); assertEquals("I'll check.\n\nDelegating.", head.text); assertTrue(head.historical);
        assertSame(other, chat.get(1));
        assertNull(tail.parts); assertEquals("All done.", tail.text); assertFalse(tail.historical);
        assertEquals(21, tail.order);
        assertEquals(head.key, ChatState.stretches(rows).get(0).key);
    }
    @Test public void manySpeechPartsJoinOnceWithFirstAnchorAndLastStatus() {
        ChatState.Run run = run();
        List<ChatState.Message> rows = new ArrayList<>();
        StringBuilder expected = new StringBuilder();
        for (int i = 0; i < 1200; i++) {
            ChatState.Message part = new ChatState.Message("part:" + i, "t", "r", false, " 段落 " + i + " ", "bot", i < 1199 ? "running" : "failed", run).at("time" + i);
            part.historical = i < 1199; part.order = 10 + i; rows.add(part);
            if (i != 0) expected.append("\n\n");
            expected.append("段落 ").append(i);
        }
        ChatState.Message next = new ChatState.Message("next", "t", "other", false, "other", "bot", "running", run());
        rows.add(next);
        List<ChatState.Message> shown = ChatState.stretches(rows);
        assertEquals(2, shown.size()); assertSame(next, shown.get(1));
        ChatState.Message joined = shown.get(0);
        assertEquals("part:0", joined.key); assertEquals("time0", joined.time); assertEquals(10, joined.order);
        assertEquals(expected.toString(), joined.text); assertEquals(rows.subList(0, 1200), joined.parts);
        assertFalse(joined.historical); assertEquals("failed", joined.status);
        assertTrue(rows.get(0).historical); assertNull(rows.get(0).parts);
    }
    @Test public void terminalAfterThoughtDoesNotRepeatEarlierSpeechAndMissingTimeIsNotGuessed() {
        ChatState.Run r = run(); say(r, 2, "Checking."); r.append(ChatState.Kind.THOUGHT, "Later", 3, "");
        r.reply = "Checking."; r.settledOrder = 5; r.settledTime = "t5";
        List<ChatState.Message> a = rows(source(r, "completed").member(false).at("t1"), "", "");
        assertEquals(1, a.size()); assertEquals("Checking.", a.get(0).text);
        r.reply += "Done."; a = rows(source(r, "completed").member(false), "", "");
        // A later thought does not split the reply: the authoritative text replaces the streamed tail once.
        assertEquals(1, a.size()); assertEquals("Checking.Done.", a.get(0).text); assertEquals("time2", a.get(0).time);
    }
    @Test public void settleKeepsOpeningAndReusesFinalRowWithLosslessOriginal() {
        ChatState.Run r = run(); r.boundary(1, false); say(r, 2, "I’ll inspect the parser.");
        r.boundary(1, true); r.boundary(2, false); say(r, 5, "Fixed v2.1 parsing."); r.boundary(2, true);
        String key = rows(source(r, "running"), "", "").get(1).key;
        r.reply = "Fixed v2.1 parsing. Added a regression.\n\nProof: testParse passed."; r.settledOrder = 8;
        List<ChatState.Message> a = rows(source(r, "completed"), "", ""); assertEquals(2, a.size());
        assertEquals("I’ll inspect the parser.", a.get(0).text); assertNull(a.get(0).conclusion);
        assertEquals(key, a.get(1).key); assertEquals("Fixed v2.1 parsing.", a.get(1).conclusion); assertEquals(r.reply, a.get(1).text);
        r.reply = r.text.toString();
        assertEquals("Fixed v2.1 parsing.", rows(source(r, "completed"), "", "").get(1).conclusion);
    }
    @Test public void finalWithoutDeltasDoesNotReplaceOpeningOrLegacyTools() {
        for (boolean withBoundaries : List.of(false, true)) {
            ChatState.Run r = run(); say(r, 2, "检查索引。");
            if (withBoundaries) { r.boundary(1, true); r.boundary(2, false); r.boundary(2, true); }
            else r.tool("read", 3, "t3");
            r.reply = "索引已修复。回归测试通过。"; r.settledOrder = r.lastId = 8;
            List<ChatState.Message> a = rows(source(r, "completed"), "", "");
            assertEquals(2, a.size()); assertEquals("检查索引。", a.get(0).text);
            assertEquals("索引已修复。", a.get(a.size()-1).conclusion); assertEquals(8, a.get(a.size()-1).order);
        }
    }
    @Test public void verdictAndEscalationSurviveHeadlineOrLegacyFallback() {
        String reason = "The parser loses data.";
        for (String marker : List.of("APPROVE", "CHANGES_REQUESTED", "ESCALATION_REQUIRED:")) {
            String original = (marker.equals("CHANGES_REQUESTED") ? "**" + marker + "**" : marker) + "\n" + reason + " More evidence.";
            ChatState.Message m = source(null, marker.startsWith("ESCALATION") ? "failed" : "completed");
            for (String headline : List.of("", "A saved finding.")) {
                ChatState.Message result = rows(m, headline, original).get(0);
                assertEquals(marker + " " + (headline.isEmpty() ? reason : headline), result.conclusion);
                assertEquals(original, result.text); assertEquals(m.status, result.status);
                assertTrue(result.notice(false).isEmpty());
            }
        }
    }
    @Test public void rawFailureIsNeverTreatedAsDeliveryOrReplacedByFakeSuccess() {
        ChatState.Run r = run(); say(r, 2, "Inspecting the logs."); r.failure = ProviderNotice.UNKNOWN_FAILURE; r.settledOrder = 3;
        List<ChatState.Message> a = rows(source(r, "failed"), "", "PRIVATE_RAW_ERROR");
        assertEquals(2, a.size()); assertEquals("Inspecting the logs.", a.get(0).text); assertTrue(a.get(0).notice(false).isEmpty());
        assertEquals("", a.get(1).text); assertNull(a.get(1).conclusion); assertTrue(a.get(1).notice(false).contains("Task failed"));
        ChatState.Message m = rows(source(null, "failed"), "", "PRIVATE_RAW_ERROR").get(0);
        assertEquals("", m.text); assertNull(m.conclusion); assertFalse(m.notice(false).contains("PRIVATE"));
    }
    @Test public void rootOrDirectRepliesAreNotShortenedLiveMemberSpeechKeepsFullText() {
        ChatState.Run r = run(); r.reply = "One. Two.\n\nThree.";
        ChatState.Message root = source(r, "completed").member(false);
        assertSame(root, rows(root, "Do not use", "").get(0)); assertEquals(r.reply, root.text); assertNull(root.conclusion);
        say(r, 2, r.reply); ChatState.Message live = rows(source(r, "running"), "", "").get(0);
        // A member's live report shows its main-chat sentence; the full text stays on the row.
        assertEquals("One.", live.conclusion); assertEquals(r.reply, live.text);
    }
    @Test public void fallbackSkipsMarkdownHeadingsAndDoesNotSplitSurrogates() {
        assertEquals("已修复崩溃。", MemberTranscript.conclusion("", "# 结论\n```text\nfake.\n```\n- **已修复崩溃。**验证通过。"));
        String longLine = "😀".repeat(180); String brief = MemberTranscript.conclusion("", longLine);
        assertEquals("😀".repeat(119) + "…", brief);
    }
    @Test public void sharedChatShowsOnlyTheMainChatSentenceOfAStreamingReport() {
        ChatState.Run r = run(); r.boundary(1, false); say(r, 2, "开始调研。");
        r.boundary(1, true); r.boundary(2, false);
        String report = "以下是调研结论。\n\n" + "Fish Audio 免费档细节与验证步骤。\n".repeat(300) + "FINAL_RECOMMENDATION";
        say(r, 5, report);
        for (String status : List.of("running", "failed")) {
            List<ChatState.Message> a = rows(source(r, status), "", "");
            assertEquals("开始调研。", a.get(0).text); assertNull(a.get(0).conclusion);
            ChatState.Message last = a.get(1);
            assertEquals(report, last.text); assertEquals("以下是调研结论。", last.conclusion);
        }
        assertFalse(MemberTranscript.longSpeech("开始调研。"));
    }
    @Test public void unconfirmedReplyShowsCapturedTextOnceAndNeverClaimsDelivery() {
        ChatState.Run r = run(); r.unconfirmed = true; r.captured = "Checked. Actual result.";
        say(r, 2, "Checked."); r.tool("t", 3, "t3"); r.settledOrder = 4;
        List<ChatState.Message> parts = rows(source(r, "interrupted").member(false), "", "");
        assertEquals(2, parts.size());
        assertEquals("Checked.", parts.get(0).text);
        assertEquals(" Actual result.", parts.get(1).text);
        assertTrue(parts.get(1).notice(false).contains("Result unconfirmed"));
        assertTrue(parts.get(0).notice(false).isEmpty());
    }
}
