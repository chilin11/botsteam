package com.chi.botsteam.android;

import java.io.InterruptedIOException;
import java.util.ArrayDeque;
import java.util.function.Consumer;
import java.util.function.LongSupplier;
import java.util.function.ToLongFunction;

/**
 * Hands parsed events from the stream thread to the UI thread in order, one message per short window
 * instead of one per event. A long replay is applied in slices so input and drawing get their turn,
 * and a reader far ahead of the UI waits rather than queueing the whole history in memory.
 */
final class EventPump<T> {
    interface Scheduler { void post(Runnable task, long delayMillis); }
    static final long WINDOW_MS = 24, SLICE_MS = 8;
    static final int MAX_QUEUED = 4000;
    static final long MAX_BYTES = 2L << 20;

    private final Scheduler ui;
    private final Consumer<T> apply;
    private final LongSupplier clock;
    private final int capacity;
    private final ToLongFunction<T> bytes;
    private long queuedBytes;
    private final ArrayDeque<T> queue = new ArrayDeque<>();
    private boolean scheduled, closed;

    EventPump(Scheduler ui, Consumer<T> apply, LongSupplier clock, int capacity, ToLongFunction<T> bytes) {
        this.ui = ui; this.apply = apply; this.clock = clock; this.capacity = capacity; this.bytes = bytes;
    }

    /** Stream thread. Blocks while the queue is full; fails once the stream was replaced. */
    void add(T item) throws InterruptedIOException {
        long size = bytes.applyAsLong(item);
        synchronized (queue) {
            // One legal frame can exceed the whole budget. Let it through alone.
            while (!closed && (queue.size() >= capacity || !queue.isEmpty() && queuedBytes + size > MAX_BYTES)) {
                try { queue.wait(); }
                catch (InterruptedException stopped) { Thread.currentThread().interrupt(); throw new InterruptedIOException("Stream stopped"); }
            }
            if (closed) throw new InterruptedIOException("Stream replaced");
            queue.add(item); queuedBytes += size;
            if (scheduled) return;
            scheduled = true;
        }
        ui.post(this::slice, WINDOW_MS);
    }
    /** UI thread: everything already received, now (the stream ended, and its outcome depends on it). */
    void flush() { drain(Long.MAX_VALUE); }
    /** Drops what was not applied yet: its cursor never moved, so the next stream delivers it again. */
    void close() { synchronized (queue) { closed = true; queue.clear(); queuedBytes = 0; queue.notifyAll(); } }

    private void slice() {
        drain(SLICE_MS);
        synchronized (queue) { scheduled = !queue.isEmpty(); if (!scheduled) return; }
        ui.post(this::slice, 0);
    }
    private void drain(long budget) {
        long start = clock.getAsLong();
        do {
            T next;
            synchronized (queue) {
                next = queue.poll(); if (next == null) return;
                queuedBytes -= bytes.applyAsLong(next);
                if (queue.size() <= capacity / 2 && queuedBytes <= MAX_BYTES / 2) queue.notifyAll();
            }
            apply.accept(next);
        } while (clock.getAsLong() - start < budget);
    }
}
