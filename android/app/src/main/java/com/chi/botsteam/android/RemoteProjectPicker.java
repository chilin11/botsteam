package com.chi.botsteam.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Dialog;
import android.os.Handler;
import android.os.Looper;
import android.text.InputType;
import android.view.View;
import android.view.WindowManager;
import android.widget.EditText;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;

/**
 * Open a remote (SSH) project from the phone, like the desktop "Open remote project": pick a host
 * saved on the computer, connect it with the computer's saved credentials (host-key, first helper
 * install and a missing password are explicit decisions here), browse the remote folders, create
 * one, then open it. Hosts themselves are still added on the computer. Every mutation is sent once;
 * a lost answer is never repeated automatically.
 */
final class RemoteProjectPicker {
    /** One-off secret entry owned by the activity (never stored, cleartext LAN refused). */
    interface Secrets { void ask(String account, boolean key, String reason, Consumer<String> submit, Runnable cancelled); }

    private final Activity activity;
    private final NativeUi ui;
    private final ApiClient client;
    private final ComputerFolderPicker.Requests requests;
    private final BooleanSupplier valid;
    private final Consumer<JSONObject> opened;
    private final Consumer<Exception> expired;
    private final Secrets secrets;
    private final Handler main = new Handler(Looper.getMainLooper());
    private Dialog sheet;
    private AlertDialog inputDialog;
    private LinearLayout rows, browseBar;
    private TextView where, use;
    private JSONObject profile, listing;
    private String connection = "", current = "";
    private boolean hidden, busy;
    private int generation;

    RemoteProjectPicker(Activity activity, NativeUi ui, ApiClient client, ComputerFolderPicker.Requests requests, BooleanSupplier valid,
                        Consumer<JSONObject> opened, Consumer<Exception> expired, Secrets secrets) {
        this.activity = activity; this.ui = ui; this.client = client; this.requests = requests; this.valid = valid;
        this.opened = opened; this.expired = expired; this.secrets = secrets;
    }
    private String t(String zh, String en) { return activity.getResources().getBoolean(R.bool.ui_chinese) ? zh : en; }
    private static String s(JSONObject value, String key) { return ChatState.string(value, key); }
    private static String q(String value) {
        try { return java.net.URLEncoder.encode(value, "UTF-8"); } catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
    }
    private static JSONObject object(Object... values) {
        JSONObject out = new JSONObject();
        try { for (int i = 0; i < values.length; i += 2) out.put((String) values[i], values[i + 1]); } catch (Exception impossible) { throw new IllegalArgumentException(impossible); }
        return out;
    }
    private static int status(Exception error) { return error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0; }
    private static String serverText(Exception error) {
        if (!(error instanceof ApiClient.Failure)) return "";
        try { return SshState.bounded(s(new JSONObject(((ApiClient.Failure) error).body), "error"), 400); } catch (Exception none) { return ""; }
    }
    private boolean active(int seq) { return seq == generation && valid.getAsBoolean() && sheet != null && sheet.isShowing(); }
    Dialog openSheet() { return sheet != null && sheet.isShowing() ? sheet : null; }
    void close() {
        generation++; main.removeCallbacksAndMessages(null);
        if (inputDialog != null) { inputDialog.dismiss(); inputDialog = null; }
        if (sheet != null) { sheet.setOnDismissListener(null); sheet.dismiss(); sheet = null; }
    }

