package com.chi.botsteam.android;

import java.time.Instant;
import java.util.ArrayList;
import java.util.List;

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
