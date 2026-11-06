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


/** Independent native HTTPS calls. Credentials live only in this client's memory. */
final class ApiClient implements AutoCloseable {
    private static final int JSON_LIMIT = 12 * 1024 * 1024;
    private static final int BODY_LIMIT = 2 * 1024 * 1024;
    private final String origin;
    private final Object lock = new Object();
    private final Object refreshLock = new Object();
    private final Set<HttpURLConnection> active = new HashSet<>();
    private final Set<HttpURLConnection> streams = new HashSet<>();
    // All mutable session/lifecycle state is guarded by lock; never persisted.
    private String cookie;
    private String csrf;
    private boolean closed;

    interface Events {
        void event(long id, String type, String data) throws Exception;
    }

    static final class Failure extends IOException {
        /** Rejected HTTP status, or zero for a local/transport/response-format failure. */
        final int status;

        Failure(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    static ApiClient connect(String origin, String token) throws Exception {
        String secureOrigin = SecurityRules.origin(origin);
        String header = new NativeClient().login(secureOrigin, token);
        ApiClient client = new ApiClient(secureOrigin, header);
        try {
            client.refreshSession();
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

    JSONObject getObject(String path) throws IOException {
        return object(request("GET", path, null));
    }

    JSONArray getArray(String path) throws IOException {
        Object value = request("GET", path, null);
        // Go nil slices serialize as null, not []. Other mismatches are errors.
        if (value == JSONObject.NULL) return new JSONArray();
        if (value instanceof JSONArray) return (JSONArray) value;
        throw new Failure(0, "Expected a JSON array response.");
    }

    JSONObject send(String method, String path, JSONObject body) throws IOException {
        return object(request(method, path, body));
    }

    JSONObject refreshSession() throws IOException {
        synchronized (refreshLock) {
            JSONObject session = getObject("/api/session");
            Object next = session.opt("csrf");
            if (!Boolean.TRUE.equals(session.opt("remote")) || !(next instanceof String)
                    || !safeHeader((String) next)) {
                throw new Failure(0, "The server did not confirm an authenticated remote session.");
            }
            synchronized (lock) {
                checkOpenLocked();
                // Commit only after the entire successful response has been validated.
                csrf = (String) next;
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
        HttpURLConnection connection = open("GET", path, "text/event-stream", 40_000, after, cancelled);
        try {
            checkOpen();
            checkStatus(connection.getResponseCode());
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
            release(connection);
        }
    }
    /** Cancel only event streams when switching pages/backgrounding; keep the session. */
    void cancelStreams() {
        ArrayList<HttpURLConnection> pending;
        synchronized (lock) { pending = new ArrayList<>(streams); streams.clear(); }
        for (HttpURLConnection connection : pending) disconnect(connection);
    }

    @Override public void close() {
        ArrayList<HttpURLConnection> pending;
        synchronized (lock) {
            if (closed) return;
            closed = true;
            cookie = null;
            csrf = null;
            pending = new ArrayList<>(active);
        }
        // Never hold the lifecycle lock while disconnecting a blocked network call.
        for (HttpURLConnection connection : pending) disconnect(connection);
    }

    private Object request(String method, String path, JSONObject body) throws IOException {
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
            connection = open(method, path, "application/json", 15_000, 0);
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
            checkStatus(status);
            checkOpen();
            // A 204 has no representation, so no JSON Content-Type is expected.
            if (status == 204) return new JSONObject();
            requireType(connection, "application/json");
            if (connection.getContentLengthLong() > JSON_LIMIT) {
                throw new Failure(0, "The JSON response exceeds the 12 MiB limit.");
            }
            ByteArrayOutputStream result = new ByteArrayOutputStream();
            try (InputStream in = connection.getInputStream()) {
                byte[] buffer = new byte[8192];
                int count;
                while ((count = in.read(buffer)) != -1) {
                    checkOpen();
                    if (count > JSON_LIMIT - result.size()) {
                        throw new Failure(0, "The JSON response exceeds the 12 MiB limit.");
                    }
                    result.write(buffer, 0, count);
                }
            }
            checkOpen();
            try {
                JSONTokener parser = new JSONTokener(result.toString(StandardCharsets.UTF_8.name()));
                Object value = parser.nextValue();
                if (parser.nextClean() != 0 || !(value instanceof JSONObject
                        || value instanceof JSONArray || value == JSONObject.NULL)) {
                    throw new Failure(0, "The server returned an invalid JSON response.");
                }
                return value;
            } catch (JSONException invalid) {
                // JSON exceptions may contain the response body, so do not retain them.
                throw new Failure(0, "The server returned an invalid JSON response.");
            }
        } catch (IOException failure) {
            throw safeFailure(failure);
        } finally {
            if (bytes != null) Arrays.fill(bytes, (byte) 0);
            if (connection != null) release(connection);
        }
    }

    private HttpURLConnection open(String method, String path, String accept,
                                    int readTimeout, long after) throws IOException {
        return open(method, path, accept, readTimeout, after, () -> false);
    }

    private HttpURLConnection open(String method, String path, String accept,
                                    int readTimeout, long after, BooleanSupplier cancelled) throws IOException {
        String url = apiUrl(path);
        synchronized (lock) {
            checkOpenLocked();
            // Checked under the same lock as stream registration/cancelStreams: no late open on pause.
            if (cancelled.getAsBoolean()) throw new java.io.InterruptedIOException("Stream cancelled");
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
                connection.setRequestProperty("Accept-Encoding", "identity");
                connection.setRequestProperty("Cookie", cookie);
                if (!method.equals("GET")) connection.setRequestProperty("X-Botsteam-CSRF", csrf);
                if (after > 0) connection.setRequestProperty("Last-Event-ID", Long.toString(after));
                // Registration and the closed check are atomic with respect to close().
                active.add(connection);
                if (accept.equals("text/event-stream")) streams.add(connection);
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

    private Failure safeFailure(IOException failure) {
        if (failure instanceof Failure) return (Failure) failure;
        synchronized (lock) {
            if (closed) return new Failure(0, "The API client is closed.");
        }
        if (failure instanceof SocketTimeoutException) return new Failure(0, "The API request timed out.");
        return new Failure(0, "The HTTPS API connection failed.");
    }

    private void checkOpen() throws Failure {
        synchronized (lock) { checkOpenLocked(); }
    }

    private void checkOpenLocked() throws Failure {
        if (closed) throw new Failure(0, "The API client is closed.");
        if (Thread.currentThread().isInterrupted()) throw new Failure(0, "The API request was interrupted.");
    }

    private void release(HttpURLConnection connection) {
        try {
            disconnect(connection);
        } finally {
            synchronized (lock) { active.remove(connection); streams.remove(connection); }
        }
    }

    private static void disconnect(HttpURLConnection connection) {
        try { connection.disconnect(); }
        catch (RuntimeException ignored) { /* Still cancel/release the other calls. */ }
    }
}
