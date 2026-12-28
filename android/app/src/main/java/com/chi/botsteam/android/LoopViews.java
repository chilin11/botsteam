package com.chi.botsteam.android;

import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Pure Loop/workflow display rules for the phone, mirroring web/loops.js and web/workflows.js.
 * No Android/org.json types so JVM tests run them; the server stays the authority.
 */
final class LoopViews {
    private LoopViews() {}

    /** Whether the plan's optional end time has passed (ends_at is RFC 3339; empty = none). */
    static boolean ended(String endsAt, Instant now) {
        if (endsAt == null || endsAt.isEmpty()) return false;
        try { return !Instant.parse(endsAt).isAfter(now); } catch (Exception ignored) { return false; }
    }

    /**
     * A Loop that hit a quota or rate limit and starts again by itself (same rules as
     * web/quota-reset.js). This only words the wait; the computer schedules it.
     */
    static final class QuotaWait {
        final String code; final Instant at;
        private QuotaWait(String code, Instant at) { this.code = code; this.at = at; }
    }
    private static final Pattern PLAN_WAIT = Pattern.compile("^Waiting for (quota|rate_limit) reset \\(\\d+s\\); next iteration at (\\S+)\\.$");
    /** A loop_reset_wait payload, or null when it is not a recognized one. */
    static QuotaWait quotaWait(String code, long resetSeconds, String resumeAt) {
        Instant at = TaskPage.instant(resumeAt);
        return at == null || resetSeconds <= 0 || !("quota".equals(code) || "rate_limit".equals(code)) ? null : new QuotaWait(code, at);
    }
    /** A plan keeps the same wait as one fixed sentence in last_error; null for any other text. */
    static QuotaWait planWait(String lastError) {
        Matcher match = PLAN_WAIT.matcher(lastError == null ? "" : lastError);
        return match.matches() ? quotaWait(match.group(1), 1, match.group(2)) : null;
    }
    /** resumes is the local clock time of the next start, empty when unknown. */
    static String quotaLabel(QuotaWait wait, String resumes, boolean zh) {
        String base = wait != null && wait.code.equals("rate_limit") ? (zh ? "等待限流解除后继续" : "Waiting for the rate limit to reset") : (zh ? "等待额度重置后继续" : "Waiting for quota reset");
        return resumes.isEmpty() ? base : base + (zh ? " · 预计 " + resumes + " 恢复" : " · resumes around " + resumes);
    }

    /** Same rule as desktop: only a paused, idle plan with remaining budget and time can resume. */
    static boolean resumable(String status, boolean running, String mode, int runs, int maxRuns, String endsAt, Instant now) {
        return "paused".equals(status) && !running && ("interval".equals(mode) || runs < maxRuns) && !ended(endsAt, now);
    }

    static String status(String status, boolean running, String endsAt, Instant now, boolean zh) {
        if ("active".equals(status)) return running ? (zh ? "正在执行" : "Running") : (zh ? "等待" : "Waiting");
        if ("completed".equals(status) && ended(endsAt, now)) return zh ? "已到结束时间" : "End time reached";
        switch (status == null ? "" : status) {
            case "paused": return zh ? "暂停" : "Paused";
            case "completed": return zh ? "完成" : "Completed";
            case "exhausted": return zh ? "次数已用完" : "Runs exhausted";
            default: return status == null ? "" : status;
        }
    }

