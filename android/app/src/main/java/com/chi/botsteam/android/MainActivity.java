package com.chi.botsteam.android;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.Intent;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Build;
import android.os.Bundle;
import android.provider.DocumentsContract;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.text.method.PasswordTransformationMethod;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.webkit.ClientCertRequest;
import android.webkit.CookieManager;
import android.webkit.HttpAuthHandler;
import android.webkit.PermissionRequest;
import android.webkit.SafeBrowsingResponse;
import android.webkit.SslErrorHandler;
import android.webkit.URLUtil;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebStorage;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;

import java.io.ByteArrayInputStream;
import java.io.OutputStream;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;

import javax.net.ssl.SSLException;

public final class MainActivity extends Activity {
    private static final int ACCENT = 0xFF4F46E5, INK = 0xFF182235, MUTED = 0xFF64748B;
    private static final int PICK_FILES = 41, SAVE_FILE = 42;
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private CredentialStore store;
    private Future<?> operation;
    private NativeClient network;
    private int generation;
    private boolean destroyed;
    private LinearLayout root;
    private EditText urlInput, tokenInput;
    private Button connectButton, clearButton;
    private TextView connectionStatus, pageMessage;
    private CheckBox revealToken;
    private ProgressBar progress;
    private LinearLayout pageOverlay;
    private WebView webView;
    private String connectedOrigin;
    private boolean pageFailed;
    private ValueCallback<Uri[]> fileCallback;
    private String pendingDownload;
    private OnBackInvokedCallback backCallback;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        // WebView credentials and the visible token never enter screenshots/recents previews.
        getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE);
        if (Build.VERSION.SDK_INT >= 30) getWindow().setDecorFitsSystemWindows(false);
        root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setBackgroundColor(0xFFF4F6FA);
        root.setSaveEnabled(false);
        if (Build.VERSION.SDK_INT >= 30) {
            root.setOnApplyWindowInsetsListener((view, insets) -> {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
                return WindowInsets.CONSUMED;
            });
        }
        setContentView(root);
        store = new CredentialStore(getApplicationContext());
        WebView.setWebContentsDebuggingEnabled(BuildConfig.DEBUG);
        CookieManager.getInstance().setAcceptCookie(true);
        if (Build.VERSION.SDK_INT >= 27) WebView.startSafeBrowsing(getApplicationContext(), null);
        if (Build.VERSION.SDK_INT >= 33) {
            backCallback = this::handleBack;
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(
                    OnBackInvokedDispatcher.PRIORITY_DEFAULT, backCallback);
        }
        showConnection(null, state != null && state.getBoolean("browser"));
    }

    private void showConnection(String message, boolean restoreBrowser) {
        cancelOperation();
        destroyBrowser();
        connectedOrigin = null;
        root.removeAllViews();
        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        LinearLayout content = column(28);
        scroll.addView(content, new ScrollView.LayoutParams(-1, -2));
        root.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));

        TextView mark = label("B / T", 18, Color.WHITE);
        mark.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        mark.setGravity(Gravity.CENTER);
        mark.setBackground(rounded(ACCENT, 18));
        content.addView(mark, new LinearLayout.LayoutParams(dp(66), dp(66)));
        space(content, 24);
        TextView title = label("Your team. One connection.", 28, INK);
        title.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        content.addView(title);
        space(content, 10);
        content.addView(label("Connect to your BotsTeam server. Your existing workspace opens here, securely.", 16, MUTED));
        space(content, 26);

        LinearLayout card = column(20);
        card.setBackground(rounded(Color.WHITE, 20));
        card.setElevation(dp(1));
        content.addView(card, new LinearLayout.LayoutParams(-1, -2));
        card.addView(label("SERVER URL", 12, MUTED));
        urlInput = new EditText(this);
        urlInput.setHint("https://bots.example.com");
        urlInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        prepareInput(urlInput, 2048);
        urlInput.setImeOptions(EditorInfo.IME_ACTION_NEXT | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        card.addView(urlInput, new LinearLayout.LayoutParams(-1, dp(58)));
        space(card, 18);
        card.addView(label("REMOTE ACCESS TOKEN", 12, MUTED));
        tokenInput = new EditText(this);
        tokenInput.setHint("Paste your remote token");
        tokenInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        tokenInput.setTransformationMethod(PasswordTransformationMethod.getInstance());
        prepareInput(tokenInput, SecurityRules.MAX_TOKEN_LENGTH);
        tokenInput.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_EXTRACT_UI
                | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        tokenInput.setOnEditorActionListener((view, action, event) -> {
            if (action == EditorInfo.IME_ACTION_GO) { connect(); return true; }
            return false;
        });
        card.addView(tokenInput, new LinearLayout.LayoutParams(-1, dp(58)));
        revealToken = new CheckBox(this);
        revealToken.setText("Show token");
        revealToken.setTextColor(MUTED);
        revealToken.setSaveEnabled(false);
        revealToken.setOnCheckedChangeListener((button, checked) -> {
            tokenInput.setTransformationMethod(checked ? null : PasswordTransformationMethod.getInstance());
            tokenInput.setSelection(tokenInput.length());
        });
        card.addView(revealToken);
        space(card, 12);
        connectButton = button("Connect securely", true);
        connectButton.setOnClickListener(view -> connect());
        card.addView(connectButton, new LinearLayout.LayoutParams(-1, dp(52)));
        connectionStatus = label(message == null ? "Loading saved connection…" : message, 14, MUTED);
        connectionStatus.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        space(content, 18);
        content.addView(connectionStatus);
        space(content, 16);
        content.addView(label("HTTPS only · Token encrypted on this device\nCreate or rotate remote tokens on your server locally.", 13, MUTED));
        space(content, 20);
        clearButton = button("Clear saved connection", false);
        clearButton.setOnClickListener(view -> new AlertDialog.Builder(this)
                .setTitle("Clear this connection?")
                .setMessage("Remove the saved URL, encrypted token, cookies and website data from this app. This does not revoke the token on your server.")
                .setNegativeButton("Cancel", null)
                .setPositiveButton("Clear", (dialog, which) -> clearConnection()).show());
        content.addView(clearButton, new LinearLayout.LayoutParams(-1, dp(48)));
        setBusy(true);
        int request = generation;
        operation = worker.submit(() -> {
            try {
                CredentialStore.Connection saved = store.load();
                runOnUiThread(() -> {
                    if (!current(request)) return;
                    setBusy(false);
                    if (saved != null) {
                        urlInput.setText(saved.origin);
                        tokenInput.setText(saved.token);
                        if (restoreBrowser) { openBrowser(saved.origin); return; }
                    }
                    if (message == null) connectionStatus.setText(saved == null
                            ? "Enter your server origin and remote token to begin."
                            : "Saved connection ready. Tap Connect to sign in again.");
                });
            } catch (Exception exception) {
                runOnUiThread(() -> {
                    if (!current(request)) return;
                    setBusy(false);
                    connectionStatus.setText("Saved credentials cannot be decrypted. Clear this connection and enter them again.");
                });
            }
        });
    }

    private void prepareInput(EditText input, int maximum) {
        input.setSingleLine(true);
        input.setTextSize(16);
        input.setTextColor(INK);
        input.setSaveEnabled(false);
        input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(maximum)});
    }

    private void connect() {
        if (!connectButton.isEnabled()) return;
        final String origin;
        try { origin = SecurityRules.origin(urlInput.getText().toString()); }
        catch (IllegalArgumentException exception) {
            urlInput.setError(exception.getMessage());
            urlInput.requestFocus();
            return;
        }
        final String token = tokenInput.getText().toString().trim();
        if (token.trim().isEmpty() || token.length() > SecurityRules.MAX_TOKEN_LENGTH) {
            tokenInput.setError("Enter a remote access token.");
            tokenInput.requestFocus();
            return;
        }
        ((InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(tokenInput.getWindowToken(), 0);
        revealToken.setChecked(false);
        cancelOperation();
        int request = generation;
        setBusy(true);
        connectionStatus.setText("Signing in over HTTPS…");
        NativeClient client = new NativeClient();
        network = client;
        operation = worker.submit(() -> {
            try {
                String cookie = client.login(origin, token);
                if (Thread.currentThread().isInterrupted()) return;
                store.save(origin, token);
                runOnUiThread(() -> {
                    if (!current(request)) return;
                    // Replace authentication cookies, but retain origin-isolated drafts
                    // and preferences. Only explicit Clear connection erases web storage.
                    CookieManager cookies = CookieManager.getInstance();
                    cookies.removeAllCookies(removed -> {
                        if (!current(request)) return;
                        cookies.setCookie(origin + "/", cookie, accepted -> {
                            if (!current(request)) return;
                            if (!accepted) {
                                setBusy(false);
                                connectionStatus.setText("Android WebView rejected the session cookie. Update Android System WebView and retry.");
                                return;
                            }
                            cookies.flush();
                            tokenInput.setText("");
                            openBrowser(origin);
                        });
                    });
                });
            } catch (Exception exception) {
                String error = safeError(exception);
                runOnUiThread(() -> {
                    if (!current(request)) return;
                    setBusy(false);
                    connectionStatus.setText(error);
                });
            }
        });
    }

    private void clearConnection() {
        cancelOperation();
        destroyBrowser();
        urlInput.setText("");
        tokenInput.setText("");
        revealToken.setChecked(false);
        setBusy(true);
        connectionStatus.setText("Clearing connection…");
        int request = generation;
        WebStorage.getInstance().deleteAllData();
        CookieManager.getInstance().removeAllCookies(removed -> CookieManager.getInstance().flush());
        operation = worker.submit(() -> {
            String result;
            try { store.clear(); result = "Connection cleared. You can connect to another server."; }
            catch (Exception exception) { result = "Could not fully clear credentials. Clear this app's storage in Android Settings."; }
            String message = result;
            runOnUiThread(() -> {
                if (!current(request)) return;
                setBusy(false);
                connectionStatus.setText(message);
            });
        });
    }

    private void setBusy(boolean busy) {
        urlInput.setEnabled(!busy);
        tokenInput.setEnabled(!busy);
        revealToken.setEnabled(!busy);
        connectButton.setEnabled(!busy);
        connectButton.setText(busy ? "Please wait…" : "Connect securely");
        // Clearing is also the cancellation action while a connection is in progress.
        clearButton.setEnabled(true);
    }

    @SuppressLint("SetJavaScriptEnabled")
    static void hardenWebView(WebView view) {
        WebSettings settings = view.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setAllowFileAccessFromFileURLs(false);
        settings.setAllowUniversalAccessFromFileURLs(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setSafeBrowsingEnabled(true);
        settings.setGeolocationEnabled(false);
        settings.setMediaPlaybackRequiresUserGesture(true);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        settings.setSupportMultipleWindows(false);
        CookieManager.getInstance().setAcceptThirdPartyCookies(view, false);
        view.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        view.setSaveEnabled(false);
    }

    private void openBrowser(String origin) {
        destroyBrowser();
        if (tokenInput != null) tokenInput.setText("");
        connectedOrigin = origin;
        root.removeAllViews();
        LinearLayout toolbar = new LinearLayout(this);
        toolbar.setGravity(Gravity.CENTER_VERTICAL);
        toolbar.setPadding(dp(8), 0, dp(8), 0);
        Button back = button("‹ Back", false);
        back.setContentDescription("Go back, or return to the connection screen");
        back.setOnClickListener(view -> handleBack());
        toolbar.addView(back, new LinearLayout.LayoutParams(dp(84), dp(52)));
        TextView heading = label(Uri.parse(origin).getAuthority(), 14, INK);
        heading.setSingleLine(true);
        heading.setEllipsize(TextUtils.TruncateAt.END);
        heading.setGravity(Gravity.CENTER);
        toolbar.addView(heading, new LinearLayout.LayoutParams(0, dp(52), 1));
        Button connection = button("Connection", false);
        connection.setOnClickListener(view -> showConnection(null, false));
        toolbar.addView(connection, new LinearLayout.LayoutParams(dp(112), dp(52)));
        root.addView(toolbar, new LinearLayout.LayoutParams(-1, dp(56)));
        progress = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        progress.setMax(100);
        root.addView(progress, new LinearLayout.LayoutParams(-1, dp(3)));
        FrameLayout frame = new FrameLayout(this);
        root.addView(frame, new LinearLayout.LayoutParams(-1, 0, 1));
        webView = new WebView(this);
        hardenWebView(webView);
        webView.clearCache(true);
        webView.setWebViewClient(new WorkspaceClient());
        webView.setWebChromeClient(new WorkspaceChrome());
        webView.setDownloadListener((url, userAgent, disposition, mime, length) -> chooseDownload(url, disposition, mime));
        frame.addView(webView, new FrameLayout.LayoutParams(-1, -1));
        pageOverlay = column(28);
        pageOverlay.setGravity(Gravity.CENTER);
        pageOverlay.setBackgroundColor(0xFFF4F6FA);
        pageMessage = label("Opening secure workspace…", 17, INK);
        pageMessage.setGravity(Gravity.CENTER);
        pageMessage.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        pageOverlay.addView(pageMessage);
        space(pageOverlay, 20);
        Button retry = button("Retry workspace", true);
        retry.setOnClickListener(view -> {
            if (webView != null) {
                pageFailed = false;
                pageMessage.setText("Opening secure workspace…");
                webView.loadUrl(connectedOrigin + "/");
            }
        });
        pageOverlay.addView(retry, new LinearLayout.LayoutParams(-1, dp(50)));
        frame.addView(pageOverlay, new FrameLayout.LayoutParams(-1, -1));
        pageFailed = false;
        webView.loadUrl(origin + "/");
    }

    private final class WorkspaceClient extends WebViewClient {
        @Override public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            String url = request.getUrl().toString();
            if (SecurityRules.sameOrigin(connectedOrigin, url)) {
                if (request.isForMainFrame() && "/remote-login.html".equals(request.getUrl().getPath())) {
                    showConnection("Your remote session needs a new login. Reconnect below.", false);
                    return true;
                }
                return false;
            }
            if (request.isForMainFrame() && SecurityRules.externalHttps(url)) {
                try { startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)).addCategory(Intent.CATEGORY_BROWSABLE)); }
                catch (ActivityNotFoundException exception) { toast("No browser is available for this HTTPS link."); }
            } else if (request.isForMainFrame()) {
                toast("Blocked: only HTTPS web links are supported.");
            }
            return true;
        }

        @Override public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
            String scheme = request.getUrl().getScheme();
            if ("https".equalsIgnoreCase(scheme) && SecurityRules.externalHttps(request.getUrl().toString())) return null;
            return new WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", java.util.Collections.emptyMap(),
                    new ByteArrayInputStream(new byte[0]));
        }

        @Override public void onPageStarted(WebView view, String url, android.graphics.Bitmap icon) {
            if (view != webView) return;
            if (!SecurityRules.sameOrigin(connectedOrigin, url)) {
                view.stopLoading();
                pageError("Navigation blocked. Only your server can open inside BotsTeam.");
                return;
            }
            pageFailed = false;
            progress.setVisibility(View.VISIBLE);
        }

        @Override public void onPageFinished(WebView view, String url) {
            if (view != webView || pageFailed) return;
            progress.setVisibility(View.INVISIBLE);
            pageOverlay.setVisibility(View.GONE);
            CookieManager.getInstance().flush();
        }

        @Override public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            if (view == webView && request.isForMainFrame()) pageError("Workspace unavailable. Check your connection and server, then retry.");
        }

        @Override public void onReceivedHttpError(WebView view, WebResourceRequest request, WebResourceResponse response) {
            if (view != webView || !SecurityRules.sameOrigin(connectedOrigin, request.getUrl().toString())) return;
            int status = response.getStatusCode();
            if (status == 401 || (status == 403 && (request.isForMainFrame()
                    || "/api/session".equals(request.getUrl().getPath())))) {
                showConnection(status == 401 ? "Your session expired or was revoked (401). Reconnect below."
                        : "Remote access is disabled or denied (403). Check the server locally.", false);
            } else if (request.isForMainFrame()) pageError("The server returned HTTP " + status + ". You can retry or change connection.");
        }

        @Override public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
            handler.cancel();
            if (view == webView) pageError("TLS verification failed. Fix the server certificate; insecure connections are never allowed.");
        }

        @Override public void onReceivedHttpAuthRequest(WebView view, HttpAuthHandler handler, String host, String realm) { handler.cancel(); }
        @Override public void onReceivedClientCertRequest(WebView view, ClientCertRequest request) { request.cancel(); }
        @Override public void onSafeBrowsingHit(WebView view, WebResourceRequest request, int threatType, SafeBrowsingResponse response) {
            if (Build.VERSION.SDK_INT >= 27) response.backToSafety(true);
            if (view == webView) pageError("Android Safe Browsing blocked this page.");
        }
        @Override public boolean onRenderProcessGone(WebView view, android.webkit.RenderProcessGoneDetail detail) {
            if (view == webView) showConnection("Android WebView stopped. Reconnect to reopen your workspace.", false);
            return true;
        }
    }

    private final class WorkspaceChrome extends WebChromeClient {
        @Override public void onProgressChanged(WebView view, int value) {
            if (view == webView) progress.setProgress(value);
        }
        @Override public void onPermissionRequest(PermissionRequest request) { request.deny(); }
        @Override public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
            if (view != webView) { callback.onReceiveValue(null); return true; }
            if (fileCallback != null) fileCallback.onReceiveValue(null);
            fileCallback = callback;
            Intent picker = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE);
            List<String> types = new ArrayList<>();
            for (String type : params.getAcceptTypes()) {
                if (type != null && type.matches("[a-zA-Z0-9!#$&^_.+*-]+/[a-zA-Z0-9!#$&^_.+*-]+")) types.add(type);
            }
            picker.setType(types.size() == 1 ? types.get(0) : "*/*");
            if (types.size() > 1) picker.putExtra(Intent.EXTRA_MIME_TYPES, types.toArray(new String[0]));
            picker.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, params.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE);
            picker.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            try { startActivityForResult(picker, PICK_FILES); }
            catch (ActivityNotFoundException exception) {
                fileCallback.onReceiveValue(null);
                fileCallback = null;
                toast("No Android document picker is available.");
            }
            return true;
        }
    }

    private void chooseDownload(String url, String disposition, String mime) {
        if (!SecurityRules.sameOrigin(connectedOrigin, url)) { toast("Only same-origin HTTPS downloads are supported."); return; }
        if (pendingDownload != null) { toast("A save dialog is already open."); return; }
        pendingDownload = url;
        String type = mime != null && mime.matches("[a-zA-Z0-9!#$&^_.+-]+/[a-zA-Z0-9!#$&^_.+-]+")
                ? mime : "application/octet-stream";
        Intent picker = new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                .setType(type).putExtra(Intent.EXTRA_TITLE, SecurityRules.safeFilename(URLUtil.guessFileName(url, disposition, type)));
        try { startActivityForResult(picker, SAVE_FILE); }
        catch (ActivityNotFoundException exception) { pendingDownload = null; toast("No Android save dialog is available."); }
    }

    @Override protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == PICK_FILES && fileCallback != null) {
            List<Uri> selected = new ArrayList<>();
            if (resultCode == RESULT_OK && data != null) {
                ClipData clips = data.getClipData();
                if (clips != null) {
                    for (int i = 0; i < Math.min(clips.getItemCount(), 32); i++) addContentUri(selected, clips.getItemAt(i).getUri());
                } else addContentUri(selected, data.getData());
            }
            fileCallback.onReceiveValue(selected.isEmpty() ? null : selected.toArray(new Uri[0]));
            fileCallback = null;
        } else if (requestCode == SAVE_FILE) {
            String url = pendingDownload;
            pendingDownload = null;
            Uri destination = data == null ? null : data.getData();
            if (resultCode == RESULT_OK && destination != null && "content".equals(destination.getScheme())
                    && url != null && SecurityRules.sameOrigin(connectedOrigin, url)) saveDownload(url, destination);
        }
    }

    private void addContentUri(List<Uri> selected, Uri uri) {
        if (uri != null && "content".equals(uri.getScheme())) selected.add(uri);
    }

    private void saveDownload(String url, Uri destination) {
        cancelOperation();
        int request = generation;
        String origin = connectedOrigin;
        String cookie = CookieManager.getInstance().getCookie(url);
        NativeClient client = new NativeClient();
        network = client;
        progress.setIndeterminate(true);
        progress.setVisibility(View.VISIBLE);
        toast("Saving file… Keep BotsTeam open until it finishes.");
        operation = worker.submit(() -> {
            String result;
            try (OutputStream out = getContentResolver().openOutputStream(destination, "wt")) {
                if (out == null) throw new NativeClient.Failure("The selected document cannot be written.");
                client.download(origin, url, cookie, out);
                result = "Download saved.";
            } catch (Exception exception) {
                try { DocumentsContract.deleteDocument(getContentResolver(), destination); } catch (Exception ignored) { /* Provider may refuse deletion. */ }
                result = safeError(exception);
            }
            String message = result;
            runOnUiThread(() -> {
                if (!current(request) || webView == null) return;
                progress.setIndeterminate(false);
                progress.setVisibility(View.INVISIBLE);
                toast(message);
            });
        });
    }

    private static String safeError(Exception exception) {
        if (exception instanceof NativeClient.Failure) return exception.getMessage();
        if (exception instanceof SSLException) return "TLS verification failed. Check the server certificate; no insecure override is available.";
        if (exception instanceof java.net.SocketTimeoutException) return "The connection timed out. Check your network and retry.";
        if (exception instanceof java.io.IOException) return "Unable to reach the server or save the file. Check your network and retry.";
        return "The secure operation could not be completed. Check the server response or clear the saved connection and retry.";
    }

    private void pageError(String message) {
        pageFailed = true;
        progress.setVisibility(View.INVISIBLE);
        pageMessage.setText(message);
        pageOverlay.setVisibility(View.VISIBLE);
    }

    private void handleBack() {
        if (webView != null && webView.canGoBack() && !pageFailed) webView.goBack();
        else if (webView != null) showConnection(null, false);
        else finish();
    }

    // API 33+ uses the platform OnBackInvokedCallback registered in onCreate.
    @SuppressLint("GestureBackNavigation")
    @Override public void onBackPressed() { handleBack(); }

    private void cancelOperation() {
        generation++;
        if (network != null) network.cancel();
        network = null;
        if (operation != null) operation.cancel(true);
        operation = null;
    }

    private boolean current(int request) { return !destroyed && !isFinishing() && generation == request; }

    private void destroyBrowser() {
        if (fileCallback != null) { fileCallback.onReceiveValue(null); fileCallback = null; }
        pendingDownload = null;
        if (webView == null) return;
        WebView old = webView;
        webView = null;
        old.stopLoading();
        old.setWebChromeClient(null);
        old.setWebViewClient(new WebViewClient());
        old.setDownloadListener(null);
        ((ViewGroup) old.getParent()).removeView(old);
        old.clearCache(true);
        old.clearHistory();
        old.destroy();
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        state.putBoolean("browser", webView != null);
        super.onSaveInstanceState(state);
    }

    @Override protected void onPause() {
        if (webView != null) webView.onPause();
        if (tokenInput != null && revealToken != null) revealToken.setChecked(false);
        CookieManager.getInstance().flush();
        super.onPause();
    }

    @Override protected void onResume() {
        super.onResume();
        if (webView != null) webView.onResume();
    }

    @Override protected void onDestroy() {
        destroyed = true;
        cancelOperation();
        destroyBrowser();
        worker.shutdownNow();
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) {
            getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback);
        }
        super.onDestroy();
    }

    private LinearLayout column(int padding) {
        LinearLayout layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setPadding(dp(padding), dp(padding), dp(padding), dp(padding));
        return layout;
    }
    private TextView label(String text, int size, int color) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(size);
        view.setTextColor(color);
        view.setLineSpacing(dp(3), 1);
        return view;
    }
    private Button button(String text, boolean primary) {
        Button view = new Button(this);
        view.setText(text);
        view.setTextSize(14);
        view.setAllCaps(false);
        view.setTextColor(primary ? Color.WHITE : ACCENT);
        view.setBackgroundTintList(null);
        view.setBackground(rounded(primary ? ACCENT : Color.TRANSPARENT, 12));
        return view;
    }
    private GradientDrawable rounded(int color, int radius) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(color);
        drawable.setCornerRadius(dp(radius));
        return drawable;
    }
    private void space(LinearLayout parent, int height) { parent.addView(new View(this), new LinearLayout.LayoutParams(1, dp(height))); }
    private int dp(int value) { return Math.round(value * getResources().getDisplayMetrics().density); }
    private void toast(String message) { Toast.makeText(this, message, Toast.LENGTH_LONG).show(); }
}
