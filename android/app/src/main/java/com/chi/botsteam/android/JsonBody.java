package com.chi.botsteam.android;

import java.io.ByteArrayOutputStream;
import java.io.FilterInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.util.List;
import java.util.zip.GZIPInputStream;
import java.util.zip.ZipException;

/**
 * Body of one JSON answer. Compression is asked for only where the computer offers it and undone
 * here, so both the bytes received and the text they expand to stay under the same hard limit.
 */
final class JsonBody {
    static final int LIMIT = 12 * 1024 * 1024;
    /** Called between reads: the client was closed or the thread stopped. */
    interface Check { void run() throws IOException; }
    private JsonBody() {}

    /** The JSON reads the computer may compress (internal/api/json_encoding.go). Everything else stays identity. */
    static boolean compressible(String method, String path) {
        if (!"GET".equals(method)) return false;
        int query = path.indexOf('?');
        switch (query < 0 ? path : path.substring(0, query)) {
            case "/api/mobile/sync": case "/api/mobile/thinking": case "/api/tasks": case "/api/projects":
            case "/api/conversations": case "/api/conversations/recent": return true;
            default: return false;
        }
    }

    /** One gzip layer or none; anything else (br, "gzip, gzip", two headers) is refused rather than guessed. */
    private static boolean gzip(List<String> encodings) throws IOException {
        if (encodings == null || encodings.isEmpty()) return false;
        String value = encodings.size() == 1 && encodings.get(0) != null ? encodings.get(0).trim() : "?";
        if (value.isEmpty() || value.equalsIgnoreCase("identity")) return false;
        if (value.equalsIgnoreCase("gzip")) return true;
        throw new ApiClient.Failure(0, "The server used an unsupported content encoding.");
    }

    static byte[] read(InputStream raw, List<String> encodings, int limit, Check check) throws IOException {
        boolean gzip = gzip(encodings);
        Counted received = new Counted(raw, limit);
        try (InputStream in = gzip ? new GZIPInputStream(received, 8192) : received) {
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            byte[] buffer = new byte[8192]; int count;
            while ((count = in.read(buffer)) != -1) {
                check.run();
                if (count > limit - out.size()) throw tooLarge();
                out.write(buffer, 0, count);
            }
            return out.toByteArray();
        } catch (ZipException damaged) { throw new ApiClient.Failure(0, "The server sent a damaged compressed response."); }
    }
    static ApiClient.Failure tooLarge() { return new ApiClient.Failure(0, "The JSON response exceeds the 12 MiB limit."); }

    private static final class Counted extends FilterInputStream {
        private long left;
        Counted(InputStream in, long limit) { super(in); left = limit; }
        private int took(int count) throws IOException { if (count > 0 && (left -= count) < 0) throw tooLarge(); return count; }
        @Override public int read() throws IOException { int value = super.read(); if (value >= 0) took(1); return value; }
        @Override public int read(byte[] target, int offset, int length) throws IOException { return took(super.read(target, offset, length)); }
    }
}
