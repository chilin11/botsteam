package com.chi.botsteam.android;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Pure desktop-parity rules for the phone (no Android/org.json types, so JVM tests run them).
 * Every rule mirrors the desktop web client; the server stays the authority for all of them.
 */
final class MobileFeatures {
    private MobileFeatures() {}

    // ------------------------------------------------------------ GPT Fast (web/bot-fast.js)
    private static final Pattern GPT_FAST = Pattern.compile("^(?:[^/\\\\\\s]+/)*gpt-[^/\\\\\\s]+$", Pattern.CASE_INSENSITIVE);
    /** GPT chat models (optionally behind a provider path), never gpt-image*: only these show the Fast toggle. */
    static boolean gptFastModel(String modelId) {
        String id = modelId == null ? "" : modelId.trim();
        if (!GPT_FAST.matcher(id).matches()) return false;
        String leaf = id.substring(id.lastIndexOf('/') + 1).toLowerCase(Locale.ROOT);
        return !leaf.equals("gpt-image") && !leaf.startsWith("gpt-image-");
    }

    // ------------------------------------------------------------ Model / reasoning (web/settings.js)

    static final List<String> LEVELS = Collections.unmodifiableList(Arrays.asList("off", "minimal", "low", "medium", "high", "xhigh", "max"));

    /**
     * Levels the model accepts. An explicit reasoning=false means only "off"; a declared list wins;
     * otherwise every level not mapped to null, with xhigh/max only when explicitly mapped.
     * mapping: level → true (mapped to a value), false (mapped to null); absent = not declared.
     */
    static List<String> supportedThinking(Boolean reasoning, List<String> declared, Map<String, Boolean> mapping) {
        if (Boolean.FALSE.equals(reasoning)) return Collections.singletonList("off");
        if (declared != null && !declared.isEmpty()) return Collections.unmodifiableList(new ArrayList<>(declared));
        List<String> out = new ArrayList<>();
        for (String level : LEVELS) {
            Boolean mapped = mapping == null ? null : mapping.get(level);
            if (Boolean.FALSE.equals(mapped)) continue;
            if ((level.equals("xhigh") || level.equals("max")) && mapped == null) continue;
            out.add(level);
        }
        return out;
    }

    /** null means not Gemini; an empty choice means Off is unavailable and the user must pick. */
    static String geminiSelection(String modelId, List<String> supported) {
        String id = modelId.trim().toLowerCase(Locale.ROOT);
        String leaf = id.substring(id.lastIndexOf('/') + 1);
        if (!leaf.matches("gemini(?:[-_.].+)?")) return null;
        return supported.contains("off") ? "off" : "";
    }

    /** Keep the current level when staying on the same model, else the model's own default. */
    static String preferredThinking(List<String> supported, String modelDefault, boolean sameModel, String current) {
        if (sameModel && current != null && supported.contains(current)) return current;
        return defaultThinking(supported, modelDefault);
    }

    /** Same order as the server: a supported model default, medium, the first level that is not off, then off. */
    static String defaultThinking(List<String> supported, String modelDefault) {
        if (modelDefault != null && !modelDefault.isEmpty() && supported.contains(modelDefault)) return modelDefault;
        if (supported.contains("medium")) return "medium";
        for (String level : supported) if (!"off".equals(level)) return level;
        return "off";
    }

    static String thinkingLabel(String level, boolean zh) {
        switch (level == null ? "" : level) {
            case "off": return zh ? "关闭" : "Off";
            case "minimal": return zh ? "极低" : "Minimal";
            case "low": return zh ? "低" : "Low";
            case "medium": return zh ? "中" : "Medium";
            case "high": return zh ? "高" : "High";
            case "xhigh": return zh ? "超高" : "Extra high";
            case "max": return "max";
            default: return level == null || level.isEmpty() ? (zh ? "默认" : "Default") : level;
        }
    }

    // ------------------------------------------------------------ Attachments (web/attachments.js)

    static final int MAX_ATTACHMENTS = 4;
    static final long MAX_ATTACHMENT_BYTES = 100L * 1024 * 1024;

    /** Upload scope must equal the task that will consume it; employee only matters for direct chats. */
    static String uploadPath(String project, String conversation, boolean direct, String employee, String name) {
        return "/api/attachments?project_id=" + enc(project) + "&conversation_id=" + enc(direct ? "" : conversation)
                + "&channel=" + (direct ? "direct" : "project") + "&employee_id=" + enc(employee) + "&name=" + enc(cleanName(name));
    }

    static String deletePath(String id, String project, String conversation, boolean direct, String employee) {
        return "/api/attachments/" + enc(id) + "?project_id=" + enc(project) + "&conversation_id=" + enc(direct ? "" : conversation)
                + "&channel=" + (direct ? "direct" : "project") + "&employee_id=" + enc(employee);
    }

    static String readPath(String id, String project, boolean download) {
        return "/api/attachments/" + enc(id) + "?project_id=" + enc(project) + (download ? "&download=1" : "");
    }

    /** A display name only; the server never uses it to build a path. */
    static String cleanName(String name) {
        String value = name == null ? "" : name.replaceAll("[\\x00-\\x1f/\\\\]", "_").trim();
        if (value.isEmpty()) value = "attachment";
        while (value.getBytes(StandardCharsets.UTF_8).length > 200) value = value.substring(0, value.length() - 1);
        return value;
    }

    /** Null when the file may be queued, else the reason it is refused before any upload. */
    static String attachmentProblem(int already, long size, boolean zh) {
        if (already >= MAX_ATTACHMENTS) return zh ? "每条消息最多 4 个附件。" : "At most 4 attachments per message.";
        if (size <= 0 || size > MAX_ATTACHMENT_BYTES) return zh ? "文件须非空且不超过 100 MB。" : "Files must be nonempty and at most 100 MB.";
        return null;
    }

