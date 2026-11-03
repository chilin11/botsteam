package com.chi.botsteam.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.graphics.Typeface;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.Editable;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.text.TextWatcher;
import android.text.method.PasswordTransformationMethod;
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
import android.widget.LinearLayout;
import android.widget.PopupMenu;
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
import java.util.ArrayList;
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

/** Native phone client. The desktop webpage and its toolbar are never embedded. */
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
    private LinearLayout root, body, timeline, inbox;
    private ScrollView messageScroll;
    private EditText urlInput, tokenInput, composer;
    private TextView connectionStatus, connectButton, notice, chatStatus, targetButton, stopButton;
    private View sendButton;
    private CheckBox reveal;
    private JSONArray projects = new JSONArray(), bots = new JSONArray(), conversations = new JSONArray();
    private JSONObject project, conversation;
    private ChatState chat;
    private String botId = "", draftKey = "", tab = "chats", filePath = "", fileContent = "";
    private boolean inChat, direct, team = true, sending, connecting, clearing, refreshing, renderScheduled;
    private volatile boolean destroyed, foreground;
    private volatile int sessionEpoch, streamEpoch;
    private int navigation, scopeEpoch;
    private long lastRefresh;
    private OnBackInvokedCallback backCallback;
    private boolean restoreChat, restoreTeam = true;
    private String restoreProject = "", restoreConversation = "", restoreBot = "";
    private final Runnable renderQueued = () -> { renderScheduled = false; if (inChat) { renderMessages(false); renderInbox(); } };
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
        getWindow().setStatusBarColor(ui.background); getWindow().setNavigationBarColor(ui.background);
        getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        int flags = ui.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
        if (Build.VERSION.SDK_INT >= 26 && !ui.dark) flags |= View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        getWindow().getDecorView().setSystemUiVisibility(flags);
        root = ui.column(0); root.setBackgroundColor(ui.background); root.setSaveEnabled(false);
        root.addOnLayoutChangeListener((view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> resizeInbox());
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
            root.setOnApplyWindowInsetsListener((view, insets) -> {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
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
        boolean shared = isConnectionShare(getIntent());
        connectionScreen(null, !shared && (state == null || state.getBoolean("connected")));
        if (shared) receiveConnectionShare(getIntent());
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
        notice.setText(value); notice.setTextColor(error ? ui.danger : ui.muted);
        notice.setVisibility(value.isEmpty() ? View.GONE : View.VISIBLE);
        notice.setOnClickListener(view -> { if (api != null) { if (inChat) refreshScope(true); else loadHome(); } });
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
    private void connectionScreen(String message, boolean reconnect) {
        saveDraft(); stopStream(); invalidateSession(); navigation++; scopeEpoch++;
        main.removeCallbacks(poll); connectionPolicy.reset();
        autoRestorePending = reconnect; restoreReady = false; formGeneration++;
        closePendingLogin();
        ApiClient old = api; api = null; if (old != null) old.close();
        inChat = false; connecting = false; sending = false; refreshing = false; composer = null; notice = null; chat = null; pendingActions.clear();
        projects = new JSONArray(); bots = new JSONArray(); conversations = new JSONArray(); project = null; conversation = null;
        root.removeAllViews();
        ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true);
        LinearLayout content = ui.column(26); scroll.addView(content, new ScrollView.LayoutParams(-1, -2)); root.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        ui.gap(content, 28); content.addView(ui.avatar("B", 62)); ui.gap(content, 24);
        content.addView(ui.strong("BotsTeam", 31)); ui.gap(content, 8);
        content.addView(ui.text(t("你的团队，随时在身边。", "Your team, wherever you are."), 18, ui.muted)); ui.gap(content, 12);
        content.addView(ui.text(t("连接电脑上的工作台，在手机上继续对话、查看项目和处理授权。", "Connect your computer's workbench. Chat, browse projects and handle approvals from your phone."), 14, ui.muted)); ui.gap(content, 30);
        LinearLayout card = ui.column(20); card.setBackground(ui.shape(ui.surface, 22)); content.addView(card, new LinearLayout.LayoutParams(-1, -2));
        card.addView(ui.strong(t("服务器", "Server"), 13)); ui.gap(card, 8);
        urlInput = input("https://bots.example.com", false, 2048); urlInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        card.addView(urlInput, new LinearLayout.LayoutParams(-1, ui.dp(54))); ui.gap(card, 20);
        card.addView(ui.strong(t("远程 Token", "Remote Token"), 13)); ui.gap(card, 8);
        tokenInput = input(t("粘贴电脑端的 Token", "Paste the Token from your computer"), true, SecurityRules.MAX_TOKEN_LENGTH);
        tokenInput.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_EXTRACT_UI | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        tokenInput.setOnEditorActionListener((view, action, event) -> { if (action == EditorInfo.IME_ACTION_GO) { connect(); return true; } return false; });
        card.addView(tokenInput, new LinearLayout.LayoutParams(-1, ui.dp(54)));
        reveal = new CheckBox(this); reveal.setText(t("显示 Token", "Show Token")); reveal.setTextColor(ui.muted); reveal.setSaveEnabled(false);
        reveal.setOnCheckedChangeListener((button, checked) -> { tokenInput.setTransformationMethod(checked ? null : PasswordTransformationMethod.getInstance()); tokenInput.setSelection(tokenInput.length()); });
        card.addView(reveal); ui.gap(card, 12);
        card.addView(ui.button(t("粘贴连接资料", "Paste connection details"), false, this::pasteConnectionDetails));
        card.addView(ui.button(t("手动粘贴多行资料", "Enter connection details"), false, this::enterConnectionDetails)); ui.gap(card, 12);
        connectButton = ui.button(t("连接工作台", "Connect"), true, this::connect); card.addView(connectButton, new LinearLayout.LayoutParams(-1, ui.dp(52)));
        ui.gap(content, 18); connectionStatus = ui.text(message == null ? t("正在读取已保存连接…", "Loading saved connection…") : message, 14, ui.muted);
        connectionStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); content.addView(connectionStatus); ui.gap(content, 18);
        content.addView(ui.text(t("HTTPS 加密连接 · Token 由 Android Keystore 加密保存\n不需要电脑桌面界面，不在手机运行 Pi。", "HTTPS only · Token encrypted with Android Keystore\nNative interface. Pi keeps running on your computer."), 12, ui.muted));
        ui.gap(content, 24); content.addView(ui.button(t("清除已保存连接", "Clear saved connection"), false, () -> confirm(t("清除连接？", "Clear connection?"),
                t("删除本机加密凭据和原生草稿，不会删除电脑数据或重置 Token。", "Removes local credentials and native drafts, not server data or the Token."), this::clearConnection)));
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
            if (message == null) connectionStatus.setText(saved == null ? t("在电脑设置中复制连接资料，或输入地址和 Token。", "Copy connection details from computer Settings, or enter the address and Token.") : t("连接已保存，点击连接即可继续。", "Saved connection ready. Tap Connect to continue."));
            maybeAutoRestore();
        }, error -> {
            if (generation != formGeneration || clearing) return;
            autoRestorePending = false;
            connectionStatus.setText(t("已保存凭据无法读取，请清除连接后重新输入。", "Saved credentials cannot be read. Clear the connection and enter them again."));
        });
    }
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
        EditText input = new EditText(this); input.setHint(hint); input.setTextColor(ui.ink); input.setHintTextColor(ui.muted); input.setTextSize(16);
        input.setSingleLine(true); input.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10)); input.setBackground(ui.shape(ui.background, 12));
        input.setInputType(InputType.TYPE_CLASS_TEXT | (secret ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_FLAG_CAP_SENTENCES));
        input.setSaveEnabled(false); input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(maximum)}); return input;
    }
    private void connect() {
        if (connecting || clearing || !connectButton.isEnabled()) return;
        autoRestorePending = false; restoreReady = false; formGeneration++;
        final String origin;
        try { origin = SecurityRules.origin(urlInput.getText().toString()); }
        catch (IllegalArgumentException error) { urlInput.setError(t("请输入 HTTPS 根地址，如 https://bots.example.com", "Enter an HTTPS origin, such as https://bots.example.com")); return; }
        String token = tokenInput.getText().toString().trim();
        if (token.isEmpty()) { tokenInput.setError(t("请输入远程 Token", "Enter the remote Token")); return; }
        hideKeyboard(); reveal.setChecked(false); connecting = true; connectButton.setEnabled(false);
        connectionStatus.setText(t("正在安全连接…", "Connecting securely…"));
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
            connectionStatus.setText(error instanceof ApiClient.Failure ? t("连接被拒绝，请检查 Token 和远程访问开关。", "Connection rejected. Check the Token and remote access switch.")
                    : error instanceof javax.net.ssl.SSLException ? t("HTTPS 证书验证失败。", "HTTPS certificate verification failed.") : t("连接失败，请检查地址和网络后重试。", "Connection failed. Check the address and network."));
        });
    }
    private void loadHome() {
        ApiClient client = api; if (client == null) return; int nav = navigation; boolean initializing = connecting;
        call(() -> new JSONArray[]{client.getArray("/api/projects"), client.getArray("/api/employees")}, values -> {
            if (nav != navigation) return;
            connecting = false; projects = values[0]; bots = values[1];
            if (project == null && projects.length() > 0) project = projects.optJSONObject(0);
            if (!restoreProject.isEmpty()) {
                JSONObject restored = find(projects, restoreProject); if (restored != null) project = restored;
            }
            if (restoreChat && !restoreBot.isEmpty() && restoreProject.startsWith("direct_")) {
                restoreChat = false; showHome(); openBot(find(bots, restoreBot)); return;
            }
            restoreProject = ""; showHome(); loadConversations();
        }, error -> {
            if (nav != navigation) return;
            if (initializing) connectionScreen(t("登录成功，但项目或 Bot 加载失败，请重新连接。", "Signed in, but projects or Bots could not load. Please reconnect."), false);
            else displayError(error, false);
        });
    }
    private JSONObject find(JSONArray values, String id) {
        for (int i = 0; i < values.length(); i++) if (id.equals(s(values.optJSONObject(i), "id"))) return values.optJSONObject(i);
        return null;
    }
    private String name(String employee) { JSONObject value = find(bots, employee); return value == null ? (employee.isEmpty() ? "Bot" : employee) : s(value, "name"); }
    private void loadConversations() {
        if (api == null || project == null) return;
        ApiClient client = api; String id = s(project, "id");
        read(() -> client.getArray("/api/conversations?project_id=" + q(id)), values -> {
            if (project == null || !id.equals(s(project, "id"))) return;
            conversations = values;
            if (restoreChat && !restoreConversation.isEmpty()) {
                JSONObject restored = find(conversations, restoreConversation); restoreChat = false;
                if (restored != null) { enterChat(project, restored, false, restoreBot, restoreTeam); return; }
            }
            if (!inChat && tab.equals("chats")) showHome();
        });
    }
    private void showHome() {
        saveDraft(); stopStream(); chat = null; refreshing = false; inChat = false; composer = null; filePath = ""; navigation++; root.removeAllViews();
        if (s(project, "id").startsWith("direct_")) { project = projects.optJSONObject(0); conversation = null; conversations = new JSONArray(); }
        String[] labels = {t("会话", "Chats"), t("Bot", "Bots"), t("项目", "Projects"), t("文件", "Files"), t("设置", "Settings")};
        String[] tabs = {"chats", "bots", "projects", "files", "settings"};
        int selected = 0; for (int i = 0; i < tabs.length; i++) if (tabs[i].equals(tab)) selected = i;
        LinearLayout toolbar = ui.row(); toolbar.setPadding(ui.dp(20), ui.dp(10), ui.dp(8), ui.dp(8));
        TextView title = ui.strong(labels[selected], 25); toolbar.addView(title, new LinearLayout.LayoutParams(0, ui.dp(48), 1)); title.setGravity(Gravity.CENTER_VERTICAL);
        toolbar.addView(ui.iconButton("refresh", t("刷新", "Refresh"), this::loadHome));
        if (tab.equals("chats")) toolbar.addView(ui.iconButton("plus", t("新建会话", "New chat"), this::newConversation));
        if (tab.equals("projects")) toolbar.addView(ui.iconButton("plus", t("添加电脑目录", "Add computer folder"), this::addProject));
        root.addView(toolbar); addNotice();
        ScrollView scroll = new ScrollView(this); scroll.setFillViewport(true); body = ui.column(16);
        scroll.addView(body, new ScrollView.LayoutParams(-1, -2)); root.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        if (tab.equals("chats")) conversationsView();
        else if (tab.equals("bots")) botsView();
        else if (tab.equals("projects")) projectsView();
        else if (tab.equals("files")) filesView();
        else settingsView();
        root.addView(ui.rule());
        LinearLayout bottom = ui.row(); bottom.setBackgroundColor(ui.surface);
        for (int i = 0; i < tabs.length; i++) {
            final String destination = tabs[i]; boolean active = destination.equals(tab);
            LinearLayout item = ui.column(6); item.setGravity(Gravity.CENTER);
            NativeUi.Glyph icon = new NativeUi.Glyph(this, destination, active ? ui.accent : ui.muted);
            item.addView(icon, new LinearLayout.LayoutParams(ui.dp(38), ui.dp(32)));
            TextView label = ui.text(labels[i], 11, active ? ui.accent : ui.muted); label.setGravity(Gravity.CENTER); item.addView(label);
            ui.clickable(item, active ? ui.tint : ui.surface, 14); item.setContentDescription(labels[i]);
            item.setOnClickListener(view -> { tab = destination; showHome(); if (destination.equals("chats")) loadConversations(); });
            bottom.addView(item, new LinearLayout.LayoutParams(0, ui.dp(66), 1));
        }
        root.addView(bottom);
    }
    private void addNotice() {
        notice = ui.text("", 13, ui.muted); notice.setPadding(ui.dp(20), ui.dp(8), ui.dp(20), ui.dp(8)); notice.setVisibility(View.GONE);
        notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); root.addView(notice, new LinearLayout.LayoutParams(-1, -2));
    }
    private void caption(String text) { TextView view = ui.text(text, 12, ui.muted); view.setPadding(ui.dp(6), ui.dp(6), 0, ui.dp(12)); body.addView(view); }
    private void empty(String title, String detail) {
        ui.gap(body, 34); TextView heading = ui.strong(title, 20); heading.setGravity(Gravity.CENTER); body.addView(heading);
        ui.gap(body, 10); TextView hint = ui.text(detail, 14, ui.muted); hint.setGravity(Gravity.CENTER); body.addView(hint); ui.gap(body, 24);
    }
    private View listRow(String title, String detail, String kind, Runnable click) {
        LinearLayout row = ui.row(); row.setPadding(ui.dp(14), ui.dp(16), ui.dp(8), ui.dp(16));
        NativeUi.Glyph icon = new NativeUi.Glyph(this, kind, ui.accent); icon.setBackground(ui.shape(ui.tint, 14)); row.addView(icon, new LinearLayout.LayoutParams(ui.dp(44), ui.dp(44)));
        LinearLayout content = ui.column(0); LinearLayout.LayoutParams contentParams = new LinearLayout.LayoutParams(0, -2, 1); contentParams.setMargins(ui.dp(14), 0, ui.dp(4), 0); row.addView(content, contentParams);
        TextView label = ui.strong(title, 16); label.setMaxLines(2); label.setEllipsize(TextUtils.TruncateAt.END); content.addView(label);
        if (!detail.isEmpty()) { ui.gap(content, 5); TextView subtitle = ui.text(detail, 12, ui.muted); subtitle.setMaxLines(2); subtitle.setEllipsize(TextUtils.TruncateAt.END); content.addView(subtitle); }
        row.addView(new NativeUi.Glyph(this, "chevron", ui.muted), new LinearLayout.LayoutParams(ui.dp(32), ui.dp(32)));
        ui.clickable(row, ui.surface, 18); row.setOnClickListener(view -> click.run());
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.bottomMargin = ui.dp(10); row.setLayoutParams(params); return row;
    }
    private void conversationsView() {
        if (project == null) { empty(t("还没有项目", "No projects yet"), t("选择一个 Bot 直接开始对话，或添加电脑上的项目目录。", "Start with a Bot, or add a folder on your computer.")); body.addView(ui.button(t("选择 Bot", "Choose a Bot"), true, () -> { tab = "bots"; showHome(); })); return; }
        body.addView(ui.button(s(project, "name") + "  ▾", false, this::chooseProject)); ui.gap(body, 20);
        caption(t("与电脑端同步的会话", "Synced with your computer"));
        if (conversations.length() == 0) {
            empty(t("开始新的对话", "Start a conversation"), t("消息和执行状态会与电脑端保持同步。", "Messages and task state stay in sync with your computer.")); body.addView(ui.button(t("新建会话", "New chat"), true, this::newConversation));
        }
        for (int i = 0; i < conversations.length(); i++) {
            JSONObject value = conversations.optJSONObject(i); if (value == null) continue;
            String detail = value.optInt("active_count") > 0 ? t("正在执行", "Running") : value.optInt("turn_count") + t(" 轮对话", " turns");
            View row = listRow(s(value, "title"), detail, "chats", () -> enterChat(project, value, false, ""));
            row.setOnLongClickListener(view -> { conversationActions(value); return true; }); body.addView(row);
        }
    }
    private void botsView() {
        caption(t("直接聊天 · 无需先选择工作目录", "Start a direct chat · no folder required"));
        if (bots.length() == 0) empty(t("暂无 Bot", "No Bots"), t("请先在电脑端配置团队。", "Configure your team on the computer first."));
        for (int i = 0; i < bots.length(); i++) {
            JSONObject value = bots.optJSONObject(i); if (value != null) body.addView(listRow(s(value, "name"), s(value, "role") + "\n" + s(value, "model_id"), "bots", () -> openBot(value)));
        }
    }
    private void projectsView() {
        caption(t("工作目录位于电脑上，不是手机存储。", "Folders are on your computer, not on this phone."));
        for (int i = 0; i < projects.length(); i++) {
            JSONObject value = projects.optJSONObject(i); if (value == null) continue;
            body.addView(listRow(s(value, "name"), s(value, "root_path"), "projects", () -> { project = value; conversation = null; conversations = new JSONArray(); tab = "chats"; showHome(); loadConversations(); }));
        }
        if (projects.length() == 0) empty(t("连接你的项目", "Connect a project"), t("填写电脑上的现有绝对目录，即可使用现有团队与会话。", "Enter an existing absolute folder on the computer."));
        body.addView(ui.button(t("添加电脑目录", "Add computer folder"), false, this::addProject));
    }
    private void settingsView() {
        caption(t("连接", "Connection"));
        body.addView(listRow("BotsTeam", api == null ? "" : api.origin(), "settings", () -> confirm(t("更换连接？", "Change connection?"), t("不会停止电脑上的任务，草稿会保留。", "Server tasks keep running. Drafts are preserved."), () -> connectionScreen(null, false))));
        caption(t("手机原生客户端", "Native Android client"));
        TextView about = ui.text(t("消息、项目、授权和提问复用电脑端 API。\n模型、Provider、技能及长期权限仍在电脑端设置。\nToken 只在本机加密保存，远程不能读取或重置服务器 Token。", "Messages, projects, approvals and questions use the same server APIs.\nConfigure models, providers, skills and long-term policies on your computer.\nThe Token stays encrypted on this device."), 14, ui.muted);
        about.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(20)); body.addView(about);
        caption("BotsTeam " + BuildConfig.VERSION_NAME + " · Android " + Build.VERSION.RELEASE);
    }
    private void chooseProject() {
        String[] titles = new String[projects.length()]; for (int i = 0; i < titles.length; i++) titles[i] = s(projects.optJSONObject(i), "name");
        new AlertDialog.Builder(this).setTitle(t("选择项目", "Choose project")).setItems(titles, (dialog, index) -> {
            project = projects.optJSONObject(index); conversation = null; conversations = new JSONArray(); showHome(); loadConversations();
        }).setNegativeButton(t("取消", "Cancel"), null).show();
    }
    private void addProject() {
        prompt(t("添加电脑目录", "Add computer folder"), t("电脑上的现有绝对路径，例如 /Users/you/project", "Existing absolute computer path, e.g. /Users/you/project"), "", path -> {
            ApiClient client = api;
            call(() -> client.send("POST", "/api/projects", object("root_path", path)), value -> { project = value; conversations = new JSONArray(); tab = "chats"; loadHome(); }, error -> displayError(error, true));
        });
    }
    private void newConversation() {
        if (project == null || api == null) { tab = "bots"; showHome(); return; }
        ApiClient client = api; JSONObject selected = project; int nav = navigation;
        call(() -> client.send("POST", "/api/conversations", object("project_id", s(selected, "id"))), value -> {
            if (nav == navigation) enterChat(selected, value, false, "");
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
        new AlertDialog.Builder(this).setTitle(s(value, "title")).setItems(new String[]{t("重命名", "Rename"), t("归档", "Archive")}, (dialog, index) -> {
            if (index == 0) prompt(t("重命名会话", "Rename conversation"), "", s(value, "title"), title -> updateConversation(value, object("project_id", s(value, "project_id"), "title", title)));
            else confirm(t("归档会话？", "Archive conversation?"), t("历史不会删除，运行中的会话不能归档。", "History is retained. Active conversations cannot be archived."), () -> updateConversation(value, object("project_id", s(value, "project_id"), "archived", true)));
        }).show();
    }
    private void updateConversation(JSONObject value, JSONObject request) {
        ApiClient client = api;
        call(() -> client.send("POST", "/api/conversations/" + q(s(value, "id")), request), updated -> {
            if (inChat && conversation != null && s(conversation, "id").equals(s(updated, "id"))) {
                conversation = updated; if (updated.optBoolean("archived")) { showHome(); loadConversations(); }
                else buildChat();
            } else loadConversations();
        }, error -> displayError(error, true));
    }
    private void prompt(String title, String hint, String current, Consumer<String> done) {
        EditText field = input(hint, false, 2000); field.setText(current); field.setSelectAllOnFocus(true);
        LinearLayout content = ui.column(20); content.addView(field, new LinearLayout.LayoutParams(-1, ui.dp(56)));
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
        if (inChat) { showHome(); loadConversations(); }
        else if (!filePath.isEmpty()) { filePath = ""; showHome(); }
        else if (api != null && !tab.equals("chats")) { tab = "chats"; showHome(); loadConversations(); }
        else moveTaskToBack(true);
    }
    @android.annotation.SuppressLint("GestureBackNavigation") // API 33+ uses OnBackInvokedCallback above; legacy callback is API 26–32 only.
    @Override public void onBackPressed() { if (Build.VERSION.SDK_INT < 33) goBack(); else super.onBackPressed(); }
    @Override protected void onResume() {
        super.onResume(); foreground = true; maybeAutoRestore();
        if (api != null) {
            if (inChat && chat != null) { refreshScope(true); startStream(); schedulePoll(); }
            else if (!connecting && filePath.isEmpty()) loadHome();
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
        closePendingLogin(); stopStream(); if (api != null) api.close();
        main.removeCallbacksAndMessages(null); worker.shutdownNow();
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback);
        super.onDestroy();
    }
    private void enterChat(JSONObject selected, JSONObject selectedConversation, boolean isDirect, String employee) {
        enterChat(selected, selectedConversation, isDirect, employee, null);
    }
    private void enterChat(JSONObject selected, JSONObject selectedConversation, boolean isDirect, String employee, Boolean selectedTeam) {
        saveDraft(); composer = null; project = selected; conversation = selectedConversation; direct = isDirect; inChat = true; navigation++;
        team = !isDirect && (selectedTeam == null ? !s(selected, "mode").equals("direct") : selectedTeam);
        botId = employee.isEmpty() ? s(selected, team ? "leader_employee_id" : "default_employee_id") : employee;
        if (botId.isEmpty() && bots.length() > 0) botId = s(bots.optJSONObject(0), "id");
        if (chat == null || !chat.project.equals(s(selected, "id"))) {
            stopStream(); connectionPolicy.reset(); scopeEpoch++; refreshing = false; chat = new ChatState(s(selected, "id"));
        }
        draftKey = DraftStore.key(api.origin(), s(project, "id"), direct ? "bot:" + botId : s(conversation, "id"));
        buildChat(); refreshScope(true); startStream();
    }
    private ScrollView inboxScroll;
    private String inboxStamp = "";
    private void buildChat() {
        saveDraft(); root.removeAllViews(); messageRows.clear(); inboxStamp = "";
        LinearLayout header = ui.row(); header.setPadding(ui.dp(4), ui.dp(6), ui.dp(4), ui.dp(6));
        header.addView(ui.iconButton("back", t("返回会话", "Back to chats"), this::goBack));
        LinearLayout titles = ui.column(0);
        String title = direct ? name(botId) : s(conversation, "title");
        TextView heading = ui.strong(title, 17); heading.setSingleLine(true); heading.setEllipsize(TextUtils.TruncateAt.END); titles.addView(heading); ui.gap(titles, 5);
        chatStatus = ui.text(t("正在同步…", "Syncing…"), 11, ui.muted); chatStatus.setSingleLine(true); chatStatus.setEllipsize(TextUtils.TruncateAt.END); titles.addView(chatStatus);
        updateStreamStatus();
        header.addView(titles, new LinearLayout.LayoutParams(0, -2, 1));
        View menu = ui.iconButton("more", t("会话菜单", "Conversation menu"), () -> {});
        menu.setOnClickListener(view -> chatMenu(view)); header.addView(menu); root.addView(header); root.addView(ui.rule()); addNotice();
        messageScroll = new ScrollView(this); messageScroll.setFillViewport(true); messageScroll.setClipToPadding(false);
        messageScroll.setPadding(ui.dp(18), ui.dp(14), ui.dp(18), ui.dp(8));
        timeline = ui.column(0); messageScroll.addView(timeline, new ScrollView.LayoutParams(-1, -2));
        root.addView(messageScroll, new LinearLayout.LayoutParams(-1, 0, 1));
        inboxScroll = new ScrollView(this); inboxScroll.setBackgroundColor(ui.tint); inboxScroll.setVisibility(View.GONE);
        inbox = ui.column(12); inboxScroll.addView(inbox, new ScrollView.LayoutParams(-1, -2)); root.addView(inboxScroll, new LinearLayout.LayoutParams(-1, -2));
        LinearLayout inputArea = ui.column(12); inputArea.setBackgroundColor(ui.surface); root.addView(ui.rule()); root.addView(inputArea);
        LinearLayout controls = ui.row();
        targetButton = ui.text("", 12, ui.accent); targetButton.setSingleLine(true); targetButton.setEllipsize(TextUtils.TruncateAt.END);
        targetButton.setPadding(ui.dp(8), ui.dp(6), ui.dp(8), ui.dp(6)); ui.clickable(targetButton, ui.tint, 10); targetButton.setOnClickListener(view -> chooseTarget());
        controls.addView(targetButton, new LinearLayout.LayoutParams(0, ui.dp(36), 1));
        stopButton = ui.button(t("停止", "Stop"), false, this::stopCurrent); stopButton.setTextColor(ui.danger); stopButton.setMinHeight(0); stopButton.setPadding(ui.dp(14), 0, ui.dp(8), 0);
        controls.addView(stopButton, new LinearLayout.LayoutParams(ui.dp(76), ui.dp(44))); inputArea.addView(controls); ui.gap(inputArea, 8);
        LinearLayout inputRow = ui.row(); inputRow.setGravity(Gravity.BOTTOM);
        composer = input(t("发送消息…", "Message your team…"), false, 50000);
        composer.setSingleLine(false); composer.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        composer.setMinLines(1); composer.setMaxLines(5); composer.setGravity(Gravity.TOP | Gravity.START);
        composer.setImeOptions(EditorInfo.IME_FLAG_NO_EXTRACT_UI); composer.setContentDescription(t("消息输入框", "Message input"));
        composer.setText(drafts.get(draftKey));
        composer.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { saveDraft(); updateComposer(); }
            @Override public void afterTextChanged(Editable text) {}
        });
        inputRow.addView(composer, new LinearLayout.LayoutParams(0, -2, 1));
        sendButton = ui.iconButton("send", t("发送", "Send"), this::send);
        ui.clickable(sendButton, ui.tint, 24); LinearLayout.LayoutParams sendParams = new LinearLayout.LayoutParams(ui.dp(48), ui.dp(48)); sendParams.leftMargin = ui.dp(8); inputRow.addView(sendButton, sendParams);
        inputArea.addView(inputRow); renderMessages(true); renderInbox(); updateComposer();
    }
    private void chooseTarget() {
        if (direct) { toast(name(botId) + " · " + s(find(bots, botId), "model_id")); return; }
        List<String> labels = new ArrayList<>(); labels.add(t("团队 · 由 Leader 协作", "Team · Leader coordinates"));
        for (int i = 0; i < bots.length(); i++) labels.add(s(bots.optJSONObject(i), "name"));
        new AlertDialog.Builder(this).setTitle(t("发送给", "Send to")).setItems(labels.toArray(new String[0]), (dialog, index) -> {
            team = index == 0; botId = team ? s(project, "leader_employee_id") : s(bots.optJSONObject(index - 1), "id"); updateComposer();
        }).show();
    }
    private void chatMenu(View anchor) {
        PopupMenu menu = new PopupMenu(this, anchor);
        menu.getMenu().add(0, 1, 0, t("刷新对话", "Refresh conversation"));
        menu.getMenu().add(0, 2, 1, t("项目文件", "Project files"));
        if (direct) menu.getMenu().add(0, 5, 2, t("添加工作目录", "Attach working folder"));
        else { menu.getMenu().add(0, 3, 2, t("重命名 / 归档", "Rename / archive")); menu.getMenu().add(0, 4, 3, t("新建会话", "New conversation")); }
        menu.setOnMenuItemClickListener(item -> {
            if (item.getItemId() == 1) { refreshScope(true); startStream(); }
            if (item.getItemId() == 2) { tab = "files"; showHome(); }
            if (item.getItemId() == 3) conversationActions(conversation);
            if (item.getItemId() == 4) newConversation();
            if (item.getItemId() == 5) attachProject();
            return true;
        }); menu.show();
    }
    private void attachProject() {
        if (projects.length() == 0) { toast(t("请先在项目页添加电脑目录。", "Add a computer folder in Projects first.")); return; }
        String[] labels = new String[projects.length()]; for (int i = 0; i < labels.length; i++) labels[i] = s(projects.optJSONObject(i), "name");
        new AlertDialog.Builder(this).setTitle(t("将此聊天归入项目", "Attach this chat to a project")).setItems(labels, (dialog, index) -> {
            JSONObject target = projects.optJSONObject(index); String selectedBot = botId; int nav = navigation;
            confirm(t("迁移聊天？", "Move this chat?"), t("当前 Bot 的无目录历史会迁入新项目会话；运行中的任务需先停止。", "This Bot's directoryless history will move to a new project conversation. Stop active work first."), () -> moveDirectChat(target, selectedBot, nav));
        }).show();
    }
    private void moveDirectChat(JSONObject target, String selectedBot, int nav) {
        if (nav != navigation || api == null) return;
        ApiClient client = api;
        call(() -> client.send("POST", "/api/direct/attach", object("employee_id", selectedBot, "project_id", s(target, "id"))), result -> {
            if (nav != navigation) return;
            JSONObject created = object("id", s(result, "conversation_id"), "project_id", s(target, "id"), "title", name(selectedBot));
            chat = null; enterChat(target, created, false, selectedBot, false);
        }, error -> { if (nav == navigation) displayError(error, true); });
    }
    private void send() {
        if (api == null || composer == null || sending) return;
        String text = composer.getText().toString(); if (text.trim().isEmpty()) return;
        if (text.startsWith("/compact")) { showNotice(t("原生端暂不执行压缩命令，请在电脑端使用 /compact。", "Use /compact on the computer; native compact is not available yet."), true); return; }
        ApiClient client = api; ChatState selected = chat; String key = draftKey;
        JSONObject payload = object("project_id", selected.project, "channel", direct ? "direct" : "project", "mode", team && !direct ? "leader" : "direct",
                "assigned_employee_id", botId, "title", text.substring(0, Math.min(60, text.length())), "description", text);
        if (!direct) { try { payload.put("conversation_id", s(conversation, "id")); } catch (Exception ignored) {} }
        sending = true; updateComposer();
        call(() -> client.send("POST", "/api/tasks", payload), value -> {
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
        sendButton.setEnabled(!sending && composer.length() > 0 && api != null); sendButton.setAlpha(sendButton.isEnabled() ? 1f : .4f);
        targetButton.setText((team && !direct ? t("团队", "Team") : name(botId)) + "  ▾");
        List<JSONObject> active = chat == null ? new ArrayList<>() : chat.active(s(conversation, "id"), botId, direct);
        stopButton.setVisibility(active.isEmpty() ? View.GONE : View.VISIBLE); stopButton.setEnabled(!pendingActions.contains("stop"));
    }
    private void stopCurrent() {
        if (api == null || chat == null || pendingActions.contains("stop")) return;
        List<JSONObject> active = chat.active(s(conversation, "id"), botId, direct); if (active.isEmpty()) return;
        ApiClient client = api; ChatState selected = chat; String selectedConversation = s(conversation, "id"); boolean selectedDirect = direct;
        pendingActions.add("stop"); updateComposer();
        call(() -> {
            if (!selectedDirect) client.send("POST", "/api/team/stop", object("project_id", selected.project, "conversation_id", selectedConversation));
            else for (JSONObject task : active) client.send("POST", "/api/tasks/" + q(s(task, "id")) + "/cancel", object("expected_run_id", s(task, "run_id"), "reason", "Stopped from Android"));
            return true;
        }, result -> { pendingActions.remove("stop"); if (chat == selected) refreshScope(true); updateComposer(); }, error -> { pendingActions.remove("stop"); updateComposer(); displayError(error, true); if (chat == selected) refreshScope(true); });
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
            if (inChat) { renderMessages(false); renderInbox(); } schedulePoll();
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
        switch (connectionPolicy.state()) {
            case LIVE: chatStatus.setText(t("已连接 · 实时同步", "Connected · Live")); break;
            case FAILED: chatStatus.setText(t("实时同步失败 · 请检查连接", "Live sync failed · Check connection")); break;
            case RECONNECTING: chatStatus.setText(t("连接中断 · 正在重连", "Disconnected · Reconnecting")); break;
            default: chatStatus.setText(t("正在同步…", "Syncing…"));
        }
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
        if (inChat) chatStatus.setText(t("同步已暂停 · 事件过大", "Sync paused · Event too large"));
        showNotice(t("某条事件超过手机端 1 MiB 限制，实时同步已暂停；历史可能不完整，请在电脑端查看。任务状态和授权仍会轮询更新。", "An event exceeds the mobile 1 MiB limit. Live sync is paused; history may be incomplete. View it on the computer. Task state and approvals still refresh."), true);
    }
    private void renderMessages(boolean forceBottom) {
        if (!inChat || timeline == null || chat == null) return;
        boolean bottom = forceBottom || timeline.getHeight() - messageScroll.getScrollY() - messageScroll.getHeight() < ui.dp(150);
        int oldY = messageScroll.getScrollY();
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
        if (messages.isEmpty() && placeholder == null) {
            LinearLayout welcome = ui.column(20); welcome.setTag("empty"); welcome.setGravity(Gravity.CENTER); ui.gap(welcome, 40);
            welcome.addView(ui.avatar(direct ? name(botId) : "B", 56)); ui.gap(welcome, 18);
            welcome.addView(ui.strong(t("从一个想法开始", "Start with an idea"), 22)); ui.gap(welcome, 10);
            TextView hint = ui.text(direct ? t("直接与 Bot 对话，添加目录后可继续处理项目。", "Chat with a Bot. Attach a folder when you need project tools.") : t("描述目标，团队会在电脑上协作完成。", "Describe your goal. Your team works on the computer."), 14, ui.muted); hint.setGravity(Gravity.CENTER); welcome.addView(hint); timeline.addView(welcome);
        } else if (!messages.isEmpty() && placeholder != null) timeline.removeView(placeholder);
        messageScroll.post(() -> { if (inChat) { if (bottom) messageScroll.fullScroll(View.FOCUS_DOWN); else messageScroll.scrollTo(0, oldY); } }); updateComposer();
    }
    private final class MessageRow {
        final LinearLayout root, content;
        final TextView author, text, state;
        ChatState.Message message;
        String previous = "";
        MessageRow(ChatState.Message value) {
            root = ui.column(0); root.setPadding(0, 0, 0, ui.dp(22)); root.setLayoutParams(new LinearLayout.LayoutParams(-1, -2));
            content = ui.column(value.user ? 14 : 0); content.setBackground(value.user ? ui.shape(ui.tint, 18) : null);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(value.user ? -2 : -1, -2); params.gravity = value.user ? Gravity.END : Gravity.START; if (value.user) params.leftMargin = ui.dp(34);
            root.addView(content, params);
            LinearLayout meta = ui.row(); author = ui.strong("", 12); author.setTextColor(ui.muted); meta.addView(author, new LinearLayout.LayoutParams(0, -2, 1));
            View copy = ui.iconButton("copy", t("复制消息", "Copy message"), () -> { if (message != null) copy(message.text); });
            meta.addView(copy, new LinearLayout.LayoutParams(ui.dp(40), ui.dp(36))); content.addView(meta);
            text = ui.text("", 16, ui.ink); text.setTextIsSelectable(true); text.setPadding(0, ui.dp(4), 0, ui.dp(6)); content.addView(text);
            state = ui.text("", 11, ui.muted); state.setMinHeight(ui.dp(36)); state.setGravity(Gravity.CENTER_VERTICAL); content.addView(state);
            ui.clickable(state, 0x00000000, 6); state.setOnClickListener(view -> { if (message != null && !message.user) activityDetails(message); });
            message = value;
        }
        void update(ChatState.Message value) {
            message = value; author.setText(value.user ? t("你", "You") : name(value.employee));
            if (!value.text.equals(previous)) { text.setText(value.user ? value.text : MessageText.render(value.text, ui.accent, ui.tint)); previous = value.text; }
            text.setVisibility(value.text.isEmpty() ? View.GONE : View.VISIBLE);
            String status = value.user ? "" : statusLabel(value.status);
            if (value.run != null && !value.run.tools.isEmpty()) status += " · " + value.run.tools.size() + t(" 项操作", " operations");
            if (value.run != null && value.run.thinking.length() > 0) status += t(" · 思考", " · Thinking");
            if (value.run != null && value.run.truncated) status += t(" · 预览超限，已截断", " · Preview truncated");
            state.setText(status + (value.user ? "" : t("  › 详情", "  › Details"))); state.setVisibility(value.user ? View.GONE : View.VISIBLE);
            if (!value.user && value.text.isEmpty()) { text.setText(t("正在处理…", "Working…")); text.setTextColor(ui.muted); text.setVisibility(View.VISIBLE); } else text.setTextColor(ui.ink);
        }
    }
    private String statusLabel(String status) {
        switch (status) {
            case "completed": return t("已完成", "Completed"); case "failed": return t("执行失败", "Failed");
            case "cancelled": case "interrupted": return t("已停止 · 未完成内容", "Stopped · Work in progress");
            case "pending": return t("等待执行", "Queued"); default: return t("执行中", "Running");
        }
    }
    private void copy(String text) { if (text.isEmpty()) return; ((ClipboardManager) getSystemService(CLIPBOARD_SERVICE)).setPrimaryClip(ClipData.newPlainText("BotsTeam", text)); toast(t("已复制", "Copied")); }
    private void activityDetails(ChatState.Message message) {
        LinearLayout content = ui.column(20); ScrollView scroll = new ScrollView(this); scroll.addView(content);
        content.addView(ui.strong(name(message.employee) + " · " + statusLabel(message.status), 17)); ui.gap(content, 12);
        ChatState.Run run = message.run;
        if (run == null) content.addView(ui.text(t("此任务暂无可用的执行详情。", "No execution details available for this task yet."), 14, ui.muted));
        else {
            if (run.thinking.length() > 0) {
                TextView thinking = ui.text(run.thinking.toString(), 14, ui.muted); thinking.setTextIsSelectable(true); thinking.setVisibility(View.GONE);
                content.addView(ui.button(t("展开 / 收起思考", "Show / hide thinking"), false, () -> thinking.setVisibility(thinking.getVisibility() == View.GONE ? View.VISIBLE : View.GONE))); content.addView(thinking); ui.gap(content, 10);
            }
            for (JSONObject tool : run.tools.values()) {
                JSONObject args = tool.optJSONObject("args"); String detail = s(args, "command"); if (detail.isEmpty()) detail = s(args, "path");
                TextView result = ui.text(detail + "\n" + s(tool, "summary") + (tool.has("exitCode") ? "\nExit: " + tool.optInt("exitCode") : "")
                        + (tool.optBoolean("outputTruncated") ? t("\n输出已截断", "\nOutput truncated") : ""), 13, ui.muted); result.setTypeface(Typeface.MONOSPACE); result.setTextIsSelectable(true); result.setVisibility(View.GONE);
                content.addView(ui.button(s(tool, "toolName") + (tool.optBoolean("isError") ? t(" · 失败", " · Failed") : ""), false, () -> result.setVisibility(result.getVisibility() == View.GONE ? View.VISIBLE : View.GONE)));
                content.addView(result); ui.gap(content, 10);
            }
        }
        if (!ChatState.terminal(message.status)) content.addView(ui.button(t("停止此任务", "Stop this task"), false, () -> {
            ApiClient client = api; call(() -> client.send("POST", "/api/tasks/" + q(message.task) + "/cancel", object("expected_run_id", message.runId, "reason", "Stopped from Android")), ignored -> refreshScope(true), error -> displayError(error, true));
        }));
        new AlertDialog.Builder(this).setView(scroll).setPositiveButton(t("关闭", "Close"), null).show();
    }
    private void renderInbox() {
        if (!inChat || chat == null || inbox == null) return;
        List<JSONObject> permissions = new ArrayList<>(), questions = new ArrayList<>();
        for (JSONObject value : chat.permissions.values()) if (s(value, "status").equals("pending") && chat.belongs(chat.tasks.get(s(value, "task_id")), s(conversation, "id"), botId, direct)) permissions.add(value);
        for (JSONObject value : chat.questions.values()) if (s(value, "status").equals("pending") && chat.belongs(chat.tasks.get(s(value, "task_id")), s(conversation, "id"), botId, direct)) questions.add(value);
        String stamp = permissions.toString() + questions.toString() + pendingActions;
        if (stamp.equals(inboxStamp)) return;
        inboxStamp = stamp; inbox.removeAllViews();
        for (JSONObject value : permissions) {
            String id = s(value, "id"); LinearLayout card = ui.column(10); card.setBackground(ui.shape(ui.surface, 14));
            card.addView(ui.strong(name(s(value, "employee_id")) + t(" 请求授权", " needs approval"), 13)); ui.gap(card, 6);
            TextView detail = ui.text(s(value, "capability") + " · " + s(value, "resource") + "\n" + s(value, "reason"), 12, ui.muted); detail.setTextIsSelectable(true); card.addView(detail); ui.gap(card, 8);
            LinearLayout actions = ui.row();
            TextView deny = ui.button(t("拒绝", "Deny"), false, () -> resolvePermission(value, false, false));
            TextView allow = ui.button(t("允许一次", "Allow once"), true, () -> resolvePermission(value, true, false));
            TextView always = ui.button(t("本项目", "Project"), false, () -> confirm(t("持续授权此项目？", "Allow for this project?"), s(value, "capability") + "\n" + t("后续操作将按电脑端的项目策略自动放行，可在电脑设置中撤销。", "Future operations use the saved project policy. Revoke it in computer Settings."), () -> resolvePermission(value, true, true)));
            for (TextView action : new TextView[]{deny, allow, always}) { action.setEnabled(!pendingActions.contains(id)); action.setTextSize(11); action.setPadding(4, ui.dp(10), 4, ui.dp(10)); actions.addView(action, new LinearLayout.LayoutParams(0, -2, 1)); }
            card.addView(actions); inbox.addView(card); ui.gap(inbox, 8);
        }
        for (JSONObject value : questions) {
            String id = s(value, "id"); LinearLayout card = ui.column(10); card.setBackground(ui.shape(ui.surface, 14));
            card.addView(ui.strong(name(s(value, "employee_id")) + t(" 等待你的选择", " is waiting for you"), 13)); ui.gap(card, 8);
            card.addView(ui.text(s(value, "question"), 14, ui.ink)); ui.gap(card, 8);
            JSONArray options = value.optJSONArray("options");
            if (options != null) for (int i = 0; i < options.length(); i++) {
                final int choice = i; JSONObject option = options.optJSONObject(i);
                TextView button = ui.button(s(option, "label") + (s(option, "description").isEmpty() ? "" : "\n" + s(option, "description")), false, () -> answer(value, object("choice_index", choice)));
                button.setGravity(Gravity.START | Gravity.CENTER_VERTICAL); button.setEnabled(!pendingActions.contains(id)); card.addView(button); ui.gap(card, 5);
            }
            LinearLayout actions = ui.row();
            TextView custom = ui.button(t("自定义回答", "Custom answer"), false, () -> prompt(t("回答", "Your answer"), "", "", text -> answer(value, object("text", text))));
            TextView cancel = ui.button(t("取消此问题", "Cancel question"), false, () -> answer(value, object("cancelled", true)));
            custom.setEnabled(!pendingActions.contains(id)); cancel.setEnabled(!pendingActions.contains(id)); actions.addView(custom, new LinearLayout.LayoutParams(0, -2, 1)); actions.addView(cancel, new LinearLayout.LayoutParams(0, -2, 1));
            card.addView(actions); inbox.addView(card); ui.gap(inbox, 8);
        }
        inboxScroll.setVisibility(permissions.isEmpty() && questions.isEmpty() ? View.GONE : View.VISIBLE); resizeInbox();
    }
    private void resizeInbox() {
        if (!inChat || inboxScroll == null || inboxScroll.getVisibility() == View.GONE) return;
        int available = Math.max(ui.dp(200), root.getHeight() - root.getPaddingTop() - root.getPaddingBottom());
        int cap = Math.max(ui.dp(70), Math.min(ui.dp(210), (int) (available * .30f)));
        inbox.measure(View.MeasureSpec.makeMeasureSpec(Math.max(1, root.getWidth()), View.MeasureSpec.AT_MOST), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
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
    private void filesView() {
        if (project == null || s(project, "root_path").isEmpty()) { empty(t("先选择工作目录", "Choose a working folder"), t("文件位于电脑项目中。在项目页选择目录后再查看。", "Choose a computer project in Projects to browse its files.")); body.addView(ui.button(t("选择项目", "Choose project"), false, () -> { tab = "projects"; showHome(); })); return; }
        caption(s(project, "name") + " · " + t("只读查看", "Read only"));
        EditText search = input(t("搜索文件路径", "Filter file paths"), false, 300); body.addView(search, new LinearLayout.LayoutParams(-1, ui.dp(48))); ui.gap(body, 14);
        LinearLayout rows = ui.column(0); body.addView(rows); TextView loading = ui.text(t("正在读取文件…", "Loading files…"), 14, ui.muted); rows.addView(loading);
        ApiClient client = api; String id = s(project, "id"); int nav = navigation;
        read(() -> client.getArray("/api/files?project_id=" + q(id)), files -> {
            if (nav != navigation || !tab.equals("files")) return;
            Consumer<String> filter = query -> {
                rows.removeAllViews(); int shown = 0, matched = 0;
                for (int i = 0; i < files.length(); i++) {
                    String path = files.optString(i); if (!path.toLowerCase(Locale.ROOT).contains(query.toLowerCase(Locale.ROOT))) continue;
                    matched++; if (shown++ >= 100) continue;
                    rows.addView(listRow(path.substring(path.lastIndexOf('/') + 1), path, "files", () -> openFile(id, path, false)));
                }
                if (matched == 0) rows.addView(ui.text(t("没有匹配的文件。", "No matching files."), 14, ui.muted));
                if (matched > 100) rows.addView(ui.text(t("展示前 100 项，输入路径继续筛选。", "Showing the first 100. Filter by path to find more."), 12, ui.muted));
            };
            filter.accept(""); search.addTextChangedListener(new TextWatcher() {
                @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
                @Override public void onTextChanged(CharSequence text, int start, int before, int count) { filter.accept(text.toString()); }
                @Override public void afterTextChanged(Editable text) {}
            });
        });
    }
    private void openFile(String projectId, String path, boolean diff) {
        if (api == null) return; ApiClient client = api; int nav = ++navigation;
        read(() -> client.getObject((diff ? "/api/diff" : "/api/file") + "?project_id=" + q(projectId) + "&path=" + q(path)), value -> {
            if (nav != navigation) return;
            saveDraft(); composer = null; inChat = false; stopStream(); root.removeAllViews(); filePath = path;
            fileContent = s(value, diff ? "diff" : "content");
            LinearLayout header = ui.row(); header.addView(ui.iconButton("back", t("返回文件", "Back to files"), () -> { tab = "files"; showHome(); }));
            TextView name = ui.strong(path.substring(path.lastIndexOf('/') + 1), 16); name.setSingleLine(true); name.setEllipsize(TextUtils.TruncateAt.END); header.addView(name, new LinearLayout.LayoutParams(0, ui.dp(54), 1)); name.setGravity(Gravity.CENTER_VERTICAL);
            header.addView(ui.iconButton("copy", t("复制内容", "Copy content"), () -> copy(fileContent))); root.addView(header); addNotice();
            LinearLayout controls = ui.row();
            controls.addView(ui.button(diff ? t("查看源码", "Source") : "Diff", false, () -> openFile(projectId, path, !diff)), new LinearLayout.LayoutParams(0, -2, 1));
            controls.addView(ui.button(t("另存到手机", "Save to phone"), false, this::saveFile), new LinearLayout.LayoutParams(0, -2, 1)); root.addView(controls);
            TextView location = ui.text(path + (diff ? " · " + s(value, "baseline") + " · +" + value.optInt("additions") + " −" + value.optInt("deletions") : ""), 11, ui.muted); location.setPadding(ui.dp(16), ui.dp(12), ui.dp(16), ui.dp(12)); root.addView(location);
            if (value.optBoolean("binary")) fileContent = t("二进制文件无法显示文本 Diff。", "Text diff unavailable for binary files.");
            if (value.optBoolean("truncated")) showNotice(t("Diff 超出显示限制，已截断。", "Diff exceeds display limit and is truncated."), true);
            ScrollView scroll = new ScrollView(this); TextView code = ui.text(fileContent.isEmpty() ? t("（空）", "(Empty)") : fileContent, 13, ui.ink);
            code.setTypeface(Typeface.MONOSPACE); code.setTextIsSelectable(true); code.setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(30)); scroll.addView(code); root.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        });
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
