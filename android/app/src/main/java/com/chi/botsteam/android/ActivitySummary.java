package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;

/**
 * One folded activity row for consecutive tool calls ("Ran 3 commands, edited 2 files, used 4 tools").
 * Counts come only from the recorded tool calls; line chips only from real {@code changes} data.
 */
final class ActivitySummary {
    /** Minimal view of one recorded tool call. {@code added}/{@code removed} are -1 when unknown. */
    static final class Tool {
        final String name, path;
        final boolean running, failed;
        final long added, removed;
        Tool(String name, String path, boolean running, boolean failed, long added, long removed) {
            this.name = name == null ? "" : name; this.path = path == null ? "" : path;
            this.running = running; this.failed = failed; this.added = added; this.removed = removed;
        }
    }

    int commands, reads, edits, searches, others, running, failed;
    long added, removed;
    boolean lines;

    static ActivitySummary of(List<Tool> tools) {
        ActivitySummary out = new ActivitySummary();
        Set<String> read = new HashSet<>(), edited = new HashSet<>();
        int anonymousReads = 0, anonymousEdits = 0;
        for (Tool tool : tools) {
            String name = tool.name.toLowerCase(Locale.ROOT);
            if (tool.running) out.running++;
            if (tool.failed) out.failed++;
            switch (category(name)) {
                case "command": out.commands++; break;
                case "read": if (tool.path.isEmpty()) anonymousReads++; else read.add(tool.path); break;
                case "edit": if (tool.path.isEmpty()) anonymousEdits++; else edited.add(tool.path); break;
                case "search": out.searches++; break;
                default: out.others++;
            }
            if (tool.added >= 0 || tool.removed >= 0) {
                out.lines = true; out.added += Math.max(0, tool.added); out.removed += Math.max(0, tool.removed);
            }
        }
        out.reads = read.size() + anonymousReads; out.edits = edited.size() + anonymousEdits;
        return out;
    }

    static String category(String name) {
        switch (name) {
            case "bash": case "shell": case "exec": case "run_command": case "terminal": return "command";
            case "read": case "read_file": case "view": return "read";
            case "edit": case "write": case "multiedit": case "multi_edit": case "apply_patch": case "write_file": return "edit";
            case "grep": case "find": case "ls": case "glob": case "search": case "web_search": case "code_query": return "search";
            default: return "other";
        }
    }

    static String title(String name, boolean zh) {
        switch (name) {
            case "code_query": return zh ? "代码查询" : "Code query";
            case "web_search": return zh ? "网页搜索" : "Web search";
            case "web_fetch": return zh ? "读取网页" : "Read web page";
            case "headless_browser": return zh ? "无界面浏览器" : "Headless browser";
            default: return name.isEmpty() ? (zh ? "工具" : "Tool") : name;
        }
    }

    int total() { return commands + reads + edits + searches + others; }

    String text(boolean zh) {
        List<String> parts = new ArrayList<>();
        if (zh) {
            if (commands > 0) parts.add("运行了 " + commands + " 条命令");
            if (reads > 0) parts.add("读取了 " + reads + " 个文件");
            if (edits > 0) parts.add("编辑了 " + edits + " 个文件");
            if (searches > 0) parts.add("搜索了 " + searches + " 次");
            if (others > 0) parts.add("使用了 " + others + " 个工具");
            return String.join("，", parts);
        }
        if (commands > 0) parts.add("ran " + commands + (commands == 1 ? " command" : " commands"));
        if (reads > 0) parts.add("read " + reads + (reads == 1 ? " file" : " files"));
        if (edits > 0) parts.add("edited " + edits + (edits == 1 ? " file" : " files"));
        if (searches > 0) parts.add("searched " + searches + (searches == 1 ? " time" : " times"));
        if (others > 0) parts.add("used " + others + (others == 1 ? " tool" : " tools"));
        String joined = String.join(", ", parts);
        return joined.isEmpty() ? joined : Character.toUpperCase(joined.charAt(0)) + joined.substring(1);
    }
}
