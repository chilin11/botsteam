package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.function.Consumer;

/**
 * Thinking text of version 1 chats, read page by page when a thought is opened. It lives only while
 * the detail sheet does: never in the transcript, its cursors or the phone's cache.
 */
final class ThinkingDetail {
    static final int MAX_CHARS = 2 << 20;
    /** Caught up with a thought that is still growing, new pieces are fetched at most this often; known pages follow at once. */
    static final long LIVE_MS = 2_000;
    interface Host {
        void request(Callable<JSONObject> request, Consumer<JSONObject> done, Consumer<Exception> failed);
        JSONObject get(String path) throws Exception;
        void changed();
        /** Handles a failure that concerns more than this thought (sign-in, changed history). */
        boolean handled(Exception error);
        long now();
    }
    private enum State { READING, FAILED, GONE, FULL, IDLE }
    private static final class Entry { int range; long after, asked; boolean more; State state = State.IDLE; final StringBuilder text = new StringBuilder(); }

    private final Host host;
    private final Map<String, Entry> entries = new HashMap<>();
    ThinkingDetail(Host host) { this.host = host; }
    void clear() { entries.clear(); }

    /** What to show now; asks for the next page when there is one. */
    String text(ChatSyncCoordinator sync, String key, ChatState.Run run, ChatState.Segment thought, boolean live, boolean zh) {
        Entry entry = entries.computeIfAbsent(key, ignored -> new Entry());
        if (entry.state == State.IDLE && (!live || entry.more || entry.asked == 0 || host.now() - entry.asked >= LIVE_MS)) read(sync, entry, key, run, thought);
        String text = entry.text.toString().trim(), note;
        switch (entry.state) {
            case READING: note = text.isEmpty() ? zh ? "正在读取思考内容…" : "Loading thoughts…" : ""; break;
            case FAILED: note = zh ? "思考内容未能读取 · 点按重试" : "Couldn’t load the thoughts · Tap to retry"; break;
            case GONE: note = zh ? "这段思考已无法从电脑读取。" : "These thoughts are no longer available on the computer."; break;
            case FULL: note = zh ? "内容过长，其余部分请在电脑上查看。" : "Too long to show here. See the computer for the rest."; break;
            default: note = "";
        }
        return text.isEmpty() ? note : note.isEmpty() ? text : text + "\n\n" + note;
    }
    /** A tap after a failure; anything else has nothing to retry. */
    boolean retry(String key) {
        Entry entry = entries.get(key); if (entry == null || entry.state != State.FAILED) return false;
        entry.state = State.IDLE; entry.asked = 0; return true;
    }
    private void read(ChatSyncCoordinator sync, Entry entry, String key, ChatState.Run run, ChatState.Segment thought) {
        while (entry.range < thought.ranges.size() && entry.after >= thought.ranges.get(entry.range)[1] && entry.range + 1 < thought.ranges.size()) { entry.range++; entry.after = 0; }
        long[] range = thought.ranges.get(entry.range); long last = range[1], after = entry.after;
        if (after >= last) return;
        if (range[2] == 0) { entry.state = State.GONE; return; }
        boolean later = entry.range + 1 < thought.ranges.size();
        entry.state = State.READING; entry.asked = host.now(); entry.more = false;
        String path = MobileSyncProtocol.thinking(sync.scope, sync.host, run.task, run.id, range[0], last, after);
        host.request(() -> host.get(path), page -> {
            if (entries.get(key) != entry) return; // closed meanwhile
            entry.state = accept(entry, page, run, after, last) ? entry.text.length() >= MAX_CHARS ? State.FULL : State.IDLE : State.FAILED;
            entry.more = entry.state == State.IDLE && (entry.after < last || later);
            host.changed();
        }, error -> {
            if (entries.get(key) != entry) return;
            boolean gone = error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 410;
            entry.state = gone ? State.GONE : State.FAILED;
            if (gone || !host.handled(error)) host.changed();
        });
    }
    private static boolean accept(Entry entry, JSONObject page, ChatState.Run run, long after, long last) {
        JSONArray events = page.optJSONArray("events"); long next = page.optLong("next_after_id");
        if (page.optInt("sync_version") != MobileSyncProtocol.VERSION || !page.optBoolean("available") || events == null || next <= after || next > last || page.optBoolean("has_more") != next < last) return false;
        StringBuilder text = new StringBuilder(); long at = after;
        for (int i = 0; i < events.length(); i++) {
            JSONObject row = events.optJSONObject(i); if (row == null) return false;
            StreamEvent event = StreamEvent.of(row);
            if (event.id <= at || event.id > next || !event.task.equals(run.task) || !event.run.equals(run.id) || !event.type.equals("thinking_delta") && !event.type.equals("reasoning_delta")) return false;
            at = event.id; text.append(event.payload);
        }
        entry.text.append(text, 0, Math.min(text.length(), MAX_CHARS - entry.text.length())); entry.after = next; return true;
    }
}
