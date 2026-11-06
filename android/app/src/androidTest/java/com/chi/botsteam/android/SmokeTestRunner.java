package com.chi.botsteam.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.app.Instrumentation;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.Rect;
import android.os.Bundle;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.inputmethod.InputMethodManager;
import android.widget.EditText;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.net.URL;
import java.net.URLConnection;
import java.net.URLStreamHandler;
import java.nio.charset.StandardCharsets;
import java.security.cert.Certificate;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.BooleanSupplier;

import javax.net.ssl.HttpsURLConnection;

/** Emulator-only native integration suite; URL fixtures exist only in this test APK/process. */
public final class SmokeTestRunner extends Instrumentation {
    private static final String ORIGIN = "https://native.example.com";
    private static final String TOKEN = "instrumentation-token-not-a-real-credential";
    private static final String COOKIE = "botsteam_remote_session=fixture-session; Path=/; Max-Age=60; HttpOnly; Secure; SameSite=Strict";
    private static final Object LOCK = new Object();
    private static final List<JSONObject> requests = new ArrayList<>(), events = new ArrayList<>(), tasks = new ArrayList<>();
    private static volatile boolean permission, question, failWrite, revoked;
    private static volatile boolean directStopConflict;
    private static volatile boolean oversizedEvents;
    private static volatile int streamStatus;
    private static volatile String failHomePath = "";
    private static volatile CountDownLatch loginEntered, loginRelease, attachEntered, attachRelease;
    private static int taskSequence;
    private Activity activity;
    private boolean connectionOnly;
    private File evidence;

