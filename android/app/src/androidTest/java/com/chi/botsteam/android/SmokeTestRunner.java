package com.chi.botsteam.android;

import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.widget.Button;
import android.widget.EditText;
import android.widget.TextView;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.URL;
import java.net.URLConnection;
import java.net.URLStreamHandler;
import java.nio.charset.StandardCharsets;
import java.security.cert.Certificate;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLHandshakeException;

/** Platform-only emulator smoke runner; no AndroidX/test framework runtime dependency. */
public final class SmokeTestRunner extends Instrumentation {
    private static final String COOKIE = "botsteam_remote_session=test-session; Path=/; Max-Age=60; HttpOnly; Secure; SameSite=Strict";
    private static FakeConnection next;

    @Override public void onCreate(Bundle arguments) { super.onCreate(arguments); start(); }

    @Override public void onStart() {
        Bundle status = new Bundle();
        status.putString("class", getClass().getName());
        status.putString("test", "securitySmoke");
        status.putInt("numtests", 1);
        status.putInt("current", 1);
        sendStatus(1, status);
        Activity activity = null;
        try {
            testEncryption();
            activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            Activity screen = activity;
            for (int i = 0; i < 40; i++) {
                AtomicReference<Boolean> ready = new AtomicReference<>(false);
                onMain(() -> {
                    TextView connect = findText(screen.getWindow().getDecorView(), "Connect securely");
                    ready.set(connect != null && connect.isEnabled());
                });
                if (ready.get()) break;
                Thread.sleep(50);
            }
            onMain(() -> testConnectionScreen(screen));
            onMain(() -> testWebView(screen));
            testCookieHandoff();
            testNativeContract();
            onMain(screen::finish);
            status.putString("stream", "\nPassed: Keystore/GCM roundtrip + tamper rejection, native form + HTTP rejection, WebView hardening, CookieManager handoff, native login/download contract + redirects/status/size/TLS failures.\n");
            sendStatus(0, status);
            Bundle result = new Bundle();
            result.putString("stream", "\nOK (1 security smoke suite)\n");
            finish(Activity.RESULT_OK, result);
        } catch (Throwable failure) {
            if (activity != null) {
                Activity screen = activity;
                runOnMainSync(screen::finish);
            }
            status.putString("stack", failure.toString());
            sendStatus(-2, status);
            Bundle result = new Bundle();
            result.putString("shortMsg", "Security smoke failed: " + failure);
            finish(Activity.RESULT_CANCELED, result);
        }
    }

    private void testEncryption() throws Exception {
        Context context = getTargetContext();
        String preference = "smoke_encrypted_connection";
        CredentialStore store = new CredentialStore(context, preference, "botsteam.smoke.connection");
        store.clear();
        String token = "instrumentation-only-token";
        String origin = "https://bots.example.com";
        store.save(origin, token);
        String first = context.getSharedPreferences(preference, 0).getString("payload", "");
        check(!first.contains(token) && !first.contains(origin), "Plaintext stored in preferences");
        check(store.load().origin.equals(origin) && store.load().token.equals(token), "Credential roundtrip failed");
        store.save(origin, token);
        String second = context.getSharedPreferences(preference, 0).getString("payload", "");
        check(!first.equals(second), "GCM reused a nonce");
        byte[] tampered = android.util.Base64.decode(second.substring(2), android.util.Base64.NO_WRAP);
        tampered[12] ^= 1;
        context.getSharedPreferences(preference, 0).edit().putString("payload", "1:"
                + android.util.Base64.encodeToString(tampered, android.util.Base64.NO_WRAP)).commit();
        boolean rejected = false;
        try { store.load(); } catch (Exception expected) { rejected = true; }
        check(rejected, "Tampered credentials accepted");
        store.clear();
        check(store.load() == null, "Credential clear failed");
    }

