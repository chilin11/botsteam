package com.chi.botsteam.android;

import org.json.JSONObject;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Version 1 sync of one chat. UI thread only, and the only writer of its projection: snapshots,
 * stream events and pages pass through here one at a time. Two watermarks: C, up to which the
 * stream was consumed without a gap, and K[root] ({@link TurnCoverage}), up to which one turn is known.
 */
final class ChatSyncCoordinator {
    static final int MAX_HELD = 2048;
    static final long MAX_HELD_BYTES = 2L << 20;
    /** How often a held turn is asked for again before the stream is given up. */
    static final int MAX_FILL_RETRIES = 5;

    /** One coordinating read, fixed on the UI thread before it runs on the network worker. */
    static final class Plan {
        final ChatScope scope; final MobileSyncProtocol.Host host; final boolean cold; final List<String> refresh; final String focus;
        Plan(ChatScope scope, MobileSyncProtocol.Host host, boolean cold, List<String> refresh, String focus) { this.scope = scope; this.host = host; this.cold = cold; this.refresh = refresh; this.focus = focus; }
        String path(String anchor, String id, int turns) { return MobileSyncProtocol.sync(scope, host, anchor, id, turns, Collections.emptyList()); }
    }

    final ChatScope scope;
    final MobileSyncProtocol.Host host;
    private final ChatState chat;
    private final TurnCoverage coverage = new TurnCoverage();
    /** Events from the first one whose task is unknown; C waits in front of them. */
    private final ArrayDeque<StreamEvent> held = new ArrayDeque<>();
    private long heldBytes, through, revision, connection;
    private String runtime = "";
    private final Set<String> elsewhere = new HashSet<>();
    private boolean started, opened, reset, overflowed, filling, refresh, settling, restored, changed, gone, permissionsDue, questionsDue;

    ChatSyncCoordinator(ChatScope scope, MobileSyncProtocol.Host host, ChatState chat) { this.scope = scope; this.host = host; this.chat = chat; }

    long through() { return through; }
    /** A snapshot (or this phone's own copy) is in place, so the stream has a cursor to start from. */
    boolean started() { return started; }
    /** On screen from this phone's copy; the computer has not confirmed its task state yet. */
    boolean restored() { return restored; }
    /** The history changed under us: nothing held here may be continued. */
    boolean reset() { return reset; }
    void invalidate() { reset = true; }
    /** This chat was deleted on the computer. Only this chat: other ones and their copies stay valid. */
    boolean gone() { return gone; }
    void end() { gone = true; held.clear(); heldBytes = 0; }
    boolean overflowed() { return overflowed; }
    boolean incomplete(String root) { return !coverage.complete(root); }
    long bytes() { return coverage.bytes() + heldBytes; }

    Plan plan(String focus) {
        LinkedHashSet<String> roots = new LinkedHashSet<>(coverage.stale());
        for (JSONObject task : chat.tasks.values()) {
            String phase = ChatState.string(task, "phase");
            // The computer always sends turns with work. These ended meanwhile, or it would not mention them.
            if (!ChatState.terminal(ChatState.string(task, "status")) || phase.equals("cleanup_unknown") || phase.equals("waiting_cleanup")) roots.add(chat.root(ChatState.string(task, "id")));
        }
        return new Plan(scope, host, !started, new ArrayList<>(roots), focus);
    }

    /** Applies one read; returns the held stream events it released, in order. */
    List<StreamEvent> accept(TaskReads.Result read) {
        if (gone) return Collections.emptyList();
        if (read.restored != null) { restore(read.restored); return Collections.emptyList(); }
        for (MobileSyncProtocol.Snapshot snapshot : read.snapshots) {
            if (!snapshot.ours) { reset = true; return Collections.emptyList(); }
            merge(snapshot);
        }
        if (read.oversized) tasksOnly(read.pages);
        return drain();
    }
    private void merge(MobileSyncProtocol.Snapshot snapshot) {
        // Revisions grow with every read of one process: a lower one is an answer that was overtaken.
        if (snapshot.runtime.equals(runtime) && snapshot.revision <= revision) return;
        runtime = snapshot.runtime; revision = snapshot.revision;
        chat.window.apply(snapshot.window, false);
        for (JSONObject pin : snapshot.pins) chat.window.apply(pin, true);
        chat.windowChanged();
        for (MobileSyncProtocol.Turn turn : snapshot.turns) ReplayProjection.replace(chat, coverage, turn);
        coverage.retain(chat.window::has);
        if (!started) { started = true; through = snapshot.through; } // later reads never move C: only the stream does
        restored = chat.summaryOnly = false; changed = permissionsDue = questionsDue = true;
        refresh |= snapshot.dirty && !settling; settling = snapshot.dirty && !settling;
        refresh |= !coverage.stale().isEmpty();
        publish();
    }
    /** The turns with work do not fit one answer: show their tasks and summaries, and say so. */
    private void tasksOnly(List<JSONObject> pages) {
        for (int i = 0; i < pages.size(); i++) chat.window.apply(pages.get(i), i > 0);
        chat.windowChanged();
        coverage.retain(chat.window::has);
        for (String root : coverage.stale()) { TurnCoverage.Turn turn = coverage.get(root); turn.lost = 0; turn.complete = false; }
        if (started) publish(); else chat.summaryOnly = true;
    }
    private void publish() { chat.cursor = through; chat.replayed = true; chat.mobileGap = coverage.incomplete(); }

