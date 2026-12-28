package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;

/**
 * Bounded history of one chat (same contract as web/task-window.js). The server pages whole
 * root turns: {@code GET /api/tasks?...&tail_roots=N} answers {@code {tasks, page, scope}} with
 * absolute 1-based turn ordinals. Only what was read is kept, keyed by those ordinals, so turn
 * numbers and "N earlier turns" never depend on how much is on screen. An older server answers
 * with a plain array; that is the complete chat and is used as before.
 */
final class TaskPage {
    static final int PAGE = 20, AROUND = 11, MAX_ROOTS = 100;

    private final Map<String, JSONObject> tasks = new LinkedHashMap<>();
    private final Map<String, String> rootOf = new HashMap<>();
    private final Map<String, Integer> ordinals = new HashMap<>();
    private final TreeMap<Integer, String> byOrdinal = new TreeMap<>();
    /** Turns read only because they still have work, wherever they are; paging continues from the others. */
    private final Set<String> pinned = new HashSet<>();
    String latest = "";
    int total;
    boolean team, loaded;
    List<String> active = new ArrayList<>(), cleanup = new ArrayList<>();
    /** "idle", "loading", "error" or "large" for the "load earlier" row; an error waits for a manual retry. */
    String earlier = "idle";

    /** The page query of a project conversation or a directoryless direct chat; null where paging does not apply. */
    static final String BEFORE = "before_root_id", AFTER = "after_root_id", AROUND_TASK = "around_task_id";
    static String query(String project, String conversation, String bot, boolean direct, String anchor, String id, int count) {
        if (project == null || project.isEmpty()) return null;
        StringBuilder out = new StringBuilder("project_id=").append(encode(project));
        if (direct) {
            if (bot == null || bot.isEmpty() || !project.startsWith("direct_")) return null;
            out.append("&conversation_id=&direct_employee_id=").append(encode(bot));
        } else {
            if (conversation == null || conversation.isEmpty()) return null;
            out.append("&conversation_id=").append(encode(conversation));
        }
        out.append("&tail_roots=").append(Math.max(1, Math.min(MAX_ROOTS, count)));
        if (anchor != null && !anchor.isEmpty()) {
            if (!(anchor.equals(BEFORE) || anchor.equals(AFTER) || anchor.equals(AROUND_TASK)) || id == null || id.isEmpty()) return null;
            out.append('&').append(anchor).append('=').append(encode(id));
        }
        return out.toString();
    }
    static String encode(String value) {
        try { return java.net.URLEncoder.encode(value, "UTF-8").replace("+", "%20"); } catch (java.io.UnsupportedEncodingException impossible) { return ""; }
    }
    /** A bounded page answer, as opposed to an older server's full array. */
    static boolean isPage(Object value) {
        if (!(value instanceof JSONObject)) return false;
        JSONObject page = (JSONObject) value, info = page.optJSONObject("page"), scope = page.optJSONObject("scope");
        return page.optJSONArray("tasks") != null && info != null && scope != null && info.optInt("first_ordinal", -1) >= 0 && scope.optInt("total_roots", -1) >= 0;
    }

    /** 422: one whole turn, or the turns that must come with it, exceed the computer's answer budget, so reading again cannot help. */
    static boolean tooLarge(Exception error) { return MobileSyncProtocol.fault(error) == MobileSyncProtocol.Fault.OVERSIZED; }

    TaskPage copy() {
        TaskPage out = new TaskPage();
        out.tasks.putAll(tasks); out.rootOf.putAll(rootOf); out.ordinals.putAll(ordinals); out.byOrdinal.putAll(byOrdinal); out.pinned.addAll(pinned);
        out.latest = latest; out.total = total; out.team = team; out.loaded = loaded;
        out.active = new ArrayList<>(active); out.cleanup = new ArrayList<>(cleanup); out.earlier = earlier;
        return out;
    }
    void clear() {
        tasks.clear(); rootOf.clear(); ordinals.clear(); byOrdinal.clear(); pinned.clear();
        latest = ""; total = 0; team = false; loaded = false; active = new ArrayList<>(); cleanup = new ArrayList<>(); earlier = "idle";
    }