    void show() {
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(2), 0, ui.dp(8));
        where = ui.mono("", 12, ui.muted); where.setTextIsSelectable(true); where.setPadding(ui.dp(22), ui.dp(2), ui.dp(22), ui.dp(8)); content.addView(where);
        browseBar = ui.column(0); browseBar.setVisibility(View.GONE);
        use = ui.button(t("在此打开远程工程", "Open as remote project"), NativeUi.Kind.PRIMARY, this::openHere);
        LinearLayout.LayoutParams buttonParams = new LinearLayout.LayoutParams(-1, -2); buttonParams.setMargins(ui.dp(16), 0, ui.dp(16), ui.dp(8)); browseBar.addView(use, buttonParams);
        LinearLayout tools = ui.row(); tools.setPadding(ui.dp(14), 0, ui.dp(14), ui.dp(4));
        tools.addView(ui.chip(t("新建文件夹", "New folder"), "plus", this::createFolder));
        tools.addView(ui.chip(t("主目录", "Home"), "folder", () -> browse("")));
        TextView hiddenButton = ui.chip(t("显示隐藏", "Show hidden"), "eye", () -> {});
        hiddenButton.setOnClickListener(view -> { NativeHaptics.tick(view); hidden = !hidden; hiddenButton.setText(hidden ? t("隐藏隐藏项", "Hide hidden") : t("显示隐藏", "Show hidden")); render(); });
        tools.addView(hiddenButton);
        tools.addView(ui.chip(t("输入路径", "Type path"), "pencil", this::typePath));
        tools.addView(ui.chip(t("换主机", "Other host"), "chevron_left", this::hosts));
        HorizontalScrollView toolScroll = new HorizontalScrollView(activity); toolScroll.setHorizontalScrollBarEnabled(false); toolScroll.addView(tools); browseBar.addView(toolScroll);
        content.addView(browseBar);
        rows = ui.column(0); content.addView(rows);
        sheet = ui.sheet(t("打开远程工程", "Open remote project"), content, true);
        sheet.setOnDismissListener(dialog -> { generation++; main.removeCallbacksAndMessages(null); if (inputDialog != null) { inputDialog.dismiss(); inputDialog = null; } });
        sheet.show(); hosts();
    }

    private void note(String text, boolean error) {
        TextView note = ui.text(text, 12.5f, error ? ui.rose : ui.dim); note.setLineSpacing(0, 1.4f); note.setPadding(ui.dp(26), ui.dp(10), ui.dp(26), ui.dp(10)); rows.addView(note);
    }
    private void loading(String text) { rows.removeAllViews(); note(text, false); }
    private void failure(String text, Runnable retry) {
        rows.removeAllViews(); note(text, true);
        if (retry != null) rows.addView(button(t("重试", "Retry"), NativeUi.Kind.SUBTLE, retry));
        rows.addView(button(t("返回主机列表", "Back to hosts"), NativeUi.Kind.GHOST, this::hosts));
    }
    private TextView button(String label, NativeUi.Kind kind, Runnable click) {
        TextView button = ui.button(label, kind, click);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.setMargins(ui.dp(16), ui.dp(6), ui.dp(16), 0); button.setLayoutParams(params); return button;
    }
    private void failed(int seq, Exception error, Runnable retry) {
        if (!active(seq)) return;
        busy = false;
        if (status(error) == 401) { close(); expired.accept(error); return; }
        String text = serverText(error);
        failure(text.isEmpty() ? t("请求失败，请检查连接后重试。", "Request failed. Check the connection and retry.") : text, retry);
    }

    // ---------------------------------------------------------------- Hosts

    private void hosts() {
        int seq = ++generation; main.removeCallbacksAndMessages(null); busy = false; listing = null; connection = "";
        browseBar.setVisibility(View.GONE); where.setText(t("选择电脑上已保存的 SSH 主机", "Choose an SSH host saved on the computer"));
        loading(t("读取主机…", "Loading hosts…"));
        requests.run(() -> object("profiles", client.getArray("/api/ssh/profiles"), "live", client.getArray("/api/ssh/connections")), value -> {
            if (!active(seq)) return;
            rows.removeAllViews();
            JSONArray profiles = value.optJSONArray("profiles"), live = value.optJSONArray("live");
            int shown = 0;
            for (int i = 0; profiles != null && i < profiles.length(); i++) {
                JSONObject record = profiles.optJSONObject(i); JSONObject config = record == null ? null : record.optJSONObject("config");
                if (config == null) continue;
                String ready = readyConnection(live, s(record, "id"));
                String account = SshState.account(s(config, "user"), s(config, "hostname"), config.optInt("port"));
                String label = s(config, "label").isEmpty() ? account : s(config, "label");
                String detail = (ready.isEmpty() ? t("未连接", "Not connected") : t("已连接", "Connected")) + " · " + (s(config, "auth_method").equals("key") ? t("私钥", "key") : t("密码", "password"))
                        + (label.equals(account) ? "" : " · " + account);
                rows.addView(ui.sheetRow(ui.dot(ready.isEmpty() ? ui.dim : ui.emerald, 10, false), label, detail, false, () -> connect(record, ready)));
                shown++;
            }
            if (shown == 0) note(t("电脑上还没有 SSH 主机。请先在电脑端 设置 → Remote SSH 添加主机，之后就能在手机上选择远程文件夹。", "No SSH hosts on the computer yet. Add one on the computer (Settings → Remote SSH), then pick remote folders here."), false);
        }, error -> failed(seq, error, this::hosts));
    }
    private static String readyConnection(JSONArray live, String profileId) {
        for (int i = 0; live != null && i < live.length(); i++) {
            JSONObject value = live.optJSONObject(i);
            if (value != null && profileId.equals(s(value, "profile_id")) && s(value, "stage").equals("ready")) return s(value, "id");
        }
        return "";
    }

    // ---------------------------------------------------------------- Connect

    private void connect(JSONObject record, String ready) {
        profile = record;
        if (!ready.isEmpty()) { browseOn(ready, ""); return; }
        sendConnect("");
    }
    /** Empty credential = the computer's saved password/passphrase, exactly like Reconnect. Sent once. */
    private void sendConnect(String credential) {
        if (busy || profile == null) return;
        int seq = ++generation; busy = true; JSONObject config = profile.optJSONObject("config");
        where.setText(SshState.account(s(config, "user"), s(config, "hostname"), config == null ? 0 : config.optInt("port")));
        loading(t("正在连接…", "Connecting…"));
        String id = s(profile, "id"); int revision = profile.optInt("revision");
        requests.run(() -> client.send("POST", "/api/ssh/connections", object("profile_id", id, "profile_revision", revision, "credential", credential)),
                view -> { if (active(seq)) stage(seq, view, System.currentTimeMillis() + 60_000); }, error -> failed(seq, error, () -> sendConnect("")));
    }
    private void stage(int seq, JSONObject view, long deadline) {
        if (!active(seq)) return;
        String id = s(view, "id"), stage = s(view, "stage"), reason = s(view, "reason");
        if (stage.equals("ready")) { busy = false; browseOn(id, ""); }
        else if (stage.equals("awaiting_host_key") && view.optJSONObject("challenge") != null) { busy = false; hostKey(id, view.optJSONObject("challenge")); }
        else if (stage.equals("awaiting_install") && view.optJSONObject("install") != null) { busy = false; install(id, view.optJSONObject("install")); }
        else if (SshState.failed(stage)) {
            busy = false;
            if (SshState.credentialReason(reason)) askSecret(reason);
            else if (stage.equals("blocked")) failure(t("主机指纹与已信任记录不一致或已被撤销。这里不提供绕过；请在电脑端核实。", "The host key differs from the pinned record or was revoked. No bypass here; verify it on the computer.") + (reason.isEmpty() ? "" : "\n\n" + reason), null);
            else failure(reason.isEmpty() ? stage : SshState.bounded(reason, 600), () -> sendConnect(""));
        } else if (System.currentTimeMillis() >= deadline) { busy = false; failure(t("连接超时。", "Timed out."), () -> sendConnect("")); }
        else main.postDelayed(() -> {
            if (!active(seq)) return;
            requests.run(() -> client.getObject("/api/ssh/connections/" + q(id)), next -> stage(seq, next, deadline), error -> failed(seq, error, () -> sendConnect("")));
        }, 700);
    }
    private void askSecret(String reason) {
        JSONObject config = profile == null ? null : profile.optJSONObject("config"); if (config == null) { hosts(); return; }
        boolean key = s(config, "auth_method").equals("key"); int seq = generation;
        failure(t("电脑上没有可用的已保存凭据，或它被拒绝了。", "The computer has no usable saved credential, or it was rejected."), null);
        secrets.ask(SshState.account(s(config, "user"), s(config, "hostname"), config.optInt("port")), key, reason,
                secret -> { if (seq == generation && sheet != null && sheet.isShowing()) sendConnect(secret); }, () -> { });
    }
    private void hostKey(String id, JSONObject challenge) {
        int seq = generation; rows.removeAllViews();
        String fingerprint = s(challenge, "fingerprint"); List<String> known = new ArrayList<>(); JSONArray pinned = challenge.optJSONArray("known_fingerprints");
        for (int i = 0; pinned != null && i < pinned.length(); i++) if (!pinned.optString(i).isEmpty()) known.add(pinned.optString(i));
        boolean changed = SshState.hostKeyChanged(fingerprint, known);
        note(changed ? t("主机指纹已变更，只能在这里拒绝；请在电脑端核对后处理。", "The host key changed. It can only be rejected here; verify it on the computer.")
                : t("首次连接这台主机。请通过可信渠道核对完整指纹后再信任。", "First connection to this host. Compare the full fingerprint through a trusted channel before trusting it."), changed);
        note(SshState.bounded(s(challenge, "target"), 200) + " · " + SshState.bounded(s(challenge, "algorithm"), 60), false);
        TextView print = ui.mono(SshState.bounded(fingerprint, 400), 12.5f, ui.ink); print.setTextIsSelectable(true); print.setPadding(ui.dp(26), ui.dp(4), ui.dp(26), ui.dp(10)); rows.addView(print);
        if (!changed) rows.addView(button(t("信任并继续", "Trust & continue"), NativeUi.Kind.PRIMARY, () -> trust(seq, id, challenge, true)));
        rows.addView(button(t("拒绝", "Reject"), changed ? NativeUi.Kind.DANGER : NativeUi.Kind.SUBTLE, () -> trust(seq, id, challenge, false)));
    }
    private void trust(int seq, String id, JSONObject challenge, boolean accept) {
        if (!active(seq) || busy) return;
        int next = ++generation; busy = true; loading(accept ? t("正在继续连接…", "Continuing…") : t("正在拒绝…", "Rejecting…"));
        requests.run(() -> client.send("POST", "/api/ssh/connections/" + q(id) + "/trust", object("attempt_id", id, "challenge_id", s(challenge, "challenge_id"), "fingerprint", s(challenge, "fingerprint"), "accept", accept)), ok -> {
            if (!active(next)) return;
            if (accept) stage(next, object("id", id, "stage", "connecting"), System.currentTimeMillis() + 60_000); else hosts();
        }, error -> failed(next, error, null));
    }
    private void install(String id, JSONObject plan) {
        int seq = generation; rows.removeAllViews();
        note(t("确认后只在下面的私有目录安装并校验小型 helper；Pi、模型调用与 Provider 密钥留在电脑端，不改已有权限、不装项目依赖。",
                "Installs and verifies only the small helper in this private directory. Pi, model calls and Provider keys stay on the computer; existing permissions and project dependencies are unchanged."), false);
        TextView path = ui.mono(SshState.bounded(s(plan, "native_path"), 600) + "\n" + SshState.bounded(s(plan, "platform"), 80), 12, ui.ink);
        path.setTextIsSelectable(true); path.setPadding(ui.dp(26), ui.dp(4), ui.dp(26), ui.dp(10)); rows.addView(path);
        rows.addView(button(t("安装并继续", "Install & continue"), NativeUi.Kind.PRIMARY, () -> {
            if (!active(seq) || busy) return;
            int next = ++generation; busy = true; loading(t("正在安装 helper…", "Installing helper…"));
            requests.run(() -> client.send("POST", "/api/ssh/connections/" + q(id) + "/install", object("manifest_hash", s(plan, "manifest_hash"), "platform", s(plan, "platform"))),
                    ok -> { if (active(next)) stage(next, object("id", id, "stage", "installing"), System.currentTimeMillis() + 120_000); }, error -> failed(next, error, null));
        }));
        rows.addView(button(t("取消", "Cancel"), NativeUi.Kind.SUBTLE, this::hosts));
    }

    // ---------------------------------------------------------------- Browse

    private void browseOn(String id, String path) { connection = id; browse(path); }
    private void browse(String path) {
        if (connection.isEmpty()) { hosts(); return; }
        int seq = ++generation; String id = connection;
        browseBar.setVisibility(View.VISIBLE); use.setEnabled(false); use.setAlpha(.5f); loading(t("读取中…", "Loading…"));
        requests.run(() -> client.send("POST", "/api/ssh/connections/" + q(id) + "/directories", object("path", path)), value -> {
            if (!active(seq)) return;
            listing = value; current = s(value, "path"); where.setText(current); use.setEnabled(!current.isEmpty()); use.setAlpha(current.isEmpty() ? .5f : 1f); render();
        }, error -> {
            if (!active(seq)) return;
            if (status(error) == 401) { close(); expired.accept(error); return; }
            String text = serverText(error);
            rows.removeAllViews(); note(text.isEmpty() ? t("读取失败，请检查连接后重试。", "Could not load. Check the connection and retry.") : text, true);
            rows.addView(button(t("重试读取", "Retry loading"), NativeUi.Kind.SUBTLE, () -> browse(path)));
            if (listing != null && !current.isEmpty() && !current.equals(path)) rows.addView(button(t("回到 ", "Back to ") + current, NativeUi.Kind.GHOST, () -> browse(current)));
        });
    }
    private void render() {
        rows.removeAllViews(); if (listing == null) return;
        String parent = s(listing, "parent");
        if (!parent.isEmpty() && !parent.equals(current)) rows.addView(ui.sheetRow(ui.glyph("chevron_left", ui.muted, 20), t("上一级", "Up one level"), parent, false, () -> browse(parent)));
        JSONArray entries = listing.optJSONArray("entries"); int shown = 0, skipped = 0;
        for (int i = 0; entries != null && i < entries.length(); i++) {
            JSONObject entry = entries.optJSONObject(i); if (entry == null) continue;
            if (s(entry, "name").startsWith(".") && !hidden) { skipped++; continue; }
            String path = s(entry, "path");
            rows.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), s(entry, "name"), null, false, () -> browse(path))); shown++;
        }
        if (shown == 0) note(t("没有子文件夹", "No subfolders"), false);
        if (skipped > 0) note(t("已隐藏 " + skipped + " 个隐藏文件夹", skipped + " hidden folders not shown"), false);
    }
    private void typePath() {
        if (connection.isEmpty()) return;
        EditText field = ui.field(t("远程绝对路径", "Absolute remote path"), 4096); field.setText(current);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        inputDialog = new AlertDialog.Builder(activity).setTitle(t("前往远程文件夹", "Go to remote folder")).setView(field)
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("前往", "Go"), (dialog, which) -> browse(field.getText().toString().trim())).create();
        secureShow(inputDialog);
    }
    private void createFolder() {
        if (connection.isEmpty() || listing == null || current.isEmpty()) return;
        String parent = current, id = connection;
        EditText field = ui.field(t("文件夹名称，例如 my-app", "Folder name, e.g. my-app"), 255);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        LinearLayout content = ui.column(20); content.addView(field, new LinearLayout.LayoutParams(-1, -2));
        TextView message = ui.text("", 13, ui.rose); message.setPadding(0, ui.dp(10), 0, 0); message.setVisibility(View.GONE); content.addView(message);
        AlertDialog dialog = new AlertDialog.Builder(activity).setTitle(t("新建远程文件夹", "New remote folder"))
                .setMessage(t("将在远程主机上创建于：\n", "Create on the remote host inside:\n") + parent).setView(content)
                .setNegativeButton(t("取消", "Cancel"), null).setNeutralButton(t("查看父目录", "View parent"), (d, which) -> browse(parent))
                .setPositiveButton(t("创建", "Create"), null).create();
        inputDialog = dialog;
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            if (sheet == null || !sheet.isShowing() || !field.isEnabled()) return;
            String name = field.getText().toString().trim();
            if (!FolderNames.valid(name)) { field.setError(t("请用单个有效名称（最多 255 UTF-8 字节），不要包含路径或特殊字符。", "Use one valid name (up to 255 UTF-8 bytes), not a path or reserved characters.")); NativeHaptics.reject(field); return; }
            NativeHaptics.tick(view); field.setError(null); field.setEnabled(false); dialog.setCancelable(false);
            for (int button : new int[]{AlertDialog.BUTTON_POSITIVE, AlertDialog.BUTTON_NEGATIVE, AlertDialog.BUTTON_NEUTRAL}) dialog.getButton(button).setEnabled(false);
            message.setVisibility(View.VISIBLE); message.setTextColor(ui.muted); message.setText(t("正在创建…", "Creating…"));
            requests.run(() -> client.send("POST", "/api/ssh/connections/" + q(id) + "/directories/create", object("path", parent, "name", name)), value -> {
                if (!dialog.isShowing()) return;
                NativeHaptics.confirm(field); dialog.dismiss();
                // The answer is the new folder's own listing: show it, ready for "Open".
                if (sheet != null && sheet.isShowing() && id.equals(connection)) { generation++; listing = value; current = s(value, "path"); where.setText(current); use.setEnabled(true); use.setAlpha(1f); render(); }
            }, error -> {
                if (!dialog.isShowing()) return;
                if (status(error) == 401) { dialog.dismiss(); close(); expired.accept(error); return; }
                NativeHaptics.reject(field); field.setEnabled(true); dialog.setCancelable(true);
                for (int button : new int[]{AlertDialog.BUTTON_POSITIVE, AlertDialog.BUTTON_NEGATIVE, AlertDialog.BUTTON_NEUTRAL}) dialog.getButton(button).setEnabled(true);
                String text = serverText(error);
                message.setTextColor(ui.rose);
                message.setText((text.isEmpty() ? "" : text + "\n") + t("未确认是否创建，未自动重试。请先查看父目录再决定。", "Creation not confirmed; not retried. Check the parent folder first."));
            });
        }));
        secureShow(dialog);
    }
    private void openHere() {
        if (connection.isEmpty() || current.isEmpty() || busy) return;
        int seq = ++generation; busy = true; String id = connection, path = current;
        use.setEnabled(false); use.setAlpha(.5f); loading(t("正在打开远程工程…", "Opening remote project…"));
        requests.run(() -> client.send("POST", "/api/projects/open-remote", object("connection_id", id, "path", path)), project -> {
            if (!active(seq)) return;
            busy = false; close(); opened.accept(project);
        }, error -> failed(seq, error, () -> { busy = false; browse(path); }));
    }
    private void secureShow(AlertDialog dialog) {
        if (dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.show();
    }
}
