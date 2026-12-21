package com.chi.botsteam.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Dialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.Editable;
import android.text.InputFilter;
import android.text.InputType;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.TextUtils;
import android.text.TextWatcher;
import android.text.method.PasswordTransformationMethod;
import android.text.style.BackgroundColorSpan;
import android.text.style.ForegroundColorSpan;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.OutputStream;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.time.LocalDate;
import java.time.OffsetDateTime;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;
import java.util.function.Supplier;

/**
 * Native phone client laid out like the desktop workbench: a sidebar drawer (projects,
 * conversations, team), one chat surface with a composer island, and a workbench panel.
 * The desktop webpage and its toolbar are never embedded.
 */
public final class MainActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService worker = Executors.newFixedThreadPool(3);
    // A blocked optional GET (including requests for the previous project) cannot starve the transcript.
    private final ExecutorService transcriptWorker = Executors.newSingleThreadExecutor();
    // Process-owned: an explicit clear must finish even if this Activity is destroyed.
    private static final ExecutorService credentialWorker = Executors.newSingleThreadExecutor();
    private final Object credentialGate = new Object();
    private final ConnectionPolicy connectionPolicy = new ConnectionPolicy();
    private boolean streamRunning, autoRestorePending, restoreReady, fillingForm;
    private int formGeneration;
    private Runnable streamReconnect;
    /**
     * Saved-credential sign-in that failed for a network reason retries on its own (backoff,
     * foreground only, never after a rejection). savedForm = the form still holds the saved,
     * unedited credentials, so a retry can never send something the user is still typing.
     */
    private boolean savedForm, restoreRetryPending;
    private int restoreAttempts;
    private Runnable restoreRetry;
    private android.net.ConnectivityManager.NetworkCallback networkCallback;
    private android.net.Network currentNetwork;
    private boolean networkKnown;
    private AlertDialog connectionDialog;
    private final Map<String, MessageRow> messageRows = new LinkedHashMap<>();
    private final Set<String> pendingActions = new HashSet<>();
    private NativeUi ui;
    private CredentialStore credentials;
    private DraftStore drafts;
    private volatile ApiClient api, pendingLogin;
    private FrameLayout root, shellLayer, panelLayer;
    private LinearLayout timeline, inbox, drawer, teamStrip;
    private SteerViews.Strip catchupStrip;
    private LinearLayout drawerTabs;
    private DrawerList drawerList;
    private boolean drawerMoving, syncAfterOpen, transcriptDirty;
    private static final int DRAWER_ANIMATION_MS = 220;
    private int drawerTab, recentNavigation;
    private JSONArray recents;
    private boolean recentsLoading, recentsUnsupported, recentsFailed;
    private ScrollView messageScroll, inboxScroll;
    private View scrim, statusDot;
    private EditText urlInput, tokenInput, composer;
    private TextView connectionGuide;
    private TextView connectionStatus, connectButton, notice, chatStatus, targetButton, stopButton, modelChip, teamLabel;
    private View newMessages, statusCircle;
    /** Follow the newest message until the user scrolls away (replayed history keeps following). */
    private boolean followBottom = true, touchingTranscript;
    /**
     * Each chat's last reading position for this app session: following the latest, or the first
     * visible message and its offset. It is applied inside the layout pass, before the first draw.
     */
    private static final class Spot { boolean bottom; String key = ""; int offset; }
    private final LinkedHashMap<String, Spot> readingSpots = new LinkedHashMap<String, Spot>(16, .75f, true) {
        @Override protected boolean removeEldestEntry(Map.Entry<String, Spot> eldest) { return size() > 100; }
    };
    /** pendingSpot waits for the chat's first ready render; applySpot waits for that render's layout. */
    private Spot pendingSpot, applySpot;
    /** Scope whose messages the transcript shows; empty while a chat is still loading. */
    private String shownScope = "";
    private long entryAt;
    private Boolean sendReady;
    private ImageView sendButton;
    private View workspaceFooter;
    private CheckBox reveal;
    private JSONArray projects = new JSONArray(), bots = new JSONArray(), conversations = new JSONArray();
    private JSONObject project, conversation;
    private volatile ChatState chat;
    // Keep only the last three views of the active project; eviction drops text and cursor together.
    private final LinkedHashMap<String, ChatState> chatViews = new LinkedHashMap<String, ChatState>(4, .75f, true) {
        @Override protected boolean removeEldestEntry(Map.Entry<String, ChatState> eldest) { return size() > 3; }
    };
    private static final long HOT_MS = 5000;
    private Runnable entryCatchup;
    private String botId = "", draftKey = "", panel = "", filePath = "", fileContent = "", drawerQuery = "", inboxStamp = "";
    private boolean inChat, direct, team = true, sending, connecting, clearing, refreshing, renderScheduled, drawerOpen, drawerFromBack;
    private volatile boolean destroyed, foreground;
    private volatile int sessionEpoch, streamEpoch;
    private volatile int navigation, scopeEpoch, taskSyncGeneration;
    private long lastRefresh;
    private OnBackInvokedCallback backCallback;
    private boolean restoreChat, restoreTeam = true;
    private String restoreProject = "", restoreConversation = "", restoreBot = "";
    private final Set<String> expandedProjects = new HashSet<>(), expandedCalls = new HashSet<>(), expandedMembers = new HashSet<>();
    private final Map<String, JSONArray> projectConversations = new HashMap<>();
    private final Set<String> liveProjects = new HashSet<>();
    private final Set<String> runningBots = new HashSet<>();
    private boolean botActivityKnown;
    private Dialog detailSheet;
    private String detailKey = "";
    private LinearLayout detailBody;
    private final Runnable resumeTranscript = () -> { if (transcriptDirty && !drawerMoving && !drawerOpen) renderMessages(false); };
    private final Runnable renderQueued = () -> { renderScheduled = false; if (inChat) { renderMessages(false); renderInbox(); refreshDetail(); refreshTasks(); } };
    /** Saved permission policy of policyProject as last acknowledged by the server; null = not read (or the read failed). */
    private List<String> policySaved;
    /** binding_revision of the last policy read; null when an older computer did not report one. */
    private Long policyBinding;
    private String policyProject = "", policyNote = "", metaStamp = "";
    private boolean policyLoading, policyFailed, policyBusy, sshBusy;
    private int policySeq, sshSeq;
    private TextView permissionChip, workspaceChip;
    private Dialog policySheet, capabilitySheet, sshDialog;
    private LinearLayout policyBody;
    private Runnable capabilityRefresh, sshReady, sshPoll;
    private ComputerFolderPicker folderPicker;
    /** GET /api/ssh/connections for the current SSH project; null = unknown. */
    private List<SshState.Connection> sshConnections;
    private final List<JSONObject> sudoPrompts = new ArrayList<>();
    // Desktop-parity state (see "Desktop parity" section).
    private static final int SAVE_TEXT = 51, PICK_ATTACHMENTS = 52, SAVE_DOWNLOAD = 53;
    /** GET /api/models of this session; null = not read yet. */
    private JSONArray models;
    private boolean modelsLoading, modelBusy, continueBusy, compactBusy, downloadBusy, historyOpening, notificationsLoading, searchLoading, searchProjectOnly;
    private Dialog modelSheet, contextSheetDialog;
    private LinearLayout modelBody, contextBody, attachmentStrip, searchList, notificationNav;
    private String modelQuery = "", contextScope = "", contextSignature = "", locateTask = "", locateScope = "", locateSource = "", searchQuery = "";
    /** Unsent attachments per draft scope; page memory only, like desktop. */
    private final Map<String, List<Draft>> attachmentDrafts = new HashMap<>();
    private PickScope pendingPick;
    private String[] pendingDownload;
    private TextView contextChip, searchStatus, searchMore, notificationBadge;
    private Ring contextRing;
    private View recoveryView;
    private final Map<String, JSONObject> contextStats = new HashMap<>();
    private final Map<String, Long> contextEstimates = new HashMap<>();
    private final Map<String, Integer> contextVersions = new HashMap<>();
    private int contextRequest, searchGeneration;
    private long searchBefore;
    private final List<JSONObject> searchHits = new ArrayList<>();
    private final Runnable searchDebounce = () -> runSearch(false);
    /** This server's committed inbox (results, unread, cursor, L1 snapshot); null until read. */
    private NotificationModel.State notificationState;
    /** "", syncing, ok, offline, auth, unavailable, legacy. */
    private String notificationSync = "", notificationSignature = "";
    private boolean notificationLegacy, presenceBusy, presenceAgain;
    private int notificationFailures, notificationShown = NotificationModel.SHOWN;
    /** {server_id, id} to open once the next round has re-read it. */
    private String[] notificationOpen;
    /** A failed download whose confirmed retry waits for a connection. */
    private String transferRetry;
    /** Presence lease identity of this Activity instance (random, not a device fingerprint). */
    private final String presenceClient = TransferRecords.newId() + TransferRecords.newId();
    private String presenceSent = "";
    private long lastInput = android.os.SystemClock.uptimeMillis();
    private final Runnable notificationPoll = this::pollNotifications;
    private final Runnable presenceBeat = this::sendPresence;
    /** Slash suggestions: /compact plus skills this Bot can use here (desktop context.js). */
    private LinearLayout slashStrip;
    private String skillKey = ""; private JSONArray skillList; private boolean skillsLoading;
    private final Runnable poll = new Runnable() {
        @Override public void run() {
            if (!foreground || destroyed || api == null || !inChat) return;
            refreshScope(false);
            schedulePoll();
        }
    };

    @Override public void onCreate(Bundle state) {
        // Theme mode (System / Day / Night) is chosen in Settings and applied before any view exists.
        ui = new NativeUi(this); setTheme(ui.themeStyle()); ui.onSheet = this::clearSystemToast;
        super.onCreate(state);
        drawerTab = Math.max(0, Math.min(2, getSharedPreferences("sidebar", MODE_PRIVATE).getInt("tab", 0)));
        credentials = new CredentialStore(this); drafts = new DraftStore(this);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        ui.applySystemBars(getWindow());
        root = new ShellFrame(); root.setBackgroundColor(ui.canvas); root.setSaveEnabled(false);
        root.addOnLayoutChangeListener((view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> { resizeInbox(); if (right - left != oldRight - oldLeft) placeDrawer(false); });
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
            root.setOnApplyWindowInsetsListener((view, insets) -> {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
                // Typing on a phone: give the timeline the workspace line's height while the keyboard is up.
                if (workspaceFooter != null) workspaceFooter.setVisibility(insets.isVisible(WindowInsets.Type.ime()) ? View.GONE : View.VISIBLE);
                return WindowInsets.CONSUMED;
            });
        } else root.setFitsSystemWindows(true);
        setContentView(root);
        if (Build.VERSION.SDK_INT >= 33) {
            backCallback = this::goBack;
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT, backCallback);
        }
        if (state != null) {
            restoreChat = state.getBoolean("chat"); restoreProject = state.getString("project", "");
            restoreConversation = state.getString("conversation", ""); restoreBot = state.getString("bot", "");
            restoreTeam = state.getBoolean("team", true);
            JSONObject chosen = ChatState.json(state.getString("explicit_targets", "{}"));
            for (java.util.Iterator<String> keys = chosen.keys(); keys.hasNext(); ) { String key = keys.next(); explicitTargets.put(key, chosen.optString(key)); }
        }
        AppNotifications.ensureChannels(this);
        boolean shared = isConnectionShare(getIntent()), pairing = isPairingLink(getIntent());
        connectionScreen(null, !shared && !pairing && (state == null || state.getBoolean("connected")));
        if (shared) receiveConnectionShare(getIntent());
        if (pairing) receivePairingLink(getIntent());
        // A tapped system notification: routed after the saved connection signs in again.
        if (state == null) receiveNotificationIntent(getIntent());
    }

    private String t(String zh, String en) { return zh() ? zh : en; }
    private boolean zh() { return getResources().getBoolean(R.bool.ui_chinese); }
    private static String s(JSONObject value, String key) { return ChatState.string(value, key); }
    private static String q(String value) {
        try { return URLEncoder.encode(value, "UTF-8"); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
    }
    private static JSONObject object(Object... values) {
        JSONObject out = new JSONObject();
        try { for (int i = 0; i < values.length; i += 2) out.put((String) values[i], values[i + 1]); }
        catch (Exception impossible) { throw new IllegalArgumentException(impossible); }
        return out;
    }
    private TextView sheetToast;
    private Toast systemToast;
    /** A toast shown just before a sheet opens would otherwise sit on the sheet's buttons. */
    private void clearSystemToast() { if (systemToast != null) { systemToast.cancel(); systemToast = null; } }
    /**
     * A system toast sits at the bottom of the screen, right over a bottom sheet's action buttons.
     * While a sheet is open the message appears as a pill at the sheet's top instead.
     */
    private void toast(String message) {
        android.view.Window window = openSheetWindow();
        View decor = window == null ? null : window.getDecorView();
        if (!(decor instanceof FrameLayout)) { if (systemToast != null) systemToast.cancel(); systemToast = Toast.makeText(this, message, Toast.LENGTH_SHORT); systemToast.show(); return; }
        if (sheetToast != null && sheetToast.getParent() != null) ((ViewGroup) sheetToast.getParent()).removeView(sheetToast);
        TextView pill = ui.text(message, 13.5f, ui.ink); pill.setGravity(Gravity.CENTER);
        pill.setBackground(ui.pillBackground(18)); ui.floating(pill, 4); pill.setPadding(ui.dp(16), ui.dp(10), ui.dp(16), ui.dp(10));
        FrameLayout.LayoutParams params = new FrameLayout.LayoutParams(-2, -2, Gravity.TOP | Gravity.CENTER_HORIZONTAL);
        params.topMargin = ui.dp(14); params.leftMargin = params.rightMargin = ui.dp(24);
        ((FrameLayout) decor).addView(pill, params); pill.announceForAccessibility(message); sheetToast = pill;
        pill.postDelayed(() -> { if (pill.getParent() != null) ((ViewGroup) pill.getParent()).removeView(pill); if (sheetToast == pill) sheetToast = null; }, 2400);
    }
    private android.view.Window openSheetWindow() {
        for (Dialog dialog : new Dialog[]{sshDialog, capabilitySheet, policySheet, modelSheet, availabilitySheet, contextSheetDialog, folderPicker == null ? null : folderPicker.openSheet(), remotePicker == null ? null : remotePicker.openSheet(), detailSheet, tasksSheet})
            if (dialog != null && dialog.isShowing() && dialog.getWindow() != null) return dialog.getWindow();
        return null;
    }
    /** Only acknowledgements of explicit actions, never background stream/poll/replay updates. */
    private void haptic(boolean confirm) {
        if (!foreground || destroyed) return;
        if (confirm) NativeHaptics.confirm(root); else NativeHaptics.reject(root);
    }
    private void displayError(Exception error, boolean mutation) {
        if (destroyed) return;
        if (mutation) haptic(false);
        String message;
        if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status > 0) {
            int status = ((ApiClient.Failure) error).status;
            if (status == 401) { connectionScreen(t("连接已过期或 Token 已重置，请重新连接。", "Session expired or Token reset. Please reconnect."), false); return; }
            message = status == 403 ? t("操作被拒绝，请检查电脑端的远程访问或权限。", "Access denied. Check remote access and permissions on the computer.")
                    : status == 409 ? t("电脑上的状态已变化，等界面同步后再试。", "State changed on the computer. Wait for it to sync, then try again.")
                    : t("服务器未接受请求", "Server rejected the request") + " (HTTP " + status + ")";
        } else {
            ConnectionPolicy.Problem problem = ConnectionPolicy.classify(error);
            message = problem == ConnectionPolicy.Problem.REJECTED ? t("服务器返回了无法识别的响应，请稍后重试。", "The server returned an unexpected response. Try again shortly.")
                    : problem == ConnectionPolicy.Problem.NETWORK ? (mutation ? t("连接中断。", "Connection interrupted.") : t("连接中断，恢复后会自动同步。", "Connection interrupted; it syncs again once the network is back."))
                    : problemText(problem, api != null && SecurityRules.isLan(api.origin()));
        }
        if (mutation) message += t(" 这次操作没有自动重发，恢复后请先确认结果再重试。", " The action was not resent; once reconnected, check the result before retrying.");
        showNotice(message, true);
        // A read-only network notice disappears by itself once live sync is back.
        transportNotice = !mutation && error instanceof ApiClient.Failure && ((ApiClient.Failure) error).transport;
    }
    private boolean transportNotice;
    private void showNotice(String value, boolean error) {
        transportNotice = false;
        if (notice == null) { toast(value); return; }
        notice.setText(value); notice.setTextColor(error ? ui.rose : ui.muted);
        notice.setVisibility(value.isEmpty() ? View.GONE : View.VISIBLE);
        notice.setOnClickListener(view -> { notice.setVisibility(View.GONE); if (api != null) { if (inChat) refreshScope(true); else loadHome(); } });
    }
    private void clearTransportNotice() {
        if (transportNotice && notice != null) notice.setVisibility(View.GONE);
        transportNotice = false;
    }
    private <T> void read(Callable<T> request, Consumer<T> done) { call(request, done, error -> displayError(error, false)); }
    private <T> void call(Callable<T> request, Consumer<T> done, Consumer<Exception> failed) {
        callOn(worker, request, done, failed);
    }
    private <T> void callOn(ExecutorService executor, Callable<T> request, Consumer<T> done, Consumer<Exception> failed) {
        int epoch = sessionEpoch;
        executor.execute(() -> {
            try { T result = request.call(); main.post(() -> { if (!destroyed && epoch == sessionEpoch) done.accept(result); }); }
            catch (Exception error) { main.post(() -> { if (!destroyed && epoch == sessionEpoch) failed.accept(error); }); }
        });
    }

    // ---------------------------------------------------------------- Connection

    private void connectionScreen(String message, boolean reconnect) {
        saveDraft(); stopStream(); invalidateSession(); navigation++; scopeEpoch++;
        closeFolderPicker(); cancelRestoreRetry(); restoreAttempts = 0; savedForm = false;
        main.removeCallbacks(poll); connectionPolicy.reset();
        // Another server (or a new session) shares none of these: drafts' attachments, models, inbox.
        // The inbox is shown again only after this (or another) server authenticates and identifies itself.
        main.removeCallbacks(notificationPoll); main.removeCallbacks(presenceBeat); notificationState = null; notificationSync = ""; notificationSignature = "";
        notificationLegacy = presenceBusy = presenceAgain = false; presenceSent = ""; notificationFailures = 0; notificationShown = NotificationModel.SHOWN;
        skillKey = ""; skillList = null; queueNextScope = ""; attachmentDrafts.clear(); pendingPick = null; pendingDownload = null; models = null; searchHits.clear(); searchQuery = ""; locateTask = ""; planCards.clear();
        // Old session callbacks are discarded: they can no longer release their in-flight guards.
        continueBusy = compactBusy = modelBusy = modelsLoading = downloadBusy = skillsLoading = historyOpening = notificationsLoading = searchLoading = refreshQueued = false;
        if (modelSheet != null) modelSheet.dismiss(); if (contextSheetDialog != null) contextSheetDialog.dismiss();
        if (availabilitySheet != null) availabilitySheet.dismiss();
        autoRestorePending = reconnect; restoreReady = false; formGeneration++;
        closePendingLogin(); closeDetail(); closeTasks();
        closePolicy(); resetSsh(); policySeq++; policyProject = ""; policySaved = null; policyBinding = null; policyLoading = policyFailed = policyBusy = false;
        ApiClient old = api; api = null; if (old != null) old.close();
        inChat = false; connecting = false; sending = false; refreshing = false; composer = null; notice = null; chat = null; pendingActions.clear();
        chatViews.clear();
        projects = new JSONArray(); bots = new JSONArray(); conversations = new JSONArray(); project = null; conversation = null;
        projectConversations.clear(); expandedProjects.clear(); liveProjects.clear(); panel = ""; drawerOpen = false; drawer = null; drawerList = null; workspaceFooter = null;
        runningBots.clear(); botActivityKnown = false;
        drawerMoving = syncAfterOpen = transcriptDirty = false; projectStamp = botStamp = recentStamp = null; conversationStamps.clear();
        drawerTabs = null; recents = null; recentsLoading = recentsUnsupported = recentsFailed = false; drawerQuery = ""; recentNavigation++;
        root.removeAllViews();
        ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true);
        LinearLayout content = ui.column(0); content.setGravity(Gravity.CENTER_HORIZONTAL); content.setPadding(ui.dp(22), ui.dp(36), ui.dp(22), ui.dp(28));
        scroll.addView(content, new ScrollView.LayoutParams(-1, -2)); root.addView(scroll, new FrameLayout.LayoutParams(-1, -1));
        BotAvatar mark = new BotAvatar(this, "leader"); content.addView(mark, new LinearLayout.LayoutParams(ui.dp(64), ui.dp(64))); ui.gap(content, 18);
        TextView brand = ui.strong(getString(R.string.app_name), 26); brand.setGravity(Gravity.CENTER); content.addView(brand); ui.gap(content, 8);
        TextView tagline = ui.text(getString(R.string.connect_tagline), 14, ui.muted);
        tagline.setGravity(Gravity.CENTER); content.addView(tagline, new LinearLayout.LayoutParams(-1, -2)); ui.gap(content, 22);
        // First connection only: the three things to do on the computer. Hidden once a connection is saved.
        connectionGuide = ui.text(getString(R.string.connect_guide), 13, ui.muted);
        connectionGuide.setLineSpacing(ui.dp(3), 1f); connectionGuide.setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14));
        connectionGuide.setBackground(ui.dark ? ui.outline(ui.card, ui.borderSubtle, 18) : ui.shape(ui.cardSubtle, 18));
        connectionGuide.setVisibility(View.GONE);
        LinearLayout.LayoutParams guideParams = new LinearLayout.LayoutParams(-1, -2); guideParams.bottomMargin = ui.dp(16);
        content.addView(connectionGuide, guideParams);
        LinearLayout card = ui.column(20); card.setBackground(ui.pillBackground(24)); ui.floating(card, 3);
        content.addView(card, new LinearLayout.LayoutParams(-1, -2));
        LinearLayout pairOptions = ui.row(); pairOptions.setPadding(0, 0, 0, ui.dp(8));
        TextView scanHelp = ui.button(t("扫码配对", "Scan pairing QR"), NativeUi.Kind.SUBTLE, this::pairingScanHelp);
        TextView useCode = ui.button(t("输入配对码", "Enter pairing code"), NativeUi.Kind.GHOST, () -> {
            if (connecting || clearing || urlInput == null) return;
            urlInput.requestFocus();
            android.view.inputmethod.InputMethodManager keyboard = getSystemService(android.view.inputmethod.InputMethodManager.class);
            if (keyboard != null) keyboard.showSoftInput(urlInput, android.view.inputmethod.InputMethodManager.SHOW_IMPLICIT);
        });
        pairOptions.addView(scanHelp, new LinearLayout.LayoutParams(0, ui.dp(42), 1));
        pairOptions.addView(useCode, new LinearLayout.LayoutParams(0, ui.dp(42), 1));
        card.addView(pairOptions);
        card.addView(label(getString(R.string.connect_server))); ui.gap(card, 7);
        urlInput = input(getString(R.string.connect_server_hint), false, 2048); urlInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        card.addView(urlInput, new LinearLayout.LayoutParams(-1, ui.dp(50))); ui.gap(card, 16);
        card.addView(label(getString(R.string.connect_credential))); ui.gap(card, 7);
        LinearLayout tokenRow = ui.row(); tokenRow.setBackground(ui.dark ? ui.outline(ui.input, ui.borderMedium, 14) : ui.shape(ui.cardSubtle, 14));
        tokenInput = input(getString(R.string.connect_credential_hint), true, SecurityRules.MAX_TOKEN_LENGTH);
        tokenInput.setBackground(null);
        tokenInput.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_EXTRACT_UI | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        tokenInput.setOnEditorActionListener((view, action, event) -> { if (action == EditorInfo.IME_ACTION_GO) { connect(); return true; } return false; });
        tokenRow.addView(tokenInput, new LinearLayout.LayoutParams(0, ui.dp(50), 1));
        reveal = new CheckBox(this); reveal.setButtonDrawable(null); reveal.setSaveEnabled(false);
        reveal.setContentDescription(getString(R.string.show_token)); reveal.setPadding(ui.dp(12), 0, ui.dp(12), 0);
        reveal.setCompoundDrawablesRelativeWithIntrinsicBounds(ui.icon("eye", ui.dim), null, null, null);
        reveal.setOnCheckedChangeListener((button, checked) -> {
            tokenInput.setTransformationMethod(checked ? null : PasswordTransformationMethod.getInstance()); tokenInput.setSelection(tokenInput.length());
            reveal.setContentDescription(getString(checked ? R.string.hide_token : R.string.show_token));
            reveal.setCompoundDrawablesRelativeWithIntrinsicBounds(ui.icon(checked ? "eye_off" : "eye", ui.dim), null, null, null);
        });
        tokenRow.addView(reveal, new LinearLayout.LayoutParams(-2, ui.dp(50)));
        card.addView(tokenRow, new LinearLayout.LayoutParams(-1, ui.dp(50))); ui.gap(card, 18);
        connectButton = ui.button(getString(R.string.connect_action), NativeUi.Kind.PRIMARY, this::connect); card.addView(connectButton, new LinearLayout.LayoutParams(-1, ui.dp(50)));
        ui.gap(card, 10);
        // The shared-Token "three-line details" is a fallback: one quiet entry. With nothing valid on
        // the clipboard it opens manual entry instead of failing.
        TextView paste = ui.button(getString(R.string.connect_paste), NativeUi.Kind.GHOST, this::pasteConnectionDetails); ui.setStartIcon(paste, "copy", ui.dim, 15); paste.setCompoundDrawablePadding(ui.dp(6));
        paste.setTextColor(ui.muted); paste.setTextSize(13); paste.setContentDescription(getString(R.string.connect_paste_label));
        card.addView(paste, new LinearLayout.LayoutParams(-1, ui.dp(40)));
        ui.gap(content, 16); connectionStatus = ui.text(message == null ? t("正在读取已保存连接…", "Loading saved connection…") : message, 13.5f, ui.muted);
        connectionStatus.setGravity(Gravity.CENTER); connectionStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        content.addView(connectionStatus, new LinearLayout.LayoutParams(-1, -2)); ui.gap(content, 22);
        LinearLayout security = ui.row(); security.setGravity(Gravity.CENTER);
        security.addView(ui.glyph("shield", ui.dim, 15)); TextView note = ui.text(getString(R.string.connect_security), 11.5f, ui.dim);
        note.setPadding(ui.dp(6), 0, 0, 0); security.addView(note, new LinearLayout.LayoutParams(0, -2, 1)); content.addView(security, new LinearLayout.LayoutParams(-1, -2));
        ui.gap(content, 14);
        TextView clear = ui.button(t("清除已保存连接", "Clear saved connection"), NativeUi.Kind.GHOST, () -> confirm(t("清除连接？", "Clear connection?"),
                t("删除本机加密凭据和原生草稿，不会删除电脑数据或重置 Token。", "Removes local credentials and native drafts, not server data or the Token."), this::clearConnection));
        clear.setTextColor(ui.rose); clear.setTextSize(13); content.addView(clear);
        TextWatcher edits = new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) {
                if (!fillingForm) { formGeneration++; autoRestorePending = false; restoreReady = false; savedForm = false; cancelRestoreRetry(); }
            }
            @Override public void afterTextChanged(Editable text) {}
        };
        urlInput.addTextChangedListener(edits); tokenInput.addTextChangedListener(edits);
        connectButton.setEnabled(!clearing);
        int generation = formGeneration;
        callOn(credentialWorker, credentials::load, saved -> {
            if (generation != formGeneration || clearing) return;
            if (saved != null) { fillConnectionForm(saved.origin, saved.token); restoreReady = true; savedForm = true; }
            else autoRestorePending = false;
            connectionGuide.setVisibility(saved == null ? View.VISIBLE : View.GONE);
            if (message == null) connectionStatus.setText(saved == null ? t("扫不了码？填二维码旁显示的电脑地址（如 192.168.1.5:8099）和 6 位配对码，再点连接。", "Can't scan? Enter the computer address shown next to the QR (e.g. 192.168.1.5:8099) and the 6-digit code, then tap Connect.") : t("连接已保存，点击连接即可继续。", "Saved connection ready. Tap Connect to continue."));
            maybeAutoRestore();
        }, error -> {
            if (generation != formGeneration || clearing) return;
            autoRestorePending = false;
            connectionStatus.setText(t("已保存凭据无法读取，请清除连接后重新输入。", "Saved credentials cannot be read. Clear the connection and enter them again."));
        });
    }
    private TextView label(String value) { TextView view = ui.strong(value, 12.5f); view.setTextColor(ui.muted); return view; }
    private void invalidateSession() { synchronized (credentialGate) { sessionEpoch++; } }
    private void fillConnectionForm(String origin, String token) {
        fillingForm = true;
        try { urlInput.setText(origin); tokenInput.setText(token); }
        finally { fillingForm = false; }
    }
    private void maybeAutoRestore() {
        if (!autoRestorePending || !restoreReady || !foreground || destroyed || clearing || connecting || api != null) return;
        autoRestorePending = false; connect();
    }
    private static boolean isConnectionShare(Intent intent) {
        return intent != null && Intent.ACTION_SEND.equals(intent.getAction()) && "text/plain".equals(intent.getType());
    }
    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        if (isConnectionShare(intent)) receiveConnectionShare(intent);
        else if (isPairingLink(intent)) receivePairingLink(intent);
        else receiveNotificationIntent(intent);
    }
    private static boolean isPairingLink(Intent intent) {
        return intent != null && Intent.ACTION_VIEW.equals(intent.getAction()) && intent.getData() != null && "botsteam".equals(intent.getData().getScheme());
    }
    private void receivePairingLink(Intent intent) {
        beginConnectionImport();
        String data = intent.getDataString();
        setIntent(new Intent(this, MainActivity.class)); // never keep the one-time code for Activity recreation
        final PairingLink link;
        try { link = PairingLink.parse(data); }
        catch (IllegalArgumentException ignored) { pairingError(t("配对链接无效，请在电脑上重新生成二维码。", "Invalid pairing link. Create a new QR code on the computer.")); return; }
        int epoch = sessionEpoch;
        String computer = link.name.isEmpty() ? "" : link.name + "\n";
        connectionDialog = new AlertDialog.Builder(this).setTitle(t("连接这台电脑？", "Connect to this computer?"))
                .setMessage(computer + link.origin + (SecurityRules.isLan(link.origin) ? t("\n\n局域网明文连接：只在自己信任的 Wi‑Fi 上使用，这条连接上不能输入密钥。", "\n\nCleartext LAN connection: use only on a Wi‑Fi you trust; secrets cannot be entered over it.") : "")
                        + t("\n\n电脑会为这台手机创建独立凭据，可随时在电脑上移除。请确认这是你自己的电脑。", "\n\nThe computer creates a credential for this phone that you can remove there at any time. Confirm this is your computer."))
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("配对并连接", "Pair and connect"), (dialog, which) -> {
                    if (destroyed || clearing || epoch != sessionEpoch) return;
                    pairAndConnect(link.origin, link.code);
                }).create();
        connectionDialog.show(); connectionDialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }
    private void pairingScanHelp() {
        if (connecting || clearing) return;
        new AlertDialog.Builder(this).setTitle(t("用相机扫码配对", "Pair with your camera"))
                .setMessage(t("在电脑 BotsTeam 设置 → 远程访问显示配对二维码。用手机相机扫描，打开链接，再选「在 BotsTeam App 打开」。也可直接填电脑地址和 6 位码。",
                        "On the computer, open BotsTeam Settings → Remote access and show the QR code. Scan it with your camera, open the link, and choose Open in BotsTeam. Or enter the computer address and six-digit code."))
                .setNegativeButton(t("返回", "Back"), null)
                .setPositiveButton(t("打开相机", "Open camera"), (dialog, which) -> {
                    try { startActivity(new Intent(android.provider.MediaStore.INTENT_ACTION_STILL_IMAGE_CAMERA)); }
                    catch (android.content.ActivityNotFoundException error) { pairingError(t("请打开手机相机扫码，或使用 6 位配对码。", "Open your camera to scan, or use the six-digit code.")); }
                }).show();
    }
    private void pairingError(String message) {
        if (api == null && connectionStatus != null) connectionStatus.setText(message); else showNotice(message, true);
    }
    private static String deviceName() {
        String maker = Build.MANUFACTURER == null ? "" : Build.MANUFACTURER.trim(), model = Build.MODEL == null ? "" : Build.MODEL.trim();
        String name = model.toLowerCase(Locale.ROOT).startsWith(maker.toLowerCase(Locale.ROOT)) ? model : (maker + " " + model).trim();
        return PairingLink.cleanName(name.isEmpty() ? "Android" : name);
    }
    /** Redeems a one-time code for this phone's own Token, then signs in through the normal path. */
    private void pairAndConnect(String origin, String credential) {
        if (connecting || clearing) return;
        if (api != null) connectionScreen(null, false);
        autoRestorePending = false; restoreReady = false; formGeneration++;
        restoreChat = false; restoreProject = restoreConversation = restoreBot = "";
        fillConnectionForm(origin, ""); hideKeyboard(); reveal.setChecked(false);
        connecting = true; connectButton.setEnabled(false);
        connectionStatus.setText(t("正在配对…", "Pairing…"));
        int epoch = sessionEpoch;
        worker.execute(() -> {
            try {
                String token = new NativeClient().pair(origin, credential, deviceName());
                main.post(() -> {
                    if (destroyed || epoch != sessionEpoch) return;
                    connecting = false; connectButton.setEnabled(true);
                    fillConnectionForm(origin, token); connect();
                    if (connecting) connectionStatus.setText(t("已配对，正在登录工作台…", "Paired. Signing in to the workbench…"));
                });
            } catch (Exception error) {
                main.post(() -> {
                    if (destroyed || epoch != sessionEpoch) return;
                    connecting = false; connectButton.setEnabled(true); tokenInput.setText("");
                    int status = error instanceof NativeClient.PairRejected ? ((NativeClient.PairRejected) error).status : 0;
                    connectionStatus.setText(status == 401 ? t("配对码无效、已用过或已过期，请在电脑上重新生成。", "The pairing code is invalid, used or expired. Create a new one on the computer.")
                            : status == 409 ? t("已配对的设备太多，请先在电脑上移除不用的设备。", "Too many paired devices. Remove one on the computer first.")
                            : status == 429 ? t("尝试次数过多，请一分钟后再试。", "Too many attempts. Try again in a minute.")
                            : status == 403 ? (SecurityRules.isLan(origin) ? t("电脑未开启「允许局域网直连」，或手机不在同一网络。", "LAN access is off on the computer, or the phone is on another network.") : t("远程访问未开启，或地址不是 HTTPS 入口。", "Remote access is off, or the address is not the HTTPS entry."))
                            : error instanceof javax.net.ssl.SSLException ? t("HTTPS 证书验证失败。", "HTTPS certificate verification failed.")
                            : t("配对失败，请检查地址和网络后重试。", "Pairing failed. Check the address and network."));
                });
            }
        });
    }
    private void receiveConnectionShare(Intent intent) {
        beginConnectionImport();
        CharSequence text = null;
        try { text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT); intent.removeExtra(Intent.EXTRA_TEXT); }
        catch (RuntimeException ignored) { text = null; /* Malformed external extras must not crash or reveal input. */ }
        setIntent(new Intent(this, MainActivity.class)); // Never retain credentials for Activity recreation.
        importConnectionDetails(text);
    }
    private void beginConnectionImport() {
        autoRestorePending = false; restoreReady = false; formGeneration++; savedForm = false; cancelRestoreRetry();
        if (connectionDialog != null) { connectionDialog.dismiss(); connectionDialog = null; }
        if (connecting) {
            String origin = urlInput.getText().toString(), token = tokenInput.getText().toString();
            connectionScreen(null, false); fillConnectionForm(origin, token); formGeneration++;
        }
    }
    private void importError() {
        String message = t("连接资料无效，请从电脑设置复制完整的三行资料。", "Invalid connection details. Copy the complete three-line text from computer Settings.");
        if (api == null) connectionStatus.setText(message); else showNotice(message, true);
    }
    private void pasteConnectionDetails() {
        beginConnectionImport();
        try {
            ClipboardManager clipboard = (ClipboardManager) getSystemService(CLIPBOARD_SERVICE);
            ClipData clip = clipboard.getPrimaryClip(); // Explicit user gesture; exactly one read, never at startup.
            CharSequence text = clip != null && clip.getItemCount() == 1 ? clip.getItemAt(0).getText() : null;
            final ConnectionDetails details;
            try { details = ConnectionDetails.parse(text); }
            catch (IllegalArgumentException invalid) { enterConnectionDetails(); return; } // nothing usable copied: let the user paste by hand
            confirmConnectionDetails(details);
        } catch (RuntimeException ignored) { enterConnectionDetails(); }
    }
    private void enterConnectionDetails() {
        beginConnectionImport();
        EditText field = input(t("在此粘贴三行连接资料", "Paste three-line connection text here"), true, ConnectionDetails.MAX_TEXT_LENGTH + 1);
        field.setSingleLine(false); field.setMinLines(4); field.setMaxLines(7); field.setGravity(Gravity.TOP | Gravity.START);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        field.setImeOptions(EditorInfo.IME_FLAG_NO_EXTRACT_UI | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        LinearLayout content = ui.column(20); content.addView(field, new LinearLayout.LayoutParams(-1, -2));
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle(t("输入连接资料", "Enter connection details")).setView(content)
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("检查服务器", "Review server"), null).create();
        connectionDialog = dialog;
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            final ConnectionDetails details;
            try { details = ConnectionDetails.parse(field.getText()); }
            catch (IllegalArgumentException error) { field.setError(t("连接资料无效，请粘贴完整三行。", "Invalid details. Paste all three lines.")); return; }
            field.setText(""); dialog.dismiss(); confirmConnectionDetails(details);
        }));
        dialog.show(); dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }
    private void importConnectionDetails(CharSequence text) {
        try { confirmConnectionDetails(ConnectionDetails.parse(text)); }
        catch (IllegalArgumentException ignored) { importError(); }
    }
    private void confirmConnectionDetails(ConnectionDetails details) {
        int epoch = sessionEpoch;
        connectionDialog = new AlertDialog.Builder(this).setTitle(t("确认服务器", "Confirm server"))
                .setMessage(getString(R.string.confirm_server_details, details.origin))
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("填入表单", "Fill form"), (dialog, which) -> {
                    if (destroyed || clearing || epoch != sessionEpoch) return;
                    if (api != null) connectionScreen(null, false);
                    autoRestorePending = false; restoreReady = false; formGeneration++;
                    restoreChat = false; restoreProject = restoreConversation = restoreBot = "";
                    fillConnectionForm(details.origin, details.token); reveal.setChecked(false);
                    connectionStatus.setText(t("请核对服务器，然后点击连接。", "Review the server, then tap Connect."));
                }).create();
        connectionDialog.show(); connectionDialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }
    private void closePendingLogin() {
        ApiClient pending = pendingLogin; pendingLogin = null; if (pending != null) pending.close();
    }
    private void clearConnection() {
        if (clearing) return;
        invalidateSession(); navigation++; scopeEpoch++; stopStream(); closePendingLogin();
        autoRestorePending = false; restoreReady = false; formGeneration++; main.removeCallbacks(poll);
        savedForm = false; cancelRestoreRetry(); restoreAttempts = 0;
        if (connectionDialog != null) { connectionDialog.dismiss(); connectionDialog = null; }
        ApiClient old = api; api = null; if (old != null) old.close();
        connecting = false; clearing = true; restoreChat = false; restoreProject = restoreConversation = restoreBot = "";
        connectButton.setEnabled(false); drafts.clear(); uncertainSends.clear(); urlInput.setText(""); tokenInput.setText("");
        // Signed out: no workbench's inbox, download records or task notifications stay on the phone.
        main.removeCallbacks(notificationPoll); main.removeCallbacks(presenceBeat); notificationState = null; notificationOpen = null; transferRetry = null;
        AppNotifications.cancelAllTasks(this); TransferService.clearResult(this);
        android.content.Context app = getApplicationContext();
        NotificationStore.EXECUTOR.execute(() -> { NotificationStore.get(app).clear(); TransferRecords.clear(app); });
        connectionStatus.setText(t("正在清除连接…", "Clearing connection…"));
        callOn(credentialWorker, () -> { credentials.clear(); return true; }, ignored -> {
            clearing = false; connectButton.setEnabled(true); connectionStatus.setText(t("已清除连接。", "Connection cleared."));
        }, error -> { clearing = false; connectButton.setEnabled(true); connectionStatus.setText(t("清除失败，请重试。", "Could not clear credentials. Please retry.")); });
    }
    private EditText input(String hint, boolean secret, int maximum) {
        EditText input = ui.field(hint, maximum);
        input.setInputType(InputType.TYPE_CLASS_TEXT | (secret ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_FLAG_CAP_SENTENCES));
        return input;
    }
    private void connect() {
        if (connecting || clearing || !connectButton.isEnabled()) return;
        autoRestorePending = false; restoreReady = false; formGeneration++;
        if (restoreRetry != null) { main.removeCallbacks(restoreRetry); restoreRetry = null; }
        restoreRetryPending = false;
        final String origin;
        try { origin = SecurityRules.typedOrigin(urlInput.getText().toString()); }
        catch (IllegalArgumentException error) { urlInput.setError(t("请输入电脑的局域网地址（如 192.168.1.5）或 HTTPS 地址（如 bots.example.com）", "Enter the computer's LAN address (e.g. 192.168.1.5) or HTTPS address (e.g. bots.example.com)")); return; }
        String token = tokenInput.getText().toString().trim();
        if (token.isEmpty()) { tokenInput.setError(t("请输入电脑上显示的 6 位配对码（或 Token）", "Enter the 6-digit code shown on the computer (or a Token)")); return; }
        String code = PairingLink.manualCode(token);
        if (code != null) { pairAndConnect(origin, code); return; } // pairing replaces the code with this phone's own Token
        hideKeyboard(); reveal.setChecked(false); connecting = true; connectButton.setEnabled(false);
        String connectingText = SecurityRules.isLan(origin) ? t("正在通过局域网连接（明文，仅可信 Wi‑Fi）…", "Connecting over LAN (cleartext, trusted Wi‑Fi only)…") : t("正在安全连接…", "Connecting securely…");
        connectionStatus.setText(restoreAttempts > 0 ? getString(R.string.connect_attempt, connectingText, restoreAttempts + 1) : connectingText);
        int epoch = sessionEpoch;
        worker.execute(() -> {
            ApiClient connected = null;
            try {
                connected = ApiClient.connect(origin, token);
                ApiClient result = connected;
                credentialWorker.execute(() -> {
                    try {
                        if (destroyed || epoch != sessionEpoch) { result.close(); return; }
                        pendingLogin = result;
                        if (destroyed || epoch != sessionEpoch) { result.close(); return; }
                        if (!credentials.saveIfCurrent(origin, token, credentialGate, () -> !destroyed && epoch == sessionEpoch)) { result.close(); return; }
                        main.post(() -> {
                            if (destroyed || epoch != sessionEpoch) { result.close(); return; }
                            pendingLogin = null; api = result; tokenInput.setText(""); restoreAttempts = 0; savedForm = false; loadHome();
                        });
                    } catch (Exception error) { result.close(); connectionFailed(epoch, error); }
                });
            } catch (Exception error) {
                if (connected != null) connected.close();
                connectionFailed(epoch, error);
            }
        });
    }
    private void connectionFailed(int epoch, Exception error) {
        main.post(() -> {
            if (destroyed || epoch != sessionEpoch) return;
            pendingLogin = null; connecting = false; connectButton.setEnabled(true);
            boolean lan;
            try { lan = SecurityRules.isLan(SecurityRules.typedOrigin(urlInput.getText().toString())); }
            catch (IllegalArgumentException ignored) { lan = false; }
            ConnectionPolicy.Problem problem = ConnectionPolicy.classify(error);
            String reason = problem == ConnectionPolicy.Problem.REJECTED && lan
                    ? t("局域网只接受扫码配对的设备：请在电脑上生成二维码，或输入 6 位配对码。", "LAN accepts paired devices only: scan the computer's QR code or enter the 6-digit code.")
                    : problemText(problem, lan);
            // Saved credentials + a network-type failure: keep trying on our own (foreground only).
            if (savedForm && !clearing && ConnectionPolicy.retryable(problem)) {
                restoreAttempts++; restoreRetryPending = true;
                long delay = ConnectionPolicy.restoreDelay(restoreAttempts);
                connectionStatus.setText(getString(R.string.connect_retry, reason, delay / 1000));
                scheduleRestoreRetry(delay);
            } else connectionStatus.setText(reason);
        });
    }
    /** One sentence per failure kind; never echoes server bodies. */
    private String problemText(ConnectionPolicy.Problem problem, boolean lan) {
        switch (problem) {
            case CERTIFICATE: return t("HTTPS 证书验证失败，请检查服务器证书。", "HTTPS certificate verification failed.");
            case NO_ADDRESS: return t("找不到服务器地址（域名无法解析）。请检查网络或地址。", "Server address not found (DNS). Check the network or the address.");
            case UNREACHABLE: return lan ? t("电脑没有响应：确认 BotsTeam 已打开、电脑未休眠，且手机与电脑在同一 Wi‑Fi。", "The computer did not answer: make sure BotsTeam is open, the computer is awake and both are on the same Wi‑Fi.")
                    : t("服务器没有响应：确认电脑上的 BotsTeam 与隧道 / 反向代理正在运行。", "The server did not answer: make sure BotsTeam and its tunnel / reverse proxy are running.");
            case TIMEOUT: return t("连接超时：网络较慢，或电脑暂时没有响应。", "Connection timed out: slow network, or the computer is not responding.");
            case SERVER_DOWN: return t("隧道已连通，但电脑上的 BotsTeam 没有响应。请确认电脑已开机、App 正在运行。", "The tunnel answered, but BotsTeam on the computer did not. Make sure the computer is on and the App is running.");
            case NETWORK: return t("连接中断，请检查网络。", "Connection interrupted. Check the network.");
            default: return t("连接被拒绝，请检查 Token 和远程访问开关。", "Connection rejected. Check the Token and remote access switch.");
        }
    }
    private void scheduleRestoreRetry(long delay) {
        if (restoreRetry != null) main.removeCallbacks(restoreRetry);
        restoreRetry = () -> {
            restoreRetry = null;
            if (!restoreRetryPending || !foreground || destroyed || api != null || connecting || clearing || !savedForm) return;
            connect();
        };
        if (foreground) main.postDelayed(restoreRetry, delay);
    }
    private void cancelRestoreRetry() {
        restoreRetryPending = false;
        if (restoreRetry != null) { main.removeCallbacks(restoreRetry); restoreRetry = null; }
    }

    // ---------------------------------------------------------------- Workspace data

    private void loadHome() {
        ApiClient client = api; if (client == null) return; int nav = navigation; boolean initializing = connecting;
        call(() -> new JSONArray[]{client.getArray("/api/projects"), client.getArray("/api/employees")}, values -> {
            if (nav != navigation) return;
            connecting = false; projectStamp = botStamp = null; bots = values[1]; projects = new JSONArray();
            for (int i = 0; i < values[0].length(); i++) { JSONObject value = values[0].optJSONObject(i); if (value != null && !s(value, "id").startsWith("direct_")) projects.put(value); }
            loadStatus();
            loadCachedInbox(); scheduleNotifications(notificationOpen != null ? 0 : 500);
            if (transferRetry != null) { TransferRecords.Record retry = TransferRecords.load(this, transferRetry); transferRetry = null; if (retry != null) main.post(() -> { if (api != null) retryTransfer(retry); }); }
            if (initializing) { startWorkspace(); return; }
            if (project != null && !s(project, "id").startsWith("direct_")) { JSONObject fresh = find(projects, s(project, "id")); if (fresh != null) project = fresh; }
            if (!inChat && panel.isEmpty()) showShell(); else refreshDrawer();
            for (String id : new ArrayList<>(expandedProjects)) loadConversations(id);
        }, error -> {
            if (nav != navigation) return;
            if (initializing) connectionScreen(t("登录成功，但项目或 Bot 加载失败，请重新连接。", "Signed in, but projects or Bots could not load. Please reconnect."), false);
            else displayError(error, false);
        });
    }
    /** First view after login: Activity restoration, then the last scope on this server, else the sidebar. */
    private void startWorkspace() {
        JSONObject last = drafts.lastView(api.origin());
        String wantProject = restoreChat ? restoreProject : s(last, "project"), wantConversation = restoreChat ? restoreConversation : s(last, "conversation");
        String wantBot = restoreChat ? restoreBot : s(last, "bot");
        boolean wantTeam = restoreChat ? restoreTeam : !last.has("team") || last.optBoolean("team", true);
        boolean wantChat = restoreChat || last.length() > 0;
        restoreChat = false; restoreProject = restoreConversation = restoreBot = "";
        project = find(projects, wantProject); if (project == null && projects.length() > 0) project = projects.optJSONObject(0);
        if (project != null) expandedProjects.add(s(project, "id"));
        showShell();
        if (wantChat && wantProject.startsWith("direct_") && find(bots, wantBot) != null) { openBot(find(bots, wantBot)); return; }
        if (wantChat && wantConversation.isEmpty() && !wantBot.isEmpty() && !wantTeam && project != null && wantProject.equals(s(project, "id"))) { enterChat(project, null, true, wantBot); return; }
        if (project == null) { openDrawer(false); return; }
        JSONObject selected = project; int nav = navigation; ApiClient client = api;
        read(() -> client.getArray("/api/conversations?project_id=" + q(s(selected, "id")) + "&include_activity=1"), values -> {
            if (nav != navigation) return;
            storeConversations(s(selected, "id"), values);
            JSONObject restored = wantChat && s(selected, "id").equals(wantProject) ? find(values, wantConversation) : null;
            if (restored != null) {
                // A restored draft must keep its saved target when the first snapshot arrives.
                if (!wantBot.isEmpty())
                    rememberExplicitTarget(wantConversation, wantTeam ? "team" : wantBot);
                enterChat(selected, restored, false, wantBot, wantTeam);
            }
            else openDrawer(false);
        });
    }
    private void loadStatus() {
        ApiClient client = api; if (client == null) return;
        call(() -> client.getObject("/api/status"), status -> {
            computerVersion = computerVersion(status);
            setACPSSHReady(status);
            updateDrawerActivity(status);
            refreshDrawer();
        }, ignored -> { setACPSSHReady(null); updateDrawerActivity(null); refreshDrawer(); });
    }
    /** The connected computer's build (desktop Settings shows the same stamp); empty for older hosts. */
    private String computerVersion = "";
    static String computerVersion(JSONObject status) {
        String version = s(status, "app_version").trim(), build = s(status, "app_build").trim();
        return version.isEmpty() ? "" : version + (build.isEmpty() ? "" : " · " + build);
    }
    private JSONObject find(JSONArray values, String id) {
        if (values == null || id == null || id.isEmpty()) return null;
        for (int i = 0; i < values.length(); i++) if (id.equals(s(values.optJSONObject(i), "id"))) return values.optJSONObject(i);
        return null;
    }
    private String displayName(String employee, String stored) {
        PresetBot preset = PresetBot.forName(employee, stored);
        return preset == null ? stored : getString(preset.label);
    }
    // Older servers have no switch; keep their dispatch behavior rather than guessing their model policy.
    private static boolean available(JSONObject bot) { return bot != null && bot.optBoolean("enabled", !bot.has("enabled")); }
    private int acpSSHReadySession = -1;
    private void setACPSSHReady(JSONObject status) {
        int ready = status != null && Boolean.TRUE.equals(status.opt("acp_ssh_mcp")) ? sessionEpoch : -1;
        if (acpSSHReadySession != ready) { acpSSHReadySession = ready; updateComposer(); }
    }
    private boolean sshACP(JSONObject bot) { return sshProject() && "antigravity-acp".equals(s(bot, "provider_id")); }
    private boolean sshBlocksACP(JSONObject bot) {
        if (!sshACP(bot)) return false;
        return sessionEpoch != acpSSHReadySession || sshMCPHint(bot).isEmpty();
    }
    private String sshMCPHint(JSONObject bot) {
        return RoleAvailability.sshMCPHint(bot.isNull("tool_capabilities") ? null : strings(bot, "tool_capabilities"), zh());
    }
    private boolean targetAvailable(JSONObject bot) { return targetAvailable(bot, false); }
    private boolean targetAvailable(JSONObject bot, boolean teamTarget) {
        if (!available(bot) || sshBlocksACP(bot)) return false;
        return !teamTarget || !"antigravity-acp".equals(s(bot, "provider_id")) || (RoleAvailability.coordinator(bot)
                && (bot.isNull("tool_capabilities") || strings(bot, "tool_capabilities").contains("planning")));
    }
    private String acpSSHNotice() { return t("此对象的 SSH MCP 不可用。请选择其他 Bot。", "SSH MCP is unavailable for this target. Choose another Bot."); }
    private String availability(JSONObject bot) {
        if (available(bot)) return getString(R.string.role_enabled);
        return getString(RoleAvailability.hasModel(bot) ? R.string.role_disabled : R.string.role_no_model);
    }
    private boolean newTaskAllowed(String id, boolean teamTarget) {
        JSONObject bot = find(bots, id);
        if (targetAvailable(bot, teamTarget)) return true;
        showNotice(sshBlocksACP(bot) ? acpSSHNotice() : getString(R.string.role_unavailable), true); return false;
    }
    private String name(String employee) {
        String stored = s(find(bots, employee), "name");
        if (stored.isEmpty()) return employee.isEmpty() ? "Bot" : employee;
        return displayName(employee, stored);
    }
    private String role(String employee) { return BotAvatar.role(find(bots, employee)); }
    private int tint(String employee) { return BotAvatar.tint(role(employee), ui.dark); }
    private BotAvatar avatar(String employee, int size) {
        BotAvatar view = new BotAvatar(this, role(employee)); view.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(size), ui.dp(size))); return view;
    }
    private void loadConversations(String projectId) {
        if (api == null || projectId == null || projectId.isEmpty() || projectId.startsWith("direct_")) return;
        ApiClient client = api;
        read(() -> client.getArray("/api/conversations?project_id=" + q(projectId) + "&include_activity=1"), values -> storeConversations(projectId, values));
    }
    private void loadConversations() { if (project != null) loadConversations(s(project, "id")); }
    private void storeConversations(String projectId, JSONArray values) {
        conversationStamps.remove(projectId);
        putConversations(projectId, values);
        if (drawerTab == 1) refreshDrawer();
    }
    private void putConversations(String projectId, JSONArray values) {
        JSONArray visible = new JSONArray();
        for (int i = 0; i < values.length(); i++) { JSONObject value = values.optJSONObject(i); if (value != null && !value.optBoolean("archived")) visible.put(value); }
        projectConversations.put(projectId, visible);
        if (project != null && projectId.equals(s(project, "id"))) {
            conversations = visible;
            if (conversation != null && !direct) { JSONObject fresh = find(visible, s(conversation, "id")); if (fresh != null) conversation = fresh; }
        }
    }

    /**
     * Projects, conversations and live dots stay current on their own while the sidebar or home is
     * visible (new chats from the computer or another phone appear without a refresh button).
     * Silent: failures keep the last list and retry later; only real changes rebuild the drawer.
     */
    private static final long LIST_SYNC_MS = 4000;
    // Take exact signatures on the network worker. Never serialize two copies of every cached
    // project (including collapsed ones) on the UI thread just to detect an unchanged poll.
    private static final class StampedRows {
        final JSONArray rows; final String stamp;
        StampedRows(JSONArray rows) { this.rows = rows; this.stamp = rows.toString(); }
    }
    private static final class ListUpdate {
        StampedRows projects, bots; JSONObject status;
        final Map<String, StampedRows> lists = new HashMap<>();
    }
    private String projectStamp, botStamp, recentStamp;
    private int stampedRosterVersion = -1;
    private final Map<String, String> conversationStamps = new HashMap<>();
    private boolean listSyncing;
    private int listSyncSession = -1;
    private final Runnable listSync = this::syncLists;
    private boolean listsVisible() { return foreground && !destroyed && api != null && !connecting && (drawerOpen || !inChat); }
    private void scheduleListSync(long delay) {
        main.removeCallbacks(listSync);
        if (listsVisible()) main.postDelayed(listSync, delay);
    }
    private void syncLists() {
        main.removeCallbacks(listSync);
        // call() drops callbacks from an old session, so an in-flight flag only counts for this one.
        if (!listsVisible() || (listSyncing && listSyncSession == sessionEpoch)) return;
        ApiClient client = api; List<String> ids = drawerTab == 1 ? new ArrayList<>(expandedProjects) : new ArrayList<>();
        if (drawerOpen && drawerTab == 0) syncRecents();
        int rosterAt = rosterVersion; listSyncing = true; listSyncSession = sessionEpoch;
        call(() -> {
            ListUpdate update = new ListUpdate();
            JSONArray all = client.getArray("/api/projects"), visible = new JSONArray();
            for (int i = 0; i < all.length(); i++) { JSONObject value = all.optJSONObject(i); if (value != null && !s(value, "id").startsWith("direct_")) visible.put(value); }
            update.projects = new StampedRows(visible); update.bots = new StampedRows(client.getArray("/api/employees"));
            for (String id : ids) {
                if (id.startsWith("direct_")) continue;
                // A project deleted elsewhere must not stall the whole sync; keep its last list.
                try { update.lists.put(id, new StampedRows(client.getArray("/api/conversations?project_id=" + q(id) + "&include_activity=1"))); } catch (ApiClient.Failure gone) { if (gone.status == 401) throw gone; }
            }
            try { update.status = client.getObject("/api/status"); } catch (ApiClient.Failure optional) { if (optional.status == 401) throw optional; }
            return update;
        }, update -> {
            listSyncing = false;
            boolean projectsChanged = !update.projects.stamp.equals(projectStamp);
            boolean botsChanged = rosterAt == rosterVersion && (stampedRosterVersion != rosterVersion || !update.bots.stamp.equals(botStamp));
            boolean conversationsChanged = false;
            if (projectsChanged) {
                projects = update.projects.rows; projectStamp = update.projects.stamp;
                if (project != null) { JSONObject fresh = find(projects, s(project, "id")); if (fresh != null) project = fresh; }
            }
            if (botsChanged) { bots = update.bots.rows; botStamp = update.bots.stamp; stampedRosterVersion = rosterVersion; }
            for (Map.Entry<String, StampedRows> entry : update.lists.entrySet()) {
                String id = entry.getKey(); StampedRows value = entry.getValue();
                if (value.stamp.equals(conversationStamps.get(id))) continue;
                putConversations(id, value.rows); conversationStamps.put(id, value.stamp); conversationsChanged = true;
            }
            setACPSSHReady(update.status);
            boolean activityChanged = updateDrawerActivity(update.status);
            if (drawerTab == 1 ? projectsChanged || conversationsChanged || activityChanged : botsChanged || drawerTab == 2 && activityChanged) refreshDrawer();
            if (projectsChanged || botsChanged || conversationsChanged) updateComposer();
            scheduleListSync(LIST_SYNC_MS);
        }, error -> {
            listSyncing = false;
            setACPSSHReady(null);
            if (updateDrawerActivity(null) && drawerTab != 0) refreshDrawer();
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 401) { displayError(error, false); return; }
            scheduleListSync(LIST_SYNC_MS * 2);
        });
    }
    /** Only the global status snapshot can identify running members across projects. */
    private boolean updateDrawerActivity(JSONObject status) {
        Set<String> previousBots = new HashSet<>(runningBots), previousProjects = new HashSet<>(liveProjects);
        boolean known = botActivityKnown;
        runningBots.clear();
        JSONObject details = status == null ? null : status.optJSONObject("live_project_activity");
        botActivityKnown = details != null;
        if (status != null) liveProjects.clear();
        JSONArray ids = status == null ? null : status.optJSONArray("live_project_ids");
        for (int i = 0; ids != null && i < ids.length(); i++) {
            String id = ids.optString(i); liveProjects.add(id);
            JSONArray rows = details == null ? null : details.optJSONArray(id);
            for (int j = 0; rows != null && j < rows.length(); j++) {
                JSONObject row = rows.optJSONObject(j); String employee = s(row, "employee_id");
                if (!employee.isEmpty() && "running".equals(s(row, "state"))) runningBots.add(employee);
            }
        }
        return known != botActivityKnown || !previousBots.equals(runningBots) || !previousProjects.equals(liveProjects);
    }

    // ---------------------------------------------------------------- Shell

    /** Rebuilds the main surface (chat or welcome), sidebar drawer and any workbench panel. */
    private void showShell() {
        transcriptDirty = false; // A new transcript renders its own scope below.
        saveDraft(); saveSpot(); root.removeAllViews(); messageRows.clear(); usageLines.clear(); inboxStamp = ""; composer = null; timeline = null; notice = null; workspaceFooter = null;
        permissionChip = null; workspaceChip = null; metaStamp = ""; recoveryView = null; attachmentStrip = null; contextChip = null; slashStrip = null;
        shownScope = ""; applySpot = null; pendingSpot = inChat ? readingSpots.get(scopeKey()) : null;
        shellLayer = new FrameLayout(this);
        LinearLayout shell = ui.column(0); shell.setBackgroundColor(ui.canvas);
        shell.addView(header()); addNotice(shell);
        if (inChat) chatSurface(shell); else welcome(shell);
        shellLayer.addView(shell, new FrameLayout.LayoutParams(-1, -1));
        root.addView(shellLayer, new FrameLayout.LayoutParams(-1, -1));
        scrim = new View(this); scrim.setBackgroundColor(ui.scrim); scrim.setAlpha(0); scrim.setVisibility(View.GONE);
        scrim.setContentDescription(t("关闭侧栏", "Close sidebar")); scrim.setOnClickListener(view -> closeDrawer());
        root.addView(scrim, new FrameLayout.LayoutParams(-1, -1));
        root.addView(buildDrawer(), new FrameLayout.LayoutParams(drawerWidth(), -1, Gravity.START));
        placeDrawer(false);
        panelLayer = new FrameLayout(this); panelLayer.setVisibility(View.GONE); panelLayer.setClickable(true);
        root.addView(panelLayer, new FrameLayout.LayoutParams(-1, -1));
        if (!panel.isEmpty()) renderPanel();
        if (inChat) { renderMessages(true); renderInbox(); updateComposer(); }
    }
    private int drawerWidth() {
        int width = root.getWidth() - root.getPaddingLeft() - root.getPaddingRight();
        if (width <= 0) width = getResources().getDisplayMetrics().widthPixels;
        return Math.min(ui.dp(330), Math.round(width * .86f));
    }
    private View header() {
        ImageView menu = ui.circleButton("menu", t("打开侧栏", "Open sidebar"), () -> openDrawer(false));
        statusDot = null; statusCircle = null;
        if (!inChat) {
            // No refresh button: projects and conversations sync automatically (see listSync).
            FrameLayout header = floatingHeader(menu, getString(R.string.app_name), api == null ? "" : api.origin().replaceFirst("^https?://", ""), null);
            chatStatus = headerSubtitle(header);
            return header;
        }
        String title = direct ? name(botId) : s(conversation, "title");
        FrameLayout status = new FrameLayout(this); status.setContentDescription(t("后台任务 · 执行中", "Background tasks · running"));
        ui.press(status, ui.pillBackground(22), 22); ui.floating(status, 3); status.setOnClickListener(view -> backgroundTasks());
        status.addView(new NativeUi.Ring(this, ui.running, ui.dp(2)), new FrameLayout.LayoutParams(ui.dp(20), ui.dp(20), Gravity.CENTER));
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(ui.dp(44), ui.dp(44)); statusParams.setMargins(ui.dp(3), ui.dp(4), ui.dp(3), ui.dp(6));
        status.setLayoutParams(statusParams); status.setVisibility(scopeRunning() ? View.VISIBLE : View.GONE); statusCircle = status;
        FrameLayout header = floatingHeader(menu, title.isEmpty() ? t("新会话", "New chat") : title, headerScope(), this::titleTapped,
                status, ui.circleButton("more", t("会话菜单", "Conversation menu"), this::chatMenu));
        chatStatus = headerSubtitle(header);
        updateStreamStatus();
        return header;
    }
    private TextView headerSubtitle(FrameLayout header) {
        for (int i = 0; i < header.getChildCount(); i++) if (header.getChildAt(i).getTag() instanceof TextView) return (TextView) header.getChildAt(i).getTag();
        return null;
    }
    /** Header subtitle: project · target (Team or Bot), or directoryless chat · model. */
    private String headerScope() {
        if (direct) {
            String model = s(find(bots, botId), "model_id");
            return (workRoot(project).isEmpty() ? t("单聊", "Direct chat") : s(project, "name")) + (model.isEmpty() ? "" : " · " + model);
        }
        return s(project, "name") + " · " + (team ? t("团队", "Team") : name(botId));
    }
    private void addNotice(LinearLayout parent) {
        notice = ui.text("", 13.5f, ui.muted); notice.setPadding(ui.dp(16), ui.dp(10), ui.dp(16), ui.dp(10)); notice.setVisibility(View.GONE);
        notice.setBackground(ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 16) : ui.shape(ui.cardSubtle, 16)); notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(16), ui.dp(2), ui.dp(16), ui.dp(6));
        parent.addView(notice, params);
    }
    private void welcome(LinearLayout shell) {
        ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true);
        LinearLayout hero = ui.column(0); hero.setGravity(Gravity.CENTER); hero.setPadding(ui.dp(28), ui.dp(24), ui.dp(28), ui.dp(40));
        scroll.addView(hero, new ScrollView.LayoutParams(-1, -1)); shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        ImageView mark = ui.glyph("mark", ui.muted, 40); hero.addView(mark); ui.gap(hero, 18);
        TextView title = ui.strong(t("一起，把想法变成现实。", "Together, turn ideas into reality."), 21); title.setGravity(Gravity.CENTER); hero.addView(title); ui.gap(hero, 10);
        TextView desc = ui.text(projects.length() == 0 ? t("选择一个 Bot 直接开始对话，或在电脑上打开项目文件夹。", "Start with a Bot, or open a project folder on your computer.")
                : t("从侧栏选择会话，或点击下方成员直接开始。", "Pick a conversation from the sidebar, or tap a member to start."), 14, ui.muted);
        desc.setGravity(Gravity.CENTER); hero.addView(desc); ui.gap(hero, 26);
        LinearLayout lineup = ui.row(); lineup.setGravity(Gravity.CENTER);
        for (int i = 0; i < bots.length() && lineup.getChildCount() < 7; i++) {
            JSONObject bot = bots.optJSONObject(i); if (!available(bot)) continue;
            BotAvatar view = avatar(s(bot, "id"), 40); view.setContentDescription(name(s(bot, "id"))); view.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_YES);
            ui.press(view, 0, 20); view.setOnClickListener(v -> openBot(bot));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(ui.dp(40), ui.dp(40)); params.setMargins(ui.dp(3), 0, ui.dp(3), 0); lineup.addView(view, params);
        }
        hero.addView(lineup); ui.gap(hero, 28);
        if (project != null) {
            TextView start = ui.button(t("在 " + s(project, "name") + " 新建会话", "New chat in " + s(project, "name")), NativeUi.Kind.PRIMARY, this::newConversation);
            hero.addView(start, new LinearLayout.LayoutParams(-2, ui.dp(46))); ui.gap(hero, 10);
        }
        hero.addView(ui.button(t("打开侧栏", "Open sidebar"), NativeUi.Kind.SUBTLE, () -> openDrawer(false)), new LinearLayout.LayoutParams(-2, ui.dp(44)));
    }

    // ---------------------------------------------------------------- Sidebar drawer

    private void selectDrawerTab(int index) {
        if (index < 0 || index > 2 || drawerTab == index) return;
        drawerTab = index; recentNavigation++;
        getSharedPreferences("sidebar", MODE_PRIVATE).edit().putInt("tab", index).apply();
        renderDrawerTabs(); refreshDrawer();
        if (drawerList != null) drawerList.setSelection(0);
        if (drawerOpen && index == 0) syncRecents();
        if (drawerOpen) scheduleListSync(0);
    }
    private void renderDrawerTabs() {
        drawerTabs.removeAllViews();
        LinearLayout tabs = ui.segments(new String[]{t("最近", "Recent"), t("项目", "Projects"), "Bots"}, drawerTab, this::selectDrawerTab);
        for (int i = 0; i < tabs.getChildCount(); i++) {
            View option = tabs.getChildAt(i); option.setPadding(ui.dp(2), 0, ui.dp(2), 0);
            option.getLayoutParams().height = ui.dp(42);
        }
        drawerTabs.addView(tabs, new LinearLayout.LayoutParams(0, -2, 1));
        if (drawerTab == 1) {
            ImageView add = ui.iconButton("plus", t("添加工程", "Add project"), this::addProject);
            drawerTabs.addView(add, new LinearLayout.LayoutParams(ui.dp(44), ui.dp(44)));
        }
    }
    private void syncRecents() {
        if (api == null || !foreground || !drawerOpen || drawerTab != 0 || recentsLoading || recentsUnsupported) return;
        ApiClient client = api; recentsLoading = true;
        call(() -> {
            // Live status per row; when the computer cannot read it (or predates it) the plain list shows without dots.
            try { return new StampedRows(client.getArray("/api/conversations/recent?include_status=1")); }
            catch (ApiClient.Failure failure) {
                if (failure.status == 401 || failure.status == 404 || failure.status == 405 || failure.transport) throw failure;
                return new StampedRows(client.getArray("/api/conversations/recent"));
            }
        }, update -> {
            boolean changed = recentsFailed || !update.stamp.equals(recentStamp);
            recentsLoading = recentsFailed = false; recents = update.rows; recentStamp = update.stamp;
            if (changed && drawerTab == 0) refreshDrawer();
        }, error -> {
            recentsLoading = false; recentsFailed = true;
            if (error instanceof ApiClient.Failure) {
                int status = ((ApiClient.Failure) error).status;
                if (status == 401) { displayError(error, false); return; }
                recentsUnsupported = status == 404 || status == 405;
            }
            if (drawerTab == 0) refreshDrawer();
        });
    }
    private void drawerHint(List<Supplier<View>> rows, String message) {
        rows.add(() -> { TextView label = ui.text(message, 13, ui.muted); label.setPadding(ui.dp(10), ui.dp(12), ui.dp(10), ui.dp(8)); return label; });
    }
    private boolean runningRecentsOnly;
    private void renderRecents(List<Supplier<View>> rows) {
        if (recentsUnsupported) { drawerHint(rows, t("更新电脑端 BotsTeam 后即可查看最近会话，也可以从「项目」或「Bots」打开聊天。", "Update BotsTeam on the computer for Recent, or open chats from Projects or Bots.")); return; }
        if (recentsFailed) drawerHint(rows, t("暂时未能更新最近会话，将自动重试。", "Couldn’t refresh recent chats. Retrying automatically."));
        if (recents == null) { if (!recentsFailed) drawerHint(rows, t("正在读取最近会话…", "Loading recent chats…")); return; }
        int visible = 0, running = 0;
        boolean canFilter = !recentsFailed && (recents.length() == 0 || recents.optJSONObject(0) != null && recents.optJSONObject(0).has("status"));
        int header = rows.size();
        for (int i = 0; i < recents.length(); i++) {
            JSONObject item = recents.optJSONObject(i);
            String pid = s(item, "project_id"), cid = s(item, "conversation_id"), employee = s(item, "employee_id"), channel = s(item, "channel");
            boolean solo = "direct".equals(channel);
            if (!RecentScope.valid(pid, cid, employee, channel)) continue;
            String scope = solo && pid.startsWith("direct_") ? t("私聊", "Direct chat") : s(item, "project_name");
            String title = solo ? displayName(employee, s(item, "title")) : s(item, "title");
            if (title.isEmpty()) title = solo ? t("Bot 私聊", "Direct chat") : t("会话", "Chat");
            if (!matches(title, scope)) continue;
            String labelText = title; ChatStatus.Kind status = recentsFailed ? ChatStatus.Kind.NONE : ChatStatus.recent(item); String attention = s(item, "attention_type");
            if (status == ChatStatus.Kind.RUNNING) running++;
            else if (canFilter && runningRecentsOnly) continue;
            rows.add(() -> recentRow(pid, cid, employee, solo, scope, labelText, status, attention)); visible++;
        }
        if (canFilter && (running > 0 || runningRecentsOnly)) {
            int count = running;
            rows.add(header, () -> {
                LinearLayout bar = ui.row(); bar.setPadding(ui.dp(8), ui.dp(4), 0, ui.dp(6));
                TextView filter = ui.chip(t("运行中", "Running") + " · " + count, null, () -> { runningRecentsOnly = !runningRecentsOnly; refreshDrawer(); });
                filter.setSelected(runningRecentsOnly); filter.setTextColor(runningRecentsOnly ? ui.running : ui.muted);
                ui.press(filter, runningRecentsOnly ? NativeUi.alpha(ui.running, .14f) : ui.active, 12);
                bar.addView(filter, new LinearLayout.LayoutParams(-2, ui.dp(36))); return bar;
            });
        }
        if (visible == 0 && canFilter && runningRecentsOnly) drawerHint(rows, t("没有匹配的运行中会话。", "No matching running chats."));
        else if (visible == 0 && !recentsFailed) drawerHint(rows, drawerQuery.trim().isEmpty() ? t("还没有最近会话。从「项目」或「Bots」开始聊天。", "No recent chats yet. Start one in Projects or Bots.") : t("没有匹配的最近会话。", "No matching recent chats."));
    }
    private TextView chatStateBadge(ChatStatus.Kind status, String state) {
        TextView badge = ui.countChip(state, statusColor(status));
        badge.setMaxWidth(drawerWidth() * 2 / 5);
        return badge;
    }
    private View recentRow(String pid, String cid, String employee, boolean solo, String scope, String title, ChatStatus.Kind status, String attention) {
            boolean selected = inChat && direct == solo && pid.equals(s(project, "id")) && (solo ? employee.equals(botId) : cid.equals(s(conversation, "id")));
            LinearLayout row = ui.row(); row.setPadding(ui.dp(10), 0, ui.dp(10), 0); row.setMinimumHeight(ui.dp(48));
            row.addView(solo ? avatar(employee, 20) : ui.glyph("chat", ui.dim, 18));
            LinearLayout names = ui.column(0); names.setPadding(ui.dp(9), ui.dp(7), ui.dp(6), ui.dp(7));
            TextView label = ui.single(title, 14.5f, ui.ink); if (selected || status == ChatStatus.Kind.RUNNING) label.setTypeface(NativeUi.medium());
            names.addView(label); if (!scope.isEmpty()) { TextView owner = ui.single(scope, 12, ui.muted); owner.setPadding(0, ui.dp(3), 0, 0); names.addView(owner); }
            row.addView(names, new LinearLayout.LayoutParams(0, -2, 1));
            String state = ChatStatus.label(status, attention, zh());
            if (!state.isEmpty()) row.addView(chatStateBadge(status, state));
            row.setContentDescription(title + " · " + scope + (state.isEmpty() ? "" : " · " + state)); row.setSelected(selected); ui.press(row, selected ? ui.active : 0, 12);
            row.setOnClickListener(v -> { NativeHaptics.tick(v); openRecent(pid, cid, employee, solo); }); return row;
    }
    private void openRecent(String pid, String cid, String employee, boolean solo) {
        ApiClient client = api; if (client == null) return;
        int click = ++recentNavigation, nav = navigation;
        call(() -> {
            JSONObject owner = client.getObject("/api/history/projects/" + q(pid));
            JSONObject conv = solo ? null : client.getObject("/api/conversations/" + q(cid) + "?project_id=" + q(pid));
            if (!RecentScope.matchesTarget(pid, cid, employee, solo, s(owner, "id"), s(owner, "default_employee_id"),
                    s(conv, "id"), s(conv, "project_id"), conv != null && conv.optBoolean("archived"))) throw new IllegalStateException("stale chat");
            return new JSONObject[]{owner, conv};
        }, values -> {
            if (click == recentNavigation && nav == navigation && drawerOpen && drawerTab == 0) enterChat(values[0], values[1], solo, employee);
        }, error -> {
            if (click != recentNavigation || nav != navigation || !drawerOpen || drawerTab != 0) return;
            if (error instanceof IllegalStateException || error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 404) {
                toast(t("此聊天已更改，正在更新列表。", "This chat changed. Refreshing the list.")); syncRecents();
            } else displayError(error, false);
        });
    }
    private View buildDrawer() {
        drawer = ui.column(0); drawer.setClickable(true); drawer.setElevation(ui.dp(12));
        GradientDrawable drawerShape = new GradientDrawable(); drawerShape.setColor(ui.dark ? ui.surface : ui.canvas); float corner = ui.dp(26);
        drawerShape.setCornerRadii(new float[]{0, 0, corner, corner, corner, corner, 0, 0}); drawer.setBackground(drawerShape);
        LinearLayout brand = ui.row(); brand.setPadding(ui.dp(18), ui.dp(14), ui.dp(8), ui.dp(6));
        brand.addView(ui.glyph("mark", ui.ink, 22));
        LinearLayout brandText = ui.column(0); brandText.setPadding(ui.dp(10), 0, 0, 0);
        TextView appName = ui.strong(getString(R.string.app_name), 17); appName.setTypeface(android.graphics.Typeface.DEFAULT_BOLD); brandText.addView(appName);
        TextView origin = ui.single(api == null ? "" : api.origin().replaceFirst("^https?://", ""), 12, ui.dim); origin.setPadding(0, ui.dp(2), 0, 0); brandText.addView(origin);
        brand.addView(brandText, new LinearLayout.LayoutParams(0, -2, 1));
        drawer.addView(brand);
        LinearLayout search = ui.row(); search.setBackground(ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 21) : ui.shape(ui.hover, 21)); search.setPadding(ui.dp(14), 0, ui.dp(8), 0);
        search.addView(ui.glyph("search", ui.dim, 16));
        EditText query = new EditText(this); query.setBackground(null); query.setHint(t("搜索会话、项目或 Bot", "Search chats, projects or Bots")); query.setHintTextColor(ui.dim); query.setTextColor(ui.ink);
        query.setTextSize(15); query.setSingleLine(true); query.setSaveEnabled(false); query.setPadding(ui.dp(8), 0, 0, 0); query.setText(drawerQuery);
        query.setImeOptions(EditorInfo.IME_ACTION_SEARCH | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        query.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { drawerQuery = text.toString(); refreshDrawer(); drawerList.setSelection(0); }
            @Override public void afterTextChanged(Editable text) {}
        });
        search.addView(query, new LinearLayout.LayoutParams(0, ui.dp(42), 1));
        LinearLayout.LayoutParams searchParams = new LinearLayout.LayoutParams(-1, ui.dp(42)); searchParams.setMargins(ui.dp(14), ui.dp(8), ui.dp(14), ui.dp(6));
        drawer.addView(search, searchParams);
        drawerTabs = ui.row(); drawerTabs.setPadding(ui.dp(12), 0, ui.dp(12), ui.dp(3)); drawer.addView(drawerTabs); renderDrawerTabs();
        drawerList = new DrawerList(this); drawerList.setPadding(ui.dp(10), 0, ui.dp(10), ui.dp(12));
        drawer.addView(drawerList, new LinearLayout.LayoutParams(-1, 0, 1));
        drawer.addView(ui.rule());
        LinearLayout bottom = ui.column(0); bottom.setPadding(ui.dp(10), ui.dp(6), ui.dp(10), ui.dp(10));
        bottom.addView(navItem("search", R.string.nav_search, () -> { closeDrawerNow(); openSearch(drawerQuery); }));
        LinearLayout notices = (LinearLayout) navItem("bell", R.string.nav_notifications, () -> { closeDrawerNow(); showPanel("notifications"); });
        notificationBadge = ui.countChip("", ui.rose); notices.addView(notificationBadge); notificationNav = notices; updateNotificationBadge();
        bottom.addView(notices);
        bottom.addView(navItem("refresh", R.string.nav_loops, () -> { closeDrawerNow(); showPanel("loops"); }));
        bottom.addView(navItem("list", R.string.nav_workflows, () -> { closeDrawerNow(); showPanel("workflows"); }));
        bottom.addView(navItem("folder", R.string.nav_files, () -> { closeDrawerNow(); showPanel("files"); }));
        bottom.addView(navItem("settings", R.string.nav_settings, () -> { closeDrawerNow(); showPanel("settings"); }));
        drawer.addView(bottom);
        refreshDrawer();
        return drawer;
    }
    private View navItem(String icon, int labelId, Runnable click) {
        String label = getString(labelId);
        LinearLayout row = ui.row(); row.setPadding(ui.dp(12), 0, ui.dp(12), 0); row.setMinimumHeight(ui.dp(46));
        row.addView(ui.glyph(icon, ui.ink, 19)); TextView text = ui.single(label, 15, ui.ink); text.setPadding(ui.dp(14), 0, 0, 0);
        row.addView(text, new LinearLayout.LayoutParams(0, -2, 1)); row.setContentDescription(label);
        ui.press(row, 0, 14); row.setOnClickListener(view -> click.run()); return row;
    }
    private boolean matches(String... values) {
        if (drawerQuery.trim().isEmpty()) return true;
        String needle = drawerQuery.trim().toLowerCase(Locale.ROOT);
        for (String value : values) if (value != null && value.toLowerCase(Locale.ROOT).contains(needle)) return true;
        return false;
    }
    private void refreshDrawer() {
        if (drawerList == null) return;
        List<Supplier<View>> rows = new ArrayList<>();
        if (!drawerQuery.trim().isEmpty()) rows.add(() -> {
            LinearLayout find = ui.sheetRow(ui.glyph("search", ui.muted, 18), t("在聊天记录中搜索", "Search chat history for"), "“" + drawerQuery.trim() + "”", false, () -> { closeDrawerNow(); openSearch(drawerQuery); });
            ((LinearLayout.LayoutParams) find.getLayoutParams()).setMargins(0, 0, 0, ui.dp(4)); return find;
        });
        if (drawerTab == 0) renderRecents(rows);
        else if (drawerTab == 2) renderDrawerBots(rows);
        else renderDrawerProjects(rows);
        drawerList.submit(rows);
    }
    private void renderDrawerProjects(List<Supplier<View>> rows) {
        if (projects.length() == 0) rows.add(() -> {
            TextView hint = ui.text(t("还没有项目。点 + 浏览并选择电脑上的文件夹。", "No projects yet. Tap + to browse and choose a computer folder."), 12.5f, ui.dim);
            hint.setPadding(ui.dp(10), ui.dp(2), ui.dp(10), ui.dp(8)); return hint;
        });
        boolean searching = !drawerQuery.trim().isEmpty();
        Map<JSONObject, Boolean> visible = new LinkedHashMap<>(); // Preserve the server's latest-work order.
        Map<String, Integer> nameCounts = new HashMap<>();
        for (int i = 0; i < projects.length(); i++) {
            JSONObject value = projects.optJSONObject(i); if (value == null) continue;
            String id = s(value, "id"); JSONArray list = projectConversations.get(id);
            boolean childMatch = false;
            if (searching && list != null) for (int c = 0; c < list.length(); c++) if (matches(s(list.optJSONObject(c), "title"))) { childMatch = true; break; }
            String name = s(value, "name");
            if (searching && !childMatch && !matches(name, workRoot(value))) continue;
            visible.put(value, expandedProjects.contains(id) || childMatch);
            nameCounts.merge(name, 1, Integer::sum);
        }
        for (Map.Entry<JSONObject, Boolean> entry : visible.entrySet()) {
            JSONObject value = entry.getKey(); boolean open = entry.getValue();
            String hint = nameCounts.get(s(value, "name")) > 1 ? workRoot(value) : "";
            rows.add(() -> projectRow(value, open, hint));
            if (open) conversationRows(rows, value, projectConversations.get(s(value, "id")));
        }
    }
    private void renderDrawerBots(List<Supplier<View>> rows) {
        if (bots.length() == 0) { drawerHint(rows, t("请先在电脑端配置团队。", "Configure your team on the computer first.")); return; }
        boolean searching = !drawerQuery.trim().isEmpty(); int shown = 0;
        for (int i = 0; i < bots.length(); i++) {
            JSONObject bot = bots.optJSONObject(i); if (bot == null) continue;
            String id = s(bot, "id");
            if (searching ? !matches(name(id), s(bot, "name"), s(bot, "model_id")) : !runningBots.contains(id)) continue;
            rows.add(() -> botRow(bot, runningBots.contains(id))); shown++;
        }
        if (shown == 0) drawerHint(rows, searching ? t("没有匹配的 Bot。", "No matching Bots.") : botActivityKnown ? t("暂无运行中的 Bot，可搜索成员开始聊天。", "No Bots running. Search for a member to chat.") : t("运行状态未知，可搜索成员开始聊天。", "Status unknown. Search for a member to chat."));
    }
    private View projectRow(JSONObject value, boolean open, String pathHint) {
        String id = s(value, "id"), name = s(value, "name");
        String description = pathHint.isEmpty() ? name : name + " · " + pathHint;
        LinearLayout row = ui.row(); row.setPadding(ui.dp(8), 0, ui.dp(2), 0); row.setMinimumHeight(ui.dp(46));
        row.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 14));
        ImageView folder = ui.glyph("folder", project != null && id.equals(s(project, "id")) ? ui.ink : ui.muted, 18);
        LinearLayout.LayoutParams folderParams = new LinearLayout.LayoutParams(ui.dp(18), ui.dp(18)); folderParams.leftMargin = ui.dp(6); row.addView(folder, folderParams);
        TextView label = ui.single(name, 15, ui.ink); label.setTypeface(NativeUi.medium());
        View titles = label;
        if (!pathHint.isEmpty()) {
            LinearLayout stack = ui.column(0); stack.addView(label);
            TextView path = ui.single(pathHint, 12, ui.dim); path.setEllipsize(TextUtils.TruncateAt.MIDDLE);
            stack.addView(path); titles = stack; row.setTooltipText(pathHint);
        }
        titles.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        row.addView(titles, new LinearLayout.LayoutParams(0, -2, 1));
        if (liveProjects.contains(id)) { View live = ui.dot(ui.rose, 7, true); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(ui.dp(7), ui.dp(7)); p.rightMargin = ui.dp(6); row.addView(live, p); }
        ImageView add = ui.iconButton("pencil", t("新建会话", "New chat") + " · " + description, () -> { project = value; conversations = projectConversations.getOrDefault(id, new JSONArray()); newConversation(); });
        add.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(36), ui.dp(36))); add.setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10)); row.addView(add);
        row.setContentDescription(description); ui.press(row, 0, 14);
        row.setOnClickListener(view -> {
            NativeHaptics.tick(view);
            if (expandedProjects.contains(id)) expandedProjects.remove(id);
            else { expandedProjects.add(id); loadConversations(id); }
            refreshDrawer();
        });
        return row;
    }
    private void conversationRows(List<Supplier<View>> rows, JSONObject owner, JSONArray list) {
        if (list == null) { rows.add(() -> { TextView loading = ui.text(t("正在读取会话…", "Loading conversations…"), 12.5f, ui.dim); loading.setPadding(ui.dp(44), ui.dp(6), 0, ui.dp(8)); return loading; }); return; }
        if (list.length() == 0) { rows.add(() -> {
            LinearLayout row = ui.row(); row.setPadding(ui.dp(44), 0, ui.dp(10), 0); row.setMinimumHeight(ui.dp(38));
            TextView text = ui.single(t("＋ 新建会话", "＋ New chat"), 13, ui.dim); row.addView(text);
            ui.press(row, 0, 9); row.setOnClickListener(view -> { project = owner; newConversation(); }); return row;
        }); return; }
        for (int i = 0; i < list.length(); i++) {
            JSONObject value = list.optJSONObject(i); if (value == null || !matches(s(value, "title"), s(owner, "name"))) continue;
            rows.add(() -> conversationRow(owner, value));
        }
    }
    private View conversationRow(JSONObject owner, JSONObject value) {
            boolean selected = inChat && !direct && conversation != null && s(conversation, "id").equals(s(value, "id"));
            ChatStatus.Kind status = ChatStatus.conversation(value); boolean running = status == ChatStatus.Kind.RUNNING;
            LinearLayout row = ui.row(); row.setPadding(ui.dp(44), 0, ui.dp(12), 0); row.setMinimumHeight(ui.dp(42));
            boolean loop = !s(value, "loop_id").isEmpty();
            TextView title = ui.single(s(value, "title").isEmpty() ? t("新会话", "New chat") : s(value, "title"), 14.5f, selected ? ui.ink : ui.muted);
            if (selected || running) { title.setTypeface(NativeUi.medium()); title.setTextColor(ui.ink); }
            title.setPadding(0, 0, ui.dp(5), 0);
            row.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
            // Loop sessions are scheduled, view-only threads (same rule as desktop).
            if (loop) { TextView tag = ui.single("Loop", 11, ui.dim); tag.setPadding(ui.dp(6), 0, ui.dp(4), 0); row.addView(tag); }
            if (status != ChatStatus.Kind.NONE) row.addView(chatStateBadge(status, ChatStatus.label(status, "", zh())));
            else if (value.optInt("turn_count") > 0) { TextView count = ui.single(String.valueOf(value.optInt("turn_count")), 11, ui.dim); count.setPadding(ui.dp(6), 0, 0, 0); row.addView(count); }
            row.setContentDescription(s(value, "title") + (loop ? " · " + t("Loop 专属会话", "Loop conversation") : "") + (running ? " · " + t("正在执行", "Running") : status == ChatStatus.Kind.CLEANUP ? " · " + ChatStatus.label(status, "", zh()) : ""));
            ui.press(row, selected ? ui.active : 0, 14);
            row.setOnClickListener(view -> { NativeHaptics.tick(view); closeDrawer(); enterChat(owner, value, false, ""); });
            if (!loop) row.setOnLongClickListener(view -> { conversationActions(value); return true; });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(1); row.setLayoutParams(params); return row;
    }
    /** Sidebar status colours: needs you amber, failed rose, running cyan, cleanup dim. */
    private int statusColor(ChatStatus.Kind kind) {
        switch (kind) {
            case ATTENTION: return ui.amber;
            case FAILED: return ui.rose;
            case RUNNING: return ui.running;
            default: return ui.dim;
        }
    }
    private View botRow(JSONObject bot, boolean running) {
        String id = s(bot, "id"); boolean selected = inChat && direct && botId.equals(id);
        LinearLayout row = ui.row(); row.setPadding(ui.dp(10), ui.dp(6), ui.dp(12), ui.dp(6)); row.setMinimumHeight(ui.dp(52));
        row.addView(avatar(id, 30));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        TextView label = ui.single(name(id), 14.5f, ui.ink); label.setTypeface(NativeUi.medium()); labels.addView(label);
        String subtitle = available(bot) ? s(bot, "model_id") : availability(bot);
        if (subtitle.isEmpty()) {
            String role = s(bot, "role"); PresetBot preset = PresetBot.forRole(id, role);
            subtitle = preset == null ? role : getString(preset.label);
        }
        if (!subtitle.isEmpty() && !subtitle.contentEquals(label.getText())) {
            TextView model = ui.single(subtitle, 12, ui.dim); model.setPadding(0, ui.dp(2), 0, 0); labels.addView(model);
        }
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (running) { TextView state = ui.single(t("运行中", "Running"), 12, ui.running); row.addView(state); }
        if (MobileFeatures.gptFastModel(s(bot, "model_id"))) row.addView(fastToggle(bot));
        row.setContentDescription(name(id) + (available(bot) ? "" : " · " + availability(bot))); ui.press(row, selected ? ui.active : 0, 14);
        row.setOnClickListener(view -> { NativeHaptics.tick(view); closeDrawer(); openBot(bot); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(2); row.setLayoutParams(params);
        return row;
    }
    /**
     * GPT Fast toggle beside a GPT Bot, like the desktop sidebar: one tap writes fast_mode once; it
     * lights up (filled amber) only after the computer confirms. Unsupported wires stay disabled.
     */
    private View fastToggle(JSONObject bot) {
        String id = s(bot, "id"); boolean supported = bot.optBoolean("fast_mode_supported"), on = supported && bot.optBoolean("fast_mode"), busy = pendingActions.contains("fast:" + id);
        ImageView button = new ImageView(this);
        button.setImageDrawable(ui.icon(on ? "bolt_filled" : "bolt", on ? ui.amber : ui.dim));
        button.setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9)); button.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(36), ui.dp(36)));
        button.setAlpha(!supported ? .35f : busy ? .55f : 1f); button.setEnabled(supported && !busy);
        button.setContentDescription(name(id) + " · " + (!supported ? t("GPT 快速模式：此协议不支持", "GPT Fast mode: not supported on this protocol")
                : on ? t("GPT 快速模式：已开启，点按关闭", "GPT Fast mode: on, tap to turn off") : t("GPT 快速模式：已关闭，点按开启（可能额外消耗额度）", "GPT Fast mode: off, tap to turn on (may use more quota)")));
        ui.press(button, 0, 18);
        button.setOnClickListener(view -> {
            if (api == null || !supported || !pendingActions.add("fast:" + id)) return;
            NativeHaptics.tick(view); ApiClient client = api; boolean next = !on; refreshDrawer();
            call(() -> client.send("POST", "/api/employees/" + q(id), object("fast_mode", next)), saved -> {
                pendingActions.remove("fast:" + id);
                if (!id.equals(s(saved, "id")) || saved.optBoolean("fast_mode") != next) { haptic(false); toast(t("保存结果与此 Bot 不匹配，请刷新核对。", "Save result does not match this Bot. Refresh to verify.")); refreshDrawer(); return; }
                rosterVersion++;
                for (int i = 0; i < bots.length(); i++) if (id.equals(s(bots.optJSONObject(i), "id"))) { try { bots.put(i, saved); } catch (org.json.JSONException impossible) { throw new AssertionError(impossible); } break; }
                haptic(true); refreshDrawer();
            }, error -> { pendingActions.remove("fast:" + id); refreshDrawer(); displayError(error, true); });
        });
        return button;
    }
    private void openDrawer(boolean fromBack) {
        if (drawer == null) return;
        recentsUnsupported = false; // Probe again after the host may have been upgraded.
        hideKeyboard(); drawerOpen = true; drawerFromBack = fromBack; syncAfterOpen = true;
        // The current rows are already bound. Open immediately; reconcile with the host after the slide.
        placeDrawer(true);
    }
    private void closeDrawer() { recentNavigation++; drawerOpen = false; drawerFromBack = false; placeDrawer(true); }
    private void closeDrawerNow() { recentNavigation++; drawerOpen = false; drawerFromBack = false; placeDrawer(false); }
    private void placeDrawer(boolean animate) {
        if (drawer == null || scrim == null) return;
        ViewGroup.LayoutParams params = drawer.getLayoutParams(); int width = drawerWidth();
        if (params != null && params.width != width) { params.width = width; drawer.setLayoutParams(params); }
        float target = drawerOpen ? 0 : -width - ui.dp(16);
        drawer.animate().cancel(); scrim.animate().cancel();
        if (!drawerOpen) syncAfterOpen = false;
        if (drawerOpen) scrim.setVisibility(View.VISIBLE);
        if (!animate) { drawer.setTranslationX(target); scrim.setAlpha(drawerOpen ? 1 : 0); if (!drawerOpen) scrim.setVisibility(View.GONE); finishDrawerMotion(); return; }
        drawerMoving = true; drawer.setVisibility(View.VISIBLE);
        View moving = drawer;
        drawer.animate().translationX(target).setDuration(DRAWER_ANIMATION_MS).setInterpolator(new android.view.animation.DecelerateInterpolator(1.6f))
                .withEndAction(() -> { if (drawer == moving) finishDrawerMotion(); }).start();
        scrim.animate().alpha(drawerOpen ? 1 : 0).setDuration(DRAWER_ANIMATION_MS).withEndAction(() -> { if (!drawerOpen && scrim != null) scrim.setVisibility(View.GONE); }).start();
    }
    private void finishDrawerMotion() {
        drawerMoving = false;
        drawer.setVisibility(drawerOpen ? View.VISIBLE : View.INVISIBLE);
        if (syncAfterOpen && drawerOpen) { syncAfterOpen = false; scheduleListSync(0); }
        if (!drawerOpen && transcriptDirty) { main.removeCallbacks(resumeTranscript); main.post(resumeTranscript); }
    }

    /** Edge-swipe opens the sidebar, a leftward swipe closes it; taps fall through to children. */
    private final class ShellFrame extends FrameLayout {
        private float downX, downY; private boolean dragging, tracking;
        private final int slop = android.view.ViewConfiguration.get(MainActivity.this).getScaledTouchSlop();
        ShellFrame() { super(MainActivity.this); }
        @Override public boolean onInterceptTouchEvent(android.view.MotionEvent event) {
            if (drawer == null || !panel.isEmpty() || api == null) return false;
            switch (event.getActionMasked()) {
                case android.view.MotionEvent.ACTION_DOWN:
                    downX = event.getX(); downY = event.getY(); dragging = false;
                    tracking = drawerOpen || downX - getPaddingLeft() < ui.dp(22);
                    return false;
                case android.view.MotionEvent.ACTION_MOVE:
                    if (!tracking) return false;
                    float dx = event.getX() - downX, dy = event.getY() - downY;
                    if (Math.abs(dx) > slop * 2 && Math.abs(dx) > Math.abs(dy) * 1.6f && (drawerOpen ? dx < 0 : dx > 0)) {
                        dragging = drawerMoving = true; drawer.animate().cancel(); scrim.animate().cancel();
                        drawer.setVisibility(View.VISIBLE); scrim.setVisibility(View.VISIBLE); hideKeyboard(); return true;
                    }
                    return false;
                default: return false;
            }
        }
        @Override public boolean onTouchEvent(android.view.MotionEvent event) {
            if (!dragging) return super.onTouchEvent(event);
            int width = drawerWidth(); float dx = event.getX() - downX;
            float position = Math.max(-width, Math.min(0, (drawerOpen ? 0 : -width) + dx));
            switch (event.getActionMasked()) {
                case android.view.MotionEvent.ACTION_MOVE:
                    drawer.setTranslationX(position); scrim.setAlpha(1 + position / width); return true;
                case android.view.MotionEvent.ACTION_UP: case android.view.MotionEvent.ACTION_CANCEL:
                    dragging = false; boolean open = position > -width * .6f;
                    if (open != drawerOpen) { if (open) openDrawer(false); else closeDrawer(); } else placeDrawer(true);
                    return true;
                default: return true;
            }
        }
    }

    // ---------------------------------------------------------------- Actions

    private void addProject() {
        if (api == null) return;
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("电脑上的文件夹", "Folder on the computer"), t("浏览或新建电脑本地目录", "Browse or create a local folder"), false,
                () -> { holder[0].dismiss(); pickComputerFolder(t("添加电脑目录", "Add computer folder"), this::openProjectFolder); }));
        content.addView(ui.sheetRow(ui.glyph("globe", ui.muted, 20), t("远程主机 (SSH)", "Remote host (SSH)"), t("用电脑上保存的主机，浏览或新建远程目录", "Use a host saved on the computer; browse or create remote folders"), false,
                () -> { holder[0].dismiss(); pickRemoteProject(); }));
        holder[0] = ui.sheet(t("添加工程", "Add project"), content, false); holder[0].show();
    }
    private void pickRemoteProject() {
        if (api == null) return;
        closeFolderPicker(); ApiClient client = api; int nav = navigation;
        remotePicker = new RemoteProjectPicker(this, ui, client, this::call, () -> !destroyed && api == client && navigation == nav, value -> {
            haptic(true); project = value; expandedProjects.add(s(value, "id")); loadHome(); loadConversations(s(value, "id"));
        }, error -> displayError(error, false), (account, key, reason, submit, cancelled) -> secretSheet(account, key ? t("私钥口令", "Private key passphrase") : t("SSH 登录密码", "SSH login password"),
                t("只发送给你的电脑用于这次连接，手机不保存。", "Sent only to your computer for this connection; never stored on the phone."), SshState.SECRET_LIMIT, t("连接", "Connect"), submit, cancelled));
        remotePicker.show();
    }
    private RemoteProjectPicker remotePicker;
    private void openProjectFolder(String path) {
        if (api == null) return;
        ApiClient client = api;
        call(() -> client.send("POST", "/api/projects", object("root_path", path)), value -> {
            haptic(true); project = value; expandedProjects.add(s(value, "id")); loadHome(); loadConversations(s(value, "id"));
        }, error -> displayError(error, true));
    }
    /** Folder creation stays on the computer, with the same authenticated/CSRF-protected API. */
    private void pickComputerFolder(String title, Consumer<String> chosen) {
        if (api == null) return;
        closeFolderPicker(); ApiClient client = api; int nav = navigation;
        folderPicker = new ComputerFolderPicker(this, ui, client, this::call,
                () -> !destroyed && api == client && navigation == nav, chosen, error -> displayError(error, false));
        folderPicker.show(title);
    }
    private void closeFolderPicker() { if (folderPicker != null) { folderPicker.close(); folderPicker = null; } if (remotePicker != null) { remotePicker.close(); remotePicker = null; } }
    private void newConversation() {
        if (project == null || api == null) { openDrawer(false); return; }
        ApiClient client = api; JSONObject selected = project; int nav = navigation;
        call(() -> client.send("POST", "/api/conversations", object("project_id", s(selected, "id"))), value -> {
            if (nav != navigation) return;
            closeDrawerNow(); loadConversations(s(selected, "id")); enterChat(selected, value, false, "");
        }, error -> displayError(error, true));
    }
    private void openBot(JSONObject bot) {
        if (bot == null || api == null) return;
        ApiClient client = api; int nav = navigation;
        call(() -> client.send("POST", "/api/direct", object("employee_id", s(bot, "id"))), value -> {
            if (nav == navigation) enterChat(value, null, true, s(bot, "id"));
        }, error -> displayError(error, true));
    }
    private void conversationActions(JSONObject value) {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8));
        Dialog[] holder = new Dialog[1];
        content.addView(ui.sheetRow(ui.glyph("pencil", ui.muted, 20), t("重命名", "Rename"), null, false, () -> {
            holder[0].dismiss(); prompt(t("重命名会话", "Rename conversation"), "", s(value, "title"), title -> updateConversation(value, object("project_id", s(value, "project_id"), "title", title)));
        }));
        content.addView(ui.sheetRow(ui.glyph("archive", ui.muted, 20), t("归档", "Archive"), t("历史不会删除，运行中的会话不能归档", "History is kept; active chats cannot be archived"), false, () -> {
            holder[0].dismiss(); confirm(t("归档会话？", "Archive conversation?"), t("历史不会删除，运行中的会话不能归档。", "History is retained. Active conversations cannot be archived."), () -> updateConversation(value, object("project_id", s(value, "project_id"), "archived", true)));
        }));
        holder[0] = ui.sheet(s(value, "title"), content, false); holder[0].show();
    }
    private void updateConversation(JSONObject value, JSONObject request) {
        ApiClient client = api;
        call(() -> client.send("POST", "/api/conversations/" + q(s(value, "id")), request), updated -> {
            loadConversations(s(value, "project_id"));
            if (inChat && conversation != null && s(conversation, "id").equals(s(updated, "id"))) {
                conversation = updated;
                if (updated.optBoolean("archived")) { leaveChat(); openDrawer(false); }
                else showShell();
            }
        }, error -> displayError(error, true));
    }
    private void leaveChat() {
        saveDraft(); stopStream(); main.removeCallbacks(poll); closeDetail(); closeTasks(); closePolicy(); resetSsh(); chat = null; refreshing = false; inChat = false; conversation = null; navigation++;
        if (api != null) drafts.setLastView(api.origin(), null);
        showShell(); presenceChanged();
    }
    private void prompt(String title, String hint, String current, Consumer<String> done) {
        EditText field = input(hint, false, 2000); field.setText(current); field.setSelectAllOnFocus(true);
        LinearLayout content = ui.column(20); content.addView(field, new LinearLayout.LayoutParams(-1, ui.dp(52)));
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle(title).setView(content).setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("确定", "OK"), null).create();
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            String value = field.getText().toString().trim(); if (value.isEmpty()) { field.setError(t("请输入内容", "Enter a value")); return; }
            dialog.dismiss(); done.accept(value);
        })); dialog.show();
    }
    private void confirm(String title, String message, Runnable done) {
        new AlertDialog.Builder(this).setTitle(title).setMessage(message).setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("确定", "OK"), (dialog, which) -> done.run()).show();
    }
    private void hideKeyboard() { ((InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(root.getWindowToken(), 0); }
    private void saveDraft() { if (composer != null && !draftKey.isEmpty()) drafts.put(draftKey, composer.getText().toString()); }
    private void goBack() {
        hideKeyboard();
        if (api == null) { moveTaskToBack(true); return; }
        if (panel.equals("file")) { showPanel("files"); return; }
        if (panel.startsWith("settings-")) { showPanel("settings"); return; }
        if (!panel.isEmpty()) { closePanel(); return; }
        if (drawerOpen) { if (drawerFromBack || !inChat) moveTaskToBack(true); else closeDrawer(); return; }
        openDrawer(true);
    }
    @android.annotation.SuppressLint("GestureBackNavigation") // API 33+ uses OnBackInvokedCallback above; legacy callback is API 26–32 only.
    @Override public void onBackPressed() { if (Build.VERSION.SDK_INT < 33) goBack(); else super.onBackPressed(); }
    @Override protected void onResume() {
        super.onResume(); foreground = true; invalidateActions(); watchNetwork(); maybeAutoRestore();
        if (api == null && restoreRetryPending && !connecting && !clearing) scheduleRestoreRetry(300);
        if (api != null) {
            // A 403/expired stream is re-evaluated on return; an oversized event stays paused.
            if (connectionPolicy.state() == ConnectionPolicy.State.FAILED && chat != null && !chat.streamLimited) connectionPolicy.reset();
            // onPause always stopped the stream, so there is no existing connection to keep:
            // resync and reconnect immediately (ConnectionPolicy owns the backoff).
            if (inChat && chat != null) { refreshScope(true); loadPolicy(); startStream(); schedulePoll(); }
            else if (!connecting && panel.isEmpty()) loadHome();
            scheduleListSync(500); scheduleNotifications(300); presenceChanged();
            if (panel.equals("loops")) loadLoops(); else if (panel.equals("workflows")) loadWorkflows();
        }
        // Permission, app switch and channels may have changed in system settings meanwhile.
        if (panel.equals("settings-notifications")) renderPanel();
        main.post(this::maybeAskNotifications);
    }
    @Override protected void onStart() { super.onStart(); TransferService.visible(true); }
    @Override protected void onStop() { TransferService.visible(false); super.onStop(); }
    @Override protected void onPause() {
        if (inChat && actionsReady() && chat.replayComplete && !chat.mobileGap && !chat.streamLimited
                && connectionPolicy.state() == ConnectionPolicy.State.LIVE) {
            chat.catchup = new ChatCatchup(scopeKey(), chat.cursor);
            if (catchupStrip != null) catchupStrip.bind(null);
        }
        saveDraft(); foreground = false; presenceBackground(); invalidateActions(); unwatchNetwork(); if (restoreRetry != null) { main.removeCallbacks(restoreRetry); restoreRetry = null; } main.removeCallbacks(poll); main.removeCallbacks(listSync); main.removeCallbacks(notificationPoll); main.removeCallbacks(searchDebounce); main.removeCallbacks(loopPoll); stopStream(); pauseSsh(); closeFolderPicker();
        main.removeCallbacks(renderQueued); renderScheduled = false; super.onPause();
    }
    /**
     * Rotation, split-screen/foldable resizing, keyboards and night mode are handled in place
     * (manifest configChanges): the signed-in session, live stream and drafts stay as they are
     * instead of a full Activity rebuild and a second login.
     */
    @Override public void onConfigurationChanged(android.content.res.Configuration config) {
        super.onConfigurationChanged(config);
        if (destroyed || new NativeUi(this).dark == ui.dark) return;
        if (api == null && !connecting) { recreate(); return; } // not signed in: a clean rebuild is free
        applyTheme();
    }
    @Override protected void onSaveInstanceState(Bundle out) {
        saveDraft(); out.putBoolean("connected", api != null); out.putBoolean("chat", inChat);
        out.putBoolean("team", team); out.putString("explicit_targets", new JSONObject(explicitTargets).toString());
        out.putString("project", project == null ? "" : s(project, "id")); out.putString("conversation", conversation == null ? "" : s(conversation, "id")); out.putString("bot", botId); super.onSaveInstanceState(out);
    }
    @Override protected void onDestroy() {
        synchronized (credentialGate) { destroyed = true; sessionEpoch++; }
        if (connectionDialog != null) { connectionDialog.dismiss(); connectionDialog = null; }
        closeDetail(); closeTasks(); closePolicy(); resetSsh(); closePendingLogin(); stopStream();
        if (api != null && !TransferService.closeWhenDone(api)) api.close(); // a running download keeps its client until it ends
        if (availabilitySheet != null) availabilitySheet.dismiss(); if (modelSheet != null) modelSheet.dismiss();
        main.removeCallbacksAndMessages(null); worker.shutdownNow(); transcriptWorker.shutdownNow();
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback);
        super.onDestroy();
    }

    // ---------------------------------------------------------------- Chat surface

    private void enterChat(JSONObject selected, JSONObject selectedConversation, boolean isDirect, String employee) {
        enterChat(selected, selectedConversation, isDirect, employee, null);
    }
    private void enterChat(JSONObject selected, JSONObject selectedConversation, boolean isDirect, String employee, Boolean selectedTeam) {
        if (project == null || !s(project, "id").equals(s(selected, "id"))) resetSsh(); else { pauseSsh(); if (sshDialog != null) { Dialog sheet = sshDialog; sshDialog = null; sheet.dismiss(); } }
        closePolicy();
        saveDraft(); composer = null; project = selected; conversation = selectedConversation; direct = isDirect; inChat = true; navigation++;
        panel = ""; closeDetail(); closeTasks();
        // Expanded replies stay expanded when a chat is reopened (keys are per message), so a remembered
        // reading position inside one is still there; bounded like the other per-process view memory.
        if (expandedMembers.size() > 400) expandedMembers.clear();
        team = !isDirect && (selectedTeam == null ? !s(selected, "mode").equals("direct") : selectedTeam);
        botId = employee.isEmpty() ? s(selected, team ? "leader_employee_id" : "default_employee_id") : employee;
        if (botId.isEmpty() && bots.length() > 0) botId = s(bots.optJSONObject(0), "id");
        String projectId = s(selected, "id"), filter = isDirect || loopChat() ? "" : s(selectedConversation, "id");
        boolean sameProject = chat != null && chat.project.equals(projectId);
        boolean reset = chat != null && (chat.streamLimited || connectionPolicy.state() == ConnectionPolicy.State.FAILED);
        if (!sameProject || !chat.conversation.equals(filter) || reset) {
            ChatState.ProjectData common = sameProject ? chat.common : new ChatState.ProjectData();
            if (!sameProject) chatViews.clear();
            stopStream(); connectionPolicy.reset(); scopeEpoch++; refreshing = refreshQueued = false;
            if (reset) chatViews.remove(chat.conversation);
            chat = chatViews.get(filter);
            if (chat == null) { chat = new ChatState(projectId, filter, common); chatViews.put(filter, chat); }
            lastRefresh = chat.lastRead;
            // History arrives as a replay; painting before stream_ready showed it growing and re-pinning.
            // A stream that never gets there (offline, limited) still shows the snapshot after a grace period.
            ChatState fresh = chat;
            main.postDelayed(() -> { if (chat == fresh && !fresh.replayed) { fresh.replayed = true; if (inChat) renderMessages(false); } }, 2500);
        }
        // A directoryless direct chat pages by its Bot (conversation_id=&direct_employee_id=…).
        if (isDirect && projectId.startsWith("direct_") && (!chat.pageDirect || !botId.equals(chat.pageBot))) {
            chat.pageDirect = true; chat.pageBot = botId; chat.window.clear(); chat.paged = false;
        }
        entryAt = System.currentTimeMillis(); int entry = navigation;
        main.postDelayed(() -> { if (navigation == entry && inChat && shownScope.isEmpty()) renderMessages(false); }, 1250);
        if (!isDirect) { expandedProjects.add(s(selected, "id")); conversations = projectConversations.getOrDefault(s(selected, "id"), new JSONArray()); }
        draftKey = DraftStore.key(api.origin(), s(project, "id"), direct ? "bot:" + botId : s(conversation, "id"));
        restoreSubmission();
        drafts.setLastView(api.origin(), object("project", s(project, "id"), "conversation", direct ? "" : s(conversation, "id"), "bot", botId, "team", team));
        if (drawerOpen) closeDrawerNow();
        syncTotals(); showShell(); presenceChanged();
        followConversationTarget(); // a cached thread already knows its rounds
        // Opening a row joins recent reads rather than invalidating them. Only the transcript is view-scoped.
        long now = android.os.SystemClock.elapsedRealtime();
        boolean cached = chat.loaded && !chat.tasksFailed && chat.taskSyncGeneration == taskSyncGeneration && now - chat.lastRead < HOT_MS && !targetOutsideWindow();
        if (!refreshing && !cached) readTaskSnapshot(true);
        else if (cached && !refreshing) {
            // Navigation may return to a task-only change with no SSE event. Reconcile once the
            // user stays, not for every intermediate tap. A newer forced read supersedes this one.
            if (entryCatchup != null) main.removeCallbacks(entryCatchup);
            ChatState view = chat; long snapshot = view.lastRead;
            entryCatchup = () -> { entryCatchup = null; if (chat == view && !refreshing && view.lastRead == snapshot) readTaskSnapshot(false); };
            main.postDelayed(entryCatchup, 1500);
        }
        if (!sameProject || chat.permissions.failed || chat.questions.failed || now - chat.common.inboxAt >= HOT_MS) readProjectExtras(false);
        if (!sameProject || !s(project, "id").equals(policyProject) || (!policyLoading && !policyKnown())) loadPolicy();
        schedulePoll();
        startStream();
    }
    private void chatSurface(LinearLayout shell) {
        FrameLayout stage = new FrameLayout(this);
        // A finger on the transcript owns the position; growth never yanks it mid-drag.
        messageScroll = new ScrollView(this) {
            @Override public boolean dispatchTouchEvent(android.view.MotionEvent event) {
                int action = event.getActionMasked();
                touchingTranscript = action == android.view.MotionEvent.ACTION_DOWN || action == android.view.MotionEvent.ACTION_MOVE;
                return super.dispatchTouchEvent(event);
            }
        };
        messageScroll.setFillViewport(true); messageScroll.setClipToPadding(false);
        messageScroll.setPadding(ui.dp(20), ui.dp(6), ui.dp(20), ui.dp(16));
        timeline = ui.column(0); messageScroll.addView(timeline, new ScrollView.LayoutParams(-1, -2));
        messageScroll.setOnScrollChangeListener((view, x, y, oldX, oldY) -> { followBottom = nearBottom(); if (newMessages != null) newMessages.setVisibility(followBottom ? View.GONE : View.VISIBLE); });
        // Content growth (replay, streaming, clamping) and dock/keyboard resizes re-pin inside the
        // layout pass, before the frame is drawn: no visible jump, no animation, no focus change.
        View.OnLayoutChangeListener pin = (view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> {
            if (applySpot != null && applySpotNow()) return;
            if (bottom - top != oldBottom - oldTop && followBottom && !touchingTranscript) pinBottom();
        };
        messageScroll.addOnLayoutChangeListener(pin); timeline.addOnLayoutChangeListener(pin);
        stage.addView(messageScroll, new FrameLayout.LayoutParams(-1, -1));
        ImageView down = ui.circleButton("arrow_down", t("滚动到最新消息", "Scroll to latest"), () -> { followBottom = true; messageScroll.smoothScrollTo(0, timeline.getHeight()); newMessages.setVisibility(View.GONE); });
        down.setPadding(ui.dp(11), ui.dp(11), ui.dp(11), ui.dp(11)); down.setVisibility(View.GONE); newMessages = down;
        FrameLayout.LayoutParams pill = new FrameLayout.LayoutParams(ui.dp(42), ui.dp(42), Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL); pill.bottomMargin = ui.dp(10);
        stage.addView(down, pill);
        shell.addView(stage, new LinearLayout.LayoutParams(-1, 0, 1));

        LinearLayout dock = ui.column(0); dock.setPadding(ui.dp(12), 0, ui.dp(12), ui.dp(8)); dock.setClipToPadding(false);
        catchupStrip = new SteerViews.Strip(dock, ui, zh(), this::backgroundTasks, () -> { if (chat != null) chat.catchup = null; });
        inboxScroll = new ScrollView(this); inboxScroll.setVisibility(View.GONE);
        inbox = ui.column(0); inbox.setPadding(0, ui.dp(4), 0, 0); inboxScroll.addView(inbox, new ScrollView.LayoutParams(-1, -2)); dock.addView(inboxScroll, new LinearLayout.LayoutParams(-1, -2));
        teamStrip = ui.row(); teamStrip.setPadding(ui.dp(14), 0, ui.dp(5), 0); teamStrip.setVisibility(View.GONE);
        teamStrip.setBackground(ui.pillBackground(20)); ui.floating(teamStrip, 2);
        teamStrip.addView(ui.dot(ui.running, 8, false), new LinearLayout.LayoutParams(ui.dp(8), ui.dp(8))); // the header ring is the only animation
        teamLabel = ui.single("", 13.5f, ui.muted); teamLabel.setPadding(ui.dp(10), 0, ui.dp(8), 0); teamStrip.addView(teamLabel, new LinearLayout.LayoutParams(0, -2, 1));
        teamLabel.setOnClickListener(view -> backgroundTasks());
        stopButton = ui.single(t("停止", "Stop"), 13.5f, ui.rose); stopButton.setTypeface(NativeUi.medium()); stopButton.setGravity(Gravity.CENTER);
        stopButton.setPadding(ui.dp(12), 0, ui.dp(14), 0); stopButton.setCompoundDrawablePadding(ui.dp(6)); ui.setStartIcon(stopButton, "stop", ui.rose, 14);
        ui.press(stopButton, ui.shape(NativeUi.alpha(ui.rose, ui.dark ? .16f : .10f), 15), 15); stopButton.setOnClickListener(view -> requestChatStop());
        stopButton.setContentDescription(t("停止此会话的执行", "Stop work in this chat"));
        queueToggle = ui.chip(t("下一轮", "Next turn"), null, () -> {
            queueNextScope = draftKey.equals(queueNextScope) ? "" : draftKey; updateComposer();
        });
        teamStrip.addView(queueToggle, new LinearLayout.LayoutParams(-2, ui.dp(32)));
        teamStrip.addView(stopButton, new LinearLayout.LayoutParams(-2, ui.dp(30)));
        LinearLayout.LayoutParams stripParams = new LinearLayout.LayoutParams(-1, ui.dp(40)); stripParams.setMargins(ui.dp(2), ui.dp(4), ui.dp(2), ui.dp(8));
        dock.addView(teamStrip, stripParams);

        HorizontalScrollView attachScroll = new HorizontalScrollView(this); attachScroll.setHorizontalScrollBarEnabled(false); attachScroll.setClipToPadding(false); attachScroll.setVisibility(View.GONE);
        attachmentStrip = ui.row(); attachmentStrip.setPadding(ui.dp(2), 0, ui.dp(2), 0); attachScroll.addView(attachmentStrip);
        dock.addView(attachScroll, new LinearLayout.LayoutParams(-1, -2));
        HorizontalScrollView slashScroll = new HorizontalScrollView(this); slashScroll.setHorizontalScrollBarEnabled(false); slashScroll.setVisibility(View.GONE);
        slashStrip = ui.row(); slashStrip.setPadding(ui.dp(2), 0, ui.dp(2), ui.dp(4)); slashScroll.addView(slashStrip);
        dock.addView(slashScroll, new LinearLayout.LayoutParams(-1, -2));
        LinearLayout island = ui.row(); island.setGravity(Gravity.BOTTOM); island.setBackground(ui.pillBackground(26)); ui.floating(island, 4);
        island.setPadding(ui.dp(6), ui.dp(6), ui.dp(6), ui.dp(6)); island.setMinimumHeight(ui.dp(54));
        ImageView plus = ui.iconButton("plus", t("工作区工具", "Workspace tools"), this::attachMenu); plus.setImageDrawable(ui.icon("plus", ui.ink));
        plus.setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10)); ui.press(plus, ui.dark ? ui.shape(ui.hover, 21) : ui.outline(ui.card, ui.borderMedium, 21), 21);
        island.addView(plus, new LinearLayout.LayoutParams(ui.dp(42), ui.dp(42)));
        composer = new EditText(this) {
            @Override public boolean onTextContextMenuItem(int item) {
                if ((item == android.R.id.paste || item == android.R.id.pasteAsPlainText) && receiveLongPaste()) return true;
                return super.onTextContextMenuItem(item);
            }
        }; composer.setBackground(null); composer.setTextColor(ui.ink); composer.setHintTextColor(ui.dim); composer.setTextSize(ui.reading.chat(16));
        composer.setPadding(ui.dp(12), ui.dp(10), ui.dp(8), ui.dp(10)); composer.setSaveEnabled(false); composer.setLineSpacing(0, 1.25f);
        composer.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS); composer.setFilters(new InputFilter[]{new InputFilter.LengthFilter(50000)});
        composer.setSingleLine(false); composer.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        composer.setMinLines(1); composer.setMaxLines(6); composer.setGravity(Gravity.CENTER_VERTICAL | Gravity.START);
        composer.setImeOptions(EditorInfo.IME_FLAG_NO_EXTRACT_UI); composer.setContentDescription(t("消息输入框", "Message input"));
        composer.setText(drafts.get(draftKey));
        composer.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { saveDraft(); updateComposer(); updateSlash(); }
            @Override public void afterTextChanged(Editable text) {}
        });
        island.addView(composer, new LinearLayout.LayoutParams(0, -2, 1));
        sendButton = new ImageView(this); sendButton.setImageDrawable(ui.icon("arrow_up", ui.sendIcon)); sendButton.setScaleType(ImageView.ScaleType.CENTER_INSIDE);
        sendButton.setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10)); sendButton.setContentDescription(t("发送", "Send"));
        sendReady = null; sendButton.setOnClickListener(view -> send()); // background chosen in updateComposer()
        island.addView(sendButton, new LinearLayout.LayoutParams(ui.dp(42), ui.dp(42)));
        dock.addView(island, new LinearLayout.LayoutParams(-1, -2));

        LinearLayout meta = ui.row(); meta.setPadding(ui.dp(4), ui.dp(4), ui.dp(4), 0);
        targetButton = ui.chip("", "bot", this::chooseTarget); targetButton.setContentDescription(t("对话对象", "Conversation target"));
        meta.addView(targetButton, new LinearLayout.LayoutParams(-2, ui.dp(32)));
        modelChip = ui.chip("", null, this::modelInfo); modelChip.setTextColor(ui.dim); modelChip.setContentDescription(t("模型", "Model")); modelChip.setMaxWidth(ui.dp(150));
        meta.addView(modelChip, new LinearLayout.LayoutParams(0, ui.dp(32), 1));
        persistChip = ui.chip("∞", null, () -> {
            String draft = composer.getText().toString(), goal = TaskCommands.persistentGoal(draft);
            String next = goal == null ? "/persistent " + draft : goal;
            if (next.length() > 50000) { showNotice(t("草稿过长，请先缩短内容。", "Shorten the draft first."), true); return; }
            composer.setText(next); composer.setSelection(composer.length()); composer.requestFocus();
            if (goal == null) showNotice(t("持续执行仅本条生效，最多 12 轮，可能增加用量。", "Persistent applies to this message only. Up to 12 rounds; may use more tokens."), false);
        });
        persistChip.setTextSize(20); persistChip.setContentDescription(t("持续执行", "Persistent"));
        meta.addView(persistChip, new LinearLayout.LayoutParams(ui.dp(42), ui.dp(32)));
        // Main-chat context ring + percent, like the desktop composer; tap for tokens and compaction.
        contextChip = ui.chip("—", null, this::contextSheet); contextChip.setTextColor(ui.dim);
        contextRing = new Ring(ui.borderMedium, ui.dp(2)); contextRing.setBounds(0, 0, ui.dp(14), ui.dp(14)); contextChip.setCompoundDrawablesRelative(contextRing, null, null, null);
        meta.addView(contextChip, new LinearLayout.LayoutParams(-2, ui.dp(32)));
        boolean folder = !workRoot(project).isEmpty();
        // Saved project permission mode; hidden for a directoryless direct chat. Never truncated (the row scrolls instead).
        permissionChip = ui.chip("…", "shield", this::permissionSheet); permissionChip.setVisibility(folder ? View.VISIBLE : View.GONE);
        meta.addView(permissionChip, new LinearLayout.LayoutParams(-2, ui.dp(32)));
        TextView where = ui.chip(folder ? s(project, "name") : direct ? t("添加目录", "Attach folder") : t("无工作目录", "No folder"), "folder", () -> { if (direct) attachProject(); else if (sshProject()) workspaceSheet(); else if (folder) showPanel("files"); });
        where.setTextColor(ui.dim); where.setMaxWidth(ui.dp(150)); where.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        where.setContentDescription(folder ? t("工作目录 ", "Working folder ") + workRoot(project) : t("无工作目录 · 点此添加目录", "No working folder · tap to attach"));
        meta.addView(where, new LinearLayout.LayoutParams(-2, ui.dp(32))); workspaceFooter = where; workspaceChip = where; metaStamp = "";
        // A 360dp phone cannot always fit four chips: spare width goes to the model chip, overflow scrolls sideways.
        HorizontalScrollView metaScroll = new HorizontalScrollView(this); metaScroll.setFillViewport(true); metaScroll.setHorizontalScrollBarEnabled(false); metaScroll.setOverScrollMode(View.OVER_SCROLL_NEVER);
        // On a narrow phone the last chips are cut off: a soft fading edge shows the row scrolls sideways.
        metaScroll.setHorizontalFadingEdgeEnabled(true); metaScroll.setFadingEdgeLength(ui.dp(28));
        metaScroll.addView(meta, new FrameLayout.LayoutParams(-2, -2));
        dock.addView(metaScroll, new LinearLayout.LayoutParams(-1, -2));
        shell.addView(dock, new LinearLayout.LayoutParams(-1, -2));
        renderAttachments();
    }
    private boolean nearBottom() { return timeline == null || timeline.getHeight() - messageScroll.getScrollY() - messageScroll.getHeight() < ui.dp(150); }
    /**
     * Jump (never animate) to the latest line. ScrollView.fullScroll is not used: it smooth-scrolls
     * and moves focus into the transcript, which pulled the keyboard away from the composer.
     */
    private void pinBottom() {
        if (messageScroll == null || timeline == null) return;
        int end = Math.max(0, timeline.getHeight() + messageScroll.getPaddingTop() + messageScroll.getPaddingBottom() - messageScroll.getHeight());
        if (messageScroll.getScrollY() != end) messageScroll.scrollTo(0, end);
    }
    /** Keep the bounded replay grace for scroll restoration; optional usage/inbox reads never gate text. */
    private boolean transcriptReady() {
        return chat != null && chat.loaded && chat.replayed;
    }
    private void saveSpot() {
        if (shownScope.isEmpty() || messageScroll == null || timeline == null) return;
        Spot spot = applySpot != null ? applySpot : new Spot();
        if (applySpot == null && followBottom) spot.bottom = true;
        else if (applySpot == null) {
            int y = messageScroll.getScrollY(), best = Integer.MAX_VALUE;
            for (Map.Entry<String, MessageRow> entry : messageRows.entrySet()) {
                View row = entry.getValue().root; int top = timeline.getTop() + row.getTop();
                if (row.getParent() != timeline || timeline.getTop() + row.getBottom() <= y || top >= best) continue;
                best = top; spot.key = entry.getKey(); spot.offset = top - y;
            }
            if (spot.key.isEmpty()) spot.bottom = true;
        }
        readingSpots.put(shownScope, spot);
    }
    /** Called from the layout pass: scrolls to the remembered message before the frame is drawn. */
    private boolean applySpotNow() {
        Spot spot = applySpot; MessageRow row = messageRows.get(spot.key);
        if (row != null && row.root.getParent() == timeline && row.root.getHeight() == 0) return false;
        applySpot = null;
        if (row == null || row.root.getParent() != timeline) { followBottom = true; pinBottom(); newMessages.setVisibility(View.GONE); return true; }
        messageScroll.scrollTo(0, Math.max(0, timeline.getTop() + row.root.getTop() - spot.offset));
        followBottom = nearBottom(); newMessages.setVisibility(followBottom ? View.GONE : View.VISIBLE);
        return true;
    }
    private void attachMenu() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        if (!readOnlyChat()) content.addView(ui.sheetRow(ui.glyph("paperclip", ui.muted, 20), t("添加图片或文件", "Add images or files"), t("任意文件 · 每条最多 4 个，单个 ≤ 100 MB，发送时保存到工程", "Any file · up to 4, 100 MB each, saved into the project"), false, () -> { holder[0].dismiss(); pickAttachments(); }));
        if (!workRoot(project).isEmpty()) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("工作区文件", "Workspace files"), workRoot(project), false, () -> { holder[0].dismiss(); showPanel("files"); }));
        if (direct) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("添加工作目录", "Attach working folder"), t("把这段单聊迁入项目会话", "Move this chat into a project"), false, () -> { holder[0].dismiss(); attachProject(); }));
        else content.addView(ui.sheetRow(ui.glyph("chat", ui.muted, 20), t("新建会话", "New conversation"), s(project, "name"), false, () -> { holder[0].dismiss(); newConversation(); }));
        content.addView(ui.sheetRow(ui.glyph("refresh", ui.muted, 20), t("刷新对话", "Refresh conversation"), null, false, () -> { holder[0].dismiss(); refreshScope(true); startStream(); }));
        holder[0] = ui.sheet(t("工作区工具", "Workspace tools"), content, false); holder[0].show();
    }
    private void chooseTarget() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        if (direct) {
            content.addView(ui.sheetRow(avatar(botId, 30), name(botId), s(find(bots, botId), "model_id"), true, () -> holder[0].dismiss()));
            TextView hint = ui.text(t("单聊固定为这个 Bot。要让团队协作，请在项目会话中发送。", "Direct chats stay with this Bot. Use a project conversation for team work."), 12.5f, ui.dim);
            hint.setPadding(ui.dp(26), ui.dp(6), ui.dp(26), ui.dp(4)); content.addView(hint);
        } else {
            String leader = s(project, "leader_employee_id");
            if (targetAvailable(find(bots, leader), true)) content.addView(ui.sheetRow(avatar(leader, 30), t("团队", "Team"), getString(R.string.team_coordinated_by, name(leader)), team, () -> {
                holder[0].dismiss(); team = true; botId = leader.isEmpty() ? botId : leader; chooseExplicitTarget("team"); rememberTarget(); updateComposer();
            }));
            for (int i = 0; i < bots.length(); i++) {
                JSONObject bot = bots.optJSONObject(i); if (!targetAvailable(bot)) continue; String id = s(bot, "id");
                content.addView(ui.sheetRow(avatar(id, 30), name(id), s(bot, "model_id"), !team && botId.equals(id), () -> {
                    holder[0].dismiss(); team = false; botId = id; chooseExplicitTarget(id); rememberTarget(); updateComposer();
                }));
            }
        }
        if (content.getChildCount() == 0) content.addView(ui.text(getString(R.string.role_unavailable), 13, ui.dim));
        holder[0] = ui.sheet(t("发送给", "Send to"), content, false); holder[0].show();
    }
    private void rememberTarget() {
        if (api != null && inChat && !direct) drafts.setLastView(api.origin(), object("project", s(project, "id"), "conversation", s(conversation, "id"), "bot", botId, "team", team));
    }
    /** Targets the user picked on this phone, per conversation (bounded): they win over the history default. */
    private final LinkedHashMap<String, String> explicitTargets = new LinkedHashMap<>();
    private void chooseExplicitTarget(String target) {
        String cid = s(conversation, "id");
        if (direct || cid.isEmpty()) return;
        rememberExplicitTarget(cid, target);
    }
    private void rememberExplicitTarget(String cid, String target) {
        explicitTargets.remove(cid); explicitTargets.put(cid, target);
        if (explicitTargets.size() > 200) explicitTargets.remove(explicitTargets.keySet().iterator().next());
    }
    /**
     * Follow the desktop's target for this conversation once its rounds are known: an explicit
     * phone choice, else the newest root round (a single-Bot round keeps that Bot, otherwise Team).
     * Before that the default stays as entered; nothing is guessed for an unloaded thread.
     */
    private void followConversationTarget() {
        if (!inChat || direct || sending || chat == null || !chat.loaded) return;
        String cid = s(conversation, "id");
        if (cid.isEmpty() || !cid.equals(chat.conversation)) return;
        String target = explicitTargets.containsKey(cid) ? explicitTargets.get(cid) : chat.latestRootTarget();
        if (target == null) return;
        boolean wantTeam = "team".equals(target);
        String leader = s(project, "leader_employee_id"), wantBot = wantTeam ? (leader.isEmpty() ? botId : leader) : target;
        if (wantTeam == team && wantBot.equals(botId)) return;
        team = wantTeam; botId = wantBot; rememberTarget(); updateComposer();
    }
    private void chatMenu() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        int running = chat == null ? 0 : chat.active(s(conversation, "id"), botId, direct).size();
        Submission unsure = uncertainSends.get(draftKey);
        if (unsure != null) content.addView(ui.sheetRow(ui.glyph("refresh", ui.muted, 20), t("检查发送回执", "Check send receipt"),
                t("不会再次发送", "Does not send again"), false, () -> { holder[0].dismiss(); checkSubmission(unsure, true); }));
        String usageHint = totals == null || totals.tokens == null ? t("各轮工作流、阶段与用量", "Rounds, stages and usage")
                : t(totals.rounds.size() + " 轮 · 累计 ", totals.rounds.size() + (totals.rounds.size() == 1 ? " round · " : " rounds · ")) + UsageModel.label(totals.tokens, totals.complete) + " tokens";
        content.addView(ui.sheetRow(ui.glyph("list", ui.muted, 20), t("后台任务", "Background tasks"), running > 0 ? t("执行中 · ", "Running · ") + running : usageHint, false, () -> { holder[0].dismiss(); backgroundTasks(); }));
        content.addView(ui.sheetRow(ui.glyph("refresh", ui.muted, 20), t("刷新对话", "Refresh conversation"), null, false, () -> { holder[0].dismiss(); refreshScope(true); startStream(); }));
        JSONObject latest = latestRoot();
        if (latest != null && ChatState.terminal(s(latest, "status")) && !workRoot(project).isEmpty())
            content.addView(ui.sheetRow(ui.glyph("list", ui.muted, 20), t("最近一轮改动", "Latest turn changes"),
                    t("查看当时保留的差异，不读当前 Git", "Retained diffs, not the current Git state"), false,
                    () -> { holder[0].dismiss(); showTurnChanges(s(latest, "id")); }));
        content.addView(ui.sheetRow(ui.glyph("download", ui.muted, 20), t("导出聊天 Markdown", "Export chat as Markdown"),
                t("仅聊天文字，不含思考和工具输出", "Chat text only, no thinking or command logs"), false, () -> { holder[0].dismiss(); exportChat(); }));
        if (!workRoot(project).isEmpty()) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("项目文件", "Project files"), s(project, "name"), false, () -> { holder[0].dismiss(); showPanel("files"); }));
        if (direct) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("添加工作目录", "Attach working folder"), null, false, () -> { holder[0].dismiss(); attachProject(); }));
        else {
            content.addView(ui.sheetRow(ui.glyph("chat", ui.muted, 20), t("新建会话", "New conversation"), null, false, () -> { holder[0].dismiss(); newConversation(); }));
            content.addView(ui.sheetRow(ui.glyph("pencil", ui.muted, 20), t("重命名 / 归档", "Rename / archive"), null, false, () -> { holder[0].dismiss(); conversationActions(conversation); }));
        }
        holder[0] = ui.sheet(direct ? name(botId) : s(conversation, "title"), content, false); holder[0].show();
    }
    private void attachProject() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        content.addView(ui.sheetRow(ui.glyph("plus", ui.muted, 20), t("浏览电脑文件夹…", "Browse computer folders…"), t("选择新的工作目录", "Choose a new working folder"), false, () -> {
            holder[0].dismiss(); String selectedBot = botId; int nav = navigation;
            pickComputerFolder(t("添加工作目录", "Attach working folder"), path -> {
                if (api == null || nav != navigation) return;
                ApiClient client = api;
                call(() -> client.send("POST", "/api/projects", object("root_path", path)), target -> {
                    if (nav != navigation) return;
                    loadHome();
                    confirm(t("迁移聊天？", "Move this chat?"), t("当前 Bot 的无目录历史会迁入新项目会话；运行中的任务需先停止。", "This Bot's directoryless history will move to a new project conversation. Stop active work first."), () -> moveDirectChat(target, selectedBot, nav));
                }, error -> displayError(error, true));
            });
        }));
        for (int i = 0; i < projects.length(); i++) {
            JSONObject target = projects.optJSONObject(i); if (target == null) continue;
            content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), s(target, "name"), s(target, "root_path"), false, () -> {
                holder[0].dismiss(); String selectedBot = botId; int nav = navigation;
                confirm(t("迁移聊天？", "Move this chat?"), t("当前 Bot 的无目录历史会迁入新项目会话；运行中的任务需先停止。", "This Bot's directoryless history will move to a new project conversation. Stop active work first."), () -> moveDirectChat(target, selectedBot, nav));
            }));
        }
        holder[0] = ui.sheet(t("将此聊天归入项目", "Attach this chat to a project"), content, false); holder[0].show();
    }
    private void moveDirectChat(JSONObject target, String selectedBot, int nav) {
        if (nav != navigation || api == null) return;
        ApiClient client = api;
        call(() -> client.send("POST", "/api/direct/attach", object("employee_id", selectedBot, "project_id", s(target, "id"))), result -> {
            if (nav != navigation) return;
            JSONObject created = object("id", s(result, "conversation_id"), "project_id", s(target, "id"), "title", name(selectedBot));
            chat = null; loadConversations(s(target, "id")); enterChat(target, created, false, selectedBot, false);
        }, error -> { if (nav == navigation) displayError(error, true); });
    }
    private TaskCommands.Followup followup(JSONObject root) {
        boolean teamTarget = team && !direct;
        return TaskCommands.followup(root.optBoolean("steer_after_turn"), teamTarget && chat.teamHandover(s(conversation, "id")),
                "leader".equals(s(root, "mode")), teamTarget, s(root, "assigned_employee_id").equals(modelEmployee()));
    }
    private String queueNextScope = "";
    private TextView queueToggle;
    private TextView persistChip;
    private final Map<String, Submission> uncertainSends = new LinkedHashMap<>();
    private static final class Submission {
        final String id, key, project, conversation, employee, text, mode, channel;
        final List<Draft> files;
        Submission(String key, Map<String, Object> payload, String id, String text, List<Draft> files) {
            this.id = id; this.key = key; this.text = text; this.files = files;
            project = (String) payload.get("project_id"); conversation = (String) payload.getOrDefault("conversation_id", "");
            employee = (String) payload.get("assigned_employee_id"); mode = (String) payload.get("mode"); channel = (String) payload.get("channel");
        }
        JSONObject saved() {
            return object("id", id, "project", project, "conversation", conversation, "employee", employee, "mode", mode, "channel", channel,
                    "digest", DraftStore.key("", "", text == null ? "" : text));
        }
        boolean matches(JSONObject task) {
            return !s(task, "id").isEmpty() && project.equals(s(task, "project_id")) && conversation.equals(s(task, "conversation_id"))
                    && employee.equals(s(task, "assigned_employee_id")) && mode.equals(s(task, "mode")) && channel.equals(s(task, "channel"));
        }
    }

    private void restoreSubmission() {
        if (uncertainSends.containsKey(draftKey)) return;
        JSONObject saved = drafts.readReceipt(draftKey);
        String id = s(saved, "id"), employee = s(saved, "employee");
        if (!id.matches("[0-9a-f]{32}") || employee.isEmpty() || !s(project, "id").equals(s(saved, "project"))
                || !(direct ? "" : s(conversation, "id")).equals(s(saved, "conversation"))
                || !(direct ? "direct" : "project").equals(s(saved, "channel"))) return;
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("project_id", s(saved, "project")); payload.put("conversation_id", s(saved, "conversation"));
        payload.put("assigned_employee_id", employee); payload.put("mode", s(saved, "mode")); payload.put("channel", s(saved, "channel"));
        String draft = drafts.get(draftKey);
        String text = DraftStore.key("", "", draft).equals(s(saved, "digest")) ? draft : null;
        uncertainSends.put(draftKey, new Submission(draftKey, payload, id, text, new ArrayList<>()));
    }

    private void acceptSubmission(ChatState selected, Submission submission, JSONObject task) {
        uncertainSends.remove(submission.key, submission); drafts.clearReceipt(submission.key, submission.id);
        if (composer != null && submission.key.equals(draftKey) && composer.getText().toString().equals(submission.text)) composer.setText("");
        else if (drafts.get(submission.key).equals(submission.text)) drafts.put(submission.key, "");
        List<Draft> pending = attachmentDrafts.get(submission.key); if (pending != null) pending.removeAll(submission.files);
        renderAttachments();
        if (chat == selected && submission.key.equals(draftKey)) {
            haptic(true); selected.tasks.put(s(task, "id"), task); renderMessages(true); refreshScope(true);
        }
        updateComposer();
    }

    private void checkSubmission(Submission submission, boolean showMissing) {
        ApiClient client = api; ChatState selected = chat;
        if (client == null || !submission.key.equals(draftKey) || !pendingActions.add("submission:" + submission.id)) return;
        call(() -> client.getObject("/api/tasks/task_mobile_" + submission.id), task -> {
            pendingActions.remove("submission:" + submission.id);
            if (uncertainSends.get(submission.key) != submission) return;
            if (("task_mobile_" + submission.id).equals(s(task, "id")) && submission.matches(task)) {
                acceptSubmission(selected, submission, task);
                if (chat == selected) showNotice(t("已核对：电脑收到这条消息，只发送了一次。", "Confirmed: the computer received this message. It was sent once."), false);
            } else if (showMissing && chat == selected) showNotice(t("回执不匹配，草稿已保留，未重发。", "Receipt did not match. Draft kept, not resent."), true);
        }, error -> {
            pendingActions.remove("submission:" + submission.id);
            if (showMissing && chat == selected) showNotice(t("未查到发送回执，草稿保留，未自动重发。请先核对电脑端。", "No receipt yet. Draft kept, not resent. Check the computer before sending again."), true);
        });
    }

    private void send() {
        if (api == null || composer == null || sending || readOnlyChat() || !actionsReady()) return;
        String text = composer.getText().toString(); List<Draft> files = draftsFor(draftKey);
        if (text.trim().isEmpty() && files.isEmpty()) return;
        String goal = TaskCommands.persistentGoal(text);
        if (goal != null && goal.trim().isEmpty() && files.isEmpty()) {
            showNotice(t("请在命令后写下目标和完成标准。", "Add a goal and completion criteria after the command."), false); return;
        }
        String compact = MobileFeatures.compactInstructions(text);
        if (compact != null && files.isEmpty()) {
            // Local command like desktop: Pi native compaction of the main chat, never a model task.
            String key = draftKey;
            compactContext(compact, () -> { if (composer != null && key.equals(draftKey) && composer.getText().toString().equals(text)) composer.setText(""); });
            return;
        }
        for (Draft draft : files) if (draft.uploading) { showNotice(t("附件仍在上传或移除，请稍候再发送。", "Attachments are still uploading or being removed; send when they finish."), true); return; }
        Submission unsure = uncertainSends.get(draftKey);
        if (unsure != null) {
            new AlertDialog.Builder(this).setTitle(t("上次发送还没确认", "Previous send not confirmed"))
                    .setMessage(t("为免重复派工，先查回执。只有在电脑确认没有收到时，才清除这次待确认提示。", "Check the receipt first to avoid duplicate work. Only clear this warning if the computer did not receive the message."))
                    .setNegativeButton(t("取消", "Cancel"), null)
                    .setNeutralButton(t("清除提示", "Clear warning"), (d, which) -> { if (uncertainSends.remove(unsure.key, unsure)) drafts.clearReceipt(unsure.key, unsure.id); })
                    .setPositiveButton(t("查回执", "Check receipt"), (d, which) -> checkSubmission(unsure, true)).show();
            return;
        }
        JSONObject activeRoot = chat.steerRoot(s(conversation, "id"), botId, direct);
        boolean nextTurn = draftKey.equals(queueNextScope) && activeRoot != null;
        if (!nextTurn && !chat.active(s(conversation, "id"), botId, direct).isEmpty()) {
            if (!files.isEmpty()) { haptic(false); showNotice(t("运行中暂不接受附件补充：文字和附件已保留在草稿，本轮结束后再发送。", "A running turn cannot take attachments. Text and files stay in the draft; send after this turn."), true); return; }
            if (activeRoot == null) { showNotice(t("当前运行正在收尾或清理，草稿已保留。", "This run is settling or awaiting cleanup. Draft kept."), true); return; }
            if (goal != null && followup(activeRoot) != TaskCommands.Followup.QUEUE) {
                showNotice(t("要开启新的持续任务，请选择「下一轮」。", "Choose Next turn to start a new Persistent task."), true); return;
            }
            switch (followup(activeRoot)) {
                case HANDOVER: handoverToTeam(text); return;
                case STEER: sendSteer(activeRoot, text); return;
                case KEEP_DRAFT: showNotice(t("请选中正在运行的团队或 Bot，草稿已保留。", "Select the running team or Bot. Draft kept."), true); return;
                case QUEUE: break;
            }
        }
        if (!newTaskAllowed(modelEmployee(), team && !direct)) return;
        ApiClient client = api; ChatState selected = chat; String key = draftKey;
        String body = text.trim().isEmpty() ? MobileFeatures.attachmentOnlyText(zh()) : text;
        if (goal != null && goal.trim().isEmpty()) body = "/persistent " + MobileFeatures.attachmentOnlyText(zh());
        List<Draft> sent = new ArrayList<>(files);
        TaskCommands.Request command = TaskCommands.create(selected.project, s(conversation, "id"), modelEmployee(), direct, team, body, new ArrayList<>());
        String receipt = java.util.UUID.randomUUID().toString().replace("-", "");
        Submission submission = new Submission(key, command.payload, receipt, text, sent);
        PickScope uploadScope = pickScope(); int nav = navigation, generation = taskSyncGeneration, session = sessionEpoch;
        String[] ids = new String[sent.size()]; boolean[] posted = {false};
        sending = true; updateComposer(); NativeHaptics.tick(root);
        call(() -> {
            for (int i = 0; i < sent.size(); i++) {
                if (!foreground || navigation != nav || generation != taskSyncGeneration) throw new java.io.IOException("Send scope changed");
                Draft draft = sent.get(i);
                ids[i] = draft.id;
                if (ids[i].isEmpty() && draft.local != null) {
                    JSONObject meta = client.upload(MobileFeatures.uploadPath(uploadScope.project, uploadScope.conversation, uploadScope.direct, uploadScope.employee, draft.name),
                            () -> new java.io.ByteArrayInputStream(draft.local), draft.local.length);
                    ids[i] = s(meta, "id");
                }
                if (ids[i].isEmpty()) throw new java.io.IOException("Invalid attachment receipt");
            }
            if (!foreground || navigation != nav || generation != taskSyncGeneration) throw new java.io.IOException("Send scope changed");
            JSONObject payload = new JSONObject(command.payload).put("client_submission_id", receipt);
            if (ids.length > 0) payload.put("attachment_ids", new JSONArray(java.util.Arrays.asList(ids)));
            synchronized (credentialGate) {
                if (session != sessionEpoch || navigation != nav || generation != taskSyncGeneration || !foreground
                        || !drafts.saveReceipt(key, submission.saved())) throw new java.io.IOException("Unable to record the send safely");
            }
            posted[0] = true;
            JSONObject task = client.send(command.method, command.path, payload);
            if (!submission.matches(task)) throw new java.io.IOException("Invalid submission receipt");
            return task;
        }, task -> {
            sending = false; if (key.equals(queueNextScope)) queueNextScope = "";
            acceptSubmission(selected, submission, task);
        }, error -> {
            sending = false;
            for (int i = 0; i < sent.size(); i++) if (ids[i] != null && !ids[i].isEmpty()) sent.get(i).id = ids[i];
            renderAttachments(); updateComposer();
            int status = error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0;
            boolean ambiguous = posted[0] && (status == 0 || status >= 500);
            if (posted[0] && !ambiguous) drafts.clearReceipt(key, receipt);
            if (ambiguous) {
                uncertainSends.put(key, submission);
                while (uncertainSends.size() > 50) uncertainSends.remove(uncertainSends.keySet().iterator().next());
            }
            if (chat == selected && key.equals(draftKey)) {
                displayError(error, true); refreshScope(true);
                if (ambiguous) checkSubmission(submission, false);
            }
        });
    }
    private void sendSteer(JSONObject task, String text) {
        TaskCommands.Request command;
        try { command = TaskCommands.steer(s(task, "id"), s(task, "run_id"), text); }
        catch (IllegalArgumentException invalid) { haptic(false); showNotice(t("补充指令最多 16000 UTF-8 字节；草稿已保留。", "Steer accepts up to 16000 UTF-8 bytes. Draft kept."), true); return; }
        ApiClient client = api; ChatState selected = chat; String key = draftKey; int nav = navigation;
        sending = true; updateComposer(); NativeHaptics.tick(root);
        call(() -> {
            JSONObject receipt = executeTaskCommand(client, command);
            if (s(receipt, "id").isEmpty() || !s(receipt, "status").equals("queued")) throw new java.io.IOException("Invalid steer receipt");
            return receipt;
        }, receipt -> {
            sending = false;
            if (chat == selected && navigation == nav && key.equals(draftKey)) {
                if (composer.getText().toString().equals(text)) composer.setText("");
                haptic(true); showNotice(t("补充已排队（Steer）；是否送达以消息回执为准。", "Steer queued; see the message receipt for delivery confirmation."), false);
                renderMessages(true); refreshScope(true);
            }
            updateComposer();
        }, error -> {
            sending = false; updateComposer();
            if (chat == selected && navigation == nav) { displayError(error, true); refreshScope(true); }
        });
    }
    private void handoverToTeam(String text) {
        if (!newTaskAllowed(modelEmployee(), true)) return;
        ApiClient client = api; ChatState selected = chat; int nav = navigation; String conv = s(conversation, "id");
        confirm(t("交给团队协作？", "Hand over to Team?"), getString(R.string.team_handover, name(modelEmployee())), () -> {
            if (chat != selected || nav != navigation || sending || !actionsReady() || !newTaskAllowed(modelEmployee(), true)) return;
            sending = true; updateComposer();
            call(() -> { client.send("POST", "/api/team/stop", object("project_id", selected.project, "conversation_id", conv)); return client.getArray("/api/tasks?project_id=" + q(selected.project)); }, values -> {
                sending = false; updateComposer(); if (chat != selected || nav != navigation) return;
                selected.tasks(values); renderMessages(false);
                if (!selected.active(conv, botId, false).isEmpty()) showNotice(t("旧运行仍在停止，草稿保留，请稍后发送。", "The old run is still stopping. Draft kept; send again shortly."), true);
                else if (composer.getText().toString().equals(text)) send();
            }, error -> { sending = false; updateComposer(); if (chat == selected && nav == navigation) displayError(error, true); });
        });
    }
    private void updateComposer() {
        if (!inChat || composer == null || sendButton == null) return;
        boolean loop = loopChat();
        JSONObject steeringRoot = loop || chat == null ? null : chat.steerRoot(s(conversation, "id"), botId, direct);
        TaskCommands.Followup action = steeringRoot == null ? null : followup(steeringRoot);
        if (steeringRoot == null && actionsReady() && draftKey.equals(queueNextScope)) queueNextScope = "";
        boolean explicitQueue = steeringRoot != null && draftKey.equals(queueNextScope);
        boolean handover = !explicitQueue && action == TaskCommands.Followup.HANDOVER, queueACP = explicitQueue || action == TaskCommands.Followup.QUEUE,
                keepDraft = !explicitQueue && action == TaskCommands.Followup.KEEP_DRAFT;
        queueToggle.setVisibility(steeringRoot != null && !readOnlyChat() ? View.VISIBLE : View.GONE);
        queueToggle.setText(explicitQueue ? t("✓ 下一轮", "✓ Next turn") : t("下一轮", "Next turn"));
        queueToggle.setSelected(explicitQueue);
        persistChip.setVisibility(!readOnlyChat() && !loop && (steeringRoot == null || queueACP) ? View.VISIBLE : View.GONE);
        persistChip.setEnabled(!sending);
        persistChip.setSelected(TaskCommands.persistentGoal(composer.getText().toString()) != null);
        persistChip.setTextColor(persistChip.isSelected() ? ui.emerald : ui.dim);
        boolean waitingTeam = action == TaskCommands.Followup.STEER && "leader".equals(s(steeringRoot, "mode")) && "waiting_children".equals(s(steeringRoot, "phase"));
        JSONObject targetBot = find(bots, modelEmployee());
        boolean unavailable = (steeringRoot == null || handover || queueACP) && !targetAvailable(targetBot, team && !direct);
        boolean ready = !loop && !unavailable && !keepDraft && !sending && actionsReady() && (composer.length() > 0 || !draftsFor(draftKey).isEmpty()) && api != null;
        composer.setEnabled(!loop); targetButton.setEnabled(!loop); targetButton.setAlpha(loop ? .5f : 1f);
        sendButton.setEnabled(ready);
        if (sendReady == null || sendReady != ready) {
            sendReady = ready; ui.press(sendButton, ui.shape(ready ? ui.send : ui.sendIdle, 21), 21);
            sendButton.setImageAlpha(ready || !ui.dark ? 255 : 140);
        }
        String target = team && !direct ? t("团队", "Team") : name(botId);
        targetButton.setText(unavailable ? target + " · " + (sshBlocksACP(targetBot) ? "SSH × ACP" : t("不可用", "Unavailable")) : target);
        targetButton.setCompoundDrawablesRelative(avatarIcon(team && !direct ? s(project, "leader_employee_id") : botId), null, direct ? null : chevron(), null);
        // The conversation override (desktop modelEmployee) wins over the global Bot model.
        JSONObject effective = effectiveBot(modelEmployee()); String model = s(effective, "model_id");
        modelChip.setText(model.isEmpty() ? t("选择模型", "Choose model") : model); modelChip.setVisibility(View.VISIBLE);
        modelChip.setContentDescription(t("模型与推理：", "Model and reasoning: ") + (model.isEmpty() ? t("未设置", "not set") : model + " · " + MobileFeatures.thinkingLabel(s(effective, "thinking_level"), zh()))
                + (modelOverride(modelEmployee()) != null ? t("（仅本会话）", " (this conversation only)") : ""));
        updateMeta(); updateContext();
        String guide = waitingTeam ? t("补充当前团队任务", "Guide this team turn") : t("发送补充指令（Steer）", "Send steering instruction (Steer)");
        String actionLabel = keepDraft ? t("请选择正在运行的团队或 Bot，草稿已保留", "Select the running team or Bot; draft kept") : handover ? t("交给团队", "Hand over to Team") : queueACP ? t("排队到下一轮", "Queue for the next turn") : guide;
        sendButton.setContentDescription(steeringRoot == null ? t("发送", "Send") : actionLabel);
        sendButton.setTooltipText(sendButton.getContentDescription());
        composer.setHint(loop ? t("Loop 专属会话 · 由计划调度，不能发送消息", "Loop conversation · scheduled runs only") : unavailable ? getString(R.string.role_unavailable) : handover ? t("交给团队处理…", "Hand this over to Team…") : queueACP ? t("本轮完成后发送…", "Send after this turn…") : steeringRoot != null ? t("补充当前运行（Steer）…", "Guide the current run (Steer)…") : direct ? getString(R.string.message_member, name(botId)) : team ? t("回复团队", "Reply to the team") : getString(R.string.reply_member, name(botId)));
        if (!actionsReady() && !loop) composer.setHint(t("正在核对电脑上的任务状态…", "Checking task state on the computer…"));
        else if (keepDraft || waitingTeam) composer.setHint(actionLabel);
        if (!loop && unavailable && sshBlocksACP(targetBot)) composer.setHint(acpSSHNotice());
        else if (unavailable && available(targetBot) && team && !direct && "antigravity-acp".equals(s(targetBot, "provider_id"))) composer.setHint(t("ACP 团队任务需要协调员启用「统筹与派发」。", "ACP team turns require a coordinator with Planning & delegation enabled."));
        else if (!loop && !unavailable && steeringRoot == null && sshACP(targetBot)) composer.setHint(sshMCPHint(targetBot));
        List<JSONObject> active = chat == null ? new ArrayList<>() : chat.active(s(conversation, "id"), botId, direct);
        teamStrip.setVisibility(active.isEmpty() ? View.GONE : View.VISIBLE); stopButton.setEnabled(actionsReady() && !pendingActions.contains("stop"));
        stopButton.setAlpha(stopButton.isEnabled() ? 1f : .5f);
        if (statusCircle != null) statusCircle.setVisibility(active.isEmpty() ? View.GONE : View.VISIBLE);
        if (!active.isEmpty()) {
            String phase = "";
            for (JSONObject task : active) if (s(task, "parent_id").isEmpty()) phase = phaseLabel(s(task, "phase"), s(task, "status"));
            teamLabel.setText(direct || !team && active.size() == 1 ? name(botId) + " · " + (phase.isEmpty() ? t("执行中", "Working") : phase)
                    : t("团队执行中 · ", "Team working · ") + active.size() + t(" 项", active.size() == 1 ? " task" : " tasks"));
            boolean teamACP = !direct && team && active.stream().anyMatch(task -> !s(task, "parent_id").isEmpty() && task.optBoolean("steer_after_turn"));
            if (steeringRoot != null) teamLabel.setText(getString(R.string.steer_status, action == TaskCommands.Followup.STEER && teamACP ? t("补充给团队，不打断 ACP", "Guide team; ACP continues") : actionLabel, teamLabel.getText()));
            teamLabel.setContentDescription(teamLabel.getText() + t("，查看后台任务", ", view background tasks"));
        }
    }
    /** A Loop plan owns this conversation: view, answer its questions and stop it, but never chat. */
    private boolean loopChat() { return !direct && conversation != null && !s(conversation, "loop_id").isEmpty(); }
    private android.graphics.drawable.Drawable avatarIcon(String employee) {
        BotAvatar view = new BotAvatar(this, role(employee)); int size = ui.dp(18);
        view.layout(0, 0, size, size);
        android.graphics.drawable.Drawable drawable = new android.graphics.drawable.Drawable() {
            @Override public void draw(android.graphics.Canvas canvas) { canvas.save(); canvas.translate(getBounds().left, getBounds().top); view.draw(canvas); canvas.restore(); }
            @Override public void setAlpha(int alpha) {}
            @Override public void setColorFilter(android.graphics.ColorFilter filter) {}
            @Override public int getOpacity() { return android.graphics.PixelFormat.TRANSLUCENT; }
        };
        drawable.setBounds(0, 0, size, size); return drawable;
    }
    private android.graphics.drawable.Drawable chevron() { android.graphics.drawable.Drawable icon = ui.icon("chevron_down", ui.dim); icon.setBounds(0, 0, ui.dp(13), ui.dp(13)); return icon; }
    private String phaseLabel(String phase, String status) {
        switch (phase) {
            case "waiting_children": return t("等待成员交付", "Waiting for members");
            case "resting": return t("休息中 · 等待下次检查", "Resting · awaiting next check");
            case "run_slot_queue": return t("排队等待执行位", "Queued for a run slot");
            case "cleanup_unknown": return t("远端清理未确认，请在电脑上核验", "Remote cleanup unconfirmed; check on the computer");
            case "waiting_cleanup": return t("正在等待清理完成", "Waiting for cleanup");
            case "saving_attachments": return t("正在把附件保存到工程", "Saving attachments to the project");
            case "compacting": return t("正在压缩上下文，完成后自动继续", "Compacting context; continues automatically");
            case "waiting_question": case "question": return t("等待你的回答", "Waiting for your answer");
            case "waiting_approval": return t("等待授权", "Waiting for approval");
            case "awaiting_confirmation": return t("方案待你确认", "Plan waiting for your approval");
            default: return status.equals("pending") ? t("等待执行", "Queued") : "";
        }
    }
    private AlertDialog stopConfirmation;
    private void requestChatStop() {
        if (!actionsReady() || pendingActions.contains("stop") || stopConfirmation != null) return;
        ChatState selected = chat;
        Set<String> activeRounds = new HashSet<>();
        for (JSONObject task : selected.active(s(conversation, "id"), botId, direct)) activeRounds.add(selected.root(s(task, "id")));
        if (activeRounds.size() <= 1) { stopCurrent(); return; }
        int nav = navigation, generation = taskSyncGeneration;
        AlertDialog dialog = new AlertDialog.Builder(this)
                .setTitle(t("停止此会话的全部任务？", "Stop all work in this chat?"))
                .setMessage(t("正在执行和排队中的任务都会停止。其他会话不受影响。", "Running and queued work will stop. Other chats are not affected."))
                .setNegativeButton(t("取消", "Cancel"), null)
                .setPositiveButton(t("全部停止", "Stop all"), (d, which) -> {
                    if (chat == selected && nav == navigation && generation == taskSyncGeneration) stopCurrent();
                }).create();
        stopConfirmation = dialog;
        dialog.setOnDismissListener(d -> { if (stopConfirmation == dialog) stopConfirmation = null; });
        dialog.show();
    }
    private void stopCurrent() {
        if (api == null || !actionsReady() || pendingActions.contains("stop")) return;
        if (chat.active(s(conversation, "id"), botId, direct).isEmpty()) return;
        ApiClient client = api; ChatState selected = chat;
        List<TaskCommands.TaskScope> history = new ArrayList<>();
        for (JSONObject task : selected.tasks.values()) history.add(new TaskCommands.TaskScope(s(task, "project_id"),
                s(task, "conversation_id"), s(task, "parent_id"), s(task, "mode"), !task.isNull("loop")));
        TaskCommands.Request command = TaskCommands.stop(selected.project, s(conversation, "id"), botId, direct, history);
        pendingActions.add("stop"); updateComposer(); refreshTasks(); refreshDetail(); NativeHaptics.tick(root);
        call(() -> executeTaskCommand(client, command), result -> {
            pendingActions.remove("stop"); if (chat == selected) { haptic(true); invalidateActions(); refreshScope(true); } updateComposer();
        }, error -> {
            pendingActions.remove("stop"); updateComposer(); displayError(error, true);
            // A 409 may mean every target was interrupted but cleanup is incomplete.
            // Read the actual state; never replay the stop or fall back to per-task cancels.
            if (chat == selected) { invalidateActions(); refreshScope(true); }
        });
    }
    private boolean canStopRun(String id, String run) {
        if (!actionsReady() || run.isEmpty() || pendingActions.contains("stop") || pendingActions.contains("cancel:" + id)) return false;
        JSONObject task = chat.tasks.get(id);
        return s(task, "status").equals("running") && run.equals(s(task, "run_id"))
                && chat.belongs(task, s(conversation, "id"), botId, direct);
    }
    private void stopRun(String id, String run) {
        ApiClient client = api; ChatState selected = chat;
        if (client == null || !canStopRun(id, run)) return;
        String pending = "cancel:" + id;
        pendingActions.add(pending); refreshTasks(); refreshDetail();
        Runnable readBack = () -> {
            pendingActions.remove(pending);
            if (chat == selected) { invalidateActions(); refreshScope(true); }
        };
        call(() -> executeTaskCommand(client, TaskCommands.cancel(id, run)), ignored -> readBack.run(),
                error -> { readBack.run(); if (chat == selected) displayError(error, true); });
    }
    private JSONObject executeTaskCommand(ApiClient client, TaskCommands.Request command) throws java.io.IOException {
        return command.execute((method, path, payload) -> client.send(method, path, new JSONObject(payload)));
    }
    /** A forced read asked for while another is in flight runs right after it: that response may predate the change. */
    private boolean refreshQueued;
    // A cached snapshot is safe to display, not to route a mutation after changing networks.

    private boolean actionsReady() {
        return foreground && chat != null && chat.loaded && !chat.tasksFailed
                && chat.taskSyncGeneration == taskSyncGeneration;
    }

    private void invalidateActions() {
        taskSyncGeneration++;
        if (stopConfirmation != null) stopConfirmation.dismiss();
        if (chat == null) return;
        chat.permissions.changed(); chat.questions.changed();
        updateComposer(); renderInbox(); refreshTasks(); refreshDetail();
    }
    private long pollDelay() {
        long normal = connectionPolicy.pollDelay(scopeRunning());
        return chat != null && (chat.tasksFailed || chat.permissions.failed || chat.questions.failed) ? Math.min(6000L, normal) : normal;
    }
    private void refreshScope(boolean force) {
        if (!foreground || destroyed || api == null || chat == null || !inChat) return;
        if (!force && (refreshing || android.os.SystemClock.elapsedRealtime() - lastRefresh < pollDelay())) return;
        readTaskSnapshot(force);
        readProjectExtras(force);
    }
    private void readProjectExtras(boolean force) {
        chat.common.inboxAt = android.os.SystemClock.elapsedRealtime();
        readInbox(chat, true, force); readInbox(chat, false, force);
        if (sshProject() && chat.project.equals(s(project, "id"))) loadSsh();
    }
    private void readTaskSnapshot(boolean force) {
        if (!foreground || destroyed || api == null || chat == null || !inChat) return;
        if (refreshing) { refreshQueued |= force; return; }
        ApiClient client = api; ChatState selected = chat;
        refreshing = true; lastRefresh = android.os.SystemClock.elapsedRealtime(); selected.startupSnapshotPending = false;
        schedulePoll();
        int epoch = scopeEpoch, generation = taskSyncGeneration;
        // Bounded history: the latest 20 turns, then the turns outside them that still have work
        // (or a search/notification target). An older computer answers with the full list.
        String pageQuery = selected.pageQuery("", "", TaskPage.PAGE), focus = locateScope.equals(scopeKey()) ? locateTask : "";
        TaskPage probe = selected.window.copy();
        callOn(transcriptWorker, () -> chat == selected ? readTasks(client, selected, pageQuery, probe, focus) : null, read -> {
            if (chat != selected || scopeEpoch != epoch || read == null) return;
            if (generation != taskSyncGeneration || !foreground) { finishTaskRead(selected); return; }
            if (read.full != null) selected.legacy(read.full); else selected.pages(read.pages);
            selected.tasksFailed = false; selected.lastRead = android.os.SystemClock.elapsedRealtime();
            selected.taskSyncGeneration = generation;
            if (inChat) { followConversationTarget(); syncTotals(); renderMessages(false); renderInbox(); updateStreamStatus(); refreshDetail(); refreshTasks(); }
            finishTaskRead(selected);
        }, error -> {
            if (chat != selected || scopeEpoch != epoch) return;
            if (generation != taskSyncGeneration || !foreground) { finishTaskRead(selected); return; }
            selected.tasksFailed = true;
            if (inChat) { renderMessages(false); renderInbox(); updateStreamStatus(); refreshTasks(); refreshDetail(); }
            if (force || !(error instanceof ApiClient.Failure) || !((ApiClient.Failure) error).transport) displayError(error, false);
            if (chat == selected) finishTaskRead(selected);
        });
    }
    /** Answer of one task snapshot: an older computer's full list, or bounded pages in read order. */
    private static final class TaskRead { JSONArray full; final List<JSONObject> pages = new ArrayList<>(); }
    /** Paging stays off for a computer that rejected the page parameters (until the next sign-in). */
    private volatile ApiClient pagingRejected;
    private TaskRead readTasks(ApiClient client, ChatState selected, String pageQuery, TaskPage probe, String focus) throws Exception {
        TaskRead out = new TaskRead();
        if (pageQuery != null && pagingRejected != client) {
            try {
                Object value = client.get("/api/tasks?" + pageQuery);
                if (value instanceof JSONArray) { out.full = (JSONArray) value; return out; } // older computer: ignores tail_roots
                if (!TaskPage.isPage(value)) throw new ApiClient.Failure(0, "Invalid task page");
                JSONObject tail = (JSONObject) value; out.pages.add(tail);
                List<String> wanted = probe.needs(probe.apply(tail));
                if (!focus.isEmpty() && !probe.has(focus)) wanted.add(0, "\u0000" + focus);
                for (int i = 0; i < wanted.size() && i < 12; i++) {
                    String anchor = wanted.get(i); boolean target = anchor.startsWith("\u0000");
                    String query = selected.pageQuery(TaskPage.AROUND_TASK, target ? anchor.substring(1) : anchor, target ? TaskPage.AROUND : 1);
                    try {
                        Object extra = query == null ? null : client.get("/api/tasks?" + query);
                        if (TaskPage.isPage(extra)) { out.pages.add((JSONObject) extra); probe.apply((JSONObject) extra); }
                    } catch (ApiClient.Failure missing) { if (missing.status == 401) throw missing; /* keep the copy of that turn we had */ }
                }
                return out;
            } catch (ApiClient.Failure failure) {
                if (failure.status != 400) throw failure;
                pagingRejected = client; // the full read below, as before
            }
        }
        out.full = client.getArray("/api/tasks?" + chatQuery(selected));
        return out;
    }
    /** "Load earlier" (manual) or "load this stretch": 20 more turns, keeping what is on screen in place. */
    private void loadTurns(String anchor, String rootId) {
        ChatState selected = chat; ApiClient client = api;
        if (selected == null || client == null || !selected.paged || rootId.isEmpty() || "loading".equals(selected.window.earlier)) return;
        String query = selected.pageQuery(anchor, rootId, TaskPage.PAGE);
        if (query == null) return;
        selected.window.earlier = "loading"; renderMessages(false);
        int epoch = scopeEpoch;
        callOn(transcriptWorker, () -> client.get("/api/tasks?" + query), value -> {
            if (!TaskPage.isPage(value)) { selected.window.earlier = "error"; if (chat == selected) renderMessages(false); return; }
            selected.window.earlier = "idle";
            if (chat != selected || scopeEpoch != epoch) return;
            selected.pages(java.util.Collections.singletonList((JSONObject) value));
            keepReadingPosition = anchor.equals(TaskPage.BEFORE); renderMessages(false);
        }, error -> {
            selected.window.earlier = "error";
            if (chat != selected) return;
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 401) displayError(error, false);
            renderMessages(false);
        });
    }
    private void finishTaskRead(ChatState selected) {
        refreshing = false;
        boolean again = refreshQueued || (selected.startupSnapshotPending && connectionPolicy.state() == ConnectionPolicy.State.LIVE);
        refreshQueued = false; schedulePoll(); if (again) readTaskSnapshot(true);
    }
    private static String chatQuery(ChatState view) {
        return "project_id=" + q(view.project) + (view.conversation.isEmpty() ? "" : "&conversation_id=" + q(view.conversation));
    }
    private boolean currentProject(ChatState view) { ChatState current = chat; return current != null && current.common == view.common; }
    private void readInbox(ChatState selected, boolean permission, boolean force) {
        if (!foreground || destroyed || chat != selected || api == null || !inChat) return;
        InboxSnapshot<JSONObject> snapshot = permission ? selected.permissions : selected.questions;
        if (!snapshot.begin(force)) return;
        boolean skip = permission && selected.project.equals(s(project, "id")) && workRoot(project).isEmpty();
        ApiClient client = api;
        call(() -> {
            Map<String, JSONObject> result = new LinkedHashMap<>();
            if (skip || !currentProject(selected)) return result;
            JSONArray values = client.getArray((permission ? "/api/permissions" : "/api/questions") + "?project_id=" + q(selected.project));
            for (int i = 0; i < values.length(); i++) {
                JSONObject value = values.getJSONObject(i); String id = value.getString("id");
                if (id.isEmpty() || s(value, "task_id").isEmpty() || s(value, "status").isEmpty()
                        || !s(value, "project_id").isEmpty() && !selected.project.equals(s(value, "project_id"))
                        || result.put(id, value) != null) throw new java.io.IOException("Invalid inbox response");
            }
            return result;
        }, values -> finishInbox(selected, permission, values), error -> {
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 401) { displayError(error, false); return; }
            finishInbox(selected, permission, null);
        });
    }
    private void finishInbox(ChatState selected, boolean permission, Map<String, JSONObject> values) {
        if (!currentProject(selected)) return;
        boolean again = (permission ? selected.permissions : selected.questions).finish(values);
        renderInbox(); schedulePoll(); if (again) readInbox(chat, permission, false);
    }
    private Runnable settledRefresh;
    /** One forced snapshot shortly after live terminal events (coalesced); history replay waits for stream_ready instead. */
    private void scheduleSettledRefresh(ChatState selected) {
        if (!selected.replayed || settledRefresh != null) return;
        settledRefresh = () -> { settledRefresh = null; if (chat == selected && inChat) readTaskSnapshot(true); };
        main.postDelayed(settledRefresh, 400);
    }
    private boolean scopeRunning() { return chat != null && !chat.active(s(conversation, "id"), botId, direct).isEmpty(); }
    private void schedulePoll() {
        main.removeCallbacks(poll);
        if (foreground && !destroyed && api != null && inChat && chat != null)
            main.postDelayed(poll, Math.max(1000, lastRefresh + pollDelay() - android.os.SystemClock.elapsedRealtime()));
    }
    private void stopStream() {
        streamEpoch++; streamRunning = false; connectionPolicy.pause();
        if (entryCatchup != null) { main.removeCallbacks(entryCatchup); entryCatchup = null; }
        if (settledRefresh != null) { main.removeCallbacks(settledRefresh); settledRefresh = null; }
        if (streamReconnect != null) { main.removeCallbacks(streamReconnect); streamReconnect = null; }
        if (api != null) api.cancelStreams();
    }
    /**
     * Foreground-only default-network watch (ACCESS_NETWORK_STATE, no background work): when the
     * phone switches or regains a network, reconnect at once instead of waiting out the backoff.
     */
    private void watchNetwork() {
        if (networkCallback != null) return;
        android.net.ConnectivityManager manager = getSystemService(android.net.ConnectivityManager.class);
        if (manager == null) return;
        networkKnown = false; currentNetwork = null;
        android.net.ConnectivityManager.NetworkCallback callback = new android.net.ConnectivityManager.NetworkCallback() {
            @Override public void onAvailable(android.net.Network network) { if (networkCallback == this) networkAvailable(network); }
            @Override public void onLost(android.net.Network network) { if (networkCallback == this && network.equals(currentNetwork)) currentNetwork = null; }
        };
        networkCallback = callback;
        try { manager.registerDefaultNetworkCallback(callback, main); }
        catch (RuntimeException unavailable) { networkCallback = null; /* Reconnect backoff still applies. */ }
    }
    private void unwatchNetwork() {
        android.net.ConnectivityManager.NetworkCallback callback = networkCallback; networkCallback = null; currentNetwork = null;
        if (callback == null) return;
        android.net.ConnectivityManager manager = getSystemService(android.net.ConnectivityManager.class);
        try { if (manager != null) manager.unregisterNetworkCallback(callback); } catch (RuntimeException ignored) { /* already gone */ }
    }
    private void networkAvailable(android.net.Network network) {
        boolean first = !networkKnown, changed = !network.equals(currentNetwork);
        networkKnown = true; currentNetwork = network;
        // The registration's own first report is the current state, not a change.
        if (first || !changed || !foreground || destroyed) return;
        reconnectNow(true);
    }
    /** Explicit or network-triggered: restart sync now; never resends any write. */
    private void reconnectNow(boolean networkChanged) {
        connectionPolicy.networkReturned();
        if (api == null) {
            if (restoreRetryPending && !connecting && !clearing && savedForm) { if (restoreRetry != null) { main.removeCallbacks(restoreRetry); restoreRetry = null; } connect(); }
            return;
        }
        if (inChat && chat != null) {
            invalidateActions();
            if (connectionPolicy.state() == ConnectionPolicy.State.FAILED && !chat.streamLimited) connectionPolicy.reset();
            // A stream bound to the old network may hang until its read timeout: replace it.
            // (A /api/health probe opens a fresh connection, so it cannot prove the old stream is alive.)
            if (networkChanged || streamReconnect != null || connectionPolicy.state() != ConnectionPolicy.State.LIVE) { stopStream(); startStream(); }
            refreshScope(true);
        }
        scheduleListSync(300); scheduleNotifications(300);
    }
    private void titleTapped() {
        ConnectionPolicy.State state = connectionPolicy.state();
        if (inChat && (state == ConnectionPolicy.State.RECONNECTING || state == ConnectionPolicy.State.FAILED) && !(chat != null && chat.streamLimited)) {
            NativeHaptics.tick(root); toast(t("正在重新连接…", "Reconnecting…")); reconnectNow(false);
        } else chatMenu();
    }
    private void updateStreamStatus() {
        if (!inChat || chatStatus == null) return;
        String scope = headerScope();
        // Live stays quiet in the title pill; Syncing / Reconnecting / Failed are spelled out and tinted.
        switch (connectionPolicy.state()) {
            case LIVE:
                if (chat != null && chat.tasksFailed) { chatStatus.setText(t("任务状态待同步", "Task status out of date")); chatStatus.setTextColor(ui.amber); chatStatus.setContentDescription(null); }
                else if (chat != null && chat.mobileGap) { chatStatus.setText(t("历史有缺失 · 实时已连接", "History incomplete · Live")); chatStatus.setTextColor(ui.amber); }
                else { chatStatus.setText(scope); chatStatus.setTextColor(ui.dim); chatStatus.setContentDescription(getString(R.string.sync_live, scope)); }
                break;
            case FAILED: chatStatus.setText(getString(R.string.sync_failed, scope)); chatStatus.setTextColor(ui.rose); chatStatus.setContentDescription(null); break;
            case RECONNECTING: chatStatus.setText(getString(R.string.sync_reconnecting, scope)); chatStatus.setTextColor(ui.amber); chatStatus.setContentDescription(getString(R.string.sync_reconnecting_hint, scope)); break;
            default: chatStatus.setText(getString(R.string.sync_loading, scope)); chatStatus.setTextColor(ui.dim); chatStatus.setContentDescription(null);
        }
        chatStatus.setVisibility(View.VISIBLE);
    }
    private void startStream() {
        if (api == null || chat == null || !foreground || destroyed || streamRunning || streamReconnect != null) return;
        if (chat.streamLimited) { showStreamLimit(); return; }
        if (connectionPolicy.state() == ConnectionPolicy.State.FAILED) { updateStreamStatus(); return; }
        streamRunning = true; connectionPolicy.starting(); updateStreamStatus();
        final int epoch = streamEpoch, session = sessionEpoch; ApiClient client = api; ChatState selected = chat; long after = selected.cursor;
        // The known binding revision lets the computer send a missed project_path_changed once (older computers ignore it).
        String binding = policyBinding != null && selected.project.equals(policyProject) ? "&binding_revision=" + policyBinding : "";
        Thread stream = new Thread(() -> {
            try {
                boolean[] replayChanged = {false};
                client.stream("/api/events?mobile=1&" + chatQuery(selected) + (selected.conversation.isEmpty() ? "" : "&project_updates=1") + binding + "&after_id=" + after, after, (id, type, data) -> {
                    if (epoch != streamEpoch || session != sessionEpoch || destroyed) throw new java.io.InterruptedIOException("Stream replaced");
                    if (type.equals("project_path_changed")) {
                        // The project folder was re-bound on the computer: its permission policy binding changed too.
                        JSONObject change; try { change = new JSONObject(data); } catch (org.json.JSONException malformed) { return; }
                        if (!selected.project.equals(s(change, "project_id")) && !selected.project.equals(s(change, "absorbed_project_id"))) return;
                        main.post(() -> {
                            if (epoch != streamEpoch || chat != selected || destroyed) return;
                            if (selected.project.equals(s(project, "id"))) loadPolicy();
                            scheduleListSync(300);
                        });
                        return;
                    }
                    if (type.equals("project_update")) {
                        main.post(() -> {
                            if (epoch != streamEpoch || chat != selected || destroyed) return;
                            if (drawerOpen) scheduleListSync(300);
                        });
                        return; // Named hint has no transcript ID.
                    }
                    if (type.equals("stream_ready")) {
                        main.post(() -> {
                            if (epoch != streamEpoch || session != sessionEpoch || destroyed || !foreground || chat != selected) return;
                            connectionPolicy.ready(); selected.replayComplete = true; updateStreamStatus(); clearTransportNotice();
                            if (selected.catchup != null && selected.catchup.matches(scopeKey())) {
                                selected.catchup.replayed(selected.cursor);
                                renderCatchup();
                            }
                            Submission pending = uncertainSends.get(draftKey); if (pending != null) checkSubmission(pending, false);
                            if (!selected.replayed) { selected.replayed = true; if (inChat) renderMessages(false); }
                            if (replayChanged[0] || selected.tasksFailed || (!refreshing && (!selected.loaded || android.os.SystemClock.elapsedRealtime() - selected.lastRead >= HOT_MS))) readTaskSnapshot(true);
                            if (!selected.permissions.confirmed || !selected.questions.confirmed || android.os.SystemClock.elapsedRealtime() - selected.common.inboxAt >= HOT_MS) readProjectExtras(false);
                            schedulePoll();
                        }); return;
                    }
                    JSONObject event = new JSONObject(data);
                    main.post(() -> {
                        if (epoch != streamEpoch || chat != selected || destroyed) return;
                        selected.event(event);
                        if (s(event, "type").equals("plan_decision")) { PlanCard card = planCards.get(s(event, "task_id")); if (card != null) { card.fetched = ""; renderInbox(); } }
                        if (s(event, "type").equals("mobile_event_omitted") && !selected.mobileGap) {
                            selected.mobileGap = true; updateStreamStatus();
                            showNotice(t("有一条过大的历史事件未展示；后续同步正常。完整记录可在电脑上查看。", "One oversized history event is not shown; newer events still sync. See the computer for the full record."), true);
                        }
                        if (s(event, "type").equals("context_usage")) ingestContext(s(event, "task_id"), ChatState.json(s(event, "payload")));
                        if (inChat && !renderScheduled) { renderScheduled = true; main.postDelayed(renderQueued, 80); }
                        String eventType = s(event, "type");
                        String eventTask = s(event, "task_id"); boolean live = connectionPolicy.state() == ConnectionPolicy.State.LIVE;
                        boolean unknownTask = !eventTask.isEmpty() && !selected.tasks.containsKey(eventTask);
                        if (!live && (eventType.startsWith("task_") || unknownTask)) replayChanged[0] = true;
                        if (eventType.startsWith("question_") || eventType.startsWith("permission_")) {
                            if (live) {
                                readInbox(selected, eventType.startsWith("permission_"), false);
                                if (unknownTask) scheduleSettledRefresh(selected);
                            }
                        }
                        // A settled task changes the round's status and usage: read it now, not on the next idle poll (60 s).
                        else if (live && (ChatState.terminal(eventType.startsWith("task_") ? eventType.substring(5) : "")
                                || unknownTask && (eventType.startsWith("task_") || eventType.equals("run_starting")))) scheduleSettledRefresh(selected);
                        else if (live && eventType.startsWith("task_") && !refreshing && android.os.SystemClock.elapsedRealtime() - lastRefresh >= pollDelay()) readTaskSnapshot(false);
                    });
                }, () -> destroyed || !foreground || epoch != streamEpoch || session != sessionEpoch);
                reconnectStream(epoch, selected, null);
            } catch (Exception error) { reconnectStream(epoch, selected, error); }
        }, "BotsTeam-events"); stream.setDaemon(true); stream.start();
    }
    private void reconnectStream(int epoch, ChatState selected, Exception error) {
        main.post(() -> {
            if (destroyed || epoch != streamEpoch || chat != selected || !foreground || api == null) return;
            streamRunning = false;
            if (error instanceof ApiClient.Failure && (((ApiClient.Failure) error).status == 401 || ((ApiClient.Failure) error).status == 403)) {
                connectionPolicy.fail(); updateStreamStatus(); displayError(error, false); schedulePoll(); return;
            }
            if (error instanceof SseReader.LimitException) { selected.streamLimited = true; connectionPolicy.fail(); showStreamLimit(); schedulePoll(); return; }
            long delay = connectionPolicy.disconnected(); updateStreamStatus(); schedulePoll();
            streamReconnect = () -> { streamReconnect = null; if (epoch == streamEpoch && chat == selected && foreground && !destroyed) startStream(); };
            main.postDelayed(streamReconnect, delay);
        });
    }
    private void showStreamLimit() {
        if (inChat && chatStatus != null) { chatStatus.setText(t("同步已暂停 · 事件过大", "Sync paused · Event too large")); chatStatus.setTextColor(ui.amber); }
        showNotice(t("某条事件超过手机端 1 MiB 限制，实时同步已暂停；历史可能不完整，请在电脑端查看。任务状态和授权仍会轮询更新。", "An event exceeds the mobile 1 MiB limit. Live sync is paused; history may be incomplete. View it on the computer. Task state and approvals still refresh."), true);
    }

    // ---------------------------------------------------------------- Timeline

    /** Puts a transcript child at its position without detaching views that are already in place. */
    private int place(View view, int index) {
        if (timeline.getChildAt(index) != view) { if (view.getParent() != null) ((ViewGroup) view.getParent()).removeView(view); timeline.addView(view, index); }
        return index + 1;
    }
    private void renderCatchup() {
        if (catchupStrip == null || !inChat || chat == null) return;
        ChatCatchup c = chat.catchup;
        catchupStrip.bind(c != null && c.matches(scopeKey()) && !chat.mobileGap && actionsReady()
                && c.update(chat, s(conversation, "id"), botId, direct) ? c : null);
    }
    private void renderMessages(boolean forceBottom) {
        if (!inChat || timeline == null || chat == null) return;
        renderCatchup();
        if (forceBottom) followBottom = true;
        // Keep consuming SSE, task snapshots and inbox updates; only skip the expensive transcript paint.
        if (drawerOpen || drawerMoving) { transcriptDirty = true; return; }
        transcriptDirty = false;
        // A search/notification target outside the loaded turns is being read around: wait for it rather than miss it.
        boolean ready = transcriptReady() && !(shownScope.isEmpty() && refreshing && targetOutsideWindow()), entering = ready && shownScope.isEmpty();
        List<ChatState.Message> messages = ready ? chat.messages(s(conversation, "id"), botId, direct, zh()) : new ArrayList<>();
        if (entering) {
            // First paint of this chat: a search/notification result, else where it was read, else the latest.
            shownScope = scopeKey(); Spot spot = pendingSpot; pendingSpot = null;
            if (!locateTask.isEmpty() && locateScope.equals(shownScope)) {
                Spot found = locate(messages); locateTask = "";
                if (found != null) spot = found;
                else showNotice(t("会话已打开，但未在已加载的历史中找到该条记录。", "Conversation opened, but the result is not in the loaded history."), true);
            }
            if (spot != null && !spot.bottom) { applySpot = spot; followBottom = false; } else followBottom = true;
        }
        boolean bottom = applySpot == null && (forceBottom || followBottom);
        int oldY = messageScroll.getScrollY(), oldHeight = timeline.getHeight();
        Set<String> wanted = new HashSet<>(), lines = new HashSet<>(), gaps = new HashSet<>(); int index = 0; String round = "";
        boolean keep = keepReadingPosition; keepReadingPosition = false;
        // Earlier turns go in above the reader: remember the first visible row and where it was.
        View anchor = null; int anchorTop = 0;
        if (keep) for (int i = 0; i < timeline.getChildCount(); i++) {
            View child = timeline.getChildAt(i);
            if (child != earlierView && child.getBottom() > oldY) { anchor = child; anchorTop = child.getTop(); break; }
        }
        // Bounded history: "N earlier turns · Load earlier" above the first loaded turn.
        if (ready && chat.paged && chat.window.before() > 0) index = place(earlierRow(), index);
        else if (earlierView != null && earlierView.getParent() != null) timeline.removeView(earlierView);
        for (int i = 0; i <= messages.size(); i++) {
            ChatState.Message message = i < messages.size() ? messages.get(i) : null;
            // A user message opens the next round, so the finished round's usage line goes before it.
            if (ui.reading.showUsage && (message == null || message.user && message.steer == null) && !round.isEmpty()) {
                View line = usageLine(round);
                if (line != null) {
                    lines.add(round);
                    index = place(line, index);
                }
            }
            if (message == null) break;
            if (message.user && message.steer == null) {
                round = message.task;
                int[] gap = chat.paged ? chat.window.gapBefore(message.task) : null;
                if (gap != null) { gaps.add(message.task); index = place(gapRow(message.task, gap), index); }
            }
            wanted.add(message.key); MessageRow row = messageRows.get(message.key);
            if (row == null) { row = new MessageRow(message); messageRows.put(message.key, row); }
            row.update(message);
            index = place(row.root, index);
        }
        JSONObject resumable = ready ? continuableRoot() : null;
        if (resumable != null) index = place(recoveryRow(resumable), index);
        else if (recoveryView != null) { timeline.removeView(recoveryView); recoveryView = null; recoveryStamp = ""; }
        for (String key : new ArrayList<>(messageRows.keySet())) if (!wanted.contains(key)) { timeline.removeView(messageRows.remove(key).root); }
        for (String key : new ArrayList<>(gapViews.keySet())) if (!gaps.contains(key)) { View gone = gapViews.remove(key); if (gone.getParent() != null) ((ViewGroup) gone.getParent()).removeView(gone); }
        for (String key : new ArrayList<>(usageLines.keySet())) if (!lines.contains(key)) { View gone = usageLines.remove(key); if (gone.getParent() != null) ((ViewGroup) gone.getParent()).removeView(gone); }
        View placeholder = timeline.findViewWithTag("empty");
        // Before the first snapshot an empty list means "not loaded", not "no messages": showing the
        // welcome there flashes it on every conversation entry.
        if (messages.isEmpty() && placeholder == null && ready) timeline.addView(emptyChat());
        else if ((!messages.isEmpty() || !ready) && placeholder != null) timeline.removeView(placeholder);
        TextView waiting = timeline.findViewWithTag("waiting-for-history");
        if (ready && waiting != null) timeline.removeView(waiting);
        else if (!ready && (chat.tasksFailed || System.currentTimeMillis() - entryAt >= 1200)) {
            if (waiting == null) { waiting = ui.text("", 14, ui.muted); waiting.setTag("waiting-for-history"); waiting.setGravity(Gravity.CENTER); timeline.addView(waiting); }
            waiting.setText(chat.tasksFailed ? t("未能读取聊天记录 · 点按重试", "Couldn’t load chat history · Tap to retry") : t("正在同步聊天记录…", "Loading chat history…"));
            waiting.setOnClickListener(chat.tasksFailed ? v -> refreshScope(true) : null);
        }
        if (applySpot != null) newMessages.setVisibility(View.VISIBLE);
        else if (anchor != null && anchor.getParent() == timeline) {
            // After layout, before the frame is drawn: the row the reader saw stays exactly where it was.
            View pinned = anchor; int before = anchorTop; ScrollView scroll = messageScroll;
            scroll.getViewTreeObserver().addOnPreDrawListener(new android.view.ViewTreeObserver.OnPreDrawListener() {
                @Override public boolean onPreDraw() {
                    scroll.getViewTreeObserver().removeOnPreDrawListener(this);
                    if (pinned.getParent() == timeline) scroll.scrollTo(0, oldY + pinned.getTop() - before);
                    return true;
                }
            });
        }
        else if (bottom) { if (!touchingTranscript) pinBottom(); newMessages.setVisibility(View.GONE); }
        else messageScroll.post(() -> {
            if (!inChat || timeline == null) return;
            messageScroll.scrollTo(0, oldY); if (timeline.getHeight() > oldHeight + ui.dp(8)) newMessages.setVisibility(View.VISIBLE);
        });
        updateComposer();
    }
    private boolean keepReadingPosition;
    private TextView earlierView;
    private final Map<String, TextView> gapViews = new HashMap<>();
    private TextView historyPill(TextView view) {
        if (view == null) {
            view = ui.text("", 12.5f, ui.muted); view.setGravity(Gravity.CENTER); view.setPadding(ui.dp(14), ui.dp(7), ui.dp(14), ui.dp(7));
            ui.press(view, ui.dark ? ui.cardSubtle : ui.hover, 18);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, -2); params.gravity = Gravity.CENTER_HORIZONTAL; params.setMargins(0, ui.dp(6), 0, ui.dp(10));
            view.setLayoutParams(params);
        }
        return view;
    }
    private String historyState(String idle) {
        String state = chat.window.earlier;
        return "loading".equals(state) ? t("正在加载…", "Loading…") : "error".equals(state) ? t("加载失败 · 点按重试", "Couldn’t load · Tap to retry") : idle;
    }
    private View earlierRow() {
        TextView view = earlierView = historyPill(earlierView);
        view.setText(historyState(getResources().getQuantityString(R.plurals.earlier_turns, chat.window.before(), chat.window.before())));
        view.setEnabled(!"loading".equals(chat.window.earlier)); view.setAlpha(view.isEnabled() ? 1f : .6f);
        view.setOnClickListener(v -> { NativeHaptics.tick(v); if (chat != null) loadTurns(TaskPage.BEFORE, chat.window.firstRoot()); });
        return view;
    }
    private View gapRow(String rootId, int[] gap) {
        TextView view = historyPill(gapViews.get(rootId)); gapViews.put(rootId, view);
        view.setText(historyState(getResources().getQuantityString(R.plurals.gap_turns, gap[0], gap[0])));
        view.setEnabled(!"loading".equals(chat.window.earlier)); view.setAlpha(view.isEnabled() ? 1f : .6f);
        int previous = gap[1];
        view.setOnClickListener(v -> { NativeHaptics.tick(v); if (chat != null) loadTurns(TaskPage.AFTER, chat.window.rootAt(previous)); });
        return view;
    }
    private View emptyChat() {
        LinearLayout welcome = ui.column(20); welcome.setTag("empty"); welcome.setGravity(Gravity.CENTER); ui.gap(welcome, 48);
        if (direct) welcome.addView(avatar(botId, 56));
        else {
            LinearLayout lineup = ui.row(); lineup.setGravity(Gravity.CENTER);
            for (int i = 0; i < bots.length() && lineup.getChildCount() < 5; i++) { JSONObject bot = bots.optJSONObject(i); if (!available(bot)) continue; BotAvatar view = avatar(s(bot, "id"), 34); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(ui.dp(34), ui.dp(34)); p.setMargins(ui.dp(2), 0, ui.dp(2), 0); lineup.addView(view, p); }
            welcome.addView(lineup);
        }
        ui.gap(welcome, 18);
        TextView title = ui.strong(direct ? name(botId) : t("从一个想法开始", "Start with an idea"), 20); title.setGravity(Gravity.CENTER); welcome.addView(title); ui.gap(welcome, 8);
        TextView hint = ui.text(direct ? t("直接与 Bot 对话，需要项目工具时再添加目录。", "Chat with a Bot. Attach a folder when you need project tools.") : t("描述目标，团队会在电脑上协作完成。", "Describe your goal. Your team works on the computer."), 14, ui.muted);
        hint.setGravity(Gravity.CENTER); welcome.addView(hint);
        return welcome;
    }
    private String clock(String iso) { return clock(iso, false); }
    private String clock(String iso, boolean seconds) {
        if (iso == null || iso.isEmpty()) return "";
        try {
            ZonedDateTime time = OffsetDateTime.parse(iso).atZoneSameInstant(ZoneId.systemDefault());
            return time.format(DateTimeFormatter.ofPattern((time.toLocalDate().equals(LocalDate.now()) ? "HH:mm" : "MM-dd HH:mm") + (seconds ? ":ss" : ""), getResources().getConfiguration().getLocales().get(0)));
        } catch (Exception ignored) { return ""; }
    }
    /**
     * One transcript entry. User text is a right-aligned grey bubble; Bot speech is plain full-width
     * text. The footer owns one status/details action, never an inline row per tool call.
     */
    private final class MessageRow {
        final LinearLayout root;
        final boolean user;
        LinearLayout body, footer, content, identity, attachments; FrameLayout clip; View fade; TextView author, time, state, userText, expand, sshAction; BotAvatar face;
        TextView steerReceipt, steerRestore, runNotice, execution;
        boolean steerExpanded;
        ImageView copyButton;
        LinearLayout artifactActions;
        ChatState.Message message;
        String previous = "\u0000", previousEmployee = ""; boolean previousSettled;
        MessageRow(ChatState.Message value) {
            user = value.user;
            root = ui.column(0); root.setLayoutParams(new LinearLayout.LayoutParams(-1, -2));
            if (user) buildUser(value); else buildBot(value);
            message = value;
        }
        private void buildUser(ChatState.Message value) {
            root.setPadding(0, ui.dp(8), 0, ui.dp(16));
            userText = ui.text("", ui.reading.chat(16), ui.ink); userText.setTextIsSelectable(true); userText.setLineSpacing(0, 1.42f);
            userText.setPadding(ui.dp(16), ui.dp(11), ui.dp(16), ui.dp(11)); userText.setBackground(ui.shape(ui.userBubble, 22));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, -2); params.gravity = Gravity.END; params.leftMargin = ui.dp(52);
            userText.setOnLongClickListener(view -> { copy(message.text); return true; });
            root.addView(userText, params);
            attachments = ui.column(0); attachments.setGravity(Gravity.END); attachments.setVisibility(View.GONE);
            LinearLayout.LayoutParams attachParams = new LinearLayout.LayoutParams(-2, -2); attachParams.gravity = Gravity.END; attachParams.leftMargin = ui.dp(40);
            root.addView(attachments, attachParams);
            time = ui.single("", 11, ui.dim); time.setVisibility(View.GONE); root.addView(time);
            if (value.steer != null) {
                steerReceipt = ui.text("", 12, ui.dim); steerReceipt.setPadding(ui.dp(28), ui.dp(5), 0, 0);
                steerReceipt.setGravity(Gravity.END | Gravity.CENTER_VERTICAL); steerReceipt.setLineSpacing(ui.dp(3), 1);
                steerReceipt.setOnClickListener(v -> {
                    if (message == null || message.steer == null || message.steer.recipients.isEmpty()) return;
                    steerExpanded = !steerExpanded; update(message);
                });
                root.addView(steerReceipt);
                steerRestore = ui.button(t("恢复到草稿", "Restore to draft"), NativeUi.Kind.GHOST, () -> {
                    if (message == null || message.steer == null || !message.steer.failed() || chat == null || composer == null
                            || !chat.belongs(chat.tasks.get(message.task), s(conversation, "id"), botId, direct)) return;
                    if (composer.length() > 0) { showNotice(t("请先清空输入框，现有草稿不会被覆盖。", "Clear the input first. Your existing draft was kept."), true); return; }
                    composer.setText(message.text); composer.requestFocus();
                    showNotice(t("已恢复；送达未确认，请核对后再发送。", "Restored; delivery was unconfirmed. Review before sending."), false);
                });
                LinearLayout.LayoutParams restoreParams = new LinearLayout.LayoutParams(-2, -2); restoreParams.gravity = Gravity.END; root.addView(steerRestore, restoreParams);
            }
        }
        private void buildBot(ChatState.Message value) {
            root.setPadding(0, ui.dp(2), 0, ui.dp(14));
            content = ui.column(0);
            identity = ui.row(); identity.setPadding(0, 0, 0, ui.dp(6));
            face = avatar(value.employee, 22); identity.addView(face);
            author = ui.single("", 14, ui.ink); author.setTypeface(NativeUi.medium()); author.setPadding(ui.dp(8), 0, ui.dp(8), 0);
            identity.addView(author, new LinearLayout.LayoutParams(-2, -2));
            state = ui.single("", 12.5f, ui.dim); identity.addView(state, new LinearLayout.LayoutParams(0, -2, 1));
            time = ui.single("", 11.5f, ui.dim); identity.addView(time);
            // Direct chat with one Bot needs no identity line; team speech keeps who said it.
            identity.setVisibility(direct ? View.GONE : View.VISIBLE);
            content.addView(identity);
            clip = new FrameLayout(MainActivity.this);
            body = ui.column(0);
            clip.addView(body, new FrameLayout.LayoutParams(-1, -2));
            fade = new View(MainActivity.this);
            fade.setBackground(new GradientDrawable(GradientDrawable.Orientation.TOP_BOTTOM, new int[]{NativeUi.alpha(ui.canvas, 0f), ui.canvas}));
            fade.setVisibility(View.GONE); clip.addView(fade, new FrameLayout.LayoutParams(-1, ui.dp(72), Gravity.BOTTOM));
            content.addView(clip, new LinearLayout.LayoutParams(-1, -2));
            expand = ui.single(t("展开全文", "Show full reply"), 13.5f, ui.accent); expand.setPadding(0, ui.dp(6), ui.dp(12), ui.dp(4)); expand.setVisibility(View.GONE);
            expand.setOnClickListener(view -> {
                if (message.conclusion == null) { if (!expandedMembers.remove(message.key)) expandedMembers.add(message.key); applyClamp(); return; }
                String full = message.key + ":full";
                if (!expandedMembers.remove(full)) expandedMembers.add(full);
                update(message);
            }); content.addView(expand);
            artifactActions = ui.column(0); content.addView(artifactActions);
            // Outside the clamped reply and the hidden direct-chat identity: diagnostics must wrap and stay visible.
            runNotice = ui.text("", 14.5f, ui.dim); runNotice.setPadding(0, ui.dp(6), 0, ui.dp(4));
            runNotice.setVisibility(View.GONE); content.addView(runNotice, new LinearLayout.LayoutParams(-1, -2));
            footer = ui.row(); footer.setPadding(0, ui.dp(2), 0, 0);
            copyButton = ui.iconButton("copy", t("复制消息", "Copy message"), () -> { if (message != null) copy(message.text); });
            copyButton.setImageDrawable(ui.icon("copy", ui.dim));
            copyButton.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(36), ui.dp(34))); copyButton.setPadding(ui.dp(9), ui.dp(8), ui.dp(9), ui.dp(8)); footer.addView(copyButton);
            execution = ui.single("", 12.5f, ui.dim); execution.setGravity(Gravity.CENTER_VERTICAL);
            execution.setPadding(ui.dp(4), 0, ui.dp(6), 0); execution.setCompoundDrawablePadding(ui.dp(3));
            ui.press(execution, 0, 10); ui.setEndIcon(execution, "chevron_right", ui.dim, 12);
            execution.setOnClickListener(v -> { if (message.run != null) activityDetails(message.run.key); });
            footer.addView(execution, new LinearLayout.LayoutParams(-2, ui.dp(36)));
            content.addView(footer);
            // Desktop parity: reconnect, then continue the stopped root through the revision-fenced retry.
            sshAction = ui.button(t("重新连接 SSH · 继续", "Reconnect SSH · Continue"), NativeUi.Kind.SUBTLE, () -> {
                ChatState selected = chat; String rootId = selected == null || message == null ? "" : selected.root(message.task);
                reconnectSsh(() -> {
                    if (chat != selected || !inChat) return;
                    JSONObject rootTask = selected.tasks.get(rootId), control = rootTask == null ? null : rootTask.optJSONObject("control");
                    if (rootTask != null && rootTask == latestRoot() && ChatState.terminal(s(rootTask, "status")) && s(control, "replacement_task_id").isEmpty() && !loopChat()) continueRoot(rootTask, "", "");
                    else showNotice(t("SSH 已重新连接。", "SSH reconnected."), false);
                });
            });
            sshAction.setTextSize(13); sshAction.setMinHeight(ui.dp(36)); sshAction.setPadding(ui.dp(14), 0, ui.dp(14), 0); sshAction.setVisibility(View.GONE);
            LinearLayout.LayoutParams sshParams = new LinearLayout.LayoutParams(-2, ui.dp(36)); sshParams.topMargin = ui.dp(4); content.addView(sshAction, sshParams);
            root.addView(content, new LinearLayout.LayoutParams(-1, -2));
        }
        void update(ChatState.Message value) {
            message = value;
            if (user) {
                time.setText(clock(value.time));
                if (!value.text.equals(previous)) { userText.setText(value.text); previous = value.text; }
                userText.setContentDescription(t("你：", "You: ") + value.text + (clock(value.time).isEmpty() ? "" : " · " + clock(value.time)));
                if (value.steer == null && chat != null) bindUserAttachments(attachments, chat.tasks.get(value.task));
                if (value.steer != null && steerReceipt != null) {
                    // Each line keeps its own colour: a delivered copy must not look like a failure
                    // just because another recipient is unconfirmed.
                    SpannableStringBuilder receipt = new SpannableStringBuilder();
                    appendSteerLine(receipt, getString(R.string.steer_label), value.steer.status);
                    SteerViews.bind(steerReceipt, ui, zh(), chat, value.steer, receipt, steerExpanded,
                            id -> find(bots, id) == null ? t("成员", "Member") : name(id), MainActivity.this::appendSteerLine);
                    steerRestore.setVisibility(value.steer.failed() ? View.VISIBLE : View.GONE);
                }
                return;
            }
            if (!value.employee.equals(previousEmployee)) { face.setRole(role(value.employee)); previousEmployee = value.employee; }
            author.setText(name(value.employee));
            boolean live = !value.historical && !ChatState.terminal(value.status);
            String taskPhase = value.run != null && !value.run.phase.isEmpty() ? value.run.phase : s(chat == null ? null : chat.tasks.get(value.task), "phase");
            String phase = live && !taskPhase.isEmpty() ? phaseLabel(taskPhase, value.status) : "";
            state.setText(value.historical ? "" : live ? (phase.isEmpty() ? statusLabel(value.status) : phase) : value.status.equals("completed") ? "" : statusLabel(value.status));
            if (!value.historical && value.run != null && !value.run.persistRound.isEmpty()) {
                state.setText("∞ Persist " + value.run.persistRound + (state.length() == 0 ? "" : " · " + state.getText()));
            }
            state.setTextColor(value.status.equals("failed") ? ui.rose : ui.dim);
            time.setText(clock(value.time));
            identity.setContentDescription(name(value.employee) + (state.getText().length() > 0 ? " · " + state.getText() : "") + (time.getText().length() > 0 ? " · " + time.getText() : ""));
            String notice = value.notice(zh());
            if (!TextUtils.equals(runNotice.getText(), notice)) runNotice.setText(notice);
            runNotice.setVisibility(notice.isEmpty() ? View.GONE : View.VISIBLE);
            runNotice.setTextColor(value.status.equals("failed") ? ui.rose : ui.dim);
            List<String> blocks = speechBlocks(value);
            String signature = signature(value, blocks) + (value.conclusion == null ? "" : "|delivery:" + value.text.equals(value.conclusion));
            String workspace = workRoot(project), projectId = s(project, "id");
            signature += "|outputs:" + projectId + ':' + workspace + ':' + (!live ? value.text.hashCode() : 0);
            if (!signature.equals(previous)) {
                body.removeAllViews();
                for (String block : blocks) {
                    LinearLayout text = MessageText.render(ui, block, ui.reading.chat(16.5f), ui.ink, MainActivity.this::openLink);
                    LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(2); body.addView(text, params);
                }
                artifactActions.removeAllViews();
                if (!live) for (String path : ReplyArtifacts.paths(value.text, workspace)) {
                    String action = t("下载到手机", "Download to phone");
                    LinearLayout output = ui.sheetRow(ui.glyph("download", ui.accent, 20), MobileFeatures.fileName(path), action + " · " + path, false, () -> {
                        if (projectId.equals(s(project, "id")) && workspace.equals(workRoot(project))) startDownload(projectId, path);
                    });
                    output.setContentDescription(action + ": " + path); artifactActions.addView(output);
                }
                previous = signature; previousSettled = !live;
                applyClamp();
            } else if (previousSettled != !live) { previousSettled = !live; applyClamp(); }
            body.setVisibility(blocks.isEmpty() ? View.GONE : View.VISIBLE);
            updateFooter(live, phase, notice.isEmpty());
            boolean offline = !value.historical && value.status.equals("failed") && sshProject() && sshLink() != SshState.Link.CONNECTED && (SshState.offlineSummary(value.text)
                    || (value.run != null && SshState.offlineSummary(value.run.summary)) || SshState.offlineSummary(s(chat == null ? null : chat.tasks.get(value.task), "result_summary")));
            sshAction.setVisibility(offline ? View.VISIBLE : View.GONE);
            if (offline) { sshAction.setText(sshBusy ? t("正在重新连接…", "Reconnecting…") : t("重新连接 SSH · 继续", "Reconnect SSH · Continue")); lock(sshAction, sshBusy); }
        }
        /** Tool events update this control in place without rebuilding the Markdown body. */
        private void updateFooter(boolean live, String phase, boolean noNotice) {
            ChatState.Run run = message.run;
            boolean copyable = !live && !message.text.isEmpty();
            boolean details = !message.historical && run != null && (run.thinkingChars > 0 || !run.tools.isEmpty());
            String label = details ? t("执行详情", "Details") : "";
            if (live && noNotice && (run != null || direct)) {
                ChatState.Segment tail = run == null || run.segments.isEmpty() ? null : run.segments.get(run.segments.size() - 1);
                if (run != null && run.thinkingNow(tail)) label = t("思考中…", "Thinking…");
                else if (message.text.isEmpty() || tail != null && tail.kind == ChatState.Kind.TOOLS) {
                    if (!phase.isEmpty()) label = phase;
                    else if (message.status.equals("pending")) label = t("等待执行", "Queued");
                    else label = t("正在处理…", "Working…");
                }
            }
            if (!label.contentEquals(execution.getText())) execution.setText(label);
            if (execution.isClickable() != details) {
                execution.setClickable(details); execution.setFocusable(details);
                if (details) ui.setEndIcon(execution, "chevron_right", ui.dim, 12);
                else execution.setCompoundDrawablesRelative(null, null, null, null);
            }
            execution.setContentDescription(details && live ? label + t("，查看执行详情", ", view execution details") : label);
            copyButton.setVisibility(copyable ? View.VISIBLE : View.GONE);
            execution.setVisibility(label.isEmpty() ? View.GONE : View.VISIBLE);
            footer.setVisibility(copyable || !label.isEmpty() ? View.VISIBLE : View.GONE);
        }
        /**
         * Long replies keep a bounded height with a fade and an explicit expand, like desktop: member
         * replies always, the main Bot's only once settled (a streaming answer is never folded).
         */
        void applyClamp() {
            if (message == null || message.user) return;
            if (message.member && message.conclusion != null) {
                ViewGroup.LayoutParams params = clip.getLayoutParams();
                if (params.height != -2) { params.height = -2; clip.setLayoutParams(params); }
                fade.setVisibility(View.GONE);
                expand.setText(expandedMembers.contains(message.key + ":full") ? t("只看结论", "Show conclusion") : t("展开全文", "Show full reply"));
                expand.setVisibility(message.conclusion.equals(message.text) ? View.GONE : View.VISIBLE);
                return;
            }
            boolean member = message.member, settled = message.historical || ChatState.terminal(message.status);
            if (!ui.reading.foldLong || !settled) {
                ViewGroup.LayoutParams params = clip.getLayoutParams();
                if (params.height != -2) { params.height = -2; clip.setLayoutParams(params); }
                fade.setVisibility(View.GONE); expand.setVisibility(View.GONE); return;
            }
            int limit = ui.dp(member ? 456 : 560), shown = ui.dp(member ? 360 : 420);
            clip.post(() -> {
                if (message.member && message.conclusion != null) return; // A stream update may have settled before layout.
                body.measure(View.MeasureSpec.makeMeasureSpec(Math.max(1, clip.getWidth()), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                boolean tall = body.getMeasuredHeight() > limit, open = expandedMembers.contains(message.key), clamp = tall && !open;
                ViewGroup.LayoutParams params = clip.getLayoutParams(); int height = clamp ? shown : -2;
                if (params.height != height) { params.height = height; clip.setLayoutParams(params); }
                fade.setVisibility(clamp ? View.VISIBLE : View.GONE); expand.setVisibility(tall ? View.VISIBLE : View.GONE);
                expand.setText(open ? t("收起", "Collapse") : t("展开全文", "Show full reply"));
            });
        }
    }
    private void appendSteerLine(SpannableStringBuilder out, String who, String status) {
        int start = out.length(); out.append(who).append(" · ").append(steerLabel(status));
        int color = status.equals("failed") ? ui.rose : status.equals("delivered") ? ui.emerald : ui.dim;
        out.setSpan(new ForegroundColorSpan(color), start, out.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }
    private String steerLabel(String status) {
        return status.equals("delivered") ? t("已送达 Bot 上下文", "Delivered to Bot context") : status.equals("failed")
                ? t("送达未确认 · 不会自动重发", "Delivery unconfirmed · not automatically resent") : t("已排队 · 尚未送达", "Queued · not yet delivered");
    }
    private List<String> speechBlocks(ChatState.Message value) {
        List<String> blocks = new ArrayList<>();
        if (value.parts != null) {
            for (ChatState.Message part : value.parts) if (!part.text.trim().isEmpty()) blocks.add(part.text);
        } else {
            String speech = value.conclusion != null && !expandedMembers.contains(value.key + ":full") ? value.conclusion : value.text;
            if (!speech.trim().isEmpty()) blocks.add(speech);
        }
        return blocks;
    }
    private String signature(ChatState.Message value, List<String> blocks) {
        StringBuilder out = new StringBuilder(value.status).append('|').append(zh());
        for (String block : blocks) out.append("|t").append(block.length()).append(':').append(block.hashCode());
        return out.toString();
    }
    private ActivitySummary summarize(ChatState.Run run) {
        List<ActivitySummary.Tool> tools = new ArrayList<>();
        for (JSONObject tool : run.tools.values()) {
            if (tool == null) continue;
            JSONObject args = tool.optJSONObject("args"), changes = tool.optJSONObject("changes");
            tools.add(new ActivitySummary.Tool(s(tool, "toolName"), s(args, "path"), s(tool, "type").equals("tool_execution_start"), tool.optBoolean("isError"),
                    changes != null && changes.has("added") ? changes.optLong("added") : -1, changes != null && changes.has("removed") ? changes.optLong("removed") : -1));
        }
        return ActivitySummary.of(tools);
    }
    /** Aggregate the whole run only when its detail sheet is open. */
    private View activitySummary(ChatState.Run run) {
        ActivitySummary summary = summarize(run);
        LinearLayout row = ui.row(); row.setPadding(ui.dp(2), ui.dp(7), ui.dp(6), ui.dp(7)); row.setMinimumHeight(ui.dp(38));
        row.addView(ui.glyph("list", ui.dim, 17));
        String text = summary.text(zh()); if (text.isEmpty()) text = t("工具活动", "Tool activity");
        TextView label = ui.text(text, 14.5f, ui.dim); label.setMaxLines(2); label.setEllipsize(TextUtils.TruncateAt.END); label.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        row.addView(label, new LinearLayout.LayoutParams(-2, -2, 1));
        StringBuilder spoken = new StringBuilder(text);
        if (summary.running > 0) { View dot = ui.dot(ui.running, 7, false); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(ui.dp(7), ui.dp(7)); p.rightMargin = ui.dp(8); row.addView(dot, p); spoken.append(t("，执行中", ", running")); }
        if (summary.failed > 0) { TextView failed = ui.single("!" + summary.failed, 12, ui.rose); failed.setPadding(0, 0, ui.dp(6), 0); row.addView(failed); spoken.append(t("，失败 ", ", failed ")).append(summary.failed); }
        if (summary.lines) {
            row.addView(ui.countChip("+" + summary.added, ui.emerald));
            TextView removed = ui.countChip("−" + summary.removed, ui.rose); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-2, -2); p.leftMargin = ui.dp(4); row.addView(removed, p);
            spoken.append(t("，新增 ", ", added ")).append(summary.added).append(t(" 行，删除 ", " lines, removed ")).append(summary.removed).append(t(" 行", " lines"));
        }
        row.setContentDescription(spoken);
        return row;
    }

    // ---------------------------------------------------------------- Background tasks sheet

    private Dialog tasksSheet;
    private LinearLayout tasksBody;
    /** Per-round detail (GET /api/tasks/{root}/usage), valid only for the round state in usageStamp. */
    private final Map<String, JSONObject> usage = new HashMap<>();
    private final Map<String, String> usageStamp = new HashMap<>();
    private final Map<String, Long> usageAt = new HashMap<>();
    private final Map<String, Integer> usageTries = new HashMap<>();
    private final Set<String> usageLoading = new HashSet<>();
    /** Rounds with a deferred look-again pending, so a paused read is followed up exactly once. */
    private final Set<String> usageWaiting = new HashSet<>();
    private final Map<String, Boolean> stageOpen = new HashMap<>();
    /** Explicit choices override the newest card's default-open usage section. */
    private final Map<String, Boolean> usageOpen = new HashMap<>();
    /** Conversation totals of totalsScope for the round state totalsStamp; null until read or when unsupported. */
    private UsageModel.Conversation totals;
    /** Settled totals per chat for this app session, so a revisit shows its usage lines at once. */
    private final LinkedHashMap<String, Object[]> totalsCache = new LinkedHashMap<String, Object[]>(16, .75f, true) {
        @Override protected boolean removeEldestEntry(Map.Entry<String, Object[]> eldest) { return size() > 32; }
    };
    private ApiClient totalsClient;
    private String totalsScope = "", totalsStamp = "", totalsLoading = "", tasksSignature = "", focusRound = "";
    private int totalsAttempts, usageVersion, tasksLimit = 12;
    private boolean totalsUnsupported, clockScheduled;
    private Runnable totalsRetry;
    /** In-place updaters of running durations, so a live sheet is never rebuilt just to move a clock. */
    private final List<Runnable> liveClocks = new ArrayList<>();
    private final List<Runnable> progressRows = new ArrayList<>();
    private long shownProgressVersion;
    private final Map<String, TextView> usageLines = new HashMap<>();
    private final Runnable tasksClock = new Runnable() {
        @Override public void run() {
            clockScheduled = false;
            if (tasksSheet == null || destroyed || !foreground) return;
            for (Runnable clock : liveClocks) clock.run();
            scheduleClock();
        }
    };
    private void scheduleClock() {
        if (clockScheduled || tasksSheet == null || liveClocks.isEmpty() || destroyed || !foreground) return;
        clockScheduled = true; main.postDelayed(tasksClock, 1000);
    }
    private void backgroundTasks() { backgroundTasks(""); }
    /** A non-empty round opens the sheet at that round with its per-Bot usage expanded. */
    private void backgroundTasks(String round) {
        if (chat == null || !inChat) return;
        closeTasks();
        focusRound = round; if (!round.isEmpty()) usageOpen.put(round, true);
        tasksLimit = 12; tasksSignature = "";
        LinearLayout body = ui.column(0); body.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(24));
        Dialog sheet = ui.sheet(t("后台任务", "Background tasks"), body, true);
        // Dismissal is delivered later: it must not forget a sheet that was opened in the meantime.
        sheet.setOnDismissListener(dialog -> { if (tasksSheet == sheet) forgetTasks(); });
        tasksSheet = sheet; tasksBody = body;
        syncTotals(); fillTasks(); sheet.show();
    }
    private void forgetTasks() { tasksSheet = null; tasksBody = null; liveClocks.clear(); progressRows.clear(); main.removeCallbacks(tasksClock); clockScheduled = false; }
    private void closeTasks() { if (tasksSheet != null) { Dialog sheet = tasksSheet; forgetTasks(); sheet.dismiss(); } }
    private void refreshTasks() { if (tasksSheet != null && tasksBody != null && chat != null && inChat) fillTasks(); }
    private static long epoch(String iso) {
        try { return OffsetDateTime.parse(iso).toEpochSecond(); } catch (Exception ignored) { return -1; }
    }
    /** Real elapsed time: created → last update when finished, created → now while running; else blank. */
    private String elapsed(JSONObject task, boolean untilNow) {
        long start = epoch(s(task, "created_at")), end = untilNow ? System.currentTimeMillis() / 1000 : epoch(s(task, "updated_at"));
        return start < 0 || end < start ? "" : Formats.duration(end - start, zh());
    }
    /**
     * A step's time is its Bot's own Runs, from the real start (not the wait for earlier steps,
     * the chat or a run slot) to settle; the live Run ticks. Without any Run events, the task span.
     */
    private String runTime(JSONObject task, boolean live) {
        if (chat == null) return elapsed(task, live);
        String id = s(task, "id"); long total = 0; boolean any = false, timed = false;
        List<ChatState.Run> runs = new ArrayList<>();
        for (ChatState.Run run : chat.runs.values()) if (run.task.equals(id)) runs.add(run);
        runs.sort((x, y) -> Long.compare(x.firstId, y.firstId));
        for (int i = 0; i < runs.size(); i++) {
            ChatState.Run run = runs.get(i); any = true;
            long from = epoch(run.started);
            if (from < 0) continue;
            String endTime = run.settledTime.isEmpty() ? run.lastTime : run.settledTime;
            long to = live && i == runs.size() - 1 && run.settledOrder == 0 ? System.currentTimeMillis() / 1000 : epoch(endTime);
            if (to >= from) { total += to - from; timed = true; }
        }
        if (!any) return elapsed(task, live);
        return timed ? Formats.duration(total, zh()) : "";
    }
    private void fillTasks() {
        LinearLayout body = tasksBody;
        List<JSONObject> roots = scopeRoots();
        Map<String, List<JSONObject>> members = new HashMap<>();
        for (JSONObject task : chat.tasks.values()) {
            String id = s(task, "id"), owner = chat.root(id);
            if (!owner.equals(id)) members.computeIfAbsent(owner, key -> new ArrayList<>()).add(task);
        }
        Set<String> liveRoots = new HashSet<>();
        for (JSONObject root : roots) if (liveRound(root, members.get(s(root, "id")))) liveRoots.add(s(root, "id"));
        roots.sort((a, b) -> {
            boolean la = liveRoots.contains(s(a, "id")), lb = liveRoots.contains(s(b, "id"));
            if (la != lb) return la ? -1 : 1;
            return s(b, "created_at").compareTo(s(a, "created_at"));
        });
        int focus = -1;
        if (!focusRound.isEmpty()) for (int i = 0; i < roots.size(); i++) if (s(roots.get(i), "id").equals(focusRound)) focus = i;
        if (focus >= tasksLimit) tasksLimit = focus + 1;
        int shown = Math.min(roots.size(), tasksLimit), planned = 0;
        for (List<JSONObject> list : chat.plans.values()) planned += list.size();
        // Rebuild only when something visible changed. Streaming text re-renders the chat many times a
        // second, and replacing these rows under a finger drops the tap; running times tick in place.
        StringBuilder stamp = new StringBuilder().append(usageVersion).append('|').append(stageOpen).append('|').append(usageOpen).append('|')
                .append(actionsReady()).append('|').append(pendingActions).append('|').append(roots.size()).append('/').append(shown).append('|').append(planned);
        for (int i = 0; i < shown; i++) {
            JSONObject root = roots.get(i); String id = s(root, "id");
            stamp.append('\n').append(id).append(':').append(s(root, "status")).append(':').append(s(root, "updated_at")).append(':').append(s(root, "run_id")).append(':').append(s(root, "phase")).append(':').append(liveRoots.contains(id));
            List<JSONObject> list = members.get(id);
            if (list != null) for (JSONObject member : list) stamp.append(',').append(s(member, "id")).append(':').append(s(member, "status")).append(':').append(s(member, "updated_at")).append(':').append(s(member, "run_id"));
        }
        if (stamp.toString().equals(tasksSignature) && body.getChildCount() > 0) {
            if (shownProgressVersion != chat.progressVersion) {
                shownProgressVersion = chat.progressVersion;
                for (Runnable update : progressRows) update.run();
            }
            scheduleClock(); return;
        }
        tasksSignature = stamp.toString(); body.removeAllViews(); liveClocks.clear(); progressRows.clear();
        shownProgressVersion = chat.progressVersion;
        if (roots.isEmpty()) {
            TextView none = ui.text(t("这个会话还没有任务。", "No tasks in this conversation yet."), 14.5f, ui.dim); none.setGravity(Gravity.CENTER);
            none.setPadding(0, ui.dp(32), 0, ui.dp(32)); body.addView(none, new LinearLayout.LayoutParams(-1, -2)); return;
        }
        View summary = totalsCard(); if (summary != null) body.addView(summary);
        // The server stops a conversation, not an individual round. Offer this once, outside the cards.
        if (!liveRoots.isEmpty()) {
            TextView stop = ui.button(t("停止此会话的全部任务", "Stop all work in this chat"), NativeUi.Kind.DANGER, this::requestChatStop);
            ui.setStartIcon(stop, "stop", ui.rose, 14); stop.setCompoundDrawablePadding(ui.dp(6));
            stop.setEnabled(actionsReady() && !pendingActions.contains("stop")); stop.setAlpha(stop.isEnabled() ? 1f : .5f);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(48)); params.bottomMargin = ui.dp(12);
            body.addView(stop, params);
        }
        View target = null;
        for (int i = 0; i < shown; i++) {
            String id = s(roots.get(i), "id");
            View card = taskCard(roots.get(i), members.getOrDefault(id, new ArrayList<>()), liveRoots.contains(id), i == 0);
            if (i == focus) target = card;
            body.addView(card);
        }
        if (roots.size() > shown) {
            int more = roots.size() - shown;
            TextView older = ui.button(t("显示更早的 " + more + " 轮", "Show " + more + " earlier round" + (more == 1 ? "" : "s")), NativeUi.Kind.SUBTLE, () -> { tasksLimit += 12; refreshTasks(); });
            LinearLayout.LayoutParams olderParams = new LinearLayout.LayoutParams(-1, -2); olderParams.bottomMargin = ui.dp(12); body.addView(older, olderParams);
        }
        TextView note = ui.text(t("Token 是整轮所有模型请求的合计，结算后显示。缓存率 = 缓存读 ÷（输入 + 缓存读 + 缓存写）。~ 表示不完整；没有记录的数值不显示。",
                "Tokens are the total of every model request in a round, shown once it settles. Cache = cache read ÷ (input + cache read + cache write). ~ is incomplete; figures without records are not shown."), 12, ui.dim);
        note.setLineSpacing(0, 1.4f); note.setPadding(ui.dp(6), ui.dp(4), ui.dp(6), 0); body.addView(note);
        scheduleClock();
        if (target != null) {
            focusRound = "";
            target.addOnLayoutChangeListener(new View.OnLayoutChangeListener() {
                @Override public void onLayoutChange(View view, int left, int top, int right, int bottom, int oldLeft, int oldTop, int oldRight, int oldBottom) {
                    view.removeOnLayoutChangeListener(this);
                    View header = view.findViewWithTag("bot-usage");
                    if (tasksBody == body && body.getParent() instanceof ScrollView) ((ScrollView) body.getParent()).scrollTo(0, Math.max(0, top + (header == null ? 0 : header.getTop()) - ui.dp(6)));
                }
            });
        }
    }
    /** Root rounds of this chat, in the order the computer listed them. */
    private List<JSONObject> scopeRoots() {
        List<JSONObject> roots = new ArrayList<>();
        if (chat != null) for (JSONObject task : chat.tasks.values()) if (s(task, "parent_id").isEmpty() && chat.belongs(task, s(conversation, "id"), botId, direct)) roots.add(task);
        return roots;
    }
    private static boolean liveRound(JSONObject root, List<JSONObject> members) {
        if (!ChatState.terminal(s(root, "status"))) return true;
        if (members != null) for (JSONObject member : members) if (!ChatState.terminal(s(member, "status"))) return true;
        return false;
    }

    // ---------------------------------------------------------------- Token usage

    /** Token counts of a usage payload, or null when absent or inconsistent (never a guessed zero). */
    private static UsageModel.Tokens tokens(JSONObject value) {
        if (value == null) return null;
        for (String key : new String[]{"input", "output", "cache_read", "cache_write", "total"}) if (!(value.opt(key) instanceof Number)) return null;
        return UsageModel.Tokens.of(value.optLong("input"), value.optLong("output"), value.optLong("cache_read"), value.optLong("cache_write"), value.optLong("total"));
    }
    private String speedText(UsageModel.Speed speed) { return RunProgressViews.speedText(speed, zh()); }
    /** Rounds of GET /api/tasks/{root}/conversation-usage; null unless the total equals the sum of its rounds. */
    private static UsageModel.Conversation parseTotals(JSONObject value, String project) {
        JSONArray turns = value.optJSONArray("turns");
        if (turns == null || !project.equals(s(value, "project_id"))) return null;
        List<UsageModel.Round> rounds = new ArrayList<>();
        for (int i = 0; i < turns.length(); i++) {
            JSONObject turn = turns.optJSONObject(i); if (turn == null || s(turn, "task_id").isEmpty()) return null;
            rounds.add(new UsageModel.Round(s(turn, "task_id"), s(turn, "status"), turn.optBoolean("ready"), turn.optBoolean("complete"),
                    tokens(turn.optJSONObject("tokens")), turn.optInt("bots"), turn.optInt("known_runs"), turn.optInt("missing_runs"), turn.optInt("partial_runs"), RunProgress.readSpeed(turn.optJSONObject("speed"))));
        }
        UsageModel.Conversation parsed = new UsageModel.Conversation(rounds);
        UsageModel.Tokens reported = tokens(value.optJSONObject("tokens"));
        if ((reported == null) != (parsed.tokens == null) || (reported != null && reported.total != parsed.tokens.total)) return null;
        return parsed;
    }
    private String scopeKey() { return chat == null ? "" : chat.project + "|" + (direct ? "d:" + botId : "c:" + s(conversation, "id")); }
    private void cancelTotalsRetry() { if (totalsRetry != null) { main.removeCallbacks(totalsRetry); totalsRetry = null; } }
    private ChatState totalsOwner;
    /**
     * Keeps the conversation totals in step with the rounds the phone knows. Called when the task
     * snapshot changes, never per streamed token: one read per real change of a round.
     */
    private void syncTotals() {
        if (api == null || chat == null || !inChat) return;
        if (totalsClient != api) { totalsClient = api; totalsScope = ""; totalsCache.clear(); usage.clear(); usageStamp.clear(); usageAt.clear(); usageTries.clear(); }
        String scope = scopeKey();
        if (chat != totalsOwner || !scope.equals(totalsScope)) {
            totalsOwner = chat;
            // Another chat: nothing of the previous one may be shown, and an older computer is probed again.
            totalsScope = scope; totals = null; totalsStamp = ""; totalsLoading = ""; totalsAttempts = 0; totalsUnsupported = false;
            cancelTotalsRetry(); usageOpen.clear(); stageOpen.clear(); usageVersion++;
            Object[] kept = totalsCache.get(scope);
            if (kept != null) {
                totals = (UsageModel.Conversation) kept[1];
                // Render known rounds immediately. Process cleanup can finish without changing a task timestamp.
                if (totals.live == 0) totalsStamp = (String) kept[0];
            }
        }
        if (totalsUnsupported) return;
        StringBuilder stamp = new StringBuilder(); String first = "";
        for (JSONObject task : chat.tasks.values()) {
            if (!chat.belongs(task, s(conversation, "id"), botId, direct)) continue;
            if (first.isEmpty() && s(task, "parent_id").isEmpty()) first = s(task, "id");
            stamp.append(s(task, "id")).append(':').append(s(task, "status")).append(':').append(s(task, "updated_at")).append('|');
        }
        if (first.isEmpty()) { if (totals != null) { totals = null; usageVersion++; } totalsStamp = ""; return; }
        String wanted = stamp.toString();
        if (wanted.equals(totalsStamp) || wanted.equals(totalsLoading)) return;
        cancelTotalsRetry(); totalsAttempts = 0; loadTotals(first, wanted);
    }
    private void loadTotals(String root, String stamp) {
        ApiClient client = api; ChatState selected = chat; String scope = totalsScope;
        totalsLoading = stamp;
        call(() -> client.getObject("/api/tasks/" + q(root) + "/conversation-usage"), value -> {
            if (api != client || chat != selected || !scope.equals(totalsScope) || !stamp.equals(totalsLoading)) return;
            totalsLoading = "";
            UsageModel.Conversation parsed = parseTotals(value, selected.project);
            if (parsed == null) { totalsStamp = ""; return; } // Retry on the next task snapshot; never accept inconsistent numbers.
            totals = parsed; totalsStamp = stamp; usageVersion++; totalsCache.put(scope, new Object[]{stamp, parsed});
            // A round the phone already sees as settled can still be draining on the computer.
            boolean draining = false;
            for (UsageModel.Round round : parsed.rounds) if (!round.ready && settledLocally(selected, round.task)) draining = true;
            if (draining) {
                totalsAttempts = Math.min(9, totalsAttempts + 1);
                totalsRetry = () -> {
                    totalsRetry = null;
                    if (api != client || chat != selected || !scope.equals(totalsScope) || !stamp.equals(totalsStamp)) return;
                    if (!foreground || destroyed || !inChat) { totalsStamp = ""; return; }
                    loadTotals(root, stamp);
                };
                main.postDelayed(totalsRetry, totalsAttempts > 8 ? 60_000L : Math.min(4000L, 250L << totalsAttempts));
            }
            if (inChat) { renderMessages(false); refreshTasks(); }
        }, error -> {
            if (api != client || chat != selected || !scope.equals(totalsScope) || !stamp.equals(totalsLoading)) return;
            totalsLoading = ""; totalsStamp = "";
            if (inChat && shownScope.isEmpty()) renderMessages(false);
            // A computer without this endpoint: fall back to per-round usage, never to a phone-side sum.
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 404) { totalsUnsupported = true; totals = null; usageVersion++; refreshTasks(); return; }
            // A read-only GET: look again soon instead of waiting for the next task snapshot (up to 60 s idle).
            if (totalsAttempts < 6) {
                totalsAttempts++; cancelTotalsRetry();
                totalsRetry = () -> { totalsRetry = null; if (api == client && chat == selected && scope.equals(totalsScope) && totalsStamp.isEmpty() && totalsLoading.isEmpty() && foreground && !destroyed && inChat) loadTotals(root, stamp); };
                main.postDelayed(totalsRetry, Math.min(15_000L, 1000L << totalsAttempts));
            }
        });
    }
    private static boolean settledLocally(ChatState state, String root) {
        JSONObject task = state.tasks.get(root);
        if (task == null || !ChatState.terminal(s(task, "status"))) return false;
        for (JSONObject other : state.tasks.values()) if (state.root(s(other, "id")).equals(root) && !ChatState.terminal(s(other, "status"))) return false;
        return true;
    }
    /** Round state as the phone sees it; a changed stamp drops that round's cached detail. */
    private static String roundStamp(JSONObject root, List<JSONObject> members) {
        StringBuilder stamp = new StringBuilder(s(root, "status")).append(':').append(s(root, "updated_at"));
        for (JSONObject member : members) stamp.append('|').append(s(member, "id")).append(':').append(s(member, "status")).append(':').append(s(member, "updated_at"));
        return stamp.toString();
    }
    /** Cached per-Bot detail of a round in exactly this state; requests it when wanted and missing. */
    private JSONObject roundDetail(String root, String stamp, boolean wanted) {
        if (!stamp.equals(usageStamp.get(root))) { usageStamp.put(root, stamp); usage.remove(root); usageAt.remove(root); usageTries.remove(root); }
        JSONObject cached = usage.get(root);
        if (wanted && (cached == null || !cached.optBoolean("ready"))) loadUsage(root, stamp);
        return cached;
    }
    private void loadUsage(String root, String stamp) {
        ApiClient client = api; if (client == null || usageLoading.contains(root)) return;
        Long at = usageAt.get(root); long pause = at == null ? 0 : 8000 - (System.currentTimeMillis() - at);
        if (pause > 0) {
            // Asked a moment ago: look once more when the pause ends, or an open round would show "loading" forever.
            if (usageTries.getOrDefault(root, 0) < 6 && usageWaiting.add(root)) main.postDelayed(() -> {
                usageWaiting.remove(root);
                if (tasksSheet != null && foreground && stamp.equals(usageStamp.get(root))) { tasksSignature = ""; refreshTasks(); }
            }, pause);
            return;
        }
        usageLoading.add(root); usageAt.put(root, System.currentTimeMillis());
        call(() -> client.getObject("/api/tasks/" + q(root) + "/usage"), value -> {
            usageLoading.remove(root);
            // The round may have changed (retry, late member) while this was in flight.
            if (api != client || !stamp.equals(usageStamp.get(root)) || !root.equals(s(value, "task_id"))) return;
            usage.put(root, value); usageVersion++;
            int tries = usageTries.getOrDefault(root, 0);
            if (!value.optBoolean("ready") && tries < 6) {
                // Still draining on the computer: ask again shortly while the sheet is open.
                usageTries.put(root, tries + 1);
                main.postDelayed(() -> { if (tasksSheet != null && foreground && stamp.equals(usageStamp.get(root))) { usageAt.remove(root); tasksSignature = ""; refreshTasks(); } }, Math.min(4000L, 500L << tries));
            }
            refreshTasks();
        }, ignored -> usageLoading.remove(root)); // Optional data: unknown stays "—"; never retried as a write.
    }
    /** Conversation total at the top of the sheet; null until the computer has reported it. */
    private View totalsCard() {
        UsageModel.Conversation all = totals;
        if (all == null || all.rounds.isEmpty()) return null;
        LinearLayout card = ui.card(16); LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(12); card.setLayoutParams(params);
        TextView caption = ui.single(t("本会话累计用量", "Conversation usage"), 13.5f, ui.dim); caption.setTypeface(NativeUi.medium()); card.addView(caption);
        LinearLayout figure = ui.row(); figure.setGravity(Gravity.BOTTOM); figure.setPadding(0, ui.dp(6), 0, 0);
        String amount = UsageModel.label(all.tokens, all.complete);
        TextView value = ui.single(amount, 28, ui.ink); value.setTypeface(NativeUi.medium()); figure.addView(value);
        if (all.tokens != null) { TextView unit = ui.single("tokens", 14, ui.muted); unit.setPadding(ui.dp(6), 0, 0, ui.dp(4)); figure.addView(unit); }
        card.addView(figure);
        int count = all.rounds.size();
        StringBuilder rounds = new StringBuilder(t(count + " 轮", count + (count == 1 ? " round" : " rounds")));
        if (!UsageModel.cache(all.tokens).isEmpty()) rounds.append(t(" · 缓存 ", " · cache ")).append(UsageModel.cache(all.tokens));
        if (all.live > 0) rounds.append(t(" · " + all.live + " 轮进行中", " · " + all.live + " running"));
        if (all.unknown > 0) rounds.append(t(" · " + all.unknown + " 轮无用量记录", " · " + all.unknown + " without usage records"));
        TextView sub = ui.text(rounds.toString(), 13, ui.muted); sub.setPadding(0, ui.dp(4), 0, 0); card.addView(sub);
        String why = uncertainty(all.live, all.missingRuns, all.partialRuns);
        if (!all.complete && all.tokens != null && !why.isEmpty()) { TextView note = ui.text(why, 12, ui.dim); note.setLineSpacing(0, 1.4f); note.setPadding(0, ui.dp(10), 0, 0); card.addView(note); }
        card.setContentDescription(caption.getText() + " " + amount + (all.tokens == null ? "" : " tokens") + " · " + rounds);
        return card;
    }
    /** Why a number carries "~": every clause names a real, counted cause. Empty when exact. */
    private String uncertainty(int live, int missing, int partial) {
        StringBuilder out = new StringBuilder();
        if (live > 0) out.append(t("进行中的轮次结算后计入。", "Running rounds are added once they settle. "));
        if (missing > 0) out.append(t(missing + " 次运行没有用量记录，未计入。", missing + (missing == 1 ? " run has" : " runs have") + " no usage record and " + (missing == 1 ? "is" : "are") + " not counted. "));
        if (partial > 0) out.append(t(partial + " 次运行被中断，只有过程采样，实际可能略高。", partial + (partial == 1 ? " run was" : " runs were") + " interrupted with only an in-progress sample; the real figure may be slightly higher."));
        return out.length() == 0 ? "" : "~ " + out.toString().trim();
    }
    /** "2.72M tokens · 缓存 93%": the one figure every usage surface shows; the cache part is dropped when unknown. */
    private String usageText(UsageModel.Tokens tokens, boolean exact) {
        if (tokens == null) return "—";
        String rate = UsageModel.cache(tokens);
        return UsageModel.label(tokens, exact) + " tokens" + (rate.isEmpty() ? "" : t(" · 缓存 ", " · cache ") + rate);
    }
    /** Expanded usage of one round: each Bot with its total and cache rate. Nothing beyond this round. */
    private View usageDetail(boolean exact, UsageModel.Round round, JSONObject used, boolean ready) {
        LinearLayout box = ui.column(0); box.setPadding(ui.dp(12), ui.dp(2), ui.dp(12), ui.dp(12));
        box.setBackground(ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 14) : ui.shape(ui.card, 14));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(2); params.bottomMargin = ui.dp(4); box.setLayoutParams(params);
        JSONArray bots = ready ? used.optJSONArray("bots") : null;
        if (bots == null) {
            TextView loading = ui.text(totalsUnsupported || usageTries.getOrDefault(round == null ? "" : round.task, 0) >= 6 ? t("各 Bot 的明细暂不可用。", "Per-Bot details are unavailable right now.") : t("正在读取各 Bot 的用量…", "Loading per-Bot usage…"), 12.5f, ui.dim);
            loading.setPadding(0, ui.dp(10), 0, 0); box.addView(loading);
        } else {
            UsageModel.Tokens total = tokens(used.optJSONObject("tokens"));
            List<JSONObject> ranked = new ArrayList<>();
            for (int i = 0; i < bots.length(); i++) if (bots.optJSONObject(i) != null) ranked.add(bots.optJSONObject(i));
            ranked.sort((a, b) -> Long.compare(botAmount(b), botAmount(a)));
            for (JSONObject bot : ranked) {
                String employee = s(bot, "employee_id"); boolean sure = bot.optInt("missing_runs") == 0 && bot.optInt("partial_runs") == 0;
                UsageModel.Tokens share = botTokens(bot);
                LinearLayout row = ui.row(); row.setPadding(0, ui.dp(10), 0, 0);
                BotAvatar face = avatar(employee, 20); LinearLayout.LayoutParams faceParams = new LinearLayout.LayoutParams(ui.dp(20), ui.dp(20)); faceParams.rightMargin = ui.dp(8); row.addView(face, faceParams);
                LinearLayout labels = ui.column(0);
                labels.addView(ui.single(name(employee), 13.5f, ui.ink));
                StringBuilder models = new StringBuilder(); JSONArray list = bot.optJSONArray("models");
                if (list != null) for (int m = 0; m < list.length(); m++) models.append(models.length() > 0 ? " · " : "").append(list.optString(m));
                if (models.length() > 0) { TextView sub = ui.single(models.toString(), 12, ui.dim); sub.setPadding(0, ui.dp(2), 0, 0); labels.addView(sub); }
                row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
                if (share != null) { TextView figure = ui.strong(UsageModel.label(share, sure) + " tokens", 14); row.addView(figure); }
                box.addView(row);
                List<String> metrics = new ArrayList<>(); String rate = UsageModel.cache(share);
                if (exact && used.optBoolean("complete") && sure && total != null && total.total > 0 && share != null && share.total <= total.total) {
                    float fraction = (float) ((double) share.total / total.total);
                    int percent = Math.round(fraction * 100);
                    String percentLabel = percent == 0 && share.total > 0 ? "<1%" : percent == 100 && share.total < total.total ? ">99%" : percent + "%";
                    metrics.add(t("占本轮 " + percentLabel, percentLabel + " of round"));
                    LinearLayout track = ui.row(); track.setWeightSum(1); track.setBackground(ui.shape(ui.borderSubtle, 3));
                    View fill = new View(this); fill.setBackground(ui.shape(ui.accent, 3)); track.addView(fill, new LinearLayout.LayoutParams(0, -1, fraction));
                    LinearLayout.LayoutParams bar = new LinearLayout.LayoutParams(-1, ui.dp(4)); bar.topMargin = ui.dp(6); box.addView(track, bar);
                }
                if (!rate.isEmpty()) metrics.add(t("缓存 ", "cache ") + rate);
                String speed = speedText(RunProgress.readSpeed(bot.optJSONObject("speed")));
                if (!speed.isEmpty()) metrics.add(speed); // Unknown speed (e.g. ACP) is left out, not labelled.
                if (!metrics.isEmpty()) { TextView info = ui.text(String.join(" · ", metrics), 12, ui.muted); info.setPadding(0, ui.dp(4), 0, 0); box.addView(info); }
            }
        }
        if (!exact) {
            String why = uncertainty(0, round != null ? round.missingRuns : ready ? used.optInt("missing_runs") : 0, round != null ? round.partialRuns : ready ? used.optInt("partial_runs") : 0);
            if (!why.isEmpty()) { TextView note = ui.text(why, 12, ui.dim); note.setLineSpacing(0, 1.4f); note.setPadding(0, ui.dp(10), 0, 0); box.addView(note); }
        }
        return box;
    }
    private static UsageModel.Tokens botTokens(JSONObject bot) {
        return bot.optInt("known_runs") > 0 || bot.optInt("runs") == 0 ? tokens(bot.optJSONObject("tokens")) : null;
    }
    private static long botAmount(JSONObject bot) { UsageModel.Tokens value = botTokens(bot); return value == null ? -1 : value.total; }
    @android.annotation.SuppressLint("WrongConstant") // Layout.BREAK_STRATEGY_SIMPLE == LineBreaker's; LineBreaker is API 29+, minSdk is 26.
    private View usageLine(String root) {
        UsageModel.Round round = totals == null ? null : totals.round(root);
        if (round == null || !round.ready || round.idle() || round.tokens == null && round.speed == null) return null;
        TextView line = usageLines.get(root);
        if (line == null) {
            line = ui.text("", 12.5f, ui.muted); line.setGravity(Gravity.CENTER_VERTICAL); line.setMinHeight(ui.dp(38));
            line.setFontFeatureSettings("tnum"); line.setBreakStrategy(android.text.Layout.BREAK_STRATEGY_SIMPLE);
            line.setPadding(ui.dp(10), ui.dp(6), ui.dp(9), ui.dp(6)); line.setCompoundDrawablePadding(ui.dp(6)); ui.setEndIcon(line, "chevron_right", ui.dim, 12);
            ui.press(line, NativeUi.alpha(ui.ink, .045f), 9); line.setOnClickListener(view -> backgroundTasks(root));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(0, 0, 0, ui.dp(12)); line.setLayoutParams(params);
            usageLines.put(root, line);
        }
        if (line.getTag() != round) {
            SpannableStringBuilder styled = new SpannableStringBuilder(t("本轮用量 ", "This round "));
            if (round.tokens != null) {
                UsageMetricSpan.append(styled, "", UsageModel.label(round.tokens, round.complete), " tokens", "~999.99M", round.complete ? ui.ink : ui.amber, false);
                String rate = UsageModel.cache(round.tokens);
                if (!rate.isEmpty()) UsageMetricSpan.append(styled, t("缓存 ", "cache "), rate, "", "100%", ui.emerald, true);
            }
            if (round.speed != null) {
                String speed = speedText(round.speed); int split = speed.indexOf(' ');
                UsageMetricSpan.append(styled, "", speed.substring(0, split), speed.substring(split), "", ui.running, round.tokens != null);
            }
            line.setTag(round); line.setText(styled); line.setContentDescription(styled + t("，点按查看明细", ", tap for details"));
        }
        return line;
    }
    private View taskCard(JSONObject root, List<JSONObject> members, boolean live, boolean first) {
        String rootId = s(root, "id"), status = s(root, "status");
        members.sort((a, b) -> s(a, "created_at").compareTo(s(b, "created_at")));
        List<JSONObject> plans = new ArrayList<>();
        for (Map.Entry<String, List<JSONObject>> entry : chat.plans.entrySet()) if (chat.root(entry.getKey()).equals(rootId)) plans.addAll(entry.getValue());
        JSONObject workflow = plans.isEmpty() ? null : plans.get(0).optJSONObject("workflow");
        // Only plan dependencies determine the pipeline; usage is a separate round-level projection.
        List<String> names = new ArrayList<>(); List<List<JSONObject>> stageTasks = new ArrayList<>(); List<List<TeamStages.Work>> stageWorks = new ArrayList<>();
        Set<String> placed = new HashSet<>();
        for (int p = 0; p < plans.size(); p++) {
            JSONArray items = plans.get(p).optJSONArray("tasks"); if (items == null) continue;
            List<TeamStages.Work> works = new ArrayList<>();
            for (int i = 0; i < items.length(); i++) {
                JSONObject item = items.optJSONObject(i); if (item == null) continue;
                List<String> deps = new ArrayList<>(); JSONArray raw = item.optJSONArray("depends_on");
                if (raw != null) for (int d = 0; d < raw.length(); d++) deps.add(raw.optString(d));
                works.add(new TeamStages.Work(s(item, "key"), s(item, "task_id"), s(item, "assigned_employee_id"), s(item, "title"), s(item, "kind"), deps));
            }
            List<List<TeamStages.Work>> columns = TeamStages.stages(works);
            for (int c = 0; c < columns.size(); c++) {
                boolean review = true; for (TeamStages.Work work : columns.get(c)) if (!work.review()) review = false;
                String label = (plans.size() > 1 ? t("第 " + (p + 1) + " 批 · ", "Batch " + (p + 1) + " · ") : "") + (review ? t("审查", "Review") : t("第 " + (c + 1) + " 步", "Step " + (c + 1)));
                List<JSONObject> tasks = new ArrayList<>();
                for (TeamStages.Work work : columns.get(c)) { tasks.add(chat.tasks.get(work.taskId)); placed.add(work.taskId); }
                names.add(label); stageTasks.add(tasks); stageWorks.add(columns.get(c));
            }
        }
        List<JSONObject> rest = new ArrayList<>(); for (JSONObject member : members) if (!placed.contains(s(member, "id"))) rest.add(member);
        if (!rest.isEmpty()) {
            List<TeamStages.Work> works = new ArrayList<>();
            for (JSONObject member : rest) works.add(new TeamStages.Work(s(member, "id"), s(member, "id"), s(member, "assigned_employee_id"), s(member, "title"), s(member, "kind"), null));
            names.add(plans.isEmpty() ? t("成员任务", "Member tasks") : t("其他任务", "Other tasks")); stageTasks.add(rest); stageWorks.add(works);
        }
        boolean open = usageOpen.getOrDefault(rootId, first);
        JSONObject used = roundDetail(rootId, roundStamp(root, members), !live && (open || totalsUnsupported));
        boolean ready = !live && used != null && used.optBoolean("ready");
        // The round's own number comes from the conversation read when the computer offers it, so a
        // card and the total above it can never disagree; older computers answer per round.
        UsageModel.Round round = totals == null ? null : totals.round(rootId);
        int number = totals == null ? -1 : totals.index(rootId);
        if (chat != null && chat.turnNumber(rootId) > 0) number = chat.turnNumber(rootId) - 1; // absolute, whatever part of the chat is loaded
        UsageModel.Tokens spent = null; boolean settled = false, exact = false;
        if (!live && round != null) { settled = round.ready; spent = round.tokens; exact = round.complete; }
        else if (ready) { settled = true; spent = used.has("tokens") ? tokens(used.optJSONObject("tokens")) : null; exact = spent != null && used.optBoolean("complete"); }

        LinearLayout card = ui.card(16); LinearLayout.LayoutParams cardParams = new LinearLayout.LayoutParams(-1, -2); cardParams.bottomMargin = ui.dp(12); card.setLayoutParams(cardParams);
        LinearLayout head = ui.row();
        int dot = live ? ui.running : status.equals("completed") ? ui.emerald : status.equals("failed") ? ui.rose : ui.dim;
        View marker = ui.dot(dot, 9, false); LinearLayout.LayoutParams mp = new LinearLayout.LayoutParams(ui.dp(9), ui.dp(9)); mp.rightMargin = ui.dp(10); head.addView(marker, mp);
        String title = workflow != null && !s(workflow, "name").isEmpty() ? s(workflow, "name") : !s(root, "title").isEmpty() ? s(root, "title") : s(root, "description");
        TextView heading = ui.single(title, 16.5f, ui.ink); heading.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        LinearLayout caption = ui.column(0); caption.addView(heading);
        head.addView(caption, new LinearLayout.LayoutParams(0, -2, 1));
        bindRunProgress(head, caption, root);
        card.addView(head);
        String kind = !plans.isEmpty() || workflow != null || s(root, "mode").equals("leader") ? t("工作流", "Workflow") : t("单 Bot 任务", "Direct task");
        if (number >= 0) kind += t(" · 第 " + (number + 1) + " 轮", " · Round " + (number + 1));
        if (!live && !status.equals("completed")) kind += status.equals("failed") ? t(" · 失败", " · Failed") : t(" · 已停止", " · Stopped");
        boolean queued = status.equals("pending") && members.isEmpty() && plans.isEmpty()
                && (s(root, "phase").isEmpty() || s(root, "phase").equals("queued") || ChatState.QUEUE_PHASES.contains(s(root, "phase")));
        String duration = queued ? t("等待执行", "Queued") : elapsed(root, live);
        LinearLayout timeRow = factRow(kind, duration.isEmpty() ? "—" : duration); card.addView(timeRow);
        if (live && !queued) { TextView clock = (TextView) timeRow.getChildAt(1); liveClocks.add(() -> { String now = elapsed(root, true); if (!now.isEmpty()) clock.setText(now); }); }
        StringBuilder summary = new StringBuilder();
        for (JSONObject plan : plans) if (!s(plan, "summary").isEmpty()) { if (summary.length() > 0) summary.append('\n'); summary.append(s(plan, "summary")); }
        if (summary.length() == 0 && !title.equals(s(root, "description"))) summary.append(s(root, "description"));
        if (summary.length() > 0) {
            TextView description = ui.text(summary.toString().trim(), 14, ui.muted); description.setLineSpacing(0, 1.45f); description.setMaxLines(6); description.setEllipsize(TextUtils.TruncateAt.END);
            description.setPadding(0, ui.dp(10), 0, ui.dp(2)); card.addView(description);
        }
        if (!stageTasks.isEmpty()) {
            card.addView(ui.sectionTitle(t("执行流程", "Execution pipeline")));
            for (int i = 0; i < stageTasks.size(); i++) card.addView(stageView(rootId + ":" + i, names.get(i), stageWorks.get(i), stageTasks.get(i), live || first, i + 1 < stageTasks.size()));
        }
        if (live) return card; // No empty usage section until there is a round to settle.
        View rule = new View(this); rule.setBackgroundColor(ui.borderMedium);
        LinearLayout.LayoutParams rp = new LinearLayout.LayoutParams(-1, ui.dp(1)); rp.topMargin = ui.dp(14); card.addView(rule, rp);
        LinearLayout usageHeader = ui.column(0); usageHeader.setTag("bot-usage"); usageHeader.setPadding(0, ui.dp(10), 0, ui.dp(8));
        LinearLayout usageTitle = ui.row(); usageTitle.addView(ui.strong(t("本轮 Bot 用量", "Bot usage this round"), 15), new LinearLayout.LayoutParams(0, -2, 1));
        usageHeader.addView(usageTitle);
        String amount = settled ? usageText(spent, exact) : totalsUnsupported && !status.equals("completed") ? "—" : t("等待结算", "Awaiting settlement");
        UsageModel.Speed speed = round != null ? round.speed : ready ? RunProgress.readSpeed(used.optJSONObject("speed")) : null;
        if (settled && speed != null) amount += " · " + speedText(speed);
        usageHeader.addView(ui.text(amount, 13, ui.muted)); card.addView(usageHeader);
        if (settled && spent != null) {
            usageTitle.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 16));
            ui.press(usageHeader, 0, 8); usageHeader.setOnClickListener(v -> { usageOpen.put(rootId, !open); refreshTasks(); });
            usageHeader.setContentDescription(t("本轮 Bot 用量", "Bot usage this round") + " · " + amount + (open ? t(" · 已展开", " · expanded") : t(" · 已收起", " · collapsed")));
            if (open) card.addView(usageDetail(exact, round, used, ready));
        }
        return card;
    }
    private LinearLayout factRow(String key, String value) {
        LinearLayout row = ui.row(); row.setPadding(0, ui.dp(8), 0, 0);
        TextView k = ui.single(key, 14, ui.dim); row.addView(k, new LinearLayout.LayoutParams(0, -2, 1));
        TextView v = ui.single(value, 14, ui.ink); v.setGravity(Gravity.END); row.addView(v, new LinearLayout.LayoutParams(-2, -2));
        return row;
    }
    private View stageView(String key, String name, List<TeamStages.Work> works, List<JSONObject> tasks, boolean defaultOpen, boolean next) {
        boolean open = stageOpen.getOrDefault(key, defaultOpen);
        int done = 0, running = 0, failed = 0, stopped = 0;
        for (JSONObject task : tasks) switch (s(task, "status")) {
            case "completed": done++; break; case "running": running++; break; case "failed": failed++; break;
            case "interrupted": case "cancelled": stopped++; break; default: break;
        }
        String state = failed > 0 ? t("有失败", "Failed") : running > 0 ? t("执行中", "Running") : stopped > 0 ? t("有停止", "Stopped") : done == tasks.size() ? t("已完成", "Completed") : t("等待执行", "Queued");
        int color = failed > 0 ? ui.rose : running > 0 ? ui.running : done == tasks.size() ? ui.emerald : ui.dim;
        LinearLayout group = ui.row(); group.setGravity(Gravity.TOP);
        LinearLayout rail = ui.column(0); rail.setGravity(Gravity.CENTER_HORIZONTAL); rail.setPadding(0, ui.dp(18), 0, 0);
        rail.addView(ui.dot(color, 10, false), new LinearLayout.LayoutParams(ui.dp(10), ui.dp(10)));
        if (next || open) { View line = new View(this); line.setBackgroundColor(ui.borderMedium); rail.addView(line, new LinearLayout.LayoutParams(ui.dp(2), 0, 1)); }
        group.addView(rail, new LinearLayout.LayoutParams(ui.dp(18), -1));
        LinearLayout box = ui.column(0); box.setPadding(ui.dp(8), 0, 0, 0); group.addView(box, new LinearLayout.LayoutParams(0, -2, 1));
        LinearLayout head = ui.row(); head.setMinimumHeight(ui.dp(48));
        LinearLayout caption = ui.column(0); caption.addView(ui.strong(name, 15));
        String progress = state + " · " + t("完成 " + done + "/" + tasks.size(), done + "/" + tasks.size() + " completed");
        caption.addView(ui.text(progress, 12, color)); head.addView(caption, new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 15));
        head.setContentDescription(name + " · " + progress + (open ? t(" · 已展开", " · expanded") : t(" · 已收起", " · collapsed")));
        ui.press(head, 0, 8); head.setOnClickListener(v -> { stageOpen.put(key, !open); refreshTasks(); }); box.addView(head);
        if (!open) return group;
        for (int i = 0; i < works.size(); i++) {
            TeamStages.Work work = works.get(i); JSONObject task = tasks.get(i);
            String employee = task != null ? s(task, "assigned_employee_id") : work.employee;
            LinearLayout row = ui.row(); row.setPadding(0, ui.dp(7), 0, ui.dp(7)); row.setMinimumHeight(ui.dp(44));
            BotAvatar face = avatar(employee, 20); LinearLayout.LayoutParams fp = new LinearLayout.LayoutParams(ui.dp(20), ui.dp(20)); fp.rightMargin = ui.dp(8); row.addView(face, fp);
            LinearLayout labels = ui.column(0);
            String title = task != null && !s(task, "title").isEmpty() ? s(task, "title") : work.title;
            TextView brief = ui.text(title.isEmpty() ? name(employee) : title, 14, ui.ink); brief.setMaxLines(3); brief.setEllipsize(TextUtils.TruncateAt.END); labels.addView(brief);
            String status = s(task, "status"); boolean runningTask = status.equals("running");
            String stateLabel = status.isEmpty() ? t("待确认", "Unconfirmed") : status.equals("interrupted") || status.equals("cancelled") ? t("已停止", "Stopped") : statusLabel(status);
            String who = name(employee) + " · " + stateLabel;
            TextView meta = ui.text(who, 12, status.equals("failed") ? ui.rose : ui.muted); meta.setPadding(0, ui.dp(3), 0, 0); labels.addView(meta);
            Runnable update = () -> { String time = runningTask || ChatState.terminal(status) ? runTime(task, runningTask) : ""; meta.setText(time.isEmpty() ? who : who + " · " + time); };
            update.run(); if (runningTask) liveClocks.add(update);
            row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
            bindRunProgress(row, labels, task);
            if (runningTask) {
                String id = s(task, "id"), run = s(task, "run_id");
                ImageView stop = ui.iconButton("stop", t("停止 ", "Stop ") + name(employee), () -> stopRun(id, run));
                stop.setImageDrawable(ui.icon("stop", ui.rose)); stop.setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9));
                stop.setEnabled(canStopRun(id, run)); stop.setAlpha(stop.isEnabled() ? 1f : .45f);
                row.addView(stop, new LinearLayout.LayoutParams(ui.dp(48), ui.dp(48)));
            }
            box.addView(row);
        }
        return group;
    }
    private void bindRunProgress(LinearLayout row, LinearLayout labels, JSONObject task) {
        if (task == null) return;
        ChatState selected = chat;
        String id = s(task, "id");
        progressRows.add(RunProgressViews.bind(ui, zh(), row, labels, s(task, "status").equals("running"),
                () -> chat == selected ? selected.inspectionRun(selected.tasks.get(id)) : null, this::activityDetails));
    }
    private String statusLabel(String status) {
        switch (status) {
            case "completed": return t("已完成", "Completed"); case "failed": return t("执行失败", "Failed");
            case "cancelled": case "interrupted": return t("已停止 · 未完成内容", "Stopped · Work in progress");
            case "pending": return t("等待执行", "Queued"); default: return t("执行中", "Running");
        }
    }
    private void copy(String text) { if (text == null || text.isEmpty()) return; ((ClipboardManager) getSystemService(CLIPBOARD_SERVICE)).setPrimaryClip(ClipData.newPlainText("BotsTeam", text)); toast(t("已复制", "Copied")); }
    private void openLink(String url) {
        if (!url.matches("(?i)^https?://.*")) {
            String path = MobileFeatures.localPath(url, workRoot(project));
            if (path != null && !workRoot(project).isEmpty()) fileLinkSheet(path);
            else showNotice(t("这个链接不是当前项目里的文件，也不是网页地址。", "This link is neither a file in this project nor a web address."), true);
            return;
        }
        new AlertDialog.Builder(this).setTitle(t("打开外部链接？", "Open external link?")).setMessage(url)
                .setNegativeButton(t("取消", "Cancel"), null).setNeutralButton(t("复制", "Copy"), (dialog, which) -> copy(url))
                .setPositiveButton(t("用浏览器打开", "Open in browser"), (dialog, which) -> {
                    try { startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)).addCategory(Intent.CATEGORY_BROWSABLE)); }
                    catch (android.content.ActivityNotFoundException error) { toast(t("没有可用的浏览器。", "No browser available.")); }
                }).show();
    }

    // ---------------------------------------------------------------- Execution detail sheet

    private ChatState.Message findMessage(String key) {
        if (chat == null) return null;
        // Footer and task sheet use the stable run key: its chat row can change or disappear as speech arrives.
        ChatState.Run run = chat.runs.get(key);
        if (run != null) {
            JSONObject owner = chat.tasks.get(run.task), root = chat.tasks.get(chat.root(run.task));
            if (owner == null || !chat.belongs(root, s(conversation, "id"), botId, direct)) return null;
            String status = run.status.isEmpty() ? s(owner, "status") : run.status;
            return new ChatState.Message(key, run.task, run.id, false, run.reply.isEmpty() ? run.text.toString() : run.reply,
                    s(owner, "assigned_employee_id"), status, run).member(!direct && owner != root).at(run.time);
        }
        for (ChatState.Message message : chat.messages(s(conversation, "id"), botId, direct, zh())) if (message.key.equals(key)) return message;
        return null;
    }
    private void activityDetails(String key) {
        ChatState.Message message = findMessage(key); if (message == null) return;
        closeDetail();
        detailKey = key; detailBody = ui.column(0); detailBody.setPadding(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(24));
        Dialog sheet = ui.sheet(t("执行详情", "Execution details"), detailBody, true);
        detailSheet = sheet;
        sheet.setOnDismissListener(dialog -> { if (detailSheet == sheet) { detailSheet = null; detailBody = null; detailKey = ""; } });
        fillDetail(message); detailSheet.show();
    }
    private void closeDetail() { if (detailSheet != null) { Dialog sheet = detailSheet; detailSheet = null; detailBody = null; detailKey = ""; sheet.dismiss(); } }
    private void refreshDetail() {
        if (detailSheet == null || detailBody == null || detailKey.isEmpty()) return;
        ChatState.Message message = findMessage(detailKey); if (message != null) fillDetail(message);
    }
    private void fillDetail(ChatState.Message message) {
        LinearLayout content = detailBody; content.removeAllViews();
        LinearLayout header = ui.row(); header.setPadding(ui.dp(2), 0, 0, 0); header.addView(avatar(message.employee, 36));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(10), 0, 0, 0);
        labels.addView(ui.strong(name(message.employee), 15));
        TextView status = ui.single(statusLabel(message.status) + (clock(message.time).isEmpty() ? "" : " · " + clock(message.time)), 12, ChatState.terminal(message.status) ? ui.dim : ui.emerald);
        status.setPadding(0, ui.dp(2), 0, 0); labels.addView(status);
        header.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (!ChatState.terminal(message.status)) {
            TextView stop = ui.button(t("停止", "Stop"), NativeUi.Kind.DANGER, () -> stopRun(message.task, message.runId));
            stop.setEnabled(canStopRun(message.task, message.runId)); stop.setAlpha(stop.isEnabled() ? 1f : .45f);
            ui.setStartIcon(stop, "stop", ui.rose, 14); stop.setCompoundDrawablePadding(ui.dp(5)); stop.setMinHeight(ui.dp(36)); stop.setPadding(ui.dp(10), 0, ui.dp(12), 0);
            stop.setContentDescription(t("停止此任务", "Stop this task"));
            header.addView(stop, new LinearLayout.LayoutParams(-2, ui.dp(36)));
        }
        content.addView(header); ui.gap(content, 12);
        JSONObject task = chat == null ? null : chat.tasks.get(message.task);
        String brief = s(task, "title");
        if (!brief.isEmpty() && message.member) {
            TextView title = ui.text(brief, 13, ui.muted); title.setPadding(ui.dp(12), ui.dp(9), ui.dp(12), ui.dp(9)); title.setBackground(ui.shape(ui.dark ? ui.cardSubtle : ui.hover, 14)); title.setMaxLines(4); title.setEllipsize(TextUtils.TruncateAt.END);
            content.addView(title, new LinearLayout.LayoutParams(-1, -2)); ui.gap(content, 10);
        }
        ChatState.Run run = chat == null ? message.run : chat.runs.get(message.task + ":" + message.runId);
        if (run == null) run = message.run;
        String checklistKey = message.task + ":" + message.runId + ":checklist";
        boolean hasProgress = run != null && RunProgressViews.detail(ui, zh(), content, run.progress,
                !ChatState.terminal(message.status), expandedCalls.contains(checklistKey), () -> {
                    if (!expandedCalls.remove(checklistKey)) expandedCalls.add(checklistKey);
                    refreshDetail();
                });
        if (run == null || (run.thinkingChars == 0 && run.tools.isEmpty())) {
            if (hasProgress) return;
            TextView none = ui.text(t("此任务暂无可用的执行记录。", "No execution records for this task yet."), 13.5f, ui.dim); none.setPadding(0, ui.dp(10), 0, 0); content.addView(none); return;
        }
        if (!run.tools.isEmpty()) content.addView(activitySummary(run));
        // One timeline per Run: each thought and each tool call at its first recorded event, in event order.
        for (ChatState.Segment segment : run.segments) {
            if (segment.kind == ChatState.Kind.THOUGHT) content.addView(thinkingRow(run, segment,
                    !ChatState.terminal(message.status) && run.thinkingNow(segment)));
            else if (segment.calls != null) for (String call : segment.calls) {
                String time = run.callTimes.get(call);
                content.addView(toolRow(run.task, call, run.key + ":" + call, run.tools.get(call), time == null ? segment.time : time));
            }
        }
        if (run.truncated) { TextView note = ui.text(t("预览超过手机端上限，已截断；完整记录请在电脑端查看。", "Preview exceeded the mobile limit; see the computer for the full record."), 12, ui.amber); note.setPadding(0, ui.dp(10), 0, 0); content.addView(note); }
    }
    private static String thoughtKey(ChatState.Run run, ChatState.Segment segment) { return run.key + ":thought:" + segment.order; }
    private View thinkingRow(ChatState.Run run, ChatState.Segment segment, boolean live) {
        String key = thoughtKey(run, segment);
        boolean open = expandedCalls.contains(key);
        LinearLayout box = ui.column(0);
        box.setBackground(detailCard()); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2); p.bottomMargin = ui.dp(8); box.setLayoutParams(p);
        LinearLayout head = ui.row(); head.setMinimumHeight(ui.dp(40)); head.setPadding(ui.dp(12), 0, ui.dp(8), 0);
        head.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 14));
        String title = live ? t("思考中…", "Thinking…") : t("思考", "Thought");
        TextView label = ui.single(title, 14, ui.muted); label.setPadding(ui.dp(8), 0, ui.dp(10), 0); head.addView(label);
        String stamp = clock(segment.time, true);
        if (!stamp.isEmpty()) head.addView(ui.single(stamp, 12, ui.dim));
        head.setContentDescription(title + (stamp.isEmpty() ? "" : " · " + stamp) + (open ? t("，收起", ", collapse") : t("，展开", ", expand")));
        ui.press(head, 0, 8); head.setOnClickListener(view -> { if (!expandedCalls.remove(key)) expandedCalls.add(key); refreshDetail(); });
        box.addView(head);
        if (open) {
            TextView body = ui.text(segment.text.toString().trim(), ui.reading.chat(14), ui.muted);
            body.setLineSpacing(0, 1.4f); body.setPadding(ui.dp(24), 0, ui.dp(8), ui.dp(8)); body.setTextIsSelectable(true); box.addView(body);
        }
        return box;
    }
    private View toolRow(String taskId, String callId, String key, JSONObject tool, String time) {
        boolean open = expandedCalls.contains(key), running = s(tool, "type").equals("tool_execution_start"), failed = tool.optBoolean("isError");
        boolean unconfirmed = !running && !failed && tool.optBoolean("outcomeUnconfirmed");
        JSONObject args = tool.optJSONObject("args"); String name = s(tool, "toolName");
        String target = s(args, "command"); if (target.isEmpty()) target = s(args, "path"); if (target.isEmpty()) target = s(args, "pattern");
        if (target.isEmpty()) target = s(args, "query"); if (target.isEmpty()) target = s(args, "title");
        if (target.isEmpty()) target = s(args, "url"); if (target.isEmpty()) target = s(args, "action"); // Browser rows: page address (origin+path), else the action
        if (target.isEmpty() && (name.equals("read") || name.equals("write") || name.equals("edit"))) target = t("未知文件", "Unknown file");
        LinearLayout box = ui.column(0); box.setBackground(detailCard());
        LinearLayout.LayoutParams boxParams = new LinearLayout.LayoutParams(-1, -2); boxParams.bottomMargin = ui.dp(8); box.setLayoutParams(boxParams);
        LinearLayout head = ui.row(); head.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10));
        if (running) head.addView(ui.dot(ui.emerald, 7, true), new LinearLayout.LayoutParams(ui.dp(14), ui.dp(7)));
        else head.addView(ui.glyph(failed || unconfirmed ? "warning" : "check", failed ? ui.rose : unconfirmed ? ui.dim : ui.emerald, 14));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(9), 0, ui.dp(6), 0);
        LinearLayout first = ui.row();
        String toolTitle = ActivitySummary.title(name, zh());
        TextView title = ui.single(toolTitle, 12.5f, ui.ink); title.setTypeface(NativeUi.medium()); first.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
        String stamp = clock(time, true);
        if (!stamp.isEmpty()) { TextView at = ui.single(stamp, 11.5f, ui.dim); at.setPadding(0, 0, ui.dp(8), 0); first.addView(at); }
        JSONObject changes = tool.optJSONObject("changes");
        String trailing = unconfirmed ? t("结果未确认", "Outcome unconfirmed") : changes != null ? "+" + changes.optLong("added") + " −" + changes.optLong("removed") : tool.has("exitCode") ? getString(R.string.tool_exit_code, tool.optInt("exitCode")) : "";
        if (!trailing.isEmpty()) { TextView meta = ui.single(trailing, 11.5f, failed ? ui.rose : ui.dim); meta.setTypeface(android.graphics.Typeface.MONOSPACE); first.addView(meta); }
        labels.addView(first);
        if (!target.isEmpty()) {
            TextView detail = ui.mono(target.replace('\n', ' '), 11.5f, ui.dim); detail.setSingleLine(true);
            detail.setEllipsize(s(args, "command").isEmpty() ? TextUtils.TruncateAt.START : TextUtils.TruncateAt.END); detail.setPadding(0, ui.dp(2), 0, 0); labels.addView(detail);
        }
        head.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 13));
        ui.press(head, 0, 16); head.setOnClickListener(view -> { if (!expandedCalls.remove(key)) expandedCalls.add(key); refreshDetail(); });
        head.setContentDescription(toolTitle + (target.isEmpty() ? "" : " · " + target) + (open ? t(" · 已展开", " · expanded") : ""));
        box.addView(head);
        if (open) {
            LinearLayout more = ui.column(0); more.setPadding(ui.dp(33), 0, ui.dp(10), ui.dp(10));
            if (args != null) for (String field : new String[]{"command", "path", "pattern", "glob", "query", "title", "action", "url", "assigned_employee_id", "offset", "limit"}) {
                String valueText = s(args, field); if (valueText.isEmpty()) continue;
                TextView k = ui.single(fieldLabel(field), 11, ui.dim); k.setPadding(0, ui.dp(4), 0, ui.dp(2)); more.addView(k);
                TextView v = ui.mono(field.equals("assigned_employee_id") ? name(valueText) : valueText.replace("\n[bounded]", "\n…"), 12, ui.ink); v.setTextIsSelectable(true); more.addView(v);
            }
            String summary = s(tool, "summary");
            if (!summary.isEmpty()) {
                TextView k = ui.single(t("结果", "Result"), 11, ui.dim); k.setPadding(0, ui.dp(8), 0, ui.dp(3)); more.addView(k);
                HorizontalScrollView scroll = new HorizontalScrollView(this); scroll.setHorizontalScrollBarEnabled(false);
                TextView v = ui.mono(summary.replace("\n[bounded]", "\n…"), 11.5f, ui.muted); v.setTextIsSelectable(true); v.setPadding(ui.dp(10), ui.dp(8), ui.dp(10), ui.dp(8));
                scroll.setBackground(ui.shape(ui.dark ? ui.surface : ui.card, 12)); scroll.addView(v); more.addView(scroll, new LinearLayout.LayoutParams(-1, -2));
            }
            if (name.equals("bash") || name.equals("powershell")) {
                TextView fetch = ui.button(running ? t("查看当前输出", "View current output") : t("查看命令输出", "View command output"), NativeUi.Kind.SUBTLE,
                        () -> loadCommandOutput(taskId, callId));
                more.addView(fetch);
            }
            if (more.getChildCount() == 0) { TextView none = ui.text(t("没有可展示的参数或结果。", "No parameters or result to show."), 12, ui.dim); more.addView(none); }
            box.addView(more);
        }
        return box;
    }
    private void showTurnChanges(String rootId) {
        ApiClient client = api; ChatState scope = chat; int nav = navigation;
        if (client == null || scope == null || !scope.belongs(scope.tasks.get(rootId), s(conversation, "id"), botId, direct)) return;
        String workspace = workRoot(project);
        Map<String, String> localPaths = new LinkedHashMap<>();
        for (ChatState.Run run : scope.runs.values()) if (run.task.equals(rootId)) for (JSONObject tool : run.tools.values()) {
            String toolName = s(tool, "toolName");
            if (!s(tool, "type").equals("tool_execution_end") || tool.optBoolean("isError") || tool.optBoolean("outcomeUnconfirmed")
                    || !("write".equals(toolName) || "edit".equals(toolName))) continue;
            String path = TurnReview.path(s(tool.optJSONObject("args"), "path"), workspace);
            if (!path.isEmpty()) localPaths.put(path, name(s(scope.tasks.get(rootId), "assigned_employee_id")));
        }
        LinearLayout rows = ui.column(0);
        TextView state = ui.text(t("正在读取本轮记录…", "Loading turn records…"), 14, ui.muted); rows.addView(state);
        Dialog sheet = ui.sheet(t("本轮改动", "Changes this turn"), rows, true); sheet.show();
        // A computer with turn review answers /review (snapshot diff of the whole turn); an older one only /changes.
        call(() -> {
            try { return new Object[]{true, client.getObject("/api/tasks/" + q(rootId) + "/review?project_id=" + q(scope.project))}; }
            catch (ApiClient.Failure failure) {
                if (failure.status != 404 && failure.status != 405) throw failure;
                return new Object[]{false, client.getObject("/api/tasks/" + q(rootId) + "/changes")};
            }
        }, read -> {
            if (chat != scope || nav != navigation || !sheet.isShowing()) return;
            if ((Boolean) read[0]) showTurnReview(client, scope, rootId, (JSONObject) read[1], rows, state, sheet, nav);
            else showTurnRecords(client, scope, rootId, (JSONObject) read[1], workspace, localPaths, rows, state, sheet, nav);
        }, error -> { if (chat == scope && nav == navigation && sheet.isShowing()) state.setText(t("读取失败；旧电脑端可能不支持。", "Could not load. Older desktops may not support this.")); });
    }
    private void showTurnReview(ApiClient client, ChatState scope, String rootId, JSONObject data, LinearLayout rows, TextView state, Dialog sheet, int nav) {
        List<TurnReview.File> files = TurnReview.files(data, rootId, scope.project);
        if (files == null) { state.setText(t("未能核对本轮改动。", "Could not verify this turn's changes.")); return; }
        boolean snapshot = s(data, "baseline").equals("turn_snapshot");
        String label = files.isEmpty() ? t("本轮没有文件改动。", "No file changes this turn.")
                : snapshot ? t("本轮前后快照对比，不是当前 Git 状态。", "Before/after this turn, not the current Git state.")
                : t("显示当时保留的文本差异，不是当前 Git 状态。", "Shows retained text changes, not the current Git state.");
        String why = TurnReview.reason(s(data, "reason"), zh()); if (!why.isEmpty()) label += " " + why;
        if (data.optBoolean("shell_untracked") || data.optBoolean("incomplete")) label += t(" 终端影响或成员自报可能不完整。", " Shell effects or member reports may be incomplete.");
        if (files.size() > 50) label += t(" 显示前 50 个文件。", " Showing the first 50 files.");
        state.setText(label);
        int limit = 0;
        for (TurnReview.File file : files) {
            if (limit++ == 50) break;
            StringBuilder caption = new StringBuilder();
            for (String id : file.authors.isEmpty() ? new String[0] : file.authors.split(",")) caption.append(caption.length() > 0 ? "、" : "").append(name(id));
            if (file.binary) caption.append(caption.length() > 0 ? " · " : "").append(t("二进制", "binary"));
            else if (file.statsKnown) caption.append(caption.length() > 0 ? " · " : "").append("+").append(file.additions).append(" −").append(file.deletions);
            String path = file.path;
            rows.addView(ui.sheetRow(ui.glyph("file", ui.muted, 20), path, caption.toString(), false, () -> showReviewPatch(client, scope, rootId, path, sheet, nav)));
        }
    }
    private void showReviewPatch(ApiClient client, ChatState scope, String rootId, String path, Dialog parent, int nav) {
        if (chat != scope || nav != navigation || !parent.isShowing()) return;
        call(() -> client.getObject("/api/tasks/" + q(rootId) + "/review/file?project_id=" + q(scope.project) + "&path=" + q(path)), data -> {
            if (chat != scope || nav != navigation || !parent.isShowing()) return;
            if (!rootId.equals(s(data, "task_id")) || !scope.project.equals(s(data, "project_id")) || !path.equals(s(data, "path"))) return;
            ScrollView scroll = new ScrollView(this); TextView body = ui.mono(TurnReview.reviewDiff(data, zh()), 12, ui.ink);
            body.setTextIsSelectable(true); body.setPadding(ui.dp(14), ui.dp(12), ui.dp(14), ui.dp(12)); scroll.addView(body);
            new AlertDialog.Builder(this).setTitle(path).setView(scroll).setPositiveButton(t("关闭", "Close"), null).show();
        }, error -> { if (chat == scope && nav == navigation && parent.isShowing()) toast(t("无法读取本轮差异。", "Could not read this turn's diff.")); });
    }
    private void showTurnRecords(ApiClient client, ChatState scope, String rootId, JSONObject data, String workspace, Map<String, String> localPaths,
                                 LinearLayout rows, TextView state, Dialog sheet, int nav) {
        JSONArray members = data.optJSONArray("members");
        if (!rootId.equals(s(data, "task_id")) || !scope.project.equals(s(data, "project_id")) || (!data.has("members") || (members == null && !data.isNull("members")))) {
            state.setText(t("未能核对本轮改动。", "Could not verify this turn's changes.")); return;
        }
        boolean reported = false, shell = false;
        for (int i = 0; members != null && i < members.length() && i < 200; i++) {
            JSONObject member = members.optJSONObject(i); if (member == null) continue;
            JSONArray paths = member.optJSONArray("changed_files");
            shell |= member.optBoolean("shell");
            for (int j = 0; paths != null && j < paths.length() && j < 120; j++) {
                String path = TurnReview.path(paths.optString(j), workspace);
                if (path.isEmpty()) continue;
                reported |= !member.optBoolean("observed");
                localPaths.putIfAbsent(path, name(s(member, "employee_id")));
            }
        }
        String label = localPaths.isEmpty() ? t("没有改动记录。", "No changes recorded.")
                : t("显示当时保留的文本差异，不是当前 Git 状态。", "Shows retained text changes, not the current Git state.");
        if (shell || reported) label += t(" 终端影响或成员自报可能不完整。", " Shell effects or member reports may be incomplete.");
        if (localPaths.size() > 50) label += t(" 显示前 50 个文件。", " Showing the first 50 files.");
        state.setText(label);
        int limit = 0;
        for (Map.Entry<String, String> entry : localPaths.entrySet()) {
            if (limit++ == 50) break;
            String path = entry.getKey();
            rows.addView(ui.sheetRow(ui.glyph("file", ui.muted, 20), path, entry.getValue(), false,
                    () -> showTurnPatch(client, scope, rootId, path, sheet, nav)));
        }
    }

    private void showTurnPatch(ApiClient client, ChatState scope, String rootId, String path, Dialog parent, int nav) {
        if (chat != scope || nav != navigation || !parent.isShowing()) return;
        call(() -> client.getObject("/api/tasks/" + q(rootId) + "/changes/file?project_id=" + q(scope.project) + "&path=" + q(path)), data -> {
            if (chat != scope || nav != navigation || !parent.isShowing()) return;
            if (!rootId.equals(s(data, "task_id")) || !scope.project.equals(s(data, "project_id")) || !path.equals(s(data, "path"))) return;
            String patch = TurnReview.diff(data, zh());
            ScrollView scroll = new ScrollView(this); TextView body = ui.mono(patch, 12, ui.ink);
            body.setTextIsSelectable(true); body.setPadding(ui.dp(14), ui.dp(12), ui.dp(14), ui.dp(12)); scroll.addView(body);
            new AlertDialog.Builder(this).setTitle(path).setView(scroll).setPositiveButton(t("关闭", "Close"), null).show();
        }, error -> { if (chat == scope && nav == navigation && parent.isShowing()) toast(t("未保留差异或电脑端不可用。", "Retained diff unavailable.")); });
    }

    private void loadCommandOutput(String taskId, String callId) {
        ApiClient client = api; ChatState scope = chat; Dialog owner = detailSheet;
        if (client == null || scope == null || owner == null || taskId.isEmpty() || callId.isEmpty()) return;
        call(() -> client.getObject("/api/tasks/" + q(taskId) + "/command-output?tool_call_id=" + q(callId)), value -> {
            if (chat != scope || detailSheet != owner) return;
            if (!taskId.equals(s(value, "task_id")) || !callId.equals(s(value, "tool_call_id")) || !value.optBoolean("available", true)) {
                toast(t("电脑没有可读取的命令输出。", "The computer has no saved command output.")); return;
            }
            String output = s(value, "output");
            boolean clipped = value.optBoolean("truncated");
            boolean done = value.optBoolean("done");
            if (output.isEmpty()) output = done ? t("命令没有输出。", "No command output.") : t("命令正在运行，暂时没有输出。", "Running, no output yet.");
            ScrollView scroll = new ScrollView(this); TextView text = ui.mono(output, 12, ui.ink);
            text.setTextIsSelectable(true); text.setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12)); scroll.addView(text);
            new AlertDialog.Builder(this).setTitle(clipped ? t("命令输出（最近部分）", "Command output (tail)") : done ? t("命令输出", "Command output") : t("当前输出", "Current output"))
                    .setView(scroll).setPositiveButton(t("关闭", "Close"), null).show();
        }, error -> { if (chat == scope && detailSheet == owner) toast(t("未能读取命令输出。", "Could not load command output.")); });
    }
    private android.graphics.drawable.Drawable detailCard() { return ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 16) : ui.shape(ui.cardSubtle, 16); }
    private String fieldLabel(String field) {
        switch (field) {
            case "command": return t("命令", "Command"); case "path": return t("路径", "Path"); case "pattern": return t("模式", "Pattern");
            case "glob": return "Glob"; case "query": return t("查询", "Query"); case "title": return t("标题", "Title");
            case "assigned_employee_id": return t("成员", "Member"); case "offset": return t("起始行", "Offset"); case "limit": return t("行数", "Limit");
            default: return field;
        }
    }

    // ---------------------------------------------------------------- Inbox: approvals and questions

    // ---------------------------------------------------------------- Plan-first (先出方案)
    //
    // A root turn at awaiting_confirmation has a draft plan: GET /api/tasks/{id}/plan reads it, one
    // decision is one POST .../plan/decision with its own request ID. A lost answer locks the card
    // (nothing is re-sent) until GET .../plan/decision/{request_id} or a newer plan settles it.
    private static final class PlanCard {
        PlanFirst.Draft draft; PlanFirst.Lock lock;
        String fetched = "", error = "", busy = "", outcome = "";
        boolean loading, unsupported; int seq;
    }
    private final Map<String, PlanCard> planCards = new HashMap<>();
    /** Roots of this chat with a plan waiting for a decision, or whose decision is still being verified. */
    private List<JSONObject> planRoots() {
        List<JSONObject> out = new ArrayList<>();
        for (JSONObject task : chat.tasks.values()) {
            if (!s(task, "parent_id").isEmpty() || !chat.belongs(task, s(conversation, "id"), botId, direct)) continue;
            PlanCard card = planCards.get(s(task, "id"));
            if (PlanFirst.awaiting(task) || card != null && card.lock != null) out.add(task);
        }
        return out;
    }
    private String planStamp(List<JSONObject> roots) {
        StringBuilder out = new StringBuilder();
        for (JSONObject task : roots) {
            String id = s(task, "id"); PlanCard card = planCards.get(id); if (card == null) continue;
            out.append(id).append(card.fetched).append(card.loading).append(card.unsupported).append(card.error).append(card.busy).append(card.outcome)
                    .append(card.lock == null ? "" : card.lock.requestId).append(card.draft == null ? "" : card.draft.id + card.draft.revision + card.draft.state + card.draft.actions);
        }
        return out.toString();
    }
    private void loadPlan(String root, PlanCard card, String want) {
        ApiClient client = api; if (client == null || card.loading) return;
        int seq = ++card.seq; card.loading = true;
        call(() -> client.getObject("/api/tasks/" + q(root) + "/plan"), data -> {
            if (seq != card.seq) return;
            card.loading = false; card.fetched = want;
            PlanFirst.Draft draft = PlanFirst.parse(root, data);
            if (draft == null) card.error = t("方案格式无法识别。", "The plan could not be read.");
            else {
                if (draft.state.equals("awaiting_confirmation") && !(card.draft != null && card.draft.id.equals(draft.id) && card.draft.state.equals(draft.state))) card.outcome = "";
                card.draft = draft; card.error = "";
                if (card.lock != null && card.busy.isEmpty() && PlanFirst.closed(draft, card.lock)) verifyPlan(root, card);
            }
            renderInbox();
        }, error -> {
            if (seq != card.seq) return;
            card.loading = false; card.fetched = want;
            ApiClient.Failure failure = error instanceof ApiClient.Failure ? (ApiClient.Failure) error : null;
            if (failure != null && failure.status == 404) {
                // plan_not_found: no plan for this turn. Any other 404: an older computer without plan-first on the phone.
                if ("plan_not_found".equals(PlanFirst.code(failure.body))) { card.draft = null; card.error = ""; } else card.unsupported = true;
            } else card.error = failure != null && failure.status > 0 ? "HTTP " + failure.status : t("网络错误", "network error");
            renderInbox();
        });
    }
    private void decidePlan(String root, PlanCard card, String action, String note) {
        ApiClient client = api;
        if (client == null || card.draft == null || card.lock != null || !card.busy.isEmpty() || !actionsReady()) return;
        String requestId = PlanFirst.requestId();
        JSONObject body = PlanFirst.decision(card.draft, action, note, requestId);
        if (body == null) { toast(t("无法提交：方案已变化或批注无效。", "Cannot send: the plan changed or the note is invalid.")); return; }
        PlanFirst.Lock lock = new PlanFirst.Lock(requestId, action, card.draft.id, card.draft.revision);
        card.busy = action; card.outcome = ""; renderInbox();
        call(() -> client.send("POST", "/api/tasks/" + q(root) + "/plan/decision", body), data -> {
            card.busy = "";
            if (PlanFirst.validReceipt(data, root, lock)) settlePlan(card, data);
            else { card.lock = lock; card.outcome = PlanFirst.reason("", zh()); }
            renderInbox();
        }, error -> {
            card.busy = "";
            ApiClient.Failure failure = error instanceof ApiClient.Failure ? (ApiClient.Failure) error : null;
            String code = failure == null ? null : PlanFirst.rejected(failure.status, PlanFirst.code(failure.body));
            if (code != null) { card.lock = null; card.outcome = PlanFirst.reason(code, zh()); card.fetched = ""; }
            else { card.lock = lock; card.outcome = PlanFirst.reason("", zh()); }
            showNotice(card.outcome, true); renderInbox();
        });
    }
    /** GET only, never repeats the decision: this request's receipt, else the latest plan proving it can no longer apply. */
    private void verifyPlan(String root, PlanCard card) {
        ApiClient client = api; PlanFirst.Lock lock = card.lock;
        if (client == null || lock == null || !card.busy.isEmpty()) return;
        card.busy = "verify"; renderInbox();
        String receipt = "/api/tasks/" + q(root) + "/plan/decision/" + q(lock.requestId), plan = "/api/tasks/" + q(root) + "/plan";
        call(() -> PlanFirst.verify(root, lock, new PlanFirst.Reads() {
            @Override public JSONObject receipt() throws java.io.IOException { return client.getObject(receipt); }
            @Override public JSONObject plan() throws java.io.IOException { return client.getObject(plan); }
        }), check -> {
            card.busy = "";
            if (card.lock != lock) { renderInbox(); return; }
            if (check.receipt != null) {
                if (PlanFirst.validReceipt(check.receipt, root, lock)) settlePlan(card, check.receipt);
                else card.outcome = t("回执与这次操作不符，锁定保持不变。", "The receipt does not match this decision; the lock stays.");
            } else if (check.moved) {
                card.lock = null; card.draft = check.latest; card.fetched = "";
                card.outcome = t("这次操作没有生效：方案已被其他操作处理，已刷新为最新状态。", "This decision did not take effect: the plan was already handled elsewhere. Showing the latest state.");
                readTaskSnapshot(true);
            } else card.outcome = PlanFirst.reason("plan_decision_not_found", zh());
            renderInbox();
        }, error -> { card.busy = ""; card.outcome = PlanFirst.reason("", zh()); renderInbox(); });
    }
    private void settlePlan(PlanCard card, JSONObject receipt) {
        card.lock = null; card.fetched = "";
        String action = s(receipt, "action");
        card.outcome = action.equals("approve") ? t("已确认，团队开始执行。", "Confirmed; the team is starting.")
                : action.equals("cancel") ? t("已取消，本轮结束，没有创建成员任务。", "Cancelled; the turn ended with no member tasks.")
                : t("已提交修改意见，协调员正在重出第 " + receipt.optInt("next_revision", receipt.optInt("revision") + 1) + " 版方案。",
                    "Changes sent; the coordinator is drafting revision " + receipt.optInt("next_revision", receipt.optInt("revision") + 1) + ".");
        haptic(true); showNotice(card.outcome, false);
        readTaskSnapshot(true);
    }
    private void revisePlan(String root, PlanCard card) {
        EditText field = ui.field(t("写下需要修改的地方", "What should change"), PlanFirst.MAX_CHARS);
        field.setSingleLine(false); field.setMinLines(3); field.setMaxLines(8); field.setGravity(Gravity.TOP | Gravity.START);
        field.setInputType(android.text.InputType.TYPE_CLASS_TEXT | android.text.InputType.TYPE_TEXT_FLAG_MULTI_LINE | android.text.InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        LinearLayout content = ui.column(20); content.addView(field, new LinearLayout.LayoutParams(-1, -2));
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle(t("修改方案", "Revise the plan")).setView(content)
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("提交修改意见", "Send changes"), null).create();
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            String value = field.getText().toString().trim(); if (value.isEmpty()) { field.setError(t("请输入内容", "Enter a value")); return; }
            dialog.dismiss(); decidePlan(root, card, "revise", value);
        })); dialog.show();
    }
    private View planCardView(JSONObject task, PlanCard card, boolean allow) {
        String root = s(task, "id"); LinearLayout view = inboxCard(ui.amber);
        LinearLayout head = ui.row(); ImageView icon = ui.glyph("list", ui.amber, 16); icon.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5));
        icon.setBackground(ui.shape(NativeUi.alpha(ui.amber, .14f), 13)); head.addView(icon, new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26)));
        String state = card.draft == null ? "awaiting_confirmation" : card.draft.state;
        String title = getString(R.string.plan_waiting, name(s(task, "assigned_employee_id")))
                + (card.draft != null && card.draft.revision > 1 ? t(" · 第 " + card.draft.revision + " 版", " · revision " + card.draft.revision) : "");
        TextView heading = ui.single(title, 13.5f, ui.ink); heading.setTypeface(NativeUi.medium()); heading.setPadding(ui.dp(8), 0, 0, 0);
        head.addView(heading, new LinearLayout.LayoutParams(0, -2, 1)); view.addView(head); ui.gap(view, 6);
        if (card.unsupported) {
            TextView note = ui.text(t("电脑端版本较旧，手机暂不能确认方案；请在电脑上处理。", "This desktop version cannot confirm plans from the phone; decide on the computer."), 13, ui.muted);
            view.addView(note); return view;
        }
        TextView hint = ui.text(t("确认执行之前不会创建任何成员任务，也不会写入文件。", "No member task is created and no file is written until you confirm."), 11, ui.dim); view.addView(hint);
        if (!card.error.isEmpty()) {
            TextView retry = ui.button(t("方案读取失败：", "Could not read the plan: ") + card.error + t(" · 点按重试", " · Tap to retry"), NativeUi.Kind.SUBTLE, () -> { card.fetched = ""; card.error = ""; renderInbox(); });
            ui.gap(view, 6); view.addView(retry);
        } else if (card.draft == null) {
            TextView loading = ui.text(card.loading ? t("正在读取方案…", "Reading the plan…") : t("方案内容暂不可用。", "The plan is not available."), 13, ui.muted); loading.setPadding(0, ui.dp(6), 0, 0); view.addView(loading);
        } else if (state.equals("drafting")) {
            TextView drafting = ui.text(card.draft.revision > 1 ? t("协调员正在根据意见重出方案…", "The coordinator is revising the plan…") : t("协调员正在出方案…", "The coordinator is drafting a plan…"), 13, ui.muted);
            drafting.setPadding(0, ui.dp(6), 0, 0); view.addView(drafting);
        } else {
            if (!card.draft.summary.isEmpty()) { TextView summary = ui.text(card.draft.summary, 13.5f, ui.ink); summary.setPadding(0, ui.dp(6), 0, 0); summary.setTextIsSelectable(true); view.addView(summary); }
            int shown = 0;
            for (PlanFirst.Row row : card.draft.rows) {
                if (shown++ == 8) break;
                TextView line = ui.text((shown) + ". " + name(row.employee) + " · " + (row.title.isEmpty() ? row.key : row.title) + (row.readOnly ? t("（只读）", " (read-only)") : ""), 13, ui.muted);
                line.setPadding(0, ui.dp(4), 0, 0); view.addView(line);
            }
            if (card.draft.rows.size() > 8) { TextView more = ui.text(t("另有 " + (card.draft.rows.size() - 8) + " 项，可在电脑上查看完整方案。", (card.draft.rows.size() - 8) + " more; the full plan is on the computer."), 12, ui.dim); more.setPadding(0, ui.dp(4), 0, 0); view.addView(more); }
        }
        if (!card.outcome.isEmpty()) { TextView outcome = ui.text(card.outcome, 12.5f, card.lock != null ? ui.amber : ui.muted); outcome.setPadding(0, ui.dp(6), 0, 0); view.addView(outcome); }
        ui.gap(view, 10);
        LinearLayout actions = ui.row();
        List<TextView> buttons = new ArrayList<>();
        if (card.lock != null) {
            buttons.add(ui.button(card.busy.equals("verify") ? t("正在核实…", "Checking…") : t("核实结果", "Check result"), NativeUi.Kind.SUBTLE, () -> verifyPlan(root, card)));
        } else if (card.draft != null && state.equals("awaiting_confirmation")) {
            if (card.draft.allows("cancel")) buttons.add(ui.button(card.busy.equals("cancel") ? t("正在取消…", "Cancelling…") : t("取消", "Cancel"), NativeUi.Kind.SUBTLE,
                    () -> confirm(t("取消这个方案？", "Cancel this plan?"), t("本轮会结束，不会创建任何成员任务。", "The turn ends and no member task is created."), () -> decidePlan(root, card, "cancel", null))));
            if (card.draft.allows("revise") && !card.draft.firstKey().isEmpty()) buttons.add(ui.button(card.busy.equals("revise") ? t("正在提交…", "Sending…") : t("修改", "Revise"), NativeUi.Kind.SUBTLE, () -> revisePlan(root, card)));
            if (card.draft.allows("approve")) buttons.add(ui.button(card.busy.equals("approve") ? t("正在确认…", "Confirming…") : t("确认执行", "Confirm and run"), NativeUi.Kind.PRIMARY, () -> decidePlan(root, card, "approve", null)));
        }
        for (int i = 0; i < buttons.size(); i++) {
            TextView action = buttons.get(i); action.setEnabled(allow && card.busy.isEmpty()); action.setAlpha(action.isEnabled() ? 1f : .5f); action.setTextSize(13);
            action.setPadding(ui.dp(6), 0, ui.dp(6), 0); LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, ui.dp(40), 1); if (i < buttons.size() - 1) params.rightMargin = ui.dp(6);
            actions.addView(action, params);
        }
        if (!buttons.isEmpty()) view.addView(actions);
        return view;
    }
    private void renderInbox() {
        if (!inChat || chat == null || inbox == null) return;
        List<JSONObject> permissions = new ArrayList<>(), questions = new ArrayList<>();
        for (JSONObject value : chat.permissions.rows.values()) if (inboxHere(value)) permissions.add(value);
        for (JSONObject value : chat.questions.rows.values()) if (inboxHere(value)) questions.add(value);
        boolean allowPermissions = chat.permissions.confirmed && actionsReady(), allowQuestions = chat.questions.confirmed && actionsReady();
        List<JSONObject> plans = planRoots();
        for (JSONObject task : plans) {
            String id = s(task, "id"), want = s(task, "plan_state") + ":" + s(task, "status") + ":" + s(task, "phase");
            PlanCard card = planCards.get(id); if (card == null) { card = new PlanCard(); planCards.put(id, card); }
            if (!card.unsupported && !card.loading && card.busy.isEmpty() && !want.equals(card.fetched)) loadPlan(id, card, want);
        }
        String stamp = permissions.toString() + questions.toString() + pendingActions + sshStamp() + allowPermissions + allowQuestions + chat.permissions.failed + chat.questions.failed + planStamp(plans) + actionsReady();
        if (stamp.equals(inboxStamp)) return;
        inboxStamp = stamp; inbox.removeAllViews();
        boolean sudo = sudoCards();
        boolean degraded = chat.permissions.failed || chat.questions.failed;
        if (degraded) {
            String kind = chat.permissions.failed && chat.questions.failed ? t("审批和问题", "Approvals and questions") : chat.permissions.failed ? t("审批", "Approvals") : t("问题", "Questions");
            TextView retry = ui.button(kind + t("未同步 · 点按重试", " not synced · Tap to retry"), NativeUi.Kind.SUBTLE,
                    () -> { if (chat.permissions.failed) readInbox(chat, true, false); if (chat.questions.failed) readInbox(chat, false, false); });
            inbox.addView(retry);
        }
        for (JSONObject value : permissions) {
            String id = s(value, "id"); LinearLayout card = inboxCard(ui.amber);
            LinearLayout head = ui.row(); ImageView shield = ui.glyph("shield", ui.amber, 16); shield.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5));
            shield.setBackground(ui.shape(NativeUi.alpha(ui.amber, .14f), 13)); head.addView(shield, new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26)));
            TextView title = ui.single(getString(R.string.member_needs_approval, name(s(value, "employee_id"))), 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); title.setPadding(ui.dp(8), 0, 0, 0);
            head.addView(title, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(head); ui.gap(card, 6);
            String capabilityLabel = PermissionModes.title(s(value, "capability"), zh());
            TextView capability = ui.mono(capabilityLabel + " · " + s(value, "resource"), 12, ui.muted); capability.setTextIsSelectable(true); card.addView(capability);
            if (!s(value, "reason").isEmpty()) { TextView reason = ui.text(s(value, "reason"), 13, ui.muted); reason.setPadding(0, ui.dp(4), 0, 0); card.addView(reason); }
            TextView note = ui.text(t("操作以电脑当前账号执行，不是沙箱。", "Runs as the computer account; not a sandbox."), 11, ui.dim); note.setPadding(0, ui.dp(4), 0, 0); card.addView(note);
            ui.gap(card, 10);
            LinearLayout actions = ui.row();
            TextView deny = ui.button(t("拒绝", "Deny"), NativeUi.Kind.SUBTLE, () -> resolvePermission(value, false, false));
            // allowed_scopes ["once"] (e.g. a Loop publish approval) never offers a project-wide grant; older computers omit it.
            boolean projectScope = PermissionModes.projectScopeAllowed(value);
            if (!projectScope) { TextView once = ui.text(t("此项操作只能逐次批准。", "This can only be approved once at a time."), 11, ui.dim); once.setPadding(0, ui.dp(4), 0, 0); card.addView(once); ui.gap(card, 6); }
            TextView always = !projectScope ? null : ui.button(t("本项目", "Project"), NativeUi.Kind.SUBTLE, () -> confirm(t("持续授权此项目？", "Allow for this project?"), capabilityLabel + "\n" + t("后续操作将按保存的项目策略自动放行，可在输入框下方的「项目权限」中撤销。", "Future operations use the saved project policy. Revoke it under Project permissions below the composer."), () -> resolvePermission(value, true, true)));
            TextView allow = ui.button(t("允许一次", "Allow once"), NativeUi.Kind.PRIMARY, () -> resolvePermission(value, true, false));
            TextView[] buttons = always == null ? new TextView[]{deny, allow} : new TextView[]{deny, always, allow};
            for (int i = 0; i < buttons.length; i++) {
                TextView action = buttons[i]; action.setEnabled(allowPermissions && !pendingActions.contains(id)); action.setAlpha(action.isEnabled() ? 1f : .5f); action.setTextSize(13);
                action.setPadding(ui.dp(6), 0, ui.dp(6), 0); LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, ui.dp(40), 1); if (i < buttons.length - 1) params.rightMargin = ui.dp(6);
                actions.addView(action, params);
            }
            card.addView(actions); inbox.addView(card);
        }
        for (JSONObject value : questions) {
            String id = s(value, "id"); LinearLayout card = inboxCard(ui.accent);
            LinearLayout head = ui.row(); head.addView(avatar(s(value, "employee_id"), 20));
            TextView title = ui.single(getString(R.string.member_needs_answer, name(s(value, "employee_id"))), 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); title.setPadding(ui.dp(8), 0, 0, 0);
            head.addView(title, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(head); ui.gap(card, 8);
            TextView question = ui.text(s(value, "question"), 14.5f, ui.ink); question.setTextIsSelectable(true); card.addView(question); ui.gap(card, 10);
            JSONArray options = value.optJSONArray("options");
            if (options != null) for (int i = 0; i < options.length(); i++) {
                final int choice = i; JSONObject option = options.optJSONObject(i);
                LinearLayout row = ui.row(); row.setPadding(ui.dp(12), ui.dp(9), ui.dp(10), ui.dp(9)); row.setMinimumHeight(ui.dp(44));
                LinearLayout labels = ui.column(0);
                TextView label = ui.text(s(option, "label"), 14, ui.ink); label.setTypeface(NativeUi.medium()); labels.addView(label);
                if (!s(option, "description").isEmpty()) { TextView description = ui.text(s(option, "description"), 12.5f, ui.muted); description.setPadding(0, ui.dp(2), 0, 0); labels.addView(description); }
                row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1)); row.addView(ui.glyph("chevron_right", ui.dim, 14));
                ui.press(row, ui.dark ? ui.outline(ui.card, ui.borderMedium, 14) : ui.shape(ui.cardSubtle, 14), 14); row.setEnabled(allowQuestions && !pendingActions.contains(id)); row.setAlpha(row.isEnabled() ? 1f : .5f);
                row.setOnClickListener(view -> answer(value, object("choice_index", choice)));
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(6); card.addView(row, params);
            }
            LinearLayout actions = ui.row();
            TextView custom = ui.button(t("自定义回答", "Custom answer"), NativeUi.Kind.GHOST, () -> prompt(t("回答", "Your answer"), "", "", text -> answer(value, object("text", text))));
            TextView cancel = ui.button(t("取消此问题", "Cancel question"), NativeUi.Kind.GHOST, () -> answer(value, object("cancelled", true)));
            custom.setTextColor(ui.accent); cancel.setTextColor(ui.dim); custom.setTextSize(13); cancel.setTextSize(13);
            custom.setEnabled(allowQuestions && !pendingActions.contains(id)); cancel.setEnabled(allowQuestions && !pendingActions.contains(id));
            actions.addView(custom, new LinearLayout.LayoutParams(0, ui.dp(40), 1)); actions.addView(cancel, new LinearLayout.LayoutParams(0, ui.dp(40), 1));
            card.addView(actions); inbox.addView(card);
        }
        boolean allowPlans = actionsReady() && !readOnlyChat();
        for (JSONObject task : plans) inbox.addView(planCardView(task, planCards.get(s(task, "id")), allowPlans));
        boolean banner = sshBanner();
        inboxScroll.setVisibility(permissions.isEmpty() && questions.isEmpty() && plans.isEmpty() && !degraded && !sudo && !banner ? View.GONE : View.VISIBLE); resizeInbox();
    }
    private LinearLayout inboxCard(int accent) {
        LinearLayout card = ui.column(0); card.setPadding(ui.dp(16), ui.dp(14), ui.dp(14), ui.dp(14));
        card.setBackground(ui.dark ? ui.outline(ui.card, NativeUi.alpha(accent, .45f), 20) : ui.shape(ui.pill, 20)); ui.floating(card, 2);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(4), ui.dp(2), ui.dp(4), ui.dp(10)); card.setLayoutParams(params);
        return card;
    }
    private void resizeInbox() {
        if (!inChat || inboxScroll == null || inboxScroll.getVisibility() == View.GONE) return;
        int available = Math.max(ui.dp(200), root.getHeight() - root.getPaddingTop() - root.getPaddingBottom());
        int cap = Math.max(ui.dp(90), Math.min(ui.dp(300), (int) (available * .40f)));
        inbox.measure(View.MeasureSpec.makeMeasureSpec(Math.max(1, root.getWidth() - ui.dp(20)), View.MeasureSpec.AT_MOST), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        ViewGroup.LayoutParams params = inboxScroll.getLayoutParams(); int desired = Math.min(cap, inbox.getMeasuredHeight());
        if (params.height != desired) { params.height = desired; inboxScroll.setLayoutParams(params); }
    }
    private boolean inboxHere(JSONObject value) {
        return chat != null && "pending".equals(s(value, "status")) && chat.belongs(chat.tasks.get(s(value, "task_id")), s(conversation, "id"), botId, direct);
    }
    /** Check again at submit time: a confirmation or custom answer dialog may outlive the displayed card. */
    private boolean currentPrompt(JSONObject value, boolean permission) {
        if (!inChat || !actionsReady() || !chat.project.equals(s(project, "id")) || !inboxHere(value)) return false;
        InboxSnapshot<JSONObject> snapshot = permission ? chat.permissions : chat.questions;
        JSONObject current = snapshot.rows.get(s(value, "id"));
        return snapshot.confirmed && current != null && value.toString().equals(current.toString());
    }
    private void resolvePermission(JSONObject value, boolean allow, boolean persistent) {
        String id = s(value, "id"); if (pendingActions.contains(id) || api == null || !currentPrompt(value, true)) return;
        if (persistent && !PermissionModes.projectScopeAllowed(value)) return; // the computer accepts this approval only once
        ApiClient client = api; ChatState selected = chat; pendingActions.add(id); renderInbox();
        call(() -> client.send("POST", "/api/permissions/" + q(id) + "/resolve", object("allow", allow, "scope", persistent ? "project" : "once")), result -> {
            pendingActions.remove(id); if (currentProject(selected)) { haptic(true); selected.permissions.changed(); selected.permissions.rows.remove(id); renderInbox(); readInbox(chat, true, true); if (allow && persistent) loadPolicy(); }
        }, error -> { pendingActions.remove(id); displayError(error, true); if (currentProject(selected)) { selected.permissions.changed(); renderInbox(); readInbox(chat, true, true); } });
    }
    private void answer(JSONObject value, JSONObject result) {
        String id = s(value, "id"); if (pendingActions.contains(id) || api == null || !currentPrompt(value, false)) return;
        try { result.put("task_id", s(value, "task_id")).put("run_id", s(value, "run_id")); } catch (Exception impossible) { return; }
        ApiClient client = api; ChatState selected = chat; pendingActions.add(id); renderInbox();
        call(() -> client.send("POST", "/api/questions/" + q(id) + "/answer", result), response -> {
            pendingActions.remove(id); if (currentProject(selected)) { haptic(true); selected.questions.changed(); selected.questions.rows.remove(id); renderInbox(); readInbox(chat, false, true); }
        }, error -> { pendingActions.remove(id); displayError(error, true); if (currentProject(selected)) { selected.questions.changed(); renderInbox(); readInbox(chat, false, true); } });
    }

    // ---------------------------------------------------------------- Project permission mode (as desktop web/permissions.js)

    /** Workspace root shown to the user: the local folder, or the canonical remote root of an SSH project. */
    private static String workRoot(JSONObject value) {
        if (value == null) return "";
        JSONObject workspace = value.optJSONObject("workspace");
        return workspace != null && SshState.remote(s(workspace, "kind")) ? s(workspace, "canonical_root") : s(value, "root_path");
    }
    /** Loop-owned and archived conversations may look at the policy but not change it. */
    private boolean readOnlyChat() { return loopChat() || (!direct && conversation != null && conversation.optBoolean("archived")); }
    private static void lock(View view, boolean locked) { view.setEnabled(!locked); view.setAlpha(locked ? .5f : 1f); }
    /** Sheet rows clamp to one line; permission wording must stay readable on a narrow phone. */
    private static void wrapRow(LinearLayout row) {
        for (int i = 0; i < row.getChildCount(); i++) {
            if (!(row.getChildAt(i) instanceof LinearLayout)) continue;
            LinearLayout labels = (LinearLayout) row.getChildAt(i);
            for (int j = 0; j < labels.getChildCount(); j++) if (labels.getChildAt(j) instanceof TextView) { TextView text = (TextView) labels.getChildAt(j); text.setSingleLine(false); text.setMaxLines(6); text.setEllipsize(null); }
        }
    }
    private static List<String> capabilities(JSONObject policy) {
        List<String> out = new ArrayList<>(); JSONArray values = policy.optJSONArray("capabilities");
        if (values != null) for (int i = 0; i < values.length(); i++) { String value = values.optString(i); if (!value.isEmpty() && !out.contains(value)) out.add(value); }
        return out;
    }
    private boolean policyKnown() { return policySaved != null && project != null && policyProject.equals(s(project, "id")); }
    /** Reads the saved policy of the current project; the last acknowledged list stays on the chip while re-reading. */
    private void loadPolicy() {
        if (api == null || project == null || workRoot(project).isEmpty()) { policyProject = ""; policySaved = null; policyLoading = policyFailed = policyBusy = false; policySeq++; policyChanged(); return; }
        String id = s(project, "id");
        if (!id.equals(policyProject)) { policyProject = id; policySaved = null; policyBinding = null; policyBusy = false; policyNote = ""; }
        else if (policyBusy) return; // a save is in flight; its answer is the newer truth
        ApiClient client = api; int seq = ++policySeq; policyLoading = true; policyFailed = false; policyChanged();
        call(() -> client.getObject("/api/permission-policy?project_id=" + q(id)), value -> {
            if (seq != policySeq || !id.equals(policyProject)) return;
            policyLoading = false; policySaved = capabilities(value); policyBinding = PermissionModes.bindingRevision(value); policyChanged();
        }, error -> {
            if (seq != policySeq || !id.equals(policyProject)) return;
            // Never keep or assume a mode the server did not confirm.
            policyLoading = false; policyFailed = true; policySaved = null; policyBinding = null; policyChanged();
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 401) displayError(error, false);
        });
    }
    private void policyChanged() { updateMeta(); fillPolicy(); if (capabilityRefresh != null) capabilityRefresh.run(); }
    private void closePolicy() {
        capabilityRefresh = null;
        if (capabilitySheet != null) { Dialog sheet = capabilitySheet; capabilitySheet = null; sheet.dismiss(); }
        if (policySheet != null) { Dialog sheet = policySheet; policySheet = null; policyBody = null; sheet.dismiss(); }
    }
    private void permissionSheet() {
        if (api == null || project == null || workRoot(project).isEmpty()) return;
        closePolicy();
        LinearLayout body = ui.column(0); body.setPadding(0, ui.dp(4), 0, ui.dp(8));
        Dialog sheet = ui.sheet(t("项目权限", "Project permissions"), body, false);
        sheet.setOnDismissListener(dialog -> { if (policySheet == sheet) { policySheet = null; policyBody = null; } });
        policySheet = sheet; policyBody = body; policyNote = ""; sheet.show();
        // Rows are offered only for a policy read just now, never for a remembered one.
        if (policyBusy) fillPolicy(); else loadPolicy();
    }
    private void fillPolicy() {
        LinearLayout body = policyBody; if (body == null || policySheet == null || project == null) return;
        body.removeAllViews();
        TextView path = ui.mono(workRoot(project), 12, ui.muted); path.setTextIsSelectable(true); path.setPadding(ui.dp(22), ui.dp(2), ui.dp(22), ui.dp(10)); body.addView(path);
        if (!policyKnown() || policyLoading) {
            TextView state = ui.text(policyLoading ? t("正在读取实际授权…", "Reading saved policy…") : t("无法读取授权；不会使用猜测的权限模式。", "Policy unavailable; no assumed permission mode."), 13.5f, policyLoading ? ui.dim : ui.rose);
            state.setPadding(ui.dp(22), ui.dp(6), ui.dp(22), ui.dp(12)); body.addView(state);
            if (!policyLoading) {
                TextView retry = ui.button(t("重试", "Retry"), NativeUi.Kind.SUBTLE, this::loadPolicy);
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(20), 0, ui.dp(20), ui.dp(8)); body.addView(retry, params);
            }
            return;
        }
        boolean readOnly = readOnlyChat(), locked = readOnly || policyBusy; String mode = PermissionModes.mode(policySaved);
        String[][] modes = {
                {PermissionModes.ASK, "每次询问", "Ask each time", "写入、命令及工具操作按需确认", "Confirm writes, commands and tool operations"},
                {PermissionModes.FILES, "允许项目编辑", "Allow project edits", "自动允许项目文件写入，终端仍需确认", "Allow project file writes; shell still asks"},
                {PermissionModes.TRUSTED, "信任此项目", "Trust this project", "允许文件、终端和已接入工具；不是系统沙箱", "Allow files, shell and connected tools; not an OS sandbox"}};
        for (String[] row : modes) {
            LinearLayout item = ui.sheetRow(null, t(row[1], row[2]), t(row[3], row[4]), mode.equals(row[0]), () -> applyMode(row[0]));
            wrapRow(item); lock(item, locked); body.addView(item);
        }
        if (mode.equals(PermissionModes.CUSTOM)) {
            LinearLayout item = ui.sheetRow(null, t("自定义权限", "Custom permissions"), PermissionModes.titles(policySaved, zh()), true, () -> {});
            wrapRow(item); item.setClickable(false); body.addView(item);
        }
        LinearLayout custom = ui.sheetRow(ui.glyph("settings", ui.muted, 20), t("自定义能力与撤销授权…", "Custom capabilities & revoke…"), null, false, this::capabilitySheet);
        wrapRow(custom); lock(custom, policyBusy); body.addView(custom);
        if (!policyNote.isEmpty()) { TextView problem = ui.text(policyNote, 12.5f, ui.rose); problem.setPadding(ui.dp(26), ui.dp(6), ui.dp(26), 0); body.addView(problem); }
        if (readOnly) {
            TextView fixed = ui.text(loopChat() ? t("Loop 专属会话只能查看权限；请在普通会话中修改。", "Loop conversations can only view permissions; change them from a regular conversation.")
                    : t("已归档会话只能查看权限。", "Archived conversations can only view permissions."), 12.5f, ui.amber);
            fixed.setPadding(ui.dp(26), ui.dp(6), ui.dp(26), 0); body.addView(fixed);
        }
        TextView note = ui.text(t("保存到当前项目及真实目录，直到撤销；提高权限仍需明确确认。", "Saved for this project and canonical root until revoked. Escalation requires confirmation."), 12.5f, ui.dim);
        note.setPadding(ui.dp(26), ui.dp(8), ui.dp(26), ui.dp(4)); body.addView(note);
    }
    private void applyMode(String mode) {
        List<String> values = PermissionModes.preset(mode);
        if (values == null || !policyKnown() || mode.equals(PermissionModes.mode(policySaved))) return;
        savePolicy(values);
    }
    /** Replaces the whole saved list. Only an escalation asks first; nothing changes on screen until the server answers. */
    private void savePolicy(List<String> values) {
        if (api == null || policyBusy || policyLoading || !policyKnown() || readOnlyChat()) return;
        Runnable write = () -> {
            if (api == null || policyBusy || policyLoading || !policyKnown() || readOnlyChat()) return;
            ApiClient client = api; String id = policyProject; int seq = ++policySeq; policyBusy = true; policyNote = ""; policyChanged();
            Long binding = policyBinding; // echoed only when the read reported one (older computers do not)
            call(() -> client.send("POST", "/api/permission-policy", PermissionModes.policyWrite(id, values, binding)), value -> {
                if (seq != policySeq || !id.equals(policyProject)) return;
                policyBusy = false; policySaved = capabilities(value); policyBinding = PermissionModes.bindingRevision(value); haptic(true);
                if (capabilitySheet != null) { Dialog sheet = capabilitySheet; capabilitySheet = null; capabilityRefresh = null; sheet.dismiss(); }
                policyChanged();
                toast(t("已保存，立即用于后续工具调用。撤销不会回滚已执行操作。", "Saved. Applies to subsequent tool calls immediately. Revocation does not undo completed actions."));
            }, error -> {
                if (seq != policySeq || !id.equals(policyProject)) return;
                // The answer may have been lost after the server saved: read the real policy, never resend.
                policyBusy = false;
                if (error instanceof ApiClient.Failure && PermissionModes.staleBinding(((ApiClient.Failure) error).status, ((ApiClient.Failure) error).body)) {
                    // The project folder was re-bound since this policy was read: nothing was saved.
                    policyNote = t("项目目录已重新绑定，未保存；已重新读取授权，请确认后再改。", "The project folder was re-bound; nothing was saved. The policy was read again; review it before changing.");
                    showNotice(policyNote, true);
                } else {
                    policyNote = t("保存结果未确认，未自动重发；已重新读取实际授权。", "Save not confirmed and not retried; the saved policy was read again.");
                    displayError(error, true);
                }
                if (api != null) loadPolicy();
            });
        };
        if (PermissionModes.escalates(policySaved, values)) confirm(t("提高项目权限？", "Raise project permissions?"),
                t("持续授权只应用于此项目，但终端/插件可使用你的系统账号访问项目外资源，并非沙箱。授权将保存在本机，直到你撤销。继续？", "This persistent grant applies to this project, but shell/plugins can access resources outside it as your OS account, not a sandbox. It is saved locally until revoked. Continue?"), write);
        else write.run();
    }
    private void capabilitySheet() {
        if (!policyKnown() || policyLoading || capabilitySheet != null) return;
        LinearLayout body = ui.column(0); body.setPadding(0, ui.dp(4), 0, ui.dp(12));
        TextView path = ui.mono(workRoot(project), 12, ui.muted); path.setTextIsSelectable(true); path.setPadding(ui.dp(22), ui.dp(2), ui.dp(22), ui.dp(8)); body.addView(path);
        boolean readOnly = readOnlyChat(); List<CheckBox> boxes = new ArrayList<>(); List<View> rows = new ArrayList<>();
        for (String[] row : PermissionModes.CAPABILITIES) {
            LinearLayout item = ui.row(); item.setPadding(ui.dp(12), ui.dp(8), ui.dp(16), ui.dp(8)); item.setMinimumHeight(ui.dp(56));
            CheckBox box = new CheckBox(this); box.setChecked(policySaved.contains(row[0])); box.setTag(row[0]); box.setClickable(false); box.setFocusable(false); box.setSaveEnabled(false);
            box.setButtonTintList(android.content.res.ColorStateList.valueOf(ui.dark ? ui.accent : ui.send)); box.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
            item.addView(box, new LinearLayout.LayoutParams(-2, -2));
            LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(6), 0, 0, 0);
            labels.addView(ui.text(t(row[1], row[2]), 15, ui.ink)); TextView hint = ui.text(t(row[3], row[4]), 12.5f, ui.dim); hint.setPadding(0, ui.dp(3), 0, 0); labels.addView(hint);
            item.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
            Runnable describe = () -> item.setContentDescription(t(row[1], row[2]) + " · " + t(row[3], row[4]) + " · " + (box.isChecked() ? t("已授权", "granted") : t("未授权", "not granted")));
            describe.run(); ui.press(item, 0, 16); item.setOnClickListener(view -> { box.toggle(); describe.run(); });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(10), 0, ui.dp(10), ui.dp(2)); body.addView(item, params);
            boxes.add(box); rows.add(item);
        }
        TextView save = ui.button(t("保存项目权限", "Save project permissions"), NativeUi.Kind.PRIMARY, () -> {
            List<String> values = new ArrayList<>(); for (CheckBox box : boxes) if (box.isChecked()) values.add((String) box.getTag());
            savePolicy(values);
        });
        TextView revoke = ui.button(t("撤销全部授权", "Revoke all grants"), NativeUi.Kind.DANGER, () -> savePolicy(new ArrayList<>()));
        LinearLayout.LayoutParams saveParams = new LinearLayout.LayoutParams(-1, -2); saveParams.setMargins(ui.dp(20), ui.dp(12), ui.dp(20), ui.dp(8)); body.addView(save, saveParams);
        LinearLayout.LayoutParams revokeParams = new LinearLayout.LayoutParams(-1, -2); revokeParams.setMargins(ui.dp(20), 0, ui.dp(20), ui.dp(4)); body.addView(revoke, revokeParams);
        if (readOnly) { TextView fixed = ui.text(t("此会话只能查看权限。", "This conversation can only view permissions."), 12.5f, ui.amber); fixed.setPadding(ui.dp(26), ui.dp(6), ui.dp(26), 0); body.addView(fixed); }
        TextView note = ui.text(t("保存到当前项目及真实目录，直到撤销；提高权限仍需明确确认。", "Saved for this project and canonical root until revoked. Escalation requires confirmation."), 12.5f, ui.dim);
        note.setPadding(ui.dp(26), ui.dp(8), ui.dp(26), ui.dp(4)); body.addView(note);
        capabilityRefresh = () -> {
            boolean locked = readOnly || policyBusy || policyLoading || !policyKnown();
            for (View row : rows) lock(row, locked);
            lock(save, locked); lock(revoke, locked);
        };
        capabilityRefresh.run();
        Dialog sheet = ui.sheet(t("自定义能力", "Custom capabilities"), body, true);
        sheet.setOnDismissListener(dialog -> { if (capabilitySheet == sheet) { capabilitySheet = null; capabilityRefresh = null; } });
        capabilitySheet = sheet; sheet.show();
    }
    /** Composer meta chips: the saved permission mode and, for SSH projects, the connection dot. */
    private void updateMeta() {
        if (!inChat || permissionChip == null || workspaceChip == null || project == null) return;
        boolean known = policyKnown(), remote = sshProject(); String mode = known ? PermissionModes.mode(policySaved) : "";
        SshState.Link link = sshLink();
        String stamp = mode + "|" + known + policyFailed + zh() + "|" + (remote ? link.name() : "");
        if (stamp.equals(metaStamp)) return;
        metaStamp = stamp;
        String label = !known ? (policyFailed ? t("权限未载入", "Permissions unavailable") : "…") : mode.equals(PermissionModes.ASK) ? t("询问", "Ask")
                : mode.equals(PermissionModes.FILES) ? t("编辑", "Edits") : mode.equals(PermissionModes.TRUSTED) ? t("信任", "Trusted") : t("自定义", "Custom");
        int color = known && mode.equals(PermissionModes.TRUSTED) ? ui.amber : ui.muted;
        permissionChip.setText(label); permissionChip.setTextColor(color); ui.setStartIcon(permissionChip, "shield", color, 15);
        permissionChip.setContentDescription(t("项目权限：", "Project permissions: ") + (known || policyFailed ? label : t("读取中", "loading")));
        if (!remote) return;
        int dot = link == SshState.Link.CONNECTED ? ui.emerald : link == SshState.Link.CONNECTING ? ui.amber : link == SshState.Link.OFFLINE ? ui.rose : ui.dim;
        GradientDrawable mark = ui.shape(dot, 4); mark.setBounds(0, 0, ui.dp(8), ui.dp(8));
        workspaceChip.setCompoundDrawablesRelative(workspaceChip.getCompoundDrawablesRelative()[0], null, mark, null);
        workspaceChip.setContentDescription(t("SSH 工作区 ", "SSH workspace ") + workRoot(project) + " · " + linkLabel(link));
    }

    // ---------------------------------------------------------------- SSH reconnect for existing remote projects

    private boolean sshProject() { return project != null && SshState.remote(s(project.optJSONObject("workspace"), "kind")); }
    private String sshAuthority() { return project == null ? "" : s(project.optJSONObject("workspace"), "authority_id"); }
    private SshState.Link sshLink() { return SshState.link(sshAuthority(), sshConnections, sshBusy); }
    private String linkLabel(SshState.Link link) {
        switch (link) {
            case CONNECTED: return t("已连接", "Connected");
            case CONNECTING: return t("正在连接…", "Connecting…");
            case OFFLINE: return t("未连接", "Not connected");
            default: return t("状态读取中", "Checking…");
        }
    }
    private static List<SshState.Connection> connections(JSONArray values) {
        List<SshState.Connection> out = new ArrayList<>();
        for (int i = 0; i < values.length(); i++) { JSONObject value = values.optJSONObject(i); if (value != null) out.add(new SshState.Connection(s(value, "id"), s(value, "profile_id"), s(value, "authority_id"), s(value, "stage"), s(value, "profile_label"))); }
        return out;
    }
    /** Optional SSH reads ride along with the scope refresh; a failure leaves the state unknown rather than failing the chat. */
    private static JSONArray quiet(ApiClient client, String path) {
        try { return client.getArray(path); } catch (java.io.IOException unavailable) { return null; }
    }
    private void storeSsh(JSONArray live, JSONArray prompts) {
        sshConnections = live == null ? null : connections(live);
        if (prompts == null) return;
        sudoPrompts.clear(); String id = project == null ? "" : s(project, "id");
        for (int i = 0; i < prompts.length(); i++) { JSONObject value = prompts.optJSONObject(i); if (value != null && !s(value, "id").isEmpty() && id.equals(s(value, "project_id"))) sudoPrompts.add(value); }
    }
    private void loadSsh() {
        if (api == null || !inChat || chat == null || !sshProject()) return;
        ApiClient client = api; ChatState selected = chat;
        call(() -> new JSONArray[]{quiet(client, "/api/ssh/connections"), quiet(client, "/api/ssh/credentials/pending")},
                values -> { if (currentProject(selected) && selected.project.equals(s(project, "id"))) { storeSsh(values[0], values[1]); sshChanged(); } }, ignored -> { });
    }
    private void sshChanged() { if (inChat && timeline != null && chat != null) { renderInbox(); renderMessages(false); } }
    private String sshStamp() { return sshProject() ? "|" + sshLink() + sshBusy + sudoPrompts : ""; }
    /** Ends any reconnect in progress without touching the server: late answers and the status poll are dropped. */
    private void pauseSsh() { sshSeq++; sshBusy = false; sshReady = null; if (sshPoll != null) { main.removeCallbacks(sshPoll); sshPoll = null; } }
    private void resetSsh() {
        pauseSsh(); sudoPrompts.clear(); sshConnections = null;
        if (sshDialog != null) { Dialog sheet = sshDialog; sshDialog = null; sheet.dismiss(); }
    }
    private void sshAbort() { sshBusy = false; sshReady = null; sshChanged(); loadSsh(); }
    private static JSONObject errorJson(Exception error) {
        if (!(error instanceof ApiClient.Failure) || ((ApiClient.Failure) error).body.isEmpty()) return null;
        try { return new JSONObject(((ApiClient.Failure) error).body); } catch (org.json.JSONException invalid) { return null; }
    }
    /** The server's own text for a rejected SSH request, bounded and plain; null when it gave none. */
    private static String serverError(Exception error) {
        JSONObject value = errorJson(error); String text = value == null ? "" : s(value, "error");
        return text.isEmpty() ? null : SshState.bounded(text, 400);
    }
    private void sshError(Exception error, boolean mutation) {
        String text = serverError(error);
        if (text == null) { sshAbort(); displayError(error, mutation); } else sshFailed(text);
    }
    /** One explicit attempt per tap; the server may hold it for up to a minute. Never repeated automatically. */
    private void reconnectSsh(Runnable ready) {
        if (api == null || !inChat || !sshProject() || sshBusy) return;
        ApiClient client = api; String id = s(project, "id"); int seq = ++sshSeq; sshReady = ready; sshBusy = true; NativeHaptics.tick(root); sshChanged();
        call(() -> reconnectOutcome(client, id), outcome -> { if (seq == sshSeq) sshOutcome(outcome); }, error -> { if (seq == sshSeq) sshError(error, true); });
    }
    private static SshState.Outcome reconnectOutcome(ApiClient client, String id) throws java.io.IOException {
        try {
            JSONObject value = client.send("POST", "/api/ssh/reconnect", object("project_id", id), 75_000);
            return SshState.outcome(200, s(value, "status"), "", "", "", "");
        } catch (ApiClient.Failure failure) {
            JSONObject value = errorJson(failure);
            if ((failure.status != 409 && failure.status != 502) || value == null || s(value, "status").isEmpty()) throw failure;
            return SshState.outcome(failure.status, s(value, "status"), s(value, "profile_id"), s(value, "connection_id"), s(value, "stage"), s(value, "error"));
        }
    }
    private void sshOutcome(SshState.Outcome outcome) {
        switch (outcome.kind) {
            case READY: sshDone(); break;
            case NEEDS_CREDENTIAL: sshCredential(outcome.profile, outcome.error, false); break;
            case HOST_KEY: case INSTALL: sshInspect(outcome.connection); break;
            case VAULT_UNAVAILABLE: sshCredential(outcome.profile, outcome.error, true); break;
            default: sshFailed(outcome.error);
        }
    }
    /** The dot turns green from the server's connection list, read again here, not from the answer alone. */
    private void sshDone() {
        ApiClient client = api; ChatState selected = chat; int seq = sshSeq; if (client == null) return;
        Runnable finish = () -> {
            if (seq != sshSeq) return;
            Runnable ready = sshReady; sshBusy = false; sshReady = null; haptic(true); sshChanged();
            if (ready != null) ready.run(); else toast(t("SSH 已重新连接。", "SSH reconnected."));
        };
        call(() -> new JSONArray[]{quiet(client, "/api/ssh/connections"), quiet(client, "/api/ssh/credentials/pending")},
                values -> { if (seq == sshSeq && chat == selected) storeSsh(values[0], values[1]); finish.run(); }, ignored -> finish.run());
    }
    private void sshInspect(String id) {
        ApiClient client = api; int seq = sshSeq; if (client == null) return;
        call(() -> client.getObject("/api/ssh/connections/" + q(id)), view -> { if (seq == sshSeq) sshStage(view, System.currentTimeMillis() + 60_000); }, error -> { if (seq == sshSeq) sshError(error, false); });
    }
    private void sshStage(JSONObject view, long deadline) {
        String id = s(view, "id"), stage = s(view, "stage"), reason = s(view, "reason");
        if (stage.equals("ready")) {
            if (sshAuthority().equals(s(view, "authority_id"))) sshDone();
            else sshFailed(t("这台主机的身份与此项目不一致，请在电脑端核对。", "This host's identity does not match the project. Check it on the computer."));
        } else if (stage.equals("awaiting_host_key") && view.optJSONObject("challenge") != null) hostKeySheet(view);
        else if (stage.equals("awaiting_install") && view.optJSONObject("install") != null) installSheet(view);
        else if (SshState.failed(stage)) {
            if (SshState.credentialReason(reason)) sshCredential(s(view, "profile_id"), reason, false);
            else if (stage.equals("blocked")) sshFailed(t("主机指纹与已信任记录不一致或已被撤销。这里不提供绕过；请在电脑端独立核实主机后处理。", "The host key differs from the pinned record or was revoked. No bypass is offered here; verify the host independently on the computer.") + (reason.isEmpty() ? "" : "\n\n" + reason));
            else sshFailed(reason.isEmpty() ? stage : reason);
        } else sshWait(id, deadline);
    }
    /** About every 700 ms for at most a minute; stops when the screen is left or paused. */
    private void sshWait(String id, long deadline) {
        ApiClient client = api; int seq = sshSeq; if (client == null || id.isEmpty()) { sshAbort(); return; }
        if (System.currentTimeMillis() >= deadline) { sshFailed(t("连接超时，请重试。", "Timed out. Try again.")); return; }
        sshPoll = () -> {
            sshPoll = null; if (seq != sshSeq || !foreground) return;
            call(() -> client.getObject("/api/ssh/connections/" + q(id)), view -> { if (seq == sshSeq) sshStage(view, deadline); }, error -> {
                if (seq != sshSeq) return;
                if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status > 0) sshError(error, false); else sshWait(id, deadline);
            });
        };
        main.postDelayed(sshPoll, 700);
    }
    /** The saved host profile (id, revision, config) for this project, or null when it cannot be determined. Worker thread. */
    private static JSONObject sshProfile(ApiClient client, String authority, String profileId) throws java.io.IOException {
        String wanted = profileId;
        if (wanted.isEmpty()) { SshState.Connection live = SshState.match(authority, connections(client.getArray("/api/ssh/connections"))); if (live != null) wanted = live.profile; }
        if (wanted.isEmpty()) return null;
        JSONArray profiles = client.getArray("/api/ssh/profiles");
        for (int i = 0; i < profiles.length(); i++) { JSONObject value = profiles.optJSONObject(i); if (value != null && wanted.equals(s(value, "id")) && value.optJSONObject("config") != null) return value; }
        return null;
    }
    private void sshCredential(String profileId, String error, boolean vault) {
        ApiClient client = api; String authority = sshAuthority(); int seq = sshSeq; if (client == null) return;
        call(() -> {
            try { return sshProfile(client, authority, profileId); }
            catch (ApiClient.Failure failure) { if (failure.status == 401) throw failure; return null; }
        }, profile -> {
            if (seq != sshSeq) return;
            if (vault) vaultSheet(profile, error);
            else if (profile == null) sshFailed(error);
            else sshSecret(profile, t("电脑上没有可用的已保存凭据，或它已被拒绝。", "The computer has no usable saved credential, or it was rejected."));
        }, failure -> { if (seq == sshSeq) sshError(failure, false); });
    }
    private void sshSecret(JSONObject profile, String reason) {
        JSONObject config = profile.optJSONObject("config"); boolean key = s(config, "auth_method").equals("key");
        String profileId = s(profile, "id"), projectId = s(project, "id"); int revision = profile.optInt("revision"), seq = sshSeq;
        String note = reason + t(key ? " 输入私钥口令。" : " 输入 SSH 登录密码。", key ? " Enter the private key passphrase." : " Enter the SSH login password.")
                + t("只发送给你的电脑用于这次连接，手机不保存。", " Sent only to your computer for this connection; never stored on the phone.");
        Dialog[] holder = new Dialog[1];
        holder[0] = secretSheet(SshState.account(s(config, "user"), s(config, "hostname"), config == null ? 0 : config.optInt("port")), key ? t("私钥口令", "Private key passphrase") : t("SSH 登录密码", "SSH login password"),
                note, SshState.SECRET_LIMIT, t("连接", "Connect"), secret -> {
                    if (sshDialog == holder[0]) sshDialog = null;
                    if (api == null || project == null || !projectId.equals(s(project, "id"))) return;
                    ApiClient client = api; int next = ++sshSeq; sshBusy = true; sshChanged();
                    // Written once; a lost answer is never resubmitted. The status poll shows what happened.
                    call(() -> client.send("POST", "/api/ssh/connections", object("profile_id", profileId, "profile_revision", revision, "credential", secret)),
                            view -> { if (next == sshSeq) sshStage(view, System.currentTimeMillis() + 60_000); }, error -> { if (next == sshSeq) sshError(error, true); });
                }, () -> { if (sshDialog == holder[0]) sshDialog = null; if (seq == sshSeq) sshAbort(); });
        sshDialog = holder[0];
    }
    /**
     * One-off secret entry. The text exists only in this field and in the single request built from it:
     * no draft, preference, saved state, autofill, IME learning or log; cleared on submit and on dismiss.
     */
    private Dialog secretSheet(String title, String name, String note, int limit, String action, Consumer<String> submit, Runnable dismissed) {
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(20), ui.dp(2), ui.dp(20), ui.dp(16));
        if (api == null || SecurityRules.isLan(api.origin())) {
            // A cleartext LAN session would put the password on the network in the clear: no field at all.
            content.addView(sshText(t("当前是局域网明文连接（http），密码不会通过它发送。请改用 HTTPS 地址连接，或在电脑上输入。", "This is a cleartext LAN connection (http); passwords are never sent over it. Connect through an HTTPS address, or enter it on the computer."), ui.ink));
            Dialog blocked = ui.sheet(title, content, false);
            content.addView(ui.button(t("关闭", "Close"), NativeUi.Kind.SUBTLE, blocked::dismiss), new LinearLayout.LayoutParams(-1, -2));
            blocked.setOnDismissListener(dialog -> { if (dismissed != null) dismissed.run(); });
            blocked.show(); return blocked;
        }
        content.addView(label(name)); ui.gap(content, 8);
        EditText field = ui.field("", limit);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        field.setTransformationMethod(PasswordTransformationMethod.getInstance());
        field.setImeOptions(EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING | EditorInfo.IME_FLAG_NO_EXTRACT_UI | EditorInfo.IME_ACTION_DONE);
        field.setSaveEnabled(false); field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS); field.setContentDescription(name);
        content.addView(field, new LinearLayout.LayoutParams(-1, ui.dp(52)));
        TextView problem = ui.text("", 12.5f, ui.rose); problem.setPadding(0, ui.dp(6), 0, 0); problem.setVisibility(View.GONE); content.addView(problem);
        if (!note.isEmpty()) { TextView hint = ui.text(note, 12.5f, ui.dim); hint.setPadding(0, ui.dp(10), 0, 0); content.addView(hint); }
        ui.gap(content, 14);
        Dialog sheet = ui.sheet(title, content, false); boolean[] sent = new boolean[1];
        Runnable send = () -> {
            if (sent[0]) return;
            String secret = field.getText().toString();
            if (!SshState.secretFits(secret, limit)) { problem.setText(secret.isEmpty() ? t("请输入内容", "Enter a value") : t("内容过长", "Too long")); problem.setVisibility(View.VISIBLE); return; }
            sent[0] = true; field.getText().clear(); sheet.dismiss(); submit.accept(secret);
        };
        content.addView(ui.button(action, NativeUi.Kind.PRIMARY, send), new LinearLayout.LayoutParams(-1, -2));
        field.setOnEditorActionListener((view, code, event) -> { if (code != EditorInfo.IME_ACTION_DONE) return false; send.run(); return true; });
        sheet.setOnDismissListener(dialog -> { field.getText().clear(); if (!sent[0] && dismissed != null) dismissed.run(); });
        if (sheet.getWindow() != null) {
            sheet.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
            sheet.getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_VISIBLE | WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        }
        sheet.show(); field.requestFocus();
        return sheet;
    }
    private LinearLayout sshContent() { LinearLayout content = ui.column(0); content.setPadding(ui.dp(20), ui.dp(2), ui.dp(20), ui.dp(16)); return content; }
    private TextView sshText(String value, int color) { TextView view = ui.text(value, 13.5f, color); view.setLineSpacing(0, 1.4f); view.setPadding(0, 0, 0, ui.dp(10)); return view; }
    private View sshMono(String value) {
        TextView view = ui.mono(value, 12.5f, ui.ink); view.setTextIsSelectable(true); view.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); view.setBackground(detailCard());
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(12); view.setLayoutParams(params); return view;
    }
    private TextView sshButton(String value, NativeUi.Kind kind, Runnable click) {
        TextView button = ui.button(value, kind, click);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(6); button.setLayoutParams(params); return button;
    }
    /** A decision sheet of the reconnect flow. Closing it without choosing ends the flow; nothing is approved. */
    private Dialog sshSheet(String title, LinearLayout content, boolean[] acted) {
        if (sshDialog != null) { Dialog old = sshDialog; sshDialog = null; old.dismiss(); }
        int seq = sshSeq; Dialog sheet = ui.sheet(title, content, false);
        sheet.setOnDismissListener(dialog -> {
            boolean current = sshDialog == sheet; if (current) sshDialog = null;
            if (current && !acted[0] && seq == sshSeq) sshAbort();
        });
        sshDialog = sheet; return sheet;
    }
    private void hostKeySheet(JSONObject view) {
        JSONObject challenge = view.optJSONObject("challenge"); String id = s(view, "id"), fingerprint = s(challenge, "fingerprint");
        List<String> known = new ArrayList<>(); JSONArray pinned = challenge.optJSONArray("known_fingerprints");
        if (pinned != null) for (int i = 0; i < pinned.length(); i++) if (!pinned.optString(i).isEmpty()) known.add(pinned.optString(i));
        boolean changed = SshState.hostKeyChanged(fingerprint, known), acted[] = new boolean[1];
        LinearLayout content = sshContent();
        content.addView(sshText(changed ? t("主机指纹已变更，请在电脑端核对后处理。", "The host key has changed. Verify and handle it on the computer.")
                : t("请通过可信渠道（例如主机管理员或控制台）核对完整指纹。SSH 登录成功不等于信任项目。", "Compare the full fingerprint through a trusted channel (host admin or console). SSH login is not project trust."), changed ? ui.rose : ui.muted));
        content.addView(sshText(SshState.bounded(s(challenge, "target"), 200) + " · " + SshState.bounded(s(challenge, "algorithm"), 60), ui.ink));
        content.addView(sshMono(SshState.bounded(fingerprint, 400)));
        if (changed) { content.addView(sshText(t("电脑上已信任的指纹：", "Pinned on the computer:"), ui.dim)); content.addView(sshMono(SshState.bounded(TextUtils.join("\n", known), 1200))); }
        Dialog sheet = sshSheet(changed ? t("主机指纹已变更", "Host key changed") : t("核对主机指纹", "Verify the host key"), content, acted);
        // A changed key can only be refused here; accepting it is a computer-side decision.
        if (!changed) content.addView(sshButton(t("信任并继续", "Trust & continue"), NativeUi.Kind.PRIMARY, () -> { acted[0] = true; sheet.dismiss(); sshTrust(id, challenge, true); }));
        content.addView(sshButton(t("拒绝", "Reject"), changed ? NativeUi.Kind.DANGER : NativeUi.Kind.SUBTLE, () -> { acted[0] = true; sheet.dismiss(); sshTrust(id, challenge, false); }));
        if (changed) content.addView(sshButton(t("关闭", "Close"), NativeUi.Kind.GHOST, sheet::dismiss));
        sheet.show();
    }
    private void sshTrust(String id, JSONObject challenge, boolean accept) {
        if (api == null || !sshProject()) { sshAbort(); return; }
        ApiClient client = api; int seq = ++sshSeq; sshBusy = true; sshChanged();
        call(() -> client.send("POST", "/api/ssh/connections/" + q(id) + "/trust", object("attempt_id", id, "challenge_id", s(challenge, "challenge_id"), "fingerprint", s(challenge, "fingerprint"), "accept", accept)), ok -> {
            if (seq != sshSeq) return;
            if (accept) sshWait(id, System.currentTimeMillis() + 60_000); else { sshAbort(); toast(t("已拒绝此主机指纹。", "Host key rejected.")); }
        }, error -> { if (seq == sshSeq) sshError(error, true); });
    }
    private void installSheet(JSONObject view) {
        JSONObject plan = view.optJSONObject("install"); String id = s(view, "id"); boolean[] acted = new boolean[1];
        LinearLayout content = sshContent();
        content.addView(sshText(t("确认后只在下列私有目录安装并回读校验小型 helper。Pi、模型调用与 Provider 密钥留在电脑端，不下载或安装远端 Pi；不修改已有权限、不安装项目依赖。同版本以后连接直接复用。",
                "Installs and verifies only the small helper in this private directory. Pi, model calls and Provider keys stay on the computer; no remote Pi download or installation. Existing permissions and project dependencies are unchanged. Later connections reuse this release."), ui.muted));
        content.addView(sshMono(SshState.bounded(s(plan, "native_path"), 600)));
        TextView details = ui.mono(SshState.bounded(s(plan, "platform"), 80) + "\nhelper SHA256 " + SshState.bounded(s(plan, "helper_sha256"), 128), 11.5f, ui.dim); details.setTextIsSelectable(true); details.setPadding(0, 0, 0, ui.dp(8)); content.addView(details);
        Dialog sheet = sshSheet(t("安装远端工具 helper", "Install remote tool helper"), content, acted);
        content.addView(sshButton(t("安装并继续", "Install & continue"), NativeUi.Kind.PRIMARY, () -> {
            acted[0] = true; sheet.dismiss();
            if (api == null || !sshProject()) { sshAbort(); return; }
            ApiClient client = api; int seq = ++sshSeq; sshBusy = true; sshChanged();
            call(() -> client.send("POST", "/api/ssh/connections/" + q(id) + "/install", object("manifest_hash", s(plan, "manifest_hash"), "platform", s(plan, "platform"))),
                    ok -> { if (seq == sshSeq) sshWait(id, System.currentTimeMillis() + 60_000); }, error -> { if (seq == sshSeq) sshError(error, true); });
        }));
        content.addView(sshButton(t("取消", "Cancel"), NativeUi.Kind.SUBTLE, sheet::dismiss));
        sheet.show();
    }
    private void vaultSheet(JSONObject profile, String error) {
        boolean[] acted = new boolean[1]; LinearLayout content = sshContent();
        content.addView(sshText(t("电脑无法读取已保存的 SSH 凭据（系统保险库已锁定或不可用），所以没有自动重连。可以在电脑上解锁后重试，或在这里输入一次凭据。",
                "The computer could not read the saved SSH credentials (its secure storage is locked or unavailable), so it did not reconnect. Unlock it on the computer and retry, or enter the credential once here."), ui.muted));
        JSONObject config = profile == null ? null : profile.optJSONObject("config"); boolean key = s(config, "auth_method").equals("key");
        if (config != null) content.addView(sshText(SshState.account(s(config, "user"), s(config, "hostname"), config.optInt("port")) + " · " + (key ? t("私钥登录", "key login") : t("密码登录", "password login")), ui.ink));
        else content.addView(sshText(t("无法确定此项目对应的 SSH 主机，只能重试。", "The SSH host for this project could not be determined; only Retry is available."), ui.dim));
        if (key) content.addView(sshText(t("如果这台主机使用 App 管理的密钥，它的口令是随机生成的，你并不知道；请在电脑上允许一次，然后重试。", "If this host uses an App-managed key, its passphrase is random and unknown to you; allow it once on the computer, then retry."), ui.amber));
        if (!error.isEmpty()) { TextView detail = ui.mono(error, 11.5f, ui.dim); detail.setTextIsSelectable(true); detail.setPadding(0, 0, 0, ui.dp(8)); content.addView(detail); }
        Dialog sheet = sshSheet(t("电脑上的凭据保险库暂不可用", "Credential vault unavailable on the computer"), content, acted);
        if (config != null) content.addView(sshButton(t("输入凭据（仅本次有效）", "Enter credential (this session only)"), NativeUi.Kind.PRIMARY, () -> { acted[0] = true; sheet.dismiss(); sshSecret(profile, t("凭据仅用于电脑端的本次会话。", "The credential is used for this session on the computer only.")); }));
        content.addView(sshButton(t("重试", "Retry"), config != null ? NativeUi.Kind.SUBTLE : NativeUi.Kind.PRIMARY, () -> { acted[0] = true; sheet.dismiss(); sshRetry(); }));
        sheet.show();
    }
    private void sshFailed(String error) {
        boolean[] acted = new boolean[1]; LinearLayout content = sshContent();
        TextView detail = sshText(error == null || error.isEmpty() ? t("电脑没有给出原因。", "The computer gave no reason.") : SshState.bounded(error, 900), ui.ink); detail.setTextIsSelectable(true); content.addView(detail);
        Dialog sheet = sshSheet(t("SSH 仍无法连接", "SSH still cannot connect"), content, acted);
        content.addView(sshButton(t("重试", "Retry"), NativeUi.Kind.PRIMARY, () -> { acted[0] = true; sheet.dismiss(); sshRetry(); }));
        content.addView(sshButton(t("关闭", "Close"), NativeUi.Kind.GHOST, sheet::dismiss));
        sheet.show();
    }
    /** A new attempt only because the user tapped Retry; the pending continuation is kept. */
    private void sshRetry() { Runnable ready = sshReady; sshBusy = false; reconnectSsh(ready); }
    private void workspaceSheet() {
        if (!sshProject()) return;
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        SshState.Link link = sshLink(); SshState.Connection live = SshState.match(sshAuthority(), sshConnections);
        int color = link == SshState.Link.CONNECTED ? ui.emerald : link == SshState.Link.CONNECTING ? ui.amber : link == SshState.Link.OFFLINE ? ui.rose : ui.dim;
        LinearLayout host = ui.sheetRow(ui.dot(color, 10, false), live != null && !live.label.isEmpty() ? live.label : workRoot(project), "SSH · " + linkLabel(link) + "\n" + workRoot(project), false, () -> { });
        wrapRow(host); host.setClickable(false); content.addView(host);
        if (link != SshState.Link.CONNECTED) {
            LinearLayout again = ui.sheetRow(ui.glyph("refresh", ui.muted, 20), sshBusy ? t("正在重新连接…", "Reconnecting…") : t("重新连接 SSH", "Reconnect SSH"),
                    t("使用电脑上已保存的主机和凭据", "Uses the host and credentials saved on the computer"), false, () -> { holder[0].dismiss(); reconnectSsh(null); });
            wrapRow(again); lock(again, sshBusy); content.addView(again);
        }
        content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("工作区文件", "Workspace files"), workRoot(project), false, () -> { holder[0].dismiss(); showPanel("files"); }));
        holder[0] = ui.sheet(t("工作区", "Workspace"), content, false); holder[0].show();
    }
    /** Managed sudo prompts of this project, above the approvals. The password goes only to the computer. */
    private boolean sudoCards() {
        if (!sshProject()) return false;
        for (JSONObject value : sudoPrompts) {
            String key = "sudo:" + s(value, "id"); JSONObject scope = value.optJSONObject("scope"); LinearLayout card = inboxCard(ui.amber);
            LinearLayout head = ui.row(); ImageView shield = ui.glyph("shield", ui.amber, 16); shield.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5));
            shield.setBackground(ui.shape(NativeUi.alpha(ui.amber, .14f), 13)); head.addView(shield, new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26)));
            TextView title = ui.single(t("需要 sudo 密码", "Sudo password required"), 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); title.setPadding(ui.dp(8), 0, 0, 0);
            head.addView(title, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(head); ui.gap(card, 6);
            String account = SshState.bounded(SshState.account(s(scope, "user"), s(scope, "host"), scope == null ? 0 : scope.optInt("port")), 200);
            card.addView(ui.text(account, 12.5f, ui.muted));
            TextView command = ui.mono(SshState.bounded(s(value, "command"), 600), 12, ui.muted); command.setTextIsSelectable(true); command.setPadding(0, ui.dp(4), 0, 0); card.addView(command);
            if (value.optBoolean("rejected")) { TextView rejected = ui.text(t("上一次的密码被拒绝，请重新输入。", "The previous password was rejected. Enter it again."), 12.5f, ui.rose); rejected.setPadding(0, ui.dp(4), 0, 0); card.addView(rejected); }
            TextView note = ui.text(t("不进入聊天或模型。取消会停止此次提权。", "Never sent to chat or the model. Cancel stops this elevation."), 11, ui.dim); note.setPadding(0, ui.dp(4), 0, 0); card.addView(note);
            ui.gap(card, 10);
            LinearLayout actions = ui.row(); boolean pending = pendingActions.contains(key);
            TextView cancel = ui.button(t("取消", "Cancel"), NativeUi.Kind.SUBTLE, () -> answerSudo(value, null));
            TextView enter = ui.button(t("输入密码", "Enter password"), NativeUi.Kind.PRIMARY, () -> {
                if (sshDialog != null) { Dialog old = sshDialog; sshDialog = null; old.dismiss(); }
                sshDialog = secretSheet(account, t("sudo 密码", "Sudo password"), (value.optBoolean("rejected") ? t("上一次的密码被拒绝。", "The previous password was rejected. ") : "")
                        + t("只发送给你的电脑用于这次提权，手机不保存。", "Sent only to your computer for this elevation; never stored on the phone."), SshState.SUDO_LIMIT, t("继续", "Continue"), secret -> answerSudo(value, secret), null);
            });
            for (TextView action : new TextView[]{cancel, enter}) { lock(action, pending); action.setTextSize(13); action.setMinHeight(ui.dp(40)); action.setPadding(ui.dp(6), 0, ui.dp(6), 0); }
            LinearLayout.LayoutParams first = new LinearLayout.LayoutParams(0, ui.dp(40), 1); first.rightMargin = ui.dp(6);
            actions.addView(cancel, first); actions.addView(enter, new LinearLayout.LayoutParams(0, ui.dp(40), 1));
            card.addView(actions); inbox.addView(card);
        }
        return !sudoPrompts.isEmpty();
    }
    /** secret == null cancels the prompt. Sent once; an unconfirmed answer is read back, never resubmitted. */
    private void answerSudo(JSONObject value, String secret) {
        String id = s(value, "id"), key = "sudo:" + id; if (pendingActions.contains(key) || api == null || chat == null) return;
        ApiClient client = api; ChatState selected = chat; pendingActions.add(key); renderInbox();
        JSONObject body = secret == null ? object("cancel", true) : object("secret", secret);
        call(() -> client.send("POST", "/api/ssh/credentials/requests/" + q(id), body), result -> {
            pendingActions.remove(key); if (chat != selected) return;
            haptic(true);
            sudoPrompts.removeIf(prompt -> id.equals(s(prompt, "id"))); renderInbox(); refreshScope(true);
        }, error -> {
            pendingActions.remove(key); if (chat != selected) return;
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 409) {
                sudoPrompts.removeIf(prompt -> id.equals(s(prompt, "id")));
                toast(t("此 sudo 请求已过期、已处理或密码无效。", "This sudo prompt expired, was already answered, or the password was invalid."));
            } else displayError(error, true);
            renderInbox(); refreshScope(true);
        });
    }
    /** Slim strip directly above the composer while this SSH project is not connected. */
    private boolean sshBanner() {
        if (!sshProject()) return false;
        SshState.Link link = sshLink(); if (link != SshState.Link.OFFLINE && link != SshState.Link.CONNECTING) return false;
        boolean offline = link == SshState.Link.OFFLINE;
        LinearLayout bar = ui.row(); bar.setPadding(ui.dp(14), ui.dp(4), ui.dp(6), ui.dp(4)); bar.setMinimumHeight(ui.dp(40));
        bar.setBackground(ui.dark ? ui.outline(ui.card, NativeUi.alpha(offline ? ui.rose : ui.amber, .45f), 20) : ui.shape(ui.pill, 20)); ui.floating(bar, 2);
        bar.addView(ui.dot(offline ? ui.rose : ui.amber, 8, false), new LinearLayout.LayoutParams(ui.dp(8), ui.dp(8)));
        TextView label = ui.single(offline ? t("SSH 未连接", "SSH not connected") : t("SSH 正在连接…", "SSH connecting…"), 13.5f, ui.ink); label.setPadding(ui.dp(10), 0, ui.dp(8), 0);
        bar.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        TextView action = ui.button(sshBusy ? t("正在重新连接…", "Reconnecting…") : t("重新连接", "Reconnect"), NativeUi.Kind.SUBTLE, () -> reconnectSsh(null));
        action.setTextSize(13); action.setMinHeight(ui.dp(32)); action.setPadding(ui.dp(12), 0, ui.dp(12), 0); lock(action, sshBusy);
        bar.addView(action, new LinearLayout.LayoutParams(-2, ui.dp(32)));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(4), ui.dp(2), ui.dp(4), ui.dp(8)); inbox.addView(bar, params);
        return true;
    }

    // ---------------------------------------------------------------- Workbench panels (files, file viewer, settings)

    private void showPanel(String which) { hideKeyboard(); panel = which; navigation++; if (drawerOpen) closeDrawerNow(); renderPanel(); presenceChanged(); }
    private void closePanel() {
        panel = ""; filePath = ""; navigation++; forgetLoopPanels(); notificationShown = NotificationModel.SHOWN;
        if (panelLayer != null) { panelLayer.removeAllViews(); panelLayer.setVisibility(View.GONE); }
        if (!inChat) showShell();
        presenceChanged();
    }
    private LinearLayout panelFrame(String title, String subtitle, Runnable back, View... actions) {
        panelLayer.removeAllViews(); panelLayer.setVisibility(View.VISIBLE);
        LinearLayout frame = ui.column(0); frame.setBackgroundColor(ui.canvas);
        frame.addView(floatingHeader(ui.circleButton("chevron_left", t("返回", "Back"), back), title, subtitle, null, actions));
        panelLayer.addView(frame, new FrameLayout.LayoutParams(-1, -1));
        return frame;
    }
    /** Floating header: a circle at the left, a centred white title pill, circles at the right. */
    private FrameLayout floatingHeader(View leading, String title, String subtitle, Runnable titleClick, View... actions) {
        FrameLayout header = new FrameLayout(this); header.setPadding(ui.dp(10), ui.dp(4), ui.dp(10), ui.dp(4)); header.setClipToPadding(false);
        LinearLayout left = ui.row(); left.addView(leading); header.addView(left, new FrameLayout.LayoutParams(-2, -2, Gravity.START | Gravity.CENTER_VERTICAL));
        LinearLayout right = ui.row(); for (View action : actions) right.addView(action);
        header.addView(right, new FrameLayout.LayoutParams(-2, -2, Gravity.END | Gravity.CENTER_VERTICAL));
        LinearLayout pill = ui.column(0); pill.setGravity(Gravity.CENTER); pill.setPadding(ui.dp(18), ui.dp(6), ui.dp(18), ui.dp(6));
        pill.setMinimumHeight(ui.dp(44));
        TextView heading = ui.single(title, 15, ui.ink); heading.setTypeface(android.graphics.Typeface.DEFAULT_BOLD); heading.setGravity(Gravity.CENTER);
        if (Build.VERSION.SDK_INT >= 28) heading.setAccessibilityHeading(true);
        pill.addView(heading, new LinearLayout.LayoutParams(-2, -2));
        TextView sub = ui.single(subtitle == null ? "" : subtitle, 12, ui.dim); sub.setGravity(Gravity.CENTER); sub.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        sub.setPadding(0, ui.dp(2), 0, 0); sub.setVisibility(subtitle == null || subtitle.isEmpty() ? View.GONE : View.VISIBLE);
        pill.addView(sub, new LinearLayout.LayoutParams(-2, -2));
        pill.setTag(sub);
        if (titleClick != null) { ui.press(pill, ui.pillBackground(22), 22); pill.setOnClickListener(view -> titleClick.run()); }
        else pill.setBackground(ui.pillBackground(22));
        ui.floating(pill, 3);
        int side = Math.max(1, Math.max(actions.length, 1)) * ui.dp(50) + ui.dp(4);
        FrameLayout.LayoutParams pillParams = new FrameLayout.LayoutParams(-2, -2, Gravity.CENTER);
        pillParams.setMargins(side, ui.dp(4), side, ui.dp(6)); header.addView(pill, pillParams);
        return header;
    }
    private void renderPanel() {
        if (panelLayer == null) return;
        if (panel.equals("settings")) settingsPanel();
        else if (panel.equals("settings-appearance") || panel.equals("settings-chat")) phoneSettingsPanel();
        else if (panel.equals("settings-notifications")) notificationSettingsPanel();
        else if (panel.equals("files")) filesPanel();
        else if (panel.equals("search")) searchPanel();
        else if (panel.equals("notifications")) notificationsPanel();
        else if (panel.equals("loops")) loopsPanel();
        else if (panel.equals("workflows")) workflowsPanel();
    }
    private void settingsPanel() {
        LinearLayout frame = panelFrame(getString(R.string.nav_settings), api == null ? null : api.origin().replaceFirst("^https?://", ""), this::closePanel);
        LinearLayout body = settingsBody(frame);
        body.addView(ui.sectionTitle(t("手机偏好", "On this phone")));
        LinearLayout phone = settingsCard(body);
        phone.addView(settingsLink("settings", t("外观", "Appearance"), t("主题、聊天字号和代码字号", "Theme, chat and code text sizes"), () -> showPanel("settings-appearance")));
        phone.addView(ui.rule());
        phone.addView(settingsLink("chat", t("聊天与交互", "Chat & interaction"), t("折叠回复、用量显示和触觉反馈", "Reply folding, usage and haptics"), () -> showPanel("settings-chat")));
        phone.addView(ui.rule());
        phone.addView(settingsLink("bell", t("通知", "Notifications"), NotificationSettings.summary(this, zh()), () -> showPanel("settings-notifications")));
        if (Build.VERSION.SDK_INT >= 33) {
            phone.addView(ui.rule());
            phone.addView(settingsLink("globe", t("应用语言", "App language"), t("跟随系统、中文或 English", "System default, English or Chinese"), this::appLanguageSettings));
        }
        body.addView(ui.sectionTitle(t("电脑端设置", "On the computer")));
        String title = t("模型与角色", "Models & roles");
        settingsCard(body).addView(settingsLink("list", title,
                t("成员启停、默认模型与推理、备用模型", "Member availability, default models, reasoning and fallback"), () -> openAvailability(title)));
        TextView hostHint = ui.text(t("服务商、Antigravity 账号、技能、MCP 和 SSH 主机在电脑端管理。", "Manage providers, Antigravity accounts, skills, MCP and SSH hosts on the computer."), 12.5f, ui.dim);
        hostHint.setPadding(ui.dp(12), ui.dp(4), ui.dp(12), ui.dp(4)); body.addView(hostHint);
        body.addView(ui.sectionTitle(t("连接", "Connection")));
        LinearLayout card = settingsCard(body);
        LinearLayout server = ui.row(); server.setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(12));
        server.addView(ui.glyph("globe", ui.muted, 20));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, 0, 0);
        labels.addView(ui.strong(t("电脑工作台", "Computer workbench"), 15)); TextView origin = ui.single(api == null ? "" : api.origin(), 12.5f, ui.dim); origin.setPadding(0, ui.dp(3), 0, 0); labels.addView(origin);
        if (api != null) {
            TextView kind = ui.single(SecurityRules.isLan(api.origin()) ? t("局域网明文 · 仅限可信 Wi‑Fi", "Cleartext LAN · trusted Wi‑Fi only") : t("HTTPS 加密", "HTTPS encrypted"), 12, ui.dim);
            kind.setPadding(0, ui.dp(2), 0, 0); labels.addView(kind);
        }
        server.addView(labels, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(server);
        View probeRule = ui.rule(); ((LinearLayout.LayoutParams) probeRule.getLayoutParams()).setMargins(ui.dp(48), 0, ui.dp(16), 0); card.addView(probeRule);
        LinearLayout[] probe = new LinearLayout[1];
        probe[0] = ui.sheetRow(ui.glyph("shield", ui.muted, 20), t("检测连接", "Test connection"), t("测量手机到电脑的往返延迟", "Measure the round trip to the computer"), false, () -> probeConnection(probe[0]));
        ((LinearLayout.LayoutParams) probe[0].getLayoutParams()).setMargins(ui.dp(4), 0, ui.dp(4), 0); probe[0].setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); ((LinearLayout.LayoutParams) probe[0].getChildAt(0).getLayoutParams()).rightMargin = ui.dp(12);
        card.addView(probe[0]);
        View divider = ui.rule(); ((LinearLayout.LayoutParams) divider.getLayoutParams()).setMargins(ui.dp(48), 0, ui.dp(16), 0); card.addView(divider);
        LinearLayout change = ui.sheetRow(ui.glyph("refresh", ui.muted, 20), t("更换连接", "Change connection"), t("不会停止电脑上的任务，草稿会保留", "Server tasks keep running; drafts are kept"), false,
                () -> confirm(t("更换连接？", "Change connection?"), t("不会停止电脑上的任务，草稿会保留。", "Server tasks keep running. Drafts are preserved."), () -> connectionScreen(null, false)));
        ((LinearLayout.LayoutParams) change.getLayoutParams()).setMargins(ui.dp(4), 0, ui.dp(4), ui.dp(4)); change.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); ((LinearLayout.LayoutParams) change.getChildAt(0).getLayoutParams()).rightMargin = ui.dp(12);
        card.addView(change);
        TextView note = ui.text(t("任务在电脑上运行。手机仅在 App 打开并能连接电脑时同步任务提醒。", "Tasks run on the computer. The phone syncs task alerts only while the app is open and can reach the computer."), 12.5f, ui.dim);
        note.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), 0); body.addView(note);
        TextView version = ui.single("BotsTeam " + BuildConfig.VERSION_NAME + " · Android " + Build.VERSION.RELEASE, 12.5f, ui.dim); version.setGravity(Gravity.CENTER);
        version.setPadding(0, ui.dp(18), 0, 0); body.addView(version, new LinearLayout.LayoutParams(-1, -2));
        if (!computerVersion.isEmpty()) {
            TextView computer = ui.text(t("电脑 BotsTeam ", "Computer BotsTeam ") + computerVersion, 12.5f, ui.dim); computer.setGravity(Gravity.CENTER);
            computer.setPadding(0, ui.dp(4), 0, 0); body.addView(computer, new LinearLayout.LayoutParams(-1, -2));
        }
    }
    private ScrollView settingsScroll;
    private LinearLayout settingsBody(LinearLayout frame) {
        settingsScroll = new ScrollView(this); settingsScroll.setFillViewport(true);
        LinearLayout body = ui.column(0); body.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(28));
        settingsScroll.addView(body); frame.addView(settingsScroll, new LinearLayout.LayoutParams(-1, 0, 1)); return body;
    }
    private LinearLayout settingsLink(String icon, String title, String summary, Runnable open) {
        LinearLayout row = ui.sheetRow(ui.glyph(icon, ui.muted, 20), title, summary, false, open);
        row.addView(ui.glyph("chevron_right", ui.dim, 14));
        TextView detail = (TextView) ((LinearLayout) row.getChildAt(1)).getChildAt(1);
        detail.setSingleLine(false); detail.setMaxLines(2); detail.setEllipsize(TextUtils.TruncateAt.END);
        return row;
    }
    private void appLanguageSettings() {
        if (Build.VERSION.SDK_INT < 33) return;
        try { startActivity(new Intent(android.provider.Settings.ACTION_APP_LOCALE_SETTINGS, Uri.fromParts("package", getPackageName(), null))); }
        catch (android.content.ActivityNotFoundException unavailable) { toast(t("请在系统设置中选择应用语言。", "Choose the app language in Android Settings.")); }
    }
    private void phoneSettingsPanel() {
        boolean appearance = panel.equals("settings-appearance");
        String title = appearance ? t("外观", "Appearance") : t("聊天与交互", "Chat & interaction");
        LinearLayout body = settingsBody(panelFrame(title, t("仅此手机", "This phone only"), () -> showPanel("settings")));
        if (appearance) PhoneSettings.appearance(ui, body, zh(), this::applyTheme);
        else PhoneSettings.chat(ui, body, zh(), this::applyTheme);
    }
    private int rosterVersion;
    private Dialog availabilitySheet;
    private void openAvailability(String title) {
        if (api == null || (availabilitySheet != null && availabilitySheet.isShowing()) || pendingActions.contains("availability-write") || !pendingActions.add("availability-load")) return;
        ApiClient client = api; int nav = navigation, rosterAt = rosterVersion;
        // The fallback pickers use the same /api/models list as the model sheet. Refresh it on every open (providers or
        // model capabilities may have changed on the computer); a failed refresh keeps the cached list.
        call(() -> {
            JSONArray list;
            try { list = client.getObject("/api/models").optJSONArray("models"); } catch (Exception unavailable) { list = null; }
            return new Object[]{client.getArray("/api/employees"), list};
        }, loaded -> {
            pendingActions.remove("availability-load");
            if (loaded[1] != null && api == client) models = (JSONArray) loaded[1];
            if (nav != navigation || !panel.equals("settings")) return;
            if (rosterAt == rosterVersion) { bots = (JSONArray) loaded[0]; rosterVersion++; if (drawerTab != 1) refreshDrawer(); }
            availabilitySheet = RoleAvailability.show(ui, title, bots, models, this::name, this::availability, zh(), id -> {
                if (modelBusy || api != client || nav != navigation) return;
                availabilitySheet.dismiss(); showModelSheet(id, title);
            },
                    (member, changes, acknowledged, failed) -> {
                        String id = s(member, "id");
                        if (api != client || !pendingActions.add("availability-write")) { failed.run(); return; }
                        call(() -> client.send("POST", "/api/employees/" + q(id), changes), saved -> {
                            pendingActions.remove("availability-write");
                            if (!id.equals(s(saved, "id")) || !RoleAvailability.confirmed(changes, saved)) { failed.run(); return; }
                            acceptBotSettings(saved); acknowledged.accept(saved);
                        }, error -> { pendingActions.remove("availability-write"); failed.run(); });
                    });
            availabilitySheet.setOnDismissListener(d -> { if (availabilitySheet == d) availabilitySheet = null; });
        }, error -> { pendingActions.remove("availability-load"); displayError(error, true); });
    }
    private void acceptBotSettings(JSONObject saved) {
        rosterVersion++;
        for (int i = 0; i < bots.length(); i++) if (s(saved, "id").equals(s(bots.optJSONObject(i), "id"))) {
            try { bots.put(i, saved); } catch (org.json.JSONException impossible) { throw new AssertionError(impossible); }
            break;
        }
        refreshDrawer(); updateComposer();
    }
    private boolean probing;
    /** Three small authenticated reads: the first may open a connection, the rest reuse it. */
    private void probeConnection(LinearLayout row) {
        if (api == null || probing) return;
        TextView detail = (TextView) ((LinearLayout) row.getChildAt(1)).getChildAt(1);
        ApiClient client = api; probing = true; detail.setTextColor(ui.dim); detail.setText(t("正在检测…", "Testing…"));
        int nav = navigation;
        call(() -> {
            long[] times = new long[3];
            for (int i = 0; i < times.length; i++) { long start = System.nanoTime(); client.getObject("/api/session"); times[i] = (System.nanoTime() - start) / 1_000_000; }
            return times;
        }, times -> {
            probing = false; if (nav != navigation || !panel.equals("settings")) return;
            long warm = Math.min(times[1], times[2]);
            String quality = warm < 150 ? t("良好", "Good") : warm < 500 ? t("一般", "Fair") : t("较慢", "Slow");
            detail.setTextColor(warm < 500 ? ui.emerald : ui.amber);
            detail.setText(getString(R.string.connect_latency, quality, warm, times[0]));
            haptic(true);
        }, error -> {
            probing = false; if (nav != navigation || !panel.equals("settings")) return;
            detail.setTextColor(ui.rose);
            ConnectionPolicy.Problem problem = ConnectionPolicy.classify(error);
            detail.setText(problem == ConnectionPolicy.Problem.REJECTED && error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status > 0
                    ? t("服务器拒绝 (HTTP ", "Server rejected (HTTP ") + ((ApiClient.Failure) error).status + ")" : problemText(problem, SecurityRules.isLan(client.origin())));
            detail.setSingleLine(false);
            haptic(false);
        });
    }
    private LinearLayout settingsCard(LinearLayout parent) {
        LinearLayout card = ui.card(0); card.setPadding(0, ui.dp(2), 0, ui.dp(2));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(6); parent.addView(card, params); return card;
    }
    /** Rebuilds the visible UI in the selected palette without reconnecting or touching drafts/state. */
    private void applyTheme() {
        int scroll = panel.startsWith("settings") && settingsScroll != null ? settingsScroll.getScrollY() : 0;
        ui = new NativeUi(this); setTheme(ui.themeStyle()); ui.applySystemBars(getWindow()); ui.onSheet = this::clearSystemToast;
        root.setBackgroundColor(ui.canvas);
        closeDetail(); closeTasks();
        if (api != null) showShell();
        if (scroll > 0 && settingsScroll != null) { ScrollView current = settingsScroll; current.post(() -> current.scrollTo(0, scroll)); }
    }
    private void filesPanel() {
        filePath = "";
        boolean available = project != null && !workRoot(project).isEmpty();
        String zipProject = available ? s(project, "id") : "";
        LinearLayout frame = available
                ? panelFrame(t("工作区文件", "Workspace files"), s(project, "name") + " · " + workRoot(project), this::closePanel,
                    ui.circleButton("download", t("下载整个项目（ZIP）", "Download the whole project (ZIP)"), () -> confirm(t("下载整个项目？", "Download the whole project?"),
                        t("电脑打包为 ZIP 后保存到手机；文件夹过大时电脑会拒绝（上限约 20000 个文件 / 2 GiB）。", "The computer zips it and the phone saves it. Folders that are too large are refused (about 20,000 files / 2 GiB)."),
                        () -> startFolderDownload(zipProject, ""))))
                : panelFrame(t("工作区文件", "Workspace files"), "", this::closePanel);
        if (!available) {
            LinearLayout empty = ui.column(28); empty.setGravity(Gravity.CENTER);
            empty.addView(ui.glyph("folder", ui.dim, 36)); ui.gap(empty, 12);
            TextView title = ui.strong(t("先选择工作目录", "Choose a working folder"), 17); title.setGravity(Gravity.CENTER); empty.addView(title); ui.gap(empty, 8);
            TextView hint = ui.text(t("文件位于电脑项目中。在侧栏打开一个项目会话后再查看。", "Files live in a computer project. Open a project conversation from the sidebar first."), 14, ui.muted); hint.setGravity(Gravity.CENTER); empty.addView(hint);
            frame.addView(empty, new LinearLayout.LayoutParams(-1, 0, 1)); return;
        }
        LinearLayout searchBox = ui.row(); searchBox.setBackground(ui.pillBackground(22)); ui.floating(searchBox, 2); searchBox.setPadding(ui.dp(14), 0, ui.dp(8), 0);
        searchBox.addView(ui.glyph("search", ui.dim, 17));
        EditText search = ui.field(t("搜索文件路径", "Filter file paths"), 300); search.setTextSize(15); search.setBackground(null); search.setPadding(ui.dp(10), 0, 0, 0);
        searchBox.addView(search, new LinearLayout.LayoutParams(0, ui.dp(44), 1));
        LinearLayout.LayoutParams searchParams = new LinearLayout.LayoutParams(-1, ui.dp(44)); searchParams.setMargins(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(10));
        frame.addView(searchBox, searchParams);
        ScrollView scroll = new ScrollView(this); LinearLayout rows = ui.card(0); rows.setPadding(ui.dp(4), ui.dp(4), ui.dp(4), ui.dp(4));
        LinearLayout holder = ui.column(0); holder.setPadding(ui.dp(16), 0, ui.dp(16), ui.dp(24)); holder.addView(rows, new LinearLayout.LayoutParams(-1, -2));
        scroll.addView(holder); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        TextView loading = ui.text(t("正在读取文件…", "Loading files…"), 14, ui.dim); loading.setPadding(ui.dp(14), ui.dp(12), 0, ui.dp(12)); rows.addView(loading);
        ApiClient client = api; String id = s(project, "id"); int nav = navigation;
        read(() -> client.getArray("/api/files?project_id=" + q(id)), files -> {
            if (nav != navigation || !panel.equals("files")) return;
            Consumer<String> filter = query -> {
                rows.removeAllViews(); int shown = 0, matched = 0;
                for (int i = 0; i < files.length(); i++) {
                    String path = files.optString(i); if (!path.toLowerCase(Locale.ROOT).contains(query.toLowerCase(Locale.ROOT))) continue;
                    matched++; if (shown++ >= 150) continue;
                    rows.addView(fileRow(id, path));
                }
                if (matched == 0) { TextView none = ui.text(t("没有匹配的文件。", "No matching files."), 14, ui.dim); none.setPadding(ui.dp(14), ui.dp(12), 0, ui.dp(12)); rows.addView(none); }
                if (matched > 150) { TextView more = ui.text(t("展示前 150 项，输入路径继续筛选。", "Showing the first 150. Filter by path to find more."), 12.5f, ui.dim); more.setPadding(ui.dp(14), ui.dp(10), 0, ui.dp(10)); rows.addView(more); }
            };
            filter.accept(""); search.addTextChangedListener(new TextWatcher() {
                @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
                @Override public void onTextChanged(CharSequence text, int start, int before, int count) { filter.accept(text.toString()); }
                @Override public void afterTextChanged(Editable text) {}
            });
        });
    }
    private View fileRow(String projectId, String path) {
        int slash = path.lastIndexOf('/');
        LinearLayout row = ui.row(); row.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); row.setMinimumHeight(ui.dp(52));
        ImageView icon = ui.glyph(path.matches(".*\\.(go|java|kt|js|cjs|ts|tsx|jsx|py|rs|swift|c|cc|cpp|h|css|html|sh|json|yml|yaml|toml|xml|gradle)$") ? "code" : "file", ui.muted, 18);
        icon.setPadding(ui.dp(7), ui.dp(7), ui.dp(7), ui.dp(7)); icon.setBackground(ui.shape(ui.dark ? ui.hover : ui.card, 10));
        row.addView(icon, new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32)));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, 0, 0);
        TextView label = ui.single(path.substring(slash + 1), 15, ui.ink); labels.addView(label);
        if (slash > 0) { TextView dir = ui.single(path.substring(0, slash), 12, ui.dim); dir.setEllipsize(TextUtils.TruncateAt.START); dir.setPadding(0, ui.dp(2), 0, 0); labels.addView(dir); }
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        row.addView(ui.glyph("chevron_right", ui.dim, 14));
        ui.press(row, 0, 16);
        // Build artifacts (APK/ZIP…) download directly like desktop; long-press offers view/download/copy for any file.
        row.setOnClickListener(view -> { if (MobileFeatures.downloadableArtifact(path)) startDownload(projectId, path); else openFile(projectId, path, false); });
        row.setOnLongClickListener(view -> { fileLinkSheet(path); return true; });
        return row;
    }
    private void openFile(String projectId, String path, boolean diff) {
        if (api == null) return; ApiClient client = api; int nav = ++navigation;
        read(() -> client.getObject((diff ? "/api/diff" : "/api/file") + "?project_id=" + q(projectId) + "&path=" + q(path)), value -> {
            if (nav != navigation || panelLayer == null) return;
            panel = "file"; filePath = path; fileContent = s(value, diff ? "diff" : "content");
            if (value.optBoolean("binary")) fileContent = t("二进制文件无法显示文本 Diff。", "Text diff unavailable for binary files.");
            ImageView copyAction = ui.circleButton("copy", t("复制内容", "Copy content"), () -> copy(fileContent));
            ImageView saveAction = diff ? ui.circleButton("download", t("另存 Diff 到手机", "Save diff to phone"), this::saveFile)
                    : ui.circleButton("download", t("下载原文件到手机", "Download original to phone"), () -> startDownload(projectId, path));
            LinearLayout frame = panelFrame(path.substring(path.lastIndexOf('/') + 1), path.contains("/") ? path : s(project, "name"), () -> showPanel("files"), copyAction, saveAction);
            LinearLayout controls = ui.row(); controls.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(10));
            String[] labels = {t("源码", "Source"), "Diff"};
            LinearLayout segment = ui.segments(labels, diff ? 1 : 0, index -> { if ((index == 1) != diff) openFile(projectId, path, index == 1); });
            controls.addView(segment, new LinearLayout.LayoutParams(ui.dp(176), -2));
            LinearLayout meta = ui.row(); meta.setGravity(Gravity.END | Gravity.CENTER_VERTICAL);
            if (diff) {
                TextView baseline = ui.single(s(value, "baseline"), 12, ui.dim); baseline.setTypeface(android.graphics.Typeface.MONOSPACE); baseline.setPadding(0, 0, ui.dp(6), 0); meta.addView(baseline);
                meta.addView(ui.countChip("+" + value.optInt("additions"), ui.emerald));
                TextView removed = ui.countChip("−" + value.optInt("deletions"), ui.rose); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-2, -2); p.leftMargin = ui.dp(4); meta.addView(removed, p);
            } else meta.addView(ui.single(t("只读", "Read only"), 12.5f, ui.dim));
            controls.addView(meta, new LinearLayout.LayoutParams(0, -2, 1));
            frame.addView(controls);
            if (value.optBoolean("truncated")) { TextView note = ui.text(t("Diff 超出显示限制，已截断。", "Diff exceeds display limit and is truncated."), 12.5f, ui.amber); note.setPadding(ui.dp(18), 0, ui.dp(18), ui.dp(8)); frame.addView(note); }
            View code = codeView(fileContent, diff);
            LinearLayout.LayoutParams codeParams = new LinearLayout.LayoutParams(-1, 0, 1); codeParams.setMargins(ui.dp(12), 0, ui.dp(12), ui.dp(12));
            frame.addView(code, codeParams);
        });
    }
    /** Monospace source/diff with a line gutter, scrollable both ways like the desktop editor. */
    private View codeView(String text, boolean diff) {
        ScrollView vertical = new ScrollView(this); vertical.setFillViewport(true);
        vertical.setBackground(ui.dark ? ui.outline(ui.surface, ui.borderSubtle, 18) : ui.shape(ui.card, 18)); vertical.setClipToOutline(true);
        if (!ui.dark) ui.floating(vertical, 1.5f);
        HorizontalScrollView horizontal = new HorizontalScrollView(this); horizontal.setFillViewport(true);
        LinearLayout lines = ui.row(); lines.setGravity(Gravity.TOP); lines.setPadding(0, ui.dp(12), ui.dp(16), ui.dp(30));
        String source = text.isEmpty() ? t("（空）", "(Empty)") : text;
        String[] split = source.split("\n", -1); boolean gutter = !diff && split.length <= 20000;
        if (gutter) {
            StringBuilder numbers = new StringBuilder(); for (int i = 1; i <= split.length; i++) { if (i > 1) numbers.append('\n'); numbers.append(i); }
            TextView numberView = ui.mono(numbers.toString(), ui.reading.code(12.5f), ui.dim); numberView.setGravity(Gravity.END); numberView.setPadding(ui.dp(12), 0, ui.dp(10), 0);
            lines.addView(numberView);
        }
        TextView code = ui.mono("", ui.reading.code(12.5f), ui.ink); code.setTextIsSelectable(true); code.setHorizontallyScrolling(true); code.setPadding(gutter ? ui.dp(4) : ui.dp(14), 0, 0, 0);
        if (diff) {
            SpannableStringBuilder styled = new SpannableStringBuilder(); int offset = 0;
            for (int i = 0; i < split.length; i++) {
                String line = split[i]; styled.append(line); if (i < split.length - 1) styled.append('\n');
                int end = offset + line.length();
                Object color = line.startsWith("+") && !line.startsWith("+++") ? new BackgroundColorSpan(NativeUi.alpha(ui.emerald, .16f))
                        : line.startsWith("-") && !line.startsWith("---") ? new BackgroundColorSpan(NativeUi.alpha(ui.rose, .16f))
                        : line.startsWith("@@") ? new ForegroundColorSpan(ui.accent) : null;
                if (color != null && end > offset) styled.setSpan(color, offset, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                offset = styled.length();
            }
            code.setText(styled);
        } else code.setText(source);
        lines.addView(code);
        horizontal.addView(lines); vertical.addView(horizontal); return vertical;
    }
    private String pendingSave;
    private void exportChat() {
        if (chat == null || !chat.replayComplete || chat.mobileGap || chat.streamLimited || !actionsReady()
                || connectionPolicy.state() != ConnectionPolicy.State.LIVE || scopeRunning()) {
            showNotice(t("请等同步和本轮工作结束再导出。有缺失事件的聊天请从电脑导出。", "Wait for sync and active work to finish. Export from the computer if some events are missing."), true); return;
        }
        String heading = (direct ? name(botId) : s(conversation, "title")).replaceAll("[\\p{Cntrl}]+", " ").trim();
        StringBuilder out = new StringBuilder("# ").append(heading.isEmpty() ? "BotsTeam" : heading).append("\n\n");
        for (ChatState.Message message : chat.messages(s(conversation, "id"), botId, direct, zh())) {
            if ((!message.user && (message.member || message.historical && message.run == null))
                    || message.text.trim().isEmpty()) continue;
            if (message.run != null && message.run.truncated) { showNotice(t("有回复超过手机预览上限，请从电脑导出。", "Some replies exceed the phone preview limit. Export from the computer."), true); return; }
            String author = message.user ? t("你", "You") : name(message.employee).replaceAll("[\\p{Cntrl}]+", " ").trim();
            out.append("## ").append(author).append("\n\n").append(message.text).append("\n\n");
            if (message.run != null && message.run.unconfirmed && !message.historical)
                out.append(t("> 结果待确认。", "> Result unconfirmed.")).append("\n\n");
            if (out.length() > 2 * 1024 * 1024) { showNotice(t("会话过大，请从电脑导出。", "This chat is too large. Export from the computer."), true); return; }
        }
        saveTextDocument(out.toString(), "botsteam-chat.md", "text/markdown");
    }
    private void saveTextDocument(String content, String filename, String mime) {
        if (pendingSave != null) return;
        pendingSave = content;
        Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType(mime)
                .putExtra(Intent.EXTRA_TITLE, SecurityRules.safeFilename(filename));
        try { startActivityForResult(intent, SAVE_TEXT); }
        catch (android.content.ActivityNotFoundException error) { pendingSave = null; toast(t("没有可用的系统保存面板。", "No document picker available.")); }
    }
    private void saveFile() {
        saveTextDocument(fileContent, filePath.substring(filePath.lastIndexOf('/') + 1), "text/plain");
    }
    @Override protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code == PICK_ATTACHMENTS) { if (result == RESULT_OK) receiveAttachments(data); else pendingPick = null; return; }
        if (code == SAVE_DOWNLOAD) {
            if (result == RESULT_OK && data != null && data.getData() != null && "content".equals(data.getData().getScheme())) finishDownload(data.getData()); else pendingDownload = null;
            return;
        }
        if (code != SAVE_TEXT) return;
        String content = pendingSave; pendingSave = null;
        if (result != RESULT_OK || data == null || data.getData() == null || !"content".equals(data.getData().getScheme()) || content == null) return;
        android.net.Uri destination = data.getData();
        call(() -> { try (OutputStream output = getContentResolver().openOutputStream(destination, "wt")) { if (output == null) throw new java.io.IOException(); output.write(content.getBytes(StandardCharsets.UTF_8)); } return true; },
                ignored -> toast(t("已保存到手机。", "Saved to phone.")), error -> toast(t("保存失败，文件可能不完整。", "Could not save. The document may be incomplete.")));
    }

    // ================================================================ Desktop parity
    // Conversation model override, attachments, continue, context/compact, chat search, artifact
    // downloads and the all-project notification inbox. Each mirrors the desktop web client and
    // reuses its server contract; the server stays the only authority.

    // ---------------------------------------------------------------- Model / reasoning

    /** The Bot whose model the composer shows: the Leader for Team, else the selected Bot. */
    private String modelEmployee() { String leader = s(project, "leader_employee_id"); return team && !direct && !leader.isEmpty() ? leader : botId; }
    private JSONObject modelOverride(String employee) {
        if (direct || conversation == null) return null;
        JSONObject all = conversation.optJSONObject("model_overrides");
        return all == null ? null : all.optJSONObject(employee);
    }
    /** The Bot as this conversation runs it (desktop modelEmployee): its override, else the global Bot. */
    private JSONObject effectiveBot(String employee) {
        JSONObject bot = find(bots, employee), override = modelOverride(employee);
        if (bot == null || override == null) return bot;
        try { return new JSONObject(bot.toString()).put("provider_id", s(override, "provider_id")).put("model_id", s(override, "model_id")).put("thinking_level", s(override, "thinking_level")); }
        catch (Exception impossible) { return bot; }
    }
    private JSONObject findModel(String provider, String id) { return RoleAvailability.findModel(models, provider, id); }
    private static List<String> levels(JSONObject model) { return RoleAvailability.levels(model); }
    private void loadModels(Runnable done) {
        if (api == null || modelsLoading) return;
        ApiClient client = api; modelsLoading = true;
        call(() -> client.getObject("/api/models"), value -> {
            modelsLoading = false; JSONArray list = value.optJSONArray("models"); models = list == null ? new JSONArray() : list; done.run(); updateComposer();
        }, error -> { modelsLoading = false; done.run(); });
    }
    private String modelProfile = ""; // empty means the existing chat-scoped picker
    private void modelInfo() { showModelSheet("", ""); }
    private void showModelSheet(String profile, String returnTitle) {
        if (api == null || modelBusy) return;
        if (modelSheet != null) modelSheet.dismiss();
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(20), ui.dp(4), ui.dp(20), ui.dp(20));
        int nav = navigation; ApiClient client = api;
        boolean settings = !profile.isEmpty();
        String title = settings ? t("Bot 默认模型", "Bot default model") : team && !direct ? getString(R.string.team_model, name(modelEmployee())) : t("模型与推理", "Model & reasoning");
        Dialog sheet = ui.sheet(title, content, true);
        modelSheet = sheet; modelBody = content; modelQuery = ""; modelProfile = profile;
        sheet.setOnDismissListener(dialog -> {
            if (modelSheet != sheet) return;
            modelSheet = null; modelBody = null; modelProfile = "";
            if (settings && !destroyed && api == client && nav == navigation && panel.equals("settings")) openAvailability(returnTitle);
        });
        fillModelSheet(); sheet.show();
        if (models == null) loadModels(() -> { if (modelSheet == sheet) fillModelSheet(); });
    }
    private void fillModelSheet() {
        LinearLayout content = modelBody; if (content == null) return;
        content.removeAllViews();
        boolean settings = !modelProfile.isEmpty();
        String employee = settings ? modelProfile : modelEmployee();
        JSONObject bot = settings ? find(bots, employee) : effectiveBot(employee);
        boolean overridden = !settings && modelOverride(employee) != null, locked = (!settings && readOnlyChat()) || modelBusy || api == null;
        LinearLayout head = ui.row(); head.addView(avatar(employee, 40));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, 0, 0);
        labels.addView(ui.strong(name(employee), 16));
        String model = s(bot, "model_id");
        TextView current = ui.single((model.isEmpty() ? t("未设置模型", "No model set") : model) + (s(bot, "provider_id").isEmpty() ? "" : " · " + s(bot, "provider_id"))
                + " · " + MobileFeatures.thinkingLabel(s(bot, "thinking_level"), zh()), 13, ui.muted);
        current.setPadding(0, ui.dp(3), 0, 0); labels.addView(current);
        if (overridden) { TextView tag = ui.single(t("仅本会话 · 不影响全局 Bot", "This conversation only · global Bot unchanged"), 12, ui.accent); tag.setPadding(0, ui.dp(3), 0, 0); labels.addView(tag); }
        head.addView(labels, new LinearLayout.LayoutParams(0, -2, 1)); content.addView(head);
        TextView reasoningTitle = ui.sectionTitle(t("推理强度", "Reasoning")); reasoningTitle.setPadding(0, ui.dp(18), 0, ui.dp(8)); content.addView(reasoningTitle);
        JSONObject info = findModel(s(bot, "provider_id"), model);
        if (models == null) content.addView(ui.text(t("正在读取已启用的模型…", "Loading enabled models…"), 13.5f, ui.dim));
        else if (info == null) content.addView(ui.text(t("当前模型不在已启用列表中；请从下方选择一个已启用的模型。", "The current model is not enabled; choose an enabled model below."), 13.5f, ui.amber));
        else if (!RoleAvailability.modelChoice(settings || direct, s(info, "provider"))) content.addView(ui.text(t("请在 Bot 默认设置中调整 ACP 模型。", "Change ACP model settings in Bot defaults."), 13.5f, ui.dim));
        else {
            LinearLayout chips = ui.row();
            for (String level : levels(info)) {
                boolean on = level.equals(s(bot, "thinking_level"));
                TextView chip = ui.single(MobileFeatures.thinkingLabel(level, zh()), 13.5f, on ? ui.ink : ui.muted); chip.setGravity(Gravity.CENTER);
                chip.setPadding(ui.dp(14), 0, ui.dp(14), 0); if (on) chip.setTypeface(NativeUi.medium());
                ui.press(chip, on ? (ui.dark ? ui.outline(ui.active, ui.borderMedium, 17) : ui.shape(ui.active, 17)) : ui.outline(0, ui.borderSubtle, 17), 17);
                chip.setContentDescription(t("推理强度 ", "Reasoning ") + chip.getText() + (on ? " ✓" : "")); chip.setSelected(on);
                chip.setOnClickListener(view -> { if (!on && !modelBusy) { NativeHaptics.tick(view); saveModel(employee, info, level, false); } });
                lock(chip, locked && !on);
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(36)); params.rightMargin = ui.dp(6); chips.addView(chip, params);
            }
            HorizontalScrollView scroller = new HorizontalScrollView(this); scroller.setHorizontalScrollBarEnabled(false); scroller.addView(chips);
            content.addView(scroller, new LinearLayout.LayoutParams(-1, -2));
        }
        TextView modelTitle = ui.sectionTitle(t("模型", "Model")); modelTitle.setPadding(0, ui.dp(18), 0, ui.dp(8)); content.addView(modelTitle);
        EditText search = ui.field(t("搜索已启用的模型", "Search enabled models"), 120); search.setText(modelQuery);
        content.addView(search, new LinearLayout.LayoutParams(-1, ui.dp(46)));
        LinearLayout list = ui.column(0); list.setPadding(0, ui.dp(6), 0, 0); content.addView(list, new LinearLayout.LayoutParams(-1, -2));
        Runnable fill = () -> fillModelList(list, employee, bot, locked);
        search.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { modelQuery = text.toString(); fill.run(); }
            @Override public void afterTextChanged(Editable text) {}
        });
        fill.run();
        if (overridden) {
            TextView reset = ui.button(t("恢复 Bot 默认模型与推理强度", "Use Bot default model & reasoning"), NativeUi.Kind.SUBTLE, () -> saveModel(employee, null, null, true));
            lock(reset, locked); LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(12); content.addView(reset, params);
        }
        String note = settings ? t("只更改此 Bot 的默认设置；已有会话覆盖和正在运行的任务不变。", "Changes this Bot's defaults only. Existing conversation overrides and running tasks stay unchanged.")
                : readOnlyChat() ? t("此会话为只读（Loop 或已归档），不能更改模型。", "This conversation is read-only (Loop or archived); its model cannot change.")
                : direct ? t("更改只用于此 Bot 的后续任务，不改变正在运行的任务。", "Changes apply to this Bot's next tasks, not running work.")
                : t("仅更改当前会话的后续任务；不修改全局 Bot、其他会话或正在运行的任务。", "Applies only to this conversation's next tasks; global Bots, other chats and running work stay unchanged.");
        TextView hint = ui.text(modelBusy ? t("正在保存…", "Saving…") : note, 12.5f, ui.dim); hint.setPadding(0, ui.dp(14), 0, 0); content.addView(hint);
    }
    private void fillModelList(LinearLayout list, String employee, JSONObject bot, boolean locked) {
        list.removeAllViews();
        if (models == null) return;
        String needle = modelQuery.trim().toLowerCase(Locale.ROOT); int shown = 0;
        for (int i = 0; i < models.length(); i++) {
            JSONObject model = models.optJSONObject(i); if (model == null) continue;
            String provider = s(model, "provider"), id = s(model, "id");
            if (!RoleAvailability.modelChoice(!modelProfile.isEmpty() || direct, provider)) continue;
            if (!(provider + " " + id + " " + s(model, "name")).toLowerCase(Locale.ROOT).contains(needle)) continue;
            if (shown++ >= 80) break;
            boolean selected = provider.equals(s(bot, "provider_id")) && id.equals(s(bot, "model_id"));
            long window = model.optLong("contextWindow", 0);
            String detail = provider + (window > 0 ? " · " + MobileFeatures.tokens(window) + " ctx" : "") + " · " + (levels(model).equals(java.util.Collections.singletonList("off")) ? t("普通", "Standard") : t("推理", "Reasoning"));
            LinearLayout row = ui.sheetRow(null, id, detail, selected, () -> { if (!selected && !modelBusy) saveModel(employee, model, null, false); });
            ((LinearLayout.LayoutParams) row.getLayoutParams()).setMargins(0, 0, 0, ui.dp(2)); lock(row, locked && !selected);
            list.addView(row);
        }
        if (shown == 0) { TextView none = ui.text(t("没有已启用的匹配模型；请先在电脑端设置中添加。", "No enabled matching model. Add models in Settings on the computer."), 13, ui.dim); none.setPadding(0, ui.dp(8), 0, 0); list.addView(none); }
    }
    /** One acknowledged write: CAS conversation override, or selected Bot defaults. */
    private void saveModel(String employee, JSONObject model, String level, boolean reset) {
        boolean settings = !modelProfile.isEmpty();
        if (api == null || modelBusy || (settings ? !modelProfile.equals(employee) || reset : readOnlyChat())) return;
        JSONObject bot = settings ? find(bots, employee) : effectiveBot(employee), selection = null;
        if (bot == null) return;
        if (!reset) {
            if (!RoleAvailability.modelChoice(settings || direct, s(model, "provider"))) return;
            List<String> supported = levels(model);
            boolean same = s(model, "provider").equals(s(bot, "provider_id")) && s(model, "id").equals(s(bot, "model_id"));
            String preferred = level == null && !same ? MobileFeatures.geminiSelection(s(model, "id"), supported) : level;
            if (preferred == null) preferred = MobileFeatures.preferredThinking(supported, s(model, "defaultThinkingLevel"), same, s(bot, "thinking_level"));
            if (preferred.isEmpty() && !supported.isEmpty()) {
                Dialog owner = modelSheet; int nav = navigation;
                String[] labels = new String[supported.size()];
                for (int i = 0; i < labels.length; i++) labels[i] = MobileFeatures.thinkingLabel(supported.get(i), zh());
                new AlertDialog.Builder(this).setTitle(t("Gemini 无法关闭推理，请选择档位", "Choose a reasoning level for Gemini"))
                        .setItems(labels, (dialog, index) -> { if (modelSheet == owner && navigation == nav) saveModel(employee, model, supported.get(index), false); })
                        .setNegativeButton(t("取消", "Cancel"), null).show();
                return;
            }
            if (!supported.contains(preferred)) { showNotice(t("此模型不支持该推理等级。", "This reasoning level is not supported by the model."), true); return; }
            selection = object("provider_id", s(model, "provider"), "model_id", s(model, "id"), "thinking_level", preferred);
        }
        ApiClient client = api; int nav = navigation; JSONObject wanted = selection; Dialog sheet = modelSheet;
        modelBusy = true; fillModelSheet();
        Runnable done = () -> { modelBusy = false; if (sheet != null && modelSheet == sheet) sheet.dismiss(); updateComposer(); };
        if (settings || direct) {
            // No role, enablement, fallback, or compaction fields ride along with a model selection.
            call(() -> client.send("POST", "/api/employees/" + q(employee), wanted), updated -> {
                boolean ok = s(updated, "id").equals(employee) && RoleAvailability.confirmed(wanted, updated);
                if (ok) acceptBotSettings(updated);
                done.run();
                if (ok) haptic(true); else { showNotice(t("保存后回读不一致，未重试。", "The saved settings read back differently. Not retried."), true); if (!settings) loadHome(); }
            }, error -> { done.run(); displayError(error, true); if (!settings) loadHome(); });
            return;
        }
        JSONObject conv = conversation; String projectId = s(project, "id"); int revision = conv == null ? 0 : conv.optInt("model_revision");
        if (conv == null) { modelBusy = false; fillModelSheet(); return; }
        call(() -> client.send("POST", "/api/conversations/" + q(s(conv, "id")) + "/model", object("project_id", projectId, "employee_id", employee, "revision", revision, "selection", wanted == null ? JSONObject.NULL : wanted)), updated -> {
            JSONObject overrides = updated.optJSONObject("model_overrides"), saved = overrides == null ? null : overrides.optJSONObject(employee);
            boolean ok = s(updated, "id").equals(s(conv, "id")) && s(updated, "project_id").equals(projectId) && updated.optInt("model_revision") == revision + 1
                    && (wanted == null ? saved == null : saved != null && s(saved, "provider_id").equals(s(wanted, "provider_id")) && s(saved, "model_id").equals(s(wanted, "model_id")) && s(saved, "thinking_level").equals(s(wanted, "thinking_level")));
            if (ok && nav == navigation && conversation != null && s(conversation, "id").equals(s(updated, "id"))) conversation = updated;
            done.run(); loadConversations(projectId);
            if (ok) haptic(true); else showNotice(t("会话模型回读不一致，请刷新核对。", "Conversation model read back differently; refresh to check."), true);
        }, error -> { modelBusy = false; fillModelSheet(); displayError(error, true); loadConversations(projectId); });
    }

    // ---------------------------------------------------------------- Attachments

    private static final class Draft { String id = "", name = "", mime = "", kind = "", error = ""; long size; boolean uploading; byte[] local; }
    /** A paste gesture only stages text. Upload starts after a separate explicit Send. */
    private boolean receiveLongPaste() {
        if (api == null || readOnlyChat() || draftKey.isEmpty() || sending) return false;
        ClipboardManager clipboard = (ClipboardManager) getSystemService(CLIPBOARD_SERVICE);
        ClipData clip = clipboard == null ? null : clipboard.getPrimaryClip();
        if (clip == null || clip.getItemCount() != 1) return false;
        CharSequence value = clip.getItemAt(0).getText();
        if (value == null || value.length() < 8192) return false;
        // Do not allocate a second copy of unbounded clipboard data.
        if (value.length() > 2 * 1024 * 1024) {
            showNotice(t("文本过大，请先另存为文件再添加。", "This text is too large. Save it as a file and attach it."), true); return true;
        }
        byte[] bytes = value.toString().getBytes(StandardCharsets.UTF_8);
        if (bytes.length < 32 * 1024) return false;
        int localBytes = 0;
        for (List<Draft> group : attachmentDrafts.values()) for (Draft item : group) if (item.local != null) localBytes += item.local.length;
        List<Draft> group = attachmentDrafts.computeIfAbsent(draftKey, ignored -> new ArrayList<>());
        if (group.size() >= 4 || bytes.length > 2 * 1024 * 1024 || localBytes + bytes.length > 8 * 1024 * 1024) {
            showNotice(t("文本无法放入附件，请先移除已有附件或另存为文件。", "Can't stage this text. Remove an attachment or save it as a file."), true); return true;
        }
        Draft draft = new Draft(); draft.name = "pasted-" + System.currentTimeMillis() + ".txt";
        draft.local = bytes; draft.size = bytes.length; draft.kind = "text"; group.add(draft);
        renderAttachments(); updateComposer();
        showNotice(t("已添加文字文件草稿，发送前不会上传。", "Text file staged locally. It won't upload until you send."), false);
        return true;
    }
    private static final class PickScope { String key, project, conversation, employee; boolean direct; }
    private List<Draft> draftsFor(String key) { List<Draft> list = attachmentDrafts.get(key); return list == null ? new ArrayList<>() : list; }
    /** The draft scope files are uploaded for: captured when picking, so a late result never lands elsewhere. */
    private PickScope pickScope() {
        PickScope scope = new PickScope(); scope.key = draftKey; scope.project = s(project, "id"); scope.conversation = s(conversation, "id");
        scope.direct = direct; scope.employee = direct ? botId : modelEmployee(); return scope;
    }
    private void pickAttachments() {
        if (api == null || chat == null || readOnlyChat() || draftKey.isEmpty()) return;
        String problem = MobileFeatures.attachmentProblem(draftsFor(draftKey).size(), 1, zh());
        if (problem != null) { showNotice(problem, true); return; }
        pendingPick = pickScope();
        Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*").putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
        try { startActivityForResult(intent, PICK_ATTACHMENTS); } catch (android.content.ActivityNotFoundException error) { pendingPick = null; toast(t("没有可用的系统文件选择器。", "No document picker available.")); }
    }
    private void receiveAttachments(Intent data) {
        PickScope scope = pendingPick; pendingPick = null;
        if (scope == null || data == null || api == null) return;
        List<Uri> uris = new ArrayList<>();
        if (data.getClipData() != null) for (int i = 0; i < data.getClipData().getItemCount(); i++) uris.add(data.getClipData().getItemAt(i).getUri());
        else if (data.getData() != null) uris.add(data.getData());
        queueAttachments(scope, uris);
    }
    private void queueAttachments(PickScope scope, List<Uri> uris) {
        List<Draft> list = attachmentDrafts.get(scope.key); if (list == null) { list = new ArrayList<>(); attachmentDrafts.put(scope.key, list); }
        for (Uri uri : uris) {
            if (uri == null || !"content".equals(uri.getScheme())) continue;
            String name = "attachment"; long size = -1;
            try (android.database.Cursor cursor = getContentResolver().query(uri, new String[]{android.provider.OpenableColumns.DISPLAY_NAME, android.provider.OpenableColumns.SIZE}, null, null, null)) {
                if (cursor != null && cursor.moveToFirst()) {
                    if (!cursor.isNull(0)) name = cursor.getString(0);
                    if (!cursor.isNull(1)) size = cursor.getLong(1);
                }
            } catch (Exception unreadable) { /* size checked again while reading */ }
            // Some providers report 0 / no size: treat as unknown here; reading enforces 1 byte–8 MiB.
            String problem = MobileFeatures.attachmentProblem(list.size(), size <= 0 ? 1 : size, zh());
            if (problem != null) { showNotice(problem + " " + name, true); haptic(false); break; }
            Draft draft = new Draft(); draft.name = MobileFeatures.cleanName(name); draft.size = Math.max(0, size); draft.uploading = true; list.add(draft);
            uploadAttachment(scope, draft, uri);
        }
        renderAttachments(); updateComposer();
    }
    private void uploadAttachment(PickScope scope, Draft draft, Uri uri) {
        ApiClient client = api;
        long known = draft.size;
        call(() -> client.upload(MobileFeatures.uploadPath(scope.project, scope.conversation, scope.direct, scope.employee, draft.name),
                () -> getContentResolver().openInputStream(uri), known), meta -> {
            List<Draft> list = attachmentDrafts.get(scope.key);
            if (s(meta, "id").isEmpty()) { if (list != null) list.remove(draft); showNotice(t("附件上传回执无效，未加入消息。", "Invalid attachment receipt; not added."), true); }
            else { draft.uploading = false; draft.id = s(meta, "id"); draft.name = s(meta, "name").isEmpty() ? draft.name : s(meta, "name"); draft.size = meta.optLong("size", draft.size); draft.mime = s(meta, "mime_type"); draft.kind = s(meta, "kind"); if (list == null || !list.contains(draft)) deleteDraftOnServer(scope, draft); }
            renderAttachments(); updateComposer();
        }, error -> {
            List<Draft> list = attachmentDrafts.get(scope.key); if (list != null) list.remove(draft);
            String reason = error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 0 ? error.getMessage() : serverError(error);
            haptic(false); showNotice(t("附件未上传：", "Attachment not uploaded: ") + draft.name + (reason == null ? t("（连接中断，未自动重试）", " (connection lost; not retried)") : " · " + reason), true);
            renderAttachments(); updateComposer();
        });
    }
    private void removeAttachment(String key, Draft draft) {
        if (draft.uploading || api == null) return;
        if (draft.id.isEmpty() && draft.local != null) {
            List<Draft> group = attachmentDrafts.get(key); if (group != null) group.remove(draft);
            renderAttachments(); updateComposer(); return;
        }
        PickScope scope = pickScope(); scope.key = key;
        ApiClient client = api; draft.uploading = true; renderAttachments();
        call(() -> client.send("DELETE", MobileFeatures.deletePath(draft.id, scope.project, scope.conversation, scope.direct, scope.employee), null), ignored -> {
            List<Draft> list = attachmentDrafts.get(key); if (list != null) list.remove(draft); renderAttachments(); updateComposer();
        }, error -> {
            boolean gone = error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 404;
            List<Draft> list = attachmentDrafts.get(key);
            if (gone && list != null) list.remove(draft); else { draft.uploading = false; displayError(error, true); }
            renderAttachments(); updateComposer();
        });
    }
    private void deleteDraftOnServer(PickScope scope, Draft draft) {
        if (api == null || draft.id.isEmpty()) return; ApiClient client = api;
        call(() -> client.send("DELETE", MobileFeatures.deletePath(draft.id, scope.project, scope.conversation, scope.direct, scope.employee), null), ignored -> {}, ignored -> {});
    }
    /** Chips above the composer island: name, size or upload state, and a remove button. */
    private void renderAttachments() {
        if (attachmentStrip == null) return;
        attachmentStrip.removeAllViews();
        List<Draft> list = draftsFor(draftKey);
        ((View) attachmentStrip.getParent()).setVisibility(list.isEmpty() ? View.GONE : View.VISIBLE);
        for (Draft draft : list) {
            LinearLayout chip = ui.row(); chip.setPadding(ui.dp(10), 0, ui.dp(2), 0); chip.setBackground(ui.pillBackground(16)); ui.floating(chip, 1);
            chip.addView(ui.glyph(draft.kind.equals("image") || draft.mime.startsWith("image/") ? "image" : "paperclip", ui.muted, 15));
            TextView label = ui.single(draft.name, 12.5f, ui.ink); label.setMaxWidth(ui.dp(150)); label.setEllipsize(TextUtils.TruncateAt.MIDDLE); label.setPadding(ui.dp(6), 0, ui.dp(4), 0); chip.addView(label);
            TextView detail = ui.single(draft.uploading ? (draft.id.isEmpty() ? t("上传中…", "Uploading…") : t("移除中…", "Removing…")) : draft.local != null && draft.id.isEmpty() ? t("未上传", "Local only") : MobileFeatures.size(draft.size), 11.5f, ui.dim); chip.addView(detail);
            ImageView remove = ui.iconButton("close", t("移除附件 ", "Remove attachment ") + draft.name, () -> removeAttachment(draftKey, draft));
            remove.setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9)); remove.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32))); lock(remove, draft.uploading);
            chip.addView(remove);
            chip.setContentDescription(draft.name + " · " + detail.getText());
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(34)); params.setMargins(ui.dp(2), ui.dp(2), ui.dp(6), ui.dp(4));
            attachmentStrip.addView(chip, params);
        }
    }
    /** Sent attachments under the user bubble: images preview, other files save to the phone. */
    private void bindUserAttachments(LinearLayout holder, JSONObject task) {
        JSONArray values = task == null ? null : task.optJSONArray("attachments");
        String stamp = values == null ? "" : values.toString();
        if (stamp.equals(holder.getTag())) return;
        holder.setTag(stamp); holder.removeAllViews(); holder.setVisibility(values == null || values.length() == 0 ? View.GONE : View.VISIBLE);
        if (values == null) return;
        String projectId = s(task, "project_id");
        for (int i = 0; i < values.length(); i++) {
            JSONObject value = values.optJSONObject(i); if (value == null || s(value, "id").isEmpty()) continue;
            boolean image = s(value, "kind").equals("image");
            TextView chip = ui.chip(s(value, "name") + " · " + MobileFeatures.size(value.optLong("size")), image ? "image" : "paperclip", () -> {
                if (image) previewAttachment(projectId, value); else downloadAttachment(projectId, value);
            });
            chip.setMaxWidth(ui.dp(240)); chip.setEllipsize(TextUtils.TruncateAt.MIDDLE); chip.setBackground(ui.outline(0, ui.borderSubtle, 16));
            chip.setContentDescription((image ? t("预览图片 ", "Preview image ") : t("保存附件 ", "Save attachment ")) + s(value, "name"));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(32)); params.setMargins(ui.dp(6), ui.dp(6), 0, 0); holder.addView(chip, params);
        }
    }
    private void previewAttachment(String projectId, JSONObject value) {
        if (api == null) return; ApiClient client = api;
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(16));
        TextView loading = ui.text(t("正在读取图片…", "Loading image…"), 14, ui.dim); content.addView(loading);
        Dialog sheet = ui.sheet(s(value, "name"), content, true); sheet.show();
        call(() -> {
            byte[] data = client.bytes(MobileFeatures.readPath(s(value, "id"), projectId, false), (int) MobileFeatures.MAX_ATTACHMENT_BYTES + 1024);
            android.graphics.BitmapFactory.Options bounds = new android.graphics.BitmapFactory.Options(); bounds.inJustDecodeBounds = true;
            android.graphics.BitmapFactory.decodeByteArray(data, 0, data.length, bounds);
            android.graphics.BitmapFactory.Options options = new android.graphics.BitmapFactory.Options(); options.inSampleSize = 1;
            while (Math.max(bounds.outWidth, bounds.outHeight) / options.inSampleSize > 2048) options.inSampleSize *= 2;
            android.graphics.Bitmap bitmap = android.graphics.BitmapFactory.decodeByteArray(data, 0, data.length, options);
            if (bitmap == null) throw new java.io.IOException("undecodable");
            return bitmap;
        }, bitmap -> {
            if (!sheet.isShowing()) return;
            content.removeAllViews();
            ImageView image = new ImageView(this); image.setImageBitmap(bitmap); image.setAdjustViewBounds(true); image.setContentDescription(s(value, "name"));
            content.addView(image, new LinearLayout.LayoutParams(-1, -2));
            TextView save = ui.button(t("保存到手机", "Save to phone"), NativeUi.Kind.SUBTLE, () -> { sheet.dismiss(); downloadAttachment(projectId, value); });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(12); content.addView(save, params);
        }, error -> { if (sheet.isShowing()) loading.setText(t("图片无法读取或已不在此项目中。", "The image could not be read or is no longer in this project.")); });
    }
    private void downloadAttachment(String projectId, JSONObject value) {
        beginSave(new String[]{projectId, s(value, "id"), "attachment", MobileFeatures.cleanName(s(value, "name")), String.valueOf(value.optLong("size"))});
    }

    // ---------------------------------------------------------------- Continue

    /** Latest root of this chat when desktop would offer Continue / Adjust; null otherwise. */
    private JSONObject latestRoot() {
        if (chat == null) return null;
        JSONObject latest = null;
        for (JSONObject task : chat.tasks.values()) {
            if (!s(task, "parent_id").isEmpty() || !chat.belongs(task, s(conversation, "id"), botId, direct)) continue;
            if (latest == null || (s(task, "created_at") + s(task, "id")).compareTo(s(latest, "created_at") + s(latest, "id")) > 0) latest = task;
        }
        return latest;
    }
    private JSONObject continuableRoot() {
        if (chat == null || loopChat() || readOnlyChat()) return null;
        JSONObject latest = latestRoot();
        if (latest == null || "cleanup_unknown".equals(s(latest, "phase")) || "waiting_cleanup".equals(s(latest, "phase"))) return null;
        JSONObject control = latest.optJSONObject("control");
        boolean loop = latest.optJSONObject("loop") != null || !s(latest, "loop_id").isEmpty();
        return MobileFeatures.canContinue(true, s(latest, "status"), control != null && control.optBoolean("user_interrupted"), s(control, "replacement_task_id"), loop) ? latest : null;
    }
    private String recoveryStamp = "";
    private View recoveryRow(JSONObject rootTask) {
        String stamp = s(rootTask, "id") + "|" + s(rootTask, "status") + "|" + s(rootTask.optJSONObject("control"), "revision") + "|" + continueBusy + "|" + zh();
        if (recoveryView != null && stamp.equals(recoveryStamp)) return recoveryView;
        recoveryStamp = stamp;
        if (recoveryView != null && recoveryView.getParent() != null) ((ViewGroup) recoveryView.getParent()).removeView(recoveryView);
        LinearLayout row = ui.row(); row.setPadding(0, ui.dp(2), 0, ui.dp(14)); row.setTag("recovery");
        TextView resume = ui.button(continueBusy ? t("正在继续…", "Continuing…") : t("继续", "Continue"), NativeUi.Kind.SUBTLE, () -> continueRoot(rootTask, "", ""));
        resume.setTextSize(13.5f); resume.setMinHeight(ui.dp(36)); resume.setPadding(ui.dp(16), 0, ui.dp(16), 0); lock(resume, continueBusy);
        resume.setContentDescription(t("新建一轮继续未完成的工作（重新核对当前文件）", "Start a new turn that continues the unfinished work (re-checks current files)"));
        row.addView(resume, new LinearLayout.LayoutParams(-2, ui.dp(36)));
        TextView adjust = ui.button(t("调整后继续…", "Adjust and continue…"), NativeUi.Kind.GHOST, () -> adjustContinue(rootTask));
        adjust.setTextSize(13.5f); adjust.setMinHeight(ui.dp(36)); adjust.setPadding(ui.dp(14), 0, ui.dp(14), 0); lock(adjust, continueBusy);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(36)); params.leftMargin = ui.dp(8); row.addView(adjust, params);
        recoveryView = row; return row;
    }
    private void continueRoot(JSONObject rootTask, String employee, String instructions) {
        if (api == null || chat == null || continueBusy || !inChat) return;
        JSONObject current = continuableRoot();
        if (current == null || !s(current, "id").equals(s(rootTask, "id")) || !s(current.optJSONObject("control"), "revision").equals(s(rootTask.optJSONObject("control"), "revision"))) {
            showNotice(t("任务状态已变化，请按最新状态操作。", "Task state changed. Check its current status."), true); refreshScope(true); return;
        }
        String assignee = s(rootTask, "assigned_employee_id");
        if (!newTaskAllowed(employee.isEmpty() ? assignee : employee, "leader".equals(s(rootTask, "mode")) && (employee.isEmpty() || employee.equals(assignee)))) return;
        JSONObject control = rootTask.optJSONObject("control");
        TaskCommands.Request command;
        try { command = TaskCommands.retry(s(rootTask, "id"), control == null ? 0 : control.optInt("revision"), employee.isEmpty() ? s(rootTask, "assigned_employee_id") : employee, instructions); }
        catch (IllegalArgumentException invalid) { showNotice(t("补充说明最多 12000 字符。", "Instructions are limited to 12000 characters."), true); return; }
        ApiClient client = api; ChatState selected = chat; continueBusy = true; renderMessages(false); NativeHaptics.tick(root);
        call(() -> executeTaskCommand(client, command), task -> {
            continueBusy = false;
            if (chat == selected) { haptic(true); if (!s(task, "id").isEmpty()) selected.tasks.put(s(task, "id"), task); renderMessages(true); refreshScope(true); }
        }, error -> { continueBusy = false; if (chat == selected) { displayError(error, true); renderMessages(false); refreshScope(true); } });
    }
    private void adjustContinue(JSONObject rootTask) {
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(20), ui.dp(4), ui.dp(20), ui.dp(16));
        String[] chosen = {s(rootTask, "assigned_employee_id")}; Dialog[] holder = new Dialog[1];
        TextView who = ui.sectionTitle(t("由谁继续", "Continue with")); who.setPadding(0, 0, 0, ui.dp(6)); content.addView(who);
        LinearLayout people = ui.column(0); content.addView(people);
        Runnable fillPeople = new Runnable() { @Override public void run() {
            people.removeAllViews();
            for (int i = 0; i < bots.length(); i++) {
                JSONObject bot = bots.optJSONObject(i); String id = s(bot, "id");
                if (!targetAvailable(bot, "leader".equals(s(rootTask, "mode")) && id.equals(s(rootTask, "assigned_employee_id")))) continue;
                LinearLayout row = ui.sheetRow(avatar(id, 28), name(id), s(bot, "model_id"), id.equals(chosen[0]), () -> { chosen[0] = id; run(); });
                ((LinearLayout.LayoutParams) row.getLayoutParams()).setMargins(0, 0, 0, ui.dp(2)); people.addView(row);
            }
        } };
        fillPeople.run();
        TextView change = ui.sectionTitle(t("调整说明（可选）", "Changes (optional)")); change.setPadding(0, ui.dp(14), 0, ui.dp(6)); content.addView(change);
        EditText instructions = ui.field(t("例如：只修复测试，不要改接口", "e.g. only fix the tests; keep the API"), 12000);
        instructions.setSingleLine(false); instructions.setMinLines(3); instructions.setMaxLines(8); instructions.setGravity(Gravity.TOP | Gravity.START);
        instructions.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        content.addView(instructions, new LinearLayout.LayoutParams(-1, -2));
        TextView note = ui.text(t("换成其他 Bot 时以单 Bot 方式继续；会重新核对当前文件，之前的未完成内容未经验证。", "Another Bot continues directly as a single Bot. Current files are re-checked; earlier partial work is unverified."), 12.5f, ui.dim);
        note.setPadding(0, ui.dp(10), 0, ui.dp(12)); content.addView(note);
        content.addView(ui.button(t("继续", "Continue"), NativeUi.Kind.PRIMARY, () -> { holder[0].dismiss(); continueRoot(rootTask, chosen[0], instructions.getText().toString()); }), new LinearLayout.LayoutParams(-1, -2));
        holder[0] = ui.sheet(t("调整后继续", "Adjust and continue"), content, true); holder[0].show();
    }

    // ---------------------------------------------------------------- Context and /compact

    /** Roots of the main chat Bot in this scope, oldest first (desktop context.js state.roots). */
    private List<JSONObject> contextRoots() {
        List<JSONObject> roots = new ArrayList<>(); if (chat == null) return roots;
        String employee = modelEmployee();
        for (JSONObject task : chat.tasks.values()) if (s(task, "parent_id").isEmpty() && s(task, "assigned_employee_id").equals(employee) && chat.belongs(task, s(conversation, "id"), botId, direct)) roots.add(task);
        roots.sort((a, b) -> (s(a, "created_at") + s(a, "id")).compareTo(s(b, "created_at") + s(b, "id")));
        return roots;
    }
    private MobileFeatures.Context currentContext(List<JSONObject> roots) {
        JSONObject observed = null; String rootId = "";
        for (int i = roots.size() - 1; i >= 0; i--) { String id = s(roots.get(i), "id"); if (contextStats.containsKey(id)) { observed = contextStats.get(id); rootId = id; break; } }
        JSONObject usage = observed == null ? null : observed.optJSONObject("contextUsage");
        long tokens = usage != null && usage.has("tokens") && !usage.isNull("tokens") ? usage.optLong("tokens", -1) : -1;
        long window = usage == null ? -1 : usage.optLong("contextWindow", -1);
        double percent = usage != null && usage.has("percent") && !usage.isNull("percent") ? usage.optDouble("percent", -1) : -1;
        JSONObject bot = effectiveBot(modelEmployee()), model = findModel(s(bot, "provider_id"), s(bot, "model_id"));
        Long estimate = contextEstimates.get(rootId);
        return MobileFeatures.context(tokens, window, percent, model == null ? -1 : model.optLong("contextWindow", -1), estimate == null ? -1 : estimate);
    }
    private void updateContext() {
        if (contextChip == null || chat == null) return;
        JSONObject bot = effectiveBot(modelEmployee());
        String scope = scopeKey() + ":" + modelEmployee() + ":" + s(bot, "provider_id") + ":" + s(bot, "model_id");
        if (!scope.equals(contextScope)) { contextScope = scope; contextSignature = ""; contextRequest++; contextStats.clear(); contextVersions.clear(); }
        List<JSONObject> roots = contextRoots(); JSONObject latest = roots.isEmpty() ? null : roots.get(roots.size() - 1);
        MobileFeatures.Context usage = currentContext(roots);
        String prefix = usage.estimated ? "~" : "";
        contextChip.setVisibility(loopChat() ? View.GONE : View.VISIBLE);
        contextChip.setText(usage.known() ? prefix + usage.percent + "%" : "—");
        contextRing.set(usage.percent, usage.percent >= 80 ? ui.rose : usage.percent >= 60 ? ui.amber : ui.muted);
        contextChip.setContentDescription(t("主会话 Context ", "Main chat context ") + (usage.known() ? prefix + usage.percent + "% · " + prefix + MobileFeatures.tokens(usage.used) + " / " + MobileFeatures.tokens(usage.size) : t("用量未知", "unknown")));
        String signature = scope + ":" + (latest == null ? "" : s(latest, "id") + ":" + s(latest, "run_id") + ":" + s(latest, "status") + ":" + s(latest, "updated_at"));
        if (latest != null && !signature.equals(contextSignature)) { contextSignature = signature; loadContext(s(latest, "id"), scope); }
        if (contextBody != null) fillContextSheet();
    }
    private void loadContext(String task, String scope) {
        if (api == null) return; ApiClient client = api; int request = ++contextRequest; int version = contextVersions.getOrDefault(task, 0);
        call(() -> client.getObject("/api/tasks/" + q(task) + "/stats"), stats -> {
            if (!scope.equals(contextScope) || request != contextRequest || version != contextVersions.getOrDefault(task, 0)) return;
            JSONObject usage = stats.optJSONObject("contextUsage");
            if (usage != null && usage.has("tokens") && !usage.isNull("tokens")) contextEstimates.remove(task);
            contextStats.put(task, stats); updateContext();
        }, ignored -> { /* Missing snapshots are unknown, not zero; the next state change retries. */ });
    }
    /** Live context_usage event of a main-chat root. */
    private void ingestContext(String task, JSONObject stats) {
        if (chat == null || task.isEmpty() || !s(chat.tasks.get(task), "parent_id").isEmpty() || chat.tasks.get(task) == null) return;
        contextVersions.put(task, contextVersions.getOrDefault(task, 0) + 1);
        JSONObject usage = stats.optJSONObject("contextUsage");
        if (usage != null && usage.has("tokens") && !usage.isNull("tokens")) contextEstimates.remove(task);
        contextStats.put(task, stats); updateContext();
    }
    private void contextSheet() {
        if (contextSheetDialog != null) contextSheetDialog.dismiss();
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(20), ui.dp(4), ui.dp(20), ui.dp(18));
        Dialog sheet = ui.sheet(t("主会话 · Context", "Main chat · Context"), content, false);
        contextSheetDialog = sheet; contextBody = content;
        sheet.setOnDismissListener(dialog -> { if (contextSheetDialog == sheet) { contextSheetDialog = null; contextBody = null; } });
        fillContextSheet(); sheet.show();
    }
    private void fillContextSheet() {
        LinearLayout content = contextBody; if (content == null || chat == null) return;
        content.removeAllViews();
        List<JSONObject> roots = contextRoots(); JSONObject latest = roots.isEmpty() ? null : roots.get(roots.size() - 1);
        MobileFeatures.Context usage = currentContext(roots); String prefix = usage.estimated ? "~" : "";
        TextView big = ui.strong(usage.known() ? prefix + usage.percent + "%" : "—", 30); big.setGravity(Gravity.CENTER); content.addView(big, new LinearLayout.LayoutParams(-1, -2));
        TextView amount = ui.single(prefix + MobileFeatures.tokens(usage.used) + " / " + MobileFeatures.tokens(usage.size) + (usage.estimated ? t("（估算）", " (est.)") : ""), 14, ui.muted);
        amount.setGravity(Gravity.CENTER); amount.setPadding(0, ui.dp(4), 0, ui.dp(12)); content.addView(amount, new LinearLayout.LayoutParams(-1, -2));
        TextView about = ui.text(getString(R.string.context_explanation, name(modelEmployee())), 12.5f, ui.dim);
        content.addView(about);
        boolean busy = !chat.active(s(conversation, "id"), botId, direct).isEmpty();
        TextView compact = ui.button(compactBusy ? t("压缩中…", "Compacting…") : t("压缩上下文", "Compact context"), NativeUi.Kind.SUBTLE, () -> compactContext("", null));
        lock(compact, latest == null || busy || compactBusy || readOnlyChat());
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(14); content.addView(compact, params);
        TextView note = ui.text(latest == null ? t("主会话尚无可压缩的上下文。", "No main-chat context to compact yet.") : busy ? t("会话忙碌，请等待任务结束后压缩。", "Chat is busy; compact after its tasks finish.")
                : nativeCompact() ? t("也可在输入框输入 /compact。使用 Antigravity 原生压缩，不接受保留重点。", "Or type /compact. Uses Antigravity native compaction, which takes no retention notes.")
                : t("也可在输入框输入 /compact [保留重点]。使用 Pi 原生压缩与当前 Bot 配置。", "Or type /compact [what to retain]. Uses Pi native compaction with the current Bot settings."), 12.5f, ui.dim);
        note.setPadding(0, ui.dp(10), 0, 0); content.addView(note);
    }
    /** Antigravity runs its own /compact, which takes no retention notes (desktop context.js native()). */
    private boolean nativeCompact() { return "antigravity-acp".equals(s(effectiveBot(modelEmployee()), "provider_id")); }
    private void compactContext(String instructions, Runnable success) {
        if (api == null || chat == null || readOnlyChat()) return;
        List<JSONObject> roots = contextRoots(); JSONObject latest = roots.isEmpty() ? null : roots.get(roots.size() - 1);
        if (latest == null) { haptic(false); showNotice(t("主会话尚无可压缩的上下文。", "No main-chat context is available to compact yet."), true); return; }
        if (compactBusy || !chat.active(s(conversation, "id"), botId, direct).isEmpty()) { haptic(false); showNotice(t("会话忙碌，请等待任务结束后再压缩。", "Chat is busy. Wait for its tasks to finish before compacting."), true); return; }
        String task = s(latest, "id"), scope = contextScope; ApiClient client = api;
        compactBusy = true; NativeHaptics.tick(root); showNotice(nativeCompact() ? t("正在使用 Antigravity 原生压缩…", "Using Antigravity native compaction…") : t("正在使用 Pi 原生压缩…", "Using Pi native compaction…"), false); if (contextBody != null) fillContextSheet();
        call(() -> client.send("POST", "/api/tasks/" + q(task) + "/compact", object("instructions", instructions), 120_000), result -> {
            compactBusy = false;
            if (!scope.equals(contextScope)) return;
            long before = result.optLong("tokensBefore", -1), after = result.optLong("estimatedTokensAfter", -1);
            if (after > 0) {
                contextEstimates.put(task, after); JSONObject previous = contextStats.get(task), usage = previous == null ? null : previous.optJSONObject("contextUsage");
                contextStats.put(task, object("contextUsage", object("contextWindow", usage == null ? 0 : usage.optLong("contextWindow", 0), "tokens", JSONObject.NULL, "percent", JSONObject.NULL)));
                contextVersions.put(task, contextVersions.getOrDefault(task, 0) + 1);
            }
            haptic(true); showNotice(t("已压缩", "Compacted") + (before >= 0 && after > 0 ? " · " + MobileFeatures.tokens(before) + " → ~" + MobileFeatures.tokens(after) : ""), false);
            if (success != null) success.run();
            contextSignature = ""; updateContext();
        }, error -> {
            compactBusy = false; String reason = serverError(error);
            if (reason == null) displayError(error, true); else { haptic(false); showNotice(t("压缩失败：", "Compaction failed: ") + reason, true); }
            if (contextBody != null) fillContextSheet();
        });
    }
    /** Small progress ring for the context chip (desktop conic ring). */
    private static final class Ring extends android.graphics.drawable.Drawable {
        private final android.graphics.Paint track = new android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG), arc = new android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG);
        private final android.graphics.RectF box = new android.graphics.RectF();
        private int percent = -1;
        Ring(int trackColor, float stroke) {
            for (android.graphics.Paint paint : new android.graphics.Paint[]{track, arc}) { paint.setStyle(android.graphics.Paint.Style.STROKE); paint.setStrokeWidth(stroke); paint.setStrokeCap(android.graphics.Paint.Cap.ROUND); }
            track.setColor(trackColor);
        }
        void set(int value, int color) { percent = value; arc.setColor(color); invalidateSelf(); }
        @Override public void draw(android.graphics.Canvas canvas) {
            float inset = track.getStrokeWidth() / 2 + 1; box.set(getBounds()); box.inset(inset, inset);
            canvas.drawOval(box, track); if (percent > 0) canvas.drawArc(box, -90, percent * 3.6f, false, arc);
        }
        @Override public void setAlpha(int alpha) {}
        @Override public void setColorFilter(android.graphics.ColorFilter filter) {}
        @Override public int getOpacity() { return android.graphics.PixelFormat.TRANSLUCENT; }
    }

    // ---------------------------------------------------------------- File links and downloads

    /** A project file named by a message link: view it, save the original to the phone, or copy its path. */
    private void fileLinkSheet(String path) {
        if (project == null || workRoot(project).isEmpty()) return;
        String projectId = s(project, "id");
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        if (!MobileFeatures.downloadableArtifact(path)) content.addView(ui.sheetRow(ui.glyph("code", ui.muted, 20), t("查看源码 / Diff", "View source / Diff"), path, false, () -> { holder[0].dismiss(); openFile(projectId, path, false); }));
        content.addView(ui.sheetRow(ui.glyph("download", ui.muted, 20), t("下载到手机", "Download to phone"), sshProject() ? t("从 SSH 主机经电脑下载", "From the SSH host via the computer") : t("从电脑下载原文件", "Original file from the computer"), false, () -> { holder[0].dismiss(); startDownload(projectId, path); }));
        int slash = path.lastIndexOf('/');
        if (slash > 0) {
            String folder = path.substring(0, slash);
            content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("下载所在文件夹（ZIP）", "Download its folder (ZIP)"), folder + "/", false, () -> { holder[0].dismiss(); startFolderDownload(projectId, folder); }));
        }
        content.addView(ui.sheetRow(ui.glyph("copy", ui.muted, 20), t("复制路径", "Copy path"), null, false, () -> { holder[0].dismiss(); copy(path); }));
        holder[0] = ui.sheet(MobileFeatures.fileName(path), content, false); holder[0].show();
    }
    /**
     * Same server contract as desktop folder downloads: preflight with folder=1&check=1 (file
     * count / size / name.zip, dependency folders excluded, server limits), then stream the zip.
     */
    private void startFolderDownload(String projectId, String folder) {
        if (api == null || downloadBusy) return;
        ApiClient client = api; downloadBusy = true;
        String label = folder.isEmpty() ? s(project, "name") : MobileFeatures.fileName(folder);
        showNotice(t("正在检查文件夹 ", "Checking folder ") + label + "…", false);
        call(() -> client.getObject("/api/files/download?project_id=" + q(projectId) + "&path=" + q(folder) + "&folder=1&check=1"), info -> {
            downloadBusy = false;
            String name = MobileFeatures.cleanName(s(info, "name").isEmpty() ? label + ".zip" : s(info, "name"));
            int files = info.optInt("files", -1); long bytes = info.optLong("bytes", -1);
            showNotice(name + (files >= 0 ? " · " + files + t(" 个文件", " files") : "") + (bytes >= 0 ? " · " + MobileFeatures.size(bytes) + t("（压缩前）", " (uncompressed)") : ""), false);
            beginSave(new String[]{projectId, folder, "folder", name, "-1"});
        }, error -> { downloadBusy = false; String reason = serverError(error); haptic(false); showNotice(t("无法下载文件夹：", "Cannot download folder: ") + (reason == null ? t("连接中断或文件夹不可用。", "connection lost or folder unavailable.") : reason), true); });
    }
    /** Preflight (check=1) first so missing/protected files fail in the app, then the system save panel. */
    private void startDownload(String projectId, String path) {
        if (api == null || downloadBusy) return;
        ApiClient client = api; downloadBusy = true; showNotice(t("正在检查 ", "Checking ") + MobileFeatures.fileName(path) + "…", false);
        call(() -> client.getObject("/api/files/download?project_id=" + q(projectId) + "&path=" + q(path) + "&check=1"), info -> {
            downloadBusy = false;
            String name = MobileFeatures.cleanName(s(info, "name").isEmpty() ? MobileFeatures.fileName(path) : s(info, "name"));
            beginSave(new String[]{projectId, path, "file", name, String.valueOf(info.optLong("bytes", -1))});
        }, error -> { downloadBusy = false; String reason = serverError(error); haptic(false); showNotice(t("无法下载：", "Cannot download: ") + (reason == null ? t("连接中断或文件不可用。", "connection lost or file unavailable.") : reason), true); });
    }
    /** Removes a leftover "Downloading …" bar for name without showing anything else (no toast). */
    private void clearDownloadNotice(String name) {
        if (notice == null || !notice.getText().toString().startsWith(t("正在下载 ", "Downloading ") + name)) return;
        notice.setText(""); notice.setVisibility(View.GONE); notice.setOnClickListener(null);
    }
    private void beginSave(String[] request) {
        if (TransferService.active()) { showNotice(t("已有一个下载正在进行，完成后再试。", "Another download is in progress; try again when it finishes."), true); return; }
        pendingDownload = request;
        Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType(request[2].equals("folder") ? "application/zip" : "application/octet-stream").putExtra(Intent.EXTRA_TITLE, SecurityRules.safeFilename(request[3]));
        try { startActivityForResult(intent, SAVE_DOWNLOAD); } catch (android.content.ActivityNotFoundException error) { pendingDownload = null; toast(t("没有可用的系统保存面板。", "No document picker available.")); }
    }
    private void finishDownload(Uri destination) {
        String[] request = pendingDownload; pendingDownload = null;
        if (request == null || api == null) return;
        ApiClient client = api; String name = request[3];
        String path = request[2].equals("attachment") ? MobileFeatures.readPath(request[1], request[0], true)
                : "/api/files/download?project_id=" + q(request[0]) + "&path=" + q(request[1]) + (request[2].equals("folder") ? "&folder=1" : "");
        long[] shown = {0};
        boolean[] reported = {false}; // the failure was already reported as a system notification
        // Keep read access so the saved file can still be opened or shared from its result later.
        try { getContentResolver().takePersistableUriPermission(destination, Intent.FLAG_GRANT_READ_URI_PERMISSION); }
        catch (RuntimeException notOffered) { /* opening then works while this grant lasts */ }
        TransferRecords.Record record = new TransferRecords.Record();
        record.id = TransferRecords.newId(); record.uri = destination.toString(); record.name = name; record.origin = client.origin();
        record.project = request[0]; record.source = request[1]; record.kind = request[2]; record.size = request[4];
        showNotice(t("正在下载 ", "Downloading ") + name + "…", false);
        // Background-safe: a foreground service + wake/Wi-Fi locks keep the copy going with the app
        // in the background or the screen off, under a low-importance progress notification. The
        // result is reported once: in the app when it is on screen as the copy ends, else as a
        // system result notification (if allowed). No notification permission is requested here.
        android.content.Context app = getApplicationContext();
        TransferService.begin(app);
        callOn(TransferService.EXECUTOR, () -> {
            try (OutputStream output = app.getContentResolver().openOutputStream(destination, "wt")) {
                if (output == null) throw new java.io.IOException("unwritable");
                record.bytes = client.download(path, output, 2L << 30, (bytes, total) -> {
                    long now = System.currentTimeMillis(); if (now - shown[0] < 400) return; shown[0] = now;
                    TransferService.progress(app, bytes, total);
                    main.post(() -> showNotice(t("正在下载 ", "Downloading ") + name + " · " + MobileFeatures.size(bytes) + (total > 0 ? " / " + MobileFeatures.size(total) : ""), false));
                });
            } catch (java.io.IOException | RuntimeException failure) {
                // Only a confirmed delete may say the incomplete file is gone.
                boolean deleted;
                try { deleted = android.provider.DocumentsContract.deleteDocument(app.getContentResolver(), destination); }
                catch (Exception unconfirmed) { deleted = false; }
                record.saved = false; record.deleted = deleted;
                reported[0] = TransferService.end(app, record);
                throw failure;
            }
            record.saved = true;
            return TransferService.end(app, record);
        }, system -> {
            // One report only: a system result was posted in the background, so the app adds none.
            if (system) { clearDownloadNotice(name); return; }
            haptic(true);
            showNotice(t("已保存到手机：", "Saved to phone: ") + name + " · " + MobileFeatures.size(record.bytes) + t(" · 点按打开或分享", " · Tap to open or share"), false);
            if (notice != null) notice.setOnClickListener(view -> openTransfer(record.id));
        }, error -> {
            if (reported[0]) { clearDownloadNotice(name); return; }
            String reason = serverError(error); haptic(false);
            showNotice(NotificationModel.cleanupText(record.deleted, zh()) + t("：", ": ") + name + (reason == null ? "" : " · " + reason) + t(" · 点按重试", " · Tap to retry"), true);
            if (notice != null) notice.setOnClickListener(view -> openTransfer(record.id));
        });
    }

    // ---------------------------------------------------------------- Chat history search

    private void searchPanel() {
        LinearLayout frame = panelFrame(getString(R.string.nav_search), t("含已归档 · 不含工具日志", "Archived included · no tool logs"), this::closePanel);
        LinearLayout box = ui.row(); box.setBackground(ui.pillBackground(22)); ui.floating(box, 2); box.setPadding(ui.dp(14), 0, ui.dp(8), 0);
        box.addView(ui.glyph("search", ui.dim, 17));
        EditText input = ui.field(t("搜索消息与最终回复", "Search messages and final replies"), 200); input.setTextSize(15); input.setBackground(null); input.setPadding(ui.dp(10), 0, 0, 0);
        input.setImeOptions(EditorInfo.IME_ACTION_SEARCH | EditorInfo.IME_FLAG_NO_EXTRACT_UI); input.setText(searchQuery);
        box.addView(input, new LinearLayout.LayoutParams(0, ui.dp(44), 1));
        LinearLayout.LayoutParams boxParams = new LinearLayout.LayoutParams(-1, ui.dp(44)); boxParams.setMargins(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(4)); frame.addView(box, boxParams);
        if (project != null && !s(project, "id").startsWith("direct_")) {
            CheckBox scoped = new CheckBox(this); scoped.setText(getString(R.string.search_project_only, s(project, "name"))); scoped.setTextColor(ui.muted); scoped.setTextSize(13);
            scoped.setChecked(searchProjectOnly); scoped.setPadding(ui.dp(6), 0, 0, 0);
            scoped.setOnCheckedChangeListener((button, checked) -> { searchProjectOnly = checked; runSearch(false); });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, ui.dp(40)); params.setMargins(ui.dp(16), 0, ui.dp(16), 0); frame.addView(scoped, params);
        } else searchProjectOnly = false;
        searchStatus = ui.text("", 12.5f, ui.dim); searchStatus.setPadding(ui.dp(22), ui.dp(4), ui.dp(22), ui.dp(6)); searchStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        frame.addView(searchStatus);
        ScrollView scroll = new ScrollView(this); LinearLayout holder = ui.column(0); holder.setPadding(ui.dp(12), 0, ui.dp(12), ui.dp(24));
        searchList = ui.column(0); holder.addView(searchList, new LinearLayout.LayoutParams(-1, -2));
        searchMore = ui.button(t("继续搜索较早记录", "Search older history"), NativeUi.Kind.SUBTLE, () -> runSearch(searchBefore > 0 && !searchHits.isEmpty()));
        searchMore.setVisibility(View.GONE); LinearLayout.LayoutParams moreParams = new LinearLayout.LayoutParams(-1, -2); moreParams.setMargins(ui.dp(4), ui.dp(10), ui.dp(4), 0);
        holder.addView(searchMore, moreParams);
        scroll.addView(holder); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        for (JSONObject hit : searchHits) searchList.addView(searchRow(hit));
        input.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) {
                if (text.toString().equals(searchQuery)) return;
                searchQuery = text.toString(); main.removeCallbacks(searchDebounce); searchGeneration++; searchHits.clear(); searchBefore = 0; searchLoading = false;
                if (searchList != null) searchList.removeAllViews(); searchMore.setVisibility(View.GONE); searchStatus.setText("");
                if (!searchQuery.trim().isEmpty()) main.postDelayed(searchDebounce, 350);
            }
            @Override public void afterTextChanged(Editable text) {}
        });
        input.setOnEditorActionListener((view, action, event) -> { main.removeCallbacks(searchDebounce); runSearch(false); hideKeyboard(); return true; });
        if (searchHits.isEmpty() && !searchQuery.trim().isEmpty()) runSearch(false);
        else if (searchHits.isEmpty()) { input.requestFocus(); main.postDelayed(() -> ((InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).showSoftInput(input, 0), 200); }
        else searchStatus.setText(t("找到 " + searchHits.size() + " 条", searchHits.size() + (searchHits.size() == 1 ? " result" : " results")));
        if (!searchHits.isEmpty()) searchMore.setVisibility(searchBefore > 0 && searchHits.size() < 200 ? View.VISIBLE : View.GONE);
    }
    private void runSearch(boolean append) {
        String query = searchQuery.trim();
        if (api == null || query.isEmpty() || !panel.equals("search") || searchStatus == null) return;
        if (query.codePointCount(0, query.length()) > 200) { searchStatus.setText(t("关键词最多 200 个字符", "Use at most 200 characters")); return; }
        if (append && searchLoading) return;
        if (!append) { searchGeneration++; searchHits.clear(); searchBefore = 0; if (searchList != null) searchList.removeAllViews(); }
        int generation = searchGeneration; long before = append ? searchBefore : 0;
        String scope = searchProjectOnly && project != null && !s(project, "id").startsWith("direct_") ? s(project, "id") : "";
        ApiClient client = api; searchLoading = true; searchStatus.setText(t("正在搜索…", "Searching…")); searchMore.setEnabled(false);
        call(() -> client.getObject("/api/history/search?q=" + q(query) + "&before=" + before + (scope.isEmpty() ? "" : "&project_id=" + q(scope))), page -> {
            if (generation != searchGeneration || !panel.equals("search")) return;
            searchLoading = false; searchMore.setEnabled(true);
            JSONArray hits = page.optJSONArray("hits"); long next = page.has("next_before") ? page.optLong("next_before", -1) : -1;
            if (hits == null || next < 0 || (before > 0 && next >= before)) { searchStatus.setText(t("搜索结果格式无效", "Invalid search result")); return; }
            Set<String> known = new HashSet<>(); for (JSONObject hit : searchHits) known.add(s(hit, "task_id"));
            for (int i = 0; i < hits.length(); i++) { JSONObject hit = hits.optJSONObject(i); if (hit == null || s(hit, "task_id").isEmpty() || !known.add(s(hit, "task_id"))) continue; searchHits.add(hit); searchList.addView(searchRow(hit)); }
            searchBefore = next;
            searchMore.setText(t("继续搜索较早记录", "Search older history")); searchMore.setVisibility(next > 0 && searchHits.size() < 200 ? View.VISIBLE : View.GONE);
            int count = searchHits.size();
            searchStatus.setText(count >= 200 ? t("已显示 200 条，请缩小关键词或项目范围。", "200 results shown; narrow your query or project scope.")
                    : count > 0 ? t("找到 " + count + " 条" + (next > 0 ? "，还有较早记录可查" : ""), count + (count == 1 ? " result" : " results") + (next > 0 ? "; older history remains" : ""))
                    : next > 0 ? t("本批未命中，可继续搜索较早记录。", "No match in this batch. Continue into older history.") : t("没有匹配的记录。", "No matching history."));
        }, error -> {
            if (generation != searchGeneration || !panel.equals("search")) return;
            searchLoading = false; searchMore.setEnabled(true); String reason = serverError(error);
            searchStatus.setText(getString(R.string.search_error, reason == null ? t("连接中断", "connection lost") : reason));
            searchMore.setText(t("重试搜索", "Retry search")); searchMore.setVisibility(View.VISIBLE);
        });
    }
    private View searchRow(JSONObject hit) {
        LinearLayout row = ui.column(0); row.setPadding(ui.dp(14), ui.dp(10), ui.dp(14), ui.dp(10));
        String source = s(hit, "source"); String sourceLabel = source.equals("user") ? t("用户消息", "User message") : source.equals("steer") ? t("补充指令", "Follow-up")
                : source.equals("reply") ? t("最终回复", "Final reply") : source.equals("summary") ? t("历史摘要 · 非完整回复", "Legacy summary · not full reply") : "";
        String employee = displayName(s(hit, "employee_id"), s(hit, "employee_name"));
        String title = !s(hit, "conversation_title").isEmpty() ? s(hit, "conversation_title") : !s(hit, "title").isEmpty() ? s(hit, "title") : employee;
        TextView heading = ui.single(title, 15, ui.ink); heading.setTypeface(NativeUi.medium()); row.addView(heading);
        StringBuilder meta = new StringBuilder();
        for (String part : new String[]{s(hit, "project_id").startsWith("direct_") ? t("单聊", "Direct chat") : s(hit, "project_name"), employee, sourceLabel,
                s(hit, "loop_id").isEmpty() ? "" : "Loop", hit.optBoolean("archived") ? t("已归档 · 恢复并打开", "Archived · restore and open") : ""})
            if (!part.isEmpty()) meta.append(meta.length() == 0 ? "" : " · ").append(part);
        TextView detail = ui.single(meta.toString(), 12, ui.dim); detail.setPadding(0, ui.dp(3), 0, ui.dp(4)); row.addView(detail);
        TextView snippet = ui.text(s(hit, "snippet"), 13.5f, ui.muted); snippet.setMaxLines(4); snippet.setEllipsize(TextUtils.TruncateAt.END); row.addView(snippet);
        row.setContentDescription(title + " · " + meta + " · " + s(hit, "snippet"));
        ui.press(row, 0, 16); row.setOnClickListener(view -> { NativeHaptics.tick(view); openHistory(s(hit, "task_id"), s(hit, "project_id"), s(hit, "conversation_id"), source); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(2); row.setLayoutParams(params);
        return row;
    }
    /**
     * Opens the chat that owns a task (search hit or notification) and scrolls to it. Ownership is
     * re-read first; an archived conversation is restored only after explicit confirmation.
     */
    private void openHistory(String taskId, String expectProject, String expectConversation, String source) {
        openHistory(taskId, expectProject, expectConversation, source, null);
    }
    /** shown runs only once the owning chat was verified and opened (e.g. to mark a notification read). */
    private void openHistory(String taskId, String expectProject, String expectConversation, String source, Runnable shown) {
        if (api == null || historyOpening) return;
        ApiClient client = api; int nav = navigation; historyOpening = true;
        call(() -> {
            JSONObject task = client.getObject("/api/tasks/" + q(taskId));
            if (!s(task, "project_id").equals(expectProject) || !s(task, "conversation_id").equals(expectConversation)) throw new IllegalStateException("moved");
            JSONObject owner = client.getObject("/api/history/projects/" + q(s(task, "project_id")));
            JSONObject conv = s(task, "conversation_id").isEmpty() ? null : client.getObject("/api/conversations/" + q(s(task, "conversation_id")) + "?project_id=" + q(s(task, "project_id")));
            return new JSONObject[]{task, owner, conv};
        }, values -> {
            historyOpening = false; if (nav != navigation) return;
            JSONObject task = values[0], owner = values[1], conv = values[2];
            if (conv != null && conv.optBoolean("archived")) {
                confirm(t("恢复已归档的会话？", "Restore archived conversation?"), t("恢复这个已归档的会话并打开？", "Restore this archived conversation and open it?"), () -> {
                    if (api != client) return;
                    call(() -> {
                        client.send("POST", "/api/conversations/" + q(s(conv, "id")), object("project_id", s(conv, "project_id"), "archived", false));
                        return client.getObject("/api/conversations/" + q(s(conv, "id")) + "?project_id=" + q(s(conv, "project_id")));
                    }, restored -> {
                        if (restored.optBoolean("archived")) { showNotice(t("恢复未确认，请刷新核对后重试。", "Restore not confirmed. Refresh before retrying."), true); return; }
                        loadConversations(s(restored, "project_id")); enterHistory(task, owner, restored, source);
                        if (shown != null) shown.run();
                    }, error -> displayError(error, true));
                });
            } else { enterHistory(task, owner, conv, source); if (shown != null) shown.run(); }
        }, error -> {
            historyOpening = false;
            if (error instanceof IllegalStateException) showNotice(t("此对话已移动，请重新搜索。", "This conversation moved. Search again."), true);
            else displayError(error, false);
        });
    }
    private void enterHistory(JSONObject task, JSONObject owner, JSONObject conv, String source) {
        boolean isDirect = s(task, "channel").equals("direct"); String employee = s(task, "assigned_employee_id");
        locateTask = s(task, "id"); locateSource = source;
        locateScope = s(owner, "id") + "|" + (isDirect ? "d:" + employee : "c:" + s(conv, "id"));
        if (isDirect) enterChat(owner, null, true, employee);
        else { expandedProjects.add(s(owner, "id")); enterChat(owner, conv, false, ""); }
    }
    private boolean targetOutsideWindow() {
        return chat != null && chat.paged && !locateTask.isEmpty() && locateScope.equals(scopeKey()) && !chat.window.has(locateTask);
    }
    /** First paint after a history jump: the result's message, or null to keep the default position. */
    private Spot locate(List<ChatState.Message> messages) {
        String target = locateTask, rootId = chat.root(target), key = "";
        boolean reply = locateSource.equals("reply") || locateSource.equals("summary") || locateSource.equals("notification");
        if (reply) for (ChatState.Message message : messages) if (!message.user && message.task.equals(target)) key = message.key;
        if (key.isEmpty()) for (ChatState.Message message : messages) if (message.user && message.steer == null && message.task.equals(rootId)) { key = message.key; break; }
        if (key.isEmpty()) return null;
        Spot spot = new Spot(); spot.key = key; spot.offset = ui.dp(64); return spot;
    }

    // ---------------------------------------------------------------- Notifications (all projects)
    //
    // Unified inbox (GET /api/notifications v1): L2 task results + the complete L1 snapshot, read
    // receipts shared by every device of this workbench, presence leases. Network rounds, receipts
    // and their single-commit persistence run on NotificationStore.EXECUTOR; system delivery is
    // decided on the main thread only after the round was committed. Foreground only, no push.

    /** One committed sync round, handed to the main thread. */
    private static final class InboxRound {
        NotificationModel.State state;
        final List<NotificationModel.Result> fresh = new ArrayList<>();
        final List<NotificationModel.Action> freshActions = new ArrayList<>();
        final List<NotificationModel.View> viewing = new ArrayList<>();
        boolean more, desktopActive, legacy;
    }
    private void scheduleNotifications(long delay) {
        main.removeCallbacks(notificationPoll);
        if (foreground && !destroyed && api != null && !connecting) main.postDelayed(notificationPoll, delay);
    }
    /** Shows this address's cached inbox right after sign-in, before the first round confirms it. */
    private void loadCachedInbox() {
        ApiClient client = api; if (client == null || notificationState != null) return;
        android.content.Context app = getApplicationContext(); String origin = client.origin();
        callOn(NotificationStore.EXECUTOR, () -> {
            NotificationStore store = NotificationStore.get(app);
            String alias = store.alias(origin);
            NotificationModel.State state = alias.isEmpty() ? null : store.load(NotificationStore.serverKey(alias));
            return state == null ? new NotificationModel.State[0] : new NotificationModel.State[]{state};
        }, cached -> {
            if (api != client || notificationState != null || cached.length == 0) return;
            notificationState = cached[0]; notificationSync = "syncing"; updateNotificationBadge();
            if (panel.equals("notifications")) notificationsPanel();
        }, ignored -> { /* the first round reads the server anyway */ });
    }
    private void pollNotifications() {
        if (!foreground || destroyed || api == null || connecting || notificationsLoading) return;
        main.removeCallbacks(notificationPoll);
        ApiClient client = api; boolean legacy = notificationLegacy; android.content.Context app = getApplicationContext();
        notificationsLoading = true;
        if (notificationState == null) notificationSync = "syncing";
        callOn(NotificationStore.EXECUTOR, () -> syncInbox(app, client, legacy), round -> {
            notificationsLoading = false; if (api != client) return;
            notificationFailures = 0;
            acceptInbox(round);
            scheduleNotifications(round.more ? 200 : 5000);
            processNotificationOpen();
            if (!round.legacy) presenceChanged();
        }, error -> {
            notificationsLoading = false; if (api != client) return;
            // A failed round keeps the current list and cursor; nothing is cleared or advanced.
            int status = error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0;
            notificationSync = status == 401 || status == 403 ? "auth" : status == 503 ? "unavailable" : "offline";
            notificationFailures = Math.min(notificationFailures + 1, 4);
            if (notificationOpen != null) {
                notificationOpen = null;
                showNotice(t("暂时无法核实这条通知，请稍后在“通知”中重试。", "Couldn't verify this notification right now. Try again from Notifications."), true);
            }
            if (panel.equals("notifications")) notificationsPanel();
            scheduleNotifications(Math.min(60_000L, 5000L << notificationFailures));
        });
    }
    /**
     * One round on the notification executor: pages are applied and each committed as one record
     * before the next is read. A new address first learns the server identity; when this database
     * is already cached (another address of the same computer), it re-reads with that cursor
     * instead of overwriting the unread history with the probe's empty baseline.
     */
    private static InboxRound syncInbox(android.content.Context app, ApiClient client, boolean legacy) throws Exception {
        NotificationStore store = NotificationStore.get(app);
        String origin = client.origin();
        InboxRound round = new InboxRound();
        if (legacy) return syncLegacy(store, client, origin, round);
        String alias = store.alias(origin);
        NotificationModel.State state = alias.isEmpty() ? null : store.load(NotificationStore.serverKey(alias));
        boolean adopted = false, rebased = false;
        // Gap catch-up spans pages and 200 ms follow-up rounds (the persisted state carries it
        // between rounds): only the first page says gap, yet none of its pages may alert.
        boolean gapCatchUp = state != null && state.catchUp;
        for (int page = 0; page < 8; page++) {
            JSONObject value;
            try { value = client.getObject("/api/notifications" + (state != null && !state.cursor.isEmpty() ? "?cursor=" + q(state.cursor) : "")); }
            catch (ApiClient.Failure failure) {
                // Only a missing route means an older computer; 401/403/503 are not downgrade signals.
                if (page == 0 && failure.status == 404) return syncLegacy(store, client, origin, round);
                if (failure.status == 400 && state != null && !state.cursor.isEmpty() && !rebased) { rebased = true; state.cursor = ""; continue; }
                throw failure;
            }
            NotificationModel.Page parsed = parsePage(value);
            if (state == null || !state.serverId.equals(parsed.serverId)) {
                NotificationModel.State cached = store.load(NotificationStore.serverKey(parsed.serverId));
                if (cached != null && cached.initialized && !adopted) { adopted = true; state = cached; gapCatchUp = cached.catchUp; continue; }
                state = new NotificationModel.State(parsed.serverId);
                gapCatchUp = false; // another server: its own baseline decides
            }
            if (parsed.reset) gapCatchUp = false;
            NotificationModel.Outcome outcome = NotificationModel.apply(state, parsed);
            store.commit(origin, outcome.state); // throws when not persisted: nothing is delivered
            state = outcome.state;
            // Quiet pages are committed (inbox, unread) but never become system notifications.
            if (!gapCatchUp && !outcome.quiet) round.fresh.addAll(outcome.freshResults);
            round.freshActions.addAll(outcome.freshActions);
            gapCatchUp = outcome.state.catchUp;
            round.desktopActive = parsed.desktopActive; round.viewing.clear(); round.viewing.addAll(parsed.viewing);
            round.more = parsed.more;
            if (!parsed.more) break;
        }
        if (state == null || !state.initialized) throw new ApiClient.Failure(0, "Notification identity unavailable");
        round.state = state;
        return round;
    }
    /** An older computer: the result journal only, reads kept on this phone, no system alerts. */
    private static InboxRound syncLegacy(NotificationStore store, ApiClient client, String origin, InboxRound round) throws Exception {
        round.legacy = true;
        NotificationModel.State state = store.load(NotificationStore.legacyKey(origin));
        if (state == null) { state = new NotificationModel.State(""); state.legacy = true; }
        boolean rebased = false;
        for (int page = 0; page < 8; page++) {
            JSONObject value;
            try { value = client.getObject("/api/task-notifications" + (state.cursor.isEmpty() ? "" : "?cursor=" + q(state.cursor))); }
            catch (ApiClient.Failure failure) {
                if (failure.status == 400 && !state.cursor.isEmpty() && !rebased) { rebased = true; state.cursor = ""; continue; }
                throw failure;
            }
            NotificationModel.Page parsed = new NotificationModel.Page();
            parsed.cursor = s(value, "cursor");
            if (!NotificationModel.validCursor(parsed.cursor)) throw new ApiClient.Failure(0, "Invalid notification page");
            parsed.more = value.optBoolean("more"); parsed.reset = value.optBoolean("reset"); parsed.gap = value.optBoolean("gap");
            readResults(value.optJSONArray("items"), parsed);
            NotificationModel.Outcome outcome = NotificationModel.apply(state, parsed);
            outcome.state.legacy = true;
            store.commit(origin, outcome.state);
            state = outcome.state;
            round.more = parsed.more && !parsed.reset;
            if (!round.more) break;
        }
        round.state = state;
        return round;
    }
    private static NotificationModel.Page parsePage(JSONObject value) throws ApiClient.Failure {
        NotificationModel.Page page = new NotificationModel.Page();
        page.serverId = s(value, "server_id"); page.cursor = s(value, "cursor"); page.retainedFrom = s(value, "retained_from");
        JSONArray read = value.optJSONArray("read_ids"), ignored = value.optJSONArray("ignored_ids"), pending = value.optJSONArray("pending");
        if (value.optInt("version") != 1 || !NotificationModel.validServer(page.serverId) || !NotificationModel.validCursor(page.cursor)
                || value.optJSONArray("items") == null || read == null || ignored == null || pending == null)
            throw new ApiClient.Failure(0, "Invalid notification page");
        page.more = value.optBoolean("more"); page.reset = value.optBoolean("reset"); page.gap = value.optBoolean("gap");
        readResults(value.optJSONArray("items"), page);
        page.readIds = new ArrayList<>(); page.ignoredIds = new ArrayList<>(); page.pending = new ArrayList<>();
        for (int i = 0; i < read.length(); i++) page.readIds.add(read.optString(i));
        for (int i = 0; i < ignored.length(); i++) page.ignoredIds.add(ignored.optString(i));
        for (int i = 0; i < pending.length(); i++) {
            JSONObject item = pending.optJSONObject(i); if (item == null) continue;
            page.pending.add(new NotificationModel.Action(s(item, "id"), s(item, "kind"), s(item, "source_id"), s(item, "task_id"), s(item, "run_id"),
                    s(item, "project_id"), s(item, "conversation_id"), s(item, "employee_id"), s(item, "loop_id"), item.optBoolean("read")));
        }
        JSONObject presence = value.optJSONObject("presence");
        JSONArray viewing = presence == null ? null : presence.optJSONArray("viewing");
        page.desktopActive = presence != null && presence.optBoolean("desktop_active");
        if (viewing != null) for (int i = 0; i < viewing.length(); i++) {
            JSONObject view = viewing.optJSONObject(i);
            if (view != null) page.viewing.add(new NotificationModel.View(s(view, "project_id"), s(view, "conversation_id"), s(view, "employee_id")));
        }
        return page;
    }
    private static void readResults(JSONArray items, NotificationModel.Page page) throws ApiClient.Failure {
        if (items == null) throw new ApiClient.Failure(0, "Invalid notification page");
        for (int i = 0; i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i); if (item == null) continue;
            page.items.add(new NotificationModel.Result(s(item, "id"), s(item, "status"), s(item, "created_at"), s(item, "task_id"),
                    s(item, "project_id"), s(item, "conversation_id"), s(item, "employee_id"), 0));
        }
    }
    /** Applies a committed round: state, then system delivery, then withdrawal of what is no longer unread. */
    private void acceptInbox(InboxRound round) {
        notificationState = round.state; notificationLegacy = round.legacy;
        notificationSync = round.legacy ? "legacy" : "ok";
        if (round.legacy) AppNotifications.cancelAllTasks(this);
        else { deliverNotifications(round); AppNotifications.reconcile(this, round.state.serverId, stillUnread(round.state)); }
        updateNotificationBadge();
        String signature = round.state.signature() + "|" + notificationSync;
        if (panel.equals("notifications") && !signature.equals(notificationSignature)) notificationsPanel();
    }
    /** A receipt the server acknowledged (already committed on the executor). */
    private void acceptLocal(NotificationModel.State next) {
        notificationState = next;
        if (!next.legacy) AppNotifications.reconcile(this, next.serverId, stillUnread(next));
        updateNotificationBadge();
        if (panel.equals("notifications")) notificationsPanel();
    }
    private static Set<String> stillUnread(NotificationModel.State state) {
        Set<String> out = new HashSet<>();
        for (NotificationModel.Result item : state.items) if (state.isUnread(item.id)) out.add(item.id);
        for (NotificationModel.Action item : state.pending) if (!item.read) out.add(item.id);
        return out;
    }
    /**
     * New, unread items of a committed round become system notifications when the category is on,
     * Android allows it and no device is showing that chat. A desktop in active use quiets task
     * results on the phone (if chosen), never a new L1. Suppressed is not read, and is never replayed.
     */
    private void deliverNotifications(InboxRound round) {
        NotificationModel.Prefs prefs = AppNotifications.settings(this);
        if (!prefs.system || round.fresh.isEmpty() && round.freshActions.isEmpty()) return;
        List<NotificationModel.View> views = new ArrayList<>(round.viewing);
        NotificationModel.View local = currentView(); if (local != null) views.add(local);
        NotificationModel.State state = round.state; int posted = 0;
        for (NotificationModel.Action item : round.freshActions) {
            if (posted >= NotificationModel.DELIVER_LIMIT || !state.isUnread(item.id)) continue;
            boolean viewed = NotificationModel.viewed(item.projectId, item.conversationId, item.employeeId, views);
            if (NotificationModel.deliverable(item.kind, prefs, round.desktopActive, viewed)
                    && AppNotifications.postTask(this, state.serverId, item.id, item.kind, item.loopId, item.projectId, item.conversationId, item.employeeId, 0)) posted++;
        }
        for (NotificationModel.Result item : NotificationModel.newestForDelivery(round.fresh)) {
            if (!state.isUnread(item.id)) continue;
            boolean viewed = NotificationModel.viewed(item.projectId, item.conversationId, item.employeeId, views);
            if (!NotificationModel.deliverable(item.status, prefs, round.desktopActive, viewed)) continue;
            long when = 0;
            try { when = OffsetDateTime.parse(item.createdAt).toInstant().toEpochMilli(); } catch (RuntimeException unparsed) { /* now */ }
            AppNotifications.postTask(this, state.serverId, item.id, item.status, "", item.projectId, item.conversationId, item.employeeId, when);
        }
    }
    /** The chat this phone shows in the foreground; inbox, settings and other panels are not "viewing". */
    private NotificationModel.View currentView() {
        if (!foreground || !inChat || !panel.isEmpty() || project == null) return null;
        String projectId = s(project, "id");
        if (projectId.isEmpty() || !NotificationModel.ref(projectId)) return null;
        if (conversation != null && !direct) { String id = s(conversation, "id"); return NotificationModel.ref(id) ? new NotificationModel.View(projectId, id, "") : null; }
        return NotificationModel.ref(botId) ? new NotificationModel.View(projectId, "", botId) : null;
    }

    // Presence lease: which chat this phone shows, renewed every 10 s while in the foreground and
    // dropped on pause; the server forgets it after 30 s anyway. One request at a time per instance.
    private static final ExecutorService PRESENCE = Executors.newSingleThreadExecutor();
    private String presenceSignature() {
        NotificationModel.View view = currentView();
        return foreground + "|" + (view == null ? "" : view.projectId + "/" + view.conversationId + "/" + view.employeeId);
    }
    private void presenceChanged() { if (!presenceSignature().equals(presenceSent)) sendPresence(); }
    private void sendPresence() {
        main.removeCallbacks(presenceBeat);
        NotificationModel.State state = notificationState; ApiClient client = api;
        if (client == null || !foreground || state == null || state.legacy || !NotificationModel.validServer(state.serverId)) return;
        if (presenceBusy) { presenceAgain = true; return; }
        NotificationModel.View view = currentView();
        JSONObject body = object("server_id", state.serverId, "client_id", presenceClient, "foreground", true,
                "recent_input", android.os.SystemClock.uptimeMillis() - lastInput < 120_000,
                "project_id", view == null ? "" : view.projectId, "conversation_id", view == null ? "" : view.conversationId,
                "employee_id", view == null ? "" : view.employeeId);
        presenceBusy = true; presenceSent = presenceSignature();
        Runnable next = () -> {
            presenceBusy = false;
            if (presenceAgain) { presenceAgain = false; sendPresence(); }
            else if (foreground && api == client) main.postDelayed(presenceBeat, 10_000);
        };
        callOn(PRESENCE, () -> client.send("POST", "/api/notifications/presence", body), ok -> next.run(), error -> {
            presenceSent = "";
            if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 409) scheduleNotifications(0); // another database: re-identify
            next.run();
        });
    }
    /** Leaving the foreground deletes this instance's lease right away (best effort). */
    private void presenceBackground() {
        main.removeCallbacks(presenceBeat); presenceAgain = false; presenceSent = "";
        NotificationModel.State state = notificationState; ApiClient client = api;
        if (client == null || state == null || state.legacy || !NotificationModel.validServer(state.serverId)) return;
        JSONObject body = object("server_id", state.serverId, "client_id", presenceClient, "foreground", false, "recent_input", false,
                "project_id", "", "conversation_id", "", "employee_id", "");
        PRESENCE.execute(() -> { try { client.send("POST", "/api/notifications/presence", body); } catch (Exception ignored) { /* expires in 30 s */ } });
    }

    // Receipts: written to the server first, then committed locally; a failure changes nothing.
    private interface Receipt { NotificationModel.State apply(NotificationModel.State latest); }
    private void receipt(JSONObject body, Receipt local, Runnable after) {
        NotificationModel.State state = notificationState; ApiClient client = api;
        if (state == null || client == null) { if (after != null) after.run(); return; }
        android.content.Context app = getApplicationContext(); String origin = client.origin();
        boolean legacy = state.legacy; String key = legacy ? NotificationStore.legacyKey(origin) : NotificationStore.serverKey(state.serverId);
        callOn(NotificationStore.EXECUTOR, () -> {
            if (!legacy) client.send("POST", "/api/notifications/receipt", body);
            NotificationStore store = NotificationStore.get(app);
            NotificationModel.State latest = store.load(key);
            if (latest == null) return new NotificationModel.State[0];
            NotificationModel.State next = local.apply(latest);
            store.commit(origin, next);
            return new NotificationModel.State[]{next};
        }, next -> {
            if (after != null) after.run();
            if (api == client && next.length > 0) acceptLocal(next[0]);
        }, error -> {
            if (after != null) after.run();
            if (api != client) return;
            int status = error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0;
            // 409/410: refresh first; an old "mark all read" is never resent with a newer cut.
            showNotice(status == 409 || status == 410 ? t("通知已在别处变化，已刷新，请核对后再操作。", "Notifications changed elsewhere and were refreshed. Check them, then try again.")
                    : t("已读状态未能同步到电脑，请稍后重试。", "The read state did not reach the computer. Try again shortly."), true);
            scheduleNotifications(0);
        });
    }
    private void markNotificationRead(String id) {
        NotificationModel.State state = notificationState;
        if (state == null || !state.isUnread(id)) return;
        receipt(object("server_id", state.serverId, "id", id, "state", "read"), latest -> NotificationModel.markRead(latest, id), null);
    }
    private void ignoreNotification(String id) {
        NotificationModel.State state = notificationState;
        if (state == null || state.result(id) == null) return;
        receipt(object("server_id", state.serverId, "id", id, "state", "ignored"), latest -> NotificationModel.ignore(latest, id), null);
    }
    /** Results up to the cursor on screen and the L1 listed on screen — never newer ones. */
    private void markAllNotificationsRead() {
        NotificationModel.State state = notificationState;
        if (state == null || state.unreadCount() == 0 || !pendingActions.add("notifications-read")) return;
        String through = state.cursor; List<String> actions = NotificationModel.unreadActionIds(state);
        JSONObject body = object("server_id", state.serverId, "through_cursor", through, "state", "read");
        if (!actions.isEmpty()) try { body.put("action_ids", new JSONArray(actions)); } catch (org.json.JSONException impossible) { throw new IllegalStateException(impossible); }
        receipt(body, latest -> NotificationModel.markAllRead(latest, through, actions), () -> pendingActions.remove("notifications-read"));
    }

    // Opening: re-read first (one round), then route; marked read only after the chat opened.
    private void openNotification(String server, String id) {
        notificationOpen = new String[]{server, id};
        if (api == null || connecting) return; // continues after the first round of the next session
        if (!notificationsLoading) pollNotifications();
    }
    private void processNotificationOpen() {
        String[] open = notificationOpen; NotificationModel.State state = notificationState;
        if (open == null || state == null) return;
        notificationOpen = null;
        if (!open[0].equals(state.serverId)) { showNotice(t("这条通知来自另一个工作台，当前连接无法打开。", "This notification belongs to another workbench connection."), true); return; }
        NotificationModel.Action action = state.action(open[1]);
        if (action != null) { openAction(action); return; }
        if (NotificationModel.isActionId(open[1])) {
            if (!state.legacy) AppNotifications.cancelTask(this, state.serverId, open[1]);
            showNotice(t("此项已处理或已过期。", "This item was already handled or has expired."), false); return;
        }
        NotificationModel.Result result = state.result(open[1]);
        if (result == null || state.ignored.contains(result.id)) { showNotice(t("这条通知已不在电脑的保留范围内。", "This notification is no longer kept on the computer."), true); return; }
        openHistory(result.taskId, result.projectId, result.conversationId, "notification", () -> markNotificationRead(result.id));
    }
    private void openAction(NotificationModel.Action action) {
        if (action.kind.equals("loop_waiting")) { showPanel("loops"); markNotificationRead(action.id); return; }
        if (action.taskId.isEmpty() || action.projectId.isEmpty()) {
            // A credential prompt that belongs to no conversation: never invent one.
            showNotice(t("需要凭据：请在电脑上处理这次 SSH / sudo 凭据请求（局域网明文连接不能提交凭据）。",
                    "Credentials needed: handle this SSH / sudo request on the computer (a cleartext LAN connection cannot submit credentials)."), true);
            return;
        }
        openHistory(action.taskId, action.projectId, action.conversationId, "notification", () -> markNotificationRead(action.id));
    }
    private void receiveNotificationIntent(Intent intent) {
        if (intent == null || intent.getAction() == null || (intent.getFlags() & Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0) return;
        if (AppNotifications.OPEN_TASK.equals(intent.getAction())) {
            String server = intent.getStringExtra(AppNotifications.EXTRA_SERVER), id = intent.getStringExtra(AppNotifications.EXTRA_ID);
            setIntent(new Intent(this, MainActivity.class));
            if (NotificationModel.validServer(server) && id != null && (NotificationModel.validCursor(id) || NotificationModel.validActionId(id))) openNotification(server, id);
        } else if (AppNotifications.OPEN_TRANSFER.equals(intent.getAction())) {
            String id = intent.getStringExtra(AppNotifications.EXTRA_TRANSFER);
            setIntent(new Intent(this, MainActivity.class));
            if (id != null && id.matches("^[a-f0-9]{16}$")) openTransfer(id);
        }
    }

    private void updateNotificationBadge() {
        if (notificationBadge == null) return;
        int unread = notificationState == null ? 0 : notificationState.unreadCount();
        notificationBadge.setText(unread > 99 ? "99+" : String.valueOf(unread)); notificationBadge.setVisibility(unread > 0 ? View.VISIBLE : View.GONE);
        if (notificationNav != null) notificationNav.setContentDescription(getString(R.string.nav_notifications) + (unread > 0 ? t("，" + unread + " 条未读", ", " + unread + " unread") : ""));
    }
    private String notificationSubtitle() {
        String base = t("全部项目 · 前台时同步", "All projects · while open");
        switch (notificationSync) {
            case "syncing": return base + t(" · 同步中…", " · Syncing…");
            case "offline": return t("离线 · 稍后自动重试", "Offline · retrying shortly");
            case "auth": return t("需要重新连接", "Reconnect required");
            case "unavailable": return t("电脑暂时无法读取 · 稍后重试", "Computer busy · retrying shortly");
            case "legacy": return t("旧版电脑端 · 仅本机已读", "Older computer · read on this phone only");
            default: return notificationState != null && notificationState.gap ? base + t(" · 有缺口", " · Gap") : base;
        }
    }
    /** Real names are fine inside the unlocked app (system text uses hashed codes only). */
    private String notificationPlace(String projectId, String conversationId, String employeeId) {
        if (projectId.isEmpty()) return employeeId.isEmpty() ? t("电脑", "Computer") : name(employeeId);
        JSONObject owner = find(projects, projectId);
        String place = projectId.startsWith("direct_") ? t("单聊", "Direct chat") + (employeeId.isEmpty() ? "" : " · " + name(employeeId)) : owner == null ? projectId : s(owner, "name");
        JSONObject conv = find(projectConversations.getOrDefault(projectId, new JSONArray()), conversationId);
        if (conv != null && !s(conv, "title").isEmpty()) place += " · " + s(conv, "title");
        return place;
    }
    private void notificationsPanel() {
        NotificationModel.State state = notificationState;
        notificationSignature = (state == null ? "" : state.signature()) + "|" + notificationSync;
        ImageView clear = ui.circleButton("check", t("全部标为已读", "Mark all read"), this::markAllNotificationsRead);
        LinearLayout frame = panelFrame(getString(R.string.nav_notifications), notificationSubtitle(), this::closePanel, clear);
        ScrollView scroll = new ScrollView(this); LinearLayout body = ui.column(0); body.setPadding(ui.dp(12), ui.dp(4), ui.dp(12), ui.dp(24));
        scroll.addView(body); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        if (!AppNotifications.systemAllowed(this)) {
            LinearLayout off = ui.sheetRow(ui.glyph("warning", ui.amber, 18), t("系统通知已关闭 · 去开启", "System notifications off · Turn on"),
                    t("收件箱和未读数照常同步", "The inbox and unread counts still sync"), false, () -> showPanel("settings-notifications"));
            body.addView(off);
        }
        if (state != null && state.gap) addNote(body, t("部分较早的通知已超出电脑端保留范围，缺口中的条目不会补发提醒。", "Some older notifications are beyond the computer's retention window; nothing in the gap is re-alerted."), ui.amber);
        if (state != null && state.legacy) addNote(body, t("电脑端 BotsTeam 版本较旧：这里只显示任务结果，已读只保存在这台手机，也不会弹系统通知。", "The computer runs an older BotsTeam: task results only, read state stays on this phone and no system alerts."), ui.amber);
        if (state == null) {
            addNote(body, notificationSync.equals("syncing") || notificationSync.isEmpty() ? t("正在同步通知…", "Syncing notifications…")
                    : t("暂时无法读取通知，会自动重试。", "Notifications are unavailable for now; retrying automatically."), ui.muted);
            return;
        }
        if (!state.pending.isEmpty()) {
            int unread = state.unreadActions();
            body.addView(ui.sectionTitle(t("需要你处理 · " + state.pending.size(), "Needs you · " + state.pending.size()) + (unread > 0 ? t("（" + unread + " 未读）", " (" + unread + " unread)") : "")));
            for (NotificationModel.Action item : state.pending) body.addView(actionRow(state, item));
        }
        List<NotificationModel.Result> visible = state.visible();
        if (!state.pending.isEmpty() || !visible.isEmpty()) body.addView(ui.sectionTitle(t("任务结果", "Task results")));
        if (visible.isEmpty()) {
            TextView none = ui.text(t("暂无任务结果。根任务完成、失败或中断后会出现在这里；用户主动停止和子任务不提醒。手机端不提供 App 退出后的推送。",
                    "No task results yet. Completed, failed or interrupted root tasks appear here; user stops and member tasks are skipped. No push while the app is closed."), 14, ui.muted);
            none.setLineSpacing(0, 1.4f); none.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(12)); body.addView(none); return;
        }
        int shown = Math.min(visible.size(), notificationShown);
        for (int i = 0; i < shown; i++) body.addView(resultRow(state, visible.get(i)));
        if (visible.size() > shown) {
            TextView more = ui.button(t("显示更早的通知（还有 " + (visible.size() - shown) + " 条）", "Show older (" + (visible.size() - shown) + " more)"), NativeUi.Kind.SUBTLE,
                    () -> { notificationShown += NotificationModel.SHOWN; notificationsPanel(); });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(8); body.addView(more, params);
        }
    }
    private void addNote(LinearLayout body, String text, int color) {
        TextView note = ui.text(text, 12.5f, color); note.setLineSpacing(0, 1.3f); note.setPadding(ui.dp(12), ui.dp(4), ui.dp(12), ui.dp(8)); body.addView(note);
    }
    private View actionRow(NotificationModel.State state, NotificationModel.Action item) {
        String title = NotificationModel.label(item.kind, item.loopId, zh()) + " · " + notificationPlace(item.projectId, item.conversationId, item.employeeId);
        String detail = (item.read ? t("已读 · 仍待处理", "Read · still pending") : t("待处理", "Pending")) + (item.loopId.isEmpty() ? "" : " · Loop");
        View row = inboxRow(item.read ? ui.amber : ui.rose, title, detail, !item.read, () -> openNotification(state.serverId, item.id));
        if (!item.read) row.setOnLongClickListener(view -> {
            confirm(t("标为已读？", "Mark as read?"), t("已读不代表已处理：它仍会留在“需要你处理”，直到在电脑或这台手机上处理。", "Read is not handled: it stays under Needs you until it is handled on the computer or this phone."),
                    () -> markNotificationRead(item.id));
            return true;
        });
        return row;
    }
    private View resultRow(NotificationModel.State state, NotificationModel.Result item) {
        boolean unread = state.isUnread(item.id);
        String title = NotificationModel.label(item.status, "", zh()) + " · " + notificationPlace(item.projectId, item.conversationId, item.employeeId);
        int color = item.status.equals("failed") ? ui.rose : item.status.equals("interrupted") ? ui.amber : ui.emerald;
        View row = inboxRow(color, title, clock(item.createdAt), unread, () -> openNotification(state.serverId, item.id));
        row.setOnLongClickListener(view -> {
            List<String> labels = new ArrayList<>(); List<Runnable> actions = new ArrayList<>();
            if (unread) { labels.add(t("标为已读", "Mark as read")); actions.add(() -> markNotificationRead(item.id)); }
            labels.add(state.legacy ? t("从这台手机的列表移除", "Remove from this phone's list") : t("从收件箱移除（所有设备）", "Remove from inbox (all devices)"));
            actions.add(() -> ignoreNotification(item.id));
            new AlertDialog.Builder(this).setItems(labels.toArray(new String[0]), (dialog, which) -> actions.get(which).run()).show();
            return true;
        });
        return row;
    }
    private View inboxRow(int color, String title, String detail, boolean unread, Runnable open) {
        LinearLayout row = ui.row(); row.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); row.setMinimumHeight(ui.dp(56));
        row.addView(ui.dot(color, 8, false), new LinearLayout.LayoutParams(ui.dp(8), ui.dp(8)));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, ui.dp(8), 0);
        TextView heading = ui.single(title, 14.5f, ui.ink); if (unread) heading.setTypeface(NativeUi.medium()); labels.addView(heading);
        TextView sub = ui.single(detail, 12, ui.dim); sub.setPadding(0, ui.dp(2), 0, 0); labels.addView(sub);
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (unread) row.addView(ui.dot(ui.accent, 7, false), new LinearLayout.LayoutParams(ui.dp(7), ui.dp(7)));
        row.setContentDescription(title + " · " + detail + (unread ? t("，未读", ", unread") : ""));
        ui.press(row, 0, 16);
        row.setOnClickListener(view -> { NativeHaptics.tick(view); open.run(); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(2); row.setLayoutParams(params);
        return row;
    }

    // ---------------------------------------------------------------- Notification permission + settings

    private static final int ASK_NOTIFICATIONS = 54;
    /**
     * Android 13+: asked once, on the main screen once it is resumed and focused (even before
     * pairing). The "asked" flag is committed first, so rotation, denial, restarts or a later
     * revocation never bring the dialog back; Settings → Notifications offers the way back.
     */
    private void maybeAskNotifications() {
        if (Build.VERSION.SDK_INT < 33 || destroyed || !foreground || !hasWindowFocus()) return;
        if (AppNotifications.runtimeGranted(this) || AppNotifications.asked(this)) return;
        requestNotificationPermission();
    }
    private void requestNotificationPermission() {
        if (Build.VERSION.SDK_INT < 33 || !AppNotifications.markAsked(this)) return;
        try { requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS}, ASK_NOTIFICATIONS); }
        catch (RuntimeException unavailable) { /* Settings → Notifications still links to system settings */ }
    }
    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if (focused) maybeAskNotifications();
    }
    @Override public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        if (code == ASK_NOTIFICATIONS && (panel.equals("settings-notifications") || panel.equals("notifications"))) renderPanel();
    }
    @Override public void onUserInteraction() { super.onUserInteraction(); lastInput = android.os.SystemClock.uptimeMillis(); }
    private void notificationSettingsPanel() {
        LinearLayout body = settingsBody(panelFrame(t("通知", "Notifications"), t("仅此手机", "This phone only"), () -> showPanel("settings")));
        NotificationSettings.render(ui, body, zh(), () -> AppNotifications.openSystemSettings(this), this::requestNotificationPermission, () -> {
            if (!panel.equals("settings-notifications")) return;
            int scroll = settingsScroll == null ? 0 : settingsScroll.getScrollY();
            renderPanel();
            if (settingsScroll != null) { ScrollView current = settingsScroll; current.post(() -> current.scrollTo(0, scroll)); }
        });
    }

    // ---------------------------------------------------------------- Downloaded files (this phone only)

    /** From a result notification or the in-app notice: open/share a saved file, or offer a confirmed retry. */
    private void openTransfer(String id) {
        TransferService.clearResult(this);
        TransferRecords.Record record = TransferRecords.load(this, id);
        if (record == null) { toast(t("这条下载记录已不在本机，请到当时选择的保存位置查找文件。", "This download is no longer recorded here. Look in the location you chose.")); return; }
        if (record.saved) { transferSheet(record); return; }
        new AlertDialog.Builder(this).setTitle(NotificationModel.downloadFailedLabel(zh()) + " · " + record.name)
                .setMessage(NotificationModel.cleanupText(record.deleted, zh()) + t("。\n\n重试会重新检查连接和文件，并请你重新选择保存位置。", ".\n\nRetrying checks the connection and the file again and asks for a save location."))
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("重试", "Retry"), (dialog, which) -> retryTransfer(record)).show();
    }
    private void retryTransfer(TransferRecords.Record record) {
        if (api == null || connecting) { transferRetry = record.id; toast(t("连接电脑后继续重试。", "Retrying once the computer is connected.")); return; }
        transferRetry = null;
        if (!api.origin().equals(record.origin)) { showNotice(t("这次下载来自另一个工作台连接，无法在当前连接重试。", "This download came from another workbench connection and cannot be retried here."), true); return; }
        switch (record.kind) {
            case "file": startDownload(record.project, record.source); break;
            case "folder": startFolderDownload(record.project, record.source); break;
            case "attachment": beginSave(record.request()); break;
            default: showNotice(t("无法重试这次下载。", "This download cannot be retried."), true);
        }
    }
    private void transferSheet(TransferRecords.Record record) {
        Uri uri = Uri.parse(record.uri);
        boolean readable;
        try (android.os.ParcelFileDescriptor file = getContentResolver().openFileDescriptor(uri, "r")) { readable = file != null; }
        catch (Exception gone) { readable = false; }
        if (!readable) { toast(t("无法再访问这个文件（可能已移动、删除或权限已失效），请到当时选择的保存位置查找。", "The file can no longer be opened (moved, deleted or access expired). Look in the location you chose.")); return; }
        String type = getContentResolver().getType(uri);
        if (type == null || type.isEmpty()) {
            int dot = record.name.lastIndexOf('.');
            type = dot < 0 ? null : android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(record.name.substring(dot + 1).toLowerCase(Locale.ROOT));
            if (type == null) type = "application/octet-stream";
        }
        String mime = type;
        LinearLayout content = ui.column(0); Dialog[] holder = new Dialog[1];
        content.addView(ui.sheetRow(ui.glyph("file", ui.muted, 20), t("打开", "Open"), null, false, () -> {
            holder[0].dismiss();
            Intent view = new Intent(Intent.ACTION_VIEW).setDataAndType(uri, mime).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            launchFileIntent(Intent.createChooser(view, t("打开方式", "Open with")));
        }));
        content.addView(ui.sheetRow(ui.glyph("arrow_up", ui.muted, 20), t("分享", "Share"), null, false, () -> {
            holder[0].dismiss();
            Intent share = new Intent(Intent.ACTION_SEND).setType(mime).putExtra(Intent.EXTRA_STREAM, uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            share.setClipData(ClipData.newRawUri("", uri));
            launchFileIntent(Intent.createChooser(share, t("分享", "Share")));
        }));
        holder[0] = ui.sheet(record.name + " · " + MobileFeatures.size(record.bytes), content, false); holder[0].show();
    }
    private void launchFileIntent(Intent intent) {
        try { startActivity(intent); }
        catch (RuntimeException unavailable) { toast(t("没有可处理此文件的应用，请到当时选择的保存位置查找。", "No app can handle this file. Look in the location you chose.")); }
    }
    /** "/" at the start of the draft lists /compact and this Bot's skills; tapping inserts the command. */
    private void updateSlash() {
        if (slashStrip == null || composer == null) return;
        String text = composer.getText().toString();
        boolean show = text.startsWith("/") && !text.matches("(?s).*\\s.*") && text.length() <= 64 && !readOnlyChat();
        View holder = (View) slashStrip.getParent();
        if (!show) { slashStrip.removeAllViews(); holder.setVisibility(View.GONE); return; }
        String key = s(project, "id") + ":" + modelEmployee();
        if (!key.equals(skillKey)) { skillKey = key; skillList = null; skillsLoading = false; }
        if (skillList == null && !skillsLoading && api != null && project != null) {
            ApiClient client = api; skillsLoading = true; String wanted = key;
            call(() -> client.getArray("/api/skills?project_id=" + q(s(project, "id")) + "&employee_id=" + q(modelEmployee())), list -> {
                if (!wanted.equals(skillKey)) return; skillsLoading = false; skillList = list; updateSlash();
            }, ignored -> { if (wanted.equals(skillKey)) { skillsLoading = false; skillList = new JSONArray(); } });
        }
        String prefix = text.substring(1).toLowerCase(Locale.ROOT);
        slashStrip.removeAllViews(); int shown = 0;
        List<String[]> options = new ArrayList<>();
        options.add(new String[]{"compact", nativeCompact() ? t("压缩主会话上下文 · Antigravity 原生压缩", "Compact main-chat context · Antigravity native") : t("压缩主会话上下文", "Compact main-chat context")});
        options.add(new String[]{prefix.startsWith("g") ? "goal" : "persistent", t("持续执行到目标完成 · 最多 12 轮", "Persist until done · up to 12 rounds")});
        if (skillList != null) for (int i = 0; i < skillList.length(); i++) {
            JSONObject skill = skillList.optJSONObject(i); String name = s(skill, "name");
            if (!name.isEmpty() && !name.equals("compact") && TaskCommands.persistentGoal("/" + name) == null && skill.optBoolean("active", true)) options.add(new String[]{name, s(skill, "description")});
        }
        for (String[] option : options) {
            if (!option[0].toLowerCase(Locale.ROOT).startsWith(prefix) || shown >= 7) continue; shown++;
            TextView chip = ui.chip("/" + option[0], null, () -> { if (composer == null) return; composer.setText("/" + option[0] + " "); composer.setSelection(composer.length()); });
            chip.setTextColor(ui.ink); chip.setBackground(ui.pillBackground(16)); ui.floating(chip, 1);
            chip.setContentDescription("/" + option[0] + (option[1].isEmpty() ? "" : " · " + option[1]));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(32)); params.setMargins(ui.dp(2), ui.dp(2), ui.dp(6), ui.dp(2)); slashStrip.addView(chip, params);
        }
        holder.setVisibility(shown > 0 ? View.VISIBLE : View.GONE);
    }
    private void openSearch(String query) {
        String wanted = query == null ? "" : query.trim();
        if (!wanted.isEmpty() && !wanted.equals(searchQuery)) { searchQuery = wanted; searchHits.clear(); searchBefore = 0; }
        showPanel("search");
    }

    // ================================================================ Loops & workflows
    // Phone views of the desktop Loop and workflow panels. Go is the only scheduler: the phone never
    // creates tasks or conversations for a plan. It reads status and sends single stop/resume
    // commands carrying the displayed revision; an uncertain answer is never resent, only re-read.
    // Creating plans and editing workflows stay on the computer (or ask a Bot in a project chat).

    private JSONArray loopJobs, workflowRows;
    private LinearLayout loopsBody, workflowsBody;
    private boolean loopsLoading, loopsFailed, loopBusy, workflowsLoading, workflowsFailed;
    private String loopNote = "", loopsStamp = "", workflowsStamp = "";
    private boolean loopNoteError;
    private int loopSeq, workflowSeq;
    private final Runnable loopPoll = () -> { if (panel.equals("loops") && foreground) loadLoops(); };

    private void forgetLoopPanels() {
        main.removeCallbacks(loopPoll); loopSeq++; workflowSeq++; loopsBody = null; workflowsBody = null;
        loopsLoading = workflowsLoading = loopBusy = false; loopsStamp = workflowsStamp = ""; loopNote = "";
    }
    private void loopsPanel() {
        LinearLayout frame = panelFrame(getString(R.string.nav_loops), t("全部项目 · 打开时自动刷新", "All projects · refreshes while open"), this::closePanel);
        ScrollView scroll = new ScrollView(this); loopsBody = ui.column(0); loopsBody.setPadding(ui.dp(12), ui.dp(4), ui.dp(12), ui.dp(24));
        scroll.addView(loopsBody); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        loopsStamp = ""; fillLoops(); loadLoops();
        ApiClient client = api; int nav = navigation, version = rosterVersion;
        if (client != null) read(() -> client.getArray("/api/employees"), rows -> {
            if (api == client && nav == navigation && panel.equals("loops") && version == rosterVersion) { bots = rows; rosterVersion++; if (drawerTab != 1) refreshDrawer(); fillLoops(); }
        });
    }
    private void loadLoops() {
        if (api == null || !panel.equals("loops")) return;
        ApiClient client = api; int seq = ++loopSeq; loopsLoading = true; main.removeCallbacks(loopPoll); fillLoops();
        call(() -> client.getArray("/api/loops"), list -> {
            if (seq != loopSeq || !panel.equals("loops")) return;
            loopsLoading = false; loopsFailed = false; loopJobs = list; fillLoops();
            if (foreground) main.postDelayed(loopPoll, 5000);
        }, error -> {
            if (seq != loopSeq || !panel.equals("loops")) return;
            // Keep the last confirmed list; say it may be stale instead of blanking it.
            loopsLoading = false; loopsFailed = true; fillLoops();
            if (foreground) main.postDelayed(loopPoll, 10000);
        });
    }
    private void fillLoops() {
        if (loopsBody == null) return;
        String stamp = (loopJobs == null ? "-" : loopJobs.toString()) + "|" + loopsLoading + loopsFailed + loopBusy + loopNote + zh() + projects.length() + ":" + rosterVersion + ":" + (System.currentTimeMillis() / 60000);
        if (stamp.equals(loopsStamp)) return;
        loopsStamp = stamp; loopsBody.removeAllViews();
        TextView hint = ui.text(t("Loop 只在电脑上的 App 运行时执行。这里可以查看、停止和恢复；新建请在电脑端，或在项目会话里让 Bot 设置。",
                "Loops run only while the App is running on the computer. View, stop and resume them here; create them on the computer or ask a Bot in a project chat."), 12.5f, ui.dim);
        hint.setLineSpacing(0, 1.3f); hint.setPadding(ui.dp(8), ui.dp(4), ui.dp(8), ui.dp(10)); loopsBody.addView(hint);
        if (!loopNote.isEmpty()) { TextView note = ui.text(loopNote, 13, loopNoteError ? ui.rose : ui.emerald); note.setPadding(ui.dp(8), 0, ui.dp(8), ui.dp(10)); note.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); loopsBody.addView(note); }
        if (loopsFailed) { TextView stale = ui.text(t("暂时无法更新，显示的是上次读取的结果；会自动重试。", "Could not update; showing the last loaded list. Retrying automatically."), 12.5f, ui.amber); stale.setPadding(ui.dp(8), 0, ui.dp(8), ui.dp(8)); loopsBody.addView(stale); }
        if (loopJobs == null) { TextView wait = ui.text(loopsFailed ? t("无法读取 Loop 计划。", "Could not load Loop plans.") : t("正在读取 Loop 计划…", "Loading Loop plans…"), 14, ui.muted); wait.setPadding(ui.dp(8), ui.dp(12), ui.dp(8), 0); loopsBody.addView(wait); return; }
        if (loopJobs.length() == 0) {
            TextView none = ui.text(t("还没有 Loop 计划。", "No Loop plans yet."), 14, ui.muted); none.setPadding(ui.dp(8), ui.dp(12), ui.dp(8), 0); loopsBody.addView(none); return;
        }
        // Group by project in the sidebar's latest-work order; unknown projects last.
        Map<String, List<JSONObject>> groups = new LinkedHashMap<>();
        for (int i = 0; i < projects.length(); i++) groups.put(s(projects.optJSONObject(i), "id"), new ArrayList<>());
        for (int i = 0; i < loopJobs.length(); i++) { JSONObject job = loopJobs.optJSONObject(i); if (job != null) groups.computeIfAbsent(s(job, "project_id"), key -> new ArrayList<>()).add(job); }
        for (Map.Entry<String, List<JSONObject>> group : groups.entrySet()) {
            if (group.getValue().isEmpty()) continue;
            JSONObject owner = find(projects, group.getKey());
            loopsBody.addView(ui.sectionTitle(owner == null ? group.getKey() : s(owner, "name")));
            for (JSONObject job : group.getValue()) loopsBody.addView(loopCard(job));
        }
    }
    private View loopCard(JSONObject job) {
        java.time.Instant now = java.time.Instant.now();
        String status = s(job, "status"), mode = s(job, "mode"), endsAt = s(job, "ends_at");
        boolean running = !s(job, "current_task_id").isEmpty();
        LinearLayout card = ui.card(14);
        LinearLayout head = ui.row();
        TextView title = ui.text(s(job, "title").isEmpty() ? s(job, "goal") : s(job, "title"), 15, ui.ink); title.setTypeface(NativeUi.medium()); title.setMaxLines(2); title.setEllipsize(TextUtils.TruncateAt.END);
        head.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
        int tone = status.equals("active") ? (running ? ui.running : ui.emerald) : status.equals("paused") ? ui.amber : ui.dim;
        String label = LoopViews.status(status, running, endsAt, now, zh());
        TextView badge = ui.countChip(label, tone); head.addView(badge);
        card.addView(head);
        List<String[]> facts = new ArrayList<>();
        facts.add(new String[]{t("进度", "Progress"), LoopViews.progress(mode, job.optInt("runs"), job.optInt("max_runs"), zh())});
        facts.add(new String[]{t("重复方式", "Repeat"), LoopViews.repeat(mode, job.optInt("interval_seconds"), !s(job, "criteria").trim().isEmpty(), !endsAt.isEmpty(), zh())});
        JSONObject flow = job.optJSONObject("workflow");
        facts.add(new String[]{t("执行者", "Runs with"), !s(job, "workflow_id").isEmpty() ? t("工作流", "Workflow") + " · " + (flow == null ? s(job, "workflow_id") : s(flow, "name")) : name(s(job, "employee_id"))});
        String next = s(job, "next_run_at");
        if (status.equals("active") && !running && !next.isEmpty() && !next.startsWith("0001")) facts.add(new String[]{t("下一次", "Next run"), clock(next)});
        if (!endsAt.isEmpty()) facts.add(new String[]{t("结束时间", "End time"), clock(endsAt)});
        if (!s(job, "created_by_task_id").isEmpty()) facts.add(new String[]{t("创建方式", "Created by"), t("Bot 在对话中创建", "A Bot, from a chat")});
        StringBuilder spoken = new StringBuilder(title.getText()).append(" · ").append(label);
        for (String[] fact : facts) {
            LinearLayout row = ui.row(); row.setPadding(0, ui.dp(5), 0, 0);
            TextView key = ui.single(fact[0], 12.5f, ui.dim); row.addView(key, new LinearLayout.LayoutParams(ui.dp(76), -2));
            TextView value = ui.text(fact[1], 13, ui.muted); row.addView(value, new LinearLayout.LayoutParams(0, -2, 1));
            card.addView(row); spoken.append(" · ").append(fact[0]).append(' ').append(fact[1]);
        }
        String goal = s(job, "goal").trim();
        if (!goal.isEmpty() && !goal.equals(title.getText().toString())) {
            TextView task = ui.text(goal, 13, ui.muted); task.setMaxLines(4); task.setEllipsize(TextUtils.TruncateAt.END); task.setPadding(0, ui.dp(8), 0, 0);
            task.setOnClickListener(view -> { boolean open = task.getMaxLines() == Integer.MAX_VALUE; task.setMaxLines(open ? 4 : Integer.MAX_VALUE); });
            card.addView(task);
        }
        if (!s(job, "last_error").isEmpty()) { TextView error = ui.text(LoopViews.pauseReason(s(job, "last_error"), zh()), 12.5f, ui.rose); error.setPadding(0, ui.dp(8), 0, 0); card.addView(error); }
        if (status.equals("paused") && running) { TextView stopping = ui.text(t("未来运行已暂停，当前会话正在停止。", "Future runs paused; the current conversation is stopping."), 12.5f, ui.dim); stopping.setPadding(0, ui.dp(6), 0, 0); card.addView(stopping); }
        LinearLayout actions = ui.row(); actions.setPadding(0, ui.dp(10), 0, 0);
        TextView view = ui.button(t("查看专属会话", "View conversation"), NativeUi.Kind.SUBTLE, () -> openLoopConversation(job));
        view.setEnabled(!loopBusy && !s(job, "conversation_id").isEmpty()); actions.addView(view, new LinearLayout.LayoutParams(-2, ui.dp(40)));
        if (status.equals("active")) {
            TextView stop = ui.button(t("停止", "Stop"), NativeUi.Kind.DANGER, () -> controlLoop(job, false)); stop.setEnabled(!loopBusy && !loopsFailed);
            LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-2, ui.dp(40)); p.leftMargin = ui.dp(8); actions.addView(stop, p);
        } else if (LoopViews.resumable(status, running, mode, job.optInt("runs"), job.optInt("max_runs"), endsAt, now)) {
            boolean available = loopTargetsAvailable(job);
            TextView resume = ui.button(t("恢复", "Resume"), NativeUi.Kind.SUBTLE, () -> controlLoop(job, true)); resume.setEnabled(available && !loopBusy && !loopsFailed);
            if (!available) card.addView(ui.text(t("计划包含不可用成员，请先配置并启用成员。", "This plan has unavailable members. Configure and enable them before resuming."), 13, ui.dim));
            LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-2, ui.dp(40)); p.leftMargin = ui.dp(8); actions.addView(resume, p);
        }
        card.addView(actions);
        card.setContentDescription(spoken.toString());
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(10); card.setLayoutParams(params);
        return card;
    }
    private boolean loopTargetsAvailable(JSONObject job) {
        if (!available(find(bots, s(job, "employee_id")))) return false;
        if (s(job, "workflow_id").isEmpty()) return true;
        JSONObject flow = job.optJSONObject("workflow"); JSONArray steps = flow == null ? null : flow.optJSONArray("steps");
        if (steps == null || steps.length() == 0) return false;
        for (int i = 0; i < steps.length(); i++) if (!available(find(bots, s(steps.optJSONObject(i), "employee_id")))) return false;
        return true;
    }
    private void controlLoop(JSONObject job, boolean active) {
        if (api == null || loopBusy || loopsFailed || (active && !loopTargetsAvailable(job))) return;
        Runnable write = () -> {
            if (api == null || loopBusy || !panel.equals("loops")) return;
            ApiClient client = api; int seq = ++loopSeq; loopBusy = true; loopNote = ""; fillLoops();
            call(() -> client.send("POST", "/api/loops/" + q(s(job, "id")), object("revision", job.optInt("revision"), "active", active)), value -> {
                if (seq != loopSeq) return;
                loopBusy = false; haptic(true); loopNoteError = false;
                loopNote = active ? t("已恢复；定时计划会在一个间隔后运行。", "Resumed; interval plans wait one full interval.") : t("未来运行已暂停，当前整个会话已请求停止。", "Future runs paused; the entire current conversation was asked to stop.");
                loadLoops();
            }, error -> {
                if (seq != loopSeq) return;
                // The server may have applied it before the answer was lost: read again, never resend.
                loopBusy = false; loopNoteError = true;
                loopNote = error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status == 409 ? t("计划已变化，已重新读取；操作没有自动重试。", "The plan changed and was reloaded; the action was not retried.")
                        : t("操作结果未确认，已重新读取实际状态；不会自动重发。", "Result unconfirmed; the actual state was reloaded. Nothing was resent.");
                loadLoops();
            });
        };
        if (active) write.run();
        else confirm(t("停止这个 Loop？", "Stop this Loop?"), t("会暂停未来的运行，并停止它当前正在执行的整个会话。之后可以恢复（恢复会开始新的一轮，不会重放旧的）。",
                "Future runs pause and the whole current conversation stops. You can resume later; resuming starts a new run and never replays the old one."), write);
    }
    private void openLoopConversation(JSONObject job) {
        if (api == null || historyOpening) return;
        ApiClient client = api; int nav = navigation; historyOpening = true;
        String projectId = s(job, "project_id"), conversationId = s(job, "conversation_id");
        call(() -> new JSONObject[]{client.getObject("/api/history/projects/" + q(projectId)), client.getObject("/api/conversations/" + q(conversationId) + "?project_id=" + q(projectId))}, values -> {
            historyOpening = false; if (nav != navigation) return;
            if (!s(values[1], "project_id").equals(projectId)) { loopNoteError = true; loopNote = t("这个会话已不在原项目。", "This conversation is no longer in its project."); loopsStamp = ""; fillLoops(); return; }
            forgetLoopPanels(); loadConversations(projectId); enterChat(values[0], values[1], false, "");
        }, error -> {
            historyOpening = false; if (nav != navigation) return;
            loopNoteError = true; loopNote = getString(R.string.loop_conversation_error); loopsStamp = ""; fillLoops();
        });
    }

    private void workflowsPanel() {
        LinearLayout frame = panelFrame(getString(R.string.nav_workflows), t("全局 · 在电脑端编辑", "Global · edit on your computer"), this::closePanel);
        ScrollView scroll = new ScrollView(this); workflowsBody = ui.column(0); workflowsBody.setPadding(ui.dp(12), ui.dp(4), ui.dp(12), ui.dp(24));
        scroll.addView(workflowsBody); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        workflowsStamp = ""; fillWorkflows(); loadWorkflows();
    }
    private void loadWorkflows() {
        if (api == null || !panel.equals("workflows")) return;
        ApiClient client = api; int seq = ++workflowSeq; workflowsLoading = true; fillWorkflows();
        call(() -> client.getArray("/api/workflows"), list -> {
            if (seq != workflowSeq || !panel.equals("workflows")) return;
            workflowsLoading = false; workflowsFailed = false; workflowRows = list; fillWorkflows();
        }, error -> {
            if (seq != workflowSeq || !panel.equals("workflows")) return;
            workflowsLoading = false; workflowsFailed = true; fillWorkflows();
        });
    }
    private void fillWorkflows() {
        if (workflowsBody == null) return;
        String stamp = (workflowRows == null ? "-" : workflowRows.toString()) + "|" + workflowsLoading + workflowsFailed + zh() + bots.length();
        if (stamp.equals(workflowsStamp)) return;
        workflowsStamp = stamp; workflowsBody.removeAllViews();
        TextView hint = ui.text(getString(R.string.workflows_hint), 12.5f, ui.dim);
        hint.setLineSpacing(0, 1.3f); hint.setPadding(ui.dp(8), ui.dp(4), ui.dp(8), ui.dp(10)); workflowsBody.addView(hint);
        if (workflowsFailed && workflowRows != null) { TextView stale = ui.text(t("读取失败，显示的是上次的结果 · 点按重试", "Could not reload; showing the last list · tap to retry"), 12.5f, ui.amber); stale.setPadding(ui.dp(8), ui.dp(4), ui.dp(8), ui.dp(8)); ui.press(stale, 0, 10); stale.setOnClickListener(view -> loadWorkflows()); workflowsBody.addView(stale); }
        if (workflowRows == null) {
            TextView wait = ui.text(workflowsFailed ? t("无法读取工作流 · 点按重试", "Could not load workflows · tap to retry") : t("正在读取工作流…", "Loading workflows…"), 14, ui.muted); wait.setPadding(ui.dp(8), ui.dp(12), ui.dp(8), ui.dp(12));
            if (workflowsFailed) { ui.press(wait, 0, 10); wait.setOnClickListener(view -> loadWorkflows()); }
            workflowsBody.addView(wait); return;
        }
        if (workflowRows.length() == 0) { TextView none = ui.text(t("还没有保存的工作流。", "No saved workflows yet."), 14, ui.muted); none.setPadding(ui.dp(8), ui.dp(12), ui.dp(8), 0); workflowsBody.addView(none); return; }
        for (int i = 0; i < workflowRows.length(); i++) {
            JSONObject flow = workflowRows.optJSONObject(i); if (flow == null) continue;
            LinearLayout card = ui.card(14);
            TextView title = ui.text(s(flow, "name"), 15, ui.ink); title.setTypeface(NativeUi.medium()); card.addView(title);
            StringBuilder spoken = new StringBuilder(s(flow, "name"));
            if (!s(flow, "description").isEmpty()) {
                TextView when = ui.text(t("何时用：", "When to use: ") + s(flow, "description"), 13, ui.muted); when.setPadding(0, ui.dp(4), 0, ui.dp(2)); card.addView(when);
                spoken.append(" · ").append(when.getText());
            }
            JSONArray steps = flow.optJSONArray("steps"); if (steps == null) steps = new JSONArray();
            // Show dependencies as step numbers; keys are internal identifiers.
            Map<String, String> number = new HashMap<>();
            for (int k = 0; k < steps.length(); k++) number.put(s(steps.optJSONObject(k), "key"), String.valueOf(k + 1));
            List<List<String>> deps = new ArrayList<>();
            for (int k = 0; k < steps.length(); k++) { List<String> after = new ArrayList<>(); for (String key : strings(steps.optJSONObject(k), "depends_on")) after.add(number.getOrDefault(key, key)); deps.add(after); }
            List<Boolean> parallel = LoopViews.parallelStarts(deps);
            for (int k = 0; k < steps.length(); k++) {
                JSONObject step = steps.optJSONObject(k); if (step == null) continue;
                LinearLayout row = ui.row(); row.setPadding(0, ui.dp(8), 0, 0); row.setGravity(Gravity.TOP);
                row.addView(avatar(s(step, "employee_id"), 22), new LinearLayout.LayoutParams(ui.dp(22), ui.dp(22)));
                String line = LoopViews.step(k + 1, name(s(step, "employee_id")), s(step, "title"), deps.get(k), zh()) + (parallel.get(k) ? t(" · 同时开始", " · starts together") : "");
                TextView text = ui.text(line, 13.5f, ui.ink); text.setPadding(ui.dp(8), 0, 0, 0); row.addView(text, new LinearLayout.LayoutParams(0, -2, 1));
                card.addView(row); spoken.append(" · ").append(line);
            }
            card.setContentDescription(spoken.toString());
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(10); workflowsBody.addView(card, params);
        }
    }
    private static List<String> strings(JSONObject value, String key) {
        List<String> out = new ArrayList<>(); JSONArray array = value == null ? null : value.optJSONArray(key);
        if (array != null) for (int i = 0; i < array.length(); i++) out.add(array.optString(i));
        return out;
    }
}