    /** Merges one page; returns the root IDs it refreshed. History rewritten under us starts over from this page. */
    List<String> apply(JSONObject value) { return apply(value, false); }
    List<String> apply(JSONObject value, boolean pin) {
        if (!isPage(value)) throw new IllegalArgumentException("Invalid task page");
        JSONArray list = value.optJSONArray("tasks"); JSONObject page = value.optJSONObject("page"), scope = value.optJSONObject("scope");
        int first = page.optInt("first_ordinal"), count = scope.optInt("total_roots");
        Map<String, JSONObject> read = new LinkedHashMap<>();
        for (int i = 0; i < list.length(); i++) { JSONObject task = list.optJSONObject(i); String id = ChatState.string(task, "id"); if (!id.isEmpty()) read.put(id, task); }
        List<JSONObject> roots = new ArrayList<>();
        for (JSONObject task : read.values()) if (ChatState.string(task, "parent_id").isEmpty()) roots.add(task);
        roots.sort(ORDER);
        String newest = ChatState.string(scope, "latest_root_id");
        boolean conflict = !newest.isEmpty() && ordinals.containsKey(newest) && ordinals.get(newest) != count;
        for (int i = 0; i < roots.size() && !conflict; i++) {
            String id = ChatState.string(roots.get(i), "id"), held = byOrdinal.get(first + i); Integer known = ordinals.get(id);
            conflict = held != null && !held.equals(id) || known != null && known != first + i;
        }
        if (conflict) { String keep = earlier; clear(); earlier = keep; }
        Set<String> fresh = new LinkedHashSet<>();
        for (JSONObject root : roots) fresh.add(ChatState.string(root, "id"));
        for (Map.Entry<String, String> entry : new ArrayList<>(rootOf.entrySet())) if (fresh.contains(entry.getValue())) { tasks.remove(entry.getKey()); rootOf.remove(entry.getKey()); }
        int index = 0;
        for (String id : fresh) if (!pin) pinned.remove(id); else if (!ordinals.containsKey(id)) pinned.add(id);
        for (String id : fresh) { ordinals.put(id, first + index); byOrdinal.put(first + index, id); index++; }
        for (JSONObject task : read.values()) {
            String id = ChatState.string(task, "id"), root = rootIn(read, id);
            if (root.isEmpty() || !ordinals.containsKey(root)) continue;
            tasks.put(id, task); rootOf.put(id, root);
        }
        latest = newest; total = count; team = scope.optBoolean("has_team_history"); loaded = true;
        active = strings(scope.optJSONArray("active_task_ids")); cleanup = strings(scope.optJSONArray("cleanup_task_ids"));
        for (Map.Entry<Integer, String> entry : new ArrayList<>(byOrdinal.entrySet())) if (entry.getKey() > total) dropRoot(entry.getValue());
        return new ArrayList<>(fresh);
    }
    private static String rootIn(Map<String, JSONObject> read, String id) {
        String current = id;
        for (int i = 0; i < 64; i++) {
            String parent = ChatState.string(read.get(current), "parent_id");
            if (parent.isEmpty()) return current;
            if (!read.containsKey(parent)) return ""; // a member whose turn was not read stays unplaced
            current = parent;
        }
        return "";
    }
    private void dropRoot(String id) {
        pinned.remove(id); Integer ordinal = ordinals.remove(id); if (ordinal != null) byOrdinal.remove(ordinal);
        for (Map.Entry<String, String> entry : new ArrayList<>(rootOf.entrySet())) if (entry.getValue().equals(id)) { tasks.remove(entry.getKey()); rootOf.remove(entry.getKey()); }
    }
    private static List<String> strings(JSONArray values) {
        List<String> out = new ArrayList<>();
        for (int i = 0; values != null && i < values.length(); i++) { String id = values.optString(i, ""); if (!id.isEmpty() && !out.contains(id)) out.add(id); }
        return out;
    }
    /**
     * Creation order. Go writes RFC 3339 with trailing fractional zeros dropped ("…:00Z" vs "…:00.1Z"),
     * so text order is wrong within a second: compare instants, and text only when a stamp does not parse.
     */
    static final Comparator<JSONObject> ORDER = (a, b) -> {
        String left = ChatState.string(a, "created_at"), right = ChatState.string(b, "created_at");
        java.time.Instant x = instant(left), y = instant(right);
        int order = x != null && y != null ? x.compareTo(y) : left.compareTo(right);
        return order != 0 ? order : ChatState.string(a, "id").compareTo(ChatState.string(b, "id"));
    };
    static java.time.Instant instant(String value) {
        if (value == null || value.isEmpty()) return null;
        try { return java.time.Instant.parse(value); }
        catch (java.time.format.DateTimeParseException utcOnly) {
            try { return java.time.OffsetDateTime.parse(value).toInstant(); } catch (java.time.format.DateTimeParseException ignored) { return null; }
        }
    }

