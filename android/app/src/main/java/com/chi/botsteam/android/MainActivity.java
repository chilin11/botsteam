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

/**
 * Native phone client laid out like the desktop workbench: a sidebar drawer (projects,
 * conversations, team), one chat surface with a composer island, and a workbench panel.
 * The desktop webpage and its toolbar are never embedded.
 */
public final class MainActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService worker = Executors.newFixedThreadPool(3);
    // Process-owned: an explicit clear must finish even if this Activity is destroyed.
    private static final ExecutorService credentialWorker = Executors.newSingleThreadExecutor();
    private final Object credentialGate = new Object();
    private final ConnectionPolicy connectionPolicy = new ConnectionPolicy();
    private boolean streamRunning, autoRestorePending, restoreReady, fillingForm;
    private int formGeneration;
    private Runnable streamReconnect;
    private AlertDialog connectionDialog;
    private final Map<String, MessageRow> messageRows = new LinkedHashMap<>();
    private final Set<String> pendingActions = new HashSet<>();
    private NativeUi ui;
    private CredentialStore credentials;
    private DraftStore drafts;
    private volatile ApiClient api, pendingLogin;
    private FrameLayout root, shellLayer, panelLayer;
    private LinearLayout timeline, inbox, drawer, drawerList, teamStrip;
    private ScrollView messageScroll, inboxScroll;
    private View scrim, statusDot;
    private EditText urlInput, tokenInput, composer;
    private TextView connectionStatus, connectButton, notice, chatStatus, targetButton, stopButton, modelChip, teamLabel, newMessages;
    private ImageView sendButton;
    private View workspaceFooter;
    private CheckBox reveal;
    private JSONArray projects = new JSONArray(), bots = new JSONArray(), conversations = new JSONArray();
    private JSONObject project, conversation;
    private ChatState chat;
    private String botId = "", draftKey = "", panel = "", filePath = "", fileContent = "", drawerQuery = "", inboxStamp = "";
    private boolean inChat, direct, team = true, sending, connecting, clearing, refreshing, renderScheduled, drawerOpen, drawerFromBack;
    private volatile boolean destroyed, foreground;
    private volatile int sessionEpoch, streamEpoch;
    private int navigation, scopeEpoch;
    private long lastRefresh;
    private OnBackInvokedCallback backCallback;
    private boolean restoreChat, restoreTeam = true;
    private String restoreProject = "", restoreConversation = "", restoreBot = "";
    private final Set<String> expandedProjects = new HashSet<>(), expandedCalls = new HashSet<>(), expandedMembers = new HashSet<>();
    private final Map<String, JSONArray> projectConversations = new HashMap<>();
    private final Set<String> liveProjects = new HashSet<>();
    private Dialog detailSheet;
    private String detailKey = "";
    private LinearLayout detailBody;
    private final Runnable renderQueued = () -> { renderScheduled = false; if (inChat) { renderMessages(false); renderInbox(); refreshDetail(); } };
    private final Runnable poll = new Runnable() {
        @Override public void run() {
            if (!foreground || destroyed || api == null || !inChat) return;
            refreshScope(false);
            schedulePoll();
        }
    };

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        ui = new NativeUi(this); credentials = new CredentialStore(this); drafts = new DraftStore(this);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        getWindow().setStatusBarColor(ui.canvas); getWindow().setNavigationBarColor(ui.canvas);
        getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        int flags = ui.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
        if (Build.VERSION.SDK_INT >= 26 && !ui.dark) flags |= View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        getWindow().getDecorView().setSystemUiVisibility(flags);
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
        }
        boolean shared = isConnectionShare(getIntent()), pairing = isPairingLink(getIntent());
        connectionScreen(null, !shared && !pairing && (state == null || state.getBoolean("connected")));
        if (shared) receiveConnectionShare(getIntent());
        if (pairing) receivePairingLink(getIntent());
    }

    private String t(String zh, String en) { return Locale.getDefault().getLanguage().equals("zh") ? zh : en; }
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
    private void toast(String message) { Toast.makeText(this, message, Toast.LENGTH_SHORT).show(); }
    private void displayError(Exception error, boolean mutation) {
        if (destroyed) return;
        String message;
        if (error instanceof ApiClient.Failure && ((ApiClient.Failure) error).status > 0) {
            int status = ((ApiClient.Failure) error).status;
            if (status == 401) { connectionScreen(t("连接已过期或 Token 已重置，请重新连接。", "Session expired or Token reset. Please reconnect."), false); return; }
            message = status == 403 ? t("操作被拒绝，请检查电脑端的远程访问或权限。", "Access denied. Check remote access and permissions on the computer.")
                    : status == 409 ? t("状态已变化，请刷新后重试。", "State changed. Refresh before trying again.")
                    : t("服务器未接受请求", "Server rejected the request") + " (HTTP " + status + ")";
        } else message = error instanceof javax.net.ssl.SSLException
                ? t("HTTPS 证书验证失败，请检查服务器证书。", "HTTPS certificate verification failed.")
                : t("连接中断，请检查网络后刷新。", "Connection interrupted. Check the network and refresh.");
        if (mutation) message += t(" 未自动重发；请先核对服务器状态。", " Not retried; check the server state first.");
        showNotice(message, true);
    }
    private void showNotice(String value, boolean error) {
        if (notice == null) { toast(value); return; }
        notice.setText(value); notice.setTextColor(error ? ui.rose : ui.muted);
        notice.setVisibility(value.isEmpty() ? View.GONE : View.VISIBLE);
        notice.setOnClickListener(view -> { notice.setVisibility(View.GONE); if (api != null) { if (inChat) refreshScope(true); else loadHome(); } });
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
        main.removeCallbacks(poll); connectionPolicy.reset();
        autoRestorePending = reconnect; restoreReady = false; formGeneration++;
        closePendingLogin(); closeDetail();
        ApiClient old = api; api = null; if (old != null) old.close();
        inChat = false; connecting = false; sending = false; refreshing = false; composer = null; notice = null; chat = null; pendingActions.clear();
        projects = new JSONArray(); bots = new JSONArray(); conversations = new JSONArray(); project = null; conversation = null;
        projectConversations.clear(); expandedProjects.clear(); liveProjects.clear(); panel = ""; drawerOpen = false; drawer = null; drawerList = null; workspaceFooter = null;
        root.removeAllViews();
        ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true);
        LinearLayout content = ui.column(0); content.setGravity(Gravity.CENTER_HORIZONTAL); content.setPadding(ui.dp(22), ui.dp(36), ui.dp(22), ui.dp(28));
        scroll.addView(content, new ScrollView.LayoutParams(-1, -2)); root.addView(scroll, new FrameLayout.LayoutParams(-1, -1));
        BotAvatar mark = new BotAvatar(this, "leader"); content.addView(mark, new LinearLayout.LayoutParams(ui.dp(64), ui.dp(64))); ui.gap(content, 18);
        TextView brand = ui.strong("BotsTeam", 26); brand.setGravity(Gravity.CENTER); content.addView(brand); ui.gap(content, 8);
        TextView tagline = ui.text(t("连接电脑上的团队工作台，在手机上继续对话、查看项目和处理授权。", "Connect your computer's team workbench. Continue chats, browse projects and handle approvals."), 14, ui.muted);
        tagline.setGravity(Gravity.CENTER); content.addView(tagline, new LinearLayout.LayoutParams(-1, -2)); ui.gap(content, 26);
        LinearLayout card = ui.column(18); card.setBackground(ui.outline(ui.card, ui.borderSubtle, 18));
        content.addView(card, new LinearLayout.LayoutParams(-1, -2));
        card.addView(label(t("服务器地址", "Server"))); ui.gap(card, 7);
        urlInput = input("https://bots.example.com", false, 2048); urlInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        card.addView(urlInput, new LinearLayout.LayoutParams(-1, ui.dp(50))); ui.gap(card, 16);
        card.addView(label(t("远程 Token 或 6 位配对码", "Remote Token or 6-digit pairing code"))); ui.gap(card, 7);
        LinearLayout tokenRow = ui.row(); tokenRow.setBackground(ui.outline(ui.input, ui.borderMedium, 10));
        tokenInput = input(t("粘贴 Token，或输入电脑上的 6 位配对码", "Paste the Token, or the 6-digit code from your computer"), true, SecurityRules.MAX_TOKEN_LENGTH);
        tokenInput.setBackground(null);
        tokenInput.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_EXTRACT_UI | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        tokenInput.setOnEditorActionListener((view, action, event) -> { if (action == EditorInfo.IME_ACTION_GO) { connect(); return true; } return false; });
        tokenRow.addView(tokenInput, new LinearLayout.LayoutParams(0, ui.dp(50), 1));
        reveal = new CheckBox(this); reveal.setButtonDrawable(null); reveal.setSaveEnabled(false);
        reveal.setContentDescription(t("显示 Token", "Show Token")); reveal.setPadding(ui.dp(12), 0, ui.dp(12), 0);
        reveal.setCompoundDrawablesRelativeWithIntrinsicBounds(ui.icon("eye", ui.dim), null, null, null);
        reveal.setOnCheckedChangeListener((button, checked) -> {
            tokenInput.setTransformationMethod(checked ? null : PasswordTransformationMethod.getInstance()); tokenInput.setSelection(tokenInput.length());
            reveal.setCompoundDrawablesRelativeWithIntrinsicBounds(ui.icon(checked ? "eye_off" : "eye", ui.dim), null, null, null);
        });
        tokenRow.addView(reveal, new LinearLayout.LayoutParams(-2, ui.dp(50)));
        card.addView(tokenRow, new LinearLayout.LayoutParams(-1, ui.dp(50))); ui.gap(card, 18);
        connectButton = ui.button(t("连接工作台", "Connect"), NativeUi.Kind.PRIMARY, this::connect); card.addView(connectButton, new LinearLayout.LayoutParams(-1, ui.dp(48)));
        ui.gap(card, 10);
        LinearLayout imports = ui.row();
        TextView paste = ui.button(t("粘贴连接资料", "Paste details"), NativeUi.Kind.SUBTLE, this::pasteConnectionDetails); ui.setStartIcon(paste, "copy", ui.ink, 16); paste.setCompoundDrawablePadding(ui.dp(6));
        TextView manual = ui.button(t("手动输入", "Enter details"), NativeUi.Kind.SUBTLE, this::enterConnectionDetails); ui.setStartIcon(manual, "pencil", ui.ink, 16); manual.setCompoundDrawablePadding(ui.dp(6));
        paste.setContentDescription(t("粘贴连接资料", "Paste connection details")); manual.setContentDescription(t("手动粘贴多行资料", "Enter connection details"));
        LinearLayout.LayoutParams half = new LinearLayout.LayoutParams(0, ui.dp(44), 1); half.rightMargin = ui.dp(8);
        imports.addView(paste, half); imports.addView(manual, new LinearLayout.LayoutParams(0, ui.dp(44), 1)); card.addView(imports);
        ui.gap(content, 16); connectionStatus = ui.text(message == null ? t("正在读取已保存连接…", "Loading saved connection…") : message, 13.5f, ui.muted);
        connectionStatus.setGravity(Gravity.CENTER); connectionStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        content.addView(connectionStatus, new LinearLayout.LayoutParams(-1, -2)); ui.gap(content, 22);
        LinearLayout security = ui.row(); security.setGravity(Gravity.CENTER);
        security.addView(ui.glyph("shield", ui.dim, 15)); TextView note = ui.text(t("HTTPS 或局域网（仅配对设备）· 凭据由 Android Keystore 加密保存 · Pi 留在电脑上运行", "HTTPS or LAN (paired devices only) · Credential encrypted with Android Keystore · Pi runs on your computer"), 11.5f, ui.dim);
        note.setPadding(ui.dp(6), 0, 0, 0); security.addView(note, new LinearLayout.LayoutParams(0, -2, 1)); content.addView(security, new LinearLayout.LayoutParams(-1, -2));
        ui.gap(content, 14);
        TextView clear = ui.button(t("清除已保存连接", "Clear saved connection"), NativeUi.Kind.GHOST, () -> confirm(t("清除连接？", "Clear connection?"),
                t("删除本机加密凭据和原生草稿，不会删除电脑数据或重置 Token。", "Removes local credentials and native drafts, not server data or the Token."), this::clearConnection));
        clear.setTextColor(ui.rose); clear.setTextSize(13); content.addView(clear);
        TextWatcher edits = new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) {
                if (!fillingForm) { formGeneration++; autoRestorePending = false; restoreReady = false; }
            }
            @Override public void afterTextChanged(Editable text) {}
        };
        urlInput.addTextChangedListener(edits); tokenInput.addTextChangedListener(edits);
        connectButton.setEnabled(!clearing);
        int generation = formGeneration;
        callOn(credentialWorker, credentials::load, saved -> {
            if (generation != formGeneration || clearing) return;
            if (saved != null) { fillConnectionForm(saved.origin, saved.token); restoreReady = true; }
            else autoRestorePending = false;
            if (message == null) connectionStatus.setText(saved == null ? t("在电脑「设置 → 远程访问 → 连接手机」扫码，或填地址和 6 位配对码。", "Scan the code in computer Settings → Remote access → Connect a phone, or enter the address and 6-digit code.") : t("连接已保存，点击连接即可继续。", "Saved connection ready. Tap Connect to continue."));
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
        autoRestorePending = false; restoreReady = false; formGeneration++;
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
            importConnectionDetails(clip != null && clip.getItemCount() == 1 ? clip.getItemAt(0).getText() : null);
        } catch (RuntimeException ignored) { importError(); }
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
                .setMessage(details.origin + t("\n\n仅填入连接表单；点击连接后才会登录。不会立即覆盖已保存连接。", "\n\nOnly fills the form. Connect signs in; saved credentials are unchanged until login succeeds."))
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
        if (connectionDialog != null) { connectionDialog.dismiss(); connectionDialog = null; }
        ApiClient old = api; api = null; if (old != null) old.close();
        connecting = false; clearing = true; restoreChat = false; restoreProject = restoreConversation = restoreBot = "";
        connectButton.setEnabled(false); drafts.clear(); urlInput.setText(""); tokenInput.setText("");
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
        final String origin;
        try { origin = SecurityRules.origin(urlInput.getText().toString()); }
        catch (IllegalArgumentException error) { urlInput.setError(t("请输入 HTTPS 根地址（如 https://bots.example.com），或局域网地址（如 http://192.168.1.5:8099）", "Enter an HTTPS origin (https://bots.example.com) or a LAN address (http://192.168.1.5:8099)")); return; }
        String token = tokenInput.getText().toString().trim();
        if (token.isEmpty()) { tokenInput.setError(t("请输入远程 Token 或 6 位配对码", "Enter the remote Token or 6-digit code")); return; }
        String code = PairingLink.manualCode(token);
        if (code != null) { pairAndConnect(origin, code); return; } // pairing replaces the code with this phone's own Token
        hideKeyboard(); reveal.setChecked(false); connecting = true; connectButton.setEnabled(false);
        connectionStatus.setText(SecurityRules.isLan(origin) ? t("正在通过局域网连接（明文，仅可信 Wi‑Fi）…", "Connecting over LAN (cleartext, trusted Wi‑Fi only)…") : t("正在安全连接…", "Connecting securely…"));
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
                            pendingLogin = null; api = result; tokenInput.setText(""); loadHome();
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
            boolean lan = urlInput.getText().toString().trim().regionMatches(true, 0, "http://", 0, 7);
            boolean rejected = error instanceof ApiClient.Failure || error instanceof NativeClient.Failure;
            connectionStatus.setText(rejected && lan ? t("局域网只接受扫码配对的设备：请在电脑上生成二维码，或输入 6 位配对码。", "LAN accepts paired devices only: scan the computer's QR code or enter the 6-digit code.")
                    : error instanceof ApiClient.Failure ? t("连接被拒绝，请检查 Token 和远程访问开关。", "Connection rejected. Check the Token and remote access switch.")
                    : error instanceof javax.net.ssl.SSLException ? t("HTTPS 证书验证失败。", "HTTPS certificate verification failed.") : t("连接失败，请检查地址和网络后重试。", "Connection failed. Check the address and network."));
        });
    }

    // ---------------------------------------------------------------- Workspace data

    private void loadHome() {
        ApiClient client = api; if (client == null) return; int nav = navigation; boolean initializing = connecting;
        call(() -> new JSONArray[]{client.getArray("/api/projects"), client.getArray("/api/employees")}, values -> {
            if (nav != navigation) return;
            connecting = false; bots = values[1]; projects = new JSONArray();
            for (int i = 0; i < values[0].length(); i++) { JSONObject value = values[0].optJSONObject(i); if (value != null && !s(value, "id").startsWith("direct_")) projects.put(value); }
            loadStatus();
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
        if (project == null) { openDrawer(false); return; }
        JSONObject selected = project; int nav = navigation; ApiClient client = api;
        read(() -> client.getArray("/api/conversations?project_id=" + q(s(selected, "id"))), values -> {
            if (nav != navigation) return;
            storeConversations(s(selected, "id"), values);
            JSONObject restored = wantChat && s(selected, "id").equals(wantProject) ? find(values, wantConversation) : null;
            if (restored != null) enterChat(selected, restored, false, wantBot, wantTeam);
            else openDrawer(false);
        });
    }
    private void loadStatus() {
        ApiClient client = api; if (client == null) return;
        call(() -> client.getObject("/api/status"), status -> {
            liveProjects.clear(); JSONArray ids = status.optJSONArray("live_project_ids");
            if (ids != null) for (int i = 0; i < ids.length(); i++) liveProjects.add(ids.optString(i));
            refreshDrawer();
        }, ignored -> { /* Optional decoration; the sidebar remains usable. */ });
    }
    private JSONObject find(JSONArray values, String id) {
        if (values == null || id == null || id.isEmpty()) return null;
        for (int i = 0; i < values.length(); i++) if (id.equals(s(values.optJSONObject(i), "id"))) return values.optJSONObject(i);
        return null;
    }
    private static final Map<String, String[]> PRESETS = new HashMap<>();
    static {
        PRESETS.put("bot_leader", new String[]{"Leader", "Leader", "Leader", "Leader (团队主管)"});
        PRESETS.put("bot_architect", new String[]{"架构师", "Architect", "架构师", "系统架构师"});
        PRESETS.put("bot_backend_senior", new String[]{"高级后端", "Senior Backend", "高级后端", "高级后端工程师"});
        PRESETS.put("bot_backend_junior", new String[]{"初级后端", "Junior Backend", "初级后端", "初级后端工程师"});
        PRESETS.put("bot_frontend", new String[]{"高级前端", "Senior Frontend", "高级前端", "前端工程师"});
        PRESETS.put("bot_frontend_junior", new String[]{"初级前端", "Junior Frontend", "初级前端", "初级前端工程师"});
        PRESETS.put("bot_reviewer", new String[]{"代码审查", "Reviewer", "代码审查", "代码审查员"});
    }
    /** Display name, localized for untouched preset names exactly like web/localize.js. */
    private String name(String employee) {
        JSONObject value = find(bots, employee);
        if (value == null) return employee.isEmpty() ? "Bot" : employee;
        String stored = s(value, "name"); String[] preset = PRESETS.get(employee);
        if (preset != null && (stored.equals(preset[2]) || stored.equals(preset[3]))) return t(preset[0], preset[1]);
        return stored.isEmpty() ? employee : stored;
    }
    private String role(String employee) { return BotAvatar.role(find(bots, employee)); }
    private int tint(String employee) { return BotAvatar.tint(role(employee), ui.dark); }
    private BotAvatar avatar(String employee, int size) {
        BotAvatar view = new BotAvatar(this, role(employee)); view.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(size), ui.dp(size))); return view;
    }
    private void loadConversations(String projectId) {
        if (api == null || projectId == null || projectId.isEmpty() || projectId.startsWith("direct_")) return;
        ApiClient client = api;
        read(() -> client.getArray("/api/conversations?project_id=" + q(projectId)), values -> storeConversations(projectId, values));
    }
    private void loadConversations() { if (project != null) loadConversations(s(project, "id")); }
    private void storeConversations(String projectId, JSONArray values) {
        JSONArray visible = new JSONArray();
        for (int i = 0; i < values.length(); i++) { JSONObject value = values.optJSONObject(i); if (value != null && !value.optBoolean("archived")) visible.put(value); }
        projectConversations.put(projectId, visible);
        if (project != null && projectId.equals(s(project, "id"))) {
            conversations = visible;
            if (conversation != null && !direct) { JSONObject fresh = find(visible, s(conversation, "id")); if (fresh != null) conversation = fresh; }
        }
        refreshDrawer();
    }

    // ---------------------------------------------------------------- Shell

    /** Rebuilds the main surface (chat or welcome), sidebar drawer and any workbench panel. */
    private void showShell() {
        saveDraft(); root.removeAllViews(); messageRows.clear(); inboxStamp = ""; composer = null; timeline = null; notice = null; workspaceFooter = null;
        shellLayer = new FrameLayout(this);
        LinearLayout shell = ui.column(0); shell.setBackgroundColor(ui.canvas);
        shell.addView(header()); shell.addView(ui.rule()); addNotice(shell);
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
        LinearLayout header = ui.row(); header.setPadding(ui.dp(4), ui.dp(4), ui.dp(4), ui.dp(4)); header.setMinimumHeight(ui.dp(54));
        header.addView(ui.iconButton("sidebar", t("打开侧栏", "Open sidebar"), () -> openDrawer(false)));
        LinearLayout titles = ui.column(0); titles.setPadding(ui.dp(4), 0, ui.dp(4), 0);
        String title = !inChat ? "BotsTeam" : direct ? name(botId) : s(conversation, "title");
        TextView heading = ui.single(title.isEmpty() ? t("新会话", "New chat") : title, 16, ui.ink); heading.setTypeface(NativeUi.medium()); titles.addView(heading);
        LinearLayout statusRow = ui.row(); statusRow.setPadding(0, ui.dp(3), 0, 0);
        statusDot = ui.dot(ui.dim, 6, false); LinearLayout.LayoutParams dotParams = new LinearLayout.LayoutParams(ui.dp(6), ui.dp(6)); dotParams.rightMargin = ui.dp(6);
        statusRow.addView(statusDot, dotParams);
        chatStatus = ui.single(inChat ? t("正在同步…", "Syncing…") : (api == null ? "" : api.origin().replace("https://", "")), 11.5f, ui.dim);
        statusRow.addView(chatStatus, new LinearLayout.LayoutParams(0, -2, 1)); titles.addView(statusRow);
        statusDot.setVisibility(inChat ? View.VISIBLE : View.GONE);
        header.addView(titles, new LinearLayout.LayoutParams(0, -2, 1));
        if (inChat) {
            if (!s(project, "root_path").isEmpty()) header.addView(ui.iconButton("folder", t("工作区文件", "Workspace files"), () -> showPanel("files")));
            header.addView(ui.iconButton("more", t("会话菜单", "Conversation menu"), this::chatMenu));
            updateStreamStatus();
        } else header.addView(ui.iconButton("refresh", t("刷新", "Refresh"), this::loadHome));
        return header;
    }
    private void addNotice(LinearLayout parent) {
        notice = ui.text("", 13, ui.muted); notice.setPadding(ui.dp(16), ui.dp(9), ui.dp(16), ui.dp(9)); notice.setVisibility(View.GONE);
        notice.setBackgroundColor(ui.cardSubtle); notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        parent.addView(notice, new LinearLayout.LayoutParams(-1, -2));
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
        for (int i = 0; i < Math.min(bots.length(), 7); i++) {
            JSONObject bot = bots.optJSONObject(i); if (bot == null) continue;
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

    private View buildDrawer() {
        drawer = ui.column(0); drawer.setBackgroundColor(ui.surface); drawer.setClickable(true); drawer.setElevation(ui.dp(12));
        LinearLayout brand = ui.row(); brand.setPadding(ui.dp(16), ui.dp(12), ui.dp(6), ui.dp(4));
        brand.addView(ui.glyph("mark", ui.ink, 22));
        LinearLayout brandText = ui.column(0); brandText.setPadding(ui.dp(10), 0, 0, 0);
        TextView appName = ui.strong("BotsTeam", 15); brandText.addView(appName);
        TextView origin = ui.single(api == null ? "" : api.origin().replace("https://", ""), 11, ui.dim); origin.setPadding(0, ui.dp(2), 0, 0); brandText.addView(origin);
        brand.addView(brandText, new LinearLayout.LayoutParams(0, -2, 1));
        brand.addView(ui.iconButton("refresh", t("刷新", "Refresh"), this::loadHome));
        drawer.addView(brand);
        LinearLayout search = ui.row(); search.setBackground(ui.outline(ui.cardSubtle, ui.borderSubtle, 9)); search.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        search.addView(ui.glyph("search", ui.dim, 16));
        EditText query = new EditText(this); query.setBackground(null); query.setHint(t("搜索项目或成员", "Search projects or team")); query.setHintTextColor(ui.dim); query.setTextColor(ui.ink);
        query.setTextSize(14); query.setSingleLine(true); query.setSaveEnabled(false); query.setPadding(ui.dp(8), 0, 0, 0); query.setText(drawerQuery);
        query.setImeOptions(EditorInfo.IME_ACTION_SEARCH | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        query.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { drawerQuery = text.toString(); refreshDrawer(); }
            @Override public void afterTextChanged(Editable text) {}
        });
        search.addView(query, new LinearLayout.LayoutParams(0, ui.dp(40), 1));
        LinearLayout.LayoutParams searchParams = new LinearLayout.LayoutParams(-1, ui.dp(40)); searchParams.setMargins(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(4));
        drawer.addView(search, searchParams);
        ScrollView scroll = new ScrollView(this); scroll.setVerticalScrollBarEnabled(false);
        drawerList = ui.column(0); drawerList.setPadding(ui.dp(8), 0, ui.dp(8), ui.dp(12));
        scroll.addView(drawerList, new ScrollView.LayoutParams(-1, -2)); drawer.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        drawer.addView(ui.rule());
        LinearLayout bottom = ui.column(0); bottom.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(8));
        bottom.addView(navItem("folder", t("文件", "Files"), "Files", () -> { closeDrawerNow(); showPanel("files"); }));
        bottom.addView(navItem("settings", t("设置", "Settings"), "Settings", () -> { closeDrawerNow(); showPanel("settings"); }));
        drawer.addView(bottom);
        refreshDrawer();
        return drawer;
    }
    private View navItem(String icon, String label, String description, Runnable click) {
        LinearLayout row = ui.row(); row.setPadding(ui.dp(10), 0, ui.dp(10), 0); row.setMinimumHeight(ui.dp(42));
        row.addView(ui.glyph(icon, ui.muted, 18)); TextView text = ui.single(label, 14, ui.muted); text.setPadding(ui.dp(12), 0, 0, 0);
        row.addView(text, new LinearLayout.LayoutParams(0, -2, 1)); row.setContentDescription(description.equals(label) ? label : label + " / " + description);
        ui.press(row, 0, 9); row.setOnClickListener(view -> click.run()); return row;
    }
    private boolean matches(String... values) {
        if (drawerQuery.trim().isEmpty()) return true;
        String needle = drawerQuery.trim().toLowerCase(Locale.ROOT);
        for (String value : values) if (value != null && value.toLowerCase(Locale.ROOT).contains(needle)) return true;
        return false;
    }
    private void refreshDrawer() {
        if (drawerList == null) return;
        drawerList.removeAllViews();
        LinearLayout projectsHeader = ui.row();
        projectsHeader.addView(ui.sectionTitle(t("项目", "Projects")), new LinearLayout.LayoutParams(0, -2, 1));
        ImageView add = ui.iconButton("plus", t("添加电脑目录", "Add computer folder"), this::addProject); add.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(38), ui.dp(38)));
        add.setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10)); projectsHeader.addView(add); drawerList.addView(projectsHeader);
        if (projects.length() == 0) {
            TextView hint = ui.text(t("还没有项目。点 + 填写电脑上的现有目录。", "No projects yet. Tap + to add an existing computer folder."), 12.5f, ui.dim);
            hint.setPadding(ui.dp(10), ui.dp(2), ui.dp(10), ui.dp(8)); drawerList.addView(hint);
        }
        for (int i = 0; i < projects.length(); i++) {
            JSONObject value = projects.optJSONObject(i); if (value == null) continue;
            String id = s(value, "id"); JSONArray list = projectConversations.get(id);
            boolean childMatch = false;
            if (list != null) for (int c = 0; c < list.length(); c++) if (matches(s(list.optJSONObject(c), "title"))) { childMatch = true; break; }
            if (!matches(s(value, "name"), s(value, "root_path")) && !childMatch) continue;
            boolean open = expandedProjects.contains(id) || (!drawerQuery.trim().isEmpty() && childMatch);
            drawerList.addView(projectRow(value, open));
            if (open) conversationRows(value, list);
        }
        drawerList.addView(ui.sectionTitle(t("团队", "Team")));
        if (bots.length() == 0) { TextView hint = ui.text(t("请先在电脑端配置团队。", "Configure your team on the computer first."), 12.5f, ui.dim); hint.setPadding(ui.dp(10), 0, ui.dp(10), ui.dp(8)); drawerList.addView(hint); }
        Set<String> running = new HashSet<>();
        if (chat != null) for (JSONObject task : chat.tasks.values()) if (!ChatState.terminal(s(task, "status"))) running.add(s(task, "assigned_employee_id"));
        for (int i = 0; i < bots.length(); i++) {
            JSONObject bot = bots.optJSONObject(i); if (bot == null) continue;
            String id = s(bot, "id");
            if (!matches(name(id), s(bot, "name"), s(bot, "model_id"))) continue;
            drawerList.addView(botRow(bot, running.contains(id)));
        }
    }
    private View projectRow(JSONObject value, boolean open) {
        String id = s(value, "id");
        LinearLayout row = ui.row(); row.setPadding(ui.dp(6), 0, ui.dp(2), 0); row.setMinimumHeight(ui.dp(42));
        row.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 14));
        ImageView folder = ui.glyph("folder", project != null && id.equals(s(project, "id")) ? ui.ink : ui.muted, 18);
        LinearLayout.LayoutParams folderParams = new LinearLayout.LayoutParams(ui.dp(18), ui.dp(18)); folderParams.leftMargin = ui.dp(6); row.addView(folder, folderParams);
        TextView label = ui.single(s(value, "name"), 14, ui.ink); label.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        row.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        if (liveProjects.contains(id)) { View live = ui.dot(ui.rose, 7, true); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(ui.dp(7), ui.dp(7)); p.rightMargin = ui.dp(6); row.addView(live, p); }
        ImageView add = ui.iconButton("pencil", t("新建会话", "New chat") + " · " + s(value, "name"), () -> { project = value; conversations = projectConversations.getOrDefault(id, new JSONArray()); newConversation(); });
        add.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(36), ui.dp(36))); add.setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10)); row.addView(add);
        row.setContentDescription(s(value, "name")); ui.press(row, 0, 9);
        row.setOnClickListener(view -> {
            if (expandedProjects.contains(id)) expandedProjects.remove(id);
            else { expandedProjects.add(id); loadConversations(id); }
            refreshDrawer();
        });
        return row;
    }
    private void conversationRows(JSONObject owner, JSONArray list) {
        if (list == null) { TextView loading = ui.text(t("正在读取会话…", "Loading conversations…"), 12.5f, ui.dim); loading.setPadding(ui.dp(44), ui.dp(6), 0, ui.dp(8)); drawerList.addView(loading); return; }
        if (list.length() == 0) {
            LinearLayout row = ui.row(); row.setPadding(ui.dp(44), 0, ui.dp(10), 0); row.setMinimumHeight(ui.dp(38));
            TextView text = ui.single(t("＋ 新建会话", "＋ New chat"), 13, ui.dim); row.addView(text);
            ui.press(row, 0, 9); row.setOnClickListener(view -> { project = owner; newConversation(); }); drawerList.addView(row); return;
        }
        for (int i = 0; i < list.length(); i++) {
            JSONObject value = list.optJSONObject(i); if (value == null || !matches(s(value, "title"), s(owner, "name"))) continue;
            boolean selected = inChat && !direct && conversation != null && s(conversation, "id").equals(s(value, "id"));
            boolean running = value.optInt("active_count") > 0;
            LinearLayout row = ui.row(); row.setPadding(ui.dp(44), 0, ui.dp(12), 0); row.setMinimumHeight(ui.dp(40));
            TextView title = ui.single(s(value, "title").isEmpty() ? t("新会话", "New chat") : s(value, "title"), 13.5f, selected ? ui.ink : ui.muted);
            if (selected) title.setTypeface(NativeUi.medium());
            row.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
            if (running) row.addView(ui.dot(ui.emerald, 6, true));
            else if (value.optInt("turn_count") > 0) { TextView count = ui.single(String.valueOf(value.optInt("turn_count")), 11, ui.dim); count.setPadding(ui.dp(6), 0, 0, 0); row.addView(count); }
            row.setContentDescription(s(value, "title") + (running ? " · " + t("正在执行", "Running") : ""));
            ui.press(row, selected ? ui.active : 0, 9);
            row.setOnClickListener(view -> { closeDrawer(); enterChat(owner, value, false, ""); });
            row.setOnLongClickListener(view -> { conversationActions(value); return true; });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(1); drawerList.addView(row, params);
        }
    }
    private View botRow(JSONObject bot, boolean running) {
        String id = s(bot, "id"); boolean selected = inChat && direct && botId.equals(id);
        LinearLayout row = ui.row(); row.setPadding(ui.dp(8), ui.dp(5), ui.dp(10), ui.dp(5)); row.setMinimumHeight(ui.dp(48));
        row.addView(avatar(id, 30));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        TextView label = ui.single(name(id), 13.5f, ui.ink); label.setTypeface(NativeUi.medium()); labels.addView(label);
        TextView model = ui.single(s(bot, "model_id").isEmpty() ? s(bot, "role") : s(bot, "model_id"), 11, ui.dim); model.setPadding(0, ui.dp(2), 0, 0); labels.addView(model);
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (running) { TextView state = ui.single(t("运行中", "Running"), 11, ui.emerald); row.addView(state); }
        row.setContentDescription(name(id)); ui.press(row, selected ? ui.active : 0, 9);
        row.setOnClickListener(view -> { closeDrawer(); openBot(bot); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(2); row.setLayoutParams(params);
        return row;
    }
    private void openDrawer(boolean fromBack) {
        if (drawer == null) return;
        hideKeyboard(); drawerOpen = true; drawerFromBack = fromBack; refreshDrawer(); placeDrawer(true);
        if (api != null && (project != null)) { loadConversations(); loadStatus(); }
    }
    private void closeDrawer() { drawerOpen = false; drawerFromBack = false; placeDrawer(true); }
    private void closeDrawerNow() { drawerOpen = false; drawerFromBack = false; placeDrawer(false); }
    private void placeDrawer(boolean animate) {
        if (drawer == null || scrim == null) return;
        ViewGroup.LayoutParams params = drawer.getLayoutParams(); int width = drawerWidth();
        if (params != null && params.width != width) { params.width = width; drawer.setLayoutParams(params); }
        float target = drawerOpen ? 0 : -width - ui.dp(16);
        drawer.animate().cancel(); scrim.animate().cancel();
        if (drawerOpen) scrim.setVisibility(View.VISIBLE);
        if (!animate) { drawer.setTranslationX(target); scrim.setAlpha(drawerOpen ? 1 : 0); if (!drawerOpen) scrim.setVisibility(View.GONE); drawer.setVisibility(drawerOpen ? View.VISIBLE : View.INVISIBLE); return; }
        drawer.setVisibility(View.VISIBLE);
        drawer.animate().translationX(target).setDuration(220).setInterpolator(new android.view.animation.DecelerateInterpolator(1.6f))
                .withEndAction(() -> { if (!drawerOpen && drawer != null) drawer.setVisibility(View.INVISIBLE); }).start();
        scrim.animate().alpha(drawerOpen ? 1 : 0).setDuration(220).withEndAction(() -> { if (!drawerOpen && scrim != null) scrim.setVisibility(View.GONE); }).start();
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
                        dragging = true; drawer.setVisibility(View.VISIBLE); scrim.setVisibility(View.VISIBLE); hideKeyboard(); return true;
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
        prompt(t("添加电脑目录", "Add computer folder"), t("电脑上的现有绝对路径，例如 /Users/you/project", "Existing absolute computer path, e.g. /Users/you/project"), "", path -> {
            ApiClient client = api;
            call(() -> client.send("POST", "/api/projects", object("root_path", path)), value -> {
                project = value; expandedProjects.add(s(value, "id")); loadHome(); loadConversations(s(value, "id"));
            }, error -> displayError(error, true));
        });
    }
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
        saveDraft(); stopStream(); main.removeCallbacks(poll); closeDetail(); chat = null; refreshing = false; inChat = false; conversation = null; navigation++;
        if (api != null) drafts.setLastView(api.origin(), null);
        showShell();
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
        if (!panel.isEmpty()) { closePanel(); return; }
        if (drawerOpen) { if (drawerFromBack || !inChat) moveTaskToBack(true); else closeDrawer(); return; }
        openDrawer(true);
    }
    @android.annotation.SuppressLint("GestureBackNavigation") // API 33+ uses OnBackInvokedCallback above; legacy callback is API 26–32 only.
    @Override public void onBackPressed() { if (Build.VERSION.SDK_INT < 33) goBack(); else super.onBackPressed(); }
    @Override protected void onResume() {
        super.onResume(); foreground = true; maybeAutoRestore();
        if (api != null) {
            if (inChat && chat != null) { refreshScope(true); startStream(); schedulePoll(); }
            else if (!connecting && panel.isEmpty()) loadHome();
        }
    }
    @Override protected void onPause() {
        saveDraft(); foreground = false; main.removeCallbacks(poll); stopStream();
        main.removeCallbacks(renderQueued); renderScheduled = false; super.onPause();
    }
    @Override protected void onSaveInstanceState(Bundle out) {
        saveDraft(); out.putBoolean("connected", api != null); out.putBoolean("chat", inChat);
        out.putBoolean("team", team);
        out.putString("project", project == null ? "" : s(project, "id")); out.putString("conversation", conversation == null ? "" : s(conversation, "id")); out.putString("bot", botId); super.onSaveInstanceState(out);
    }
    @Override protected void onDestroy() {
        synchronized (credentialGate) { destroyed = true; sessionEpoch++; }
        if (connectionDialog != null) { connectionDialog.dismiss(); connectionDialog = null; }
        closeDetail(); closePendingLogin(); stopStream(); if (api != null) api.close();
        main.removeCallbacksAndMessages(null); worker.shutdownNow();
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback);
        super.onDestroy();
    }

    // ---------------------------------------------------------------- Chat surface

    private void enterChat(JSONObject selected, JSONObject selectedConversation, boolean isDirect, String employee) {
        enterChat(selected, selectedConversation, isDirect, employee, null);
    }
    private void enterChat(JSONObject selected, JSONObject selectedConversation, boolean isDirect, String employee, Boolean selectedTeam) {
        saveDraft(); composer = null; project = selected; conversation = selectedConversation; direct = isDirect; inChat = true; navigation++;
        panel = ""; closeDetail(); expandedMembers.clear();
        team = !isDirect && (selectedTeam == null ? !s(selected, "mode").equals("direct") : selectedTeam);
        botId = employee.isEmpty() ? s(selected, team ? "leader_employee_id" : "default_employee_id") : employee;
        if (botId.isEmpty() && bots.length() > 0) botId = s(bots.optJSONObject(0), "id");
        // Explicit navigation re-establishes sync that had stopped (failed or oversized), like reopening on desktop.
        if (chat == null || !chat.project.equals(s(selected, "id")) || chat.streamLimited || connectionPolicy.state() == ConnectionPolicy.State.FAILED) {
            stopStream(); connectionPolicy.reset(); scopeEpoch++; refreshing = false; chat = new ChatState(s(selected, "id"));
        }
        if (!isDirect) { expandedProjects.add(s(selected, "id")); conversations = projectConversations.getOrDefault(s(selected, "id"), conversations); }
        draftKey = DraftStore.key(api.origin(), s(project, "id"), direct ? "bot:" + botId : s(conversation, "id"));
        drafts.setLastView(api.origin(), object("project", s(project, "id"), "conversation", direct ? "" : s(conversation, "id"), "bot", botId, "team", team));
        if (drawerOpen) closeDrawerNow();
        showShell(); refreshScope(true); startStream();
    }
    private void chatSurface(LinearLayout shell) {
        FrameLayout stage = new FrameLayout(this);
        messageScroll = new ScrollView(this); messageScroll.setFillViewport(true); messageScroll.setClipToPadding(false);
        messageScroll.setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(12));
        timeline = ui.column(0); messageScroll.addView(timeline, new ScrollView.LayoutParams(-1, -2));
        messageScroll.setOnScrollChangeListener((view, x, y, oldX, oldY) -> { if (nearBottom()) newMessages.setVisibility(View.GONE); });
        stage.addView(messageScroll, new FrameLayout.LayoutParams(-1, -1));
        newMessages = ui.single(t("有新消息 ↓", "New messages ↓"), 12.5f, ui.ink); newMessages.setPadding(ui.dp(14), ui.dp(8), ui.dp(14), ui.dp(8));
        ui.press(newMessages, ui.outline(ui.card, ui.borderMedium, 18), 18); newMessages.setElevation(ui.dp(3)); newMessages.setVisibility(View.GONE);
        newMessages.setOnClickListener(view -> { messageScroll.smoothScrollTo(0, timeline.getHeight()); newMessages.setVisibility(View.GONE); });
        FrameLayout.LayoutParams pill = new FrameLayout.LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL); pill.bottomMargin = ui.dp(10);
        stage.addView(newMessages, pill);
        shell.addView(stage, new LinearLayout.LayoutParams(-1, 0, 1));

        LinearLayout dock = ui.column(0); dock.setPadding(ui.dp(10), ui.dp(4), ui.dp(10), ui.dp(8)); dock.setBackgroundColor(ui.canvas);
        inboxScroll = new ScrollView(this); inboxScroll.setVisibility(View.GONE);
        inbox = ui.column(0); inboxScroll.addView(inbox, new ScrollView.LayoutParams(-1, -2)); dock.addView(inboxScroll, new LinearLayout.LayoutParams(-1, -2));
        teamStrip = ui.row(); teamStrip.setPadding(ui.dp(12), ui.dp(4), ui.dp(4), ui.dp(4)); teamStrip.setVisibility(View.GONE);
        teamStrip.addView(ui.dot(ui.emerald, 7, true));
        teamLabel = ui.single("", 12.5f, ui.muted); teamLabel.setPadding(ui.dp(8), 0, ui.dp(8), 0); teamStrip.addView(teamLabel, new LinearLayout.LayoutParams(0, -2, 1));
        stopButton = ui.single(t("停止", "Stop"), 13, ui.rose); stopButton.setTypeface(NativeUi.medium()); stopButton.setGravity(Gravity.CENTER);
        stopButton.setPadding(ui.dp(10), 0, ui.dp(12), 0); stopButton.setCompoundDrawablePadding(ui.dp(5)); ui.setStartIcon(stopButton, "stop", ui.rose, 14);
        ui.press(stopButton, ui.outline(0, NativeUi.alpha(ui.rose, .55f), 9), 9); stopButton.setOnClickListener(view -> stopCurrent());
        stopButton.setContentDescription(t("停止此会话的执行", "Stop work in this chat"));
        teamStrip.addView(stopButton, new LinearLayout.LayoutParams(-2, ui.dp(34)));
        dock.addView(teamStrip, new LinearLayout.LayoutParams(-1, -2));

        LinearLayout island = ui.column(0); island.setBackground(ui.outline(ui.card, ui.borderMedium, 18)); island.setPadding(ui.dp(12), ui.dp(8), ui.dp(8), ui.dp(6));
        composer = new EditText(this); composer.setBackground(null); composer.setTextColor(ui.ink); composer.setHintTextColor(ui.dim); composer.setTextSize(15.5f);
        composer.setHint(direct ? t("发消息给 ", "Message ") + name(botId) + "…" : t("描述目标，团队会在电脑上协作…", "Describe the goal; your team works on the computer…"));
        composer.setPadding(ui.dp(4), ui.dp(6), ui.dp(4), ui.dp(6)); composer.setSaveEnabled(false);
        composer.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS); composer.setFilters(new InputFilter[]{new InputFilter.LengthFilter(50000)});
        composer.setSingleLine(false); composer.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        composer.setMinLines(1); composer.setMaxLines(6); composer.setGravity(Gravity.TOP | Gravity.START);
        composer.setImeOptions(EditorInfo.IME_FLAG_NO_EXTRACT_UI); composer.setContentDescription(t("消息输入框", "Message input"));
        composer.setText(drafts.get(draftKey));
        composer.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { saveDraft(); updateComposer(); }
            @Override public void afterTextChanged(Editable text) {}
        });
        island.addView(composer, new LinearLayout.LayoutParams(-1, -2));
        LinearLayout bar = ui.row(); bar.setPadding(0, ui.dp(2), 0, 0);
        ImageView plus = ui.iconButton("plus", t("工作区工具", "Workspace tools"), this::attachMenu); plus.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(38), ui.dp(38)));
        plus.setPadding(ui.dp(9), ui.dp(9), ui.dp(9), ui.dp(9)); bar.addView(plus);
        targetButton = ui.chip("", "bot", this::chooseTarget); targetButton.setContentDescription(t("对话对象", "Conversation target"));
        LinearLayout.LayoutParams targetParams = new LinearLayout.LayoutParams(-2, ui.dp(34)); bar.addView(targetButton, targetParams);
        modelChip = ui.chip("", null, this::modelInfo); modelChip.setTextColor(ui.dim); modelChip.setContentDescription(t("模型", "Model"));
        bar.addView(modelChip, new LinearLayout.LayoutParams(0, ui.dp(34), 1));
        sendButton = new ImageView(this); sendButton.setImageDrawable(ui.icon("arrow_up", ui.buttonText)); sendButton.setScaleType(ImageView.ScaleType.CENTER_INSIDE);
        sendButton.setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10)); sendButton.setContentDescription(t("发送", "Send"));
        GradientDrawable circle = ui.shape(ui.buttonBg, 21); ui.press(sendButton, circle, 21); sendButton.setOnClickListener(view -> send());
        LinearLayout.LayoutParams sendParams = new LinearLayout.LayoutParams(ui.dp(42), ui.dp(42)); sendParams.leftMargin = ui.dp(6); bar.addView(sendButton, sendParams);
        island.addView(bar);
        dock.addView(island, new LinearLayout.LayoutParams(-1, -2));
        LinearLayout footer = ui.row(); footer.setPadding(ui.dp(10), ui.dp(7), ui.dp(10), 0);
        boolean folder = !s(project, "root_path").isEmpty();
        footer.addView(ui.glyph("folder", ui.dim, 13));
        TextView where = ui.single(folder ? s(project, "name") + " · " + s(project, "root_path") : t("无工作目录 · 点此添加目录", "No working folder · tap to attach"), 11.5f, ui.dim);
        where.setEllipsize(TextUtils.TruncateAt.MIDDLE); where.setPadding(ui.dp(6), 0, 0, 0); footer.addView(where, new LinearLayout.LayoutParams(0, -2, 1));
        ui.press(footer, 0, 8); footer.setOnClickListener(view -> { if (direct) attachProject(); else if (folder) showPanel("files"); });
        dock.addView(footer, new LinearLayout.LayoutParams(-1, ui.dp(26))); workspaceFooter = footer;
        shell.addView(dock, new LinearLayout.LayoutParams(-1, -2));
    }
    private boolean nearBottom() { return timeline == null || timeline.getHeight() - messageScroll.getScrollY() - messageScroll.getHeight() < ui.dp(150); }
    private void attachMenu() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        if (!s(project, "root_path").isEmpty()) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("工作区文件", "Workspace files"), s(project, "root_path"), false, () -> { holder[0].dismiss(); showPanel("files"); }));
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
            content.addView(ui.sheetRow(avatar(leader, 30), t("团队", "Team"), t("由 Leader 协作分派", "Leader coordinates the team"), team, () -> {
                holder[0].dismiss(); team = true; botId = leader.isEmpty() ? botId : leader; rememberTarget(); updateComposer();
            }));
            for (int i = 0; i < bots.length(); i++) {
                JSONObject bot = bots.optJSONObject(i); if (bot == null) continue; String id = s(bot, "id");
                content.addView(ui.sheetRow(avatar(id, 30), name(id), s(bot, "model_id"), !team && botId.equals(id), () -> {
                    holder[0].dismiss(); team = false; botId = id; rememberTarget(); updateComposer();
                }));
            }
        }
        holder[0] = ui.sheet(t("发送给", "Send to"), content, false); holder[0].show();
    }
    private void rememberTarget() {
        if (api != null && inChat && !direct) drafts.setLastView(api.origin(), object("project", s(project, "id"), "conversation", s(conversation, "id"), "bot", botId, "team", team));
    }
    private void modelInfo() {
        JSONObject bot = find(bots, botId);
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(20), ui.dp(4), ui.dp(20), ui.dp(16));
        LinearLayout row = ui.row(); row.addView(avatar(botId, 40));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, 0, 0);
        labels.addView(ui.strong(name(botId), 16)); TextView model = ui.single(s(bot, "model_id").isEmpty() ? t("未设置模型", "No model set") : s(bot, "model_id"), 13, ui.muted); model.setPadding(0, ui.dp(3), 0, 0); labels.addView(model);
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1)); content.addView(row); ui.gap(content, 14);
        String thinking = s(bot, "thinking_level");
        content.addView(infoLine(t("推理强度", "Reasoning"), thinking.isEmpty() ? t("默认", "Default") : thinking));
        if (!s(bot, "provider_id").isEmpty()) content.addView(infoLine("Provider", s(bot, "provider_id")));
        ui.gap(content, 10);
        TextView hint = ui.text(t("模型、推理和权限在电脑端设置，只影响后续任务。", "Models, reasoning and permissions are configured on the computer and apply to later tasks."), 12.5f, ui.dim);
        content.addView(hint);
        ui.sheet(team && !direct ? t("团队 · Leader 模型", "Team · Leader model") : t("模型", "Model"), content, false).show();
    }
    private View infoLine(String key, String value) {
        LinearLayout row = ui.row(); row.setPadding(0, ui.dp(6), 0, ui.dp(6));
        TextView k = ui.single(key, 13, ui.dim); row.addView(k, new LinearLayout.LayoutParams(ui.dp(96), -2));
        TextView v = ui.text(value, 13.5f, ui.ink); row.addView(v, new LinearLayout.LayoutParams(0, -2, 1)); return row;
    }
    private void chatMenu() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
        content.addView(ui.sheetRow(ui.glyph("refresh", ui.muted, 20), t("刷新对话", "Refresh conversation"), null, false, () -> { holder[0].dismiss(); refreshScope(true); startStream(); }));
        if (!s(project, "root_path").isEmpty()) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("项目文件", "Project files"), s(project, "name"), false, () -> { holder[0].dismiss(); showPanel("files"); }));
        if (direct) content.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), t("添加工作目录", "Attach working folder"), null, false, () -> { holder[0].dismiss(); attachProject(); }));
        else {
            content.addView(ui.sheetRow(ui.glyph("chat", ui.muted, 20), t("新建会话", "New conversation"), null, false, () -> { holder[0].dismiss(); newConversation(); }));
            content.addView(ui.sheetRow(ui.glyph("pencil", ui.muted, 20), t("重命名 / 归档", "Rename / archive"), null, false, () -> { holder[0].dismiss(); conversationActions(conversation); }));
        }
        holder[0] = ui.sheet(direct ? name(botId) : s(conversation, "title"), content, false); holder[0].show();
    }
    private void attachProject() {
        if (projects.length() == 0) { toast(t("请先在侧栏添加电脑目录。", "Add a computer folder in the sidebar first.")); return; }
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(4), 0, ui.dp(8)); Dialog[] holder = new Dialog[1];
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
    private void send() {
        if (api == null || composer == null || sending) return;
        String text = composer.getText().toString(); if (text.trim().isEmpty()) return;
        if (text.startsWith("/compact")) { showNotice(t("原生端暂不执行压缩命令，请在电脑端使用 /compact。", "Use /compact on the computer; native compact is not available yet."), true); return; }
        ApiClient client = api; ChatState selected = chat; String key = draftKey;
        TaskCommands.Request command = TaskCommands.create(selected.project, s(conversation, "id"), botId, direct, team, text);
        sending = true; updateComposer();
        call(() -> executeTaskCommand(client, command), value -> {
            sending = false;
            // Only clear the exact submitted draft, not text typed while awaiting the reply.
            if (composer != null && key.equals(draftKey) && composer.getText().toString().equals(text)) composer.setText("");
            else if (drafts.get(key).equals(text)) drafts.put(key, "");
            if (chat == selected) { selected.tasks.put(s(value, "id"), value); renderMessages(true); refreshScope(true); }
            updateComposer();
        }, error -> { sending = false; updateComposer(); displayError(error, true); if (chat == selected) refreshScope(true); });
    }
    private void updateComposer() {
        if (!inChat || composer == null || sendButton == null) return;
        sendButton.setEnabled(!sending && composer.length() > 0 && api != null); sendButton.setAlpha(sendButton.isEnabled() ? 1f : .35f);
        String target = team && !direct ? t("团队", "Team") : name(botId);
        targetButton.setText(target);
        targetButton.setCompoundDrawablesRelative(avatarIcon(team && !direct ? s(project, "leader_employee_id") : botId), null, direct ? null : chevron(), null);
        String model = s(find(bots, team && !direct && !s(project, "leader_employee_id").isEmpty() ? s(project, "leader_employee_id") : botId), "model_id");
        modelChip.setText(model); modelChip.setVisibility(model.isEmpty() ? View.INVISIBLE : View.VISIBLE);
        List<JSONObject> active = chat == null ? new ArrayList<>() : chat.active(s(conversation, "id"), botId, direct);
        teamStrip.setVisibility(active.isEmpty() ? View.GONE : View.VISIBLE); stopButton.setEnabled(!pendingActions.contains("stop"));
        stopButton.setAlpha(stopButton.isEnabled() ? 1f : .5f);
        if (!active.isEmpty()) {
            String phase = "";
            for (JSONObject task : active) if (s(task, "parent_id").isEmpty()) phase = phaseLabel(s(task, "phase"), s(task, "status"));
            teamLabel.setText(direct || !team && active.size() == 1 ? name(botId) + " · " + (phase.isEmpty() ? t("执行中", "Working") : phase)
                    : t("团队执行中 · ", "Team working · ") + active.size() + t(" 项", active.size() == 1 ? " task" : " tasks"));
        }
    }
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
            case "run_slot_queue": return t("排队等待执行位", "Queued for a run slot");
            case "waiting_question": case "question": return t("等待你的回答", "Waiting for your answer");
            case "waiting_approval": return t("等待授权", "Waiting for approval");
            default: return status.equals("pending") ? t("等待执行", "Queued") : "";
        }
    }
    private void stopCurrent() {
        if (api == null || chat == null || pendingActions.contains("stop")) return;
        if (chat.active(s(conversation, "id"), botId, direct).isEmpty()) return;
        ApiClient client = api; ChatState selected = chat;
        List<TaskCommands.TaskScope> history = new ArrayList<>();
        for (JSONObject task : selected.tasks.values()) history.add(new TaskCommands.TaskScope(s(task, "project_id"),
                s(task, "conversation_id"), s(task, "parent_id"), s(task, "mode"), !task.isNull("loop")));
        TaskCommands.Request command = TaskCommands.stop(selected.project, s(conversation, "id"), botId, direct, history);
        pendingActions.add("stop"); updateComposer();
        call(() -> executeTaskCommand(client, command), result -> {
            pendingActions.remove("stop"); if (chat == selected) refreshScope(true); updateComposer();
        }, error -> {
            pendingActions.remove("stop"); updateComposer(); displayError(error, true);
            // A 409 may mean every target was interrupted but cleanup is incomplete.
            // Read the actual state; never replay the stop or fall back to per-task cancels.
            if (chat == selected) refreshScope(true);
        });
    }
    private JSONObject executeTaskCommand(ApiClient client, TaskCommands.Request command) throws java.io.IOException {
        return command.execute((method, path, payload) -> client.send(method, path, new JSONObject(payload)));
    }
    private void refreshScope(boolean force) {
        if (!foreground || destroyed || api == null || chat == null || refreshing
                || (!force && System.currentTimeMillis() - lastRefresh < connectionPolicy.pollDelay(scopeRunning()))) return;
        ApiClient client = api; ChatState selected = chat; boolean noDirectory = s(project, "root_path").isEmpty();
        refreshing = true; lastRefresh = System.currentTimeMillis();
        schedulePoll();
        call(() -> new JSONArray[]{client.getArray("/api/tasks?project_id=" + q(selected.project)),
                noDirectory ? new JSONArray() : client.getArray("/api/permissions?project_id=" + q(selected.project)), client.getArray("/api/questions?project_id=" + q(selected.project))}, values -> {
            if (chat != selected) return;
            refreshing = false; selected.tasks(values[0]); selected.permissions.clear(); selected.questions.clear();
            for (int i = 0; i < values[1].length(); i++) { JSONObject value = values[1].optJSONObject(i); if (value != null) selected.permissions.put(s(value, "id"), value); }
            for (int i = 0; i < values[2].length(); i++) { JSONObject value = values[2].optJSONObject(i); if (value != null) selected.questions.put(s(value, "id"), value); }
            if (inChat) { renderMessages(false); renderInbox(); refreshDetail(); } schedulePoll();
        }, error -> { if (chat != selected) return; refreshing = false; displayError(error, false); schedulePoll(); });
    }
    private boolean scopeRunning() { return chat != null && !chat.active(s(conversation, "id"), botId, direct).isEmpty(); }
    private void schedulePoll() {
        main.removeCallbacks(poll);
        if (foreground && !destroyed && api != null && inChat && chat != null)
            main.postDelayed(poll, Math.max(1000, lastRefresh + connectionPolicy.pollDelay(scopeRunning()) - System.currentTimeMillis()));
    }
    private void stopStream() {
        streamEpoch++; streamRunning = false; connectionPolicy.pause();
        if (streamReconnect != null) { main.removeCallbacks(streamReconnect); streamReconnect = null; }
        if (api != null) api.cancelStreams();
    }
    private void updateStreamStatus() {
        if (!inChat || chatStatus == null) return;
        String scope = direct ? (s(project, "root_path").isEmpty() ? t("单聊", "Direct chat") : s(project, "name")) : s(project, "name");
        int color;
        switch (connectionPolicy.state()) {
            case LIVE: chatStatus.setText(scope + " · " + t("已连接 · 实时同步", "Connected · Live")); color = ui.emerald; break;
            case FAILED: chatStatus.setText(scope + " · " + t("实时同步失败 · 请检查连接", "Live sync failed · Check connection")); color = ui.rose; break;
            case RECONNECTING: chatStatus.setText(scope + " · " + t("连接中断 · 正在重连", "Disconnected · Reconnecting")); color = ui.amber; break;
            default: chatStatus.setText(scope + " · " + t("正在同步…", "Syncing…")); color = ui.dim;
        }
        if (statusDot != null) statusDot.setBackground(ui.shape(color, 6));
    }
    private void startStream() {
        if (api == null || chat == null || !foreground || destroyed || streamRunning || streamReconnect != null) return;
        if (chat.streamLimited) { showStreamLimit(); return; }
        if (connectionPolicy.state() == ConnectionPolicy.State.FAILED) { updateStreamStatus(); return; }
        streamRunning = true; connectionPolicy.starting(); updateStreamStatus();
        final int epoch = streamEpoch, session = sessionEpoch; ApiClient client = api; ChatState selected = chat; long after = selected.cursor;
        Thread stream = new Thread(() -> {
            try {
                client.stream("/api/events?project_id=" + q(selected.project) + "&after_id=" + after, after, (id, type, data) -> {
                    if (epoch != streamEpoch || session != sessionEpoch || destroyed) throw new java.io.InterruptedIOException("Stream replaced");
                    if (type.equals("stream_ready")) {
                        main.post(() -> {
                            if (epoch != streamEpoch || session != sessionEpoch || destroyed || !foreground || chat != selected) return;
                            connectionPolicy.ready(); updateStreamStatus(); refreshScope(true); schedulePoll();
                        }); return;
                    }
                    JSONObject event = new JSONObject(data);
                    main.post(() -> {
                        if (epoch != streamEpoch || chat != selected || destroyed) return;
                        selected.event(event);
                        if (inChat && !renderScheduled) { renderScheduled = true; main.postDelayed(renderQueued, 80); }
                        String eventType = s(event, "type");
                        if (eventType.startsWith("question_") || eventType.startsWith("permission_")) refreshScope(true);
                        else if (eventType.startsWith("task_")) refreshScope(false);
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
        if (inChat && chatStatus != null) { chatStatus.setText(t("同步已暂停 · 事件过大", "Sync paused · Event too large")); if (statusDot != null) statusDot.setBackground(ui.shape(ui.amber, 6)); }
        showNotice(t("某条事件超过手机端 1 MiB 限制，实时同步已暂停；历史可能不完整，请在电脑端查看。任务状态和授权仍会轮询更新。", "An event exceeds the mobile 1 MiB limit. Live sync is paused; history may be incomplete. View it on the computer. Task state and approvals still refresh."), true);
    }

    // ---------------------------------------------------------------- Timeline

    private void renderMessages(boolean forceBottom) {
        if (!inChat || timeline == null || chat == null) return;
        boolean bottom = forceBottom || nearBottom();
        int oldY = messageScroll.getScrollY(), oldHeight = timeline.getHeight();
        List<ChatState.Message> messages = chat.messages(s(conversation, "id"), botId, direct);
        Set<String> wanted = new HashSet<>(); int index = 0;
        for (ChatState.Message message : messages) {
            wanted.add(message.key); MessageRow row = messageRows.get(message.key);
            if (row == null) { row = new MessageRow(message); messageRows.put(message.key, row); }
            row.update(message);
            if (timeline.indexOfChild(row.root) != index) { if (row.root.getParent() != null) ((ViewGroup) row.root.getParent()).removeView(row.root); timeline.addView(row.root, index); }
            index++;
        }
        for (String key : new ArrayList<>(messageRows.keySet())) if (!wanted.contains(key)) { timeline.removeView(messageRows.remove(key).root); }
        View placeholder = timeline.findViewWithTag("empty");
        if (messages.isEmpty() && placeholder == null) timeline.addView(emptyChat());
        else if (!messages.isEmpty() && placeholder != null) timeline.removeView(placeholder);
        messageScroll.post(() -> {
            if (!inChat || timeline == null) return;
            if (bottom) messageScroll.fullScroll(View.FOCUS_DOWN);
            else { messageScroll.scrollTo(0, oldY); if (timeline.getHeight() > oldHeight + ui.dp(8)) newMessages.setVisibility(View.VISIBLE); }
        });
        updateComposer();
    }
    private View emptyChat() {
        LinearLayout welcome = ui.column(20); welcome.setTag("empty"); welcome.setGravity(Gravity.CENTER); ui.gap(welcome, 48);
        if (direct) welcome.addView(avatar(botId, 56));
        else {
            LinearLayout lineup = ui.row(); lineup.setGravity(Gravity.CENTER);
            for (int i = 0; i < Math.min(5, bots.length()); i++) { BotAvatar view = avatar(s(bots.optJSONObject(i), "id"), 34); LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(ui.dp(34), ui.dp(34)); p.setMargins(ui.dp(2), 0, ui.dp(2), 0); lineup.addView(view, p); }
            welcome.addView(lineup);
        }
        ui.gap(welcome, 18);
        TextView title = ui.strong(direct ? name(botId) : t("从一个想法开始", "Start with an idea"), 20); title.setGravity(Gravity.CENTER); welcome.addView(title); ui.gap(welcome, 8);
        TextView hint = ui.text(direct ? t("直接与 Bot 对话，需要项目工具时再添加目录。", "Chat with a Bot. Attach a folder when you need project tools.") : t("描述目标，团队会在电脑上协作完成。", "Describe your goal. Your team works on the computer."), 14, ui.muted);
        hint.setGravity(Gravity.CENTER); welcome.addView(hint);
        return welcome;
    }
    private String clock(String iso) {
        if (iso == null || iso.isEmpty()) return "";
        try {
            ZonedDateTime time = OffsetDateTime.parse(iso).atZoneSameInstant(ZoneId.systemDefault());
            return time.format(DateTimeFormatter.ofPattern(time.toLocalDate().equals(LocalDate.now()) ? "HH:mm" : "MM-dd HH:mm", Locale.getDefault()));
        } catch (Exception ignored) { return ""; }
    }
    private final class MessageRow {
        final LinearLayout root;
        final boolean user;
        LinearLayout body, footer, content; FrameLayout clip; View fade; TextView author, time, state, userText, details, expand; BotAvatar face; View runningDot;
        ChatState.Message message;
        String previous = "\u0000", previousEmployee = "";
        MessageRow(ChatState.Message value) {
            user = value.user;
            root = ui.column(0); root.setLayoutParams(new LinearLayout.LayoutParams(-1, -2));
            if (user) buildUser(value); else buildBot(value);
            message = value;
        }
        private void buildUser(ChatState.Message value) {
            root.setPadding(0, ui.dp(4), 0, ui.dp(18));
            LinearLayout bubble = ui.column(0); boolean side = direct;
            bubble.setPadding(ui.dp(13), ui.dp(9), ui.dp(13), ui.dp(10));
            if (side) { GradientDrawable shape = new GradientDrawable(); shape.setColor(ui.active); float r = ui.dp(16), small = ui.dp(5); shape.setCornerRadii(new float[]{r, r, r, r, small, small, r, r}); bubble.setBackground(shape); }
            else bubble.setBackground(ui.outline(ui.dark ? ui.cardSubtle : ui.card, ui.borderSubtle, 10));
            LinearLayout meta = ui.row(); author = ui.single(t("你", "You"), 11, ui.dim); meta.addView(author, new LinearLayout.LayoutParams(0, -2, 1));
            time = ui.single("", 11, ui.dim); meta.addView(time); bubble.addView(meta);
            userText = ui.text("", 15, ui.ink); userText.setTextIsSelectable(true); userText.setLineSpacing(0, 1.4f); userText.setPadding(0, ui.dp(4), 0, 0); bubble.addView(userText);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(side ? -2 : -1, -2); params.gravity = side ? Gravity.END : Gravity.CENTER_HORIZONTAL;
            if (side) params.leftMargin = ui.dp(44);
            bubble.setOnLongClickListener(view -> { copy(message.text); return true; });
            root.addView(bubble, params);
        }
        private void buildBot(ChatState.Message value) {
            root.setPadding(value.member ? ui.dp(12) : 0, 0, 0, ui.dp(20));
            content = ui.column(0);
            if (value.member) content.setPadding(ui.dp(12), ui.dp(2), 0, ui.dp(2));
            LinearLayout header = ui.row();
            face = avatar(value.employee, 24); header.addView(face);
            author = ui.single("", 13, ui.ink); author.setTypeface(NativeUi.medium()); author.setPadding(ui.dp(8), 0, ui.dp(8), 0);
            header.addView(author, new LinearLayout.LayoutParams(-2, -2));
            runningDot = ui.dot(ui.emerald, 6, true); header.addView(runningDot);
            state = ui.single("", 11.5f, ui.dim); state.setPadding(ui.dp(5), 0, ui.dp(6), 0); header.addView(state, new LinearLayout.LayoutParams(0, -2, 1));
            time = ui.single("", 11, ui.dim); header.addView(time);
            content.addView(header);
            clip = new FrameLayout(MainActivity.this);
            body = ui.column(0); body.setPadding(0, ui.dp(7), 0, 0);
            clip.addView(body, new FrameLayout.LayoutParams(-1, -2));
            fade = new View(MainActivity.this);
            fade.setBackground(new GradientDrawable(GradientDrawable.Orientation.TOP_BOTTOM, new int[]{NativeUi.alpha(ui.canvas, 0f), ui.canvas}));
            fade.setVisibility(View.GONE); clip.addView(fade, new FrameLayout.LayoutParams(-1, ui.dp(72), Gravity.BOTTOM));
            content.addView(clip, new LinearLayout.LayoutParams(-1, -2));
            expand = ui.single(t("展开全文", "Show full reply"), 12.5f, ui.accent); expand.setPadding(0, ui.dp(6), ui.dp(12), ui.dp(4)); expand.setVisibility(View.GONE);
            expand.setOnClickListener(view -> { expandedMembers.add(message.key); applyClamp(); }); content.addView(expand);
            footer = ui.row(); footer.setPadding(0, ui.dp(2), 0, 0);
            details = ui.chip("", null, () -> { if (message != null) activityDetails(message.key); }); details.setTextColor(ui.dim); details.setTextSize(12);
            details.setPadding(ui.dp(6), 0, ui.dp(8), 0); footer.addView(details, new LinearLayout.LayoutParams(-2, ui.dp(32)));
            footer.addView(ui.flex());
            ImageView copyButton = ui.iconButton("copy", t("复制消息", "Copy message"), () -> { if (message != null) copy(message.text); });
            copyButton.setLayoutParams(new LinearLayout.LayoutParams(ui.dp(36), ui.dp(32))); copyButton.setPadding(ui.dp(9), ui.dp(7), ui.dp(9), ui.dp(7)); footer.addView(copyButton);
            content.addView(footer);
            if (value.member) {
                LinearLayout frame = ui.row(); frame.setGravity(Gravity.TOP);
                View rule = new View(MainActivity.this); rule.setBackground(ui.shape(NativeUi.alpha(tint(value.employee), .55f), 2));
                frame.addView(rule, new LinearLayout.LayoutParams(ui.dp(2), -1)); frame.addView(content, new LinearLayout.LayoutParams(0, -2, 1));
                root.addView(frame, new LinearLayout.LayoutParams(-1, -2));
            } else root.addView(content, new LinearLayout.LayoutParams(-1, -2));
        }
        void update(ChatState.Message value) {
            message = value;
            if (user) {
                time.setText(clock(value.time));
                if (!value.text.equals(previous)) { userText.setText(value.text); previous = value.text; }
                return;
            }
            if (!value.employee.equals(previousEmployee)) { face.setRole(role(value.employee)); previousEmployee = value.employee; }
            author.setText(name(value.employee));
            boolean live = !ChatState.terminal(value.status);
            runningDot.setVisibility(live ? View.VISIBLE : View.GONE);
            String phase = value.run != null && !value.run.phase.isEmpty() ? phaseLabel(value.run.phase, value.status) : "";
            state.setText(live ? (phase.isEmpty() ? statusLabel(value.status) : phase) : value.status.equals("completed") ? "" : statusLabel(value.status));
            state.setTextColor(value.status.equals("failed") ? ui.rose : live ? ui.emerald : ui.dim);
            time.setText(clock(value.time));
            String shown = value.text.isEmpty() ? (live ? t("正在处理…", "Working…") : "") : value.text;
            if (!shown.equals(previous)) {
                body.removeAllViews();
                if (value.text.isEmpty()) { TextView working = ui.text(shown, 14.5f, ui.dim); if (!shown.isEmpty()) body.addView(working); }
                else body.addView(MessageText.render(ui, value.text, 15, ui.ink, MainActivity.this::openLink));
                previous = shown;
                applyClamp();
            }
            body.setVisibility(shown.isEmpty() ? View.GONE : View.VISIBLE);
            ChatState.Run run = value.run; StringBuilder summary = new StringBuilder();
            if (run != null && run.thinking.length() > 0) summary.append(t("思考", "Thinking"));
            if (run != null && !run.tools.isEmpty()) { if (summary.length() > 0) summary.append(" · "); summary.append(run.tools.size()).append(t(" 项操作", run.tools.size() == 1 ? " operation" : " operations")); }
            if (run != null && run.truncated) summary.append(t(" · 预览已截断", " · Preview truncated"));
            details.setVisibility(summary.length() == 0 ? View.GONE : View.VISIBLE);
            details.setText(summary); ui.setEndIcon(details, "chevron_right", ui.dim, 13);
            details.setContentDescription(t("执行详情 · ", "Execution details · ") + summary);
        }
        /** Long member replies keep a bounded height with a fade and an explicit expand, like desktop. */
        void applyClamp() {
            if (message == null || !message.member) return;
            clip.post(() -> {
                body.measure(View.MeasureSpec.makeMeasureSpec(Math.max(1, clip.getWidth()), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                boolean clamp = !expandedMembers.contains(message.key) && body.getMeasuredHeight() > ui.dp(456);
                ViewGroup.LayoutParams params = clip.getLayoutParams(); int height = clamp ? ui.dp(360) : -2;
                if (params.height != height) { params.height = height; clip.setLayoutParams(params); }
                fade.setVisibility(clamp ? View.VISIBLE : View.GONE); expand.setVisibility(clamp ? View.VISIBLE : View.GONE);
            });
        }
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
        for (ChatState.Message message : chat.messages(s(conversation, "id"), botId, direct)) if (message.key.equals(key)) return message;
        return null;
    }
    private void activityDetails(String key) {
        ChatState.Message message = findMessage(key); if (message == null) return;
        closeDetail();
        detailKey = key; detailBody = ui.column(0); detailBody.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(20));
        detailSheet = ui.sheet(t("执行详情", "Execution details"), detailBody, true);
        detailSheet.setOnDismissListener(dialog -> { detailSheet = null; detailBody = null; detailKey = ""; });
        fillDetail(message); detailSheet.show();
    }
    private void closeDetail() { if (detailSheet != null) { Dialog sheet = detailSheet; detailSheet = null; detailBody = null; detailKey = ""; sheet.dismiss(); } }
    private void refreshDetail() {
        if (detailSheet == null || detailBody == null || detailKey.isEmpty()) return;
        ChatState.Message message = findMessage(detailKey); if (message != null) fillDetail(message);
    }
    private void fillDetail(ChatState.Message message) {
        LinearLayout content = detailBody; content.removeAllViews();
        LinearLayout header = ui.row(); header.addView(avatar(message.employee, 34));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(10), 0, 0, 0);
        labels.addView(ui.strong(name(message.employee), 15));
        TextView status = ui.single(statusLabel(message.status) + (clock(message.time).isEmpty() ? "" : " · " + clock(message.time)), 12, ChatState.terminal(message.status) ? ui.dim : ui.emerald);
        status.setPadding(0, ui.dp(2), 0, 0); labels.addView(status);
        header.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        if (!ChatState.terminal(message.status)) {
            TextView stop = ui.button(t("停止", "Stop"), NativeUi.Kind.DANGER, () -> {
                ApiClient client = api; if (client == null) return;
                call(() -> executeTaskCommand(client, TaskCommands.cancel(message.task, message.runId)), ignored -> refreshScope(true), error -> displayError(error, true));
            });
            ui.setStartIcon(stop, "stop", ui.rose, 14); stop.setCompoundDrawablePadding(ui.dp(5)); stop.setMinHeight(ui.dp(36)); stop.setPadding(ui.dp(10), 0, ui.dp(12), 0);
            stop.setContentDescription(t("停止此任务", "Stop this task"));
            header.addView(stop, new LinearLayout.LayoutParams(-2, ui.dp(36)));
        }
        content.addView(header); ui.gap(content, 12);
        JSONObject task = chat == null ? null : chat.tasks.get(message.task);
        String brief = s(task, "title");
        if (!brief.isEmpty() && message.member) {
            TextView title = ui.text(brief, 13, ui.muted); title.setPadding(ui.dp(12), ui.dp(9), ui.dp(12), ui.dp(9)); title.setBackground(ui.shape(ui.cardSubtle, 9)); title.setMaxLines(4); title.setEllipsize(TextUtils.TruncateAt.END);
            content.addView(title, new LinearLayout.LayoutParams(-1, -2)); ui.gap(content, 10);
        }
        ChatState.Run run = message.run;
        if (run == null || (run.thinking.length() == 0 && run.tools.isEmpty())) {
            TextView none = ui.text(t("此任务暂无可用的执行记录。", "No execution records for this task yet."), 13.5f, ui.dim); none.setPadding(0, ui.dp(10), 0, 0); content.addView(none); return;
        }
        if (run.thinking.length() > 0) content.addView(thinkingRow(run));
        for (Map.Entry<String, JSONObject> entry : run.tools.entrySet()) content.addView(toolRow(run.key + ":" + entry.getKey(), entry.getValue()));
        if (run.truncated) { TextView note = ui.text(t("预览超过手机端上限，已截断；完整记录请在电脑端查看。", "Preview exceeded the mobile limit; see the computer for the full record."), 12, ui.amber); note.setPadding(0, ui.dp(10), 0, 0); content.addView(note); }
    }
    private View thinkingRow(ChatState.Run run) {
        String key = run.key + ":thinking"; boolean open = expandedCalls.contains(key);
        LinearLayout box = ui.column(0); box.setPadding(0, ui.dp(4), 0, ui.dp(4));
        LinearLayout head = ui.row(); head.setMinimumHeight(ui.dp(40));
        head.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 14));
        TextView label = ui.single(t("思考", "Thinking"), 13, ui.muted); label.setTypeface(NativeUi.medium()); label.setPadding(ui.dp(8), 0, 0, 0); head.addView(label);
        ui.press(head, 0, 8); head.setOnClickListener(view -> { if (!expandedCalls.remove(key)) expandedCalls.add(key); refreshDetail(); });
        box.addView(head);
        String text = run.thinking.toString().trim();
        TextView body = ui.text(open ? text : text.replace('\n', ' '), 13, ui.dim); body.setLineSpacing(0, 1.45f); body.setPadding(ui.dp(22), 0, 0, ui.dp(4));
        if (!open) { body.setMaxLines(2); body.setEllipsize(TextUtils.TruncateAt.END); } else body.setTextIsSelectable(true);
        box.addView(body); return box;
    }
    private View toolRow(String key, JSONObject tool) {
        boolean open = expandedCalls.contains(key), running = s(tool, "type").equals("tool_execution_start"), failed = tool.optBoolean("isError");
        JSONObject args = tool.optJSONObject("args"); String name = s(tool, "toolName");
        String target = s(args, "command"); if (target.isEmpty()) target = s(args, "path"); if (target.isEmpty()) target = s(args, "pattern");
        if (target.isEmpty()) target = s(args, "query"); if (target.isEmpty()) target = s(args, "title");
        if (target.isEmpty() && (name.equals("read") || name.equals("write") || name.equals("edit"))) target = t("未知文件", "Unknown file");
        LinearLayout box = ui.column(0); box.setBackground(ui.outline(open ? ui.cardSubtle : 0, ui.borderSubtle, 10));
        LinearLayout.LayoutParams boxParams = new LinearLayout.LayoutParams(-1, -2); boxParams.bottomMargin = ui.dp(6); box.setLayoutParams(boxParams);
        LinearLayout head = ui.row(); head.setPadding(ui.dp(10), ui.dp(8), ui.dp(10), ui.dp(8));
        if (running) head.addView(ui.dot(ui.emerald, 7, true), new LinearLayout.LayoutParams(ui.dp(14), ui.dp(7)));
        else head.addView(ui.glyph(failed ? "warning" : "check", failed ? ui.rose : ui.emerald, 14));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(9), 0, ui.dp(6), 0);
        LinearLayout first = ui.row();
        TextView title = ui.single(name.isEmpty() ? t("工具", "Tool") : name, 12.5f, ui.ink); title.setTypeface(NativeUi.medium()); first.addView(title, new LinearLayout.LayoutParams(0, -2, 1));
        JSONObject changes = tool.optJSONObject("changes");
        String trailing = changes != null ? "+" + changes.optLong("added") + " −" + changes.optLong("removed") : tool.has("exitCode") ? "exit " + tool.optInt("exitCode") : "";
        if (!trailing.isEmpty()) { TextView meta = ui.single(trailing, 11.5f, failed ? ui.rose : ui.dim); meta.setTypeface(android.graphics.Typeface.MONOSPACE); first.addView(meta); }
        labels.addView(first);
        if (!target.isEmpty()) {
            TextView detail = ui.mono(target.replace('\n', ' '), 11.5f, ui.dim); detail.setSingleLine(true);
            detail.setEllipsize(s(args, "command").isEmpty() ? TextUtils.TruncateAt.START : TextUtils.TruncateAt.END); detail.setPadding(0, ui.dp(2), 0, 0); labels.addView(detail);
        }
        head.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 13));
        ui.press(head, 0, 10); head.setOnClickListener(view -> { if (!expandedCalls.remove(key)) expandedCalls.add(key); refreshDetail(); });
        box.addView(head);
        if (open) {
            LinearLayout more = ui.column(0); more.setPadding(ui.dp(33), 0, ui.dp(10), ui.dp(10));
            if (args != null) for (String field : new String[]{"command", "path", "pattern", "glob", "query", "title", "assigned_employee_id", "offset", "limit"}) {
                String valueText = s(args, field); if (valueText.isEmpty()) continue;
                TextView k = ui.single(fieldLabel(field), 11, ui.dim); k.setPadding(0, ui.dp(4), 0, ui.dp(2)); more.addView(k);
                TextView v = ui.mono(field.equals("assigned_employee_id") ? name(valueText) : valueText, 12, ui.ink); v.setTextIsSelectable(true); more.addView(v);
            }
            String summary = s(tool, "summary");
            if (!summary.isEmpty()) {
                TextView k = ui.single(t("结果", "Result"), 11, ui.dim); k.setPadding(0, ui.dp(8), 0, ui.dp(3)); more.addView(k);
                HorizontalScrollView scroll = new HorizontalScrollView(this); scroll.setHorizontalScrollBarEnabled(false);
                TextView v = ui.mono(summary.replace("\n[bounded]", "\n…"), 11.5f, ui.muted); v.setTextIsSelectable(true); v.setPadding(ui.dp(10), ui.dp(8), ui.dp(10), ui.dp(8));
                scroll.setBackground(ui.shape(ui.dark ? ui.surface : ui.input, 8)); scroll.addView(v); more.addView(scroll, new LinearLayout.LayoutParams(-1, -2));
            }
            if (tool.optBoolean("outputTruncated") || tool.optBoolean("commandTruncated")) {
                TextView note = ui.text(t("记录不完整：输出或命令超过保存上限。", "Incomplete record: output or command exceeded the stored limit."), 11.5f, ui.dim); note.setPadding(0, ui.dp(8), 0, 0); more.addView(note);
            }
            if (more.getChildCount() == 0) { TextView none = ui.text(t("没有可展示的参数或结果。", "No parameters or result to show."), 12, ui.dim); more.addView(none); }
            box.addView(more);
        }
        return box;
    }
    private String fieldLabel(String field) {
        switch (field) {
            case "command": return t("命令", "Command"); case "path": return t("路径", "Path"); case "pattern": return t("模式", "Pattern");
            case "glob": return "Glob"; case "query": return t("查询", "Query"); case "title": return t("标题", "Title");
            case "assigned_employee_id": return t("成员", "Member"); case "offset": return t("起始行", "Offset"); case "limit": return t("行数", "Limit");
            default: return field;
        }
    }

    // ---------------------------------------------------------------- Inbox: approvals and questions

    private void renderInbox() {
        if (!inChat || chat == null || inbox == null) return;
        List<JSONObject> permissions = new ArrayList<>(), questions = new ArrayList<>();
        for (JSONObject value : chat.permissions.values()) if (s(value, "status").equals("pending") && chat.belongs(chat.tasks.get(s(value, "task_id")), s(conversation, "id"), botId, direct)) permissions.add(value);
        for (JSONObject value : chat.questions.values()) if (s(value, "status").equals("pending") && chat.belongs(chat.tasks.get(s(value, "task_id")), s(conversation, "id"), botId, direct)) questions.add(value);
        String stamp = permissions.toString() + questions.toString() + pendingActions;
        if (stamp.equals(inboxStamp)) return;
        inboxStamp = stamp; inbox.removeAllViews();
        for (JSONObject value : permissions) {
            String id = s(value, "id"); LinearLayout card = inboxCard(ui.amber);
            LinearLayout head = ui.row(); head.addView(ui.glyph("shield", ui.amber, 16));
            TextView title = ui.single(name(s(value, "employee_id")) + t(" 请求授权", " needs approval"), 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); title.setPadding(ui.dp(8), 0, 0, 0);
            head.addView(title, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(head); ui.gap(card, 6);
            TextView capability = ui.mono(s(value, "capability") + " · " + s(value, "resource"), 12, ui.muted); capability.setTextIsSelectable(true); card.addView(capability);
            if (!s(value, "reason").isEmpty()) { TextView reason = ui.text(s(value, "reason"), 13, ui.muted); reason.setPadding(0, ui.dp(4), 0, 0); card.addView(reason); }
            TextView note = ui.text(t("操作以电脑当前账号执行，不是沙箱。", "Runs as the computer account; not a sandbox."), 11, ui.dim); note.setPadding(0, ui.dp(4), 0, 0); card.addView(note);
            ui.gap(card, 10);
            LinearLayout actions = ui.row();
            TextView deny = ui.button(t("拒绝", "Deny"), NativeUi.Kind.SUBTLE, () -> resolvePermission(value, false, false));
            TextView always = ui.button(t("本项目", "Project"), NativeUi.Kind.SUBTLE, () -> confirm(t("持续授权此项目？", "Allow for this project?"), s(value, "capability") + "\n" + t("后续操作将按电脑端的项目策略自动放行，可在电脑设置中撤销。", "Future operations use the saved project policy. Revoke it in computer Settings."), () -> resolvePermission(value, true, true)));
            TextView allow = ui.button(t("允许一次", "Allow once"), NativeUi.Kind.PRIMARY, () -> resolvePermission(value, true, false));
            TextView[] buttons = {deny, always, allow};
            for (int i = 0; i < buttons.length; i++) {
                TextView action = buttons[i]; action.setEnabled(!pendingActions.contains(id)); action.setAlpha(action.isEnabled() ? 1f : .5f); action.setTextSize(13); action.setMinHeight(ui.dp(40));
                action.setPadding(ui.dp(6), 0, ui.dp(6), 0); LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, ui.dp(40), 1); if (i < buttons.length - 1) params.rightMargin = ui.dp(6);
                actions.addView(action, params);
            }
            card.addView(actions); inbox.addView(card);
        }
        for (JSONObject value : questions) {
            String id = s(value, "id"); LinearLayout card = inboxCard(ui.accent);
            LinearLayout head = ui.row(); head.addView(avatar(s(value, "employee_id"), 20));
            TextView title = ui.single(name(s(value, "employee_id")) + t(" 等待你的选择", " is waiting for you"), 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); title.setPadding(ui.dp(8), 0, 0, 0);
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
                ui.press(row, ui.outline(ui.card, ui.borderMedium, 10), 10); row.setEnabled(!pendingActions.contains(id)); row.setAlpha(row.isEnabled() ? 1f : .5f);
                row.setOnClickListener(view -> answer(value, object("choice_index", choice)));
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(6); card.addView(row, params);
            }
            LinearLayout actions = ui.row();
            TextView custom = ui.button(t("自定义回答", "Custom answer"), NativeUi.Kind.GHOST, () -> prompt(t("回答", "Your answer"), "", "", text -> answer(value, object("text", text))));
            TextView cancel = ui.button(t("取消此问题", "Cancel question"), NativeUi.Kind.GHOST, () -> answer(value, object("cancelled", true)));
            custom.setTextColor(ui.accent); cancel.setTextColor(ui.dim); custom.setTextSize(13); cancel.setTextSize(13);
            custom.setEnabled(!pendingActions.contains(id)); cancel.setEnabled(!pendingActions.contains(id));
            actions.addView(custom, new LinearLayout.LayoutParams(0, ui.dp(40), 1)); actions.addView(cancel, new LinearLayout.LayoutParams(0, ui.dp(40), 1));
            card.addView(actions); inbox.addView(card);
        }
        inboxScroll.setVisibility(permissions.isEmpty() && questions.isEmpty() ? View.GONE : View.VISIBLE); resizeInbox();
    }
    private LinearLayout inboxCard(int accent) {
        LinearLayout card = ui.column(0); card.setPadding(ui.dp(14), ui.dp(12), ui.dp(12), ui.dp(12));
        card.setBackground(ui.outline(ui.card, NativeUi.alpha(accent, .55f), 14));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(8); card.setLayoutParams(params);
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
    private void resolvePermission(JSONObject value, boolean allow, boolean persistent) {
        String id = s(value, "id"); if (pendingActions.contains(id) || api == null) return;
        ApiClient client = api; ChatState selected = chat; pendingActions.add(id); renderInbox();
        call(() -> client.send("POST", "/api/permissions/" + q(id) + "/resolve", object("allow", allow, "scope", persistent ? "project" : "once")), result -> {
            pendingActions.remove(id); if (chat == selected) { selected.permissions.remove(id); renderInbox(); refreshScope(true); }
        }, error -> { pendingActions.remove(id); displayError(error, true); if (chat == selected) { renderInbox(); refreshScope(true); } });
    }
    private void answer(JSONObject value, JSONObject result) {
        String id = s(value, "id"); if (pendingActions.contains(id) || api == null) return;
        try { result.put("task_id", s(value, "task_id")).put("run_id", s(value, "run_id")); } catch (Exception impossible) { return; }
        ApiClient client = api; ChatState selected = chat; pendingActions.add(id); renderInbox();
        call(() -> client.send("POST", "/api/questions/" + q(id) + "/answer", result), response -> {
            pendingActions.remove(id); if (chat == selected) { selected.questions.remove(id); renderInbox(); refreshScope(true); }
        }, error -> { pendingActions.remove(id); displayError(error, true); if (chat == selected) { renderInbox(); refreshScope(true); } });
    }

    // ---------------------------------------------------------------- Workbench panels (files, file viewer, settings)

    private void showPanel(String which) { hideKeyboard(); panel = which; navigation++; if (drawerOpen) closeDrawerNow(); renderPanel(); }
    private void closePanel() {
        panel = ""; filePath = ""; navigation++;
        if (panelLayer != null) { panelLayer.removeAllViews(); panelLayer.setVisibility(View.GONE); }
        if (!inChat) showShell();
    }
    private LinearLayout panelFrame(String title, String subtitle, Runnable back, View... actions) {
        panelLayer.removeAllViews(); panelLayer.setVisibility(View.VISIBLE);
        LinearLayout frame = ui.column(0); frame.setBackgroundColor(ui.canvas);
        LinearLayout header = ui.row(); header.setPadding(ui.dp(4), ui.dp(4), ui.dp(4), ui.dp(4)); header.setMinimumHeight(ui.dp(54));
        header.addView(ui.iconButton("chevron_left", t("返回", "Back"), back));
        LinearLayout titles = ui.column(0); titles.setPadding(ui.dp(2), 0, ui.dp(4), 0);
        TextView heading = ui.single(title, 16, ui.ink); heading.setTypeface(NativeUi.medium()); titles.addView(heading);
        if (subtitle != null && !subtitle.isEmpty()) { TextView sub = ui.single(subtitle, 11.5f, ui.dim); sub.setEllipsize(TextUtils.TruncateAt.START); sub.setPadding(0, ui.dp(3), 0, 0); titles.addView(sub); }
        header.addView(titles, new LinearLayout.LayoutParams(0, -2, 1));
        for (View action : actions) header.addView(action);
        frame.addView(header); frame.addView(ui.rule());
        panelLayer.addView(frame, new FrameLayout.LayoutParams(-1, -1));
        return frame;
    }
    private void renderPanel() {
        if (panelLayer == null) return;
        if (panel.equals("settings")) settingsPanel();
        else if (panel.equals("files")) filesPanel();
    }
    private void settingsPanel() {
        LinearLayout frame = panelFrame(t("设置", "Settings"), null, this::closePanel);
        ScrollView scroll = new ScrollView(this); LinearLayout body = ui.column(16); scroll.addView(body); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        body.addView(ui.sectionTitle(t("连接", "Connection")));
        LinearLayout card = settingsCard(body);
        LinearLayout server = ui.row(); server.setPadding(ui.dp(14), ui.dp(12), ui.dp(14), ui.dp(12));
        server.addView(ui.glyph("globe", ui.muted, 20));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, 0, 0);
        labels.addView(ui.strong(t("电脑工作台", "Computer workbench"), 14)); TextView origin = ui.single(api == null ? "" : api.origin(), 12, ui.dim); origin.setPadding(0, ui.dp(3), 0, 0); labels.addView(origin);
        server.addView(labels, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(server); card.addView(ui.rule());
        LinearLayout change = ui.sheetRow(ui.glyph("refresh", ui.muted, 20), t("更换连接", "Change connection"), t("不会停止电脑上的任务，草稿会保留", "Server tasks keep running; drafts are kept"), false,
                () -> confirm(t("更换连接？", "Change connection?"), t("不会停止电脑上的任务，草稿会保留。", "Server tasks keep running. Drafts are preserved."), () -> connectionScreen(null, false)));
        ((LinearLayout.LayoutParams) change.getLayoutParams()).setMargins(0, 0, 0, 0); change.setPadding(ui.dp(14), ui.dp(10), ui.dp(14), ui.dp(10)); ((LinearLayout.LayoutParams) change.getChildAt(0).getLayoutParams()).rightMargin = ui.dp(12);
        card.addView(change);
        body.addView(ui.sectionTitle(t("手机端", "On this phone")));
        LinearLayout about = settingsCard(body);
        TextView text = ui.text(t("消息、项目、授权和提问复用电脑端 API；模型、Provider、技能和长期权限仍在电脑端设置。\nToken 只在本机加密保存，远程不能读取或重置服务器 Token。\n外观跟随系统深浅色。",
                "Messages, projects, approvals and questions use the same server APIs. Configure models, providers, skills and long-term policies on your computer.\nThe Token stays encrypted on this device and cannot be read or reset remotely.\nAppearance follows the system light/dark setting."), 13.5f, ui.muted);
        text.setPadding(ui.dp(14), ui.dp(12), ui.dp(14), ui.dp(12)); about.addView(text);
        TextView version = ui.single("BotsTeam " + BuildConfig.VERSION_NAME + " · Android " + Build.VERSION.RELEASE, 12, ui.dim); version.setPadding(ui.dp(10), ui.dp(16), 0, 0); body.addView(version);
    }
    private LinearLayout settingsCard(LinearLayout parent) {
        LinearLayout card = ui.column(0); card.setBackground(ui.outline(ui.card, ui.borderSubtle, 14)); card.setPadding(0, ui.dp(2), 0, ui.dp(2));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(8); parent.addView(card, params); return card;
    }
    private void filesPanel() {
        filePath = "";
        boolean available = project != null && !s(project, "root_path").isEmpty();
        LinearLayout frame = panelFrame(t("工作区文件", "Workspace files"), available ? s(project, "name") + " · " + s(project, "root_path") : "", this::closePanel);
        if (!available) {
            LinearLayout empty = ui.column(28); empty.setGravity(Gravity.CENTER);
            empty.addView(ui.glyph("folder", ui.dim, 36)); ui.gap(empty, 12);
            TextView title = ui.strong(t("先选择工作目录", "Choose a working folder"), 17); title.setGravity(Gravity.CENTER); empty.addView(title); ui.gap(empty, 8);
            TextView hint = ui.text(t("文件位于电脑项目中。在侧栏打开一个项目会话后再查看。", "Files live in a computer project. Open a project conversation from the sidebar first."), 13.5f, ui.muted); hint.setGravity(Gravity.CENTER); empty.addView(hint);
            frame.addView(empty, new LinearLayout.LayoutParams(-1, 0, 1)); return;
        }
        EditText search = ui.field(t("搜索文件路径", "Filter file paths"), 300); search.setTextSize(14);
        LinearLayout.LayoutParams searchParams = new LinearLayout.LayoutParams(-1, ui.dp(44)); searchParams.setMargins(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(6));
        frame.addView(search, searchParams);
        ScrollView scroll = new ScrollView(this); LinearLayout rows = ui.column(0); rows.setPadding(ui.dp(8), 0, ui.dp(8), ui.dp(16));
        scroll.addView(rows); frame.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        TextView loading = ui.text(t("正在读取文件…", "Loading files…"), 13.5f, ui.dim); loading.setPadding(ui.dp(10), ui.dp(10), 0, 0); rows.addView(loading);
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
                if (matched == 0) { TextView none = ui.text(t("没有匹配的文件。", "No matching files."), 13.5f, ui.dim); none.setPadding(ui.dp(10), ui.dp(10), 0, 0); rows.addView(none); }
                if (matched > 150) { TextView more = ui.text(t("展示前 150 项，输入路径继续筛选。", "Showing the first 150. Filter by path to find more."), 12, ui.dim); more.setPadding(ui.dp(10), ui.dp(10), 0, 0); rows.addView(more); }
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
        LinearLayout row = ui.row(); row.setPadding(ui.dp(10), ui.dp(7), ui.dp(10), ui.dp(7)); row.setMinimumHeight(ui.dp(48));
        row.addView(ui.glyph(path.matches(".*\\.(go|java|kt|js|cjs|ts|tsx|jsx|py|rs|swift|c|cc|cpp|h|css|html|sh|json|yml|yaml|toml|xml|gradle)$") ? "code" : "file", ui.muted, 18));
        LinearLayout labels = ui.column(0); labels.setPadding(ui.dp(12), 0, 0, 0);
        TextView label = ui.single(path.substring(slash + 1), 14, ui.ink); labels.addView(label);
        if (slash > 0) { TextView dir = ui.single(path.substring(0, slash), 11.5f, ui.dim); dir.setEllipsize(TextUtils.TruncateAt.START); dir.setPadding(0, ui.dp(2), 0, 0); labels.addView(dir); }
        row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
        ui.press(row, 0, 9); row.setOnClickListener(view -> openFile(projectId, path, false)); return row;
    }
    private void openFile(String projectId, String path, boolean diff) {
        if (api == null) return; ApiClient client = api; int nav = ++navigation;
        read(() -> client.getObject((diff ? "/api/diff" : "/api/file") + "?project_id=" + q(projectId) + "&path=" + q(path)), value -> {
            if (nav != navigation || panelLayer == null) return;
            panel = "file"; filePath = path; fileContent = s(value, diff ? "diff" : "content");
            if (value.optBoolean("binary")) fileContent = t("二进制文件无法显示文本 Diff。", "Text diff unavailable for binary files.");
            ImageView copyAction = ui.iconButton("copy", t("复制内容", "Copy content"), () -> copy(fileContent));
            ImageView saveAction = ui.iconButton("download", t("另存到手机", "Save to phone"), this::saveFile);
            LinearLayout frame = panelFrame(path.substring(path.lastIndexOf('/') + 1), path.contains("/") ? path : s(project, "name"), () -> showPanel("files"), copyAction, saveAction);
            LinearLayout controls = ui.row(); controls.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(8));
            LinearLayout segment = ui.row(); segment.setBackground(ui.outline(ui.cardSubtle, ui.borderSubtle, 9)); segment.setPadding(ui.dp(3), ui.dp(3), ui.dp(3), ui.dp(3));
            segment.addView(segment(t("源码", "Source"), !diff, () -> { if (diff) openFile(projectId, path, false); }), new LinearLayout.LayoutParams(-2, ui.dp(32)));
            segment.addView(segment("Diff", diff, () -> { if (!diff) openFile(projectId, path, true); }), new LinearLayout.LayoutParams(-2, ui.dp(32)));
            controls.addView(segment);
            TextView meta = ui.single(diff ? s(value, "baseline") + "  +" + value.optInt("additions") + " −" + value.optInt("deletions") : t("只读", "Read only"), 12, ui.dim);
            meta.setTypeface(android.graphics.Typeface.MONOSPACE); meta.setGravity(Gravity.END); controls.addView(meta, new LinearLayout.LayoutParams(0, -2, 1));
            frame.addView(controls);
            if (value.optBoolean("truncated")) { TextView note = ui.text(t("Diff 超出显示限制，已截断。", "Diff exceeds display limit and is truncated."), 12, ui.amber); note.setPadding(ui.dp(14), 0, ui.dp(14), ui.dp(6)); frame.addView(note); }
            frame.addView(codeView(fileContent, diff), new LinearLayout.LayoutParams(-1, 0, 1));
        });
    }
    private TextView segment(String label, boolean selected, Runnable click) {
        TextView view = ui.single(label, 13, selected ? ui.ink : ui.muted); view.setGravity(Gravity.CENTER); view.setPadding(ui.dp(14), 0, ui.dp(14), 0);
        if (selected) view.setTypeface(NativeUi.medium());
        ui.press(view, selected ? ui.shape(ui.card, 7) : null, 7); view.setOnClickListener(v -> click.run()); return view;
    }
    /** Monospace source/diff with a line gutter, scrollable both ways like the desktop editor. */
    private View codeView(String text, boolean diff) {
        ScrollView vertical = new ScrollView(this); vertical.setFillViewport(true); vertical.setBackgroundColor(ui.dark ? ui.surface : ui.card);
        HorizontalScrollView horizontal = new HorizontalScrollView(this); horizontal.setFillViewport(true);
        LinearLayout lines = ui.row(); lines.setGravity(Gravity.TOP); lines.setPadding(0, ui.dp(10), ui.dp(16), ui.dp(30));
        String source = text.isEmpty() ? t("（空）", "(Empty)") : text;
        String[] split = source.split("\n", -1); boolean gutter = !diff && split.length <= 20000;
        if (gutter) {
            StringBuilder numbers = new StringBuilder(); for (int i = 1; i <= split.length; i++) { if (i > 1) numbers.append('\n'); numbers.append(i); }
            TextView numberView = ui.mono(numbers.toString(), 12.5f, ui.dim); numberView.setGravity(Gravity.END); numberView.setPadding(ui.dp(10), 0, ui.dp(10), 0);
            numberView.setAlpha(.7f); lines.addView(numberView);
        }
        TextView code = ui.mono("", 12.5f, ui.ink); code.setTextIsSelectable(true); code.setHorizontallyScrolling(true); code.setPadding(gutter ? ui.dp(4) : ui.dp(14), 0, 0, 0);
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
    private void saveFile() {
        pendingSave = fileContent;
        Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("text/plain");
        intent.putExtra(Intent.EXTRA_TITLE, SecurityRules.safeFilename(filePath.substring(filePath.lastIndexOf('/') + 1)));
        try { startActivityForResult(intent, 51); } catch (android.content.ActivityNotFoundException error) { pendingSave = null; toast(t("没有可用的系统保存面板。", "No document picker available.")); }
    }
    @Override protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code != 51) return;
        String content = pendingSave; pendingSave = null;
        if (result != RESULT_OK || data == null || data.getData() == null || !"content".equals(data.getData().getScheme()) || content == null) return;
        android.net.Uri destination = data.getData();
        call(() -> { try (OutputStream output = getContentResolver().openOutputStream(destination, "wt")) { if (output == null) throw new java.io.IOException(); output.write(content.getBytes(StandardCharsets.UTF_8)); } return true; },
                ignored -> toast(t("已保存到手机。", "Saved to phone.")), error -> toast(t("保存失败，文件可能不完整。", "Could not save. The document may be incomplete.")));
    }
}
