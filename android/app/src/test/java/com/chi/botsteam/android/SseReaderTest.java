package com.chi.botsteam.android;

import org.junit.Test;

import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

import static org.junit.Assert.*;

public class SseReaderTest {
    @Test public void framesHeartbeatMultilineUtf8AndTrailingData() throws Exception {
        List<String> events = read("\uFEFF: heartbeat\r\n\r\nid: 42\r\nevent: delta\r\n"
                + "data: 你好\r\ndata:  second\r\nretry: 1500\r\n\r\n"
                + ": heartbeat\n\ndata: final");
        assertEquals(List.of("42|delta|你好\n second", "42|message|final"), events);
    }

    @Test public void resetsEventNamesEvenWithoutDataAndSupportsBareCr() throws Exception {
        assertEquals(List.of("0|message|a", "0|message|b"),
                read("event: stale\r\rdata:a\r\revent:\rdata:b\r\r"));
    }

    @Test public void invalidNumericIdsKeepPreviousCursor() throws Exception {
        List<String> events = new ArrayList<>();
        String source = "id: nope\ndata: a\n\nid: 9\ndata: b\n\n"
                + "id:\ndata: c\n\nid: -1\ndata: d\n\n"
                + "id: 9223372036854775808\ndata: e\n\nid: 1\u0000\ndata: f";
        SseReader.read(input(source), 7, (id, type, data) -> events.add(id + ":" + data));
        assertEquals(List.of("7:a", "9:b", "9:c", "9:d", "9:e", "9:f"), events);
    }

    @Test public void dispatchesEmptyDataButNotCommentsOrMetadata() throws Exception {
        assertEquals(List.of("2|message|"), read(": ping\n\nid: 2\n\nevent: ignored\n\ndata:\n\n"));
        assertTrue(read(": ping\n\nid: 2\n\nevent: ignored").isEmpty());
    }

    @Test public void rejectsOversizedUnterminatedLine() throws Exception {
        assertLimit("data: " + "x".repeat(SseReader.MAX_LINE_BYTES), "line");
        // The limit is in UTF-8 bytes, not UTF-16 characters.
        assertLimit("data: " + "你".repeat(SseReader.MAX_LINE_BYTES / 3), "line");
    }

    @Test public void boundsWholeMultilineEventAndResetsLimitOnDispatch() throws Exception {
        String line = "data: " + "x".repeat(1024) + "\n";
        assertLimit(line.repeat(SseReader.MAX_EVENT_BYTES / 1024 + 1), "event");
        assertEquals(2, read(line.repeat(600) + "\n" + line.repeat(600) + "\n").size());
    }

    @Test public void propagatesCallbackFailureAndLeavesStreamCallerOwned() throws Exception {
        boolean[] closed = {false};
        ByteArrayInputStream in = new ByteArrayInputStream("data: x\n\n".getBytes(StandardCharsets.UTF_8)) {
            @Override public void close() { closed[0] = true; }
        };
        Exception sentinel = new Exception("stop");
        try {
            SseReader.read(in, (id, type, data) -> { throw sentinel; });
            fail("Expected callback failure");
        } catch (Exception expected) {
            assertSame(sentinel, expected);
        }
        assertFalse(closed[0]);
    }

    private static List<String> read(String source) throws Exception {
        List<String> events = new ArrayList<>();
        SseReader.read(input(source), (id, type, data) -> events.add(id + "|" + type + "|" + data));
        return events;
    }

    private static ByteArrayInputStream input(String source) {
        return new ByteArrayInputStream(source.getBytes(StandardCharsets.UTF_8));
    }

    private static void assertLimit(String source, String kind) throws Exception {
        try {
            read(source);
            fail("Expected bounded " + kind);
        } catch (SseReader.LimitException expected) {
            assertTrue(expected.getMessage().contains(kind));
            assertFalse(expected.getMessage().contains("xxx"));
        }
    }
}
