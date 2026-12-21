package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

import org.json.JSONArray;
import org.json.JSONObject;

/** Only literal, project-relative receipt paths; no arbitrary filesystem or live Git access. */
final class TurnReview {
    private TurnReview() {}
    static String path(String input, String root) {
        if (input == null || root == null || input.isEmpty() || input.contains("[bounded]") || input.contains("[redacted]")) return "";
        boolean windows = root.matches("^[A-Za-z]:[\\\\/].*") || root.startsWith("\\\\");
        if (windows) input = input.replace('\\', '/');
        String prefix = root.replace('\\', '/').replaceAll("/+$", "") + "/";
        if (!root.isEmpty() && (windows ? input.toLowerCase(Locale.ROOT).startsWith(prefix.toLowerCase(Locale.ROOT)) : input.startsWith(prefix))) input = input.substring(prefix.length());
        while (input.startsWith("./")) input = input.substring(2);
        if (input.length() > 512 || input.indexOf(':') >= 0 || input.indexOf('\\') >= 0
                || input.chars().anyMatch(Character::isISOControl)) return "";
        for (String part : input.split("/", -1)) if (part.isEmpty() || part.equals(".") || part.equals("..")) return "";
        return input;
    }

    /** One file of {@code GET /api/tasks/{id}/review}: the whole turn's changed files with their authors. */
    static final class File {
        final String path, status, authors;
        final int additions, deletions;
        final boolean statsKnown, binary;
        File(String path, String status, String authors, int additions, int deletions, boolean statsKnown, boolean binary) {
            this.path = path; this.status = status; this.authors = authors; this.additions = additions; this.deletions = deletions; this.statsKnown = statsKnown; this.binary = binary;
        }
    }
    /** Review files of exactly this turn and project; null for a foreign or malformed answer. Paths stay literal and project-relative. */
    static List<File> files(JSONObject data, String root, String project) {
        if (data == null || !root.equals(data.optString("task_id", "")) || !project.equals(data.optString("project_id", ""))) return null;
        JSONArray values = data.optJSONArray("files");
        if (values == null) return null;
        List<File> out = new ArrayList<>();
        for (int i = 0; i < values.length() && out.size() < 200; i++) {
            JSONObject value = values.optJSONObject(i); if (value == null) continue;
            String path = path(value.optString("path", ""), ""); if (path.isEmpty()) continue;
            java.util.LinkedHashSet<String> authors = new java.util.LinkedHashSet<>(); JSONArray list = value.optJSONArray("authors");
            for (int j = 0; list != null && j < list.length() && j < 8; j++) {
                String id = list.optJSONObject(j) == null ? "" : list.optJSONObject(j).optString("employee_id", "");
                if (!id.isEmpty()) authors.add(id);
            }
            out.add(new File(path, value.optString("status", ""), String.join(",", authors), value.optInt("additions"), value.optInt("deletions"),
                    value.optBoolean("stats_known", value.has("additions")), value.optBoolean("binary")));
        }
        return out;
    }
    /** Why a turn has no snapshot comparison; the recorded writes are shown instead. Empty when there is nothing to say. */
    static String reason(String code, boolean zh) {
        switch (code == null ? "" : code) {
            case "turn_running": return zh ? "本轮仍在运行，先显示已记录的写入。" : "This turn is still running; recorded writes are shown.";
            case "not_git_repository": return zh ? "项目不是 Git 仓库，只显示已记录的写入。" : "Not a Git repository; only recorded writes are shown.";
            case "ssh": return zh ? "SSH 项目只显示已记录的写入。" : "SSH projects show recorded writes only.";
            case "workspace_changed": return zh ? "工作区已切换，显示当时的记录。" : "The workspace changed; records from then are shown.";
            case "snapshot_unavailable": return zh ? "本轮快照不可用，只显示已记录的写入。" : "No turn snapshot; only recorded writes are shown.";
            case "workspace_unavailable": return zh ? "工作区不可用，只显示已记录的写入。" : "Workspace unavailable; only recorded writes are shown.";
            case "snapshot_diff_unavailable": return zh ? "无法对比本轮快照，只显示已记录的写入。" : "The turn snapshots could not be compared; only recorded writes are shown.";
            default: return "";
        }
    }
    /** One file of {@code GET /api/tasks/{id}/review/file}: the snapshot diff when there is one, else the recorded writes. */
    static String reviewDiff(JSONObject data, boolean zh) {
        if (data.optString("reason", "").equals("private")) return zh ? "该文件可能含敏感内容，手机端不显示差异。" : "This file may hold secrets; its diff is not shown on the phone.";
        if (data.optBoolean("binary")) return zh ? "二进制文件，没有文本差异。" : "Binary file; no text diff.";
        String unified = data.optString("diff", "");
        if (!unified.isEmpty()) {
            StringBuilder text = new StringBuilder(zh ? "本轮前后快照对比，不是当前 Git 状态。\n" : "Before/after this turn, not the current Git state.\n");
            if (data.optBoolean("drifted")) text.append(zh ? "文件在本轮之后又被修改过。\n" : "The file changed again after this turn.\n");
            text.append('\n').append(unified.length() > 150000 ? unified.substring(0, 150000) + (zh ? "\n…手机预览已截断。" : "\n…Phone preview truncated.") : unified);
            if (data.optBoolean("truncated")) text.append(zh ? "\n…差异过大，已截断。" : "\n…Diff truncated at the size limit.");
            return text.toString();
        }
        return diff(data, zh);
    }

    static String diff(JSONObject data, boolean zh) {
        JSONArray ops = data.optJSONArray("operations");
        if (ops == null || ops.length() == 0) return zh ? "没有保留差异，不会用当前文件替代。" : "No retained diff. The current file is not a substitute.";
        StringBuilder text = new StringBuilder(zh ? "按写入顺序展示，并非整轮净差异。\n" : "In write order, not a net turn diff.\n");
        if (data.optBoolean("omitted_earlier")) text.append(zh ? "更早的写入未展示。\n" : "Earlier writes were omitted.\n");
        int rows = 0;
        for (int i = 0; i < ops.length() && i < 32; i++) {
            JSONObject op = ops.optJSONObject(i); if (op == null) continue;
            text.append("\n").append(op.optString("at")).append(" · ").append(op.optString("tool")).append("\n");
            JSONArray lines = op.optJSONArray("lines");
            if (lines == null || lines.length() == 0) {
                text.append(!op.optString("reason").isEmpty() ? (zh ? "该次写入未保留文本差异。\n" : "Text diff not retained for this write.\n")
                        : (zh ? "文本无变化。\n" : "No text change.\n"));
                continue;
            }
            for (int j = 0; j < lines.length(); j++) {
                JSONObject line = lines.optJSONObject(j); if (line == null) continue;
                String kind = line.optString("kind"); if (!kind.equals("+") && !kind.equals("-")) continue;
                if (++rows > 1000 || text.length() > 150000) return text.append(zh ? "\n…手机预览已截断。" : "\n…Phone preview truncated.").toString();
                String raw = line.optString("text"); boolean end = raw.endsWith("\n");
                raw = end ? raw.substring(0, raw.length() - 1) : raw;
                if (raw.endsWith("\r")) raw = raw.substring(0, raw.length() - 1) + " ␍";
                text.append(kind).append(line.optInt("number")).append(" │ ")
                        .append(raw.length() > 4096 ? raw.substring(0, 4096) + "…" : raw)
                        .append(end ? "\n" : (zh ? " 〔无行尾换行〕\n" : " [no final newline]\n"));
            }
        }
        return text.toString();
    }
}