    /** Localize only recognized server diagnostics, including pre-rename persisted messages. */
    static String pauseReason(String raw, boolean zh) {
        String key = raw.replace("Leader", "coordinator"), cn;
        switch (key) {
            case "Stopped by user.": cn = "用户已停止计划。"; break;
            case "Usage limit reached. Resuming allows the same amount again.": cn = "已达到用量上限。恢复后可再用同样的额度。"; break;
            case "Project workspace or coordinator changed; create a new Loop for the new target.": cn = "项目工作区或协调员已更换，请为新目标创建 Loop 计划。"; break;
            case "Saved workflow has unavailable members; create a corrected Loop.": cn = "工作流中有成员不可用，请修正后创建新的 Loop 计划。"; break;
            case "Workspace unavailable; inspect the project before resuming.": cn = "工作区不可用，请检查项目后再恢复。"; break;
            case "Unable to start iteration; check the Bot and project configuration before resuming.": cn = "本轮无法开始，请检查成员和项目配置后再恢复。"; break;
            case "Remote cleanup is unresolved; verify it in the Loop session before resuming.": cn = "远端清理尚未核实，请在 Loop 会话中确认后再恢复。"; break;
            case "Execution or remote cleanup is unresolved; inspect the Loop session before resuming.": cn = "执行或远端清理状态尚未核实，请检查 Loop 会话后再恢复。"; break;
            case "Execution stopped, failed or needs input. Inspect the Loop session; resuming starts a new iteration, never replays the old one.": cn = "执行已停止、失败或需要输入。请检查 Loop 会话；恢复后会开始新一轮，不会重跑旧轮次。"; break;
            case "A workflow step did not complete; the coordinator finished this iteration. Future runs are paused for your review; resuming starts a new iteration, never replays the old one.": cn = "有工作流步骤未完成，协调员已接手并结束本轮。后续轮次已暂停，等待你检查；恢复后会开始新一轮，不会重跑旧轮次。"; break;
            default: return raw;
        }
        return zh ? cn : key;
    }

    static String progress(String mode, int runs, int maxRuns, boolean zh) {
        return "interval".equals(mode) ? (zh ? "已运行 " + runs + " 次" : runs + " runs so far") : (zh ? "运行 " + runs + "/" + maxRuns : "Run " + runs + "/" + maxRuns);
    }

    static String repeat(String mode, int intervalSeconds, boolean hasCriteria, boolean hasEnd, boolean zh) {
        if ("interval".equals(mode)) {
            String every = minutes(intervalSeconds, zh);
            if (hasEnd) return zh ? "每 " + every + " · 到结束时间为止" : "Every " + every + " · until the end time";
            return zh ? "每 " + every + " · 直到手动停止" : "Every " + every + " · until stopped manually";
        }
        if (hasCriteria) return zh ? "按次数 · 达标可提前结束" : "By count · can finish early";
        return zh ? "按次数 · 跑满设定次数" : "By count · run all scheduled runs";
    }

    /** "1.2M of 5M tokens used": the plan's optional usage limit, same figures as desktop. */
    static String usage(long used, long max, boolean zh) {
        return zh ? "已用 " + Formats.tokens(used) + " / " + Formats.tokens(max) + " Token" : Formats.tokens(used) + " of " + Formats.tokens(max) + " tokens used";
    }

    private static String minutes(int seconds, boolean zh) {
        int m = Math.max(1, seconds / 60);
        if (m % 60 == 0) return m / 60 + (zh ? " 小时" : (m == 60 ? " hour" : " hours"));
        return m + (zh ? " 分钟" : " min");
    }

    /** One workflow step line: "2. Reviewer · Check the build · after step 1". */
    static String step(int index, String member, String does, List<String> after, boolean zh) {
        StringBuilder out = new StringBuilder().append(index).append(". ").append(member).append(" · ").append(does);
        if (after != null && !after.isEmpty()) out.append(zh ? " · 等第 " : (after.size() == 1 ? " · after step " : " · after steps ")).append(String.join(", ", after)).append(zh ? " 步" : "");
        return out.toString();
    }

    /** Steps with no dependency start together; label the first wave so parallelism is visible. */
    static List<Boolean> parallelStarts(List<List<String>> dependencies) {
        List<Boolean> out = new ArrayList<>();
        int roots = 0;
        for (List<String> deps : dependencies) if (deps == null || deps.isEmpty()) roots++;
        for (List<String> deps : dependencies) out.add(roots > 1 && (deps == null || deps.isEmpty()));
        return out;
    }
}
