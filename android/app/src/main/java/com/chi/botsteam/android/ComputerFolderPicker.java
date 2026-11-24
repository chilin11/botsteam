package com.chi.botsteam.android;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Dialog;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.view.View;
import android.view.WindowManager;
import android.widget.EditText;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.net.URLEncoder;
import java.util.Locale;
import java.util.concurrent.Callable;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;

/** Computer-side directory picker; holds no chat state and never retries a mutation. */
final class ComputerFolderPicker {
    interface Requests { void run(Callable<JSONObject> request, Consumer<JSONObject> done, Consumer<Exception> failed); }
    private final Activity activity;
    private final NativeUi ui;
    private final ApiClient client;
    private final Requests requests;
    private final BooleanSupplier valid;
    private final Consumer<String> chosen;
    private final Consumer<Exception> expired;
    private Dialog sheet;
    private AlertDialog inputDialog;
    private LinearLayout rows;
    private TextView where, use, create;
    private EditText filter;
    private JSONObject listing;
    private String current = "", home = "", title;
    private boolean hidden, loading;
    private int generation;

    ComputerFolderPicker(Activity activity, NativeUi ui, ApiClient client, Requests requests, BooleanSupplier valid,
                         Consumer<String> chosen, Consumer<Exception> expired) {
        this.activity = activity; this.ui = ui; this.client = client; this.requests = requests;
        this.valid = valid; this.chosen = chosen; this.expired = expired;
    }
    private String t(String zh, String en) { return activity.getResources().getBoolean(R.bool.ui_chinese) ? zh : en; }
    private static String s(JSONObject value, String key) { return ChatState.string(value, key); }
    private static String q(String value) {
        try { return URLEncoder.encode(value, "UTF-8"); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
    }
    private static JSONObject object(String key, String value, String key2, String value2) throws Exception {
        return new JSONObject().put(key, value).put(key2, value2);
    }
    private boolean active() { return valid.getAsBoolean() && sheet != null && sheet.isShowing(); }
    /** The picker sheet while it is on screen, else null. */
    Dialog openSheet() { return sheet != null && sheet.isShowing() ? sheet : null; }
    void close() {
        generation++;
        if (inputDialog != null) { inputDialog.dismiss(); inputDialog = null; }
        if (sheet != null) { sheet.setOnDismissListener(null); sheet.dismiss(); sheet = null; }
    }
    void show(String title) {
        this.title = title;
        LinearLayout content = ui.column(0); content.setPadding(0, ui.dp(2), 0, ui.dp(8));
        where = ui.mono("…", 12, ui.muted); where.setTextIsSelectable(true); where.setPadding(ui.dp(22), ui.dp(2), ui.dp(22), ui.dp(8)); content.addView(where);
        use = ui.button(t("选择此文件夹", "Use this folder"), NativeUi.Kind.PRIMARY, () -> {
            if (!active() || loading || current.isEmpty()) return;
            String path = current; close(); chosen.accept(path);
        });
        LinearLayout.LayoutParams buttonParams = new LinearLayout.LayoutParams(-1, -2); buttonParams.setMargins(ui.dp(16), 0, ui.dp(16), ui.dp(8)); content.addView(use, buttonParams);
        LinearLayout tools = ui.row(); tools.setPadding(ui.dp(14), 0, ui.dp(14), ui.dp(4));
        create = ui.chip(t("新建文件夹", "New folder"), "plus", this::createFolder); tools.addView(create);
        tools.addView(ui.chip(t("主目录", "Home"), "folder", () -> open(home)));
        TextView hiddenButton = ui.chip(t("显示隐藏", "Show hidden"), "eye", () -> {});
        hiddenButton.setOnClickListener(view -> {
            NativeHaptics.tick(view); hidden = !hidden;
            hiddenButton.setText(hidden ? t("隐藏隐藏项", "Hide hidden") : t("显示隐藏", "Show hidden"));
            ui.setStartIcon(hiddenButton, hidden ? "eye_off" : "eye", ui.muted, 15); render();
        });
        tools.addView(hiddenButton);
        tools.addView(ui.chip(t("输入路径", "Type path"), "pencil", this::typePath));
        HorizontalScrollView toolScroll = new HorizontalScrollView(activity); toolScroll.setHorizontalScrollBarEnabled(false); toolScroll.addView(tools); content.addView(toolScroll);
        filter = ui.field(t("筛选文件夹名称", "Filter folder names"), 200);
        filter.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        LinearLayout.LayoutParams searchParams = new LinearLayout.LayoutParams(-1, ui.dp(44)); searchParams.setMargins(ui.dp(16), ui.dp(2), ui.dp(16), ui.dp(6)); content.addView(filter, searchParams);
        filter.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) { if (!loading) render(); }
            @Override public void afterTextChanged(Editable text) {}
        });
        rows = ui.column(0); content.addView(rows);
        sheet = ui.sheet(title, content, true);
        sheet.setOnDismissListener(dialog -> { generation++; if (inputDialog != null) { inputDialog.dismiss(); inputDialog = null; } });
        controls(); sheet.show(); open("");
    }
    private void controls() {
        boolean ready = listing != null && !loading;
        use.setEnabled(ready); use.setAlpha(ready ? 1f : .5f);
        boolean canCreate = ready && listing.optBoolean("can_create");
        create.setEnabled(canCreate); create.setAlpha(canCreate ? 1f : .4f);
        filter.setEnabled(ready);
    }
    private void note(String text, boolean error) {
        TextView note = ui.text(text, 12.5f, error ? ui.rose : ui.dim); note.setPadding(ui.dp(26), ui.dp(10), ui.dp(26), ui.dp(10)); rows.addView(note);
    }
    private void render() {
        rows.removeAllViews(); if (listing == null || loading) return;
        String parent = s(listing, "parent");
        if (!parent.isEmpty()) rows.addView(ui.sheetRow(ui.glyph("chevron_left", ui.muted, 20), t("上一级", "Up one level"), parent, false, () -> open(parent)));
        String query = filter.getText().toString().toLowerCase(Locale.ROOT);
        JSONArray entries = listing.optJSONArray("entries"); int shown = 0, hiddenCount = 0;
        for (int i = 0; entries != null && i < entries.length(); i++) {
            JSONObject entry = entries.optJSONObject(i); if (entry == null) continue;
            if (entry.optBoolean("hidden") && !hidden) { hiddenCount++; continue; }
            if (!s(entry, "name").toLowerCase(Locale.ROOT).contains(query)) continue;
            String path = s(entry, "path");
            rows.addView(ui.sheetRow(ui.glyph("folder", ui.muted, 20), s(entry, "name"), null, false, () -> open(path))); shown++;
        }
        if (shown == 0) note(query.isEmpty() ? t("没有子文件夹", "No subfolders") : t("没有匹配的文件夹", "No matching folders"), false);
        if (hiddenCount > 0 && !hidden) note(t("已隐藏 " + hiddenCount + " 个隐藏文件夹", hiddenCount + " hidden folders not shown"), false);
        if (listing.optBoolean("truncated")) note(t("仅显示前 2000 项；可输入路径前往其他目录", "Showing the first 2000; type a path to reach other folders"), false);
        if (!listing.optBoolean("can_create")) note(t("升级电脑端后可在这里新建文件夹；仍可选择现有文件夹。", "Update the computer App to create folders here; existing folders can still be selected."), false);
    }
    private void open(String path) {
        if (!active()) return;
        int seq = ++generation; loading = true; controls(); rows.removeAllViews(); note(t("读取中…", "Loading…"), false);
        requests.run(() -> client.getObject("/api/local/directories" + (path.isEmpty() ? "" : "?path=" + q(path))), value -> {
            if (seq != generation || !active()) return;
            loading = false; listing = value; current = s(value, "path"); if (!s(value, "home").isEmpty()) home = s(value, "home");
            where.setText(current); filter.setText(""); controls(); render();
        }, error -> {
            if (seq != generation || !active()) return;
            loading = false;
            int status = status(error);
            if (status == 401) { close(); expired.accept(error); return; }
            if (status == 404 && listing == null && path.isEmpty()) { close(); legacyPath(); return; }
            controls(); render();
            note(status == 403 ? t("没有权限读取该文件夹", "No permission to read this folder")
                    : status == 404 ? t("文件夹不存在", "Folder not found")
                    : status == 400 ? t("不是有效的文件夹路径", "Not a valid folder path")
                    : t("读取失败，请检查连接后重试", "Could not load. Check the connection and retry"), true);
            rows.addView(ui.button(t("重试读取", "Retry loading"), NativeUi.Kind.SUBTLE, () -> open(path)));
        });
    }
    private void typePath() {
        EditText field = ui.field(t("电脑上的绝对路径", "Absolute computer path"), 4096); field.setText(current);
        inputDialog = new AlertDialog.Builder(activity).setTitle(t("前往文件夹", "Go to folder")).setView(field)
                .setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("前往", "Go"), (dialog, which) -> open(field.getText().toString())).create();
        secureShow(inputDialog);
    }
    private void legacyPath() {
        EditText field = ui.field(t("电脑上的绝对路径", "Absolute computer path"), 4096);
        inputDialog = new AlertDialog.Builder(activity).setTitle(title).setMessage(t("电脑端版本较旧，请输入现有绝对路径。", "Older computer App: enter an existing absolute path."))
                .setView(field).setNegativeButton(t("取消", "Cancel"), null).setPositiveButton(t("选择", "Use folder"), null).create();
        AlertDialog dialog = inputDialog;
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            String path = field.getText().toString(); if (!valid.getAsBoolean() || path.trim().isEmpty()) return;
            dialog.dismiss(); chosen.accept(path);
        }));
        secureShow(dialog);
    }
    private void createFolder() {
        if (!active() || loading || listing == null || !listing.optBoolean("can_create")) return;
        String parent = current;
        EditText field = ui.field(t("文件夹名称，例如 my-app", "Folder name, e.g. my-app"), 255);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        LinearLayout content = ui.column(20); content.addView(field, new LinearLayout.LayoutParams(-1, -2));
        TextView message = ui.text("", 13, ui.rose); message.setPadding(0, ui.dp(10), 0, 0); message.setVisibility(View.GONE); content.addView(message);
        AlertDialog dialog = new AlertDialog.Builder(activity).setTitle(t("新建文件夹", "New folder"))
                .setMessage(t("将在电脑上创建于：\n", "Create on the computer inside:\n") + parent).setView(content)
                .setNegativeButton(t("取消", "Cancel"), null).setNeutralButton(t("查看父目录", "View parent"), (d, which) -> open(parent))
                .setPositiveButton(t("创建", "Create"), null).create();
        inputDialog = dialog;
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            if (!active() || !field.isEnabled()) return;
            String name = field.getText().toString();
            if (!FolderNames.valid(name)) {
                field.setError(t("请用单个有效名称（最多 255 UTF-8 字节），不要包含路径或特殊字符。", "Use one valid name (up to 255 UTF-8 bytes), not a path or reserved characters.")); NativeHaptics.reject(field); return;
            }
            NativeHaptics.tick(view);
            field.setError(null); field.setEnabled(false); dialog.setCancelable(false); dialog.setCanceledOnTouchOutside(false);
            for (int button : new int[]{AlertDialog.BUTTON_POSITIVE, AlertDialog.BUTTON_NEGATIVE, AlertDialog.BUTTON_NEUTRAL}) dialog.getButton(button).setEnabled(false);
            message.setVisibility(View.VISIBLE); message.setTextColor(ui.muted); message.setText(t("正在创建…", "Creating…"));
            requests.run(() -> client.send("POST", "/api/local/directories/create", object("parent", parent, "name", name)), value -> {
                if (!active() || !dialog.isShowing()) return;
                NativeHaptics.confirm(field); dialog.dismiss();
                String path = s(value, "path");
                open(path.isEmpty() ? parent : path);
            }, error -> {
                if (!active() || !dialog.isShowing()) return;
                if (status(error) == 401) { close(); expired.accept(error); return; }
                NativeHaptics.reject(field); field.setEnabled(true); dialog.setCancelable(true);
                for (int button : new int[]{AlertDialog.BUTTON_POSITIVE, AlertDialog.BUTTON_NEGATIVE, AlertDialog.BUTTON_NEUTRAL}) dialog.getButton(button).setEnabled(true);
                message.setTextColor(ui.rose); message.setText(status(error) == 409 ? t("同名文件或文件夹已存在，请换个名字。", "A file or folder already has that name. Choose another name.")
                        : status(error) == 403 ? t("没有权限在此创建文件夹。", "No permission to create a folder here.")
                        : status(error) == 404 || status(error) == 405 ? t("父目录不存在或电脑端需更新。请返回父目录核对。", "The parent is missing or the computer App needs an update. Check the parent folder.")
                        : t("未确认是否创建，未自动重试。请先查看父目录，再决定是否重试。", "Creation not confirmed; not retried. Check the parent folder before trying again."));
            });
        }));
        secureShow(dialog);
    }
    private void secureShow(AlertDialog dialog) {
        if (dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.show();
    }
    private static int status(Exception error) { return error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0; }
}