    private void restore(SyncCheckpoint checkpoint) {
        if (started) return;
        for (SyncCheckpoint.Root root : checkpoint.roots) chat.window.apply(checkpoint.page(root), root.pinned);
        chat.windowChanged();
        for (SyncCheckpoint.Root root : checkpoint.roots) ReplayProjection.replace(chat, coverage, new MobileSyncProtocol.Turn(root.id, root.through, true, root.events));
        started = restored = true; through = checkpoint.through; publish();
    }
    /** Everything a later start can continue from; null when that is what was handed out last, or anything here is unfinished or unconfirmed. */
    SyncCheckpoint checkpoint() {
        if (!changed || !started || restored || reset || gone || chat.summaryOnly || !held.isEmpty() || !coverage.stale().isEmpty()) return null;
        changed = false; SyncCheckpoint out = new SyncCheckpoint(scope, host, through, chat.window);
        for (String id : chat.window.roots()) {
            TurnCoverage.Turn turn = coverage.get(id);
            if (turn != null && turn.complete) out.add(id, chat.window, turn);
        }
        return out.roots.isEmpty() ? null : out;
    }

    // ---------------------------------------------------------------- Stream

    /** A new connection starts at C, so whatever was held is delivered again. */
    long connect() { connection++; disconnect(); return through; }
    void disconnect() { held.clear(); heldBytes = 0; opened = filling = overflowed = false; }

    /** Which connection {@link #missing} was asked on; an answer for an earlier one must not reach {@link #filled}. */
    long connection() { return connection; }

    /** One stream frame, in order. Returns what the UI may now react to; it is already in the transcript. */
    List<StreamEvent> offer(StreamEvent event) {
        if (reset || gone || overflowed) return Collections.emptyList();
        List<StreamEvent> out = new ArrayList<>(1);
        if (held.isEmpty() && step(event, out)) return out;
        held.add(event); heldBytes += 128 + 2L * event.payload.length();
        if (held.size() > MAX_HELD || heldBytes > MAX_HELD_BYTES) { overflowed = true; held.clear(); heldBytes = 0; }
        return out;
    }
    /** False when this event must wait for its turn to be read. */
    private boolean step(StreamEvent event, List<StreamEvent> out) {
        if (event.type.equals(StreamEvent.OPEN)) {
            if (host.matches(event.data) && scope.matches(event.data.optJSONObject("scope_key"))) opened = true; else reset = true;
            return true;
        }
        if (event.type.equals(StreamEvent.RESET) && ChatState.string(event.data, "code").equals("scope_not_found")) { gone = true; return true; }
        if (event.type.equals(StreamEvent.RESET) || !opened) { reset = true; return true; }
        switch (event.type) {
            case StreamEvent.CHECKPOINT: advance(ChatState.through(event.data)); return true;
            case StreamEvent.READY: advance(ChatState.through(event.data)); out.add(event); return true;
            case StreamEvent.PROJECT_UPDATE: case StreamEvent.PATH_CHANGED: out.add(event); return true;
            default:
        }
        if (event.id <= through) return true;
        if (!event.task.isEmpty() && chat.tasks.containsKey(event.task)) {
            TurnCoverage.Turn turn = coverage.open(chat.root(event.task));
            if (event.first > turn.through) { turn.add(event); chat.project(event, false); out.add(event); changed = true; chat.mobileGap |= !turn.complete; }
            else {
                if (event.id > turn.through) { turn.through = turn.lost = event.id; refresh = true; }
                // A snapshot was faster. The transcript has it, but nobody was told: snapshots never touch the inbox or the lists.
                if (event.notifies()) { if (event.inbox()) chat.prompt(event); out.add(event); }
            }
        } else if (!event.task.isEmpty() && !elsewhere.contains(event.task)) return false;
        advance(event.id); return true;
    }
    private void advance(long id) { through = Math.max(through, id); chat.cursor = through; }
    private List<StreamEvent> drain() {
        List<StreamEvent> out = new ArrayList<>();
        while (!held.isEmpty() && !reset && !gone && step(held.peek(), out)) heldBytes -= 128 + 2L * held.poll().payload.length();
        return out;
    }

    /** The task whose turn must be read before the stream can go on; each call hands it out once. */
    String missing() {
        if (held.isEmpty() || filling || reset || gone || overflowed) return "";
        filling = true; return held.peek().task;
    }
    /** The turn of {@link #missing} was read, or with null does not exist in this chat. */
    List<StreamEvent> filled(String task, TaskReads.Result read) {
        filling = false;
        List<StreamEvent> out = read == null ? new ArrayList<>() : new ArrayList<>(accept(read));
        if (read != null && read.oversized && chat.tasks.containsKey(task)) { coverage.open(chat.root(task)).complete = false; chat.mobileGap = true; }
        if (!reset && !gone && !chat.tasks.containsKey(task)) { elsewhere.add(task); out.addAll(drain()); }
        return out;
    }
    /** Milliseconds until the turn is asked for again, or -1 when that cannot help (any more). */
    static long fillDelay(Exception error, int attempt) {
        boolean refused = error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 403;
        return refused || MobileSyncProtocol.fault(error) == MobileSyncProtocol.Fault.GONE || attempt >= MAX_FILL_RETRIES ? -1 : 1000L << attempt;
    }
    /** Once per snapshot: it shows a task waiting for the user whose approval (or question) the inbox lacks. */
    boolean takePrompt(boolean permission) {
        boolean due = permission ? permissionsDue : questionsDue;
        if (permission) permissionsDue = false; else questionsDue = false;
        return due && chat.promptMissing(permission);
    }
    /** A coordinating read is due (the computer's state moved while it was sampled, or a turn has a cut edge). */
    boolean takeRefresh() { boolean due = refresh; refresh = false; return due; }
}