    private void testConnectionScreen(Activity activity) {
        View decor = activity.getWindow().getDecorView();
        check(findText(decor, "Your team. One connection.") != null, "Connection screen missing");
        List<EditText> inputs = new java.util.ArrayList<>();
        findInputs(decor, inputs);
        check(inputs.size() == 2, "Expected URL and token fields");
        for (EditText input : inputs) {
            check(!input.isSaveEnabled(), "Input state persistence enabled");
            check(input.getImportantForAutofill() == View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS, "Autofill not disabled");
        }
        inputs.get(0).setText("http://localhost:8080");
        inputs.get(1).setText("instrumentation-only-token");
        Button connect = (Button) findText(decor, "Connect securely");
        check(connect != null && connect.isEnabled(), "Connect is not ready");
        connect.performClick();
        check(inputs.get(0).getError() != null, "HTTP was not rejected in native UI");
        inputs.get(0).setText("");
        inputs.get(1).setText("");
    }

    private void testWebView(Activity activity) {
        WebView view = new WebView(activity);
        MainActivity.hardenWebView(view);
        WebSettings settings = view.getSettings();
        check(settings.getJavaScriptEnabled() && settings.getDomStorageEnabled(), "Workspace features disabled");
        check(!settings.getAllowFileAccess() && !settings.getAllowContentAccess(), "Local resource access enabled");
        check(!settings.getAllowFileAccessFromFileURLs() && !settings.getAllowUniversalAccessFromFileURLs(), "File URL privileges enabled");
        check(settings.getMixedContentMode() == WebSettings.MIXED_CONTENT_NEVER_ALLOW, "Mixed content allowed");
        check(settings.getSafeBrowsingEnabled(), "Safe browsing disabled");
        check(!CookieManager.getInstance().acceptThirdPartyCookies(view), "Third-party cookies allowed");
        view.destroy();
    }

    private void testCookieHandoff() throws Exception {
        CountDownLatch latch = new CountDownLatch(1);
        AtomicReference<Boolean> accepted = new AtomicReference<>(false);
        onMain(() -> CookieManager.getInstance().setCookie("https://bots.example.com/", COOKIE, value -> {
            accepted.set(value);
            latch.countDown();
        }));
        check(latch.await(5, TimeUnit.SECONDS) && accepted.get(), "CookieManager rejected secure cookie");
        onMain(() -> {
            check(CookieManager.getInstance().getCookie("https://bots.example.com/").contains("botsteam_remote_session="), "Session cookie missing");
            check(CookieManager.getInstance().getCookie("https://external.example/") == null, "Session leaked to another host");
            CookieManager.getInstance().removeAllCookies(null);
            CookieManager.getInstance().flush();
        });
    }

    private void testNativeContract() throws Exception {
        // A test-only HTTPS handler exercises the real Android JSON + native HTTP client.
        // Production never replaces URL handlers, certificate trust or hostname verification.
        URL.setURLStreamHandlerFactory(protocol -> "https".equals(protocol) ? new URLStreamHandler() {
            @Override protected URLConnection openConnection(URL url) {
                next.requested = url;
                return next;
            }
        } : null);
        FakeConnection good = fixture();
        next = good;
        check(new NativeClient().login("https://bots.example.com", "instrumentation-only-token").equals(COOKIE), "Login failed");
        check(good.requested.toString().equals("https://bots.example.com/api/remote-access/login"), "Wrong login URL");
        check(good.getRequestMethod().equals("POST") && "application/json".equals(good.getRequestProperty("Content-Type")), "Wrong login method/type");
        check(!good.getInstanceFollowRedirects() && good.getConnectTimeout() == 10_000 && good.getReadTimeout() == 15_000, "Missing network limits");
        check(good.getRequestProperty("Authorization") == null && good.getRequestProperty("Cookie") == null, "Unexpected credential header");
        check(new org.json.JSONObject(good.sent.toString("UTF-8")).getString("token").equals("instrumentation-only-token"), "Wrong JSON request");
        check(good.disconnected, "Connection not closed");
        for (int code : new int[]{301, 302, 303, 307, 308, 401, 403, 500}) {
            next = fixture(); next.status = code;
            expectLoginFailure();
            check(next.disconnected && !next.getInstanceFollowRedirects(), "Rejected response not closed");
        }
        next = fixture(); next.contentType = "text/html"; expectLoginFailure();
        next = fixture(); next.response = "{\"csrf\":\"x\",\"remote\":false}".getBytes(StandardCharsets.UTF_8); expectLoginFailure();
        next = fixture(); next.response = "{\"remote\":true}".getBytes(StandardCharsets.UTF_8); expectLoginFailure();
        next = fixture(); next.response = new byte[65 * 1024]; expectLoginFailure();
        next = fixture(); next.cookie = COOKIE.replace("; Secure", ""); expectLoginFailure();
        next = fixture(); next.tlsFailure = true;
        boolean tlsRejected = false;
        try { new NativeClient().login("https://bots.example.com", "test"); }
        catch (SSLHandshakeException expected) { tlsRejected = true; }
        check(tlsRejected, "TLS error not rejected");
        next = fixture();
        ByteArrayOutputStream download = new ByteArrayOutputStream();
        new NativeClient().download("https://bots.example.com", "https://bots.example.com/file", "botsteam_remote_session=test-session", download);
        check(next.getRequestProperty("Cookie").equals("botsteam_remote_session=test-session"), "Download cookie missing");
        next = fixture(); next.status = 302;
        boolean rejected = false;
        try { new NativeClient().download("https://bots.example.com", "https://bots.example.com/file", "test-session", download); }
        catch (NativeClient.Failure expected) { rejected = true; }
        check(rejected, "Download followed a redirect");
        rejected = false;
        try { new NativeClient().download("https://bots.example.com", "https://evil.example/file", "test-session", download); }
        catch (NativeClient.Failure expected) { rejected = true; }
        check(rejected, "Cross-origin download accepted");
    }

