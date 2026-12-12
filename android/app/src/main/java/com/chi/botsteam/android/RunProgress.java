package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;

/** Latest durable snapshots for one Run. Never part of the transcript or settled round totals. */
final class RunProgress {
    static final class Step {
        final String status, content;
        Step(String status, String content) { this.status = status; this.content = content; }
    }

    List<Step> steps = Collections.emptyList();
    int completed;
    UsageModel.Speed speed;
    private long calls;
    String tokens = "";

    void checklist(JSONArray items) {
        if (items == null || items.length() > 50) return;
        List<Step> next = new ArrayList<>();
        int done = 0;
        for (int i = 0; i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i);
            if (item == null || !(item.opt("content") instanceof String)) return;
            String status = item.optString("status"), content = item.optString("content").trim();
            if (content.isEmpty() || content.codePointCount(0, content.length()) > 500) return;
            switch (status) {
                case "cancelled": continue;
                case "completed": done++; break;
                case "in_progress": case "pending": break;
                default: return;
            }
            next.add(new Step(status, content));
        }
        steps = next;
        completed = done;
    }

    private static long count(JSONObject value, String key) {
        Object n = value.opt(key);
        return n instanceof Long || n instanceof Integer ? ((Number) n).longValue() : -1;
    }

    static UsageModel.Speed readSpeed(JSONObject value) {
        if (value == null) return null;
        return UsageModel.Speed.of(count(value, "output_tokens"), count(value, "duration_ms"),
                count(value, "measured_calls"), value.optBoolean("partial"));
    }

    void observation(JSONObject snapshot) {
        UsageModel.Speed next = readSpeed(snapshot);
        // run_speed is cumulative, even when the provider observations arrive out of order.
        if (next == null || snapshot.optLong("measured_calls") < calls) return;
        speed = next;
        calls = snapshot.optLong("measured_calls");
    }

    void usage(JSONObject data) {
        String scope = data.optString("usage_scope");
        if (scope.equals("unknown")) tokens = "";
        JSONObject parts = data.optJSONObject("tokens");
        if (!scope.equals("run") || parts == null) return;
        long input = count(parts, "input"), output = count(parts, "output");
        long read = count(parts, "cacheRead"), write = count(parts, "cacheWrite");
        long total = parts.has("total") ? count(parts, "total") : input + output + read + write;
        UsageModel.Tokens measured = UsageModel.Tokens.of(input, output, read, write, total);
        if (measured != null) tokens = UsageModel.label(measured, data.optBoolean("usage_final"));
    }

    String fraction() { return steps.isEmpty() ? "" : completed + "/" + steps.size(); }
}
