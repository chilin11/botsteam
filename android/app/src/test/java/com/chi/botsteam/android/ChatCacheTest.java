package com.chi.botsteam.android;

import org.json.JSONObject;
import org.junit.Test;

import static org.junit.Assert.*;

public class ChatCacheTest {
    private static void fill(ChatState chat, int characters) throws Exception {
        chat.event(new JSONObject().put("id", chat.cursor + 1).put("task_id", "t").put("run_id", "r").put("type", "text_delta")
                .put("payload", "x".repeat(characters)).put("created_at", "2026-12-01T10:00:00Z"));
    }
    @Test public void changingProjectsKeepsEachChatAndItsCursor() throws Exception {
        ChatCache cache = new ChatCache();
        ChatState first = cache.open("a", "c1"); fill(first, 10); long cursor = first.cursor;
        assertNotSame("same conversation key, other project", first, cache.open("b", "c1"));
        assertSame(first, cache.open("a", "c1")); assertEquals(cursor, cache.open("a", "c1").cursor);
    }
    @Test public void approvalsAreSharedPerProjectOnly() throws Exception {
        ChatCache cache = new ChatCache();
        ChatState first = cache.open("a", "c1");
        assertSame(first.common, cache.open("a", "c2").common);
        assertNotSame(first.common, cache.open("b", "c1").common);
        assertSame("still the same after another project", first.common, cache.open("a", "c3").common);
    }
    @Test public void leastRecentlyOpenedLeavesFirst() throws Exception {
        ChatCache cache = new ChatCache(2, Long.MAX_VALUE);
        ChatState a = cache.open("p", "a"), b = cache.open("p", "b");
        cache.open("p", "a"); cache.open("p", "c");
        assertEquals(2, cache.size()); assertSame(a, cache.open("p", "a")); assertNotSame(b, cache.open("p", "b"));
    }
    @Test public void byteBudgetEvictsOthersButNeverTheOpenChat() throws Exception {
        ChatCache cache = new ChatCache(10, 10_000);
        ChatState big = cache.open("p", "big"); fill(big, 20_000);
        assertSame(big, cache.open("p", "big")); assertEquals(1, cache.size());
        cache.open("p", "small"); assertEquals(1, cache.size());
        ChatState again = cache.open("p", "big"); assertNotSame(big, again); assertEquals("text and cursor leave together", 0, again.cursor);
    }
    @Test public void streamingCanExhaustBudgetWithoutAnotherOpen() throws Exception {
        ChatCache cache = new ChatCache(12, 10000);
        ChatState oldest = cache.open("p", "old"); fill(oldest, 2000);
        ChatState recent = cache.open("p", "recent"); fill(recent, 1000);
        ChatState current = cache.open("p", "live");
        for (int i = 1; i <= 4; i++) {
            StreamEvent frame = StreamEvent.of(i, i, "text_delta", "t", "r", "", "", "x".repeat(1150));
            current.event(frame); cache.streamed(current, frame);
        }
        assertEquals(1, cache.size()); assertSame(current, cache.open("p", "live")); assertEquals(4, current.cursor);
        assertNotSame(oldest, cache.open("p", "old"));
        cache.releaseInactive(current);
        assertEquals(1, cache.size()); assertSame(current, cache.open("p", "live"));
        assertNotSame(recent, cache.open("p", "recent")); assertEquals(0, cache.open("p", "recent").cursor);
        cache.releaseInactive(null); assertEquals(0, cache.size());
    }
    @Test public void removalIsExact() throws Exception {
        ChatCache cache = new ChatCache();
        ChatState a = cache.open("p", "a"); ChatState other = cache.open("q", "a");
        cache.remove(a); assertNotSame(a, cache.open("p", "a"));
        cache.removeProject("p"); assertEquals(1, cache.size()); assertSame(other, cache.open("q", "a"));
        cache.clear(); assertEquals(0, cache.size());
    }
    @Test public void eachDirectBotIsAViewOfItsOwnWithTheSharedInbox() {
        ChatCache cache = new ChatCache(); ChatState first = cache.open("p", "", "b1"), second = cache.open("p", "", "b2");
        assertNotSame(first, second); assertSame(first, cache.open("p", "", "b1")); assertSame(first.common, second.common); cache.remove(first); assertNotSame(first, cache.open("p", "", "b1")); assertSame(second, cache.open("p", "", "b2"));
    }
}
