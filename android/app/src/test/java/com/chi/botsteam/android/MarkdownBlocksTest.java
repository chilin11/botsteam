package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.junit.Test;

import java.util.Arrays;
import java.util.List;
import java.util.Random;

public final class MarkdownBlocksTest {
    private static String kinds(String text) {
        StringBuilder out = new StringBuilder(); for (MarkdownBlocks.Block block : MarkdownBlocks.split(text)) out.append(block.kind).append(block.lines.size()).append(' '); return out.toString().trim();
    }
    private static void same(List<MarkdownBlocks.Block> expected, List<MarkdownBlocks.Block> actual, String text) {
        assertEquals(text, expected.size(), actual.size());
        for (int i = 0; i < expected.size(); i++) {
            assertTrue(text, expected.get(i).same(actual.get(i))); assertEquals(text, expected.get(i).start, actual.get(i).start); assertEquals(text, expected.get(i).next, actual.get(i).next);
        }
    }
    @Test public void splitsAtBlockBoundaries() {
        assertEquals("HEADING1 TEXT2 TEXT1 QUOTE2 RULE1 TABLE3 CODE4", kinds("# T\na\nb\n\n- one\n> q\n> r\n---\n| a |\n|---|\n| 1 |\n```go\nx\n\n```"));
        assertEquals("a list ends where plain text starts", "TEXT1 TEXT2 TEXT1", kinds("intro\n- one\n- two\nafter"));
        assertEquals("only its own fence closes a block", "CODE5 TEXT1", kinds("~~~\n```\n# not a heading\n- no\n~~~\nend"));
        assertEquals("an open fence runs to the end", "TEXT1 CODE3", kinds("a\n```\nx\ny")); assertEquals("", kinds("")); assertEquals("", kinds("\n\n"));
    }
    @Test public void codeTextLeavesOutTheFences() {
        assertEquals("\n\n  first\n\tlast\n", MessageText.codeText(MarkdownBlocks.split("```py\n\n\n  first\n\tlast\n\n```").get(0)));
        assertEquals("\n  first\n", MessageText.codeText(MarkdownBlocks.split("~~~py\n\n  first\n").get(0)));
        assertEquals("x\n\ny", MessageText.codeText(MarkdownBlocks.split("```go\nx\n\ny\n```").get(0)));
        assertEquals("still being written", "x", MessageText.codeText(MarkdownBlocks.split("```go\nx").get(0))); assertEquals("", MessageText.codeText(MarkdownBlocks.split("```").get(0)));
    }
    @Test public void closedBlocksAreReusedWhileTheEndGrows() {
        MarkdownBlocks source = new MarkdownBlocks(); String head = "# T\n\nfirst\n\n```\ncode\n```\n\n";
        List<MarkdownBlocks.Block> before = source.update(head + "ta"), after = source.update(head + "tail grows");
        assertEquals(4, after.size()); for (int i = 0; i < 3; i++) assertSame(before.get(i), after.get(i));
        assertNotSame(before.get(3), after.get(3)); assertEquals(Arrays.asList("tail grows"), after.get(3).lines);
    }
    @Test public void aHeadingIsOpenUntilItsLineEnds() {
        MarkdownBlocks source = new MarkdownBlocks(); source.update("# Ti");
        assertEquals(Arrays.asList("# Title"), source.update("# Title").get(0).lines); assertEquals(Arrays.asList("--- x"), source.update("--- x").get(0).lines);
    }
    @Test public void anUnfinishedTableDoesNotCloseTheTextBefore() {
        MarkdownBlocks source = new MarkdownBlocks(); assertEquals(2, source.update("text\n| a |\n|--").size());
        same(MarkdownBlocks.split("text\n| a |\n|-- x"), source.update("text\n| a |\n|-- x"), "not a table after all");
    }
    @Test public void replacedTextStartsOver() {
        MarkdownBlocks source = new MarkdownBlocks(); source.update("one\n\ntwo\n\nthree"); source.update("one\n\nchanged\n\nthree");
        same(MarkdownBlocks.split("one\n\nchanged\n\nthree"), source.update("one\n\nchanged\n\nthree"), "replaced"); assertTrue(source.update("").isEmpty());
    }
    @Test public void streamingAlwaysMatchesTheFullSplit() {
        String[] parts = {"# h", "text", "- item", "  - nested", "1. n", "> quote", ">", "```", "```java", "~~~", "| a | b |", "|---|---|", "|--", "---", "--", "", "", " ", "`", "| x"};
        Random random = new Random(7);
        for (int round = 0; round < 4000; round++) {
            StringBuilder whole = new StringBuilder(); for (int i = random.nextInt(14); i >= 0; i--) whole.append(parts[random.nextInt(parts.length)]).append(random.nextInt(9) == 0 ? "\r\n" : "\n");
            MarkdownBlocks source = new MarkdownBlocks();
            for (int end = 0; end <= whole.length(); end += 1 + random.nextInt(4)) { String text = whole.substring(0, end); same(MarkdownBlocks.split(text), source.update(text), text); }
            // The finished reply may differ from what was streamed.
            String edited = whole.substring(0, random.nextInt(whole.length() + 1)) + parts[random.nextInt(parts.length)]; same(MarkdownBlocks.split(edited), source.update(edited), edited);
        }
    }
}
