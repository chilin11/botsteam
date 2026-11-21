package com.chi.botsteam.android;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InterruptedIOException;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;


/** One cancellable native operation: HTTPS (platform TLS/hostname verification unchanged) or opt-in LAN HTTP. */
final class NativeClient {
    private static final int LOGIN_LIMIT = 64 * 1024;
    private static final long DOWNLOAD_LIMIT = 256L * 1024 * 1024;
    private volatile HttpURLConnection active;
    private volatile boolean cancelled;

    static final class Failure extends IOException {
        /** Rejected HTTP status, or zero for a response-format/local failure. */
        final int status;
        Failure(String message) { this(0, message); }
        Failure(int status, String message) { super(message); this.status = status; }
    }

    /** A pairing request the server answered with an error status (wrong/expired code, limit, rate). */
    static final class PairRejected extends IOException {
        final int status;
        PairRejected(int status) { super("Pairing rejected (HTTP " + status + ")."); this.status = status; }
    }

    /**
     * Redeems a one-time pairing code for this phone's own device Token. Never
     * retried: a lost response leaves at most an unused device the user can
     * remove on the computer.
     */
    String pair(String origin, String credential, String deviceName) throws Exception {
        HttpURLConnection connection = open(SecurityRules.origin(origin) + "/api/remote-access/pair");
        byte[] body = new JSONObject().put("credential", credential).put("device_name", deviceName).toString().getBytes(StandardCharsets.UTF_8);
        long deadline = System.nanoTime() + 30_000_000_000L;
        ScheduledExecutorService watchdog = watchdog(30);
        try {
            connection.setRequestMethod("POST");
            connection.setRequestProperty("Content-Type", "application/json");
            connection.setRequestProperty("Accept", "application/json");
            connection.setDoOutput(true);
            connection.setFixedLengthStreamingMode(body.length);
            try (OutputStream out = connection.getOutputStream()) { out.write(body); }
            int status = connection.getResponseCode();
            if (status >= 300 && status < 400) throw new Failure("Redirects are not allowed. Use the final HTTPS server origin.");
            if (status != 200) throw new PairRejected(status);
            String type = connection.getContentType();
            if (type == null || !type.toLowerCase(Locale.ROOT).split(";", 2)[0].trim().equals("application/json")) throw new Failure("The server did not return a JSON pairing response.");
            ByteArrayOutputStream result = new ByteArrayOutputStream();
            try (InputStream in = connection.getInputStream()) {
                byte[] buffer = new byte[4096];
                int count;
                while ((count = in.read(buffer)) != -1) {
                    checkDeadline(deadline);
                    if (result.size() + count > LOGIN_LIMIT) throw new Failure("The pairing response is too large.");
                    result.write(buffer, 0, count);
                }
            }
            Object token = new JSONObject(result.toString(StandardCharsets.UTF_8.name())).opt("token");
            if (!(token instanceof String) || !((String) token).matches("bt_[0-9a-f]{64}")) throw new Failure("The server returned an invalid device credential.");
            return (String) token;
        } finally {
            watchdog.shutdownNow();
            Arrays.fill(body, (byte) 0);
            connection.disconnect();
            active = null;
        }
    }

    void cancel() {
        cancelled = true;
        HttpURLConnection connection = active;
        if (connection != null) connection.disconnect();
    }

    private HttpURLConnection open(String url) throws IOException {
        SecurityRules.serverUri(url); // HTTPS, or cleartext only to a private IPv4 (LAN access)
        checkCancelled();
        HttpURLConnection connection = (HttpURLConnection) new URL(url).openConnection();
        active = connection;
        connection.setInstanceFollowRedirects(false);
        connection.setConnectTimeout(10_000);
        connection.setReadTimeout(15_000);
        connection.setUseCaches(false);
        connection.setRequestProperty("Accept-Encoding", "identity");
        checkCancelled();
        return connection;
    }

