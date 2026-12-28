package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collection;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;

/** Project permission presets and capability wording, mirrored from web/permissions.js. Pure logic. */
final class PermissionModes {
    static final String ASK = "ask", FILES = "files", TRUSTED = "trusted", CUSTOM = "custom";
    /** id, zh title, en title, zh hint, en hint — verbatim from the desktop app, in its order. */
    static final String[][] CAPABILITIES = {
            {"file_write", "文件写入", "File writes", "仅管理 BotsTeam 工具；Antigravity ACP 原生工具不适用此处权限", "Applies to BotsTeam tools only; native Antigravity ACP tools are not governed here"},
            {"shell", "终端命令", "Shell commands", "使用系统账号，可访问项目以外的文件和网络", "Host account access, including files and network outside the project"},
            {"sudo", "SSH sudo 提权", "SSH sudo elevation", "以 root 执行；独立于普通终端授权，保存密码不等于授权", "Run as root; separate from Shell approval. Saving a password does not grant this permission"},
            {"plugin_execute", "执行已启用插件", "Run enabled plugins", "插件仍须手动启用；还需要授予其声明的能力", "Plugins must still be enabled and their declared capabilities granted"},
            {"mcp_execute", "连接和调用已启用 MCP", "Connect and call enabled MCP", "stdio 使用系统账号，HTTP 会联网；仅限当前任务的配置快照", "Stdio uses your OS account; HTTP uses the network. Only the run's explicit configuration snapshot"},
            {"network", "插件联网", "Plugin network access", "允许声明联网能力的插件", "For plugins declaring network access"},
            {"browser_read", "旧插件浏览器读取", "Legacy plugin browser read", "保留旧插件声明的读取授权；不自动升级为新的 Browser 工具权限", "Retains old plugin grants; does not silently grant the new Browser tools"},
            {"browser_observe", "浏览器观察", "Browser observation", "Chromium 页面快照、截图和日志，页面数据可能发给模型", "Chromium snapshots, screenshots and logs; page data may be sent to the model"},
            {"browser_control", "浏览器操作", "Browser control", "允许已接入工具导航、点击或输入", "For connected navigation, click and input tools"},
            {"computer_observe", "桌面观察", "Desktop observation", "Computer Use 截屏（含其他应用画面，会发给模型）；需 macOS 屏幕录制权限", "Computer Use screenshots (other apps included, sent to the model); needs macOS Screen Recording"},
            {"computer_control", "桌面控制", "Desktop control", "高权限：Computer Use 真实鼠标键盘输入与打开应用；需 macOS 辅助功能权限", "High privilege: real mouse/keyboard input and app launching; needs macOS Accessibility"},
    };
    private static final List<String> FILES_SET = Collections.singletonList("file_write");
    private static final List<String> TRUSTED_SET = Collections.unmodifiableList(Arrays.asList(
            "file_write", "shell", "plugin_execute", "mcp_execute", "network", "browser_read", "browser_observe", "browser_control"));

    private PermissionModes() {}

    /** The preset's capability list, or null for an unknown/custom mode. */
    static List<String> preset(String mode) {
        if (ASK.equals(mode)) return new ArrayList<>();
        if (FILES.equals(mode)) return new ArrayList<>(FILES_SET);
        if (TRUSTED.equals(mode)) return new ArrayList<>(TRUSTED_SET);
        return null;
    }
    /** The preset whose set equals the saved list (same length, every preset value present), else custom. */
    static String mode(Collection<String> saved) {
        if (saved == null) return CUSTOM;
        for (String mode : new String[]{ASK, FILES, TRUSTED}) {
            List<String> preset = preset(mode);
            if (preset.size() == saved.size() && saved.containsAll(preset)) return mode;
        }
        return CUSTOM;
    }
    /** True when next grants something the saved policy does not: the only case that needs confirmation. */
    static boolean escalates(Collection<String> saved, Collection<String> next) {
        if (next == null) return false;
        HashSet<String> current = saved == null ? new HashSet<>() : new HashSet<>(saved);
        for (String value : next) if (!current.contains(value)) return true;
        return false;
    }
    /**
     * Whether an approval may be granted for the whole project. The computer lists the scopes it
     * accepts in {@code allowed_scopes} (a push or sudo approval is {@code ["once"]}); an older
     * computer omits the field and keeps the original three choices.
     */
    static boolean projectScopeAllowed(org.json.JSONObject request) {
        org.json.JSONArray scopes = request == null ? null : request.optJSONArray("allowed_scopes");
        if (scopes == null) return true;
        for (int i = 0; i < scopes.length(); i++) if ("project".equals(scopes.optString(i, ""))) return true;
        return false;
    }
    /** The binding revision a policy read reported, or null when an older computer did not send one. */
    static Long bindingRevision(org.json.JSONObject policy) {
        if (policy == null || !policy.has("binding_revision") || policy.isNull("binding_revision")) return null;
        Object value = policy.opt("binding_revision");
        return value instanceof Number ? ((Number) value).longValue() : null;
    }
    /** The policy write body; expected_binding_revision only when the last read reported one. */
    static org.json.JSONObject policyWrite(String project, Collection<String> capabilities, Long binding) throws org.json.JSONException {
        org.json.JSONArray list = new org.json.JSONArray(); for (String value : capabilities) list.put(value);
        org.json.JSONObject body = new org.json.JSONObject().put("project_id", project).put("capabilities", list);
        if (binding != null) body.put("expected_binding_revision", binding.longValue());
        return body;
    }
    /** 409 {code: stale_binding}: the project folder was re-bound since the policy was read. */
    static boolean staleBinding(int status, String body) {
        if (status != 409 || body == null) return false;
        try { return "stale_binding".equals(new org.json.JSONObject(body).optString("code", "")); } catch (org.json.JSONException ignored) { return false; }
    }
    static String title(String id, boolean zh) {
        for (String[] row : CAPABILITIES) if (row[0].equals(id)) return zh ? row[1] : row[2];
        return id;
    }
    /** Granted capability titles in desktop order; unknown ids keep their raw id at the end. */
    static String titles(Collection<String> saved, boolean zh) {
        StringBuilder out = new StringBuilder();
        if (saved == null) return "";
        HashSet<String> known = new HashSet<>();
        for (String[] row : CAPABILITIES) {
            known.add(row[0]);
            if (saved.contains(row[0])) out.append(out.length() > 0 ? (zh ? "、" : ", ") : "").append(zh ? row[1] : row[2]);
        }
        for (String value : saved) if (!known.contains(value)) out.append(out.length() > 0 ? (zh ? "、" : ", ") : "").append(value);
        return out.toString();
    }
}
