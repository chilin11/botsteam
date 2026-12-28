package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;
import org.json.JSONTokener;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.SocketTimeoutException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;
import java.util.function.BooleanSupplier;


/**
 * Independent native HTTPS calls. Credentials live only in this client's memory.
 *
 * Stability rules: successful GETs return their socket to the platform keep-alive pool (polling
 * no longer pays a TLS handshake per request); writes still use a fresh, never-retried exchange.
 * A 401 comes only from the server's authentication layer, before any handler runs, so the
 * request was not executed: the client signs in once more with the same device Token and repeats
 * it exactly once. A second 401 (device removed / Token reset) is reported to the caller.
 */
final class ApiClient implements AutoCloseable {
    private static final int JSON_LIMIT = JsonBody.LIMIT;
    private static final int BODY_LIMIT = 2 * 1024 * 1024;
    private static final int ERROR_LIMIT = 64 * 1024;
    private static final long UPLOAD_LIMIT = 100L * 1024 * 1024;
    private final String origin;
    private final Object lock = new Object();
    private final Object refreshLock = new Object();
    private final Set<HttpURLConnection> active = new HashSet<>();
    private final Set<HttpURLConnection> streams = new HashSet<>();
    private final Set<HttpURLConnection> transcripts = new HashSet<>();
    private static final BooleanSupplier NEVER = () -> false;
    /** The computer's clock, sampled from ordinary answers. */
    private final ApprovalTimer.Clock clock = new ApprovalTimer.Clock();
    // All mutable session/lifecycle state is guarded by lock; never persisted.
    private String cookie;
    private String csrf;
    /** Device Token for a silent re-login after the session cookie is rejected; null = never. */
    private String token;
    /** Bumped on every successful re-login so concurrent 401s sign in only once. */
    private int authGeneration;
    private int reauthentications;
    private boolean closed;
    /** What this computer said about version 1 sync; null when it said nothing or its routes turned out missing. */
    private MobileSyncProtocol.Host mobileSync;
    private boolean mobileSyncRefused;

    interface Events {
        void event(long id, String type, String data) throws Exception;
    }

    static final class Failure extends IOException {
        /** Rejected HTTP status, or zero for a local/transport/response-format failure. */
        final int status;
        /** Bounded JSON body of a 4xx/5xx answer (never 401/403), or empty. Not for logs. */
        final String body;
        /** The network failed (unreachable, reset, timeout) — retrying later may succeed. */
        final boolean transport;

        Failure(int status, String message) { this(status, message, ""); }

        Failure(int status, String message, String body) { this(status, message, body, false); }

        Failure(int status, String message, String body, boolean transport) {
            super(message);
            this.status = status;
            this.body = body == null ? "" : body;
            this.transport = transport;
        }
    }

    static ApiClient connect(String origin, String token) throws Exception {
        String secureOrigin = SecurityRules.origin(origin);
        String header = new NativeClient().login(secureOrigin, token);
        ApiClient client = new ApiClient(secureOrigin, header);
        try {
            // Freshly signed in: a 401 here is a real rejection, not an expired session.
            client.loadSession();
            synchronized (client.lock) { client.token = token; }
            return client;
        } catch (Exception failure) {
            client.close();
            throw failure;
        }
    }

    ApiClient(String origin, String cookieHeader) {
        this.origin = SecurityRules.origin(origin);
        if (!SecurityRules.validSessionCookie(cookieHeader, !SecurityRules.isLan(this.origin))) {
            throw new IllegalArgumentException("A secure remote session cookie is required.");
        }
        // Only NAME=VALUE belongs in Cookie; Set-Cookie attributes must never be sent.
        cookie = cookieHeader.substring(0, cookieHeader.indexOf(';'));
    }

    String origin() { return origin; }

    MobileSyncProtocol.Host mobileSync() { synchronized (lock) { return mobileSyncRefused ? null : mobileSync; } }
    /** The advertised routes are not there: older API for the rest of this sign-in. */
    void refuseMobileSync() { synchronized (lock) { mobileSyncRefused = true; } }

