package com.chi.botsteam.android;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InterruptedIOException;
import java.nio.charset.StandardCharsets;

/** Bounded UTF-8 SSE framing, with no Android or transport dependencies. */
final class SseReader {
    static final int MAX_EVENT_BYTES = 1024 * 1024;
    static final int MAX_LINE_BYTES = MAX_EVENT_BYTES;

    /** Terminal framing failure: retrying the same cursor cannot make this event smaller. */
    static final class LimitException extends IOException {
        LimitException(String kind) { super("SSE " + kind + " exceeds the 1 MiB limit."); }
    }

    interface Callback {
        void event(long id, String type, String data) throws Exception;
    }

    private SseReader() {}

    /** Does not close the caller-owned stream. An unterminated final event is dispatched. */
    static void read(InputStream input, Callback callback) throws Exception {
        read(input, 0, callback);
    }

    static void read(InputStream input, long after, Callback callback) throws Exception {
        if (input == null || callback == null) throw new IllegalArgumentException("Stream and callback are required.");
        BufferedInputStream in = new BufferedInputStream(input, 8192);
        ByteArrayOutputStream line = new ByteArrayOutputStream();
        Frame frame = new Frame(Math.max(0, after), callback);
        boolean skipLf = false;
        int next;
        while ((next = in.read()) != -1) {
            if (Thread.currentThread().isInterrupted()) throw new InterruptedIOException("SSE read interrupted.");
            if (skipLf && next == '\n') {
                skipLf = false;
                continue;
            }
            skipLf = next == '\r';
            if (next == '\r' || next == '\n') {
                frame.line(line.toByteArray());
                line.reset();
            } else {
                if (line.size() >= MAX_LINE_BYTES) throw new LimitException("line");
                line.write(next);
            }
        }
        if (line.size() > 0) frame.line(line.toByteArray());
        frame.dispatch();
    }

    private static final class Frame {
        private final Callback callback;
        private final StringBuilder data = new StringBuilder();
        private long id;
        private String type = "";
        private boolean firstLine = true;
        private boolean hasData;
        private int bytes;

        Frame(long after, Callback callback) {
            id = after;
            this.callback = callback;
        }

        void line(byte[] raw) throws Exception {
            String line = new String(raw, StandardCharsets.UTF_8);
            if (firstLine) {
                firstLine = false;
                if (line.startsWith("\uFEFF")) line = line.substring(1);
            }
            if (line.isEmpty()) {
                dispatch();
                return;
            }
            // Bound the entire frame, including ignored fields/comments and repeated ids.
            if (raw.length + 1 > MAX_EVENT_BYTES - bytes) {
                throw new LimitException("event");
            }
            bytes += raw.length + 1;
            if (line.charAt(0) == ':') return; // Heartbeat, not an event.
            int colon = line.indexOf(':');
            String field = colon < 0 ? line : line.substring(0, colon);
            String value = colon < 0 ? "" : line.substring(colon + 1);
            if (value.startsWith(" ")) value = value.substring(1);
            switch (field) {
                case "data":
                    hasData = true;
                    data.append(value).append('\n');
                    break;
                case "event":
                    type = value;
                    break;
                case "id":
                    // Invalid/empty/negative/overflowing ids never erase the last cursor.
                    if (digits(value)) {
                        try { id = Long.parseLong(value); }
                        catch (NumberFormatException ignored) { /* Keep the previous id. */ }
                    }
                    break;
                default: break; // Includes retry; this parser does not reconnect.
            }
        }

        void dispatch() throws Exception {
            boolean deliver = hasData;
            String eventType = type.isEmpty() ? "message" : type;
            String payload = deliver ? data.substring(0, data.length() - 1) : "";
            // Event name and data are per-dispatch, unlike the persistent numeric id.
            type = "";
            data.setLength(0);
            hasData = false;
            bytes = 0;
            if (deliver) callback.event(id, eventType, payload);
        }

        private static boolean digits(String text) {
            if (text.isEmpty() || text.length() > 19) return false;
            for (int i = 0; i < text.length(); i++) {
                if (text.charAt(i) < '0' || text.charAt(i) > '9') return false;
            }
            return true;
        }
    }
}