    static String attachmentOnlyText(boolean zh) { return zh ? "请查看附件。" : "Please review the attached files."; }

    static String size(long bytes) {
        if (bytes < 1024) return bytes + " B";
        if (bytes < 1024 * 1024) return String.format(Locale.ROOT, "%.0f KB", bytes / 1024.0);
        return String.format(Locale.ROOT, "%.1f MB", bytes / (1024.0 * 1024));
    }

    // ------------------------------------------------------------ Continue (web/app.js updateTaskActions)

    /** Offer manual recovery for a terminal failure or interruption, never for a live provider retry. */
    static boolean canContinue(boolean latestRoot, String status, boolean userInterrupted, String replacement, boolean loop) {
        boolean recoverable = "failed".equals(status) || "interrupted".equals(status) || (userInterrupted && "cancelled".equals(status));
        return latestRoot && recoverable && (replacement == null || replacement.isEmpty()) && !loop;
    }

    static final String CONTINUATION_MARKER = "\n\nExplicit user continuation of ";
    private static final String CONTINUATION_CHANGES = "\nUser changes:\n";

    /** A continuation brief is engine text; show only the user's part of it. */
    static String requestDisplay(String description, boolean zh) {
        String raw = description == null ? "" : description;
        int marker = raw.indexOf(CONTINUATION_MARKER);
        if (marker < 0) return raw;
        int changes = raw.lastIndexOf(CONTINUATION_CHANGES);
        String extra = changes > marker ? raw.substring(changes + CONTINUATION_CHANGES.length()).trim() : "";
        String head = zh ? "继续未完成的工作" : "Continue the unfinished work";
        return extra.isEmpty() ? head : head + "\n" + extra;
    }

    // ------------------------------------------------------------ Context (web/context.js)

    static final class Context {
        final long used, size; final int percent; final boolean estimated;
        Context(long used, long size, int percent, boolean estimated) { this.used = used; this.size = size; this.percent = percent; this.estimated = estimated; }
        boolean known() { return percent >= 0; }
    }

    /** Negative values mean unknown. A missing observation is never zero. */
    static Context context(long observed, long window, double reportedPercent, long configuredWindow, long estimate) {
        long used = observed >= 0 ? observed : estimate > 0 ? estimate : -1;
        long size = window > 0 ? window : configuredWindow > 0 ? configuredWindow : -1;
        double percent = used < 0 ? -1 : size > 0 ? used * 100.0 / size : reportedPercent;
        int rounded = percent < 0 ? -1 : (int) Math.max(0, Math.min(100, Math.round(percent)));
        return new Context(used, size, rounded, observed < 0 && used >= 0);
    }

    static String tokens(long value) {
        if (value < 0) return "—";
        if (value >= 1_000_000_000L) return String.format(Locale.ROOT, "%.1fB", value / 1e9);
        if (value >= 1_000_000L) return String.format(Locale.ROOT, "%.1fM", value / 1e6);
        if (value >= 1_000L) return String.format(Locale.ROOT, "%.1fK", value / 1e3);
        return String.valueOf(value);
    }

    private static final Pattern COMPACT = Pattern.compile("^/compact(?:\\s+([\\s\\S]*))?$", Pattern.CASE_INSENSITIVE);

    /** Retention instructions of a /compact command, or null when the text is a normal message. */
    static String compactInstructions(String text) {
        Matcher match = COMPACT.matcher(text == null ? "" : text.trim());
        if (!match.matches()) return null;
        return match.group(1) == null ? "" : match.group(1).trim();
    }

    // ------------------------------------------------------------ File links (web/workbench.js localPath)

    private static final Pattern ARTIFACT = Pattern.compile("(?i).*\\.(?:apk|aab|ipa|dmg|exe|msi|zip|7z|jar|deb|rpm|tgz|tar(?:\\.gz|\\.xz)?)$");
    // Bots often link host files as file:///abs/path; only the local-host form, still root-confined below.
    private static final Pattern FILE_URL = Pattern.compile("(?i)^file://(?:localhost)?(?=/)");

    /** Root-relative project path of a Markdown link target, or null for anything else. */
    static String localPath(String value, String root) {
        if (value == null || value.isEmpty() || value.length() > 4096) return null;
        String path;
        try { path = java.net.URLDecoder.decode(value.replace("+", "%2B"), "UTF-8"); } catch (Exception invalid) { return null; }
        int hash = path.indexOf('#'); if (hash >= 0) path = path.substring(0, hash);
        Matcher file = FILE_URL.matcher(path); if (file.find()) path = path.substring(file.end());
        String base = root == null ? "" : root.replaceAll("/+$", "");
        if (!base.isEmpty() && path.startsWith(base + "/")) path = path.substring(base.length() + 1);
        while (path.startsWith("./")) path = path.substring(2);
        if (path.isEmpty() || path.startsWith("/") || path.matches(".*[\\\\?\\x00-\\x1f].*") || path.matches("(?i)^[a-z][a-z\\d+.-]*:.*")) return null;
        for (String part : path.split("/")) if (part.equals("..")) return null;
        return path;
    }

    static boolean downloadableArtifact(String path) { return path != null && ARTIFACT.matcher(path).matches(); }

    static String fileName(String path) {
        String clean = path == null ? "" : path.replaceAll("/+$", "");
        int slash = clean.lastIndexOf('/');
        return slash >= 0 ? clean.substring(slash + 1) : clean;
    }

    // Notification wording and the inbox model live in NotificationModel (unified status vocabulary).

    static String enc(String value) {
        try { return java.net.URLEncoder.encode(value == null ? "" : value, "UTF-8"); }
        catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
    }
}