    /** Silent re-logins performed by this client (diagnostics only). */
    int reauthentications() { synchronized (lock) { return reauthentications; } }

    private interface Exchange<T> { T run() throws IOException; }

    private int generation() { synchronized (lock) { return authGeneration; } }

    /** Runs one exchange; after an authentication-layer 401, signs in again and repeats it once. */
    private <T> T authorized(Exchange<T> exchange) throws IOException {
        int seen = generation();
        try {
            return exchange.run();
        } catch (Failure failure) {
            if (failure.status != 401 || !reauthenticate(seen)) throw failure;
            return exchange.run();
        }
    }

    /**
     * Signs in again with the remembered device Token. Concurrent callers that saw the same
     * rejected session share one login. Returns false when there is nothing to retry with or the
     * Token itself is rejected (the caller then reports its original 401).
     */
    private boolean reauthenticate(int seen) throws IOException {
        synchronized (refreshLock) {
            String secret;
            synchronized (lock) {
                checkOpenLocked();
                if (authGeneration != seen) return true; // another call already signed in again
                if (token == null) return false;
                secret = token;
            }
            String header;
            try {
                header = new NativeClient().login(origin, secret);
            } catch (NativeClient.Failure rejected) {
                if (rejected.status == 401) return false;
                throw new Failure(rejected.status, rejected.status > 0 ? "Sign-in rejected (HTTP " + rejected.status + ")."
                        : "The server did not confirm an authenticated remote session.");
            } catch (IOException transport) {
                throw safeFailure(transport);
            } catch (Exception invalid) {
                throw new Failure(0, "The server did not confirm an authenticated remote session.");
            }
            if (!SecurityRules.validSessionCookie(header, !SecurityRules.isLan(origin))) {
                throw new Failure(0, "The server returned an unsafe session cookie.");
            }
            synchronized (lock) {
                checkOpenLocked();
                cookie = header.substring(0, header.indexOf(';'));
                csrf = null; // belongs to the old session; reloaded below
                authGeneration++;
                reauthentications++;
            }
            loadSession();
            return true;
        }
    }

    JSONObject getObject(String path) throws IOException {
        return object(request("GET", path, null));
    }

    /** A read the computer itself waits for (a GitHub lookup). */
    JSONObject getObject(String path, int readTimeoutMillis) throws IOException {
        return object(request("GET", path, null, readTimeoutMillis));
    }

    JSONArray getArray(String path) throws IOException {
        Object value = request("GET", path, null);
        // Go nil slices serialize as null, not []. Other mismatches are errors.
        if (value == JSONObject.NULL) return new JSONArray();
        if (value instanceof JSONArray) return (JSONArray) value;
        throw new Failure(0, "Expected a JSON array response.");
    }

    /** A GET whose answer may be an object or an array (e.g. a bounded task page vs. an older full list). */
    Object get(String path) throws IOException {
        Object value = request("GET", path, null);
        return value == JSONObject.NULL ? new JSONArray() : value;
    }

    /** {@link #get} for one chat's history; cancelTranscripts() drops it when another chat opens. */
    Object transcript(String path, BooleanSupplier cancelled) throws IOException {
        Object value = authorized(() -> requestOnce("GET", path, null, 15_000, cancelled));
        return value == JSONObject.NULL ? new JSONArray() : value;
    }

    /** This phone's best estimate of the computer's current time. */
    long serverNow() { return System.currentTimeMillis() + clock.offset(); }

    JSONObject send(String method, String path, JSONObject body) throws IOException {
        return object(request(method, path, body));
    }

    /** A write the server may hold open (e.g. an SSH reconnect attempt); timeout bounded to 2 minutes. */
    JSONObject send(String method, String path, JSONObject body, int readTimeoutMillis) throws IOException {
        return object(request(method, path, body, Math.max(15_000, Math.min(120_000, readTimeoutMillis))));
    }

