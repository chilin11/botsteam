package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.Callable;
import java.util.function.Consumer;

public final class ThinkingDetailTest {
    private final List<String> asked = new ArrayList<>();
    private final List<Consumer<JSONObject>> done = new ArrayList<>();
    private final List<Consumer<Exception>> failed = new ArrayList<>();
    private int redraws; private long clock = 1;
    private final ThinkingDetail detail = new ThinkingDetail(new ThinkingDetail.Host() {
        @Override public void request(Callable<JSONObject> request, Consumer<JSONObject> ok, Consumer<Exception> error) { try { request.call(); } catch (Exception impossible) { throw new AssertionError(impossible); } done.add(ok); failed.add(error); }
        @Override public JSONObject get(String path) { asked.add(path); return null; }
        @Override public void changed() { redraws++; }
        @Override public boolean handled(Exception error) { return error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 409; }
        @Override public long now() { return clock; }
    });
    private final ChatState chat = SyncFixture.chat();
    private final ChatState.Run run = new ChatState.Run("t:r", "t", "r", 1);
    private String show(boolean live) { return detail.text(chat.sync, "key", run, run.segments.get(0), live, false); }
    private static JSONObject page(long last, long next, String... parts) throws Exception {
        JSONArray events = new JSONArray(); long id = next - parts.length + 1;
        for (String part : parts) events.put(new JSONObject().put("id", id++).put("task_id", "t").put("run_id", "r").put("type", "thinking_delta").put("payload", part).put("created_at", ""));
        return new JSONObject().put("sync_version", 1).put("events", events).put("next_after_id", next).put("has_more", next < last).put("available", true);
    }
    @Test public void readsPageByPageOnlyWhenOpened() throws Exception {
        run.thought(5, 9, 10, true, 5, ""); run.textBreak = false; run.thought(20, 21, 4, true, 20, ""); assertTrue(asked.isEmpty()); assertEquals(1, run.segments.size());
        assertEquals("Loading thoughts…", show(false)); assertTrue(asked.get(0).contains("task_id=t&run_id=r&first_event_id=5&last_event_id=9&after_id=0")); show(false); assertEquals("one at a time", 1, asked.size());
        done.get(0).accept(page(9, 7, "a", "b", "c")); assertEquals(1, redraws); assertEquals("abc", show(false)); assertTrue(asked.get(1).endsWith("after_id=7"));
        done.get(1).accept(page(9, 9, "d", "e")); show(false); assertTrue("then the next stretch", asked.get(2).contains("first_event_id=20&last_event_id=21&after_id=0"));
        done.get(2).accept(page(21, 21, "f", "g")); assertEquals("abcdefg", show(false)); assertEquals("complete", 3, asked.size());
        assertEquals("nothing of it enters the transcript", 0, run.segments.get(0).text.length()); assertEquals(0, chat.cursor);
    }
    @Test public void whatIsGoneIsNotAskedAgain() {
        run.thought(5, 9, 10, true, 5, ""); show(false); failed.get(0).accept(new ApiClient.Failure(410, "x", "{\"code\":\"thinking_unavailable\"}"));
        assertTrue(show(false).contains("no longer available")); assertFalse(detail.retry("key")); show(false); assertEquals(1, asked.size());
    }
    @Test public void otherFailuresWaitForATap() {
        run.thought(5, 9, 10, true, 5, ""); show(false); failed.get(0).accept(new ApiClient.Failure(500, "x")); assertTrue(show(false).contains("Tap to retry")); assertEquals(1, asked.size());
        assertTrue(detail.retry("key")); show(false); assertEquals(2, asked.size()); int before = redraws; failed.get(1).accept(new ApiClient.Failure(409, "x")); assertEquals("the chat starts over instead", before, redraws);
    }
    @Test public void closingForgetsTextAndLateAnswers() throws Exception {
        run.thought(5, 6, 10, true, 5, ""); show(false); detail.clear(); done.get(0).accept(page(6, 6, "a", "b")); assertEquals(0, redraws); assertEquals("Loading thoughts…", show(false)); assertEquals(2, asked.size());
    }
    @Test public void answersForAnotherRangeAreRefused() throws Exception {
        run.thought(5, 9, 10, true, 5, ""); show(false); done.get(0).accept(page(9, 12, "a")); assertTrue(show(false).contains("Tap to retry"));
        detail.retry("key"); show(false); JSONObject other = page(9, 9, "a"); other.getJSONArray("events").getJSONObject(0).put("run_id", "x"); done.get(1).accept(other); assertTrue(show(false).contains("Tap to retry"));
        detail.retry("key"); show(false); JSONObject stuck = page(9, 0).put("next_after_id", 0); done.get(2).accept(stuck); assertTrue("no endless paging", show(false).contains("Tap to retry"));
    }
    @Test public void aGrowingThoughtIsFollowedAtItsOwnPace() throws Exception {
        run.thought(5, 6, 2, true, 5, ""); show(true); done.get(0).accept(page(6, 6, "a", "b")); run.thought(7, 8, 2, true, 7, ""); assertEquals("ab", show(true)); assertEquals("not for every piece", 1, asked.size());
        clock += ThinkingDetail.LIVE_MS; show(true); assertTrue(asked.get(1).contains("first_event_id=5&last_event_id=8&after_id=6")); done.get(1).accept(page(8, 8, "c", "d")); assertEquals("abcd", show(true));
    }
    @Test public void textTheComputerDoesNotOfferIsNotRequested() { run.thought(5, 6, 2, false, 5, ""); show(false); assertTrue(asked.isEmpty()); assertTrue(show(false).contains("no longer available")); }
    @Test public void knownPagesOfAGrowingThoughtFollowAtOnce() throws Exception {
        run.thought(5, 9, 10, true, 5, ""); show(true); done.get(0).accept(page(9, 7, "a", "b", "c")); show(true); assertEquals("no waiting between pages", 2, asked.size()); assertTrue(asked.get(1).endsWith("after_id=7"));
        done.get(1).accept(page(9, 9, "d", "e")); assertEquals("abcde", show(true)); run.thought(10, 11, 2, true, 10, ""); show(true); assertEquals("caught up: at its own pace again", 2, asked.size());
        clock += ThinkingDetail.LIVE_MS; show(true); assertEquals(3, asked.size());
    }
    @Test public void knownLaterStretchesFollowAtOnce() throws Exception {
        run.thought(5, 6, 2, true, 5, ""); run.textBreak = false; run.thought(20, 21, 2, true, 20, ""); show(true); done.get(0).accept(page(6, 6, "a", "b")); show(true); assertEquals(2, asked.size()); assertTrue(asked.get(1).contains("first_event_id=20"));
        done.get(1).accept(page(21, 21, "c", "d")); assertEquals("abcd", show(true)); assertEquals(2, asked.size());
    }
    @Test public void olderReasoningEventsArePlainTextToo() throws Exception {
        run.thought(5, 5, 4, true, 5, ""); show(false); JSONObject answer = page(5, 5, "{\"a\":1}"); answer.getJSONArray("events").getJSONObject(0).put("type", "reasoning_delta"); done.get(0).accept(answer); assertEquals("{\"a\":1}", show(false));
        StreamEvent event = StreamEvent.of(new JSONObject().put("id", 1).put("task_id", "t").put("run_id", "r").put("type", "reasoning_delta").put("payload", "{\"a\":1}")); assertEquals("not parsed", 0, event.data.length());
        ChatState old = new ChatState("p"); old.event(event); ChatState.Run shown = old.runs.get("t:r"); assertEquals(1, shown.segments.size()); assertEquals(ChatState.Kind.THOUGHT, shown.segments.get(0).kind); assertEquals("{\"a\":1}", shown.segments.get(0).text.toString());
    }
}
