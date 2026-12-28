package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;

/**
 * Top-level Markdown blocks of one message, one view each (the idea of web/markdown-dom.js). While a
 * reply streams in, blocks that later text can no longer change are kept as they are and only the
 * open end is split again. Pure Java so it is JVM-testable.
 */
final class MarkdownBlocks {
    enum Kind { TEXT, CODE, TABLE, RULE, HEADING, QUOTE }
    static final class Block {
        final Kind kind; final List<String> lines;
        /** Offsets in the source: the block's first line and the first line after it. */
        final int start, next;
        Block(Kind kind, List<String> lines, int start, int next) { this.kind = kind; this.lines = lines; this.start = start; this.next = next; }
        /** Renders to the same view, wherever it is. */
        boolean same(Block other) { return other != null && (other == this || kind == other.kind && lines.equals(other.lines)); }
    }
    static final Pattern LIST = Pattern.compile("^(\\s*)([-*+]|\\d{1,3}[.)])\\s+(.*)$");
    private static final Pattern RULE = Pattern.compile("^\\s{0,3}([-*_])(\\s*\\1){2,}\\s*$");
    private static final Pattern TABLE_SEPARATOR = Pattern.compile("^\\s*\\|?\\s*:?-{2,}:?\\s*(\\|\\s*:?-{2,}:?\\s*)*\\|?\\s*$");

    private String source = "";
    private List<Block> blocks = new ArrayList<>();
    /** The first `settled` blocks are final for any text that starts with the first `guard` characters; the rest starts at `resume`. */
    private int settled, resume, guard;

    List<Block> update(String value) {
        String text = value.indexOf('\r') < 0 ? value : value.replace("\r\n", "\n");
        if (text.equals(source)) return blocks;
        boolean grows = text.length() >= guard && text.regionMatches(0, source, 0, guard);
        List<Block> next = new ArrayList<>(grows ? blocks.subList(0, settled) : new ArrayList<>());
        split(text, grows ? resume : 0, next);
        source = text; blocks = next;
        // The last line may still grow. A block is over only once complete lines after it ended it.
        int open = text.lastIndexOf('\n') + 1;
        settled = 0; guard = 0;
        while (settled < next.size()) {
            Block block = next.get(settled), following = settled + 1 < next.size() ? next.get(settled + 1) : null;
            int end = after(text, block.next);
            // A table is recognized by its second line.
            if (following != null && following.kind == Kind.TABLE && following.start == block.next) end = after(text, end);
            if (end > open) break;
            settled++; guard = end;
        }
        resume = settled < next.size() ? next.get(settled).start : settled == 0 ? 0 : next.get(settled - 1).next;
        guard = Math.max(guard, resume);
        return blocks;
    }
    static List<Block> split(String text) { return new MarkdownBlocks().update(text); }

    private static int after(String text, int start) { if (start > text.length()) return start; int end = text.indexOf('\n', start); return end < 0 ? text.length() + 1 : end + 1; }
    private static String line(String text, int start) { int end = text.indexOf('\n', start); return text.substring(start, end < 0 ? text.length() : end); }
    static String fence(String trimmed) { return trimmed.startsWith("```") ? "```" : trimmed.startsWith("~~~") ? "~~~" : ""; }
    static int heading(String line) {
        int level = 0; while (level < Math.min(6, line.length()) && line.charAt(level) == '#') level++;
        return level > 0 && line.length() > level && line.charAt(level) == ' ' ? level : 0;
    }

    private static void split(String text, int from, List<Block> out) {
        List<String> open = new ArrayList<>(); int openAt = from; boolean list = false;
        int at = from;
        while (at <= text.length()) {
            String line = line(text, at), trimmed = line.trim(); int next = after(text, at);
            Kind kind; List<String> lines = new ArrayList<>(); lines.add(line); int end = next;
            String fence = fence(trimmed);
            if (!fence.isEmpty()) {
                kind = Kind.CODE;
                while (end <= text.length()) {
                    String inner = line(text, end); end = after(text, end); lines.add(inner);
                    if (inner.trim().startsWith(fence)) break;
                }
            } else if (trimmed.startsWith("|") && next <= text.length() && TABLE_SEPARATOR.matcher(line(text, next)).matches()) {
                kind = Kind.TABLE; lines.add(line(text, next)); end = after(text, next);
                while (end <= text.length() && line(text, end).trim().startsWith("|")) { lines.add(line(text, end)); end = after(text, end); }
            } else if (trimmed.isEmpty()) kind = null;
            else if (RULE.matcher(line).matches()) kind = Kind.RULE;
            else if (heading(line) > 0) kind = Kind.HEADING;
            else {
                boolean item = LIST.matcher(line).matches();
                if (!item && trimmed.startsWith(">")) {
                    kind = Kind.QUOTE;
                    while (end <= text.length() && line(text, end).trim().startsWith(">")) { lines.add(line(text, end)); end = after(text, end); }
                } else {
                    // A list and the plain text around it are separate blocks.
                    if (!open.isEmpty() && item != list) { out.add(new Block(Kind.TEXT, open, openAt, at)); open = new ArrayList<>(); }
                    if (open.isEmpty()) openAt = at;
                    list = item; open.add(line); at = next; continue;
                }
            }
            if (!open.isEmpty()) { out.add(new Block(Kind.TEXT, open, openAt, at)); open = new ArrayList<>(); }
            if (kind != null) out.add(new Block(kind, lines, at, end));
            at = end;
        }
        if (!open.isEmpty()) out.add(new Block(Kind.TEXT, open, openAt, at));
    }
}
