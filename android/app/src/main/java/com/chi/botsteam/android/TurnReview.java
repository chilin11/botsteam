package com.chi.botsteam.android;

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
