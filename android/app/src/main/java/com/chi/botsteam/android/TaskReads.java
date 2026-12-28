package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;

/** The network half of reading one chat: version 1 snapshots, or an older computer's task pages. Worker thread. */
final class TaskReads {
    interface Source { Object get(String path) throws Exception; }
    private static final int MAX_EXTRA = 12;

    static final class Result {
        /** An older computer's full list. */
        JSONArray full;
        /** Bounded task pages in read order. */
        final List<JSONObject> pages = new ArrayList<>();
        final List<MobileSyncProtocol.Snapshot> snapshots = new ArrayList<>();
        /** This phone's own copy; nothing was read from the computer yet. */
        SyncCheckpoint restored;
        /** The computer could not fit the turns with work into one answer; pages holds their tasks only. */
        boolean oversized;
    }
    private TaskReads() {}

    // ---------------------------------------------------------------- Version 1

    static Result sync(Source source, ChatSyncCoordinator.Plan plan) throws Exception {
        Result out = new Result();
        String base = MobileSyncProtocol.sync(plan.scope, plan.host, "", "", plan.cold ? TaskPage.PAGE : 1, plan.refresh);
        try { out.snapshots.add(snapshot(source, plan, base)); }
        catch (ApiClient.Failure failure) {
            switch (MobileSyncProtocol.fault(failure)) {
                case NO_ANCHOR: // a turn we hold was deleted there
                    if (plan.refresh.isEmpty()) throw failure;
                    out.snapshots.add(snapshot(source, plan, plan.path("", "", plan.cold ? TaskPage.PAGE : 1))); break;
                case OVERSIZED: oversized(source, plan, failure, "", out); return out;
                default: throw failure;
            }
        }
        if (!plan.focus.isEmpty() && !out.snapshots.get(0).has(plan.focus)) {
            try { out.snapshots.add(snapshot(source, plan, plan.path(TaskPage.AROUND_TASK, plan.focus, TaskPage.AROUND))); }
            catch (ApiClient.Failure failure) {
                MobileSyncProtocol.Fault fault = MobileSyncProtocol.fault(failure);
                if (fault != MobileSyncProtocol.Fault.NO_ANCHOR && fault != MobileSyncProtocol.Fault.OVERSIZED) throw failure; // else: reported as not found in the loaded history
            }
        }
        return out;
    }
    /** More turns before, after or around one; null when that turn does not exist in this chat. */
    static Result turns(Source source, ChatSyncCoordinator.Plan plan, String anchor, String id, int count) throws Exception {
        Result out = new Result();
        try { out.snapshots.add(snapshot(source, plan, plan.path(anchor, id, count))); }
        catch (ApiClient.Failure failure) {
            switch (MobileSyncProtocol.fault(failure)) {
                case NO_ANCHOR: return null;
                case OVERSIZED: if (!anchor.equals(TaskPage.AROUND_TASK)) throw failure; oversized(source, plan, failure, id, out); break;
                default: throw failure;
            }
        }
        return out;
    }
    private static MobileSyncProtocol.Snapshot snapshot(Source source, ChatSyncCoordinator.Plan plan, String path) throws Exception {
        Object value = source.get(path);
        if (!(value instanceof JSONObject)) throw new ApiClient.Failure(0, "Invalid sync snapshot");
        return new MobileSyncProtocol.Snapshot((JSONObject) value, plan.scope, plan.host);
    }
    /** Same chat, tasks without transcripts: the latest turns, then every turn that was named, one by one. */
    private static void oversized(Source source, ChatSyncCoordinator.Plan plan, ApiClient.Failure failure, String wanted, Result out) throws Exception {
        TaskPage probe = new TaskPage(); JSONObject tail = page(source, plan, "", "", TaskPage.PAGE);
        out.pages.add(tail); Set<String> roots = new LinkedHashSet<>(MobileSyncProtocol.oversizedRoots(failure));
        roots.addAll(probe.needs(probe.apply(tail))); if (!wanted.isEmpty()) roots.add(wanted);
        for (String root : roots) {
            if (probe.has(root)) continue;
            try { JSONObject extra = page(source, plan, TaskPage.AROUND_TASK, root, 1); out.pages.add(extra); probe.apply(extra); }
            catch (ApiClient.Failure gone) { if (gone.status != 404) throw gone; /* deleted meanwhile */ }
        }
        out.oversized = true;
    }
    private static JSONObject page(Source source, ChatSyncCoordinator.Plan plan, String anchor, String id, int count) throws Exception {
        Object value = source.get("/api/tasks?" + plan.scope.taskQuery(anchor, id, count));
        if (!TaskPage.isPage(value)) throw new ApiClient.Failure(0, "Invalid task page");
        return (JSONObject) value;
    }

    // ---------------------------------------------------------------- Older computers

    /**
     * Bounded history: the latest turns, then the turns outside them that still have work (or a
     * search/notification target). Null for a computer that rejects the page parameters.
     */
    static Result legacy(Source source, ChatState chat, TaskPage probe, String focus) throws Exception {
        String query = chat.pageQuery("", "", TaskPage.PAGE); Result out = new Result();
        Object value;
        try { value = source.get("/api/tasks?" + query); }
        catch (ApiClient.Failure failure) { if (failure.status == 400) return null; throw failure; }
        if (value instanceof JSONArray) { out.full = (JSONArray) value; return out; } // ignores tail_roots
        if (!TaskPage.isPage(value)) throw new ApiClient.Failure(0, "Invalid task page");
        out.pages.add((JSONObject) value);
        List<String> wanted = probe.needs(probe.apply((JSONObject) value));
        boolean target = !focus.isEmpty() && !probe.has(focus);
        if (target) wanted.add(0, focus);
        for (int i = 0; i < wanted.size() && i < MAX_EXTRA; i++) {
            String extra = chat.pageQuery(TaskPage.AROUND_TASK, wanted.get(i), target && i == 0 ? TaskPage.AROUND : 1);
            try {
                Object more = extra == null ? null : source.get("/api/tasks?" + extra);
                if (TaskPage.isPage(more)) { out.pages.add((JSONObject) more); probe.apply((JSONObject) more); }
            } catch (ApiClient.Failure missing) { if (missing.status == 401) throw missing; /* keep the copy of that turn we had */ }
        }
        return out;
    }
    /** One more page of an older list; null when the answer is not one. */
    static Result page(Source source, String query) throws Exception {
        Object value = source.get("/api/tasks?" + query); if (!TaskPage.isPage(value)) return null;
        Result out = new Result(); out.pages.add((JSONObject) value); return out;
    }
    static Result full(Source source, String query) throws Exception {
        Object value = source.get("/api/tasks?" + query);
        if (!(value instanceof JSONArray)) throw new ApiClient.Failure(0, "Expected a JSON array response.");
        Result out = new Result(); out.full = (JSONArray) value; return out;
    }
}