    private FakeConnection fixture() throws Exception { return new FakeConnection(new URL("https://bots.example.com")); }
    private void expectLoginFailure() throws Exception {
        boolean rejected = false;
        try { new NativeClient().login("https://bots.example.com", "test"); }
        catch (Exception expected) { rejected = true; }
        check(rejected, "Invalid login response accepted");
    }

    private static final class FakeConnection extends HttpsURLConnection {
        URL requested;
        int status = 200;
        String contentType = "application/json; charset=utf-8", cookie = COOKIE;
        byte[] response = "{\"csrf\":\"test-csrf\",\"remote\":true}".getBytes(StandardCharsets.UTF_8);
        ByteArrayOutputStream sent = new ByteArrayOutputStream();
        boolean disconnected, tlsFailure;
        FakeConnection(URL url) { super(url); }
        @Override public int getResponseCode() { return status; }
        @Override public String getContentType() { return contentType; }
        @Override public long getContentLengthLong() { return -1; }
        @Override public OutputStream getOutputStream() throws SSLHandshakeException {
            if (tlsFailure) throw new SSLHandshakeException("test certificate rejected");
            return sent;
        }
        @Override public InputStream getInputStream() { return new ByteArrayInputStream(response); }
        @Override public Map<String, List<String>> getHeaderFields() { return Collections.singletonMap("Set-Cookie", Collections.singletonList(cookie)); }
        @Override public void disconnect() { disconnected = true; }
        @Override public boolean usingProxy() { return false; }
        @Override public void connect() {}
        @Override public String getCipherSuite() { return "test-only"; }
        @Override public Certificate[] getLocalCertificates() { return null; }
        @Override public Certificate[] getServerCertificates() { return new Certificate[0]; }
    }

    private void onMain(Runnable task) throws Exception {
        AtomicReference<Throwable> error = new AtomicReference<>();
        runOnMainSync(() -> { try { task.run(); } catch (Throwable failure) { error.set(failure); } });
        if (error.get() != null) throw new Exception("Main-thread assertion failed", error.get());
    }
    private static TextView findText(View view, String text) {
        if (view instanceof TextView && text.contentEquals(((TextView) view).getText())) return (TextView) view;
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) {
                TextView match = findText(group.getChildAt(i), text);
                if (match != null) return match;
            }
        }
        return null;
    }
    private static void findInputs(View view, List<EditText> inputs) {
        if (view instanceof EditText) inputs.add((EditText) view);
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) findInputs(group.getChildAt(i), inputs);
        }
    }
    private static void check(boolean value, String message) { if (!value) throw new AssertionError(message); }
}