    /** Opens the upload body afresh; a re-login after 401 reads it again from the start. */
    interface UploadSource { java.io.InputStream open() throws IOException; }

    /** One raw application/octet-stream upload (attachments ≤ 100 MiB), streamed, never held in memory.
     *  size ≤ 0 means unknown (chunked). Exactly one write per session; never retried otherwise. */
    JSONObject upload(String path, UploadSource source, long size) throws IOException {
        if (source == null || size > UPLOAD_LIMIT) throw new Failure(0, "The upload must be 1 byte to 100 MiB.");
        ensureCsrf();
        return authorized(() -> uploadOnce(path, source, size));
    }

    private JSONObject uploadOnce(String path, UploadSource source, long size) throws IOException {
        HttpURLConnection connection = null;
        try {
            checkOpen();
            connection = open("POST", path, "application/json", 300_000, 0);
            connection.setRequestProperty("Content-Type", "application/octet-stream");
            connection.setDoOutput(true);
            if (size > 0) connection.setFixedLengthStreamingMode(size); else connection.setChunkedStreamingMode(64 * 1024);
            try (java.io.InputStream in = source.open(); OutputStream out = connection.getOutputStream()) {
                if (in == null) throw new Failure(0, "The file could not be read.");
                byte[] buffer = new byte[64 * 1024]; long total = 0; int count;
                while ((count = in.read(buffer)) != -1) {
                    checkOpen(); total += count;
                    if (total > UPLOAD_LIMIT || size > 0 && total > size) throw new Failure(0, "The upload must be 1 byte to 100 MiB.");
                    out.write(buffer, 0, count);
                }
                if (total == 0 || size > 0 && total != size) throw new Failure(0, "The file changed while uploading; not retried.");
            }
            checkOpen();
            int status = connection.getResponseCode();
            if (status >= 400 && status != 401 && status != 403) throw new Failure(status, "The upload failed (HTTP " + status + ").", errorBody(connection));
            checkStatus(status);
            requireType(connection, "application/json");
            return object(parse(readAll(connection.getInputStream(), JSON_LIMIT)));
        } catch (IOException failure) {
            throw safeFailure(failure);
        } finally {
            if (connection != null) release(connection, false);
        }
    }

    interface Progress { void bytes(long done, long total); }

    /**
     * Streams a GET body into out (a file download). A short body (fewer bytes than the declared
     * length) or any status other than 200 fails, so a partial file is never reported complete.
     */
    long download(String path, OutputStream out, long limit, Progress progress) throws IOException {
        // A 401 is answered before any byte is written, so repeating after a re-login is safe.
        return authorized(() -> downloadOnce(path, out, limit, progress));
    }

    private long downloadOnce(String path, OutputStream out, long limit, Progress progress) throws IOException {
        HttpURLConnection connection = null;
        try {
            checkOpen();
            connection = open("GET", path, "*/*", 60_000, 0);
            int status = connection.getResponseCode();
            if (status >= 400 && status != 401 && status != 403) throw new Failure(status, "The download failed (HTTP " + status + ").", errorBody(connection));
            checkStatus(status);
            if (status != 200) throw new Failure(status, "Unexpected download response (HTTP " + status + ").");
            long total = connection.getContentLengthLong();
            if (total > limit) throw new Failure(0, "The file exceeds the download limit.");
            long done = 0;
            try (InputStream in = connection.getInputStream()) {
                byte[] buffer = new byte[64 * 1024];
                int count;
                while ((count = in.read(buffer)) != -1) {
                    checkOpen();
                    done += count;
                    if (done > limit) throw new Failure(0, "The file exceeds the download limit.");
                    out.write(buffer, 0, count);
                    if (progress != null) progress.bytes(done, total);
                }
            }
            if (total >= 0 && done != total) throw new Failure(0, "The download ended early; the file is incomplete.");
            return done;
        } catch (IOException failure) {
            throw safeFailure(failure);
        } finally {
            if (connection != null) release(connection, false);
        }
    }