    JSONArray list() {
        List<JSONObject> sorted = new ArrayList<>(tasks.values()); sorted.sort(ORDER);
        JSONArray out = new JSONArray(); for (JSONObject task : sorted) out.put(task);
        return out;
    }
    boolean has(String id) { return tasks.containsKey(id); }
    /** Absolute 1-based turn number of a task's root, 0 when unknown. */
    int ordinal(String id) { String root = rootOf.get(id); Integer value = ordinals.get(root == null ? id : root); return value == null ? 0 : value; }
    /** Turns before the first loaded one. None while that is only a far pinned turn: the gap after it is closed first. */
    int before() {
        if (byOrdinal.isEmpty()) return 0;
        int first = byOrdinal.firstKey(), end = first;
        while (byOrdinal.containsKey(end + 1)) end++;
        return end < byOrdinal.lastKey() && pins(end) ? 0 : first - 1;
    }
    /** The loaded stretch ending here holds pinned turns only. */
    private boolean pins(int ordinal) {
        for (int at = ordinal; byOrdinal.containsKey(at); at--) if (!pinned.contains(byOrdinal.get(at))) return false;
        return true;
    }
    /** {anchor, root} that loads the gap before this root: down from the main window, or on from a stretch jumped to. */
    String[] gapAnchor(String rootId) {
        Integer previous = byOrdinal.lowerKey(ordinals.get(rootId));
        return pins(previous) ? new String[]{BEFORE, rootId} : new String[]{AFTER, byOrdinal.get(previous)};
    }
    List<String> roots() { return new ArrayList<>(byOrdinal.values()); }
    boolean pinned(String rootId) { return pinned.contains(rootId); }
    List<JSONObject> turn(String rootId) {
        List<JSONObject> out = new ArrayList<>();
        for (Map.Entry<String, JSONObject> task : tasks.entrySet()) if (rootId.equals(rootOf.get(task.getKey()))) out.add(task.getValue());
        return out;
    }
    String firstRoot() { return byOrdinal.isEmpty() ? "" : byOrdinal.firstEntry().getValue(); }
    /**
     * Unloaded turns right before this root when an earlier range is loaded (a jump far back left a
     * gap): {count, ordinal of the last loaded turn before the gap}. Null when the root follows on.
     */
    int[] gapBefore(String rootId) {
        Integer ordinal = ordinals.get(rootId); if (ordinal == null) return null;
        Integer previous = byOrdinal.lowerKey(ordinal);
        return previous == null || previous == ordinal - 1 ? null : new int[]{ordinal - previous - 1, previous};
    }
    String rootAt(int ordinal) { String id = byOrdinal.get(ordinal); return id == null ? "" : id; }
    /** Turns between loaded ranges (and missing newer turns), oldest first. */
    List<int[]> gaps() {
        List<int[]> out = new ArrayList<>(); Integer previous = null;
        for (int ordinal : byOrdinal.keySet()) { if (previous != null && ordinal > previous + 1) out.add(new int[]{previous + 1, ordinal - 1}); previous = ordinal; }
        if (previous != null && previous < total) out.add(new int[]{previous + 1, total});
        return out;
    }
    /**
     * Reads still needed after a tail read: active or cleanup-pending work outside it (approvals,
     * questions, stop and Steer act on those), and turns held from earlier reads whose tasks were
     * unsettled and are no longer reported as active (they ended; never leave them "running").
     */
    List<String> needs(List<String> fresh) {
        Set<String> refreshed = new HashSet<>(fresh), flagged = new LinkedHashSet<>(active); flagged.addAll(cleanup);
        LinkedHashSet<String> out = new LinkedHashSet<>();
        for (String id : flagged) { String root = rootOf.get(id); if (root == null) out.add(id); else if (!refreshed.contains(root)) out.add(root); }
        for (Map.Entry<String, JSONObject> entry : tasks.entrySet()) {
            String root = rootOf.get(entry.getKey()), status = ChatState.string(entry.getValue(), "status"), phase = ChatState.string(entry.getValue(), "phase");
            boolean unsettled = !ChatState.terminal(status) || phase.equals("cleanup_unknown") || phase.equals("waiting_cleanup");
            if (root != null && !refreshed.contains(root) && !flagged.contains(entry.getKey()) && unsettled) out.add(root);
        }
        return new ArrayList<>(out);
    }
}
