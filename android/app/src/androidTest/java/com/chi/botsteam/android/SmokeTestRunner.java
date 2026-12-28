package com.chi.botsteam.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Dialog;
import android.net.Uri;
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
import android.widget.LinearLayout;
import android.widget.ScrollView;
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
    private static volatile boolean permission, question, failWrite, revoked, usageCurrent;
    private static volatile boolean holdUsageSettlement;
    private static volatile JSONArray policy = new JSONArray();
    // Permission/SSH fixtures: one remote project whose reconnect answer is chosen by sshMode.
    private static volatile boolean sshFixture, policyFail, sshConnected, sudoPending;
    private static volatile String sshMode = "ready", sshStage = "";
    private static volatile boolean directStopConflict;
    private static volatile boolean coordinatorEnabled = true;
    private static volatile String frontendFallback = "", frontendFallbackThinking = "";
    private static volatile boolean botSettingsFixture, frontendAutoCompact = true, frontendFallbackFast, loseSettingReply;
    private static volatile String frontendModel = "fixture-model", frontendThinking = "medium";
    private static volatile boolean oversizedEvents;
    private static volatile boolean computerConversation, pickedProject, largeDrawer;
    private static volatile boolean folderCreated, legacyFolders, lostFolder, steerLost, remoteFolder, remoteOpened, gptFast;
    private static int steerSequence;
    // Desktop-parity fixtures: conversation model override (CAS), attachments, continue, context, search, inbox, downloads.
    private static volatile boolean compacted, notifyPending;
    /** Results the fixture computer has seen marked read (v1 inbox receipts). */
    private static final JSONArray notificationReads = new JSONArray();
    private static final String SERVER_ID = "fedcba9876543210fedcba9876543210";
    private static volatile String loopStatus = "active";
    private static volatile int loopRevision = 1;
    private static int convRevision, attachmentSequence, continueSequence;
    private static JSONObject convOverride;
    private static final Map<String, JSONObject> uploaded = new java.util.HashMap<>();
    private static final Map<String, String> attachmentIds = new java.util.HashMap<>();
    private static final String EPOCH = "0123456789abcdef0123456789abcdef";
    private static final byte[] ARTIFACT = new byte[2500];
    private static final byte[] FOLDER_ZIP = {'P', 'K', 3, 4, 20, 0, 0, 0, 8, 0, 'z', 'i', 'p'};
    static { for (int i = 0; i < ARTIFACT.length; i++) ARTIFACT[i] = (byte) (i * 31 + 7); }
    private static volatile int streamStatus;
    /** expireOnce: next authenticated request answers 401 once; loginOffline: login fails as unreachable. */
    private static volatile boolean expireOnce, loginOffline;
    private static final java.util.concurrent.atomic.AtomicInteger offlineLogins = new java.util.concurrent.atomic.AtomicInteger();
    private static volatile String failHomePath = "";
    private static volatile CountDownLatch loginEntered, loginRelease, attachEntered, attachRelease;
    private static volatile CountDownLatch inboxGate, snapshotGate;
    private static volatile FixtureConnection delayedSnapshot;
    private static volatile boolean scopedFixture, failQuestions;
    /** A newer computer: bounded task pages, plan-first drafts and sidebar status (boundedHistory scenario only). */
    private static volatile boolean pagedFixture;
    private static int taskSequence;
    private Activity activity;
    private boolean connectionOnly;
    private File evidence;

    private Bundle arguments;
    @Override public void onCreate(Bundle args) { arguments = args; connectionOnly = args != null && "true".equals(args.getString("connectionOnly")); super.onCreate(args); start(); }
    private static JSONObject fixtureGpt() { return obj("id", "bot_gpt", "name", "GPT Builder", "role", "backend", "provider_id", "cpa", "model_id", "gpt-5.5", "thinking_level", "medium", "fast_mode", gptFast, "fast_mode_supported", true); }
    private static JSONObject fixtureFrontend() {
        JSONObject bot = obj("id", "bot_frontend", "name", "Frontend", "role", "Mobile engineer", "provider_id", "cpa", "model_id", frontendModel, "thinking_level", frontendThinking, "enabled", true,
                "fallback_provider_id", frontendFallback.isEmpty() ? "" : "cpa", "fallback_model_id", frontendFallback);
        if (botSettingsFixture) try { bot.put("auto_compact", frontendAutoCompact).put("fallback_fast_mode_supported", frontendFallback.equals("gpt-5.5")).put("fallback_fast_mode", frontendFallbackFast)
                .put("fallback_thinking_level", frontendFallbackThinking); }
        catch (org.json.JSONException impossible) { throw new AssertionError(impossible); }
        return bot;
    }
    private static JSONObject fixtureCoordinator() { return obj("id", "bot_leader", "name", "Leader", "role", "leader", "provider_id", "cpa", "model_id", "fixture-model", "thinking_level", "medium", "enabled", coordinatorEnabled, "preset_copy", obj("summary", obj("zh", "安排团队交接。", "en", "Coordinates team handoffs."))); }
    private void roleAvailability() throws Exception {
        boolean zh = getTargetContext().getResources().getBoolean(R.bool.ui_chinese);
        String title = zh ? "成员启用状态" : "Member availability", fallback = zh ? "备用模型 · " : "Fallback model · ";
        String off = zh ? "关闭" : "Off", disable = zh ? "停用" : "Disable", activate = zh ? "启用" : "Enable";
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab();
        clickInDrawer("Native workspace"); await(() -> allText().contains("A native response"));
        onMain(() -> field("composer", EditText.class).setText("preserve this draft"));
        for (boolean enable : new boolean[]{false,true}) {
            onMain(() -> invokeWith("showPanel", new Class<?>[]{String.class}, "settings"));
            onMain(() -> invokeWith("openAvailability", new Class<?>[]{String.class}, title));
            String action = enable ? activate : disable;
            await(() -> inDialog("availabilitySheet", action) != null);
            String current = enable ? "cpa / fixture-fast" : off, next = enable ? off : "fixture-fast · cpa", after = enable ? off : "cpa / fixture-fast";
            onMain(() -> {
                View toggle = inDialog("availabilitySheet", fallback + current); check(toggle != null && toggle.performClick(), "Fallback control unavailable");
                LinearLayout rows = (LinearLayout) toggle.getParent(); View choices = rows.getChildAt(rows.indexOfChild(toggle) + 1);
                check(find(choices, "fixture-model · cpa", false) == null && find(choices, "GPT Builder", false) == null, "Primary model or another Bot offered as fallback");
                View choice = find(choices, next, false); check(choice != null, "Missing fallback option");
                while (!choice.isClickable() && choice.getParent() instanceof View) choice = (View) choice.getParent();
                check(choice.performClick(), "Fallback option unavailable");
            });
            await(() -> inDialog("availabilitySheet", fallback + after) != null && frontendFallback.equals(enable ? "" : "fixture-fast"));
            onMain(() -> check(inDialog("availabilitySheet", action).performClick(), "Role control unavailable"));
            await(() -> { View v = inDialog("availabilitySheet", enable ? disable : activate); return coordinatorEnabled == enable && v != null && v.isEnabled(); });
            onMain(() -> field("availabilitySheet", Dialog.class).dismiss()); invoke("closePanel");
            onMain(() -> { check(field("sendButton", View.class).isEnabled() == enable, "Incorrect composer admission"); check(field("composer", EditText.class).getText().toString().equals("preserve this draft"), "Toggle lost draft"); });
            if (!enable) { int before = count("/api/tasks", "POST"); invoke("send"); check(count("/api/tasks", "POST") == before, "Disabled coordinator accepted a task"); }
        }
        check(count("/api/employees/bot_leader", "POST") == 2, "Unexpected writes");
        check(count("/api/employees/bot_frontend", "POST") == 2, "Unexpected fallback writes");
    }
    private void settingsAcceptance(boolean zh) throws Exception {
        botSettingsFixture = true; frontendFallback = "gpt-5.5"; usageCurrent = true;
        String appearance = zh ? "外观" : "Appearance", interaction = zh ? "聊天与交互" : "Chat & interaction";
        String models = zh ? "模型与角色" : "Models & roles", settings = zh ? "设置" : "Settings";
        String preview = zh ? "修改已完成，相关检查通过。" : "The change is ready and the relevant checks passed.";
        String draft = "keep this settings draft", employeePath = "/api/employees/bot_frontend";
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab();
        clickInDrawer("Native workspace"); await(() -> allText().contains("A native response") && !field("usageLines", java.util.Map.class).isEmpty());
        ApiClient connected = field("api", ApiClient.class);
        await(() -> allText().contains("115 tok/s"));
        waitForIdleSync();
        onMain(() -> {
            TextView line = (TextView) field("usageLines", java.util.Map.class).get("task_old");
            check(line.getText().toString().contains("93%") && line.getLayout() != null, "Round usage missing");
            for (int i = 0; i < line.getLineCount(); i++) check(line.getLayout().getEllipsisCount(i) == 0, "Round usage was truncated");
            int width = Math.round(230 * line.getResources().getDisplayMetrics().density);
            android.text.Layout narrow = android.text.StaticLayout.Builder.obtain(line.getText(), 0, line.length(), line.getPaint(), width)
                    .setBreakStrategy(android.text.Layout.BREAK_STRATEGY_SIMPLE).build();
            check(narrow.getLineCount() > 1, "Narrow usage layout did not wrap");
            for (int i = 0; i < narrow.getLineCount(); i++) check(narrow.getLineWidth(i) <= width + 1, "Usage overflow on a narrow screen");
            for (String metric : new String[]{"2.72M tokens", zh ? "缓存 93%" : "cache 93%", "115 tok/s"}) {
                int start = line.getText().toString().indexOf(metric);
                check(start >= 0 && narrow.getLineForOffset(start) == narrow.getLineForOffset(start + metric.length() - 1), "Split metric: " + metric);
            }
        });
        capture("settings-round-usage");
        onMain(() -> field("composer", EditText.class).setText(draft));
        openDrawer(); clickDescription(settings); await(() -> inPanel(models) != null); capture("settings-home");
        clickText(appearance); await(() -> inPanel(preview) != null);
        float textSize = inPanel(preview).getTextSize(), codeSize = inPanel("go test ./…").getTextSize();
        clickDescription(zh ? "聊天字号 · 大" : "Chat text size · Large");
        onMain(() -> check(inPanel(preview).getTextSize() > textSize && inPanel("go test ./…").getTextSize() == codeSize, "Chat size also changed code"));
        clickDescription(zh ? "代码字号 · 小" : "Code text size · Small");
        onMain(() -> check(inPanel("go test ./…").getTextSize() < codeSize, "Code size did not change"));
        clickDescription(zh ? "主题 · 夜间" : "Theme · Night");
        capture("settings-appearance");
        invoke("goBack"); await(() -> inPanel(models) != null); clickText(interaction);
        onMain(() -> inPanel(zh ? "折叠长回复" : "Fold long replies").performClick());
        onMain(() -> inPanel(zh ? "聊天中显示本轮用量" : "Show round usage in chat").performClick());
        capture("settings-chat");
        onMain(() -> {
            NativeUi local = new NativeUi(activity);
            check(!local.reading.foldLong && !local.reading.showUsage && local.reading.chatSize == 2 && local.reading.codeSize == 0 && local.dark, "Preferences not persisted");
            check(field("usageLines", java.util.Map.class).isEmpty(), "Chat still shows usage when disabled");
            check(field("api", ApiClient.class) == connected && field("composer", EditText.class).getText().toString().equals(draft), "Settings switched the session or erased the draft");
        });
        check(count(employeePath, "POST") == 0 && count("/api/tasks", "POST") == 0, "Phone preferences wrote to the host");
        invoke("goBack"); clickText(models);
        String model = zh ? "默认模型与推理" : "Default model & reasoning";
        String reasoning = MobileFeatures.thinkingLabel("medium", zh);
        await(() -> inDialog("availabilitySheet", model) != null); capture("settings-bots");
        onMain(() -> tap(find(field("availabilitySheet", Dialog.class).getWindow().getDecorView(), "Frontend · " + model + ": fixture-model · " + reasoning, true)));
        await(() -> inDialog("modelSheet", "fixture-fast") != null); capture("settings-bot-model");
        onMain(() -> tap(inDialog("modelSheet", "fixture-fast")));
        await(() -> frontendModel.equals("fixture-fast") && inDialog("availabilitySheet", model) != null);
        check(frontendThinking.equals("off") && count(employeePath, "POST") == 1 && count("/api/conversations/conv_a/model", "POST") == 0, "Defaults did not stay scoped to the selected Bot/model");
        String compact = zh ? "自动压缩上下文 · " : "Auto-compact context · ";
        String fast = zh ? "备用 GPT 快速模式 · " : "Fallback GPT Fast · ";
        String on = zh ? "开启" : "On", off = zh ? "关闭" : "Off";
        onMain(() -> tap(inDialog("availabilitySheet", compact + on)));
        await(() -> !frontendAutoCompact && inDialog("availabilitySheet", compact + off) != null);
        loseSettingReply = true;
        onMain(() -> tap(inDialog("availabilitySheet", fast + off)));
        await(() -> inDialog("availabilitySheet", zh ? "未确认保存结果。请关闭并重新打开此面板核对，不会自动重试。" : "Save not confirmed. Close and reopen this panel to check. Nothing was retried.") != null);
        check(frontendFallbackFast && count(employeePath, "POST") == 3, "Lost setting reply was replayed or never applied");
        onMain(() -> field("availabilitySheet", Dialog.class).dismiss()); clickText(models);
        await(() -> inDialog("availabilitySheet", fast + on) != null);
        fallbackReasoning(zh, models, employeePath);
        onMain(() -> field("availabilitySheet", Dialog.class).dismiss());
        invoke("goBack");
        onMain(() -> check(field("composer", EditText.class).getText().toString().equals(draft), "Bot settings erased the draft"));
    }
    /** The fallback model has its OWN reasoning level: sent with a new fallback model, alone from chips, never the primary's. */
    private void fallbackReasoning(boolean zh, String models, String employeePath) throws Exception {
        String title = zh ? "备用模型 · " : "Fallback model · ", reasoning = zh ? " · 推理 " : " · Reasoning ";
        String medium = MobileFeatures.thinkingLabel("medium", zh), high = MobileFeatures.thinkingLabel("high", zh);
        String chip = "Frontend · " + (zh ? "备用模型推理强度 " : "Fallback reasoning "), unlisted = title + "cpa / gpt-5.5" + reasoning + MobileFeatures.thinkingLabel("", zh);
        String fixture = title + "cpa / fixture-model" + reasoning;
        int writes = count(employeePath, "POST");
        await(() -> inDialog("availabilitySheet", unlisted) != null);
        onMain(() -> {
            View toggle = inDialog("availabilitySheet", unlisted); tap(toggle);
            LinearLayout rows = (LinearLayout) toggle.getParent(); View choices = rows.getChildAt(rows.indexOfChild(toggle) + 1);
            tap(find(choices, "fixture-model · cpa", false));
        });
        await(() -> frontendFallback.equals("fixture-model") && inDialog("availabilitySheet", fixture + medium) != null);
        check(frontendFallbackThinking.equals("medium"), "New fallback model did not get its own default level");
        onMain(() -> {
            View sheet = field("availabilitySheet", Dialog.class).getWindow().getDecorView();
            check(find(sheet, chip + medium + " ✓", true) != null, "Fallback reasoning chips missing");
            tap(find(sheet, chip + high, true));
        });
        await(() -> frontendFallbackThinking.equals("high") && inDialog("availabilitySheet", fixture + high) != null);
        // A legacy empty level shows the fallback model's effective default, and any level is one tap away.
        frontendFallbackThinking = "";
        onMain(() -> field("availabilitySheet", Dialog.class).dismiss()); clickText(models);
        await(() -> inDialog("availabilitySheet", fixture + (zh ? "默认(" + medium + ")" : "Default (" + medium + ")")) != null);
        onMain(() -> {
            View sheet = field("availabilitySheet", Dialog.class).getWindow().getDecorView();
            check(find(sheet, chip + medium + " ✓", true) != null, "Legacy fallback level did not show the model default");
            tap(find(sheet, chip + high, true));
        });
        await(() -> frontendFallbackThinking.equals("high") && inDialog("availabilitySheet", fixture + high) != null);
        check(count(employeePath, "POST") == writes + 3, "Unexpected fallback reasoning writes");
    }
    private static void tap(View view) {
        while (view != null && !view.isClickable() && view.getParent() instanceof View) view = (View) view.getParent();
        check(view != null && view.isEnabled() && view.performClick(), "Setting unavailable");
    }

    /**
     * A newer computer: the chat opens on its latest 20 turns with "N earlier turns", one tap loads the
     * rest in place; a plan waiting for approval is decided once from its card; Recent rows carry status.
     */
    private void boundedHistory() throws Exception {
        pagedFixture = true;
        synchronized (LOCK) {
            for (int n = 2; n <= 27; n++) {
                JSONObject turn = task(String.format("task_page_%02d", n), "proj_native", "conv_a", "project", "completed", String.format("Paged request %02d", n));
                put(turn, "created_at", String.format("2026-11-02T10:%02d:00Z", n));
                tasks.add(turn);
            }
            JSONObject plan = task("task_plan", "proj_native", "conv_a", "project", "running", "Plan the release");
            put(plan, "created_at", "2026-11-02T11:00:00Z"); put(plan, "phase", "awaiting_confirmation"); put(plan, "plan_first", true); put(plan, "plan_state", "awaiting_confirmation");
            tasks.add(plan);
        }
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab();
        clickInDrawer("Native workspace");
        String earlier = "8 earlier turns · Load earlier";
        await(() -> findText("Paged request 27") != null && findText(earlier) != null);
        String first = last("/api/tasks").optString("query");
        check(param(first, "tail_roots").equals("20") && param(first, "conversation_id").equals("conv_a") && param(first, "before_root_id").isEmpty(), "First read was not bounded: " + first);
        check(findText("Paged request 08") == null && findText("Paged request 09") != null, "Window is not the latest 20 turns");
        // Plan-first: the waiting root is decided from its card, never steered.
        await(() -> findText("Confirm and run") != null && findText("Confirm and run").isEnabled());
        onMain(() -> check(field("chat", ChatState.class).steerRoot("conv_a", "", false) == null, "A plan waiting for approval is steerable"));
        capture("bounded-plan");
        onMain(() -> tap(findText("Confirm and run")));
        await(() -> count("/api/tasks/task_plan/plan/decision", "POST") == 1 && findText("Confirm and run") == null);
        // Load earlier keeps the reading position and fills in the remaining turns.
        onMain(() -> field("messageScroll", android.widget.ScrollView.class).scrollTo(0, 0)); waitForIdleSync();
        onMain(() -> tap(findText(earlier)));
        await(() -> findText("Paged request 02") != null && findText(earlier) == null);
        String more = last("/api/tasks").optString("query");
        check(param(more, "before_root_id").equals("task_page_09") && param(more, "tail_roots").equals("20"), "Earlier page anchor: " + more);
        onMain(() -> check(field("chat", ChatState.class).turnNumber("task_page_09") == 9, "Turn numbers are not absolute"));
        capture("bounded-loaded");
        // Sidebar status from include_status=1.
        openDrawer(); clickTab("Recent");
        await(() -> findInDrawer("Second conversation") != null);
        onMain(() -> {
            View row = DrawerViews.clickable(findInDrawer("Second conversation"));
            check(String.valueOf(row.getContentDescription()).endsWith("Needs your approval"), "Recent status dot missing: " + row.getContentDescription());
        });
        check(param(last("/api/conversations/recent").optString("query"), "include_status").equals("1"), "Recent status was not requested");
        await(() -> findInDrawer("Running · 1") != null);
        capture("bounded-recent");
        onMain(() -> tap(findInDrawer("Running · 1")));
        await(() -> findInDrawer("Second conversation") == null && findInDrawer("Running") != null);
        pagedFixture = false;
    }
    /** The bounded task page the newer computer answers for {@code tail_roots} queries (whole root turns). */
    private static JSONObject pageOf(String query) {
        String project = param(query, "project_id"), conv = param(query, "conversation_id");
        java.util.List<JSONObject> roots = new java.util.ArrayList<>();
        for (JSONObject task : tasks) if (task.optString("project_id").equals(project) && task.optString("conversation_id").equals(conv) && task.optString("parent_id").isEmpty()) roots.add(task);
        roots.sort(java.util.Comparator.comparing((JSONObject t) -> t.optString("created_at")).thenComparing(t -> t.optString("id")));
        java.util.List<String> ids = new java.util.ArrayList<>(); for (JSONObject root : roots) ids.add(root.optString("id"));
        int n = Integer.parseInt(param(query, "tail_roots")), size = roots.size(), start, end;
        String before = param(query, "before_root_id"), after = param(query, "after_root_id"), around = param(query, "around_task_id");
        if (!before.isEmpty()) { end = ids.indexOf(before); start = Math.max(0, end - n); }
        else if (!after.isEmpty()) { start = ids.indexOf(after) + 1; end = Math.min(size, start + n); }
        else if (!around.isEmpty()) {
            String root = around; for (JSONObject task : tasks) if (task.optString("id").equals(around) && !task.optString("parent_id").isEmpty()) root = task.optString("parent_id");
            start = Math.max(0, ids.indexOf(root) - (n - 1) / 2); end = Math.min(size, start + n);
        } else { end = size; start = Math.max(0, end - n); }
        java.util.Set<String> chosen = new java.util.HashSet<>(ids.subList(start, end));
        JSONArray out = new JSONArray(), active = new JSONArray();
        for (JSONObject task : tasks) {
            if (!task.optString("project_id").equals(project) || !task.optString("conversation_id").equals(conv)) continue;
            String id = task.optString("id"), parent = task.optString("parent_id");
            if (chosen.contains(parent.isEmpty() ? id : parent)) out.put(task);
            if (!ChatState.terminal(task.optString("status"))) active.put(id);
        }
        return obj("tasks", out,
                "page", obj("first_root_id", ids.get(start), "last_root_id", ids.get(end - 1), "anchor_root_id", "", "root_count", end - start, "first_ordinal", start + 1, "has_before", start > 0, "has_after", end < size),
                "scope", obj("latest_root_id", ids.get(size - 1), "total_roots", size, "has_team_history", true, "active_task_ids", active, "cleanup_task_ids", new JSONArray()));
    }
    private static JSONObject planDraft(String state) {
        JSONArray steps = new JSONArray().put(obj("key", "build", "title", "Build the release", "assigned_employee_id", "bot_frontend"))
                .put(obj("key", "check", "title", "Check the release", "assigned_employee_id", "bot_leader", "read_only", true));
        return obj("root_task_id", "task_plan", "project_id", "proj_native", "conversation_id", "conv_a", "draft_id", "draft_1", "revision", 1, "plan_digest", "digest_1",
                "state", state, "plan", obj("summary", "Two steps for the release.", "tasks", steps), "history", new JSONArray(),
                "allowed_actions", state.equals("awaiting_confirmation") ? new JSONArray().put("approve").put("revise").put("cancel") : new JSONArray());
    }
    private void chatReadAcceptance(boolean scoped) throws Exception {
        scopedFixture = scoped;
        synchronized (LOCK) {
            tasks.add(task("task_b", "proj_native", "conv_b", "project", "running", "B only request").put("assigned_employee_id", "bot_frontend"));
            event("task_b", "run_b", "text_delta", "B only reply");
            tasks.add(task("task_current1", "proj_native", "conv_a", "project", "running", "Fixture pending turn"));
            permission = question = true;
        }
        inboxGate = new CountDownLatch(1);
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab();
        clickInDrawer("Native workspace");
        try {
            await(() -> allText().contains("A native response") && count("/api/questions", "GET") > 0);
            check(!allText().contains("B only reply") && !field("chat", ChatState.class).questions.confirmed, "Wrong scope or slow questions gated transcript");
        } finally { inboxGate.countDown(); inboxGate = null; }
        await(() -> findText("Allow once") != null && findText("Which implementation should we use?") != null);
        ChatState a = field("chat", ChatState.class); long cursorA = a.cursor;
        check(cursorA > 0 && a.tasks.containsKey("task_member") && !a.tasks.containsKey("task_b"), "Member/legacy snapshot isolation");
        String query = last("/api/events").optString("query");
        check(param(query, "conversation_id").equals("conv_a") && param(query, "after_id").equals("0") && param(query, "project_updates").equals("1"), "Cold event scope");
        check(param(last("/api/tasks").optString("query"), "conversation_id").equals("conv_a"), "Cold task scope");
        int inboxReads = count("/api/questions", "GET");
        openDrawer(); projectsTab();
        clickInDrawer("Second conversation"); await(() -> allText().contains("B only reply") && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        check(param(last("/api/events").optString("query"), "after_id").equals("0") && !allText().contains("A native response") && findText("Allow once") == null, "Cross-scope cursor, text or action leak");
        check(count("/api/questions", "GET") == inboxReads, "Switch duplicated project inbox");
        if (scoped) { openDrawer(); projectsTab(); }
        int statusBefore = count("/api/status", "GET");
        long cursorB = field("chat", ChatState.class).cursor;
        event("task_old", "run_old", "text_delta", "after A left");
        if (scoped) { await(() -> count("/api/status", "GET") > statusBefore); check(field("chat", ChatState.class).cursor == cursorB, "Named project hint advanced transcript"); }
        openDrawer(); projectsTab();
        clickInDrawer("Native workspace"); await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE && allText().contains("A native response"));
        check(field("chat", ChatState.class) == a && param(last("/api/events").optString("query"), "after_id").equals(String.valueOf(cursorA)), "Reopen did not resume A's own cursor and projection");
        failQuestions = true; onMain(() -> invokeWith("refreshScope", new Class<?>[]{boolean.class}, true));
        await(() -> a.questions.failed && findText("Which implementation should we use?") != null);
        JSONObject stale = a.questions.rows.get("question_native");
        onMain(() -> {
            check(findText("Allow once").isEnabled() && !findText("Custom answer").isEnabled(), "Failure disabled the wrong lane");
            invokeWith("answer", new Class<?>[]{JSONObject.class, JSONObject.class}, stale, obj("choice_index", 0));
        });
        check(count("/api/questions/question_native/answer", "POST") == 0, "Stale prompt submitted");
        failQuestions = false; clickText("Questions not synced · Tap to retry"); await(() -> a.questions.confirmed && findText("Custom answer").isEnabled());
        question = false; onMain(() -> invokeWith("refreshScope", new Class<?>[]{boolean.class}, true));
        await(() -> findText("Which implementation should we use?") == null);
        check(findText("Allow once") != null, "Empty questions erased permissions");
        if (scoped) checkReassignedContinuation();
        openDrawer(); botsTab(); await(() -> findInDrawer("Frontend") != null);
        check(!a.tasks.containsKey("task_b"), "Drawer's full task list replaced scoped transcript");
    }
    private void checkReassignedContinuation() throws Exception {
        String id = "task_current1", route = "/api/tasks/" + id + "/retry";
        synchronized (LOCK) {
            for (JSONObject t : tasks) if (id.equals(t.optString("id"))) {
                t.put("status", "failed").put("created_at", "2026-11-01T23:59:30Z").put("control", obj("revision", 4));
            }
            JSONArray items = new JSONArray().put(obj("path", "src/app.go", "status", "ok", "lines", "4-16, 32"))
                    .put(obj("path", "src/actions.go", "status", "error"));
            event(id, "run_current", "run_starting", "bot_leader");
            event(id, "run_current", "tool_execution_end", obj("type", "tool_execution_end", "toolName", "read_batch", "toolCallId", "batch1", "batchItems", 2, "batchComplete", 1, "toolItems", items).toString());
            event(id, "run_current", "task_failed", obj("status", "failed", "summary", "Interrupted by a provider error").toString());
        }
        onMain(() -> invokeWith("refreshScope", new Class<?>[]{boolean.class}, true));
        await(() -> findText("Continue") != null && field("chat", ChatState.class).runs.containsKey(id + ":run_current"));
        onMain(() -> invokeWith("activityDetails", new Class<?>[]{String.class}, id + ":run_current"));
        await(() -> inDialog("detailSheet", "Batch read") != null);
        onMain(() -> tap(inDialog("detailSheet", "Batch read")));
        await(() -> inDialog("detailSheet", "src/app.go · L4-16, 32") != null && inDialog("detailSheet", "Failed") != null);
        capture("batch-read"); invoke("closeDetail");
        onMain(() -> { invokeWith("chooseExplicitTarget", new Class<?>[]{String.class}, "bot_frontend"); invokeNow("followConversationTarget"); });
        clickText("Continue");
        await(() -> count(route, "POST") == 1 && !field("continueBusy", Boolean.class));
        JSONObject request = lastPost(route).getJSONObject("body");
        check(request.optInt("revision") == 4 && "bot_frontend".equals(request.optString("assigned_employee_id")), "Wrong continuation target");
        await(() -> !field("team", Boolean.class) && "bot_frontend".equals(field("botId", String.class)) && allText().contains("Continued and finished."));
        capture("switched-bot");
    }

    @Override public void onStart() {
        Bundle result = new Bundle();
        String shots = arguments == null ? null : arguments.getString("shots");
        if (shots != null) {
            // Visual walkthrough only: offline fixture server on a private LAN address, no URL fixtures.
            try { result.putString("stream", "\n" + new RedesignShots(this, shots, arguments.getString("origin", "http://10.0.2.2:8765"), arguments.getString("lang")).run() + "\n"); finish(Activity.RESULT_OK, result); }
            catch (Throwable failure) { result.putString("stream", "\nFAILED: " + android.util.Log.getStackTraceString(failure)); finish(Activity.RESULT_CANCELED, result); }
            return;
        }
        try {
            String language = arguments == null ? null : arguments.getString("localization");
            check(getTargetContext().getResources().getBoolean(R.bool.ui_chinese) == "zh".equals(language), "Set the emulator app locale to the requested test language first");
            evidence = new File(getTargetContext().getFilesDir(), "native-acceptance"); check(evidence.mkdirs() || evidence.isDirectory(), "Evidence directory");
            encryption(); projection();
            // Simulate first launch, even when the previous instrumentation run ended on Bots.
            getTargetContext().getSharedPreferences("sidebar", 0).edit().remove("tab").commit();
            URL.setURLStreamHandlerFactory(protocol -> "https".equals(protocol) ? new URLStreamHandler() {
                @Override protected URLConnection openConnection(URL url) { return new FixtureConnection(url); }
            } : null);
            reset(); transport(); reset();
            new CredentialStore(getTargetContext()).clear(); new DraftStore(getTargetContext()).clear();
            boolean settingsOnly = arguments != null && "true".equals(arguments.getString("settings"));
            if (settingsOnly) {
                getTargetContext().getSharedPreferences("botsteam_reading", 0).edit().clear().apply();
                NativeUi.setThemeMode(getTargetContext(), NativeUi.THEME_SYSTEM);
            }
            // The one-time notification permission request must not cover the suite screens.
            AppNotifications.prefs(getTargetContext()).edit().putBoolean(AppNotifications.ASKED, true).commit();
            activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            await(() -> field("connectButton", TextView.class).isEnabled()); capture("00-connect");
            if (arguments != null && ("true".equals(arguments.getString("reconnectReads")) || "true".equals(arguments.getString("offlineStart")))) {
                boolean offline = "true".equals(arguments.getString("offlineStart"));
                reconnectReads(offline); onMain(activity::finish); activity = null;
                result.putString("stream", offline ? "\nOK: first default network after offline launch resumed the original chat.\n" : "\nOK: blocked reads, duplicate network callbacks, foreground recovery, memory pressure and draft retention passed.\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("workQuality"))) {
                workQuality("zh".equals(language)); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: code wrap, dispatch focus, execution filters and parallel updates passed.\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("readingPosition"))) {
                onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
                readingPosition(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: long history restored on the first frame.\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("chatStream"))) {
                chatStream("zh".equals(language)); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: streaming, reading anchor, jump to latest and queued work passed.\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("steerFollowup"))) {
                steerFollowup("zh".equals(language)); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Steer follow-up and foreground replay passed.\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("mobileParity"))) {
                mobileParity(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Mobile recovery, local paste, accepted-but-lost receipt and later SSE passed.\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("drawerPerformance"))) {
                String stats = drawerPerformance(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: " + stats + "\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && arguments.getString("chatRead") != null) {
                chatReadAcceptance("scoped".equals(arguments.getString("chatRead"))); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: chat read acceptance " + arguments.getString("chatRead") + "\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("boundedHistory"))) {
                boundedHistory(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: bounded history, plan approval and sidebar status passed.\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("roleAvailability"))) {
                roleAvailability(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: role availability passed\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("transferKeepAlive"))) {
                transferKeepAlive();
                result.putString("stream", "\nOK: download keep-alive foreground service started, updated and stopped.\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("thoughtTimeline"))) {
                thoughtTimeline(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: thought chronology, timestamps, replay and independent expansion.\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (settingsOnly) {
                settingsAcceptance("zh".equals(language)); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Native Android settings acceptance passed\n"); finish(Activity.RESULT_OK, result); return;
            }
            if (language != null) {
                localization("zh".equals(language)); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Native Android localization passed: " + language + "\n");
                finish(Activity.RESULT_OK, result); return;
            }
            if (arguments != null && "true".equals(arguments.getString("providerOnly"))) {
                providerChat(); onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Native Android provider chat acceptance passed (fixture SSE).\n");
                finish(Activity.RESULT_OK, result); return;
            }
            connectionImportsAndRestore();
            connectionEdges();
            onMain(() -> {
                check(!containsClass(activity.getWindow().getDecorView(), "android.webkit.WebView"), "WebView is embedded");
                check((activity.getWindow().getAttributes().flags & WindowManager.LayoutParams.FLAG_SECURE) != 0, "Secure window missing");
                EditText url = field("urlInput", EditText.class); url.setText("http://localhost:8099"); field("tokenInput", EditText.class).setText(TOKEN);
                field("connectButton", TextView.class).performClick(); check(url.getError() != null, "HTTP UI rejection missing");
                url.setText(ORIGIN.substring("https://".length())); field("connectButton", TextView.class).performClick(); // bare host → HTTPS
            });
            projectsTab(); await(() -> findInDrawer("Native workspace") != null);
            onMain(() -> check(ORIGIN.equals(field("api", ApiClient.class).origin()), "Bare host did not become the HTTPS origin"));
            checkDrawerProjectPaths();
            clickInDrawer("Native workspace"); await(() -> allText().contains("A native response")); Thread.sleep(300); capture("02-chat");
            wideContent();
            connectionLifecycle();
            if (connectionOnly) {
                onMain(activity::finish); activity = null;
                result.putString("stream", "\nOK: Native Android connection acceptance passed (fixtures, not real TLS).\n");
                finish(Activity.RESULT_OK, result); return;
            }
            check(!allText().contains("**A native response**"), "Markdown did not render natively");
            onMain(() -> field("composer", EditText.class).setText("draft in first conversation"));
            invoke("goBack"); projectsTab(); clickInDrawer("Second conversation"); await(() -> field("composer", EditText.class) != null);
            onMain(() -> check(field("composer", EditText.class).length() == 0, "Draft leaked into another conversation"));
            invoke("goBack"); projectsTab(); clickInDrawer("Native workspace");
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
            steeringAcceptance("task_current1");
            JSONObject answer = last("/api/questions/question_native/answer").getJSONObject("body");
            check(answer.getInt("choice_index") == 0 && answer.getString("run_id").equals("run_current") && answer.getString("task_id").startsWith("task_current"), "Question identity/choice contract");
            onMain(() -> {
                EditText composer = field("composer", EditText.class); composer.setText("keyboard draft"); composer.requestFocus();
                ((InputMethodManager) activity.getSystemService(Activity.INPUT_METHOD_SERVICE)).showSoftInput(composer, InputMethodManager.SHOW_IMPLICIT);
            });
            Thread.sleep(1000); geometry(); capture("05-keyboard");
            // Repeated renders and a taller composer re-pin without animation and never steal the composer's focus.
            for (int i = 0; i < 6; i++) {
                final boolean force = i == 0;
                onMain(() -> invokeWith("renderMessages", new Class<?>[]{boolean.class}, force));
                if (i == 2) onMain(() -> field("composer", EditText.class).append("\nsecond line\nthird line"));
                waitForIdleSync(); Thread.sleep(120);
                onMain(() -> check(field("composer", EditText.class).hasFocus(), "Transcript render stole composer focus"));
            }
            onMain(() -> {
                ScrollView scroll = field("messageScroll", ScrollView.class); LinearLayout list = field("timeline", LinearLayout.class);
                int end = Math.max(0, list.getHeight() + scroll.getPaddingTop() + scroll.getPaddingBottom() - scroll.getHeight());
                check(Math.abs(scroll.getScrollY() - end) <= 2, "Transcript not pinned to the latest line: " + scroll.getScrollY() + " vs " + end);
                check(field("composer", EditText.class).getText().toString().endsWith("third line"), "Typing was lost during renders");
            });
            onMain(() -> ((InputMethodManager) activity.getSystemService(Activity.INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(field("composer", EditText.class).getWindowToken(), 0));
            onMain(() -> field("stopButton", TextView.class).performClick()); await(() -> count("/api/team/stop", "POST") == 1);
            check(last("/api/team/stop").getJSONObject("body").getString("conversation_id").equals("conv_a"), "Stop omitted conversation fence");
            await(() -> allText().contains("Stopped") || allText().contains("已停止"));
            usageAcceptance();
            failWrite = true;
            onMain(() -> { field("composer", EditText.class).setText("preserve after lost response"); field("sendButton", View.class).performClick(); });
            await(() -> allText().contains("was not resent") || allText().contains("没有自动重发")); Thread.sleep(400);
            check(count("/api/tasks", "POST") == 2, "Ambiguous write was replayed");
            onMain(() -> check(field("composer", EditText.class).getText().toString().equals("preserve after lost response"), "Failed send erased draft"));
            invoke("goBack"); clickDescription("Files"); await(() -> findText("README.md") != null); Thread.sleep(200); capture("06-files"); clickText("README.md");
            await(() -> allText().contains("Native file contents")); Thread.sleep(200); capture("07-file"); clickText("Diff"); await(() -> allText().contains("+native diff line")); capture("08-diff");
            invoke("goBack"); onMain(() -> check(field("panel", String.class).equals("files"), "Back from file did not return to files"));
            invoke("goBack"); onMain(() -> check(field("panel", String.class).isEmpty() && field("inChat", Boolean.class), "Back from files did not return to chat"));
            openDrawer(); botsTab(); clickInDrawer("Frontend");
            await(() -> field("composer", EditText.class) != null); Thread.sleep(300); capture("09-bot-chat");
            onMain(() -> { field("composer", EditText.class).setText("Direct native test"); field("sendButton", View.class).performClick(); });
            await(() -> count("/api/tasks", "POST") == 3);
            JSONObject direct = lastPost("/api/tasks").getJSONObject("body");
            check(direct.getString("channel").equals("direct") && direct.getString("assigned_employee_id").equals("bot_frontend") && !direct.has("conversation_id"), "Direct chat contract");
            steeringAcceptance("task_current3");
            standaloneDirectStop();
            invoke("goBack"); await(() -> field("drawerOpen", Boolean.class)); botsTab();
            await(() -> findInDrawer("Frontend") != null); Thread.sleep(300); capture("10-sidebar-direct");
            onMain(() -> check(field("drawerFromBack", Boolean.class), "Back did not open sidebar"));
            onMain(() -> check(!containsClass(activity.getWindow().getDecorView(), "android.webkit.WebView"), "WebView appeared after navigation"));
            readingPosition(); conversationDirectStop(); restorationAndLateAttach(); oversizedStream();
            permissionModes(); sshReconnect(); folderPickerAndListSync();
            handoverAcceptance();
            parityAcceptance();
            onMain(() -> MobileProjectionChecks.run(activity));
            JSONObject summary = obj("ok", true, "sdk", android.os.Build.VERSION.SDK_INT, "native_views", true, "requests", requests.size(), "paid_model_calls", 0,
                    "checks", "Keystore, transport/CSRF/redirects, SSE cancel+replay+terminal limit, native Markdown, task/run projection, drafts, double-send, approvals, questions, fenced stop, lost-write handling, keyboard, files/diff, Bot/project navigation, clear/login+destroy races, initialization retry, target restoration, late attach navigation, project permission modes (escalation confirm, downgrade, failed save, custom capabilities), SSH reconnect (ready, credential, first/changed host key, helper install, vault unavailable, sudo prompt)");
            summary.put("steer", true).put("new_folder", true).put("haptics_contract", true).put("team_handover", true)
                    .put("desktop_parity", "continue, conversation model CAS, context+/compact, attachments, notifications inbox, history search, artifact download");
            try (FileOutputStream output = new FileOutputStream(new File(evidence, "result.json"))) { output.write(summary.toString(2).getBytes(StandardCharsets.UTF_8)); }
            onMain(activity::finish); activity = null;
            result.putString("stream", "\nOK: Native Android acceptance passed. Evidence: " + evidence + "\n"); finish(Activity.RESULT_OK, result);
        } catch (Throwable failure) {
            if (activity != null) { try { capture("failure"); } catch (Exception ignored) {} runOnMainSync(activity::finish); }
            result.putString("shortMsg", failure.toString()); result.putString("stream", "\nFAILED: " + android.util.Log.getStackTraceString(failure)); finish(Activity.RESULT_CANCELED, result);
        }
    }

    private static volatile boolean mobileReceiptFixture, mobileReceiptBlocked;
    private void mobileParity() throws Exception {
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", TextView.class).performClick(); });
        projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains("A native response"));
        invoke("stopCurrent");
        await(() -> field("chat", ChatState.class).active("conv_a", "", false).isEmpty());
        int sent = count("/api/tasks", "POST"), uploadedBefore = count("/api/attachments", "POST");
        onMain(() -> {
            EditText composer = field("composer", EditText.class);
            composer.setText("Please review");
            ((ClipboardManager) activity.getSystemService(Activity.CLIPBOARD_SERVICE)).setPrimaryClip(ClipData.newPlainText("fixture-paste", "long chinese 文本".repeat(2400)));
            check(composer.onTextContextMenuItem(android.R.id.paste), "Native paste not handled");
        });
        await(() -> allText().contains("Local only"));
        check(count("/api/attachments", "POST") == uploadedBefore && count("/api/tasks", "POST") == sent, "Paste was uploaded without Send");
        onMain(() -> callActivityOnPause(activity));
        onMain(() -> check(!field("sendButton", View.class).isEnabled(), "Stale snapshot can send while paused"));
        onMain(() -> callActivityOnResume(activity));
        await(() -> field("sendButton", View.class).isEnabled());
        mobileReceiptFixture = true; mobileReceiptBlocked = true; failWrite = true;
        try {
            onMain(() -> field("sendButton", View.class).performClick());
            await(() -> count("/api/tasks", "POST") == sent + 1);
            JSONObject request = lastPost("/api/tasks").getJSONObject("body");
            String taskId = "task_mobile_" + request.getString("client_submission_id");
            await(() -> count("/api/tasks/" + taskId, "GET") >= 1);
            check(field("composer", EditText.class).getText().toString().equals("Please review"), "Failed readback erased draft");
            ActivityMonitor monitor = addMonitor(MainActivity.class.getName(), null, false);
            try {
                onMain(activity::recreate);
                Activity restored = waitForMonitorWithTimeout(monitor, 9000);
                check(restored != null, "Receipt recreation timed out"); activity = restored;
            } finally { removeMonitor(monitor); }
            mobileReceiptBlocked = false;
            await(() -> field("composer", EditText.class) != null && field("composer", EditText.class).length() == 0);
            check(count("/api/attachments", "POST") == uploadedBefore + 1 && count("/api/tasks/" + taskId, "GET") >= 2, "Receipt did not survive recreation or upload repeated");
            check(request.getJSONArray("attachment_ids").length() == 1 && request.getString("description").equals("Please review"), "Pasted text entered prompt or attachment was dropped");
            event(taskId, "run_current", "mobile_event_omitted", "{}");
            event(taskId, "run_current", "text_delta", "Later mobile output survives.");
            await(() -> allText().contains("History incomplete") && allText().contains("Later mobile output survives."));
            check(count("/api/tasks", "POST") == sent + 1 && !field("chat", ChatState.class).streamLimited, "Gap stopped streaming or resubmitted");
        } finally { mobileReceiptFixture = mobileReceiptBlocked = false; }
    }
    /** The dataSync keep-alive really enters the foreground on this API level (type, permissions), then stops after end(). */
    private void transferKeepAlive() throws Exception {
        android.content.Context app = getTargetContext().getApplicationContext();
        TransferService.begin(app);
        android.app.ActivityManager manager = app.getSystemService(android.app.ActivityManager.class);
        await(() -> {
            for (android.app.ActivityManager.RunningServiceInfo info : manager.getRunningServices(20))
                if (info.service.getClassName().equals(TransferService.class.getName()) && info.foreground) return true;
            return false;
        });
        TransferService.progress(app, 512 * 1024, 2 * 1024 * 1024);
        android.app.NotificationManager notes = app.getSystemService(android.app.NotificationManager.class);
        boolean shown = false;
        for (android.service.notification.StatusBarNotification n : notes.getActiveNotifications()) if (n.getId() == 7 && n.getNotification().extras.getInt(android.app.Notification.EXTRA_PROGRESS) == 250) shown = true;
        check(shown || notes.areNotificationsEnabled() == false, "Progress notification missing");
        TransferRecords.Record record = new TransferRecords.Record(); record.id = TransferRecords.newId(); record.saved = true; record.bytes = 2 * 1024 * 1024;
        check(!TransferService.end(app, record), "A visible app got a second, system result for the same download");
        await(() -> !TransferService.running());
        check(!TransferService.active(), "Transfer still marked active");
        // The real path: a streamed save runs on the process-scoped executor under the keep-alive, then stops it.
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        botsTab();
        Uri target = mediaFile("keepalive-" + System.currentTimeMillis() + ".apk", new byte[0]);
        onMain(() -> {
            try { Field pending = MainActivity.class.getDeclaredField("pendingDownload"); pending.setAccessible(true); pending.set(activity, new String[]{"proj_native", "build/app-release.apk", "file", "app-release.apk", String.valueOf(ARTIFACT.length)}); }
            catch (Exception error) { throw new RuntimeException(error); }
            invokeWith("finishDownload", new Class<?>[]{Uri.class}, target);
        });
        await(() -> allText().contains("Saved to phone: app-release.apk"));
        await(() -> !TransferService.running() && !TransferService.active());
        try (InputStream in = getTargetContext().getContentResolver().openInputStream(target)) {
            ByteArrayOutputStream copy = new ByteArrayOutputStream(); byte[] buffer = new byte[4096]; int n; while ((n = in.read(buffer)) > 0) copy.write(buffer, 0, n);
            check(java.util.Arrays.equals(copy.toByteArray(), ARTIFACT), "Downloaded bytes differ");
        }
        getTargetContext().getContentResolver().delete(target, null, null);
        onMain(activity::finish); activity = null;
    }
    private void workQuality(boolean zh) throws Exception {
        String root = "task_quality", run = "run_current", failed = "task_check", parallel = "task_docs";
        String checkTitle = zh ? "验证离线安装" : "Check offline installation";
        String code = "\nval result = verifyRelease(project, listOf(\"arm64-v8a\", \"x86_64\"), requireOfflineInstall = true)\ncheck(result.ok)";
        synchronized (LOCK) {
            tasks.clear(); events.clear();
            tasks.add(task(root, "proj_native", "conv_a", "project", "running", zh ? "检查安装包和使用文档" : "Verify package and documentation").put("created_at", java.time.Instant.now().minusSeconds(90).toString()));
            tasks.add(task(parallel, "proj_native", "conv_a", "project", "running", zh ? "检查使用文档" : "Review documentation").put("parent_id", root).put("assigned_employee_id", "bot_frontend"));
            tasks.add(task(failed, "proj_native", "conv_a", "project", "failed", checkTitle).put("parent_id", root).put("assigned_employee_id", "bot_gpt"));
            event(root, "", "team_plan", obj("tasks", new JSONArray().put(obj("key", "docs", "task_id", parallel)).put(obj("key", "check", "task_id", failed))).toString());
            event(root, run, "text_delta", (zh ? "正在核对离线安装条件。" : "Checking the offline installation requirements.") + "\n\n```kotlin\n" + code + "\n```");
            event(parallel, run, "run_starting", "bot_frontend");
            event(failed, run, "tool_execution_end", obj("toolName", "read", "toolCallId", "read", "args", obj("path", "manifest.xml")).toString());
            event(failed, run, "tool_execution_end", obj("toolName", "bash", "toolCallId", "test", "args", obj("command", "./gradlew --offline test"), "exitCode", 1, "isError", true, "summary", "Offline dependency unavailable").toString());
            event(failed, run, "tool_execution_end", obj("toolName", "read_batch", "toolCallId", "batch", "batchItems", 3, "batchComplete", 2, "resultIncomplete", true).toString());
            event(failed, run, "task_failed", obj("status", "failed").toString());
        }
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab(); clickInDrawer("Native workspace");
        await(() -> findText(code) != null && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        waitForIdleSync();
        TextView text = findText(code); android.widget.HorizontalScrollView scroll = (android.widget.HorizontalScrollView) text.getParent();
        String wrap = zh ? "换行" : "Wrap", unwrap = zh ? "不换行" : "Unwrap";
        onMain(() -> { check(scroll.canScrollHorizontally(1), "Wide code did not start scrollable"); tap(findText(wrap)); });
        await(() -> findText(unwrap) != null && !scroll.canScrollHorizontally(1) && text.getLineCount() > 3);
        capture("quality-code");
        onMain(() -> {
            check(code.contentEquals(text.getText()), "Soft wrap modified code");
            tap(findText(unwrap));
        });
        await(() -> scroll.canScrollHorizontally(1)); invoke("backgroundTasks");
        String locate = zh ? "定位问题" : "Find issue";
        await(() -> inDialog("tasksSheet", locate) != null); waitForIdleSync();
        onMain(() -> tap(inDialog("tasksSheet", locate))); waitForIdleSync();
        View node = inDialog("tasksSheet", checkTitle);
        onMain(() -> check(node != null && node.getGlobalVisibleRect(new Rect()), "Issue not revealed in graph"));
        capture("quality-dispatch"); onMain(() -> tap(node));
        String filter = zh ? "只看异常 · 2" : "Issues only · 2";
        await(() -> inDialog("detailSheet", filter) != null);
        View kept = inDialog("detailSheet", "manifest.xml");
        onMain(() -> { tap(inDialog("detailSheet", filter)); check(!kept.isShown(), "Successful call not filtered"); tap(inDialog("detailSheet", "./gradlew --offline test")); });
        View output = inDialog("detailSheet", "Offline dependency unavailable");
        event(parallel, run, "text_delta", "Documentation updated.");
        event(parallel, run, "todo_update", obj("todos", new JSONArray().put(obj("content", "Verify links", "status", "in_progress"))).toString());
        await(() -> inDialog("tasksSheet", zh ? "0/1 步" : "0/1 steps") != null);
        onMain(() -> {
            check(node == inDialog("tasksSheet", checkTitle), "Parallel activity replaced dispatch card");
            check(output != null && output.isShown() && output == inDialog("detailSheet", "Offline dependency unavailable"), "Parallel updates replaced the open tool");
        });
        capture("quality-detail");
        onMain(() -> { tap(inDialog("detailSheet", zh ? "显示全部记录" : "Show all records")); check(kept.isShown(), "Filter lost the original timeline"); });
        invoke("closeDetail"); invoke("closeTasks");
        await(() -> activity.hasWindowFocus());
        onMain(() -> tap(findText(wrap)));
        await(() -> !scroll.canScrollHorizontally(1) && text.getLineCount() > 3);
        onMain(() -> {
            tap(findText(activity.getString(R.string.copy_code)));
            ClipboardManager clipboard = activity.getSystemService(ClipboardManager.class);
            check(code.contentEquals(clipboard.getPrimaryClip().getItemAt(0).getText()), "Copy lost whitespace");
        });
    }

    private void thoughtTimeline() throws Exception {
        onMain(() -> MobileProjectionChecks.run(activity));
        String id = "task_timeline", run = "run_current", opening = "I’ll check the document.", reply = "The document is ready.";
        String first = "Review the request.", second = "Check the title.";
        java.time.ZonedDateTime start = java.time.ZonedDateTime.now().withHour(10).withMinute(24).withSecond(5).withNano(0);
        synchronized (LOCK) {
            tasks.add(task(id, "direct_fixture", "", "direct", "completed", "Check the document title"));
            event(id, run, "thinking_delta", first); put(events.get(events.size() - 1), "created_at", start.toInstant().toString());
            event(id, run, "text_delta", opening);
            event(id, run, "tool_execution_end", obj("type", "tool_execution_end", "toolName", "read", "toolCallId", "c", "args", obj("path", "README.md")).toString());
            event(id, run, "thinking_delta", second); put(events.get(events.size() - 1), "created_at", start.plusSeconds(18).toInstant().toString());
            event(id, run, "tool_execution_end", obj("type", "tool_execution_end", "toolName", "write", "toolCallId", "w", "args", obj("path", "notes.md")).toString());
            event(id, run, "task_completed", obj("reply", reply).toString());
        }
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        // The Bots tab lists only running members; this settled direct chat is opened like a search hit.
        botsTab(); onMain(() -> invokeWith("openBot", new Class<?>[]{JSONObject.class}, obj("id", "bot_frontend")));
        await(() -> findText(reply) != null);
        String chat = allText();
        // Speech only, with one footer action for the whole run.
        check(!chat.contains(first) && !chat.contains(second) && !chat.contains("10:24:05") && !chat.contains("10:24:23")
                && chat.indexOf(opening) >= 0 && chat.indexOf(opening) < chat.indexOf(reply), "Thinking leaked into chat or speech reordered");
        check(!chat.contains("Read 1 file") && !chat.contains("Edited 1 file") && !chat.contains("notes.md")
                && chat.contains("Details") && chat.indexOf("Details") == chat.lastIndexOf("Details"), "Inline tool row or duplicate footer: " + chat);
        onMain(() -> check(field("messageRows", java.util.Map.class).size() == 2, "Run was split into several chat messages"));
        capture("thought-timeline");
        onMain(() -> tap(findText("Details")));
        await(() -> inDialog("detailSheet", "10:24:23") != null);
        onMain(() -> {
            StringBuilder details = new StringBuilder(); collect(field("detailBody", LinearLayout.class), details); String text = details.toString();
            check(text.contains("Read 1 file, edited 1 file"), "Missing tool summary in details");
            check(text.indexOf("10:24:05") < text.indexOf("README.md") && text.indexOf("README.md") < text.indexOf("10:24:23")
                    && text.indexOf("10:24:23") < text.indexOf("notes.md"), "Detail reordered tool/thoughts");
            tap(inDialog("detailSheet", "10:24:05"));
            check(inDialog("detailSheet", first) != null && inDialog("detailSheet", second) == null, "Detail thoughts did not expand independently");
            invokeNow("closeDetail");
        });
        backgroundProgress();
    }

    private void backgroundProgress() throws Exception {
        String title = "Check the layout", member = "task_design", run = "run_current";
        synchronized (LOCK) {
            tasks.add(task("task_live", "proj_native", "conv_a", "project", "running", "Review changes").put("created_at", java.time.Instant.now().minusSeconds(90).toString()));
            tasks.add(task("task_later", "proj_native", "conv_a", "project", "pending", "Next turn").put("phase", "conversation_queue"));
            JSONObject work = task(member, "proj_native", "conv_a", "project", "running", title);
            work.put("parent_id", "task_live").put("assigned_employee_id", "bot_frontend").put("mode", "direct"); tasks.add(work);
            work.put("created_at", java.time.Instant.now().minusSeconds(45).toString());
            event("task_live", "", "team_plan", obj("tasks", new JSONArray().put(obj("key", "review", "task_id", member, "title", title))).toString());
            event(member, run, "run_starting", "bot_frontend");
            event(member, run, "todo_update", obj("todos", new JSONArray().put(obj("content", "Inspect files", "status", "completed"))
                    .put(obj("content", "Check narrow screens", "status", "in_progress"))).toString());
            event(member, run, "context_usage", obj("usage_scope", "run", "tokens", obj("input", 100, "output", 400, "cacheRead", 500, "cacheWrite", 0)).toString());
        }
        openDrawer(); projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains("A native response") && field("stopButton", View.class).isEnabled());
        onMain(() -> invokeNow("backgroundTasks"));
        await(() -> inDialog("tasksSheet", "1/2 steps") != null);
        AtomicReference<View> kept = new AtomicReference<>();
        onMain(() -> kept.set(inDialog("tasksSheet", title)));
        event(member, run, "model_observation", obj("run_speed", obj("output_tokens", 400, "duration_ms", 4000, "measured_calls", 1)).toString());
        await(() -> inDialog("tasksSheet", "1/2 steps · 100 tok/s") != null);
        onMain(() -> {
            check(inDialog("tasksSheet", title) == kept.get(), "Speed update replaced a member row");
            check(inDialog("tasksSheet", "Queued") != null, "Queued turn presented as running");
            check(!allText().contains("100 tok/s") && !allText().contains("Check narrow screens"), "Run telemetry leaked into chat");
            check(!sheetText().contains("Stop this round") && !sheetText().contains("Check narrow screens"), "Unexpected round control or checklist");
        });
        capture("background-progress");
        onMain(() -> tap(kept.get()));
        await(() -> inDialog("detailSheet", "Checklist 1/2") != null);
        onMain(() -> {
            check(inDialog("detailSheet", "This run · ~1K tokens · 100 tok/s") != null, "Missing run data");
            check(inDialog("detailSheet", "●  Check narrow screens") != null && inDialog("detailSheet", "✓  Inspect files") == null, "Checklist should start compact");
            tap(inDialog("detailSheet", "Checklist 1/2"));
            check(inDialog("detailSheet", "✓  Inspect files") != null, "Could not expand checklist");
        });
        capture("background-detail");
        onMain(() -> {
            invokeNow("closeDetail");
            tap(inDialog("tasksSheet", "Stop all work in this chat"));
            field("stopConfirmation", AlertDialog.class).getButton(AlertDialog.BUTTON_NEGATIVE).performClick();
        });
        waitForIdleSync();
        onMain(() -> {
            check(count("/api/team/stop", "POST") == 0, "Cancelled confirmation stopped queued work");
            View old = find(field("tasksBody", LinearLayout.class), "Stop Frontend", true);
            check(old != null && old.isEnabled(), "Missing member stop");
            invokeNow("invalidateActions");
            check(!find(field("tasksBody", LinearLayout.class), "Stop Frontend", true).isEnabled(), "Stale task snapshot allows stop");
            old.performClick();
            check(!field("pendingActions", java.util.Set.class).contains("cancel:" + member), "Old listener sent a stop");
            invokeNow("closeTasks");
            invokeWith("refreshScope", new Class<?>[]{boolean.class}, true);
        });
        await(() -> field("stopButton", View.class).isEnabled());
        onMain(() -> {
            field("stopButton", View.class).performClick();
            field("stopConfirmation", AlertDialog.class).getButton(AlertDialog.BUTTON_POSITIVE).performClick();
        });
        await(() -> field("chat", ChatState.class).active("conv_a", "", false).isEmpty());
        check(count("/api/team/stop", "POST") == 1 && count("/api/tasks/" + member + "/cancel", "POST") == 0, "Stop repeated or widened");
    }

    /** Direct chat has no identity line: assert the actual multiline transcript view, not just parsed data. */
    private void providerChat() throws Exception {
        MobileProjectionChecks.providerEvents();
        MobileProjectionChecks.toolArgsSurviveEnd();
        String id = "task_provider", run = "run_current", secret = "RAW_FIXTURE_SECRET";
        JSONObject owner = task(id, "direct_fixture", "", "direct", "running", "Provider fixture");
        synchronized (LOCK) { tasks.add(owner); }
        event(id, run, "text_delta", "Partial assistant reply");
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        botsTab();
        clickInDrawer("Frontend"); await(() -> findText("Partial assistant reply") != null);
        event(id, run, "auto_retry_start", obj("attempt", 1, "max_attempts", 4, "delay_ms", 250, "category", "rate_limit", "errorMessage", secret).toString());
        String legacy = "Retrying model request 1/4 · Provider rate limit · Retry interval: 250 ms";
        await(() -> findText(legacy) != null && findText(legacy).isShown());
        event(id, run, "auto_retry_end", obj("success", true, "attempt", 1).toString());
        await(() -> !allText().contains("Retrying model request"));
        event(id, run, "auto_retry_start", obj("attempt", 2, "max_attempts", 4, "delay_ms", 2000, "category", "overloaded", "status", 503, "detail", "upstream_auth_unavailable").toString());
        await(() -> allText().contains("Retrying model request 2/4 · Upstream credential pool unavailable · HTTP 503 · Retry interval: 2 s"));
        event(id, run, "auto_retry_end", obj("success", false, "attempt", 2, "finalError", secret).toString());
        synchronized (LOCK) { put(owner, "status", "failed"); put(owner, "result_summary", secret); }
        event(id, run, "task_failed", obj("status", "failed", "summary", secret, "pi_failure", obj("source", "model", "code", "unavailable", "status", 503, "detail", "upstream_auth_unavailable", "error", secret)).toString());
        String label = "Task failed: Upstream credential pool unavailable · HTTP 503\nLast retry 2/4 · Retry interval: 2 s\nCheck the provider’s upstream credential pool or retry later.";
        await(() -> findText(label) != null && findText(label).isShown() && findText(label).getLineCount() >= 3);
        await(() -> findText("Continue") != null && findText("Continue").isEnabled());
        check(count("/api/tasks/" + id + "/retry", "POST") == 0, "A model failure must not launch another task automatically");
        onMain(() -> check(findText("Partial assistant reply").isShown() && !allText().contains(secret) && !allText().contains("1/4"), "Failed run hid partial reply, exposed raw data or retained stale retry"));
        String beforeRun = "task_startup_fixture";
        JSONObject startup = task(beforeRun, "direct_fixture", "", "direct", "failed", "Startup fixture");
        startup.remove("run_id");
        synchronized (LOCK) { put(startup, "result_summary", secret); tasks.add(startup); }
        event(beforeRun, "", "task_failed", obj("status", "failed", "summary", secret, "pre_run_failure", obj("stage", "workspace", "reason", "prepare_failed")).toString());
        String startupLabel = "Task did not start: Could not prepare the task’s working directory.";
        await(() -> findText(startupLabel) != null && findText(startupLabel).isShown());
        onMain(() -> check(!allText().contains(secret), "Startup UI exposed raw diagnostic"));
    }

    private void checkRecentDrawer() throws Exception {
        String recent = getTargetContext().getResources().getBoolean(R.bool.ui_chinese) ? "最近" : "Recent";
        String conversation = "Second conversation", directTitle = "Fixture Bot", directScope = "最近".equals(recent) ? "私聊" : "Direct chat";
        int created = count("/api/conversations", "POST"), resolved = count("/api/direct", "POST"), submitted = count("/api/tasks", "POST");
        // No tab selection before this assertion: this is what a fresh installation actually shows.
        await(() -> findInDrawer(directTitle) != null && findInDrawer(conversation) != null && field("drawer", View.class).getTranslationX() == 0f);
        onMain(() -> {
            View recentTab = findInDrawer(recent), projects = findInDrawer(projectsLabel()), bots = findInDrawer("Bots");
            check(recentTab != null && recentTab.isSelected() && projects != null && !projects.isSelected() && bots != null && !bots.isSelected(), "Recent is not the default tab");
            android.graphics.Rect a = new android.graphics.Rect(), b = new android.graphics.Rect(), c = new android.graphics.Rect();
            check(recentTab.getGlobalVisibleRect(a) && projects.getGlobalVisibleRect(b) && bots.getGlobalVisibleRect(c)
                    && a.right <= b.left && b.right <= c.left && Math.max(a.top, Math.max(b.top, c.top)) < Math.min(a.bottom, Math.min(b.bottom, c.bottom)), "Tabs are not visible in one ordered row");
            check(DrawerViews.text(DrawerViews.clickable(findInDrawer(conversation)), "Native project") != null, "Recent conversation missing its project");
            check(DrawerViews.text(DrawerViews.clickable(findInDrawer(directTitle)), directScope) != null, "Recent direct chat missing its scope");
            check(findInDrawer("Native workspace") == null && findInDrawer("GPT Builder") == null, "Recent includes project or Bot directory rows");
        });
        check(count("/api/conversations/recent", "GET") > 0, "Recent endpoint was not read");
        capture("01-sidebar");
        clickInDrawer(conversation);
        await(() -> field("inChat", Boolean.class) && !field("drawerOpen", Boolean.class) && !field("direct", Boolean.class)
                && "proj_native".equals(ChatState.string(field("project", JSONObject.class), "id")) && "conv_b".equals(ChatState.string(field("conversation", JSONObject.class), "id")));
        openDrawer(); projectsTab(); await(() -> findInDrawer("Native workspace") != null);
        onMain(() -> check(findInDrawer(directTitle) == null && findInDrawer("GPT Builder") == null, "Projects includes recent or Bot directory rows"));
        botsTab(); await(() -> findInDrawer("Frontend") != null);
        onMain(() -> { check(findInDrawer("GPT Builder") == null, "Idle Bot shown without a search"); findEdit(field("drawer", View.class)).setText("GPT Builder"); });
        await(() -> findInDrawer("GPT Builder") != null);
        onMain(() -> check(findInDrawer(directTitle) == null && findInDrawer("Native workspace") == null, "Bots includes recent or project rows"));
        onMain(() -> findEdit(field("drawer", View.class)).setText(""));
        clickTab(recent); clickInDrawer(directTitle);
        await(() -> field("inChat", Boolean.class) && !field("drawerOpen", Boolean.class) && field("direct", Boolean.class)
                && "direct_fixture".equals(ChatState.string(field("project", JSONObject.class), "id")) && "bot_frontend".equals(field("botId", String.class)));
        check(count("/api/conversations", "POST") == created && count("/api/direct", "POST") == resolved && count("/api/tasks", "POST") == submitted, "Opening existing recent chats created a chat or task");
        openDrawer();
    }

    private String drawerPerformance() throws Exception {
        scopedFixture = largeDrawer = true;
        synchronized (LOCK) { tasks.add(task("task_perf", "proj_native", "conv_a", "project", "running", "Stream behind sidebar")); }
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains("A native response") && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        openDrawer(); await(() -> !field("drawerMoving", Boolean.class) && findInDrawer("Native workspace") != null);
        DrawerList list = field("drawerList", DrawerList.class);
        await(() -> list.getCount() >= 320 && !field("listSyncing", Boolean.class) && field("projectStamp", String.class) != null);
        int[] stats = new int[2];
        onMain(() -> {
            stats[0] = list.getCount(); stats[1] = list.getChildCount();
            check(stats[1] > 0 && stats[1] < 35, "Offscreen projects inflated: " + stats[1]);
            EditText input = findEdit(field("drawer", View.class)); input.requestFocus(); input.setText("Perf project 319");
            activity.getSystemService(InputMethodManager.class).showSoftInput(input, InputMethodManager.SHOW_IMPLICIT);
        });
        await(() -> findInDrawer("Perf project 319") != null && list.getCount() == 2);
        if (android.os.Build.VERSION.SDK_INT >= 30) {
            await(() -> list.getRootWindowInsets().isVisible(WindowInsets.Type.ime()));
            waitForIdleSync(); capture("drawer-keyboard");
            onMain(() -> {
                View match = findInDrawer("Perf project 319"); Rect visible = new Rect();
                check(match != null && match.getGlobalVisibleRect(visible) && visible.height() == match.getHeight(), "Keyboard covered the search result");
            });
        }
        onMain(() -> {
            View drawer = field("drawer", View.class);
            check(find(drawer, "Clear search", true).performClick() && findEdit(drawer).length() == 0, "Clear did not restore the list");
            invokeNow("hideKeyboard");
        });
        await(() -> findInDrawer("Native workspace") != null && list.getCount() == stats[0]);
        AtomicReference<View> first = new AtomicReference<>();
        onMain(() -> { first.set(findInDrawer("Native workspace")); invokeNow("closeDrawerNow"); invokeWith("openDrawer", new Class<?>[]{boolean.class}, false); });
        await(() -> !field("drawerMoving", Boolean.class) && !field("listSyncing", Boolean.class));
        onMain(() -> check(first.get() == findInDrawer("Native workspace"), "Reopening rebuilt an unchanged visible row"));
        capture("drawer-performance");
        event("task_perf", "run_perf", "text_delta", "Delivered while drawer was open");
        await(() -> field("transcriptDirty", Boolean.class) && field("chat", ChatState.class).runs.containsKey("task_perf:run_perf"));
        onMain(() -> check(!allText().contains("Delivered while drawer was open"), "Hidden transcript was repainted"));
        invoke("closeDrawer"); await(() -> allText().contains("Delivered while drawer was open"));
        return stats[0] + " rows / " + stats[1] + " attached; unchanged reopen, search and live catch-up passed";
    }
    // This projection check includes off-screen rows, which are intentionally not in the view tree.
    private int drawerPosition(String label, boolean description) {
        DrawerList list = field("drawerList", DrawerList.class);
        for (int i = 0; i < list.getCount(); i++) if (find(list.getAdapter().getView(i, null, list), label, description) != null) return i;
        return -1;
    }
    private void checkDrawerProjectPaths() throws Exception {
        onMain(() -> {
            JSONArray projects = field("projects", JSONArray.class);
            int original = projects.length();
            View drawer = field("drawer", View.class);
            EditText search = findEdit(drawer);
            String name = "Native project", local = "/fixture/project", remote = "/srv/remote/project";
            projects.put(obj("id", "remote-twin", "name", name, "workspace", obj("kind", "ssh", "canonical_root", remote)));
            projects.put(obj("id", "unique", "name", "Unique folder", "root_path", "/unique"));
            try {
                invokeNow("refreshDrawer");
                check(drawerPosition(local, false) >= 0 && drawerPosition(remote, false) >= 0, "Duplicate project paths missing");
                check(drawerPosition("/unique", false) < 0, "Unique project should stay compact");
                int a = drawerPosition(name + " · " + local, true), b = drawerPosition(name + " · " + remote, true);
                check(a >= 0 && a < b, "Accessible project rows out of server order");
                for (String query : new String[]{"/srv/remote", "Native workspace"}) {
                    search.setText(query);
                    check(drawerPosition(name, true) >= 0 && drawerPosition(local, false) < 0 && drawerPosition(remote, false) < 0, "Single search match needs no path: " + query);
                }
                search.setText("");
                check(drawerPosition(local, false) >= 0 && drawerPosition(remote, false) >= 0, "Clearing search must restore both paths");
            } finally {
                while (projects.length() > original) projects.remove(projects.length() - 1);
                search.setText(""); invokeNow("refreshDrawer");
            }
        });
    }

    /** Desktop features on the phone, each through its real server contract (fixtures, no paid model). */
    private void parityAcceptance() throws Exception {
        openDrawer(); projectsTab(); clickInDrawer("Native workspace"); await(() -> field("composer", EditText.class) != null && field("chat", ChatState.class).loaded);
        // Settle conv_a: the latest root was interrupted, which is when the desktop offers Continue.
        String latest;
        synchronized (LOCK) {
            JSONObject last = null;
            for (JSONObject task : tasks) {
                if (!ChatState.terminal(task.optString("status"))) { put(task, "status", "completed"); event(task.optString("id"), "run_current", "task_completed", obj("status", "completed", "reply", "Done.").toString()); }
                if (task.optString("conversation_id").equals("conv_a") && task.optString("parent_id").isEmpty() && (last == null || (task.optString("created_at") + task.optString("id")).compareTo(last.optString("created_at") + last.optString("id")) > 0)) last = task;
            }
            latest = last.optString("id");
            put(last, "status", "interrupted"); put(last, "control", obj("task_id", latest, "revision", 2, "user_interrupted", false));
            event(latest, "run_current", "task_interrupted", obj("status", "interrupted", "summary", "[WIP] half").toString());
        }
        int creates = count("/api/tasks", "POST");
        onMain(() -> field("composer", EditText.class).setText(""));
        // Re-read until the phone sees the settled state (a refresh may already be in flight).
        await(() -> { invokeWith("refreshScope", new Class<?>[]{boolean.class}, true); JSONObject seen = field("chat", ChatState.class).tasks.get(latest);
            return seen != null && "interrupted".equals(seen.optString("status")) && field("chat", ChatState.class).active("conv_a", "bot_leader", false).isEmpty(); });
        // A newer snapshot of the same terminal task changes only its control revision: a cached button must not keep revision 2.
        await(() -> findText("Continue") != null);
        synchronized (LOCK) { for (JSONObject task : tasks) if (latest.equals(task.optString("id"))) put(task.optJSONObject("control"), "revision", 3); }
        onMain(() -> invokeWith("refreshScope", new Class<?>[]{boolean.class}, true));
        await(() -> field("chat", ChatState.class).tasks.get(latest).optJSONObject("control").optInt("revision") == 3);
        clickText("Continue");
        await(() -> count("/api/tasks/" + latest + "/retry", "POST") == 1);
        JSONObject retry = lastPost("/api/tasks/" + latest + "/retry").getJSONObject("body");
        check(retry.getInt("revision") == 3 && retry.getString("assigned_employee_id").equals("bot_leader") && retry.getString("instructions").isEmpty(), "Continue contract: " + retry);
        await(() -> allText().contains("Continue the unfinished work") && findText("Continue") == null);
        check(count("/api/tasks", "POST") == creates, "Continue posted a new task");
        capture("20-continued");
        // 2. Conversation model/reasoning override: CAS write to the conversation, never the global Bot.
        onMain(() -> field("modelChip", TextView.class).performClick());
        await(() -> inDialog("modelSheet", "High") != null);
        capture("21-model-sheet");
        onMain(() -> { View high = inDialog("modelSheet", "High"); check(high.performClick(), "Reasoning chip not clickable"); });
        await(() -> count("/api/conversations/conv_a/model", "POST") == 1);
        JSONObject model = lastPost("/api/conversations/conv_a/model").getJSONObject("body");
        check(model.getInt("revision") == 0 && model.getString("employee_id").equals("bot_leader") && model.getString("project_id").equals("proj_native")
                && model.getJSONObject("selection").getString("thinking_level").equals("high") && model.getJSONObject("selection").getString("model_id").equals("fixture-model"), "Conversation model contract: " + model);
        check(count("/api/employees/bot_leader", "POST") == 0, "Project conversation changed the global Bot");
        await(() -> field("modelSheet", Dialog.class) == null && String.valueOf(field("modelChip", TextView.class).getContentDescription()).contains("this conversation only"));
        // 3. Context ring from the root's session stats, then /compact as a local command.
        await(() -> "25%".contentEquals(field("contextChip", TextView.class).getText()));
        // Slash suggestions: /compact plus this Bot's active skills; tapping completes the command.
        onMain(() -> field("composer", EditText.class).setText("/"));
        await(() -> findText("/release-notes") != null && findText("/compact") != null && findText("/retired") == null);
        check(param(last("/api/skills").getString("query"), "employee_id").equals("bot_leader"), "Skills read for the wrong Bot");
        clickText("/compact"); await(() -> "/compact ".contentEquals(field("composer", EditText.class).getText()) && findText("/release-notes") == null);
        onMain(() -> { field("composer", EditText.class).append("keep API notes"); field("sendButton", View.class).performClick(); });
        String root = "task_continue1";
        await(() -> count("/api/tasks/" + root + "/compact", "POST") == 1);
        check(lastPost("/api/tasks/" + root + "/compact").getJSONObject("body").getString("instructions").equals("keep API notes"), "Compact instructions");
        await(() -> field("composer", EditText.class).length() == 0 && String.valueOf(field("contextChip", TextView.class).getText()).matches("~?6%"));
        check(count("/api/tasks", "POST") == creates, "/compact was sent as a model task");
        // 4. Attachments: raw upload per draft scope, remove one, attachment-only send binds the rest.
        long stamp = System.nanoTime() % 1000000;
        String imageName = "parity-" + stamp + ".png", noteName = "notes-" + stamp + ".txt";
        Uri image = mediaFile(imageName, ARTIFACT), note = mediaFile(noteName, "hello".getBytes(StandardCharsets.UTF_8));
        onMain(() -> {
            try {
                Method scope = MainActivity.class.getDeclaredMethod("pickScope"); scope.setAccessible(true); Object picked = scope.invoke(activity);
                Method queue = MainActivity.class.getDeclaredMethod("queueAttachments", picked.getClass(), List.class); queue.setAccessible(true);
                queue.invoke(activity, picked, java.util.Arrays.asList(image, note));
            } catch (Exception error) { throw new RuntimeException(error); }
        });
        await(() -> count("/api/attachments", "POST") == 2 && findText(imageName) != null && findText(noteName) != null && findText("Uploading…") == null);
        JSONObject upload = lastPost("/api/attachments");
        check(upload.getString("type").equals("application/octet-stream") && param(upload.getString("query"), "channel").equals("project") && param(upload.getString("query"), "conversation_id").equals("conv_a")
                && param(upload.getString("query"), "project_id").equals("proj_native"), "Attachment scope: " + upload);
        capture("22-attachments");
        // Uploads run in parallel, so IDs are looked up by name rather than assumed by order.
        String noteId, imageId; synchronized (LOCK) { noteId = attachmentIds.get(noteName); imageId = attachmentIds.get(imageName); }
        clickDescription("Remove attachment " + noteName);
        await(() -> count("/api/attachments/" + noteId, "DELETE") == 1 && findText(noteName) == null);
        onMain(() -> field("sendButton", View.class).performClick());
        await(() -> count("/api/tasks", "POST") == creates + 1);
        JSONObject sent = lastPost("/api/tasks").getJSONObject("body");
        check(sent.getJSONArray("attachment_ids").length() == 1 && sent.getJSONArray("attachment_ids").getString(0).equals(imageId)
                && sent.getString("description").equals("Please review the attached files."), "Attachment task contract: " + sent);
        await(() -> findText(imageName) == null && allText().contains(imageName + " · "));
        // 5. Notification inbox (v1): baseline first (no replay), then one finished root; opening its chat marks it read on the computer.
        NotificationStore.EXECUTOR.submit(() -> NotificationStore.get(getTargetContext()).clear()).get();
        synchronized (LOCK) { while (notificationReads.length() > 0) notificationReads.remove(0); }
        await(() -> !field("notificationsLoading", Boolean.class));
        onMain(() -> { try { Field state = MainActivity.class.getDeclaredField("notificationState"); state.setAccessible(true); state.set(activity, null); } catch (Exception error) { throw new RuntimeException(error); } });
        int inboxReads = count("/api/notifications", "GET");
        onMain(() -> invokeNow("pollNotifications")); await(() -> !field("notificationsLoading", Boolean.class) && count("/api/notifications", "GET") > inboxReads && field("notificationState", NotificationModel.State.class) != null);
        check(field("notificationState", NotificationModel.State.class).unreadCount() == 0 && field("notificationState", NotificationModel.State.class).serverId.equals(SERVER_ID), "Baseline replayed old history");
        notifyPending = true;
        onMain(() -> invokeNow("pollNotifications")); await(() -> field("notificationState", NotificationModel.State.class).unreadCount() == 1);
        check(NotificationModel.decode(getTargetContext().getSharedPreferences("botsteam_notifications_v1", 0).getString("s:" + SERVER_ID, "")).isUnread(EPOCH + ":6"), "Unread entry and cursor were not committed together");
        onMain(() -> invokeWith("showPanel", new Class<?>[]{String.class}, "notifications"));
        await(() -> findText("Completed · Native project · Native workspace") != null); capture("23-notifications");
        clickText("Completed · Native project · Native workspace");
        await(() -> field("panel", String.class).isEmpty() && field("inChat", Boolean.class) && "conv_a".equals(ChatState.string(field("conversation", JSONObject.class), "id")) && field("locateTask", String.class).isEmpty());
        await(() -> field("notificationState", NotificationModel.State.class).unreadCount() == 0);
        check(count("/api/tasks/task_old", "GET") >= 1 && lastPost("/api/notifications/receipt").getJSONObject("body").getString("id").equals(EPOCH + ":6"), "Notification navigation did not re-read ownership before the read receipt");
        // 6. Chat history search: body search across projects, then open and locate the hit.
        onMain(() -> invokeWith("openSearch", new Class<?>[]{String.class}, "native"));
        await(() -> findText("1 result") != null); capture("24-search");
        check(param(last("/api/history/search").getString("query"), "q").equals("native"), "Search query");
        clickText("…Your native project is ready…");
        await(() -> field("panel", String.class).isEmpty() && field("inChat", Boolean.class) && field("locateTask", String.class).isEmpty());
        // 7. Artifact download: preflight + system save panel (cancel writes nothing), then a streamed save.
        clickDescription("Download to phone: build/app-release.apk");
        await(() -> field("pendingDownload", String[].class) != null);
        check(param(last("/api/files/download").getString("query"), "check").equals("1"), "Download skipped the preflight");
        onMain(() -> activity.finishActivity(53)); await(() -> field("pendingDownload", String[].class) == null && field("foreground", Boolean.class));
        Uri target = mediaFile("artifact-" + stamp + ".apk", new byte[0]);
        Intent saved = new Intent().setData(target);
        android.content.IntentFilter documents = new android.content.IntentFilter(Intent.ACTION_CREATE_DOCUMENT);
        documents.addCategory(Intent.CATEGORY_OPENABLE); documents.addDataType("*/*");
        ActivityMonitor picker = addMonitor(documents, new ActivityResult(Activity.RESULT_OK, saved), true);
        try { clickDescription("Download to phone: build/app-release.apk"); await(() -> picker.getHits() == 1); }
        finally { removeMonitor(picker); }
        await(() -> allText().contains("Saved to phone: app-release.apk"));
        try (InputStream in = getTargetContext().getContentResolver().openInputStream(target)) {
            ByteArrayOutputStream copy = new ByteArrayOutputStream(); byte[] buffer = new byte[4096]; int n; while ((n = in.read(buffer)) > 0) copy.write(buffer, 0, n);
            check(java.util.Arrays.equals(copy.toByteArray(), ARTIFACT), "Downloaded bytes differ");
        }
        // 7b. Folder ZIP: folder=1&check=1 preflight names the zip, then folder=1 streams it.
        onMain(() -> invokeWith("startFolderDownload", new Class<?>[]{String.class, String.class}, "proj_native", "build"));
        await(() -> field("pendingDownload", String[].class) != null);
        JSONObject folderCheck = last("/api/files/download");
        check(param(folderCheck.getString("query"), "folder").equals("1") && param(folderCheck.getString("query"), "check").equals("1") && param(folderCheck.getString("query"), "path").equals("build"), "Folder download skipped the folder preflight");
        String[] zipRequest = field("pendingDownload", String[].class);
        check(zipRequest[2].equals("folder") && zipRequest[3].equals("build.zip"), "Folder preflight name not used");
        onMain(() -> activity.finishActivity(53)); await(() -> field("foreground", Boolean.class));
        Uri zipTarget = mediaFile("folder-" + stamp + ".zip", new byte[0]);
        onMain(() -> {
            try { Field pending = MainActivity.class.getDeclaredField("pendingDownload"); pending.setAccessible(true); pending.set(activity, zipRequest); }
            catch (Exception error) { throw new RuntimeException(error); }
            invokeWith("finishDownload", new Class<?>[]{Uri.class}, zipTarget);
        });
        await(() -> allText().contains("Saved to phone: build.zip"));
        check(param(last("/api/files/download").getString("query"), "folder").equals("1") && param(last("/api/files/download").getString("query"), "check").isEmpty(), "Folder stream not requested as folder=1");
        try (InputStream in = getTargetContext().getContentResolver().openInputStream(zipTarget)) {
            ByteArrayOutputStream copy = new ByteArrayOutputStream(); byte[] buffer = new byte[4096]; int n; while ((n = in.read(buffer)) > 0) copy.write(buffer, 0, n);
            check(java.util.Arrays.equals(copy.toByteArray(), FOLDER_ZIP), "Folder zip bytes differ");
        }
        for (Uri uri : new Uri[]{image, note, target, zipTarget}) getTargetContext().getContentResolver().delete(uri, null, null);
        // 8. Loop plans (all projects): view, stop after confirmation with the shown revision, resume, open the read-only Loop chat.
        loopStatus = "active"; loopRevision = 1;
        onMain(() -> invokeWith("showPanel", new Class<?>[]{String.class}, "loops"));
        await(() -> inPanel("Net watch") != null && allText().contains("Every 1 hour · until the end time") && allText().contains("A Bot, from a chat") && allText().contains("Native project") && inPanel("Waiting") != null);
        capture("25-loops");
        int loopPosts = count("/api/loops/loop-fixture", "POST");
        clickInPanel("Stop"); uiSee("Stop this Loop?"); uiClick("OK");
        await(() -> count("/api/loops/loop-fixture", "POST") == loopPosts + 1 && inPanel("Paused") != null && inPanel("Resume") != null);
        JSONObject stopBody = lastPost("/api/loops/loop-fixture").getJSONObject("body");
        check(stopBody.getInt("revision") == 1 && !stopBody.getBoolean("active"), "Loop stop contract: " + stopBody);
        clickInPanel("Resume");
        await(() -> count("/api/loops/loop-fixture", "POST") == loopPosts + 2 && inPanel("Waiting") != null);
        JSONObject resumeBody = lastPost("/api/loops/loop-fixture").getJSONObject("body");
        check(resumeBody.getInt("revision") == 2 && resumeBody.getBoolean("active"), "Loop resume contract: " + resumeBody);
        clickInPanel("View conversation");
        await(() -> field("panel", String.class).isEmpty() && field("inChat", Boolean.class) && "conv_loop".equals(ChatState.string(field("conversation", JSONObject.class), "id"))
                && field("composer", EditText.class) != null && !field("composer", EditText.class).isEnabled());
        // 9. Saved workflows: read-only steps with members, order and parallel starts.
        onMain(() -> invokeWith("showPanel", new Class<?>[]{String.class}, "workflows"));
        await(() -> inPanel("Build & review") != null && allText().contains("1. Frontend · Build the app · starts together") && allText().contains("2. Coordinator · Update release notes") && allText().contains("3. Frontend · Check the build · after steps 1, 2"));
        capture("26-workflows");
        invoke("closePanel");
    }
    private void localization(boolean zh) throws Exception {
        String coordinator = zh ? "协调" : "Coordinator";
        onMain(() -> {
            field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN);
            field("connectButton", TextView.class).performClick();
        });
        checkRecentDrawer();
        botsTab();
        await(() -> findInDrawer(coordinator) != null && findInDrawer("Frontend") != null);
        projectsTab();
        clickInDrawer("Native workspace");
        await(() -> allText().contains("A native response") && find(field("timeline", LinearLayout.class), coordinator, false) != null);
        onMain(() -> invokeWith("showPanel", new Class<?>[]{String.class}, "workflows"));
        await(() -> allText().contains("2. " + coordinator + " · Update release notes") && allText().contains("1. Frontend · Build the app"));
        onMain(() -> invokeWith("showPanel", new Class<?>[]{String.class}, "settings"));
        onMain(() -> invokeWith("openAvailability", new Class<?>[]{String.class}, zh ? "成员启用状态" : "Member availability"));
        await(() -> inDialog("availabilitySheet", zh ? "安排团队交接。" : "Coordinates team handoffs.") != null);
        onMain(() -> field("availabilitySheet", Dialog.class).dismiss());
        invoke("closePanel"); openDrawer();
        int searches = count("/api/history/search", "GET");
        onMain(() -> {
            EditText input = findEdit(field("drawer", View.class)); input.setText("native");
            input.onEditorAction(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
            findEdit(field("panelLayer", View.class)).onEditorAction(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
        });
        await(() -> allText().contains(coordinator + " · " + (zh ? "最终回复" : "Final reply")));
        check(count("/api/history/search", "GET") == searches + 1, "Repeated submit restarted the search");
        capture("sidebar-history");
        onMain(() -> {
            TextView snippet = findText("…Your native project is ready…");
            check(snippet.getText() instanceof android.text.Spanned && ((android.text.Spanned) snippet.getText())
                    .getSpans(0, snippet.length(), android.text.style.BackgroundColorSpan.class).length == 1, "Search match was not highlighted");
            EditText query = findEdit(field("panelLayer", View.class)); query.setText("older");
            query.onEditorAction(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
        });
        String older = zh ? "继续搜索较早记录" : "Search older history";
        await(() -> findText(older) != null && findText(older).getGlobalVisibleRect(new Rect()));
        clickText(older);
        await(() -> findText("…older reply…") != null);
        check(count("/api/history/search", "GET") == searches + 3, "Sparse page was skipped or searched twice");
    }
    private View inDialog(String name, String text) { Dialog dialog = field(name, Dialog.class); return dialog == null || dialog.getWindow() == null ? null : find(dialog.getWindow().getDecorView(), text, false); }
    private Uri mediaFile(String name, byte[] data) throws Exception {
        android.content.ContentValues values = new android.content.ContentValues();
        values.put(android.provider.MediaStore.MediaColumns.DISPLAY_NAME, name);
        values.put(android.provider.MediaStore.MediaColumns.MIME_TYPE, name.endsWith(".png") ? "image/png" : name.endsWith(".apk") ? "application/vnd.android.package-archive" : "text/plain");
        Uri uri = getTargetContext().getContentResolver().insert(android.provider.MediaStore.Downloads.EXTERNAL_CONTENT_URI, values);
        check(uri != null, "MediaStore insert failed");
        try (OutputStream out = getTargetContext().getContentResolver().openOutputStream(uri, "wt")) { out.write(data); }
        return uri;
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
        // The computer is unreachable at launch: saved credentials retry on their own (backoff), then recover.
        offlineLogins.set(0); loginOffline = true;
        activity = startActivitySync(new Intent(getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
        await(() -> offlineLogins.get() >= 1 && field("connectionStatus", TextView.class).getText().toString().contains("Retrying automatically"));
        check(field("api", ApiClient.class) == null && field("connectButton", TextView.class).isEnabled(), "Offline restore must stay on the form with Connect available");
        loginOffline = false;
        checkRecentDrawer();
        projectsTab();
        await(() -> findInDrawer("Native workspace") != null);
        check(count("/api/remote-access/login", "POST") == logins + 1, "Saved cold start did not restore exactly once after the computer came back");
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
    private void reconnectReads(boolean offline) throws Exception {
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains("A native response") && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE && !field("refreshing", Boolean.class));
        ChatState selected = field("chat", ChatState.class);
        long cursor = selected.cursor;
        int posts = count("/api/tasks", "POST");
        onMain(() -> field("composer", EditText.class).setText("Keep this draft"));
        android.net.ConnectivityManager service = activity.getSystemService(android.net.ConnectivityManager.class);
        android.net.Network active = service.getActiveNetwork();
        if (offline) {
            check(active == null, "Launch this scenario without a default network");
            int streams = count("/api/events", "GET"), reads = count("/api/tasks", "GET");
            android.util.Log.i("BotsTeamSmoke", "Restore emulator network now");
            await(() -> service.getActiveNetwork() != null && count("/api/events", "GET") > streams && count("/api/tasks", "GET") > reads
                    && selected.taskSyncGeneration == field("taskSyncGeneration", Integer.class) && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
            check(selected == field("chat", ChatState.class) && param(last("/api/events").optString("query"), "after_id").equals(String.valueOf(cursor)), "Offline launch lost its chat or cursor");
            check(count("/api/tasks", "POST") == posts, "Network arrival resubmitted work");
            return;
        }
        check(active != null, "This scenario requires a default network");
        Field callback = ForegroundNetwork.class.getDeclaredField("callback"); callback.setAccessible(true);
        android.net.ConnectivityManager.NetworkCallback watch = (android.net.ConnectivityManager.NetworkCallback) callback.get(field("network", ForegroundNetwork.class));
        for (boolean background : new boolean[]{false, true}) {
            int streams = count("/api/events", "GET"), reads = count("/api/tasks", "GET");
            CountDownLatch gate = new CountDownLatch(1); delayedSnapshot = null; snapshotGate = gate;
            try {
                onMain(() -> invokeWith("readTaskSnapshot", new Class<?>[]{boolean.class}, true));
                await(() -> delayedSnapshot != null);
                onMain(() -> {
                    if (background) {
                        callActivityOnPause(activity);
                        ChatCache cache = field("chatViews", ChatCache.class);
                        cache.open("other", "inactive"); activity.onTrimMemory(android.content.ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN);
                        check(cache.size() == 1 && selected == cache.open(selected.project, selected.conversation, selected.employee), "Lost active chat under memory pressure");
                        callActivityOnResume(activity);
                        watch.onLost(active); watch.onAvailable(active);
                    } else {
                        watch.onAvailable(active); watch.onLost(active); watch.onAvailable(active); watch.onAvailable(active);
                    }
                });
                await(() -> count("/api/tasks", "GET") >= reads + 2 && selected.taskSyncGeneration == field("taskSyncGeneration", Integer.class)
                        && !field("refreshing", Boolean.class) && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
                check(delayedSnapshot.disconnected, "Replaced snapshot still connected");
                check(count("/api/events", "GET") == streams + 1, "Missing or duplicate reconnect");
                check(param(last("/api/events").optString("query"), "after_id").equals(String.valueOf(cursor)), "Cursor was reset");
            } finally { snapshotGate = null; gate.countDown(); }
            await(() -> delayedSnapshot.returnedLate); waitForIdleSync();
            onMain(() -> check(!selected.tasksFailed && !selected.tasks.isEmpty() && selected == field("chat", ChatState.class)
                    && "Keep this draft".contentEquals(field("composer", EditText.class).getText()), "Late response damaged the recovered chat"));
        }
        check(count("/api/tasks", "POST") == posts, "Recovery resubmitted work"); capture("recovered-draft");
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
        onMain(() -> invokeNow("startStream")); Thread.sleep(600);
        check(count("/api/events", "GET") == deniedStreams, "403 stream retried without leaving the app");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); invokeNow("startStream"); }); Thread.sleep(1200);
        check(count("/api/events", "GET") == deniedStreams + 1 && field("chatStatus", TextView.class).getText().toString().contains("failed"), "403 stream not re-evaluated exactly once on return, or failed state missing");
        streamStatus = 0; invoke("goBack"); projectsTab(); clickInDrawer("Native workspace");
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        oversizedEvents = true; invoke("stopStream"); invoke("startStream");
        await(() -> field("chat", ChatState.class).streamLimited); int limitedStreams = count("/api/events", "GET");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); invokeNow("startStream"); }); Thread.sleep(1200);
        check(count("/api/events", "GET") == limitedStreams, "Oversized SSE reopened after resume");
        oversizedEvents = false; invoke("goBack"); projectsTab(); clickInDrawer("Native workspace");
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        ApiClient live = field("api", ApiClient.class); int beforeExpiry = count("/api/remote-access/login", "POST"), renewed = live.reauthentications();
        expireOnce = true; invoke("stopStream"); invoke("startStream");
        await(() -> !expireOnce && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE && count("/api/remote-access/login", "POST") == beforeExpiry + 1);
        check(field("api", ApiClient.class) == live && live.reauthentications() == renewed + 1, "Expired session was not renewed silently in place");
        // Still rejected after signing in again (device removed): back to the form, no login loop.
        onMain(() -> { try { Field busy = MainActivity.class.getDeclaredField("continueBusy"); busy.setAccessible(true); busy.setBoolean(activity, true); } catch (ReflectiveOperationException e) { throw new AssertionError(e); } });
        streamStatus = 401; invoke("stopStream"); invoke("startStream");
        await(() -> field("api", ApiClient.class) == null && field("connectionStatus", TextView.class).getText().toString().contains("expired"));
        check(!field("continueBusy", Boolean.class), "Expired session retained an orphaned Continue guard");
        int expiredLogins = count("/api/remote-access/login", "POST");
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); }); Thread.sleep(1200);
        check(count("/api/remote-access/login", "POST") == expiredLogins, "401 automatically replayed login");
        streamStatus = 0;
        await(() -> field("tokenInput", EditText.class).getText().toString().equals(TOKEN));
        onMain(() -> field("connectButton", TextView.class).performClick());
        await(() -> field("drawerOpen", Boolean.class) || field("inChat", Boolean.class));
        openDrawer(); projectsTab();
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
        projectsTab();
        clickInDrawer("Native workspace");
        // This case tests a fresh dispatch target after recreation, not steering a live run.
        await(() -> field("chat", ChatState.class).loaded && field("stopButton", View.class).isEnabled());
        // The legacy-server lost-receipt scenario above is intentionally unresolved.
        // This is a different message. Simulate the user checking the known old task
        // on the desktop then explicitly dismissing its warning, without resubmitting.
        check(count("/api/tasks", "POST") == 3, "Unexpected sends before restore");
        onMain(() -> {
            String scope = field("draftKey", String.class);
            DraftStore store = field("drafts", DraftStore.class);
            JSONObject pending = store.readReceipt(scope);
            if (pending != null) store.clearReceipt(scope, pending.optString("id"));
            field("uncertainSends", java.util.Map.class).remove(scope);
        });
        invoke("stopCurrent");
        await(() -> field("chat", ChatState.class).active("conv_a", "bot_frontend", false).isEmpty());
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
        await(() -> field("sendButton", View.class).isEnabled() && field("chat", ChatState.class).active("conv_a", "bot_frontend", false).isEmpty());
        onMain(() -> { check(!field("team", Boolean.class) && field("botId", String.class).equals("bot_frontend"), "Restoration changed dispatch target"); field("sendButton", View.class).performClick(); });
        await(() -> count("/api/tasks", "POST") == 4);
        JSONObject sent = lastPost("/api/tasks").getJSONObject("body");
        check(sent.getString("mode").equals("direct") && sent.getString("assigned_employee_id").equals("bot_frontend") && sent.getString("conversation_id").equals("conv_a"), "Restored Bot sent with leader mode");
        openDrawer(); botsTab(); clickInDrawer("Frontend"); await(() -> field("composer", EditText.class) != null);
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
        invoke("goBack"); openDrawer(); projectsTab(); clickInDrawer("Native workspace"); oversizedEvents = true; invoke("stopStream"); invoke("startStream");
        await(() -> allText().contains("Live sync is paused")); int before = count("/api/events", "GET");
        invoke("startStream"); Thread.sleep(3300); waitForIdleSync();
        check(count("/api/events", "GET") == before, "Oversized event caused infinite reconnect");
        onMain(() -> check(field("chat", ChatState.class).streamLimited, "Oversized stream not marked terminal"));
        oversizedEvents = false;
    }
    // ---------------------------------------------------------------- Permission modes and SSH reconnect
    // Sheets and confirmation dialogs are separate windows, so these checks read and click the
    // focused window through the accessibility tree, as a user would.
    private static boolean uiMatches(android.view.accessibility.AccessibilityNodeInfo node, String value) {
        CharSequence text = node.getText(), description = node.getContentDescription();
        return (text != null && value.equalsIgnoreCase(text.toString())) || (description != null && (value.equalsIgnoreCase(description.toString()) || description.toString().startsWith(value + " · ")));
    }
    private static android.view.accessibility.AccessibilityNodeInfo uiNode(android.view.accessibility.AccessibilityNodeInfo node, String value, String type) {
        if (node == null) return null;
        if (type != null ? type.contentEquals(node.getClassName() == null ? "" : node.getClassName()) : uiMatches(node, value)) return node;
        for (int i = 0; i < node.getChildCount(); i++) { android.view.accessibility.AccessibilityNodeInfo found = uiNode(node.getChild(i), value, type); if (found != null) return found; }
        return null;
    }
    private static void uiCollect(android.view.accessibility.AccessibilityNodeInfo node, StringBuilder out) {
        if (node == null) return;
        if (node.getText() != null && !node.isPassword()) out.append(node.getText()).append('\n');
        for (int i = 0; i < node.getChildCount(); i++) uiCollect(node.getChild(i), out);
    }
    private android.view.accessibility.AccessibilityNodeInfo uiRoot() { try { return getUiAutomation().getRootInActiveWindow(); } catch (RuntimeException unavailable) { return null; } }
    private String uiText() { StringBuilder out = new StringBuilder(); uiCollect(uiRoot(), out); return out.toString(); }
    private void uiAwait(String what, BooleanSupplier condition) throws Exception {
        for (int i = 0; i < 200; i++) { waitForIdleSync(); if (condition.getAsBoolean()) return; Thread.sleep(50); }
        throw new AssertionError("Timed out waiting for " + what + " in the focused window:\n" + uiText());
    }
    private void uiSee(String value) throws Exception { uiAwait("\"" + value + "\"", () -> uiText().contains(value)); }
    private void uiGone(String value) throws Exception { uiAwait("no \"" + value + "\"", () -> uiRoot() != null && !uiText().contains(value)); }
    private android.view.accessibility.AccessibilityNodeInfo uiTarget(String value) {
        android.view.accessibility.AccessibilityNodeInfo node = uiNode(uiRoot(), value, null);
        while (node != null && !node.isClickable()) node = node.getParent();
        return node != null && node.isEnabled() ? node : null;
    }
    private void uiClick(String value) throws Exception {
        // A sheet can re-render between lookup and click (e.g. after a save reply); look up and click as one step.
        for (int i = 0; i < 200; i++) {
            waitForIdleSync();
            android.view.accessibility.AccessibilityNodeInfo target = uiTarget(value);
            if (target != null && target.performAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_CLICK)) { waitForIdleSync(); return; }
            Thread.sleep(50);
        }
        throw new AssertionError("Could not click \"" + value + "\" in the focused window:\n" + uiText());
    }
    private void uiEnter(String text) throws Exception {
        uiAwait("editable input", () -> uiNode(uiRoot(), null, "android.widget.EditText") != null);
        Bundle arguments = new Bundle(); arguments.putCharSequence(android.view.accessibility.AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
        check(uiNode(uiRoot(), null, "android.widget.EditText").performAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_SET_TEXT, arguments), "Could not enter text"); waitForIdleSync();
    }
    private String chip(String name) throws Exception { AtomicReference<String> out = new AtomicReference<>(""); onMain(() -> { TextView view = field(name, TextView.class); out.set(view == null || view.getVisibility() != View.VISIBLE ? "<hidden>" : view.getText().toString()); }); return out.get(); }
    private void awaitChip(String label) throws Exception { try { await(() -> { TextView view = field("permissionChip", TextView.class); return view != null && label.contentEquals(view.getText()); }); } catch (AssertionError late) { throw new AssertionError("Permission chip is \"" + chip("permissionChip") + "\", expected \"" + label + "\"", late); } }
    private static JSONArray savedCapabilities() throws Exception { return lastPost("/api/permission-policy").getJSONObject("body").getJSONArray("capabilities"); }

    private void permissionModes() throws Exception {
        final String path = "/api/permission-policy";
        policy = new JSONArray(); sshFixture = true;
        // A directoryless direct chat has no project policy and therefore no chip.
        invoke("goBack"); invoke("loadHome"); openDrawer(); botsTab(); clickInDrawer("Frontend"); await(() -> field("composer", EditText.class) != null && field("permissionChip", TextView.class) != null);
        check(chip("permissionChip").equals("<hidden>"), "A directoryless chat shows a permission chip");
        invoke("goBack"); openDrawer(); projectsTab(); clickInDrawer("Native workspace"); awaitChip("Ask");
        check(!allText().contains("SSH not connected"), "A local project shows the SSH banner");
        int posts = count(path, "POST");
        // Escalation: confirm first, one whole-list POST, chip follows the acknowledged policy.
        onMain(() -> check(field("permissionChip", TextView.class).performClick(), "Permission chip is not tappable"));
        uiSee("Project permissions"); uiSee("/fixture/project"); uiSee("Trust this project"); capture("12-permission-sheet");
        // While a sheet is open a toast is drawn inside it (top), not as a system toast over its buttons.
        onMain(() -> invokeWith("toast", new Class<?>[]{String.class}, "Fixture sheet toast"));
        onMain(() -> { android.app.Dialog sheet = field("policySheet", android.app.Dialog.class); check(sheet != null && find(sheet.getWindow().getDecorView(), "Fixture sheet toast", false) != null, "Sheet toast not shown inside the open sheet"); });
        capture("12a-sheet-toast");
        uiClick("Allow project edits"); uiSee("Raise project permissions?");
        check(count(path, "POST") == posts && chip("permissionChip").equals("Ask"), "Policy was written or shown before the confirmation");
        uiClick("OK"); await(() -> count(path, "POST") == posts + 1);
        check(savedCapabilities().toString().equals("[\"file_write\"]"), "Allow edits saved " + savedCapabilities()); awaitChip("Edits");
        // Downgrade: no confirmation.
        uiClick("Ask each time"); await(() -> count(path, "POST") == posts + 2);
        check(savedCapabilities().length() == 0, "Ask saved " + savedCapabilities()); awaitChip("Ask");
        check(!uiText().contains("Raise project permissions?"), "A downgrade asked for confirmation");
        // A failed save keeps the old mode, is not resent, and the real policy is read again.
        policyFail = true; uiClick("Trust this project"); uiSee("Raise project permissions?"); uiClick("OK");
        await(() -> count(path, "POST") == posts + 3); uiSee("Save not confirmed and not retried"); Thread.sleep(700);
        check(count(path, "POST") == posts + 3, "A failed permission save was sent again"); awaitChip("Ask");
        // Custom capabilities: the saved list plus one ticked capability.
        uiClick("Custom capabilities & revoke…"); uiSee("Save project permissions"); uiSee("Desktop control"); capture("13-capability-sheet");
        uiClick("SSH sudo elevation"); uiClick("Save project permissions"); uiSee("Raise project permissions?"); uiClick("OK");
        await(() -> count(path, "POST") == posts + 4);
        check(savedCapabilities().toString().equals("[\"sudo\"]"), "Custom saved " + savedCapabilities()); awaitChip("Custom");
        uiSee("Custom permissions"); invoke("closePolicy");
    }
    private void sshOffline() throws Exception { sshConnected = false; sshStage = ""; invoke("loadSsh"); uiSee("SSH not connected"); uiAwait("idle Reconnect", () -> uiTarget("Reconnect") != null); }
    /** Connected as the server reports it: the attempt finished and the workspace chip says so. */
    private void sshUp() throws Exception {
        try { await(() -> !field("sshBusy", Boolean.class) && String.valueOf(field("workspaceChip", TextView.class).getContentDescription()).endsWith("Connected")); }
        catch (AssertionError late) { throw new AssertionError("SSH did not reach Connected; focused window:\n" + uiText(), late); }
        check(!allText().contains("SSH not connected") && !allText().contains("SSH connecting"), "Banner still shown while connected");
    }
    private void sshReconnect() throws Exception {
        final String reconnect = "/api/ssh/reconnect", connect = "/api/ssh/connections", trust = "/api/ssh/connections/conn-1/trust", sudo = "/api/ssh/credentials/requests/sudo-1";
        final String secret = "fixture-ssh-password-not-real";
        invoke("goBack"); openDrawer(); projectsTab(); clickInDrawer("Remote project"); clickInDrawer("Remote workspace"); await(() -> field("composer", EditText.class) != null && "proj_ssh".equals(field("project", JSONObject.class).optString("id")));
        uiSee("SSH not connected"); check(chip("permissionChip").equals("Custom"), "SSH project permission chip: " + chip("permissionChip"));
        // Saved credentials are enough.
        sshMode = "ready"; uiClick("Reconnect"); sshUp();
        check(count(reconnect, "POST") == 1 && lastPost(reconnect).getJSONObject("body").getString("project_id").equals("proj_ssh"), "Reconnect request");
        // A password is needed: typed once, sent once to the saved profile, never kept.
        sshOffline(); sshMode = "credential"; uiClick("Reconnect"); uiSee("SSH login password"); uiSee("deploy@build.example.com:22");
        android.view.accessibility.AccessibilityNodeInfo input = uiNode(uiRoot(), "", "android.widget.EditText");
        check(input != null && input.isPassword(), "Secret field is missing or not a password field");
        Bundle typed = new Bundle(); typed.putCharSequence(android.view.accessibility.AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, secret);
        check(input.performAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_SET_TEXT, typed), "Could not type the secret");
        onMain(() -> check((field("sshDialog", android.app.Dialog.class).getWindow().getAttributes().flags & WindowManager.LayoutParams.FLAG_SECURE) != 0, "Secret sheet is not a secure window"));
        uiClick("Connect"); await(() -> count(connect, "POST") == 1); sshUp();
        JSONObject sent = lastPost(connect).getJSONObject("body");
        check(sent.getString("profile_id").equals("prof-1") && sent.getInt("profile_revision") == 3 && sent.getString("credential").equals(secret), "SSH connect body " + sent.names());
        Thread.sleep(600); check(count(connect, "POST") == 1, "The SSH credential was sent again");
        onMain(() -> check(field("sshDialog", android.app.Dialog.class) == null && !allText().contains(secret), "The secret sheet or its text is still present"));
        check(!getTargetContext().getSharedPreferences("native_drafts", 0).getAll().toString().contains(secret), "The secret reached stored drafts");
        // First contact: the user may trust the offered key.
        sshOffline(); sshMode = "hostkey"; uiClick("Reconnect"); uiSee("Verify the host key"); uiSee("SHA256:fixtureOfferedKey"); capture("14-host-key-first");
        uiClick("Trust & continue"); await(() -> count(trust, "POST") == 1); sshUp();
        JSONObject accepted = lastPost(trust).getJSONObject("body");
        check(accepted.getBoolean("accept") && accepted.getString("attempt_id").equals("conn-1") && accepted.getString("challenge_id").equals("ch-1") && accepted.getString("fingerprint").equals("SHA256:fixtureOfferedKey"), "Trust body " + accepted);
        // A changed key can only be refused on the phone.
        sshOffline(); sshMode = "hostkey_changed"; uiClick("Reconnect"); uiSee("Host key changed"); uiSee("SHA256:fixturePinnedKey"); capture("15-host-key-changed");
        check(uiNode(uiRoot(), "Trust & continue", null) == null, "A changed host key can be accepted on the phone");
        uiClick("Reject"); await(() -> count(trust, "POST") == 2);
        check(!lastPost(trust).getJSONObject("body").getBoolean("accept"), "Reject accepted the host key"); uiSee("SSH not connected");
        // Helper install needs explicit consent for the offered plan.
        sshOffline(); sshMode = "install"; uiClick("Reconnect"); uiSee("Install remote tool helper"); uiSee("/home/deploy/.botsteam-remote");
        uiClick("Install & continue"); await(() -> count("/api/ssh/connections/conn-1/install", "POST") == 1); sshUp();
        JSONObject plan = lastPost("/api/ssh/connections/conn-1/install").getJSONObject("body");
        check(plan.getString("manifest_hash").equals("mh-1") && plan.getString("platform").equals("linux/amd64"), "Install body " + plan);
        // The computer could not read its saved credentials.
        sshOffline(); sshMode = "vault"; int attempts = count(reconnect, "POST"); uiClick("Reconnect"); uiSee("Credential vault unavailable on the computer"); uiSee("Retry");
        Thread.sleep(500); check(count(reconnect, "POST") == attempts + 1, "Reconnect was repeated automatically");
        onMain(() -> field("sshDialog", android.app.Dialog.class).dismiss()); uiSee("SSH not connected");
        // Managed sudo: only this project's prompt, cancelled with one request.
        sudoPending = true; invoke("loadSsh"); uiSee("Sudo password required"); uiSee("apt-get update");
        check(!uiText().contains("other-project-command"), "Another project's sudo prompt is shown"); capture("16-sudo-prompt");
        uiClick("Cancel"); await(() -> count(sudo, "POST") == 1);
        check(lastPost(sudo).getJSONObject("body").optBoolean("cancel") && !lastPost(sudo).getJSONObject("body").has("secret"), "Sudo cancel body"); uiGone("Sudo password required");
        sshMode = "ready";
    }
    // ---------------------------------------------------------------- Sidebar sync and folder picker
    private void folderPickerAndListSync() throws Exception {
        // No refresh button: a conversation created on the computer shows up in the open sidebar by itself.
        invoke("goBack"); openDrawer(); projectsTab();
        onMain(() -> { if (!field("expandedProjects", java.util.Set.class).contains("proj_native")) tap(findInDrawer("Native project")); });
        await(() -> findInDrawer("Native workspace") != null);
        onMain(() -> check(find(field("drawer", View.class), "Refresh", true) == null && find(field("drawer", View.class), "刷新", true) == null, "The sidebar still has a refresh button"));
        check(findInDrawer("Created on the computer") == null, "Fixture conversation leaked early");
        computerConversation = true;
        await(() -> findInDrawer("Created on the computer") != null);
        // Adding a folder browses the computer instead of asking for a typed path.
        uiClick("Add project"); uiClick("Folder on the computer"); uiSee("/Users/fixture"); uiSee("Code");
        check(!uiText().contains(".config"), "Hidden folders are listed by default");
        uiClick("Code"); uiSee("/Users/fixture/Code"); uiClick("picked-app"); uiSee("No subfolders"); capture("17-folder-picker");
        uiClick("Use this folder"); await(() -> count("/api/projects", "POST") == 1);
        check(lastPost("/api/projects").getJSONObject("body").getString("root_path").equals("/Users/fixture/Code/picked-app"), "Picked folder body " + lastPost("/api/projects"));
        await(() -> findInDrawer("picked-app") != null);
        uiClick("Add project"); uiClick("Folder on the computer"); uiSee("/Users/fixture"); uiClick("Code"); uiSee("/Users/fixture/Code"); uiClick("New folder"); uiSee("Create on the computer inside");
        uiEnter("../escape"); uiClick("Create");
        check(uiNode(uiRoot(), null, "android.widget.EditText").getError() != null, "Invalid folder name accepted"); check(count("/api/local/directories/create", "POST") == 0, "Invalid folder name posted");
        uiEnter("picked-app"); uiClick("Create"); uiSee("already has that name");
        check(uiNode(uiRoot(), null, "android.widget.EditText").getText().toString().equals("picked-app"), "Conflict lost folder name");
        lostFolder = true;
        uiEnter("mobile-app"); uiClick("Create"); uiSee("Creation not confirmed; not retried");
        check(count("/api/local/directories/create", "POST") == 2, "Lost folder creation was replayed");
        uiClick("View parent"); uiSee("mobile-app"); uiClick("mobile-app"); uiSee("/Users/fixture/Code/mobile-app");
        uiClick("New folder"); uiSee("Create on the computer inside"); uiEnter("新项目"); uiClick("Create"); uiSee("/Users/fixture/Code/mobile-app/新项目"); capture("18-new-folder");
        uiClick("Use this folder"); await(() -> count("/api/projects", "POST") == 2);
        check(lastPost("/api/projects").getJSONObject("body").optString("root_path").equals("/Users/fixture/Code/mobile-app/新项目"), "New folder not used as project root");
        legacyFolders = true; uiClick("Add project"); uiClick("Folder on the computer"); uiSee("Update the computer App to create folders");
        check(!uiNode(uiRoot(), "New folder", null).isEnabled(), "Old computer still offers creation"); invoke("closeFolderPicker"); legacyFolders = false;
        remoteProjectPicker(); fastToggle();
    }
    /** GPT Fast beside a GPT Bot: one write per tap, lit only after the computer's confirmation. */
    private void fastToggle() throws Exception {
        openDrawer(); botsTab();
        onMain(() -> findEdit(field("drawer", View.class)).setText("GPT Builder"));
        String off = "GPT Builder · GPT Fast mode: off, tap to turn on (may use more quota)", on = "GPT Builder · GPT Fast mode: on, tap to turn off";
        await(() -> { View v = find(field("drawer", View.class), off, true); return v != null; });
        check(find(field("drawer", View.class), "Frontend · GPT Fast mode: off, tap to turn on (may use more quota)", true) == null, "Fast toggle shown for a non-GPT Bot");
        int before = count("/api/employees/bot_gpt", "POST");
        onMain(() -> check(find(field("drawer", View.class), off, true).performClick(), "Fast toggle not clickable"));
        await(() -> count("/api/employees/bot_gpt", "POST") == before + 1 && find(field("drawer", View.class), on, true) != null);
        check(lastPost("/api/employees/bot_gpt").getJSONObject("body").getBoolean("fast_mode"), "Fast toggle did not ask to turn on");
        onMain(() -> { View toggle = find(field("drawer", View.class), on, true); for (View v = toggle; v != null && v.getParent() instanceof View; v = (View) v.getParent()) if (v.getParent() instanceof ScrollView) { int[] a = new int[2], b = new int[2]; toggle.getLocationInWindow(a); ((View) v.getParent()).getLocationInWindow(b); ((ScrollView) v.getParent()).scrollBy(0, a[1] - b[1] - 200); break; } });
        waitForIdleSync(); Thread.sleep(300); capture("20-fast-on");
        onMain(() -> find(field("drawer", View.class), on, true).performClick());
        await(() -> count("/api/employees/bot_gpt", "POST") == before + 2 && find(field("drawer", View.class), off, true) != null);
        check(!lastPost("/api/employees/bot_gpt").getJSONObject("body").getBoolean("fast_mode") && !gptFast, "Fast toggle did not turn off");
        onMain(() -> findEdit(field("drawer", View.class)).setText("")); // Keep the next project scenario independent.
    }
    /** A new remote project from the phone: saved host → connect with saved credentials → browse → new folder → open. */
    private void remoteProjectPicker() throws Exception {
        boolean wasConnected = sshConnected; sshConnected = false; sshStage = "";
        int connects = count("/api/ssh/connections", "POST");
        uiClick("Add project"); uiClick("Remote host (SSH)"); uiSee("deploy@build.example.com:22"); uiSee("Not connected");
        uiClick("deploy@build.example.com:22"); await(() -> count("/api/ssh/connections", "POST") == connects + 1);
        JSONObject sent = lastPost("/api/ssh/connections").getJSONObject("body");
        check(sent.getString("profile_id").equals("prof-1") && sent.getInt("profile_revision") == 3 && sent.getString("credential").isEmpty(), "Saved-credential connect body " + sent);
        uiSee("/home/deploy"); uiSee("apps"); check(!uiText().contains(".cache"), "Hidden remote folders listed by default");
        uiClick("apps"); uiSee("/home/deploy/apps"); uiClick("New folder"); uiSee("Create on the remote host inside");
        uiEnter("apps"); uiClick("Create"); uiSee("remote folder already exists");
        check(count("/api/ssh/connections/conn-1/directories/create", "POST") == 1, "Remote folder conflict was retried");
        uiEnter("svc"); uiClick("Create"); uiSee("/home/deploy/apps/svc"); capture("19-remote-new-folder");
        check(count("/api/ssh/connections/conn-1/directories/create", "POST") == 2, "Remote folder create count");
        uiClick("Open as remote project"); await(() -> count("/api/projects/open-remote", "POST") == 1);
        await(() -> findInDrawer("svc · deploy@build.example.com") != null);
        Thread.sleep(400); check(count("/api/projects/open-remote", "POST") == 1, "open-remote was sent again");
        sshConnected = wasConnected;
    }
    private void chatStream(boolean zh) throws Exception {
        String id = "task_stream", run = "run_current";
        JSONObject root = task(id, "proj_native", "conv_a", "project", "running", zh ? "检查手机上的聊天体验" : "Check the chat on a phone");
        JSONObject member = task("task_layout", "proj_native", "conv_a", "project", "running", "Layout").put("parent_id", id).put("assigned_employee_id", "bot_frontend").put("mode", "direct");
        JSONObject later = task("task_next", "proj_native", "conv_a", "project", "pending", zh ? "再检查夜间模式" : "Check dark mode next").put("phase", "conversation_queue").put("created_at", "2026-11-01T11:15:00Z");
        StringBuilder body = new StringBuilder();
        for (int i = 1; i <= 18; i++) body.append(zh ? "第 " + i + " 段：检查不同屏幕尺寸下的阅读位置。\n\n" : "Paragraph " + i + ": checking the reading position at different screen sizes.\n\n");
        synchronized (LOCK) {
            tasks.clear(); events.clear(); tasks.add(root); tasks.add(member); tasks.add(later);
            event(id, run, "run_starting", "bot_leader"); event(id, run, "text_delta", body.toString());
        }
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains(zh ? "第 18 段" : "Paragraph 18") && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        waitForIdleSync();
        TranscriptScroll scroll = field("messageScroll", TranscriptScroll.class);
        TextView target = field("targetButton", TextView.class);
        int[] read = new int[1]; Object[] avatar = new Object[1];
        String count = zh ? "3 项任务 · 1 项排队" : "3 tasks · 1 queued";
        onMain(() -> {
            check(findText(count) != null, "Queued and active work not distinguished");
            check(scroll.following() && !scroll.canScrollVertically(1) && scroll.getScrollY() > 600, "Long chat did not start at the bottom");
            EditText draft = field("composer", EditText.class); draft.setText(zh ? "保留这条草稿" : "Keep this draft");
            avatar[0] = target.getCompoundDrawablesRelative()[0];
            scroll.scrollBy(0, -Math.round(84 * scroll.getResources().getDisplayMetrics().density)); read[0] = scroll.getScrollY();
            check(!scroll.following() && scroll.jump.isShown() && scroll.jump.length() == 0, "A short upward scroll did not pause following");
        });
        String tail = zh ? "小屏测试已经通过。" : "The small-screen check passed.";
        event(id, run, "text_delta", tail);
        await(() -> allText().contains(tail) && scroll.jump.length() > 0); waitForIdleSync();
        onMain(() -> {
            check(scroll.getScrollY() == read[0], "Streaming pulled reader to the end");
            check(scroll.jump.getTop() >= scroll.getBottom(), "Reply indicator covered the transcript");
            check(avatar[0] != null && target.getCompoundDrawablesRelative()[0] == avatar[0], "Streaming rebuilt the target avatar");
            check(field("stopButton", View.class).getGlobalVisibleRect(new Rect()), "Stop not visible");
        });
        capture("stream-reading");
        onMain(() -> { scroll.jump.performClick(); check(!scroll.canScrollVertically(1) && !scroll.jump.isShown(), "Jump did not reach the exact end"); });
        String lastLine = zh ? "继续验证下一种布局。" : "Checking the next layout.";
        event(id, run, "text_delta", "\n\n" + lastLine);
        await(() -> allText().contains(lastLine)); waitForIdleSync();
        onMain(() -> {
            check(scroll.following() && !scroll.canScrollVertically(1), "Jump did not resume following");
            check(field("composer", EditText.class).getText().toString().equals(zh ? "保留这条草稿" : "Keep this draft"), "Draft lost while following");
            field("workStrip", ChatWorkStrip.class).queue.performClick();
        });
        await(() -> field("workStrip", ChatWorkStrip.class).queue.isSelected()); capture("stream-queue");
        onMain(() -> { field("workStrip", ChatWorkStrip.class).queue.performClick(); tap(findText(count)); });
        await(() -> field("tasksSheet", Dialog.class) != null && field("tasksSheet", Dialog.class).isShowing());
        check(count("/api/tasks", "POST") == 0 && count("/api/team/stop", "POST") == 0, "Inspecting work caused a write");
        invoke("closeTasks");
        waitForIdleSync();
        onMain(() -> { scroll.scrollTo(0, scroll.getScrollY() / 2); read[0] = scroll.getScrollY(); });
        synchronized (LOCK) {
            root.put("status", "completed");
            event(id, run, "task_completed", obj("status", "completed", "reply", body.toString() + tail + "\n\n" + lastLine).toString());
        }
        await(() -> findText(zh ? "收起" : "Collapse") != null && findText(zh ? "收起" : "Collapse").isShown());
        waitForIdleSync();
        onMain(() -> check(scroll.getScrollY() == read[0], "Settling a visible reply folded it under the reader"));
    }

    private void steerFollowup(boolean zh) throws Exception {
        JSONObject root = task("task_guide", "proj_native", "conv_a", "project", "running", zh ? "更新登录页面" : "Update the login screen");
        JSONObject child = task("task_ui", "proj_native", "conv_a", "project", "running", "Login").put("parent_id", "task_guide")
                .put("assigned_employee_id", "bot_frontend").put("mode", "direct").put("run_id", "run_ui");
        synchronized (LOCK) {
            tasks.clear(); events.clear(); tasks.add(root); tasks.add(child);
            event("task_guide", "run_current", "run_starting", "bot_leader");
            event("task_guide", "run_current", "text_delta", zh ? "正在调整登录页的配色。" : "Updating the login palette.");
            event("task_guide", "run_current", "steer_queued", obj("id", "steer_change", "message", zh ? "只改登录页，其他页面保持不变" : "Only change the login screen").toString());
            event("task_guide", "run_ui", "steer_recipient_delivered", obj("id", "steer_change", "recipient_task_id", "task_ui", "employee_id", "bot_frontend", "recipient_steer_id", "steer_copy").toString());
        }
        onMain(() -> { field("urlInput", EditText.class).setText(ORIGIN); field("tokenInput", EditText.class).setText(TOKEN); field("connectButton", View.class).performClick(); });
        projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains(zh ? "反馈 0/1" : "Reports 0/1") && field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        check(!allText().contains(zh ? "离开后" : "While away"), "First replay was counted as new");
        onMain(() -> callActivityOnPause(activity)); drainWork();
        synchronized (LOCK) {
            child.put("status", "completed"); root.put("status", "completed");
            event("task_ui", "run_ui", "task_completed", obj("status", "completed", "reply", zh ? "仅调整了登录页。" : "Changed only the login screen.", "steer_reports", obj("steer_copy", "applied")).toString());
            event("task_guide", "run_current", "steer_delivered", obj("id", "steer_change").toString());
            event("task_guide", "run_current", "task_completed", obj("status", "completed", "reply", zh ? "登录页已更新，其他页面保持不变。" : "Login updated. Other screens remain unchanged.").toString());
        }
        onMain(() -> callActivityOnResume(activity));
        String badge = zh ? "反馈 1/1" : "Reports 1/1", outcome = zh ? "成员自报已落实" : "Reported applied";
        await(() -> allText().contains(badge) && allText().contains(zh ? "完成 2 项" : "2 completed") && allText().contains(zh ? "成员反馈 1 条" : "1 report"));
        check(!allText().contains(outcome), "Details expanded by default"); capture("steer-compact");
        onMain(() -> tap(receiptView(field("timeline", LinearLayout.class), badge)));
        await(() -> allText().contains(outcome)); capture("steer-expanded");
        onMain(() -> tap(receiptView(field("timeline", LinearLayout.class), badge)));
        await(() -> !allText().contains(outcome));
        clickDescription(zh ? "收起离开后的进展" : "Dismiss catch-up");
        onMain(() -> check(field("catchupStrip", SteerViews.Strip.class).row.getVisibility() == View.GONE, "Catch-up not dismissed"));
        onMain(() -> { callActivityOnPause(activity); callActivityOnResume(activity); });
        await(() -> field("connectionPolicy", ConnectionPolicy.class).state() == ConnectionPolicy.State.LIVE);
        onMain(() -> check(field("catchupStrip", SteerViews.Strip.class).row.getVisibility() == View.GONE, "Repeated replay counted twice"));
        onMain(MobileProjectionChecks::steerFollowup);
    }
    private static TextView receiptView(View v, String label) {
        if (v instanceof TextView && ((TextView)v).getText().toString().contains(label)) return (TextView)v;
        if (v instanceof ViewGroup) for (int i = 0; i < ((ViewGroup)v).getChildCount(); i++) {
            TextView receipt = receiptView(((ViewGroup)v).getChildAt(i), label); if (receipt != null) return receipt;
        }
        return null;
    }
    private void steeringAcceptance(String taskID) throws Exception {
        String endpoint = "/api/tasks/" + taskID + "/steer";
        int tasksBefore = count("/api/tasks", "POST"), posts = count(endpoint, "POST");
        await(() -> !field("sending", Boolean.class));
        onMain(() -> {
            check(field("composer", EditText.class).getHint().toString().contains("Steer"), "Missing visible Steer mode");
            field("composer", EditText.class).setText("Phone steering " + taskID); field("sendButton", View.class).performClick(); field("sendButton", View.class).performClick();
        });
        await(() -> count(endpoint, "POST") == posts + 1 && field("composer", EditText.class).length() == 0);
        await(() -> allText().contains("Queued · not yet delivered"));
        JSONObject request = lastPost(endpoint).getJSONObject("body"); check(request.optString("expected_run_id").equals("run_current") && request.optString("message").equals("Phone steering " + taskID), "Steer root/run contract");
        String id = "steer_fixture_" + steerSequence;
        event(taskID, "run_current", "steer_delivered", obj("id", id).toString());
        event(taskID, "run_current", "steer_recipient_failed", obj("id", id, "recipient_task_id", "task_child", "employee_id", "bot_frontend").toString());
        await(() -> allText().contains("Delivered to Bot context") && findText("Restore to draft") != null);
        onMain(() -> field("composer", EditText.class).setText("keep my new draft")); clickText("Restore to draft");
        onMain(() -> check(field("composer", EditText.class).getText().toString().equals("keep my new draft"), "Steer restore overwrote a new draft"));
        onMain(() -> field("composer", EditText.class).setText("")); clickText("Restore to draft");
        onMain(() -> check(field("composer", EditText.class).getText().toString().equals("Phone steering " + taskID), "Steer could not restore the exact message"));
        steerLost = true;
        onMain(() -> { field("composer", EditText.class).setText("steer response lost"); field("sendButton", View.class).performClick(); });
        await(() -> !field("sending", Boolean.class)); Thread.sleep(200);
        check(count(endpoint, "POST") == posts + 2 && count("/api/tasks", "POST") == tasksBefore, "Steer created a new task or replayed a write");
        onMain(() -> check(field("composer", EditText.class).getText().toString().equals("steer response lost"), "Lost Steer response erased draft"));
        onMain(() -> field("composer", EditText.class).setText(""));
    }
    private void handoverAcceptance() throws Exception {
        synchronized (LOCK) {
            for (JSONObject task : tasks) if (task.optString("project_id").equals("proj_native") && task.optString("conversation_id").equals("conv_a")) task.put("status", "cancelled");
            tasks.add(task("task_handover", "proj_native", "conv_a", "project", "running", "Old direct run").put("mode", "direct").put("assigned_employee_id", "bot_frontend"));
        }
        openDrawer(); projectsTab(); clickInDrawer("Native workspace"); await(() -> field("chat", ChatState.class).loaded);
        int posts = count("/api/tasks", "POST"), stops = count("/api/team/stop", "POST");
        onMain(() -> {
            try { Field target = MainActivity.class.getDeclaredField("team"); target.setAccessible(true); target.set(activity, true);
                Field bot = MainActivity.class.getDeclaredField("botId"); bot.setAccessible(true); bot.set(activity, "bot_leader"); }
            catch (Exception error) { throw new RuntimeException(error); }
            invokeWith("chooseExplicitTarget", new Class<?>[]{String.class}, "team");
            field("composer", EditText.class).setText("Hand this to the team"); field("sendButton", View.class).performClick();
        });
        uiSee("Hand over to Team?"); uiClick("OK");
        await(() -> count("/api/tasks", "POST") == posts + 1 && !field("sending", Boolean.class));
        check(count("/api/team/stop", "POST") == stops + 1 && count("/api/tasks/task_handover/steer", "POST") == 0, "Handover steered or failed to stop the direct run");
        check(lastPost("/api/tasks").getJSONObject("body").optString("mode").equals("leader"), "Handover did not create a Leader turn");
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
        List<ChatState.Message> messages = state.messages("c", "", false, false);
        check(messages.size() == 3 && messages.get(1).text.equals(complete) && messages.get(2).text.equals("next run"), "Run separation or full reply projection");
        check(state.messages("other", "", false, false).isEmpty(), "Conversation leakage");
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
            check(count("/api/direct/stop", "POST") == before, "Stop sent before queue confirmation");
            field("stopConfirmation", AlertDialog.class).getButton(AlertDialog.BUTTON_POSITIVE).performClick();
        });
        onMain(() -> {
            TextView stop = field("stopButton", TextView.class);
            check(!stop.isEnabled(), "Stop button did not become busy"); stop.performClick();
        });
        await(() -> allText().contains("was not resent") && "cancelled".equals(ChatState.string(field("chat", ChatState.class).tasks.get("direct_queued"), "status")));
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
        projectsTab();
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
        onMain(() -> {
            field("stopButton", TextView.class).performClick();
            field("stopConfirmation", AlertDialog.class).getButton(AlertDialog.BUTTON_POSITIVE).performClick();
        });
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
    /** A few-column table fits the phone (cells wrap); a long code line stays reachable by a real swipe. */
    private void wideContent() throws Exception {
        android.widget.HorizontalScrollView[] wide = new android.widget.HorizontalScrollView[2]; MessageText.GridTable[] table = new MessageText.GridTable[1];
        onMain(() -> { LinearLayout timeline = field("timeline", LinearLayout.class); collectWide(timeline, wide); table[0] = findTable(timeline); });
        check(table[0] != null, "Table not rendered");
        onMain(() -> { View holder = (View) table[0].getParent(); check(table[0].getWidth() <= holder.getWidth(), "A 4-column table should fit the phone: " + table[0].getWidth() + " > " + holder.getWidth()); });
        check(wide[0] != null && wide[1] == null, "Only the long code line should need sideways scrolling");
        android.widget.HorizontalScrollView scroll = wide[0];
        onMain(() -> { ScrollView transcript = field("messageScroll", ScrollView.class); int[] a = new int[2], b = new int[2];
            scroll.getLocationInWindow(a); transcript.getLocationInWindow(b); transcript.scrollBy(0, a[1] - b[1] - transcript.getHeight() / 3); });
        waitForIdleSync(); Thread.sleep(300); capture("02b-wide");
        int[] at = new int[2]; onMain(() -> scroll.getLocationOnScreen(at));
        int y = at[1] + scroll.getHeight() / 2; swipe(at[0] + scroll.getWidth() * 4 / 5, y, at[0] + scroll.getWidth() / 8, y);
        waitForIdleSync(); Thread.sleep(500);
        int[] x = new int[1]; onMain(() -> x[0] = scroll.getScrollX());
        check(x[0] > 0, "A horizontal swipe did not scroll the long code line");
        capture("02c-code-scrolled"); onMain(() -> scroll.scrollTo(0, 0));
    }
    private static MessageText.GridTable findTable(View view) {
        if (view instanceof MessageText.GridTable) return (MessageText.GridTable) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) { MessageText.GridTable found = findTable(((ViewGroup) view).getChildAt(i)); if (found != null) return found; }
        return null;
    }
    private static void collectWide(View view, android.widget.HorizontalScrollView[] out) {
        if (view instanceof android.widget.HorizontalScrollView) {
            android.widget.HorizontalScrollView scroll = (android.widget.HorizontalScrollView) view;
            if (scroll.getChildCount() > 0 && scroll.getChildAt(0).getWidth() > scroll.getWidth() + 10) { if (out[0] == null) out[0] = scroll; else if (out[1] == null) out[1] = scroll; }
            return;
        }
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) collectWide(((ViewGroup) view).getChildAt(i), out);
    }
    private void swipe(int fromX, int y, int toX, int toY) throws Exception {
        long down = android.os.SystemClock.uptimeMillis();
        inject(android.view.MotionEvent.obtain(down, down, android.view.MotionEvent.ACTION_DOWN, fromX, y, 0));
        for (int i = 1; i <= 12; i++) { Thread.sleep(16); inject(android.view.MotionEvent.obtain(down, android.os.SystemClock.uptimeMillis(), android.view.MotionEvent.ACTION_MOVE, fromX + (toX - fromX) * i / 12f, y + (toY - y) * i / 12f, 0)); }
        inject(android.view.MotionEvent.obtain(down, android.os.SystemClock.uptimeMillis(), android.view.MotionEvent.ACTION_UP, toX, toY, 0));
    }
    private void inject(android.view.MotionEvent event) {
        event.setSource(android.view.InputDevice.SOURCE_TOUCHSCREEN);
        try { check(getUiAutomation().injectInputEvent(event, true), "Touch injection failed"); } finally { event.recycle(); }
    }
    private void capture(String name) throws Exception {
        // A sheet that was just dismissed keeps its secure window during the exit animation, which
        // blacks out the whole screenshot: retake a few times until the frame is not all black.
        Bitmap image = null;
        for (int attempt = 0; attempt < 6; attempt++) {
            if (image != null) { image.recycle(); image = null; Thread.sleep(300); }
            onMain(() -> secure(false)); waitForIdleSync(); Thread.sleep(150);
            image = getUiAutomation().takeScreenshot();
            onMain(() -> secure(true));
            if (image != null && !blackFrame(image)) break;
        }
        try { check(image != null, "Screenshot unavailable"); try (FileOutputStream out = new FileOutputStream(new File(evidence, name + ".png"))) { image.compress(Bitmap.CompressFormat.PNG, 100, out); } }
        finally { if (image != null) image.recycle(); }
    }
    private static boolean blackFrame(Bitmap image) {
        int w = image.getWidth(), h = image.getHeight();
        for (int y = 1; y < 8; y++) for (int x = 1; x < 8; x++) if ((image.getPixel(w * x / 8, h * y / 8) & 0xFFFFFF) != 0) return false;
        return true;
    }
    /** Every dialog window seen while capturing, so a sheet being dismissed (field already null) is included. */
    private final java.util.Set<android.view.Window> seenWindows = java.util.Collections.newSetFromMap(new java.util.WeakHashMap<>());
    private void secure(boolean on) {
        List<android.view.Window> windows = new ArrayList<>(); windows.add(activity.getWindow());
        for (String name : new String[]{"detailSheet", "tasksSheet", "policySheet", "capabilitySheet", "sshDialog", "modelSheet", "availabilitySheet", "contextSheetDialog", "connectionDialog"}) { android.app.Dialog sheet = field(name, android.app.Dialog.class); if (sheet != null && sheet.getWindow() != null) windows.add(sheet.getWindow()); }
        for (String pickerName : new String[]{"folderPicker", "remotePicker"}) { Object picker = field(pickerName, Object.class);
        if (picker != null) for (String name : new String[]{"sheet", "inputDialog"}) {
            try { Field dialog = picker.getClass().getDeclaredField(name); dialog.setAccessible(true); Object value = dialog.get(picker); if (value instanceof android.app.Dialog && ((android.app.Dialog) value).getWindow() != null) windows.add(((android.app.Dialog) value).getWindow()); }
            catch (ReflectiveOperationException error) { throw new RuntimeException(error); }
        } }
        seenWindows.addAll(windows); windows.addAll(seenWindows);
        for (android.view.Window window : windows) { if (on) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE); else window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE); }
    }
    private String sheetText() {
        android.app.Dialog sheet = field("tasksSheet", android.app.Dialog.class); StringBuilder out = new StringBuilder();
        if (sheet != null && sheet.getWindow() != null) collect(sheet.getWindow().getDecorView(), out);
        return out.toString();
    }
    private static int usageReads() { synchronized (LOCK) { int count = 0; for (JSONObject request : requests) if (request.optString("path").endsWith("/conversation-usage")) count++; return count; } }
    /** Token usage: an older computer falls back per round; a current one reports the whole conversation. */
    /**
     * Each conversation reopens where it was read: never drawn at the latest first and then moved.
     * A conversation left at the latest still opens at the latest.
     */
    private void readingPosition() throws Exception {
        synchronized (LOCK) {
            taskSequence++; JSONObject history = task("task_long", "proj_native", "conv_b", "project", "completed", "Long history");
            try { history.put("mode", "direct").put("assigned_employee_id", "bot_frontend"); } catch (Exception impossible) { throw new RuntimeException(impossible); }
            tasks.add(history);
            StringBuilder reply = new StringBuilder(); for (int i = 1; i <= 80; i++) reply.append("Paragraph ").append(i).append(" of the long reply.\n\n");
            event("task_long", "run_long", "run_starting", "bot_frontend");
            event("task_long", "run_long", "task_completed", obj("status", "completed", "reply", reply.toString()).toString());
        }
        projectsTab();
        clickInDrawer("Second conversation"); await(() -> allText().contains("Paragraph 80")); waitForIdleSync(); Thread.sleep(300);
        // A long settled answer is folded first (no flood); its explicit expand restores the full height.
        await(() -> find(field("timeline", LinearLayout.class), "Show full reply", false) != null);
        onMain(() -> check(find(field("timeline", LinearLayout.class), "Show full reply", false).performClick(), "Show full reply not clickable"));
        await(() -> find(field("timeline", LinearLayout.class), "Collapse", false) != null); waitForIdleSync(); Thread.sleep(300);
        int[] read = new int[1];
        onMain(() -> {
            ScrollView scroll = field("messageScroll", ScrollView.class); LinearLayout list = field("timeline", LinearLayout.class);
            int end = Math.max(0, list.getHeight() + scroll.getPaddingTop() + scroll.getPaddingBottom() - scroll.getHeight());
            check(end > 1500 && Math.abs(scroll.getScrollY() - end) <= 2, "A new conversation must open at the latest: " + scroll.getScrollY() + " vs " + end);
            scroll.scrollTo(0, end / 3); read[0] = scroll.getScrollY();
        });
        waitForIdleSync(); Thread.sleep(200);
        invoke("goBack"); projectsTab(); clickInDrawer("Native workspace"); await(() -> allText().contains("A native response")); waitForIdleSync(); Thread.sleep(200);
        onMain(() -> {
            ScrollView scroll = field("messageScroll", ScrollView.class); LinearLayout list = field("timeline", LinearLayout.class);
            int end = Math.max(0, list.getHeight() + scroll.getPaddingTop() + scroll.getPaddingBottom() - scroll.getHeight());
            check(Math.abs(scroll.getScrollY() - end) <= 2, "A conversation left at the latest reopens at the latest");
        });
        // Record every frame drawn while returning: the remembered position must be the first one shown.
        List<Integer> drawn = new java.util.ArrayList<>(); android.view.ViewTreeObserver.OnDrawListener recorder = () -> {
            ScrollView scroll = field("messageScroll", ScrollView.class); LinearLayout list = field("timeline", LinearLayout.class);
            if (scroll != null && list != null && find(list, "Paragraph 80 of the long reply.", false) != null) drawn.add(scroll.getScrollY());
        };
        onMain(() -> activity.getWindow().getDecorView().getViewTreeObserver().addOnDrawListener(recorder));
        invoke("goBack"); projectsTab(); clickInDrawer("Second conversation"); await(() -> allText().contains("Paragraph 80")); waitForIdleSync(); Thread.sleep(400);
        onMain(() -> {
            activity.getWindow().getDecorView().getViewTreeObserver().removeOnDrawListener(recorder);
            ScrollView scroll = field("messageScroll", ScrollView.class);
            check(Math.abs(scroll.getScrollY() - read[0]) <= 2, "Reading position not restored: " + scroll.getScrollY() + " vs " + read[0]);
            check(!drawn.isEmpty(), "No transcript frame recorded");
            for (int y : drawn) check(Math.abs(y - read[0]) <= 2, "Transcript drawn away from its reading position first: " + drawn + " vs " + read[0]);
            check(field("newMessages", View.class).getVisibility() == View.VISIBLE, "A restored reader can jump to the latest");
        });
        invoke("goBack"); await(() -> field("drawerOpen", Boolean.class));
    }
    private void usageAcceptance() throws Exception {
        // Older computer: no conversation endpoint and no usage for a stopped round. The phone must not add anything up itself.
        int probes = usageReads();
        onMain(() -> invokeNow("backgroundTasks"));
        await(() -> sheetText().contains("2.72M tokens"));
        check(!sheetText().contains("Conversation usage") && !sheetText().contains("Round 1") && !allText().contains("This round"), "An older computer got a phone-side total:\n" + sheetText());
        check(usageReads() == probes, "An unsupported endpoint was probed again inside the same chat");
        onMain(() -> invokeNow("closeTasks"));
        // Current computer: the next chat entry probes again.
        usageCurrent = true; holdUsageSettlement = true;
        invoke("goBack"); projectsTab(); clickInDrawer("Second conversation"); await(() -> field("composer", EditText.class) != null);
        invoke("goBack"); projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains("This round 2.72M tokens · cache 93%"));
        check(!allText().contains("This round ~4.5K"), "The draining round must not expose a number yet");
        invoke("goBack"); projectsTab(); clickInDrawer("Second conversation");
        holdUsageSettlement = false; // No task fields change when the last process finishes cleanup.
        invoke("goBack"); projectsTab(); clickInDrawer("Native workspace");
        await(() -> allText().contains("This round 2.72M tokens · cache 93%") && allText().contains("This round ~4.5K tokens · cache 90%"));
        check(!allText().contains("conversation ~"), "A chat line shows this round only, not the conversation total:\n" + allText());
        capture("03a-usage-lines");
        int reads = usageReads();
        // The line under a round opens the sheet at that round with its per-Bot usage expanded.
        onMain(() -> { View line = find(activity.getWindow().getDecorView(), "This round 2.72M tokens · cache 93%", false); check(line != null && line.performClick(), "Usage line is not tappable"); });
        String[] wanted = {"Conversation usage", "~2.73M", "2 rounds · cache 93%", "Workflow · Round 1", "Workflow · Round 2 · Stopped", "~4.5K tokens · cache 90%", "2.72M tokens · cache 93%",
                "Execution pipeline", "Bot usage this round", "fixture-model", "514.1K tokens", "19% of round · cache 97%", "2.21M tokens", "81% of round · cache 92%", "~4.5K tokens\n", "1 run was interrupted"};
        // Read one consistent snapshot: the sheet may still be rebuilding as the second round's usage arrives.
        AtomicReference<String> seen = new AtomicReference<>("");
        try { await(() -> { String text = sheetText(); seen.set(text); for (String expected : wanted) if (!text.contains(expected)) return false; return true; }); }
        catch (AssertionError late) { for (String expected : wanted) check(seen.get().contains(expected), "Usage sheet misses \"" + expected + "\" in:\n" + seen.get()); throw late; }
        String sheet = seen.get();
        check(sheet.indexOf("2.21M tokens") < sheet.indexOf("514.1K tokens"), "Bots are not ranked by round usage");
        for (String gone : new String[]{"181,376", "2,516,224", "Cache read", "main chat", "phases", "23.84K / 700K", "Running total"})
            check(!sheet.contains(gone), "Usage sheet still shows \"" + gone + "\" in:\n" + sheet);
        Thread.sleep(400); capture("03b-usage-sheet");
        // Streaming re-renders the chat many times a second; an unchanged sheet keeps its views (and the tap).
        AtomicReference<View> kept = new AtomicReference<>();
        onMain(() -> kept.set(field("tasksBody", LinearLayout.class).getChildAt(1)));
        for (int i = 0; i < 5; i++) { onMain(() -> { invokeWith("renderMessages", new Class<?>[]{boolean.class}, false); invokeNow("refreshTasks"); }); Thread.sleep(60); }
        onMain(() -> check(field("tasksBody", LinearLayout.class).getChildAt(1) == kept.get(), "The tasks sheet was rebuilt without any change"));
        // The latest, partially settled round starts expanded, but must not claim a share of an unknown total.
        check(sheet.contains("~4.5K tokens\n") && !sheet.contains("100% of round"), "Incorrect partial breakdown:\n" + sheet);
        int detailReads = count("/api/tasks/task_old/usage", "GET");
        onMain(() -> {
            View body = field("tasksBody", LinearLayout.class);
            View label = find(body, "Step 1", false); check(label != null, "Missing plan stage");
            while (!label.isClickable()) label = (View) label.getParent(); check(label.performClick(), "Stage did not expand");
            View title = find(body, "Build the settings screen", false); check(title != null, "Task not shown in stage");
            StringBuilder stage = new StringBuilder(); collect((View) title.getParent().getParent().getParent(), stage);
            check(!stage.toString().toLowerCase(java.util.Locale.ROOT).contains("token") && !stage.toString().contains("2.21M"), "Stage exposes token accounting: " + stage);
        });
        check(count("/api/tasks/task_old/usage", "GET") == detailReads, "Stage toggle re-read per-Bot usage");
        check(usageReads() == reads, "The conversation total was read again without any round changing");
        // The grab handle is real: a short drag springs back, a long one dismisses.
        AtomicReference<View> grip = new AtomicReference<>(), frame = new AtomicReference<>();
        onMain(() -> { android.app.Dialog dialog = field("tasksSheet", android.app.Dialog.class); ViewGroup content = dialog.getWindow().getDecorView().findViewById(android.R.id.content);
            frame.set(content.getChildAt(0)); grip.set(((ViewGroup) content.getChildAt(0)).getChildAt(0)); });
        float density = getTargetContext().getResources().getDisplayMetrics().density;
        drag(grip.get(), 60 * density); Thread.sleep(500);
        onMain(() -> check(field("tasksSheet", android.app.Dialog.class) != null && Math.abs(frame.get().getTranslationY()) < 1, "A short drag dismissed or displaced the sheet"));
        drag(grip.get(), 220 * density);
        await(() -> field("tasksSheet", android.app.Dialog.class) == null);
    }
    private void drag(View grip, float distance) throws Exception {
        long start = android.os.SystemClock.uptimeMillis(); float x = grip.getWidth() / 2f, y = grip.getHeight() / 2f;
        for (int step = 0; step <= 6; step++) {
            final int index = step;
            onMain(() -> {
                int action = index == 0 ? android.view.MotionEvent.ACTION_DOWN : android.view.MotionEvent.ACTION_MOVE;
                android.view.MotionEvent event = android.view.MotionEvent.obtain(start, start + index * 40L, action, x, y + distance * index / 6f, 0);
                grip.dispatchTouchEvent(event); event.recycle();
            });
        }
        onMain(() -> { android.view.MotionEvent up = android.view.MotionEvent.obtain(start, start + 400, android.view.MotionEvent.ACTION_UP, x, y + distance, 0); grip.dispatchTouchEvent(up); up.recycle(); });
    }
    private void invoke(String method) throws Exception { onMain(() -> invokeNow(method)); }
    private void invokeWith(String method, Class<?>[] types, Object... args) { try { Method call = MainActivity.class.getDeclaredMethod(method, types); call.setAccessible(true); call.invoke(activity, args); } catch (Exception error) { throw new RuntimeException(error); } }
    private void openDrawer() throws Exception { onMain(() -> invokeWith("openDrawer", new Class<?>[]{boolean.class}, false)); waitForIdleSync(); }
    /** Sidebar rows live in the drawer; the chat header may show the same title, so scope the lookup. */
    private TextView findInDrawer(String value) {
        return field("drawerOpen", Boolean.class) ? DrawerViews.text(field("drawer", View.class), value) : null;
    }
    private String projectsLabel() { return getTargetContext().getResources().getBoolean(R.bool.ui_chinese) ? "项目" : "Projects"; }
    private void clickTab(String label) throws Exception {
        clickInDrawer(label);
        onMain(() -> check(findInDrawer(label) != null && findInDrawer(label).isSelected(), "Tab did not activate: " + label));
    }
    private void projectsTab() throws Exception { clickTab(projectsLabel()); }
    private void botsTab() throws Exception { clickTab("Bots"); }
    private void clickInDrawer(String value) throws Exception {
        await(() -> findInDrawer(value) != null);
        onMain(() -> check(DrawerViews.clickable(findInDrawer(value)).performClick(), "Could not click sidebar " + value));
        waitForIdleSync();
    }
    private void invokeNow(String method) { try { Method call = MainActivity.class.getDeclaredMethod(method); call.setAccessible(true); call.invoke(activity); } catch (Exception error) { throw new RuntimeException(error); } }
    private <T> T field(String name, Class<T> type) { try { Field field = MainActivity.class.getDeclaredField(name); field.setAccessible(true); return type.cast(field.get(activity)); } catch (Exception error) { throw new RuntimeException(error); } }
    /** Workbench panels cover the chat; scope lookups to the panel layer so hidden chat text cannot match. */
    private TextView inPanel(String value) { View layer = field("panelLayer", View.class); View view = layer == null ? null : find(layer, value, false); return view instanceof TextView ? (TextView) view : null; }
    private void clickInPanel(String value) throws Exception {
        await(() -> { TextView view = inPanel(value); return view != null && view.isEnabled(); });
        onMain(() -> check(inPanel(value).performClick(), "Could not click " + value)); waitForIdleSync();
    }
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
    private static JSONObject fixtureLoop() {
        boolean active = loopStatus.equals("active");
        return obj("id", "loop-fixture", "project_id", "proj_native", "conversation_id", "conv_loop", "title", "Net watch", "goal", "Run the hourly network check and report stalls",
                "criteria", "", "employee_id", "bot_frontend", "run_mode", "direct", "mode", "interval", "max_runs", 0, "interval_seconds", 3600, "runs", 2, "status", loopStatus,
                "current_task_id", "", "next_run_at", active ? "2099-01-01T10:00:00Z" : "0001-01-01T00:00:00Z", "ends_at", "2099-01-01T18:00:00Z", "created_by_task_id", "task_old",
                "revision", loopRevision, "last_error", active ? "" : "Stopped by user.", "workflow_id", "");
    }
    private static JSONObject conversationA() {
        JSONObject overrides = new JSONObject(); if (convOverride != null) put(overrides, "bot_leader", convOverride);
        return obj("id", "conv_a", "project_id", "proj_native", "title", "Native workspace", "turn_count", 1, "model_overrides", overrides, "model_revision", convRevision);
    }
    private static void put(JSONObject target, String key, Object value) { try { target.put(key, value); } catch (Exception impossible) { throw new RuntimeException(impossible); } }
    private static JSONArray readsCopy() { JSONArray out = new JSONArray(); for (int i = 0; i < notificationReads.length(); i++) out.put(notificationReads.opt(i)); return out; }
    private static String param(String query, String key) {
        if (query == null) return "";
        for (String part : query.split("&")) { int eq = part.indexOf('='); if (eq > 0 && part.substring(0, eq).equals(key)) { try { return java.net.URLDecoder.decode(part.substring(eq + 1), "UTF-8"); } catch (Exception bad) { return ""; } } }
        return "";
    }
    private static JSONObject task(String id, String project, String conv, String channel, String status, String description) { return obj("id", id, "project_id", project, "conversation_id", conv, "channel", channel, "assigned_employee_id", channel.equals("direct") ? "bot_frontend" : "bot_leader", "mode", channel.equals("direct") ? "direct" : "leader", "status", status, "description", description, "title", description, "created_at", "2026-11-01T10:0" + taskSequence + ":00Z", "run_id", "run_current"); }
    private static void event(String task, String run, String type, String payload) { synchronized (LOCK) { events.add(obj("id", events.size() + 1, "task_id", task, "run_id", run, "type", type, "payload", payload)); LOCK.notifyAll(); } }
    private static JSONObject counts(long input, long output, long read, long write) { return obj("input", input, "output", output, "cache_read", read, "cache_write", write, "total", input + output + read + write); }
    /** One round as the computer reports it: settled with its Bots, or ready=false. Fixture numbers only. */
    private static JSONObject fixtureUsage(JSONObject root, boolean legacy) {
        String id = root.optString("id"), state = root.optString("status"), employee = root.optString("assigned_employee_id");
        JSONObject out = obj("task_id", id, "project_id", root.optString("project_id"), "ready", false, "complete", false);
        if (!ChatState.terminal(state) || (legacy && !state.equals("completed"))) return out;
        try {
            out.put("ready", true); if (!legacy) out.put("status", state);
            JSONArray model = new JSONArray().put("fixture-model");
            if (id.equals("task_old")) {
                out.put("complete", true).put("known_runs", 3).put("tokens", counts(181376, 25528, 2516224, 0)).put("main_employee_id", "bot_leader")
                        .put("main_context", obj("tokens", 23839, "contextWindow", 700000))
                        .put("bots", new JSONArray().put(obj("employee_id", "bot_leader", "models", model, "tasks", 1, "runs", 2, "known_runs", 2, "missing_runs", 0, "partial_runs", 0, "tokens", counts(13203, 3102, 497792, 0)))
                                .put(obj("employee_id", "bot_frontend", "models", model, "tasks", 1, "runs", 1, "known_runs", 1, "missing_runs", 0, "partial_runs", 0, "tokens", counts(168173, 22426, 2018432, 0))));
            } else {
                // A stopped round: its only Run was interrupted, so the last sample is not final.
                out.put("complete", false).put("known_runs", 1).put("partial_runs", 1).put("tokens", counts(120, 80, 4000, 300)).put("main_employee_id", employee)
                        .put("bots", new JSONArray().put(obj("employee_id", employee, "models", model, "tasks", 1, "runs", 1, "known_runs", 1, "missing_runs", 0, "partial_runs", 1, "tokens", counts(120, 80, 4000, 300))));
            }
        } catch (Exception impossible) { throw new RuntimeException(impossible); }
        return out;
    }
    private static JSONObject fixtureConversationUsage(JSONObject root) {
        JSONArray turns = new JSONArray(); long[] sum = new long[4]; int counted = 0, live = 0, partial = 0;
        String[] keys = {"input", "output", "cache_read", "cache_write"};
        try {
            for (JSONObject task : tasks) {
                if (!task.optString("parent_id").isEmpty() || !task.optString("project_id").equals(root.optString("project_id"))
                        || !task.optString("conversation_id").equals(root.optString("conversation_id")) || !task.optString("channel").equals(root.optString("channel"))) continue;
                JSONObject usage = fixtureUsage(task, false);
                if (holdUsageSettlement && task.optString("id").equals("task_current1")) usage = obj("ready", false);
                JSONObject turn = obj("task_id", task.optString("id"), "status", task.optString("status"), "ready", usage.optBoolean("ready"), "complete", usage.optBoolean("complete"));
                if (usage.optBoolean("ready")) {
                    if (botSettingsFixture) turn.put("speed", obj("output_tokens", 2300, "duration_ms", 20000, "measured_calls", 4));
                    JSONObject spent = usage.getJSONObject("tokens"); counted++; partial += usage.optInt("partial_runs");
                    for (int i = 0; i < keys.length; i++) sum[i] += spent.getLong(keys[i]);
                    turn.put("tokens", spent).put("bots", usage.getJSONArray("bots").length()).put("known_runs", usage.optInt("known_runs")).put("partial_runs", usage.optInt("partial_runs"));
                } else live++;
                turns.put(turn);
            }
            JSONObject out = obj("task_id", root.optString("id"), "project_id", root.optString("project_id"), "conversation_id", root.optString("conversation_id"), "rounds", turns.length(),
                    "counted_rounds", counted, "live_rounds", live, "unknown_rounds", 0, "partial_runs", partial, "complete", counted > 0 && live == 0 && partial == 0, "turns", turns);
            if (counted > 0) out.put("tokens", counts(sum[0], sum[1], sum[2], sum[3]));
            return out;
        } catch (Exception impossible) { throw new RuntimeException(impossible); }
    }
    private static void reset() {
        synchronized (LOCK) {
            events.clear(); tasks.clear(); requests.clear(); permission = false; question = false; failWrite = false; revoked = false; expireOnce = false; loginOffline = false; usageCurrent = false; taskSequence = 0; computerConversation = false; pickedProject = false;
            tasks.add(task("task_old", "proj_native", "conv_a", "project", "completed", "Review the project"));
            event("task_old", "run_old", "run_starting", "bot_leader"); event("task_old", "run_old", "text_delta", "partial");
            event("task_old", "", "team_plan", obj("tasks", new JSONArray().put(obj("key", "build", "task_id", "task_member", "assigned_employee_id", "bot_frontend", "title", "Build the settings screen"))).toString());
            event("task_old", "run_old", "task_completed", obj("status", "completed", "summary", "short summary", "reply", "**A native response**\n\nYour project is ready.\n- Native navigation\n- Live updates\n\n[Download APK](/fixture/project/build/app-release.apk) · `build/app-release.apk`\n\n`No embedded webpage.`\n\n| Module | File | State | Notes |\n|---|---|---|---|\n| backend | internal/api/a_rather_long_handler_file_name.go | done | WIDE_TABLE_END a long note that makes this table much wider than a phone |\n\n```go\nfunc wideLine() string { return \"a deliberately long code line that cannot fit on a phone screen WIDE_CODE_END\" }\n```").toString());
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
        private volatile boolean disconnected, returnedLate;
        FixtureConnection(URL url) { super(url); }
        private void route() throws IOException {
            synchronized (LOCK) {
                if (response != null) return;
                String path = url.getPath(); JSONObject body = ChatState.json(sent.toString());
                requests.add(obj("path", path, "method", getRequestMethod(), "body", body, "query", url.getQuery() == null ? "" : url.getQuery(), "type", String.valueOf(getRequestProperty("Content-Type")), "size", sent.size()));
                check(!getInstanceFollowRedirects(), "Redirects enabled"); check(getRequestProperty("Authorization") == null, "Raw token sent as Bearer");
                if (path.equals("/api/remote-access/login")) { check(TOKEN.equals(body.optString("token")), "Login token body"); response = obj("csrf", "fixture-csrf", "remote", true).toString().getBytes(StandardCharsets.UTF_8); return; }
                check("botsteam_remote_session=fixture-session".equals(getRequestProperty("Cookie")), "Session cookie missing/unsafe");
                if (!getRequestMethod().equals("GET")) check("fixture-csrf".equals(getRequestProperty("X-Botsteam-CSRF")), "CSRF missing");
                if (revoked) { status = 401; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (expireOnce && !path.equals("/api/session")) { expireOnce = false; status = 401; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (path.equals("/api/events") && streamStatus != 0) { status = streamStatus; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (path.equals("/api/questions") && failQuestions) { status = 503; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (path.equals(failHomePath)) { failHomePath = ""; status = 503; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                if (pagedFixture && path.equals("/api/tasks/task_plan/plan")) {
                    JSONObject root = null; for (JSONObject task : tasks) if (task.optString("id").equals("task_plan")) root = task;
                    response = planDraft(root == null ? "cancelled" : root.optString("plan_state")).toString().getBytes(StandardCharsets.UTF_8); return;
                }
                if (pagedFixture && path.equals("/api/tasks/task_plan/plan/decision")) {
                    check(getRequestMethod().equals("POST") && body.optString("request_id").matches("[0-9a-f]{32}") && body.optString("draft_id").equals("draft_1") && body.optInt("revision") == 1
                            && body.optString("plan_digest").equals("digest_1") && body.optString("action").equals("approve") && !body.has("comments"), "Plan decision contract: " + body);
                    for (JSONObject task : tasks) if (task.optString("id").equals("task_plan")) { put(task, "phase", "running"); put(task, "plan_state", "approved"); }
                    response = obj("request_id", body.optString("request_id"), "root_task_id", "task_plan", "revision", 1, "action", "approve", "state", "approved").toString().getBytes(StandardCharsets.UTF_8); return;
                }
                if (path.startsWith("/api/tasks/") && path.endsWith("/steer")) {
                    String owner = path.split("/")[3]; String id = "steer_fixture_" + (++steerSequence);
                    event(owner, "run_current", "steer_queued", obj("id", id, "message", body.optString("message")).toString());
                    if (steerLost) { steerLost = false; throw new IOException("Simulated lost steer receipt"); }
                    response = obj("id", id, "status", "queued").toString().getBytes(StandardCharsets.UTF_8); return;
                }
                if (path.startsWith("/api/tasks/") && (path.endsWith("/usage") || path.endsWith("/conversation-usage"))) {
                    String id = path.split("/")[3]; JSONObject owner = null; boolean whole = path.endsWith("/conversation-usage");
                    for (JSONObject task : tasks) if (task.optString("id").equals(id)) owner = task;
                    // An older computer has no conversation endpoint and reports completed rounds only.
                    if (owner == null || (whole && !usageCurrent)) { status = 404; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                    response = (whole ? fixtureConversationUsage(owner) : fixtureUsage(owner, !usageCurrent)).toString().getBytes(StandardCharsets.UTF_8); return;
                }
                if (path.startsWith("/api/tasks/")) {
                    String[] parts = path.split("/"); String id = parts[3], tail = parts.length > 4 ? parts[4] : "";
                    JSONObject owner = null; for (JSONObject task : tasks) if (task.optString("id").equals(id)) owner = task;
                    if (owner != null && tail.isEmpty() && getRequestMethod().equals("GET")) {
                        if (mobileReceiptBlocked && id.startsWith("task_mobile_")) { status = 503; response = "{}".getBytes(StandardCharsets.UTF_8); return; }
                        response = owner.toString().getBytes(StandardCharsets.UTF_8); return;
                    }
                    if (owner != null && tail.equals("stats")) { response = obj("contextUsage", obj("tokens", compacted ? 12000 : 50000, "contextWindow", 200000, "percent", compacted ? 6 : 25)).toString().getBytes(StandardCharsets.UTF_8); return; }
                    if (owner != null && tail.equals("compact")) { compacted = true; response = obj("summary", "fixture summary", "tokensBefore", 50000, "estimatedTokensAfter", 12000).toString().getBytes(StandardCharsets.UTF_8); return; }
                    if (owner != null && tail.equals("retry")) {
                        JSONObject control = owner.optJSONObject("control");
                        if (control == null || body.optInt("revision", -1) != control.optInt("revision")) { status = 409; response = obj("error", "control revision conflict").toString().getBytes(StandardCharsets.UTF_8); return; }
                        String next = "task_continue" + (++continueSequence);
                        JSONObject created = task(next, owner.optString("project_id"), owner.optString("conversation_id"), owner.optString("channel"), "completed",
                                owner.optString("description") + "\n\nExplicit user continuation of " + id + ". Inspect current files.\nPrior WIP (unverified):\nhalf\nUser changes:\n" + body.optString("instructions"));
                        put(created, "created_at", "2026-11-02T00:00:0" + continueSequence + "Z"); put(created, "assigned_employee_id", body.optString("assigned_employee_id")); put(control, "replacement_task_id", next);
                        if (!owner.optString("assigned_employee_id").equals(body.optString("assigned_employee_id")) || owner.optString("mode").equals("direct")) put(created, "mode", "direct");
                        tasks.add(created); event(next, "run_continue", "run_starting", body.optString("assigned_employee_id"));
                        event(next, "run_continue", "task_completed", obj("status", "completed", "reply", "Continued and finished.").toString());
                        status = 201; response = created.toString().getBytes(StandardCharsets.UTF_8); return;
                    }
                }
                if (path.equals("/api/attachments") && getRequestMethod().equals("POST")) {
                    check("application/octet-stream".equals(getRequestProperty("Content-Type")), "Attachment upload must be one raw octet-stream body");
                    String name = param(url.getQuery(), "name"), id = "att_fixture" + (++attachmentSequence); boolean image = name.endsWith(".png");
                    JSONObject meta = obj("id", id, "name", name, "mime_type", image ? "image/png" : "text/plain", "size", sent.size(), "kind", image ? "image" : "text");
                    uploaded.put(id, meta); attachmentIds.put(name, id); status = 201; response = meta.toString().getBytes(StandardCharsets.UTF_8); return;
                }
                if (path.startsWith("/api/attachments/")) { if (getRequestMethod().equals("DELETE")) uploaded.remove(path.substring(17)); response = getRequestMethod().equals("DELETE") ? "{}".getBytes(StandardCharsets.UTF_8) : ARTIFACT; return; }
                if (path.equals("/api/files/download") && param(url.getQuery(), "folder").equals("1")) {
                    check(param(url.getQuery(), "path").equals("build") && param(url.getQuery(), "project_id").equals("proj_native"), "Folder download scope");
                    response = param(url.getQuery(), "check").equals("1") ? obj("name", "build.zip", "files", 3, "bytes", 4096).toString().getBytes(StandardCharsets.UTF_8) : FOLDER_ZIP; return;
                }
                if (path.equals("/api/files/download")) {
                    check(param(url.getQuery(), "path").equals("build/app-release.apk") && param(url.getQuery(), "project_id").equals("proj_native"), "Download scope");
                    response = param(url.getQuery(), "check").equals("1") ? obj("name", "app-release.apk", "files", 1, "bytes", ARTIFACT.length).toString().getBytes(StandardCharsets.UTF_8) : ARTIFACT; return;
                }
                Object value = new JSONObject();
                switch (path) {
                    case "/api/session": value = obj("remote", true, "csrf", "fixture-csrf"); break;
                    case "/api/status": value = obj("live_project_ids", new JSONArray().put("proj_native"), "live_project_activity", obj("proj_native", new JSONArray().put(obj("employee_id", "bot_frontend", "state", "running")).put(obj("employee_id", "bot_leader", "state", "running")))); break;
                    case "/api/projects":
                        if (getRequestMethod().equals("POST")) {
                            pickedProject = true;
                            value = obj("id", "proj_picked", "name", "picked-app", "root_path", body.optString("root_path"), "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend"); break;
                        }
                        JSONArray listed = new JSONArray().put(obj("id", "proj_native", "name", "Native project", "root_path", "/fixture/project", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend"));
                        if (largeDrawer) for (int i = 0; i < 320; i++) listed.put(obj("id", "proj_perf_" + i, "name", "Perf project " + i));
                        if (sshFixture) listed.put(obj("id", "proj_ssh", "name", "Remote project", "root_path", "", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend", "workspace", obj("kind", "ssh", "authority_id", "auth-1", "canonical_root", "/srv/app")));
                        if (remoteOpened) listed.put(obj("id", "proj_remote_new", "name", "svc · deploy@build.example.com", "root_path", "", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend", "workspace", obj("kind", "ssh", "authority_id", "auth-1", "canonical_root", "/home/deploy/apps/svc")));
                        if (pickedProject) listed.put(obj("id", "proj_picked", "name", "picked-app", "root_path", "/Users/fixture/Code/picked-app", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend"));
                        value = listed; break;
                    // Folder picker: the computer lists real folder names only, starting at its home.
                    case "/api/local/directories": {
                        String query = url.getQuery() == null ? "" : java.net.URLDecoder.decode(url.getQuery(), "UTF-8");
                        String at = query.startsWith("path=") ? query.substring(5) : "/Users/fixture";
                        JSONArray entries = new JSONArray();
                        if (at.equals("/Users/fixture")) entries.put(obj("name", ".config", "path", "/Users/fixture/.config", "hidden", true)).put(obj("name", "Code", "path", "/Users/fixture/Code", "hidden", false));
                        else if (at.equals("/Users/fixture/Code")) entries.put(obj("name", "picked-app", "path", "/Users/fixture/Code/picked-app", "hidden", false));
                        if (folderCreated && at.equals("/Users/fixture/Code")) entries.put(obj("name", "mobile-app", "path", "/Users/fixture/Code/mobile-app", "hidden", false));
                        value = obj("path", at, "parent", at.substring(0, Math.max(1, at.lastIndexOf('/'))), "home", "/Users/fixture", "entries", entries, "truncated", false, "can_create", !legacyFolders); break;
                    }
                    case "/api/local/directories/create": {
                        String name = body.optString("name"), parent = body.optString("parent");
                        if (name.equals("picked-app")) { status = 409; value = obj("error", "exists"); break; }
                        if (name.equals("mobile-app")) folderCreated = true;
                        if (lostFolder) { lostFolder = false; throw new IOException("Simulated lost creation receipt"); }
                        status = 201; value = obj("path", parent + "/" + name, "created", true); break;
                    }
                    case "/api/ssh/connections":
                        if (getRequestMethod().equals("POST")) { sshConnected = true; status = 202; value = obj("id", "conn-1", "profile_id", "prof-1", "stage", "connecting"); }
                        else value = sshConnected ? new JSONArray().put(obj("id", "conn-1", "profile_id", "prof-1", "stage", "ready", "authority_id", "auth-1", "profile_label", "deploy@build.example.com:22")) : new JSONArray();
                        break;
                    case "/api/ssh/connections/conn-1":
                        JSONObject view = obj("id", "conn-1", "profile_id", "prof-1", "stage", sshConnected ? "ready" : sshStage);
                        try {
                            if (sshConnected) view.put("authority_id", "auth-1");
                            else if (sshStage.equals("awaiting_host_key")) view.put("challenge", obj("challenge_id", "ch-1", "attempt_id", "conn-1", "target", "build.example.com:22", "algorithm", "ssh-ed25519", "fingerprint", "SHA256:fixtureOfferedKey",
                                    "known_fingerprints", sshMode.equals("hostkey_changed") ? new JSONArray().put("SHA256:fixturePinnedKey") : new JSONArray()));
                            else if (sshStage.equals("awaiting_install")) view.put("install", obj("manifest_hash", "mh-1", "platform", "linux/amd64", "helper_sha256", "0f0f", "native_path", "/home/deploy/.botsteam-remote"));
                        } catch (Exception impossible) { throw new RuntimeException(impossible); }
                        value = view; break;
                    case "/api/ssh/reconnect":
                        check(body.optString("project_id").equals("proj_ssh"), "Reconnect for the wrong project");
                        switch (sshMode) {
                            case "ready": sshConnected = true; value = obj("status", "ready"); break;
                            case "credential": status = 409; value = obj("status", "needs_credential", "profile_id", "prof-1", "error", "remote connection offline: SSH login needs your password"); break;
                            case "hostkey": case "hostkey_changed": sshStage = "awaiting_host_key"; status = 409; value = obj("status", "needs_decision", "connection_id", "conn-1", "stage", sshStage, "error", "SSH reconnect needs your decision"); break;
                            case "install": sshStage = "awaiting_install"; status = 409; value = obj("status", "needs_decision", "connection_id", "conn-1", "stage", sshStage, "error", "SSH reconnect needs your decision"); break;
                            default: status = 502; value = obj("status", "offline", "error", "remote connection offline: secure desktop credential storage unavailable");
                        }
                        break;
                    // Remote picker: the helper lists real folder names; empty path = the account's HOME.
                    case "/api/ssh/connections/conn-1/directories": {
                        String at = body.optString("path").isEmpty() ? "/home/deploy" : body.optString("path");
                        JSONArray entries = new JSONArray();
                        if (at.equals("/home/deploy")) entries.put(obj("name", ".cache", "directory", true, "path", "/home/deploy/.cache")).put(obj("name", "apps", "directory", true, "path", "/home/deploy/apps"));
                        if (at.equals("/home/deploy/apps") && remoteFolder) entries.put(obj("name", "svc", "directory", true, "path", "/home/deploy/apps/svc"));
                        value = obj("path", at, "parent", at.substring(0, Math.max(1, at.lastIndexOf('/'))), "entries", entries); break;
                    }
                    case "/api/ssh/connections/conn-1/directories/create": {
                        String name = body.optString("name"), parent = body.optString("path");
                        if (name.equals("apps")) { status = 409; value = obj("error", "remote folder already exists"); break; }
                        remoteFolder = true; value = obj("path", parent + "/" + name, "parent", parent, "entries", new JSONArray()); break;
                    }
                    case "/api/projects/open-remote":
                        check(body.optString("connection_id").equals("conn-1") && body.optString("path").equals("/home/deploy/apps/svc"), "open-remote body " + body);
                        remoteOpened = true; status = 201;
                        value = obj("id", "proj_remote_new", "name", "svc · deploy@build.example.com", "root_path", "", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend", "workspace", obj("kind", "ssh", "authority_id", "auth-1", "canonical_root", "/home/deploy/apps/svc")); break;
                    case "/api/ssh/profiles": value = new JSONArray().put(obj("id", "prof-1", "revision", 3, "config", obj("hostname", "build.example.com", "user", "deploy", "port", 22, "auth_method", "password"))); break;
                    case "/api/ssh/connections/conn-1/trust": if (body.optBoolean("accept")) sshConnected = true; else sshStage = ""; value = obj("ok", true); break;
                    case "/api/ssh/connections/conn-1/install": sshConnected = true; status = 202; value = obj("accepted", true); break;
                    case "/api/ssh/credentials/pending":
                        value = !sudoPending ? new JSONArray() : new JSONArray()
                                .put(obj("id", "sudo-1", "scope", obj("host", "build.example.com", "port", 22, "user", "deploy", "hostKey", "SHA256:fixtureOfferedKey", "kind", "sudo-password"), "task_id", "task_ssh", "run_id", "run_ssh", "project_id", "proj_ssh", "command", "apt-get update", "rejected", false))
                                .put(obj("id", "sudo-2", "scope", obj("host", "other.example.com", "port", 22, "user", "root", "hostKey", "SHA256:other", "kind", "sudo-password"), "task_id", "task_x", "run_id", "run_x", "project_id", "proj_other", "command", "other-project-command", "rejected", false));
                        break;
                    case "/api/ssh/credentials/requests/sudo-1": sudoPending = false; value = obj("ok", true); break;
                    case "/api/employees": value = new JSONArray().put(fixtureCoordinator()).put(fixtureFrontend()).put(fixtureGpt()); break;
                    case "/api/employees/bot_frontend":
                        check(getRequestMethod().equals("POST"), "Bot write must be POST");
                        if (botSettingsFixture && body.length() == 3 && body.optString("provider_id").equals("cpa") && body.optString("model_id").equals("fixture-fast") && body.optString("thinking_level").equals("off")) {
                            frontendModel = body.optString("model_id"); frontendThinking = body.optString("thinking_level");
                        } else if (botSettingsFixture && body.length() == 1 && body.opt("auto_compact") instanceof Boolean) {
                            frontendAutoCompact = body.optBoolean("auto_compact");
                        } else if (botSettingsFixture && body.length() == 1 && body.opt("fallback_fast_mode") instanceof Boolean) {
                            frontendFallbackFast = body.optBoolean("fallback_fast_mode");
                            if (loseSettingReply) { loseSettingReply = false; throw new IOException("Simulated lost Bot setting receipt"); }
                        } else if (botSettingsFixture && body.length() == 1 && body.opt("fallback_thinking_level") instanceof String) {
                            String level = body.optString("fallback_thinking_level");
                            check(frontendFallback.equals("fixture-model") && java.util.Arrays.asList("low", "medium", "high").contains(level), "Fallback level outside the fallback model's own levels: " + body);
                            frontendFallbackThinking = level;
                        } else {
                            // The settings fixture reports fallback_thinking_level; the role fixture is an older computer without it.
                            check(body.length() == (botSettingsFixture ? 3 : 2) && body.opt("fallback_provider_id") instanceof String && body.opt("fallback_model_id") instanceof String
                                    && (!botSettingsFixture || body.opt("fallback_thinking_level") instanceof String), "Fallback write included unrelated configuration: " + body);
                            frontendFallback = body.optString("fallback_model_id");
                            if (botSettingsFixture) {
                                frontendFallbackThinking = body.optString("fallback_thinking_level"); frontendFallbackFast = false;
                                check(frontendFallbackThinking.equals(frontendFallback.equals("fixture-model") ? "medium" : ""), "Fallback model change kept another model's level: " + body);
                            }
                        }
                        value = fixtureFrontend(); break;
                    case "/api/employees/bot_gpt":
                        check(getRequestMethod().equals("POST") && body.length() == 1 && body.opt("fast_mode") instanceof Boolean, "Fast toggle sent unrelated configuration: " + body);
                        gptFast = body.optBoolean("fast_mode"); value = fixtureGpt(); break;
                    case "/api/employees/bot_leader":
                        check(getRequestMethod().equals("POST") && body.length() == 1 && body.opt("enabled") instanceof Boolean, "Toggle sent unrelated configuration");
                        coordinatorEnabled = body.optBoolean("enabled"); value = fixtureCoordinator(); break;
                    case "/api/conversations/recent":
                        check(getRequestMethod().equals("GET"), "Recent list is read-only");
                        value = new JSONArray().put(obj("project_id", "proj_native", "project_name", "Native project", "conversation_id", "conv_b",
                                "employee_id", "", "title", "Second conversation", "channel", "project", "activity_at", "2026-11-01T10:10:00Z"))
                                .put(obj("project_id", "direct_fixture", "project_name", "Frontend", "conversation_id", "", "employee_id", "bot_frontend",
                                        "title", "Fixture Bot", "channel", "direct", "activity_at", "2026-11-01T10:05:00Z"));
                        if (pagedFixture) {
                            put(((JSONArray) value).optJSONObject(0), "status", "needs_attention");
                            put(((JSONArray) value).optJSONObject(0), "attention_type", "permission");
                            put(((JSONArray) value).optJSONObject(1), "status", "running");
                        }
                        break;
                    case "/api/conversations":
                        if (url.getQuery() != null && url.getQuery().contains("proj_ssh")) { value = new JSONArray().put(obj("id", "conv_ssh", "project_id", "proj_ssh", "title", "Remote workspace", "turn_count", 0)); break; }
                        JSONArray native_ = new JSONArray().put(conversationA()).put(obj("id", "conv_b", "project_id", "proj_native", "title", "Second conversation", "turn_count", 0));
                        if (computerConversation) native_.put(obj("id", "conv_computer", "project_id", "proj_native", "title", "Created on the computer", "turn_count", 0));
                        value = native_; break;
                    // Saved project permission policy: GET reads it, POST replaces the whole list.
                    case "/api/permission-policy":
                        if (getRequestMethod().equals("POST") && policyFail) { policyFail = false; status = 500; value = obj("error", "fixture save failure"); break; }
                        if (getRequestMethod().equals("POST")) policy = body.optJSONArray("capabilities") == null ? new JSONArray() : body.optJSONArray("capabilities");
                        value = obj("project_id", "proj_native", "root", "/fixture/project", "capabilities", policy); break;
                    case "/api/direct": value = obj("id", "direct_fixture", "name", "Frontend", "root_path", "", "mode", "direct", "default_employee_id", "bot_frontend"); break;
                    case "/api/direct/attach": value = obj("conversation_id", "conv_attached"); break;
                    case "/api/tasks":
                        if (getRequestMethod().equals("POST")) {
                            taskSequence++; String project = body.optString("project_id"), conv = body.optString("conversation_id");
                            String id = mobileReceiptFixture ? "task_mobile_" + body.optString("client_submission_id") : "task_current" + taskSequence; JSONObject created = task(id, project, conv, body.optString("channel"), "running", body.optString("description")); put(created, "mode", body.optString("mode")); put(created, "assigned_employee_id", body.optString("assigned_employee_id")); tasks.add(created); value = created; status = 201;
                            JSONArray bound = new JSONArray(); JSONArray ids = body.optJSONArray("attachment_ids");
                            if (ids != null) for (int i = 0; i < ids.length(); i++) { JSONObject meta = uploaded.remove(ids.optString(i)); check(meta != null, "Unknown attachment bound"); bound.put(meta); }
                            put(created, "attachments", bound);
                            event(id, "run_current", "run_starting", body.optString("assigned_employee_id")); event(id, "run_current", "text_delta", "Streaming from the API. ");
                            event(id, "run_current", "thinking_delta", "Inspecting the native implementation.");
                            event(id, "run_current", "tool_execution_end", obj("toolName", "read", "toolCallId", "call_1", "args", obj("path", "README.md"), "summary", "Read complete").toString());
                            permission = taskSequence == 1; question = taskSequence == 1;
                            if (failWrite) { failWrite = false; throw new IOException("Simulated lost response after server acceptance"); }
                        } else if (pagedFixture && !param(url.getQuery(), "tail_roots").isEmpty()) { value = pageOf(url.getQuery()); } else { JSONArray filtered = new JSONArray(); String conv = scopedFixture ? param(url.getQuery(), "conversation_id") : ""; for (JSONObject task : tasks) if (task.optString("project_id").equals(param(url.getQuery(), "project_id")) && (conv.isEmpty() || conv.equals(task.optString("conversation_id")))) filtered.put(task); value = filtered; }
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
                    case "/api/files": value = new JSONArray().put("README.md").put("src/main.go").put("build/app-release.apk"); break;
                    case "/api/skills": value = new JSONArray().put(obj("name", "release-notes", "description", "Write release notes", "active", true)).put(obj("name", "retired", "description", "", "active", false)); break;
                    case "/api/models": value = obj("models", new JSONArray()
                            .put(obj("id", "fixture-model", "provider", "cpa", "reasoning", true, "supportedThinkingLevels", new JSONArray().put("low").put("medium").put("high"), "contextWindow", 200000))
                            .put(obj("id", "fixture-fast", "provider", "cpa", "reasoning", false, "supportedThinkingLevels", new JSONArray().put("off"), "contextWindow", 128000))); break;
                    case "/api/conversations/conv_a/model":
                        if (body.optInt("revision", -1) != convRevision) { status = 409; value = obj("error", "conversation model revision changed"); break; }
                        convRevision++; convOverride = body.isNull("selection") ? null : body.optJSONObject("selection"); value = conversationA(); break;
                    case "/api/conversations/conv_a": value = conversationA(); break;
                    case "/api/conversations/conv_b": value = obj("id", "conv_b", "project_id", "proj_native", "title", "Second conversation", "turn_count", 0); break;
                    case "/api/history/projects/direct_fixture": value = obj("id", "direct_fixture", "name", "Frontend", "root_path", "", "mode", "direct", "default_employee_id", "bot_frontend"); break;
                    case "/api/history/projects/proj_native": value = obj("id", "proj_native", "name", "Native project", "root_path", "/fixture/project", "mode", "leader", "leader_employee_id", "bot_leader", "default_employee_id", "bot_frontend"); break;
                    case "/api/history/search":
                        if (param(url.getQuery(), "q").equals("older")) {
                            String before = param(url.getQuery(), "before");
                            check(before.equals("0") || before.equals("40"), "Unexpected sparse cursor");
                            value = before.equals("0") ? obj("hits", new JSONArray(), "next_before", 40)
                                    : obj("hits", new JSONArray().put(obj("task_id", "task_old", "project_id", "proj_native", "conversation_id", "conv_a", "conversation_title", "Native workspace", "source", "reply", "snippet", "…older reply…")), "next_before", 0);
                            break;
                        }
                        check(!param(url.getQuery(), "q").isEmpty() && param(url.getQuery(), "before").equals("0"), "Search query/cursor");
                        value = obj("hits", new JSONArray().put(obj("task_id", "task_old", "project_id", "proj_native", "project_name", "Native project", "conversation_id", "conv_a", "conversation_title", "Native workspace",
                                "channel", "project", "employee_id", "bot_leader", "employee_name", "Leader", "title", "Review the project", "source", "reply", "snippet", "…Your native project is ready…", "archived", false, "loop_id", "")), "next_before", 0, "scanned", 3); break;
                    case "/api/notifications": {
                        String cursor = param(url.getQuery(), "cursor");
                        boolean baseline = !cursor.startsWith(EPOCH + ":");
                        JSONArray items = new JSONArray();
                        if (!baseline && notifyPending) { notifyPending = false; items.put(obj("id", EPOCH + ":6", "task_id", "task_old", "project_id", "proj_native", "conversation_id", "conv_a", "employee_id", "", "status", "completed", "created_at", "2026-11-01T10:00:00Z")); }
                        value = obj("version", 1, "server_id", SERVER_ID, "cursor", baseline ? EPOCH + ":5" : items.length() > 0 ? EPOCH + ":6" : cursor, "retained_from", EPOCH + ":1",
                                "more", false, "reset", baseline, "gap", false, "items", items, "read_ids", readsCopy(), "ignored_ids", new JSONArray(), "pending", new JSONArray(),
                                "presence", obj("desktop_active", false, "viewing", new JSONArray()));
                        break;
                    }
                    case "/api/notifications/receipt":
                        if (!SERVER_ID.equals(body.optString("server_id"))) { status = 409; value = obj("error", "notification server changed"); break; }
                        if (body.has("id")) notificationReads.put(body.optString("id"));
                        value = obj("ok", true); break;
                    case "/api/notifications/presence": value = obj("ok", true, "ttl_seconds", 30); break;
                    case "/api/task-notifications": {
                        String cursor = param(url.getQuery(), "cursor");
                        if (cursor.isEmpty()) { value = obj("items", new JSONArray(), "cursor", EPOCH + ":5", "more", false, "reset", true, "gap", false); break; }
                        JSONArray items = new JSONArray();
                        if (notifyPending) { notifyPending = false; items.put(obj("id", EPOCH + ":6", "task_id", "task_old", "project_id", "proj_native", "conversation_id", "conv_a", "status", "completed", "created_at", "2026-11-01T10:00:00Z")); }
                        value = obj("items", items, "cursor", items.length() > 0 ? EPOCH + ":6" : cursor, "more", false, "reset", false, "gap", false); break;
                    }
                    case "/api/loops": value = new JSONArray().put(fixtureLoop()); break;
                    case "/api/loops/loop-fixture":
                        if (body.optInt("revision", -1) != loopRevision) { status = 409; value = obj("error", "loop changed or is not ready; reload before scheduling"); break; }
                        loopRevision++; loopStatus = body.optBoolean("active") ? "active" : "paused"; value = fixtureLoop(); break;
                    case "/api/conversations/conv_loop": value = obj("id", "conv_loop", "project_id", "proj_native", "title", "Loop · Net watch", "loop_id", "loop-fixture", "turn_count", 0); break;
                    case "/api/workflows": value = new JSONArray().put(obj("id", "wf_fixture", "name", "Build & review", "description", "Release changes", "revision", 1, "steps", new JSONArray()
                            .put(obj("key", "build", "employee_id", "bot_frontend", "title", "Build the app"))
                            .put(obj("key", "notes", "employee_id", "bot_leader", "title", "Update release notes"))
                            .put(obj("key", "check", "employee_id", "bot_frontend", "title", "Check the build", "depends_on", new JSONArray().put("build").put("notes"))))); break;
                    case "/api/file": value = obj("path", "README.md", "content", "# Native file contents\n\nThis content came from the file API.\n", "version", "fixture"); break;
                    case "/api/diff": value = obj("path", "README.md", "diff", "@@ -0,0 +1 @@\n+native diff line", "baseline", "git_head", "additions", 1, "deletions", 0); break;
                    case "/api/redirect": status = 302; break;
                    default: status = 404;
                }
                if (response == null) response = value.toString().getBytes(StandardCharsets.UTF_8);
            }
        }
        @Override public int getResponseCode() throws IOException {
            if (loginOffline && url.getPath().equals("/api/remote-access/login")) { offlineLogins.incrementAndGet(); throw new java.net.ConnectException("Fixture computer offline"); }
            route();
            CountDownLatch delayed = snapshotGate;
            if (delayed != null && url.getPath().equals("/api/tasks") && getRequestMethod().equals("GET")) {
                snapshotGate = null; delayedSnapshot = this;
                // A transport can finish late even after the client cancelled the request.
                long until = android.os.SystemClock.elapsedRealtime() + 15000;
                while (delayed.getCount() > 0 && android.os.SystemClock.elapsedRealtime() < until) {
                    try { delayed.await(100, TimeUnit.MILLISECONDS); } catch (InterruptedException ignored) { }
                }
                returnedLate = true; throw new IOException("Delayed snapshot");
            }
            CountDownLatch gate = inboxGate;
            if (gate != null && url.getPath().equals("/api/questions")) { try { if (!gate.await(12, TimeUnit.SECONDS)) throw new IOException("Slow inbox timed out"); } catch (InterruptedException stopped) { throw new IOException(stopped); } }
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
        @Override public InputStream getErrorStream() { return status >= 400 && response != null ? new java.io.ByteArrayInputStream(response) : null; }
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
                    if (next < events.size()) {
                        JSONObject event = events.get(next++); String conv = scopedFixture ? param(connection.getURL().getQuery(), "conversation_id") : "";
                        boolean match = conv.isEmpty();
                        if (!match) for (JSONObject task : tasks) if (task.optString("id").equals(event.optString("task_id")) && conv.equals(task.optString("conversation_id"))) { match = true; break; }
                        if (!match && !ready) continue;
                        buffer = (match ? "id: " + next + "\ndata: " + event + "\n\n" : "event: project_update\ndata: {}\n\n").getBytes(StandardCharsets.UTF_8); offset = 0;
                    }
                    else if (!ready) { ready = true; buffer = ("event: stream_ready\ndata: {\"after_id\":" + next + "}\n\n").getBytes(StandardCharsets.UTF_8); offset = 0; }
                    else try { LOCK.wait(150); } catch (InterruptedException error) { Thread.currentThread().interrupt(); throw new IOException("Interrupted"); }
                }
                if (connection.disconnected) throw new IOException("Disconnected");
                int count = Math.min(length, buffer.length - offset); System.arraycopy(buffer, offset, into, start, count); offset += count; return count;
            }
        }
    }
}