    /** Small binary GET kept in memory (image preview); bounded. */
    byte[] bytes(String path, int limit) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        download(path, out, limit, null);
        return out.toByteArray();
    }

    private byte[] readAll(InputStream stream, int limit) throws IOException {
        ByteArrayOutputStream result = new ByteArrayOutputStream();
        try (InputStream in = stream) {
            byte[] buffer = new byte[8192];
            int count;
            while ((count = in.read(buffer)) != -1) {
                checkOpen();
                if (count > limit - result.size()) throw new Failure(0, "The JSON response exceeds the 12 MiB limit.");
                result.write(buffer, 0, count);
            }
        }
        return result.toByteArray();
    }

    private static Object parse(byte[] bytes) throws Failure {
        try {
            JSONTokener parser = new JSONTokener(new String(bytes, StandardCharsets.UTF_8));
            Object value = parser.nextValue();
            if (parser.nextClean() != 0) throw new Failure(0, "The server returned an invalid JSON response.");
            return value;
        } catch (JSONException invalid) {
            throw new Failure(0, "The server returned an invalid JSON response.");
        }
    }

    JSONObject refreshSession() throws IOException {
        synchronized (refreshLock) {
            return authorized(this::loadSession);
        }
    }

    /** GET /api/session without re-login; commits the CSRF only after full validation. */
    private JSONObject loadSession() throws IOException {
        synchronized (refreshLock) {
            JSONObject session = object(requestOnce("GET", "/api/session", null, 15_000));
            Object next = session.opt("csrf");
            if (!Boolean.TRUE.equals(session.opt("remote")) || !(next instanceof String)
                    || !safeHeader((String) next)) {
                throw new Failure(0, "The server did not confirm an authenticated remote session.");
            }
            synchronized (lock) {
                checkOpenLocked();
                // Commit only after the entire successful response has been validated.
                csrf = (String) next; mobileSync = MobileSyncProtocol.Host.of(session);
            }
            return session;
        }
    }

    /** Blocking, single connection; reconnection/replay policy belongs to the caller. */
    void stream(String path, long after, Events listener) throws Exception {
        stream(path, after, listener, () -> false);
    }

    void stream(String path, long after, Events listener, BooleanSupplier cancelled) throws Exception {
        if (listener == null) throw new IllegalArgumentException("An event listener is required.");
        int seen = generation();
        try {
            streamOnce(path, after, listener, cancelled);
        } catch (Failure failure) {
            // The 401 arrives before any event is read; listener failures are never Failure(401).
            if (failure.status != 401 || cancelled.getAsBoolean() || !reauthenticate(seen)) throw failure;
            streamOnce(path, after, listener, cancelled);
        }
    }

    private void streamOnce(String path, long after, Events listener, BooleanSupplier cancelled) throws Exception {
        HttpURLConnection connection = open("GET", path, "text/event-stream", 40_000, after, cancelled);
        try {
            checkOpen();
            int status = connection.getResponseCode();
            if (status >= 400 && status != 401 && status != 403) throw new Failure(status, "The event stream was refused (HTTP " + status + ").", errorBody(connection));
            checkStatus(status);
            checkOpen();
            requireType(connection, "text/event-stream");
            try (InputStream in = connection.getInputStream()) {
                SseReader.read(in, Math.max(0, after), (id, type, data) -> {
                    checkOpen();
                    listener.event(id, type, data);
                });
            }
            checkOpen();
        } catch (SseReader.LimitException failure) {
            throw failure;
        } catch (IOException failure) {
            throw safeFailure(failure);
        } finally {
            release(connection, false);
        }
    }
    /** Cancel only event streams when switching pages/backgrounding; keep the session. */
    void cancelStreams() {
        ArrayList<HttpURLConnection> pending;
        synchronized (lock) { pending = new ArrayList<>(streams); streams.clear(); }
        for (HttpURLConnection connection : pending) disconnect(connection);
    }

    void cancelTranscripts() {
        ArrayList<HttpURLConnection> pending;
        synchronized (lock) { pending = new ArrayList<>(transcripts); transcripts.clear(); }
        for (HttpURLConnection connection : pending) disconnect(connection);
    }

    @Override public void close() {
        ArrayList<HttpURLConnection> pending;
        synchronized (lock) {
            if (closed) return;
            closed = true;
            cookie = null;
            csrf = null;
            token = null;
            pending = new ArrayList<>(active);
        }
        // Never hold the lifecycle lock while disconnecting a blocked network call.
        for (HttpURLConnection connection : pending) disconnect(connection);
    }

    private Object request(String method, String path, JSONObject body) throws IOException {
        return request(method, path, body, 15_000);
    }

    private Object request(String method, String path, JSONObject body, int readTimeout) throws IOException {
        if (method != null && !method.equalsIgnoreCase("GET")) ensureCsrf();
        return authorized(() -> requestOnce(method, path, body, readTimeout));
    }

    /** A write needs the session's CSRF; reload it if a re-login could not finish reading it. */
    private void ensureCsrf() throws IOException {
        boolean missing;
        synchronized (lock) { checkOpenLocked(); missing = csrf == null; }
        if (missing) refreshSession();
    }

    private Object requestOnce(String method, String path, JSONObject body, int readTimeout) throws IOException {
        return requestOnce(method, path, body, readTimeout, NEVER);
    }

    private Object requestOnce(String method, String path, JSONObject body, int readTimeout, BooleanSupplier cancelled) throws IOException {
        if (method == null) throw new Failure(0, "An HTTP method is required.");
        method = method.toUpperCase(Locale.ROOT);
        switch (method) {
            case "GET": case "POST": case "PUT": case "PATCH": case "DELETE": break;
            default: throw new Failure(0, "Unsupported API request method.");
        }
        if (method.equals("GET") && body != null) {
            throw new Failure(0, "GET requests cannot contain a request body.");
        }
        byte[] bytes = null;
        HttpURLConnection connection = null;
        boolean reusable = false;
        try {
            checkOpen();
            if (body != null) {
                String json = body.toString();
                if (json == null || json.length() > BODY_LIMIT) {
                    throw new Failure(0, "The JSON request exceeds the 2 MiB limit.");
                }
                bytes = json.getBytes(StandardCharsets.UTF_8);
                if (bytes.length > BODY_LIMIT) {
                    throw new Failure(0, "The JSON request exceeds the 2 MiB limit.");
                }
            }
            long sent = System.currentTimeMillis();
            connection = open(method, path, "application/json", readTimeout, 0, cancelled);
            if (bytes != null) {
                connection.setRequestProperty("Content-Type", "application/json; charset=utf-8");
                connection.setDoOutput(true);
                connection.setFixedLengthStreamingMode(bytes.length);
                checkOpen();
                try (OutputStream out = connection.getOutputStream()) {
                    checkOpen();
                    out.write(bytes);
                }
            }
            checkOpen();
            int status = connection.getResponseCode();
            clock.sample(connection.getHeaderFieldDate("Date", 0), sent, System.currentTimeMillis());
            if (status >= 400 && status != 401 && status != 403) {
                throw new Failure(status, "The API request failed (HTTP " + status + ").", errorBody(connection));
            }
            checkStatus(status);
            checkOpen();
            // A 204 has no representation, so no JSON Content-Type is expected.
            if (status == 204) return new JSONObject();
            requireType(connection, "application/json");
            if (connection.getContentLengthLong() > JSON_LIMIT) {
                throw new Failure(0, "The JSON response exceeds the 12 MiB limit.");
            }
            byte[] result = JsonBody.read(connection.getInputStream(), encodings(connection), JSON_LIMIT, this::checkOpen);
            checkOpen();
            try {
                JSONTokener parser = new JSONTokener(new String(result, StandardCharsets.UTF_8));
                Object value = parser.nextValue();
                if (parser.nextClean() != 0 || !(value instanceof JSONObject
                        || value instanceof JSONArray || value == JSONObject.NULL)) {
                    throw new Failure(0, "The server returned an invalid JSON response.");
                }
                // Fully read and closed: a GET may hand its socket back to the keep-alive pool.
                reusable = method.equals("GET");
                return value;
            } catch (JSONException invalid) {
                // JSON exceptions may contain the response body, so do not retain them.
                throw new Failure(0, "The server returned an invalid JSON response.");
            }
        } catch (IOException failure) {
            throw safeFailure(failure);
        } finally {
            if (bytes != null) Arrays.fill(bytes, (byte) 0);
            if (connection != null) release(connection, reusable);
        }
    }

    private HttpURLConnection open(String method, String path, String accept,
                                    int readTimeout, long after) throws IOException {
        return open(method, path, accept, readTimeout, after, NEVER);
    }

    private HttpURLConnection open(String method, String path, String accept,
                                    int readTimeout, long after, BooleanSupplier cancelled) throws IOException {
        String url = apiUrl(path);
        synchronized (lock) {
            checkOpenLocked();
            // Checked under the same lock as stream registration/cancelStreams: no late open on pause.
            if (cancelled.getAsBoolean()) throw new java.io.InterruptedIOException("Read cancelled");
            if (!method.equals("GET") && csrf == null) {
                throw new Failure(0, "Refresh the session before sending a write request.");
            }
            HttpURLConnection connection = (HttpURLConnection) new URL(url).openConnection();
            try {
                // Keep platform certificate and hostname verification unchanged.
                connection.setInstanceFollowRedirects(false);
                connection.setConnectTimeout(10_000);
                connection.setReadTimeout(readTimeout);
                connection.setUseCaches(false);
                connection.setRequestMethod(method);
                connection.setRequestProperty("Accept", accept);
                connection.setRequestProperty("Accept-Encoding", accept.equals("application/json") && JsonBody.compressible(method, path) ? "gzip" : "identity");
                connection.setRequestProperty("Cookie", cookie);
                if (!method.equals("GET")) connection.setRequestProperty("X-Botsteam-CSRF", csrf);
                if (after > 0) connection.setRequestProperty("Last-Event-ID", Long.toString(after));
                // Registration and the closed check are atomic with respect to close().
                active.add(connection);
                if (accept.equals("text/event-stream")) streams.add(connection);
                else if (cancelled != NEVER) transcripts.add(connection);
                return connection;
            } catch (IOException | RuntimeException failure) {
                disconnect(connection);
                throw failure;
            }
        }
    }

    private String apiUrl(String path) throws Failure {
        try {
            if (path == null || !path.startsWith("/api/") || unsafePathText(path)) {
                throw new URISyntaxException("", "Invalid API path");
            }
            URI relative = new URI(path);
            if (relative.isAbsolute() || relative.getRawAuthority() != null
                    || relative.getRawFragment() != null || unsafePathText(relative.getPath())
                    || unsafePathText(relative.getQuery())) {
                throw new URISyntaxException("", "Invalid API path");
            }
            for (String part : relative.getPath().split("/")) {
                if (part.equals(".") || part.equals("..")) {
                    throw new URISyntaxException("", "Invalid API path");
                }
            }
            String url = origin + path;
            if (!SecurityRules.sameOrigin(origin, url)) {
                throw new URISyntaxException("", "Invalid API origin");
            }
            return url;
        } catch (URISyntaxException invalid) {
            throw new Failure(0, "Only same-origin /api/ paths without fragments are allowed.");
        }
    }

    private static boolean unsafePathText(String text) {
        if (text == null) return false;
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            if (Character.isISOControl(c) || c == '\\') return true;
        }
        return false;
    }

    private static boolean safeHeader(String value) {
        if (value.isEmpty() || value.length() > 8192) return false;
        for (int i = 0; i < value.length(); i++) {
            if (value.charAt(i) <= 32 || value.charAt(i) >= 127) return false;
        }
        return true;
    }

    private static java.util.List<String> encodings(HttpURLConnection connection) {
        java.util.List<String> out = new ArrayList<>();
        for (java.util.Map.Entry<String, java.util.List<String>> header : connection.getHeaderFields().entrySet())
            if ("Content-Encoding".equalsIgnoreCase(header.getKey())) out.addAll(header.getValue());
        return out;
    }

    private static JSONObject object(Object value) throws Failure {
        if (value instanceof JSONObject) return (JSONObject) value;
        throw new Failure(0, "Expected a JSON object response.");
    }

    private static void requireType(HttpURLConnection connection, String expected) throws Failure {
        String type = connection.getContentType();
        if (type == null || !type.split(";", 2)[0].trim().equalsIgnoreCase(expected)) {
            throw new Failure(0, "The server returned an unexpected response content type.");
        }
    }

    private static void checkStatus(int status) throws Failure {
        if (status >= 200 && status < 300) return;
        if (status == 401) throw new Failure(status, "Session expired or rejected (HTTP 401). Reconnect.");
        if (status == 403) throw new Failure(status, "Remote access or CSRF validation denied (HTTP 403).");
        if (status >= 300 && status < 400) {
            throw new Failure(status, "Redirects are not allowed (HTTP " + status + ").");
        }
        throw new Failure(status, "The API request failed (HTTP " + status + ").");
    }

    /**
     * Bounded JSON body of a rejected (4xx/5xx) answer, so a caller can read a structured outcome
     * such as an SSH reconnect decision. Never read for 401/403/redirects; empty when absent,
     * oversized or not JSON. It is response data only and is never placed in the message.
     */
    private String errorBody(HttpURLConnection connection) {
        try {
            String type = connection.getContentType();
            if (type == null || !type.split(";", 2)[0].trim().equalsIgnoreCase("application/json")) return "";
            if (connection.getContentLengthLong() > ERROR_LIMIT) return "";
            InputStream in = connection.getErrorStream();
            if (in == null) return "";
            return new String(JsonBody.read(in, encodings(connection), ERROR_LIMIT, this::checkOpen), StandardCharsets.UTF_8);
        } catch (IOException | RuntimeException unreadable) {
            return "";
        }
    }

    private Failure safeFailure(IOException failure) {
        if (failure instanceof Failure) return (Failure) failure;
        synchronized (lock) {
            if (closed) return new Failure(0, "The API client is closed.");
        }
        // A certificate/hostname rejection is permanent; resets, refusals and timeouts are not.
        boolean certificate = failure instanceof javax.net.ssl.SSLHandshakeException
                || failure instanceof javax.net.ssl.SSLPeerUnverifiedException;
        if (failure instanceof SocketTimeoutException) return new Failure(0, "The API request timed out.", "", true);
        return new Failure(0, certificate ? "HTTPS certificate verification failed." : "The HTTPS API connection failed.", "", !certificate);
    }

    private void checkOpen() throws Failure {
        synchronized (lock) { checkOpenLocked(); }
    }

    private void checkOpenLocked() throws Failure {
        if (closed) throw new Failure(0, "The API client is closed.");
        if (Thread.currentThread().isInterrupted()) throw new Failure(0, "The API request was interrupted.");
    }

    /** Disconnects unless a fully consumed GET may return its socket to the keep-alive pool. */
    private void release(HttpURLConnection connection, boolean reuse) {
        try {
            if (!reuse) disconnect(connection);
        } finally {
            synchronized (lock) { active.remove(connection); streams.remove(connection); transcripts.remove(connection); }
        }
    }

    private static void disconnect(HttpURLConnection connection) {
        try { connection.disconnect(); }
        catch (RuntimeException ignored) { /* Still cancel/release the other calls. */ }
    }
}
