package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Port of web/pipeline.js stages(): a persisted Leader plan grouped into columns by the plan's
 * real dependency keys (0 = can start immediately). Review gates always come last. No inferred work.
 */
final class TeamStages {
    static final int MAX_TASKS = 9; // 8 Leader tasks + 1 engine-appended review gate
    private TeamStages() {}

    static final class Work {
        final String key, taskId, employee, title, kind;
        final List<String> dependsOn;
        Work(String key, String taskId, String employee, String title, String kind, List<String> dependsOn) {
            this.key = key == null ? "" : key; this.taskId = taskId == null ? "" : taskId; this.employee = employee == null ? "" : employee;
            this.title = title == null ? "" : title; this.kind = kind == null ? "" : kind; this.dependsOn = dependsOn == null ? new ArrayList<>() : dependsOn;
        }
        boolean review() { return kind.equals("review"); }
    }

    /** The tasks of one saved plan, in plan order. */
    static List<Work> works(JSONArray items) {
        List<Work> works = new ArrayList<>();
        for (int i = 0; items != null && i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i); if (item == null) continue;
            works.add(new Work(ChatState.string(item, "key"), ChatState.string(item, "task_id"), ChatState.string(item, "assigned_employee_id"),
                    ChatState.string(item, "title"), ChatState.string(item, "kind"), strings(item.optJSONArray("depends_on"))));
        }
        return works;
    }
    static List<String> strings(JSONArray values) {
        List<String> out = new ArrayList<>();
        for (int i = 0; values != null && i < values.length(); i++) if (!values.optString(i).isEmpty()) out.add(values.optString(i));
        return out;
    }

    static List<List<Work>> stages(List<Work> plan) {
        List<Work> tasks = plan.subList(0, Math.min(plan.size(), MAX_TASKS));
        Map<String, Work> byKey = new HashMap<>();
        for (Work work : tasks) byKey.put(work.key, work);
        Map<String, Integer> depth = new HashMap<>();
        List<List<Work>> columns = new ArrayList<>();
        for (Work work : tasks) {
            int d = visit(work, byKey, depth, new HashSet<>());
            while (columns.size() <= d) columns.add(new ArrayList<>());
            columns.get(d).add(work);
        }
        List<Work> reviews = new ArrayList<>();
        List<List<Work>> clean = new ArrayList<>();
        for (List<Work> column : columns) {
            List<Work> kept = new ArrayList<>();
            for (Work work : column) if (work.review()) reviews.add(work); else kept.add(work);
            if (!kept.isEmpty()) clean.add(kept);
        }
        if (!reviews.isEmpty()) clean.add(reviews);
        return clean;
    }

    private static int visit(Work work, Map<String, Work> byKey, Map<String, Integer> depth, Set<String> seen) {
        Integer known = depth.get(work.key);
        if (known != null) return known;
        if (!seen.add(work.key)) return 0; // malformed cycle: never loop
        int value = 0;
        for (String key : work.dependsOn) {
            Work dependency = byKey.get(key);
            if (dependency != null && dependency != work) value = Math.max(value, visit(dependency, byKey, depth, seen) + 1);
        }
        depth.put(work.key, value);
        return value;
    }
}