    String login(String origin, String token) throws Exception {
        HttpURLConnection connection = open(SecurityRules.origin(origin) + "/api/remote-access/login");
        byte[] body = new JSONObject().put("token", token).toString().getBytes(StandardCharsets.UTF_8);
        long deadline = System.nanoTime() + 30_000_000_000L;
        ScheduledExecutorService watchdog = watchdog(30);
        try {
            connection.setRequestMethod("POST");
            connection.setRequestProperty("Content-Type", "application/json");
            connection.setRequestProperty("Accept", "application/json");
            connection.setDoOutput(true);
            connection.setFixedLengthStreamingMode(body.length);
            try (OutputStream out = connection.getOutputStream()) { out.write(body); }
            checkStatus(connection.getResponseCode());
            String type = connection.getContentType();
            if (type == null || !type.toLowerCase(Locale.ROOT).split(";", 2)[0].trim().equals("application/json")) {
                throw new Failure("The server did not return a JSON login response.");
            }
            if (connection.getContentLengthLong() > LOGIN_LIMIT) throw new Failure("The login response is too large.");
            ByteArrayOutputStream result = new ByteArrayOutputStream();
            try (InputStream in = connection.getInputStream()) {
                byte[] buffer = new byte[4096];
                int count;
                while ((count = in.read(buffer)) != -1) {
                    checkDeadline(deadline);
                    if (result.size() + count > LOGIN_LIMIT) throw new Failure("The login response is too large.");
                    result.write(buffer, 0, count);
                }
            }
            checkDeadline(deadline);
            JSONObject json = new JSONObject(result.toString(StandardCharsets.UTF_8.name()));
            if (!Boolean.TRUE.equals(json.opt("remote")) || !(json.opt("csrf") instanceof String)
                    || json.getString("csrf").isEmpty() || json.getString("csrf").length() > 8192) {
                throw new Failure("The server did not confirm an authenticated remote session.");
            }
            String session = null;
            int cookieCount = 0;
            for (Map.Entry<String, List<String>> entry : connection.getHeaderFields().entrySet()) {
                if (entry.getKey() == null || !entry.getKey().equalsIgnoreCase("Set-Cookie")) continue;
                for (String cookie : entry.getValue()) {
                    if (++cookieCount > 16) throw new Failure("Too many login cookies.");
                    if (cookie != null && cookie.startsWith(SecurityRules.SESSION_COOKIE + "=")) {
                        if (session != null || !SecurityRules.validSessionCookie(cookie, !SecurityRules.isLan(SecurityRules.origin(origin)))) {
                            throw new Failure("The server returned an unsafe session cookie.");
                        }
                        session = cookie;
                    }
                }
            }
            if (session == null) throw new Failure("The server did not set a secure remote session cookie.");
            return session;
        } finally {
            watchdog.shutdownNow();
            Arrays.fill(body, (byte) 0);
            connection.disconnect();
            active = null;
        }
    }

    void download(String origin, String url, String cookie, OutputStream out) throws IOException {
        if (!SecurityRules.sameOrigin(origin, url)) throw new Failure("Only same-origin downloads are supported.");
        HttpURLConnection connection = open(url);
        long deadline = System.nanoTime() + 300_000_000_000L;
        ScheduledExecutorService watchdog = watchdog(300);
        try {
            if (cookie != null && !cookie.isEmpty()) connection.setRequestProperty("Cookie", cookie);
            checkStatus(connection.getResponseCode());
            if (connection.getContentLengthLong() > DOWNLOAD_LIMIT) throw new Failure("Download exceeds the 256 MiB limit.");
            try (InputStream in = connection.getInputStream()) {
                byte[] buffer = new byte[32 * 1024];
                long total = 0;
                int count;
                while ((count = in.read(buffer)) != -1) {
                    checkDeadline(deadline);
                    total += count;
                    if (total > DOWNLOAD_LIMIT) throw new Failure("Download exceeds the 256 MiB limit.");
                    out.write(buffer, 0, count);
                }
            }
            checkDeadline(deadline);
        } finally {
            watchdog.shutdownNow();
            connection.disconnect();
            active = null;
        }
    }

    private void checkStatus(int status) throws Failure {
        if (status == 200) return;
        if (status == 401) throw new Failure(401, "Session or token rejected (401). Reconnect with a valid remote token.");
        if (status == 403) throw new Failure(403, "Remote access is disabled or denied (403). Check the server settings locally.");
        if (status == 429) throw new Failure(429, "Too many login attempts (429). Try again in a minute.");
        if (status >= 300 && status < 400) throw new Failure(status, "Redirects are not allowed. Use the final HTTPS server origin.");
        throw new Failure(status, "The server rejected the request (HTTP " + status + ").");
    }

    private ScheduledExecutorService watchdog(int seconds) {
        ScheduledExecutorService timer = Executors.newSingleThreadScheduledExecutor(task -> {
            Thread thread = new Thread(task, "BotsTeam-HTTPS-timeout");
            thread.setDaemon(true);
            return thread;
        });
        timer.schedule(this::cancel, seconds, TimeUnit.SECONDS);
        return timer;
    }

    private void checkCancelled() throws InterruptedIOException {
        if (cancelled || Thread.currentThread().isInterrupted()) throw new InterruptedIOException("Cancelled");
    }

    private void checkDeadline(long deadline) throws IOException {
        checkCancelled();
        if (System.nanoTime() > deadline) throw new Failure("The request timed out. Please retry.");
    }
}
