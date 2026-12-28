package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.junit.Test;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Random;
import java.util.zip.GZIPOutputStream;

public final class JsonBodyTest {
    static byte[] gzip(byte[] plain) throws IOException { ByteArrayOutputStream out = new ByteArrayOutputStream(); try (GZIPOutputStream zip = new GZIPOutputStream(out)) { zip.write(plain); } return out.toByteArray(); }
    private static byte[] read(byte[] body, List<String> encoding, int limit) throws IOException { return JsonBody.read(new ByteArrayInputStream(body), encoding, limit, () -> {}); }
    private static ApiClient.Failure refused(byte[] body, List<String> encoding, int limit) { return assertThrows(ApiClient.Failure.class, () -> read(body, encoding, limit)); }
    private static final byte[] JSON = "{\"a\":1}".getBytes(StandardCharsets.UTF_8);

    @Test public void readsPlainAndOneGzipLayer() throws Exception {
        for (List<String> plain : Arrays.asList(null, Collections.<String>emptyList(), Collections.singletonList("identity"))) assertArrayEquals(JSON, read(JSON, plain, 100));
        assertArrayEquals(JSON, read(gzip(JSON), Collections.singletonList("GZIP"), 100));
    }
    @Test public void refusesOtherAndLayeredEncodings() throws Exception {
        for (String encoding : new String[]{"br", "deflate", "gzip, gzip", "gzip, identity", "zstd"}) refused(gzip(JSON), Collections.singletonList(encoding), 100);
        refused(gzip(JSON), Arrays.asList("gzip", "gzip"), 100);
    }
    @Test public void damagedAndTruncatedBodiesAreNeverUsed() throws Exception {
        refused(JSON, Collections.singletonList("gzip"), 100);
        byte[] whole = gzip(JSON), broken = whole.clone(); broken[broken.length - 6] ^= 1; refused(broken, Collections.singletonList("gzip"), 100);
        assertThrows(EOFException.class, () -> read(Arrays.copyOf(whole, whole.length - 4), Collections.singletonList("gzip"), 100));
    }
    @Test public void bothSidesOfTheCompressionAreBounded() throws Exception {
        assertEquals(12 * 1024 * 1024, JsonBody.LIMIT);
        byte[] zeros = new byte[JsonBody.LIMIT]; assertEquals(JsonBody.LIMIT, read(gzip(zeros), Collections.singletonList("gzip"), JsonBody.LIMIT).length);
        assertTrue(refused(gzip(new byte[JsonBody.LIMIT + 1]), Collections.singletonList("gzip"), JsonBody.LIMIT).getMessage().contains("12 MiB"));
        assertTrue(refused(new byte[JsonBody.LIMIT + 1], null, JsonBody.LIMIT).getMessage().contains("12 MiB"));
        byte[] noise = new byte[64 << 10]; new Random(1).nextBytes(noise);
        assertTrue("incompressible input over the limit", gzip(noise).length > noise.length); refused(gzip(noise), Collections.singletonList("gzip"), noise.length);
    }
    @Test public void stopsWhenTheClientCloses() {
        InputStream endless = new InputStream() { @Override public int read() { return ' '; } };
        int[] reads = {0}; assertThrows(IOException.class, () -> JsonBody.read(endless, null, JsonBody.LIMIT, () -> { if (++reads[0] == 3) throw new IOException("closed"); })); assertEquals(3, reads[0]);
    }
    @Test public void onlyListedJsonReadsAskForCompression() {
        for (String path : new String[]{"/api/mobile/sync?v=1", "/api/mobile/thinking?v=1", "/api/tasks?project_id=p", "/api/projects", "/api/conversations?x=1", "/api/conversations/recent"}) assertTrue(path, JsonBody.compressible("GET", path));
        for (String path : new String[]{"/api/session", "/api/mobile/events?v=1", "/api/events", "/api/files/download?path=a", "/api/tasks/t/images/image_1", "/api/attachments/a", "/api/remote-access/login"}) assertFalse(path, JsonBody.compressible("GET", path));
        assertFalse(JsonBody.compressible("POST", "/api/tasks"));
    }
}
