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
        assertEquals(4, a.size()); assertEquals("开工", a.get(0).text); assertEquals(2, a.get(0).order);
        assertEquals("查明原因", a.get(1).text); assertEquals("t:r:part:8", a.get(1).key);
        assertEquals(List.of("c"), a.get(2).calls); assertEquals("开始修复", a.get(3).text); assertNull(a.get(3).conclusion);
        assertTrue(a.get(0).historical); assertFalse(a.get(3).historical);
    }
    @Test public void thoughtSegmentsKeepFirstEventTimeAndStayOutOfSpeechAcrossSettle() {
        for (boolean member : List.of(true, false)) {
            ChatState.Run r = run();
            r.append(ChatState.Kind.THOUGHT, "First", 2, "t2"); r.append(ChatState.Kind.THOUGHT, " phase", 3, "t3");
            say(r, 4, "Checking."); r.tool("read", 5, "t5"); r.tools.put("read", null);
            r.append(ChatState.Kind.THOUGHT, "Second", 6, "t6"); r.tool("read", 7, "t7");
            r.append(ChatState.Kind.THOUGHT, "Third", 8, "t8"); say(r, 9, "Done.");
            r.reply = "Checking.Done.";
            List<ChatState.Message> a = rows(source(r, "completed").member(member), "", "");
            assertEquals(6, a.size()); assertEquals("t2", a.get(0).time); assertEquals(2, a.get(0).order);
            assertEquals("First phase", a.get(0).thought.text.toString()); assertEquals("", a.get(0).text);
            assertNull(a.get(0).conclusion); assertEquals("Checking.", a.get(1).text); assertEquals(List.of("read"), a.get(2).calls);
            assertEquals("Second", a.get(3).thought.text.toString()); assertEquals("Third", a.get(4).thought.text.toString());
            assertEquals("Done.", member ? a.get(5).conclusion : a.get(5).text); assertEquals("Checking.Done.", r.text.toString());
            assertNull(a.get(5).thought); assertFalse(a.get(5).historical);
        }
    }
    @Test public void terminalAfterThoughtDoesNotRepeatEarlierSpeechAndMissingTimeIsNotGuessed() {
        ChatState.Run r = run(); say(r, 2, "Checking."); r.append(ChatState.Kind.THOUGHT, "Later", 3, "");
        r.reply = "Checking."; r.settledOrder = 5; r.settledTime = "t5";
        List<ChatState.Message> a = rows(source(r, "completed").member(false).at("t1"), "", "");
        assertEquals(2, a.size()); assertEquals("", a.get(1).time); assertEquals("", a.get(1).text);
        r.reply += "Done."; a = rows(source(r, "completed").member(false), "", "");
        assertEquals(3, a.size()); assertEquals("Done.", a.get(2).text); assertEquals("t5", a.get(2).time);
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
            assertEquals(withBoundaries ? 2 : 3, a.size()); assertEquals("检查索引。", a.get(0).text);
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
        assertEquals(3, parts.size());
        assertEquals("Checked.", parts.get(0).text);
        assertEquals(" Actual result.", parts.get(2).text);
        assertTrue(parts.get(2).notice(false).contains("Result unconfirmed"));
        assertTrue(parts.get(0).notice(false).isEmpty());
    }
}