    @Override public void onCreate(Bundle args) { connectionOnly = args != null && "true".equals(args.getString("connectionOnly")); super.onCreate(args); start(); }
    @Override public void onStart() {
        Bundle result = new Bundle();
        try {
            Locale.setDefault(Locale.US);
            evidence = new File(getTargetContext().getFilesDir(), "native-acceptance"); check(evidence.mkdirs() || evidence.isDirectory(), "Evidence directory");
            encryption(); projection();
            URL.setURLStreamHandlerFactory(protocol -> "https".equals(protocol) ? new URLStreamHandler() {
                @Override protected URLConnection openConnection(URL url) { return new FixtureConnection(url); }
            } : null);
            reset(); transport(); reset();
            new CredentialStore(getTargetContext()).clear(); new DraftStore(getTargetContext()).clear();
            activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            await(() -> field("connectButton", TextView.class).isEnabled()); capture("00-connect");
            connectionImportsAndRestore();
            connectionEdges();
            onMain(() -> {
                check(!containsClass(activity.getWindow().getDecorView(), "android.webkit.WebView"), "WebView is embedded");
                check((activity.getWindow().getAttributes().flags & WindowManager.LayoutParams.FLAG_SECURE) != 0, "Secure window missing");
                EditText url = field("urlInput", EditText.class); url.setText("http://localhost:8099"); field("tokenInput", EditText.class).setText(TOKEN);
                field("connectButton", TextView.class).performClick(); check(url.getError() != null, "HTTP UI rejection missing");
                url.setText(ORIGIN); field("connectButton", TextView.class).performClick();
            });
            await(() -> findInDrawer("Native workspace") != null); Thread.sleep(300); capture("01-sidebar");
            clickInDrawer("Native workspace"); await(() -> allText().contains("A native response")); Thread.sleep(300); capture("02-chat");
            connectionLifecycle();
            if (connectionOnly) {
                onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Native Android connection acceptance passed (fixtures, not real TLS).\n");
                finish(Activity.RESULT_OK, result); return;
            }
            check(!allText().contains("**A native response**"), "Markdown did not render natively");
            onMain(() -> field("composer", EditText.class).setText("draft in first conversation"));
            invoke("goBack"); clickInDrawer("Second conversation"); await(() -> field("composer", EditText.class) != null);
            onMain(() -> check(field("composer", EditText.class).length() == 0, "Draft leaked into another conversation"));
            invoke("goBack"); clickInDrawer("Native workspace");
            await(() -> field("composer", EditText.class) != null && field("composer", EditText.class).getText().toString().equals("draft in first conversation"));
            onMain(() -> {
                field("composer", EditText.class).setText("Native streaming test"); field("sendButton", View.class).performClick(); field("sendButton", View.class).performClick();
            });
            await(() -> allText().contains("Streaming from the API"));
            onMain(() -> invokeWith("activityDetails", new Class<?>[]{String.class}, "task_current1:run_current")); Thread.sleep(500); capture("03-execution-sheet");
            onMain(() -> invokeNow("closeDetail"));
            check(count("/api/tasks", "POST") == 1, "Duplicate task submission");
            await(() -> findText("Allow once") != null && findText("Use existing backend") != null);
            capture("04-pending-actions");
            clickText("Allow once"); await(() -> !permission);
            clickText("Use existing backend"); await(() -> !question);
            JSONObject answer = last("/api/questions/question_native/answer").getJSONObject("body");
            check(answer.getInt("choice_index") == 0 && answer.getString("run_id").equals("run_current") && answer.getString("task_id").startsWith("task_current"), "Question identity/choice contract");
            onMain(() -> {
                EditText composer = field("composer", EditText.class); composer.setText("keyboard draft"); composer.requestFocus();
                ((InputMethodManager) activity.getSystemService(Activity.INPUT_METHOD_SERVICE)).showSoftInput(composer, InputMethodManager.SHOW_IMPLICIT);
            });
            Thread.sleep(1000); geometry(); capture("05-keyboard");
            onMain(() -> ((InputMethodManager) activity.getSystemService(Activity.INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(field("composer", EditText.class).getWindowToken(), 0));
            onMain(() -> field("stopButton", TextView.class).performClick()); await(() -> count("/api/team/stop", "POST") == 1);
            check(last("/api/team/stop").getJSONObject("body").getString("conversation_id").equals("conv_a"), "Stop omitted conversation fence");
            await(() -> allText().contains("Stopped") || allText().contains("已停止"));
            failWrite = true;
            onMain(() -> { field("composer", EditText.class).setText("preserve after lost response"); field("sendButton", View.class).performClick(); });
            await(() -> allText().contains("Not retried") || allText().contains("未自动重发")); Thread.sleep(400);
            check(count("/api/tasks", "POST") == 2, "Ambiguous write was replayed");
            onMain(() -> check(field("composer", EditText.class).getText().toString().equals("preserve after lost response"), "Failed send erased draft"));
            invoke("goBack"); clickDescription("Files"); await(() -> findText("README.md") != null); Thread.sleep(200); capture("06-files"); clickText("README.md");
            await(() -> allText().contains("Native file contents")); Thread.sleep(200); capture("07-file"); clickText("Diff"); await(() -> allText().contains("+native diff line")); capture("08-diff");
            invoke("goBack"); onMain(() -> check(field("panel", String.class).equals("files"), "Back from file did not return to files"));
            invoke("goBack"); onMain(() -> check(field("panel", String.class).isEmpty() && field("inChat", Boolean.class), "Back from files did not return to chat"));
            openDrawer(); clickInDrawer("Frontend");
            await(() -> field("composer", EditText.class) != null); Thread.sleep(300); capture("09-bot-chat");
            onMain(() -> { field("composer", EditText.class).setText("Direct native test"); field("sendButton", View.class).performClick(); });
            await(() -> count("/api/tasks", "POST") == 3);
            JSONObject direct = lastPost("/api/tasks").getJSONObject("body");
            check(direct.getString("channel").equals("direct") && direct.getString("assigned_employee_id").equals("bot_frontend") && !direct.has("conversation_id"), "Direct chat contract");
            standaloneDirectStop();
            invoke("goBack"); await(() -> findInDrawer("Native project") != null && field("drawerOpen", Boolean.class)); Thread.sleep(300); capture("10-sidebar-direct");
            onMain(() -> check(field("drawerFromBack", Boolean.class), "Back did not open sidebar"));
            onMain(() -> check(!containsClass(activity.getWindow().getDecorView(), "android.webkit.WebView"), "WebView appeared after navigation"));
            conversationDirectStop(); restorationAndLateAttach(); oversizedStream();
            JSONObject summary = obj("ok", true, "sdk", android.os.Build.VERSION.SDK_INT, "native_views", true, "requests", requests.size(), "paid_model_calls", 0,
                    "checks", "Keystore, transport/CSRF/redirects, SSE cancel+replay+terminal limit, native Markdown, task/run projection, drafts, double-send, approvals, questions, fenced stop, lost-write handling, keyboard, files/diff, Bot/project navigation, clear/login+destroy races, initialization retry, target restoration, late attach navigation");
            try (FileOutputStream output = new FileOutputStream(new File(evidence, "result.json"))) { output.write(summary.toString(2).getBytes(StandardCharsets.UTF_8)); }
            onMain(activity::finish); activity = null;
            result.putString("stream", "\nOK: Native Android acceptance passed. Evidence: " + evidence + "\n"); finish(Activity.RESULT_OK, result);
        } catch (Throwable failure) {
            if (activity != null) { try { capture("failure"); } catch (Exception ignored) {} runOnMainSync(activity::finish); }
            result.putString("shortMsg", failure.toString()); result.putString("stream", "\nFAILED: " + android.util.Log.getStackTraceString(failure)); finish(Activity.RESULT_CANCELED, result);
        }
    }

    private void share(String text) {
        callActivityOnNewIntent(activity, new Intent(getTargetContext(), MainActivity.class)
                .setAction(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text));
    }
    private void openConnectionForm() {
        try { Method method = MainActivity.class.getDeclaredMethod("connectionScreen", String.class, boolean.class); method.setAccessible(true); method.invoke(activity, null, false); }
        catch (Exception error) { throw new RuntimeException(error); }
    }
    private void connectionImportsAndRestore() throws Exception {
        drainWork();
        CredentialStore store = new CredentialStore(getTargetContext()); store.save(ORIGIN, TOKEN);
        ExecutorService disk = field("credentialWorker", ExecutorService.class);
        CountDownLatch entered = new CountDownLatch(1), release = new CountDownLatch(1);
        disk.execute(() -> { entered.countDown(); try { release.await(8, TimeUnit.SECONDS); } catch (InterruptedException error) { Thread.currentThread().interrupt(); } });
        check(entered.await(5, TimeUnit.SECONDS), "Credential load gate");
        String importedOrigin = "https://import.example.com", importedToken = "bt_" + new String(new char[64]).replace('\0', 'a');
        String details = "BOTSTEAM-CONNECT-1\nHTTPS://Import.EXAMPLE.com:443/\n" + importedToken;
        int logins = count("/api/remote-access/login", "POST");
        onMain(activity::finish); await(() -> field("destroyed", Boolean.class));
        activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).setAction(Intent.ACTION_SEND).setType("text/plain")
                .putExtra(Intent.EXTRA_TEXT, details).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
        onMain(() -> {
            AlertDialog dialog = field("connectionDialog", AlertDialog.class);
            check(dialog.isShowing() && dialog.findViewById(android.R.id.message) instanceof TextView, "Share confirmation missing");
            String message = ((TextView) dialog.findViewById(android.R.id.message)).getText().toString();
            check(message.contains(importedOrigin) && !message.contains(importedToken), "Confirmation leaked token or failed normalization");
            check(activity.getIntent().getCharSequenceExtra(Intent.EXTRA_TEXT) == null, "Share token retained in Intent");
            dialog.getButton(AlertDialog.BUTTON_NEGATIVE).performClick();
            field("urlInput", EditText.class).setText("https://edited.example.com"); field("tokenInput", EditText.class).setText("edited-token");
        });
        release.countDown(); disk.submit(() -> {}).get(5, TimeUnit.SECONDS); waitForIdleSync();
        onMain(() -> {
            check(field("urlInput", EditText.class).getText().toString().equals("https://edited.example.com") && field("tokenInput", EditText.class).getText().toString().equals("edited-token"), "Late load overwrote edited form");
            share(details); field("connectionDialog", AlertDialog.class).getButton(AlertDialog.BUTTON_NEGATIVE).performClick();
            check(field("tokenInput", EditText.class).getText().toString().equals("edited-token"), "Cancelled import replaced credentials");
            share("BOTSTEAM-CONNECT-1\nhttp://secret.example.com\n" + importedToken);
            check(field("connectionStatus", TextView.class).getText().toString().contains("Invalid connection details") && !allText().contains(importedToken), "Invalid external text not safely reported");
            invokeNow("enterConnectionDetails");
        });
        // AlertDialog delivers onShow as a UI message. Do not click its default
        // button before the production validation listener has been installed.
        waitForIdleSync();
        onMain(() -> {
            AlertDialog manual = field("connectionDialog", AlertDialog.class);
            EditText input = findEdit(manual.getWindow().getDecorView()); check(input != null && input.getMaxLines() > 1, "Multiline entry missing");
            input.setText("invalid"); manual.getButton(AlertDialog.BUTTON_POSITIVE).performClick();
            check(manual.isShowing() && input.getError() != null, "Invalid manual entry dismissed");
            input.setText(details); manual.getButton(AlertDialog.BUTTON_POSITIVE).performClick();
        });
        waitForIdleSync();
        onMain(() -> field("connectionDialog", AlertDialog.class).getButton(AlertDialog.BUTTON_POSITIVE).performClick());
        waitForIdleSync();
        onMain(() -> {
            check(field("urlInput", EditText.class).getText().toString().equals(importedOrigin) && field("tokenInput", EditText.class).getText().toString().equals(importedToken), "Import did not fill form");
            ((ClipboardManager) activity.getSystemService(Activity.CLIPBOARD_SERVICE)).setPrimaryClip(ClipData.newPlainText("fixture", details));
            invokeNow("pasteConnectionDetails"); field("connectionDialog", AlertDialog.class).getButton(AlertDialog.BUTTON_NEGATIVE).performClick();
        });
        check(count("/api/remote-access/login", "POST") == logins && store.load().token.equals(TOKEN), "Import contacted server or replaced saved credentials");
        // A form load queued before confirmation must not undo the imported text.
        CountDownLatch enteredAgain = new CountDownLatch(1), releaseAgain = new CountDownLatch(1);
        disk.execute(() -> { enteredAgain.countDown(); try { releaseAgain.await(5, TimeUnit.SECONDS); } catch (InterruptedException error) { Thread.currentThread().interrupt(); } });
        check(enteredAgain.await(5, TimeUnit.SECONDS), "Second credential gate");
        onMain(() -> { openConnectionForm(); share(details); field("connectionDialog", AlertDialog.class).getButton(AlertDialog.BUTTON_POSITIVE).performClick(); });
        releaseAgain.countDown(); disk.submit(() -> {}).get(5, TimeUnit.SECONDS); waitForIdleSync();
        onMain(() -> check(field("tokenInput", EditText.class).getText().toString().equals(importedToken), "Late load undid import"));
        // Cold launch, not recreation: one foreground automatic login with saved credentials.
        onMain(activity::finish); await(() -> field("destroyed", Boolean.class));
        activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
        await(() -> findInDrawer("Native workspace") != null);
        check(count("/api/remote-access/login", "POST") == logins + 1, "Saved cold start did not restore exactly once");
        clickInDrawer("Native workspace"); onMain(() -> field("composer", EditText.class).setText("keep draft on cancelled share"));
        ApiClient original = field("api", ApiClient.class);
        onMain(() -> { share(details); field("connectionDialog", AlertDialog.class).getButton(AlertDialog.BUTTON_NEGATIVE).performClick();
            check(field("api", ApiClient.class) == original && field("composer", EditText.class).getText().toString().equals("keep draft on cancelled share"), "Cancelled share lost original session/draft"); });
        onMain(this::openConnectionForm); drainWork(); int changedLogins = count("/api/remote-access/login", "POST");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); }); Thread.sleep(250);
        check(count("/api/remote-access/login", "POST") == changedLogins, "Change connection auto-retried old server");
        revoked = true;
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", TextView.class).performClick(); });
        await(() -> field("connectionStatus", TextView.class).getText().toString().contains("Connection rejected") && field("connectButton", TextView.class).isEnabled());
        int failedLogins = count("/api/remote-access/login", "POST");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); }); Thread.sleep(1200);
        check(count("/api/remote-access/login", "POST") == failedLogins, "Failed restore retried automatically"); revoked = false;
        java.util.concurrent.atomic.AtomicInteger checks = new java.util.concurrent.atomic.AtomicInteger();
        check(!store.saveIfCurrent(importedOrigin, importedToken, new Object(), () -> checks.getAndIncrement() == 0) && store.load().token.equals(TOKEN), "Invalidated encrypted save committed");
        invoke("clearConnection"); drainWork(); await(() -> field("connectButton", TextView.class).isEnabled());
    }
    private static EditText findEdit(View view) {
        if (view instanceof EditText) return (EditText) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) { EditText found = findEdit(((ViewGroup) view).getChildAt(i)); if (found != null) return found; }
        return null;
    }
    private void connectionLifecycle() throws Exception {
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE); drainWork();
        int streams = count("/api/events", "GET"); invoke("startStream"); invoke("startStream"); Thread.sleep(150);
        check(count("/api/events", "GET") == streams, "Duplicate foreground stream");
        onMain(() -> callActivityOnPause(activity)); drainWork();
        int pausedStreams = count("/api/events", "GET"), pausedSnapshots = count("/api/tasks", "GET"); Thread.sleep(6500);
        check(count("/api/events", "GET") == pausedStreams && count("/api/tasks", "GET") == pausedSnapshots, "Background poll/reconnect survived pause");
        onMain(() -> callActivityOnResume(activity));
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE && count("/api/tasks", "GET") > pausedSnapshots);
        check(count("/api/events", "GET") == pausedStreams + 1, "Resume duplicated/missed stream");
        onMain(() -> field("api", ApiClient.class).cancelStreams());
        await(() -> field("streamReconnect", Runnable.class) != null);
        onMain(() -> { callActivityOnPause(activity); check(field("streamReconnect", Runnable.class) == null, "Reconnect callback retained on pause"); });
        int before = count("/api/events", "GET"); Thread.sleep(1250); check(count("/api/events", "GET") == before, "Paused backoff opened stream");
        onMain(() -> callActivityOnResume(activity)); await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        streamStatus = 403; invoke("stopStream"); invoke("startStream");
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.FAILED);
        int deniedStreams = count("/api/events", "GET");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); invokeNow("startStream"); }); Thread.sleep(1200);
        check(count("/api/events", "GET") == deniedStreams && field("chatStatus", TextView.class).getText().toString().contains("failed"), "403 stream retried or failed state missing");
        streamStatus = 0; invoke("goBack"); clickInDrawer("Native workspace");
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        oversizedEvents = true; invoke("stopStream"); invoke("startStream");
        await(() -> field("chat", ChatState.class).streamLimited); int limitedStreams = count("/api/events", "GET");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); invokeNow("startStream"); }); Thread.sleep(1200);
        check(count("/api/events", "GET") == limitedStreams, "Oversized SSE reopened after resume");
        oversizedEvents = false; invoke("goBack"); clickInDrawer("Native workspace");
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        streamStatus = 401; invoke("stopStream"); invoke("startStream");
        await(() -> field("api", ApiClient.class) == null && field("connectionStatus", TextView.class).getText().toString().contains("expired"));
        int expiredLogins = count("/api/remote-access/login", "POST");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); }); Thread.sleep(1200);
        check(count("/api/remote-access/login", "POST") == expiredLogins, "401 automatically replayed login");
        streamStatus = 0;
        await(() -> field("tokenInput", EditText.class).getText().toString().equals(TOKEN));
        onMain(() -> field("connectButton", TextView.class).performClick()); await(() -> findInDrawer("Native workspace") != null);
        clickInDrawer("Native workspace"); await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
    }
    private void connectionEdges() throws Exception {
        CredentialStore store = new CredentialStore(getTargetContext());
        DraftStore draftStore = new DraftStore(getTargetContext());
        String key = DraftStore.key(ORIGIN, "proj_native", "conv_a"); draftStore.put(key, "clear this draft");
        loginEntered = new CountDownLatch(1); loginRelease = new CountDownLatch(1);
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", TextView.class).performClick(); });
        check(loginEntered.await(5, TimeUnit.SECONDS), "Login fixture did not block");
        onMain(() -> { invokeNow("clearConnection"); check(!field("connectButton", TextView.class).isEnabled(), "Connect allowed while clearing"); });
        loginRelease.countDown(); drainWork();
        await(() -> field("connectButton", TextView.class).isEnabled());
        check(store.load() == null && new DraftStore(getTargetContext()).get(key).isEmpty(), "Late login restored cleared credentials/drafts");
        onMain(() -> check(field("api", ApiClient.class) == null && field("tokenInput", EditText.class).length() == 0, "Late login navigated after clear"));
        loginEntered = loginRelease = null;

        // Queue clear behind disk work, then destroy the Activity. The clear must still run.
        store.save(ORIGIN, TOKEN);
        ExecutorService disk = field("credentialWorker", ExecutorService.class);
        CountDownLatch entered = new CountDownLatch(1), release = new CountDownLatch(1);
        disk.execute(() -> { entered.countDown(); try { release.await(5, TimeUnit.SECONDS); } catch (InterruptedException error) { Thread.currentThread().interrupt(); } });
        check(entered.await(5, TimeUnit.SECONDS), "Credential worker did not block");
        invoke("clearConnection"); onMain(activity::finish); await(() -> field("destroyed", Boolean.class));
        release.countDown(); disk.submit(() -> {}).get(5, TimeUnit.SECONDS);
        check(store.load() == null, "Activity destruction cancelled explicit clear");
        activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
        await(() -> field("connectButton", TextView.class).isEnabled());

        for (String path : new String[]{"/api/projects", "/api/employees"}) {
            failHomePath = path;
            onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", TextView.class).performClick(); });
            await(() -> field("connectionStatus", TextView.class).getText().toString().contains("could not load") && field("connectButton", TextView.class).isEnabled());
            onMain(() -> check(field("api", ApiClient.class) == null, "Incomplete session remained open"));
        }
    }
    private void drainWork() throws Exception {
        await(() -> ((ThreadPoolExecutor) field("worker", ExecutorService.class)).getActiveCount() == 0);
        field("credentialWorker", ExecutorService.class).submit(() -> {}).get(5, TimeUnit.SECONDS); waitForIdleSync();
    }
    private void restorationAndLateAttach() throws Exception {
        clickInDrawer("Native workspace");
        onMain(() -> {
            try {
                Field team = MainActivity.class.getDeclaredField("team"), bot = MainActivity.class.getDeclaredField("botId"); team.setAccessible(true); bot.setAccessible(true);
                team.set(activity, false); bot.set(activity, "bot_frontend");
                field("composer", EditText.class).setText("restore non-leader target");
            } catch (Exception error) { throw new RuntimeException(error); }
        });
        ActivityMonitor monitor = addMonitor(MainActivity.class.getName(), null, false);
        try { onMain(activity::recreate); Activity restored = waitForMonitorWithTimeout(monitor, 9000); check(restored != null, "Activity recreation timed out"); activity = restored; }
        finally { removeMonitor(monitor); }
        await(() -> field("composer", EditText.class) != null && field("composer", EditText.class).getText().toString().equals("restore non-leader target"));
        onMain(() -> { check(!field("team", Boolean.class) && field("botId", String.class).equals("bot_frontend"), "Restoration changed dispatch target"); field("sendButton", View.class).performClick(); });
        await(() -> count("/api/tasks", "POST") == 4);
        JSONObject sent = lastPost("/api/tasks").getJSONObject("body");
        check(sent.getString("mode").equals("direct") && sent.getString("assigned_employee_id").equals("bot_frontend") && sent.getString("conversation_id").equals("conv_a"), "Restored Bot sent with leader mode");
        openDrawer(); clickInDrawer("Frontend"); await(() -> field("composer", EditText.class) != null);
        attachEntered = new CountDownLatch(1); attachRelease = new CountDownLatch(1);
        onMain(() -> {
            try {
                Method move = MainActivity.class.getDeclaredMethod("moveDirectChat", JSONObject.class, String.class, int.class); move.setAccessible(true);
                move.invoke(activity, field("projects", JSONArray.class).optJSONObject(0), "bot_frontend", field("navigation", Integer.class));
            } catch (Exception error) { throw new RuntimeException(error); }
        });
        check(attachEntered.await(5, TimeUnit.SECONDS), "Attach fixture did not block");
        openDrawer(); clickDescription("Settings"); attachRelease.countDown(); drainWork();
        onMain(() -> check(field("panel", String.class).equals("settings") && field("direct", Boolean.class), "Late attach stole navigation"));
        capture("11-settings");
        check(count("/api/direct/attach", "POST") == 1, "Attach was replayed"); attachEntered = attachRelease = null;
    }
    private void oversizedStream() throws Exception {
        invoke("goBack"); openDrawer(); clickInDrawer("Native workspace"); oversizedEvents = true; invoke("stopStream"); invoke("startStream");
        await(() -> allText().contains("Live sync is paused")); int before = count("/api/events", "GET");
        invoke("startStream"); Thread.sleep(3300); waitForIdleSync();
        check(count("/api/events", "GET") == before, "Oversized event caused infinite reconnect");
        onMain(() -> check(field("chat", ChatState.class).streamLimited, "Oversized stream not marked terminal"));
        oversizedEvents = false;
    }
    private void encryption() throws Exception {
        String preference = "native_smoke_connection";
        CredentialStore store = new CredentialStore(getTargetContext(), preference, "botsteam.native.smoke"); store.clear(); store.save(ORIGIN, TOKEN);
        String first = getTargetContext().getSharedPreferences(preference, 0).getString("payload", "");
        check(!first.contains(TOKEN) && !first.contains(ORIGIN), "Credentials stored in plaintext");
        check(store.load().origin.equals(ORIGIN) && store.load().token.equals(TOKEN), "Credential roundtrip");
        store.save(ORIGIN, TOKEN); String second = getTargetContext().getSharedPreferences(preference, 0).getString("payload", ""); check(!first.equals(second), "GCM reused IV");
        byte[] bytes = android.util.Base64.decode(second.substring(2), 0); bytes[12] ^= 1;
        getTargetContext().getSharedPreferences(preference, 0).edit().putString("payload", "1:" + android.util.Base64.encodeToString(bytes, android.util.Base64.NO_WRAP)).commit();
        boolean failed = false; try { store.load(); } catch (Exception expected) { failed = true; } check(failed, "Tamper accepted"); store.clear();
    }
    private void projection() throws Exception {
        ChatState state = new ChatState("p"); state.tasks(new JSONArray().put(obj("id", "task", "project_id", "p", "conversation_id", "c", "description", "user", "channel", "project", "status", "completed")));
        state.event(obj("id", 1, "task_id", "task", "run_id", "r1", "type", "text_delta", "payload", "partial"));
        state.event(obj("id", 1, "task_id", "task", "run_id", "r1", "type", "text_delta", "payload", "duplicate"));
        String complete = new String(new char[10000]).replace('\0', 'a') + "FULL_REPLY_END";
        state.event(obj("id", 2, "task_id", "task", "run_id", "r1", "type", "task_completed", "payload", obj("status", "completed", "reply", complete).toString()));
        state.event(obj("id", 3, "task_id", "task", "run_id", "r2", "type", "text_delta", "payload", "next run"));
        List<ChatState.Message> messages = state.messages("c", "", false);
        check(messages.size() == 3 && messages.get(1).text.equals(complete) && messages.get(2).text.equals("next run"), "Run separation or full reply projection");
        check(state.messages("other", "", false).isEmpty(), "Conversation leakage");
    }
    private void transport() throws Exception {
        ApiClient client = ApiClient.connect(ORIGIN, TOKEN);
        client.getArray("/api/projects");
        for (String path : new String[]{"https://evil.example/api/tasks", "//evil.example/api/tasks", "/api/tasks#secret", "/api/tasks\r\nX: bad"}) {
            boolean failed = false; try { client.getObject(path); } catch (IOException expected) { failed = true; } check(failed, "Unsafe path accepted");
        }
        boolean redirect = false; try { client.getObject("/api/redirect"); } catch (ApiClient.Failure expected) { redirect = expected.status == 302; } check(redirect, "Redirect admitted");
        AtomicReference<Throwable> failure = new AtomicReference<>();
        Thread stream = new Thread(() -> { try { client.stream("/api/events?project_id=proj_native", 0, (id, type, data) -> {}); } catch (Exception expected) { failure.set(expected); } });
        stream.start(); Thread.sleep(150); client.cancelStreams(); stream.join(2500); check(!stream.isAlive(), "SSE was not cancelled");
        oversizedEvents = true;
        try { client.stream("/api/events?project_id=proj_native", 0, (id, type, data) -> {}); throw new AssertionError("Oversized stream accepted"); }
        catch (SseReader.LimitException expected) { /* Must not be wrapped as a transient transport error. */ }
        finally { oversizedEvents = false; }
        check(client.getObject("/api/session").getBoolean("remote"), "Cancelling SSE closed the whole session"); client.close();
        boolean closed = false; try { client.getObject("/api/session"); } catch (IOException expected) { closed = true; } check(closed, "Closed client reopened");
    }
    private void standaloneDirectStop() throws Exception {
        synchronized (LOCK) {
            tasks.add(task("direct_queued", "direct_fixture", "", "direct", "pending", "Queued Direct turn"));
            tasks.add(task("direct_other_bot", "direct_fixture", "", "direct", "running", "Other Bot"));
            tasks.get(tasks.size() - 1).put("assigned_employee_id", "bot_leader");
            tasks.add(task("direct_loop", "direct_fixture", "", "direct", "running", "Loop must survive"));
            tasks.get(tasks.size() - 1).put("loop", obj("enabled", true));
            tasks.add(task("direct_team", "direct_fixture", "other", "project", "running", "Team must survive"));
        }
        onMain(() -> invokeWith("refreshScope", new Class<?>[]{boolean.class}, true));
        await(() -> field("chat", ChatState.class).tasks.containsKey("direct_queued") && !field("refreshing", Boolean.class));
        int before = count("/api/direct/stop", "POST"); directStopConflict = true;
        onMain(() -> {
            TextView stop = field("stopButton", TextView.class); stop.performClick();
            check(!stop.isEnabled(), "Stop button did not become busy"); stop.performClick();
        });
        await(() -> allText().contains("Not retried") && "cancelled".equals(ChatState.string(field("chat", ChatState.class).tasks.get("direct_queued"), "status")));
        drainWork();
        check(count("/api/direct/stop", "POST") == before + 1, "Direct stop conflict was replayed or multi-task stop fanned out");
        JSONObject body = lastPost("/api/direct/stop").getJSONObject("body");
        check(body.length() == 2 && body.getString("project_id").equals("direct_fixture")
                && body.getString("assigned_employee_id").equals("bot_frontend") && !body.has("conversation_id"), "Standalone Direct stop widened its scope");
        onMain(() -> {
            check(!field("pendingActions", java.util.Set.class).contains("stop") && field("stopButton", TextView.class).isEnabled(), "Conflict left Stop busy");
            check("cancelled".equals(ChatState.string(field("chat", ChatState.class).tasks.get("task_current3"), "status")), "Conflict did not refresh the running target");
        });
        synchronized (LOCK) {
            for (String id : new String[]{"direct_other_bot", "direct_loop", "direct_team"}) check(fixtureTask(id).optString("status").equals("running"), "Direct stop mixed scopes: " + id);
            for (JSONObject request : requests) check(!request.optString("path").endsWith("/cancel"), "Direct stop fell back to per-task cancel");
        }
    }

    private void conversationDirectStop() throws Exception {
        synchronized (LOCK) {
            JSONObject first = task("conv_direct_a", "proj_native", "conv_b", "project", "running", "First Bot turn");
            first.put("mode", "direct").put("assigned_employee_id", "bot_frontend"); tasks.add(first);
            JSONObject switched = task("conv_direct_b", "proj_native", "conv_b", "project", "pending", "Switched Bot turn");
            switched.put("mode", "direct").put("assigned_employee_id", "bot_leader"); tasks.add(switched);
        }
        clickInDrawer("Second conversation");
        await(() -> field("chat", ChatState.class).tasks.containsKey("conv_direct_b"));
        onMain(() -> {
            try {
                Field bot = MainActivity.class.getDeclaredField("botId"), team = MainActivity.class.getDeclaredField("team");
                bot.setAccessible(true); team.setAccessible(true); bot.set(activity, "bot_frontend"); team.set(activity, false);
                invokeNow("updateComposer");
            } catch (Exception error) { throw new RuntimeException(error); }
        });
        int teamStops = count("/api/team/stop", "POST"), directStops = count("/api/direct/stop", "POST");
        onMain(() -> field("stopButton", TextView.class).performClick());
        await(() -> count("/api/direct/stop", "POST") == directStops + 1 && field("chat", ChatState.class).active("conv_b", "bot_frontend", false).isEmpty());
        JSONObject body = lastPost("/api/direct/stop").getJSONObject("body");
        check(body.getString("project_id").equals("proj_native") && body.getString("conversation_id").equals("conv_b")
                && body.getString("assigned_employee_id").equals("bot_frontend"), "Conversation Direct stop fence missing");
        check(count("/api/team/stop", "POST") == teamStops, "Direct-only conversation used team stop");
        synchronized (LOCK) {
            check(fixtureTask("conv_direct_a").getString("status").equals("cancelled") && fixtureTask("conv_direct_b").getString("status").equals("cancelled"), "Bot change escaped conversation stop");
            check(fixtureTask("task_current2").getString("status").equals("running"), "Direct stop touched another conversation");
        }
        openDrawer();
    }

    private static JSONObject fixtureTask(String id) {
        for (JSONObject task : tasks) if (id.equals(task.optString("id"))) return task;
        throw new AssertionError("Missing fixture task " + id);
    }

    private void geometry() throws Exception {
        onMain(() -> {
            Rect rect = new Rect(); View send = field("sendButton", View.class), root = field("root", View.class);
            check(send.getGlobalVisibleRect(rect) && rect.height() >= 40 * getTargetContext().getResources().getDisplayMetrics().density, "Send button clipped by keyboard");
            int[] location = new int[2]; root.getLocationOnScreen(location);
            check(rect.bottom <= location[1] + root.getHeight() - root.getPaddingBottom(), "Composer below IME safe area");
        });
    }
    private void capture(String name) throws Exception {
        onMain(() -> { activity.getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE); android.app.Dialog sheet = field("detailSheet", android.app.Dialog.class); if (sheet != null) sheet.getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE); }); waitForIdleSync(); Thread.sleep(150);
        Bitmap image = getUiAutomation().takeScreenshot();
        try { check(image != null, "Screenshot unavailable"); try (FileOutputStream out = new FileOutputStream(new File(evidence, name + ".png"))) { image.compress(Bitmap.CompressFormat.PNG, 100, out); } }
        finally { if (image != null) image.recycle(); onMain(() -> { activity.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE); android.app.Dialog sheet = field("detailSheet", android.app.Dialog.class); if (sheet != null) sheet.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE); }); }
    }
    private void invoke(String method) throws Exception { onMain(() -> invokeNow(method)); }
    private void invokeWith(String method, Class<?>[] types, Object... args) { try { Method call = MainActivity.class.getDeclaredMethod(method, types); call.setAccessible(true); call.invoke(activity, args); } catch (Exception error) { throw new RuntimeException(error); } }
    private void openDrawer() throws Exception { onMain(() -> invokeWith("openDrawer", new Class<?>[]{boolean.class}, false)); waitForIdleSync(); }
    /** Sidebar rows live in the drawer; the chat header may show the same title, so scope the lookup. */
    private TextView findInDrawer(String value) { View drawer = field("drawer", View.class); View view = drawer == null ? null : find(drawer, value, false); return view instanceof TextView ? (TextView) view : null; }
    private void clickInDrawer(String value) throws Exception {
        await(() -> findInDrawer(value) != null);
        onMain(() -> { View target = findInDrawer(value); while (!target.isClickable() && target.getParent() instanceof View) target = (View) target.getParent(); check(target.performClick(), "Could not click sidebar " + value); });
        waitForIdleSync();
    }
    private void invokeNow(String method) { try { Method call = MainActivity.class.getDeclaredMethod(method); call.setAccessible(true); call.invoke(activity); } catch (Exception error) { throw new RuntimeException(error); } }
    private <T> T field(String name, Class<T> type) { try { Field field = MainActivity.class.getDeclaredField(name); field.setAccessible(true); return type.cast(field.get(activity)); } catch (Exception error) { throw new RuntimeException(error); } }
    private void clickText(String value) throws Exception { await(() -> findText(value) != null); onMain(() -> { View target = findText(value); while (!target.isClickable() && target.getParent() instanceof View) target = (View) target.getParent(); check(target.performClick(), "Could not click " + value); }); waitForIdleSync(); }
    private String localized(String value) { switch (value) { case "Files": return "文件"; case "Bots": return "Bot"; case "Projects": return "项目"; case "Allow once": return "允许一次"; default: return value; } }
    private void clickDescription(String value) throws Exception { onMain(() -> { View view = find(activity.getWindow().getDecorView(), value, true); if (view == null) view = find(activity.getWindow().getDecorView(), localized(value), true); check(view != null, "Missing navigation: " + value); view.performClick(); }); waitForIdleSync(); }
    private TextView findText(String value) { View view = find(activity.getWindow().getDecorView(), value, false); if (view == null) view = find(activity.getWindow().getDecorView(), localized(value), false); return view instanceof TextView ? (TextView) view : null; }
    private static View find(View view, String value, boolean description) {
        if (description ? value.contentEquals(view.getContentDescription() == null ? "" : view.getContentDescription()) : view instanceof TextView && value.contentEquals(((TextView) view).getText())) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) { View child = find(((ViewGroup) view).getChildAt(i), value, description); if (child != null) return child; }
        return null;
    }
    private String allText() { StringBuilder out = new StringBuilder(); collect(activity.getWindow().getDecorView(), out); return out.toString(); }
    private static void collect(View view, StringBuilder out) { if (view instanceof TextView) out.append(((TextView) view).getText()).append('\n'); if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) collect(((ViewGroup) view).getChildAt(i), out); }
    private static boolean containsClass(View view, String name) { if (view.getClass().getName().equals(name)) return true; if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) if (containsClass(((ViewGroup) view).getChildAt(i), name)) return true; return false; }
    private void await(BooleanSupplier condition) throws Exception {
        for (int i = 0; i < 180; i++) { AtomicReference<Boolean> ready = new AtomicReference<>(false); onMain(() -> ready.set(condition.getAsBoolean())); if (ready.get()) return; Thread.sleep(50); }
        throw new AssertionError("Timed out waiting for native UI: " + allText());
    }
    private void onMain(Runnable action) throws Exception { AtomicReference<Throwable> failure = new AtomicReference<>(); runOnMainSync(() -> { try { action.run(); } catch (Throwable error) { failure.set(error); } }); if (failure.get() != null) throw new Exception("Main-thread test failed", failure.get()); }
    private static void check(boolean condition, String message) { if (!condition) throw new AssertionError(message); }
    private static JSONObject obj(Object... values) { JSONObject out = new JSONObject(); try { for (int i = 0; i < values.length; i += 2) out.put((String) values[i], values[i + 1]); } catch (Exception impossible) { throw new RuntimeException(impossible); } return out; }
    private static int count(String path, String method) { synchronized (LOCK) { int count = 0; for (JSONObject request : requests) if (request.optString("path").equals(path) && request.optString("method").equals(method)) count++; return count; } }
    private static JSONObject lastPost(String path) { synchronized (LOCK) { for (int i = requests.size() - 1; i >= 0; i--) if (requests.get(i).optString("path").equals(path) && requests.get(i).optString("method").equals("POST")) return requests.get(i); } throw new AssertionError("No POST " + path); }
    private static JSONObject last(String path) { synchronized (LOCK) { for (int i = requests.size() - 1; i >= 0; i--) if (requests.get(i).optString("path").equals(path)) return requests.get(i); } throw new AssertionError("No request " + path); }
    private static JSONObject task(String id, String project, String conv, String channel, String status, String description) { return obj("id", id, "project_id", project, "conversation_id", conv, "channel", channel, "assigned_employee_id", channel.equals("direct") ? "bot_frontend" : "bot_leader", "mode", channel.equals("direct") ? "direct" : "leader", "status", status, "description", description, "title", description, "created_at", "2026-11-01T10:0" + taskSequence + ":00Z", "run_id", "run_current"); }
    private static void event(String task, String run, String type, String payload) { synchronized (LOCK) { events.add(obj("id", events.size() + 1, "task_id", task, "run_id", run, "type", type, "payload", payload)); LOCK.notifyAll(); } }
    private static void reset() {
        synchronized (LOCK) {
            events.clear(); tasks.clear(); requests.clear(); permission = false; question = false; failWrite = false; revoked = false; taskSequence = 0;
            tasks.add(task("task_old", "proj_native", "conv_a", "project", "completed", "Review the project"));
            event("task_old", "run_old", "run_starting", "bot_leader"); event("task_old", "run_old", "text_delta", "partial");
            event("task_old", "run_old", "task_completed", obj("status", "completed", "summary", "short summary", "reply", "**A native response**\n\nYour project is ready.\n- Native navigation\n- Live updates\n\n`No embedded webpage.`").toString());
            JSONObject member = task("task_member", "proj_native", "conv_a", "project", "completed", "Build the settings screen");
            try { member.put("parent_id", "task_old").put("assigned_employee_id", "bot_frontend").put("mode", "direct"); } catch (Exception impossible) { throw new RuntimeException(impossible); }
            tasks.add(member);
            event("task_member", "run_member", "run_starting", "bot_frontend"); event("task_member", "run_member", "thinking_delta", "Checking the existing layout first.");
            event("task_member", "run_member", "tool_execution_end", obj("type", "tool_execution_end", "toolName", "edit", "toolCallId", "call_m1", "args", obj("path", "app/src/main/Settings.java"), "summary", "", "changes", obj("added", 24, "removed", 3)).toString());
            event("task_member", "run_member", "tool_execution_end", obj("type", "tool_execution_end", "toolName", "bash", "toolCallId", "call_m2", "args", obj("command", "./gradlew testDebugUnitTest"), "summary", "BUILD SUCCESSFUL", "exitCode", 0).toString());
            event("task_member", "run_member", "task_completed", obj("status", "completed", "reply", "Settings screen done.\n\n```java\nfinal class Settings { }\n```\n\n| Check | Result |\n| --- | --- |\n| Unit tests | passed |").toString());
        }
    }
    private static final class FixtureConnection extends HttpsURLConnection {
        private final ByteArrayOutputStream sent = new ByteArrayOutputStream();
        private byte[] response;
        private int status = 200;
        private Feed feed;
        private volatile boolean disconnected;
        FixtureConnection(URL url) { super(url); }
        private void route() throws IOException {
            synchronized (LOCK) {
                if (response != null) return;
                String path = url.getPath(); JSONObject body = ChatState.json(sent.toString());
                requests.add(obj("path", path, "method", getRequestMethod(), "body", body));
                check(!getInstanceFollowRedirects(), "Redirects enabled"); check(getRequestProperty("Authorization") == null, "Raw token sent as Bearer");
                if (path.equals("/api/remote-access/login")) { check(TOKEN.equals(body.optString("token")), "Login token body"); response = obj("csrf", "fixture-csrf", "remote", true).toString().getBytes(StandardCharsets.UTF_8); return; }
                check("botsteam_remote_session=fixture-session".equals(getRequestProperty("Cookie")), "Session cookie missing/unsafe");
                if (!getRequestMethod().equals("GET")) check("fixture-csrf".equals(getRequestProperty("X-Botsteam-CSRF")), "CSRF missing");
                if (revoked) { status = 401; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (path.equals("/api/events") && streamStatus != 0) { status = streamStatus; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (path.equals(failHomePath)) { failHomePath = ""; status = 503; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                Object value = new JSONObject();
                switch (path) {
                    case "/api/session": value = obj("remote", true, "csrf", "fixture-csrf"); break;
                    case "/api/projects": value = new JSONArray().put(obj("id", "proj_native", "name", "Native project", "root_path", "/fixture/project", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend")); break;
                    case "/api/employees": value = new JSONArray().put(obj("id", "bot_leader", "name", "Leader", "role", "Coordinator", "model_id", "fixture-model")).put(obj("id", "bot_frontend", "name", "Frontend", "role", "Mobile engineer", "model_id", "fixture-model")); break;
                    case "/api/conversations": value = new JSONArray().put(obj("id", "conv_a", "project_id", "proj_native", "title", "Native workspace", "turn_count", 1)).put(obj("id", "conv_b", "project_id", "proj_native", "title", "Second conversation", "turn_count", 0)); break;
                    case "/api/direct": value = obj("id", "direct_fixture", "name", "Frontend", "root_path", "", "mode", "direct", "default_employee_id", "bot_frontend"); break;
                    case "/api/direct/attach": value = obj("conversation_id", "conv_attached"); break;
                    case "/api/tasks":
                        if (getRequestMethod().equals("POST")) {
                            taskSequence++; String project = body.optString("project_id"), conv = body.optString("conversation_id");
                            String id = "task_current" + taskSequence; JSONObject created = task(id, project, conv, body.optString("channel"), "running", body.optString("description")); tasks.add(created); value = created; status = 201;
                            event(id, "run_current", "run_starting", body.optString("assigned_employee_id")); event(id, "run_current", "text_delta", "Streaming from the API. ");
                            event(id, "run_current", "thinking_delta", "Inspecting the native implementation.");
                            event(id, "run_current", "tool_execution_end", obj("toolName", "read", "toolCallId", "call_1", "args", obj("path", "README.md"), "summary", "Read complete").toString());
                            permission = taskSequence == 1; question = taskSequence == 1;
                            if (failWrite) { failWrite = false; throw new IOException("Simulated lost response after server acceptance"); }
                        } else { JSONArray filtered = new JSONArray(); String project = url.getQuery().contains("direct_fixture") ? "direct_fixture" : "proj_native"; for (JSONObject task : tasks) if (task.optString("project_id").equals(project)) filtered.put(task); value = filtered; }
                        break;
                    case "/api/events": response = new byte[0]; break;
                    case "/api/permissions": value = permission ? new JSONArray().put(obj("id", "permission_native", "task_id", "task_current1", "run_id", "run_current", "employee_id", "bot_leader", "project_id", "proj_native", "capability", "files", "resource", "/fixture/project", "reason", "Read project files", "status", "pending")) : new JSONArray(); break;
                    case "/api/questions": value = question ? new JSONArray().put(obj("id", "question_native", "task_id", "task_current1", "run_id", "run_current", "employee_id", "bot_leader", "project_id", "proj_native", "conversation_id", "conv_a", "channel", "project", "status", "pending", "question", "Which implementation should we use?", "options", new JSONArray().put(obj("label", "Use existing backend")).put(obj("label", "Stop here")))) : new JSONArray(); break;
                    case "/api/permissions/permission_native/resolve": permission = false; value = obj("ok", true); break;
                    case "/api/questions/question_native/answer": question = false; value = obj("status", "answered"); event("task_current1", "run_current", "text_delta", "Answer recorded. "); break;
                    case "/api/team/stop":
                        check(body.optString("conversation_id").equals("conv_a"), "Team stop widened its scope");
                        for (JSONObject task : tasks) if (!ChatState.terminal(task.optString("status"))) { try { task.put("status", "cancelled"); } catch (Exception ignored) {} event(task.optString("id"), "run_current", "task_cancelled", obj("status", "cancelled", "summary", "Stopped from phone").toString()); }
                        value = obj("ok", true); break;
                    case "/api/direct/stop":
                        check(getRequestMethod().equals("POST"), "Direct stop must be one POST");
                        check(!body.optString("project_id").isEmpty() && !body.optString("assigned_employee_id").isEmpty(), "Direct stop required scope missing");
                        String stopProject = body.optString("project_id"), stopConversation = body.optString("conversation_id");
                        JSONArray stopped = new JSONArray();
                        for (JSONObject task : tasks) {
                            boolean sameProject = stopProject.equals(task.optString("project_id"));
                            boolean root = task.optString("parent_id").isEmpty() && task.optString("mode").equals("direct") && task.isNull("loop");
                            boolean scope = stopConversation.isEmpty() ? task.optString("channel").equals("direct") && task.optString("assigned_employee_id").equals(body.optString("assigned_employee_id"))
                                    : stopConversation.equals(task.optString("conversation_id"));
                            if (sameProject && root && scope && !ChatState.terminal(task.optString("status"))) {
                                try { task.put("status", "cancelled"); } catch (Exception impossible) { throw new AssertionError(impossible); }
                                stopped.put(task.optString("id"));
                            }
                        }
                        // No terminal SSE event: Android must read back state even after a 409.
                        status = directStopConflict ? 409 : 200; directStopConflict = false;
                        value = obj("ok", status == 200, "task_ids", stopped, "error", status == 409 ? "cleanup incomplete" : ""); break;
                    case "/api/files": value = new JSONArray().put("README.md").put("src/main.go"); break;
                    case "/api/file": value = obj("path", "README.md", "content", "# Native file contents\n\nThis content came from the file API.\n", "version", "fixture"); break;
                    case "/api/diff": value = obj("path", "README.md", "diff", "@@ -0,0 +1 @@\n+native diff line", "baseline", "git_head", "additions", 1, "deletions", 0); break;
                    case "/api/redirect": status = 302; break;
                    default: status = 404;
                }
                if (response == null) response = value.toString().getBytes(StandardCharsets.UTF_8);
            }
        }
        @Override public int getResponseCode() throws IOException {
            route();
            CountDownLatch entered = url.getPath().equals("/api/remote-access/login") ? loginEntered : url.getPath().equals("/api/direct/attach") ? attachEntered : null;
            CountDownLatch release = url.getPath().equals("/api/remote-access/login") ? loginRelease : url.getPath().equals("/api/direct/attach") ? attachRelease : null;
            if (entered != null && release != null) {
                entered.countDown();
                try { if (!release.await(5, TimeUnit.SECONDS)) throw new IOException("Fixture response gate timeout"); }
                catch (InterruptedException error) { Thread.currentThread().interrupt(); throw new IOException("Fixture interrupted"); }
            }
            return status;
        }
        @Override public String getContentType() { return url.getPath().equals("/api/events") ? "text/event-stream" : "application/json"; }
        @Override public long getContentLengthLong() { return -1; }
        @Override public OutputStream getOutputStream() { return sent; }
        @Override public InputStream getInputStream() throws IOException {
            if (url.getPath().equals("/api/events") && oversizedEvents) return new java.io.ByteArrayInputStream(("data: " + new String(new char[SseReader.MAX_LINE_BYTES]).replace('\0', 'x')).getBytes(StandardCharsets.UTF_8));
            route(); if (url.getPath().equals("/api/events")) { long after = 0; try { after = Long.parseLong(getRequestProperty("Last-Event-ID")); } catch (Exception ignored) {} feed = new Feed(this, after); return feed; }
            return new java.io.ByteArrayInputStream(response);
        }
        @Override public Map<String, List<String>> getHeaderFields() { return Collections.singletonMap("Set-Cookie", Collections.singletonList(COOKIE)); }
        @Override public void disconnect() { disconnected = true; synchronized (LOCK) { LOCK.notifyAll(); } }
        @Override public boolean usingProxy() { return false; }
        @Override public void connect() {}
        @Override public String getCipherSuite() { return "test-only-no-network"; }
        @Override public Certificate[] getLocalCertificates() { return null; }
        @Override public Certificate[] getServerCertificates() { return new Certificate[0]; }
    }
    private static final class Feed extends InputStream {
        private final FixtureConnection connection;
        private int next, offset;
        private byte[] buffer = new byte[0];
        private boolean ready;
        Feed(FixtureConnection connection, long after) { this.connection = connection; next = (int) after; }
        @Override public int read() throws IOException { byte[] single = new byte[1]; return read(single, 0, 1) < 0 ? -1 : single[0] & 255; }
        @Override public int read(byte[] into, int start, int length) throws IOException {
            synchronized (LOCK) {
                while (offset >= buffer.length && !connection.disconnected) {
                    if (next < events.size()) { JSONObject event = events.get(next++); buffer = ("id: " + next + "\ndata: " + event + "\n\n").getBytes(StandardCharsets.UTF_8); offset = 0; }
                    else if (!ready) { ready = true; buffer = ("event: stream_ready\ndata: {\"after_id\":" + next + "}\n\n").getBytes(StandardCharsets.UTF_8); offset = 0; }
                    else try { LOCK.wait(150); } catch (InterruptedException error) { Thread.currentThread().interrupt(); throw new IOException("Interrupted"); }
                }
                if (connection.disconnected) throw new IOException("Disconnected");
                int count = Math.min(length, buffer.length - offset); System.arraycopy(buffer, offset, into, start, count); offset += count; return count;
            }
        }
    }
}
