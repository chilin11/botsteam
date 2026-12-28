package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.junit.Test;

import java.io.InterruptedIOException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

public final class EventPumpTest {
    private final ArrayDeque<Runnable> ui = new ArrayDeque<>();
    private final List<Long> delays = new ArrayList<>();
    private final List<Integer> applied = new ArrayList<>();
    private long clock, cost;
    private final EventPump<Integer> pump = pump(EventPump.MAX_QUEUED);

    private EventPump<Integer> pump(int capacity) {
        return new EventPump<>((task, delay) -> { synchronized (ui) { ui.add(task); delays.add(delay); } }, value -> { applied.add(value); clock += cost; }, () -> clock, capacity, value -> value);
    }
    private boolean step() { Runnable next; synchronized (ui) { next = ui.poll(); } if (next == null) return false; next.run(); return true; }

    @Test public void oneMessageCarriesAWholeWindowInOrder() throws Exception {
        for (int i = 0; i < 100; i++) pump.add(i);
        assertEquals("one post for the burst", Arrays.asList(EventPump.WINDOW_MS), delays); assertTrue(applied.isEmpty());
        assertTrue(step()); assertEquals(100, applied.size()); for (int i = 0; i < 100; i++) assertEquals(i, (int) applied.get(i));
        assertFalse("nothing left, nothing posted", step());
        pump.add(100); assertEquals(2, delays.size()); step(); assertEquals(101, applied.size());
    }
    @Test public void aLongReplayYieldsBetweenSlices() throws Exception {
        cost = 1; for (int i = 0; i < 20; i++) pump.add(i);
        step(); assertEquals(EventPump.SLICE_MS, applied.size());
        step(); step(); assertEquals(20, applied.size()); assertEquals(Arrays.asList(EventPump.WINDOW_MS, 0L, 0L), delays);
    }
    @Test public void flushAppliesEverythingNow() throws Exception {
        cost = 5; for (int i = 0; i < 9; i++) pump.add(i);
        pump.flush(); assertEquals(9, applied.size()); step(); assertEquals(9, applied.size());
    }
    @Test public void aReplacedStreamStopsAndDropsWhatWasNotApplied() throws Exception {
        pump.add(1); pump.close(); step(); assertTrue(applied.isEmpty());
        assertThrows(InterruptedIOException.class, () -> pump.add(2));
    }
    @Test public void aFullQueueHoldsTheReaderUntilTheUiCatchesUp() throws Exception {
        EventPump<Integer> small = pump(4); CountDownLatch all = new CountDownLatch(1);
        Thread reader = new Thread(() -> { try { for (int i = 0; i < 10; i++) small.add(i); all.countDown(); } catch (InterruptedIOException stopped) { /* fails the latch */ } });
        reader.setDaemon(true); reader.start();
        assertFalse(all.await(150, TimeUnit.MILLISECONDS));
        for (int i = 0; i < 400 && all.getCount() > 0; i++) { if (!step()) Thread.sleep(5); }
        assertTrue(all.await(2, TimeUnit.SECONDS)); reader.join(); small.flush();
        assertEquals(Arrays.asList(0, 1, 2, 3, 4, 5, 6, 7, 8, 9), applied);
    }
    @Test public void byteLimitPausesLargeBurstsButDoesNotDropLargeFrames() throws Exception {
        int limit = (int) EventPump.MAX_BYTES;
        pump.add(limit - 1); pump.add(1);
        CountDownLatch first = new CountDownLatch(1), second = new CountDownLatch(1);
        Thread reader = new Thread(() -> {
            try { pump.add(limit + 1); first.countDown(); pump.add(5); second.countDown(); }
            catch (InterruptedIOException stopped) { throw new AssertionError(stopped); }
        });
        reader.setDaemon(true); reader.start();
        assertFalse(first.await(100, TimeUnit.MILLISECONDS));
        cost = EventPump.SLICE_MS;
        step(); assertFalse(first.await(100, TimeUnit.MILLISECONDS));
        step(); assertTrue(first.await(2, TimeUnit.SECONDS));
        assertFalse(second.await(100, TimeUnit.MILLISECONDS));
        step(); assertTrue(second.await(2, TimeUnit.SECONDS));
        pump.flush(); assertEquals(Arrays.asList(limit - 1, 1, limit + 1, 5), applied);
    }
    @Test public void closingReleasesAWaitingReader() throws Exception {
        EventPump<Integer> small = pump(1); CountDownLatch stopped = new CountDownLatch(1); small.add(0);
        Thread reader = new Thread(() -> { try { small.add(1); } catch (InterruptedIOException expected) { stopped.countDown(); } });
        reader.setDaemon(true); reader.start(); Thread.sleep(50); small.close();
        assertTrue(stopped.await(2, TimeUnit.SECONDS));
    }
}
