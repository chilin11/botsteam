package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;

/**
 * One run summary in execution details ("Ran 3 commands, edited 2 files, used 4 tools").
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
            case "bash": case "powershell": case "shell": case "exec": case "run_command": case "terminal": case "ssh_command": return "command";
            case "read": case "read_file": case "view": case "ssh_read": return "read";
            case "edit": case "write": case "multiedit": case "multi_edit": case "apply_patch": case "write_file": case "ssh_edit": case "ssh_write": return "edit";
            case "code_context": case "test_impact": case "git_inspect":
            case "grep": case "find": case "ls": case "glob": case "search": case "web_search": case "code_query": return "search";
            default: return "other";
        }
    }

    /** Same labels as web/activity.js (Pi and ACP Bots share tool names). */
    private static final java.util.Map<String, String[]> LABELS = new java.util.HashMap<>();
    static {
        String[][] rows = {
            {"read_batch", "批量读取", "Batch read"}, {"test_impact", "测试影响", "Test impact"},
            {"git_inspect", "Git 状态", "Git inspect"}, {"code_context", "代码上下文", "Code context"},
            {"code_query", "代码查询", "Code query"}, {"web_search", "网页搜索", "Web search"}, {"web_fetch", "读取网页", "Read web page"},
            {"headless_browser", "无界面浏览器", "Headless browser"}, {"Browser", "操作浏览器", "Browser"}, {"BrowserPreview", "浏览器打开文件", "Browser preview"},
            {"preview_file", "请求页面预览", "Request preview"}, {"read", "读取", "Read"}, {"write", "写入", "Write"}, {"edit", "修改", "Edit"},
            {"bash", "命令", "Bash"}, {"powershell", "命令", "PowerShell"}, {"find", "查找", "Find"}, {"grep", "搜索", "Grep"}, {"ls", "目录", "Ls"},
            {"delegate_task", "委派子任务", "Delegate task"}, {"delegate_tasks", "安排团队分工", "Plan team tasks"}, {"team_list", "查看团队成员", "List team members"},
            {"task_result", "查看子任务结果", "Check task result"}, {"task_history", "查找任务记录", "Search task history"},
            {"memory_search", "检索记忆", "Search memory"}, {"memory_save", "保存记忆", "Save memory"}, {"memory_forget", "移除记忆", "Forget memory"},
            {"skill_list", "查找技能", "Find skills"}, {"skill_read", "读取技能", "Read skill"}, {"skill_save", "保存技能", "Save skill"},
            {"plugin_list", "查看可用插件", "List plugins"}, {"plugin_call", "执行插件工具", "Run plugin tool"}, {"todo_write", "更新清单", "Update checklist"},
            {"get_task_result", "查看子任务结果", "Check task result"}, {"task_status", "查看任务状态", "Check task status"}, {"task_wait", "等待后台命令", "Wait for command"}, {"task_stop", "停止后台命令", "Stop command"},
            {"memory_list", "浏览记忆目录", "List memory"}, {"memory_update", "更新记忆", "Update memory"}, {"skill_search", "检索技能", "Search skills"},
            {"plugin_execute", "执行插件", "Run plugin"}, {"tool_search", "查找工具", "Find tools"}, {"loop_create", "创建 Loop 计划", "Create Loop plan"},
            {"loop_list", "查看 Loop 计划", "List Loop plans"}, {"loop_stop", "停止 Loop 计划", "Stop Loop plan"}, {"preview_service", "启动预览服务", "Preview service"},
            {"shell", "命令", "Shell"}, {"run_command", "命令", "Run command"}, {"read_file", "读取", "Read file"}, {"write_file", "写入", "Write file"},
            {"apply_patch", "修改", "Apply patch"}, {"glob", "查找", "Glob"}, {"ssh_command", "远端命令", "Remote command"}, {"ssh_read", "读取远端文件", "Read remote file"}, {"ssh_edit", "修改远端文件", "Edit remote file"}, {"ssh_write", "写入远端文件", "Write remote file"},
            {"computer_screenshot", "截取屏幕", "Take screenshot"}, {"computer_action", "操作桌面", "Desktop action"}, {"ask_user", "询问用户", "Ask user"},
            {"context_compact", "压缩上下文", "Compact context"}, {"codemode", "脚本批量调用", "Scripted tool batch"},
        };
        for (String[] row : rows) LABELS.put(row[0], new String[]{row[1], row[2]});
    }
    static String title(String name, boolean zh) {
        String[] label = LABELS.get(name);
        if (label != null) return zh ? label[0] : label[1];
        return name.isEmpty() ? (zh ? "工具" : "Tool") : name;
    }

    static String itemStatus(String status, boolean zh) {
        switch (status) {
            case "requested": return zh ? "请求" : "Requested";
            case "ok": return zh ? "已读取" : "Read";
            case "error": return zh ? "读取失败" : "Failed";
            case "partial": return zh ? "已截断" : "Truncated";
            case "test": return zh ? "相关测试" : "Related test";
            case "changed": return zh ? "已修改" : "Changed";
            case "match": return zh ? "匹配" : "Match";
            default: return "";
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
