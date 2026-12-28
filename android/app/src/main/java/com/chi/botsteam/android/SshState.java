package com.chi.botsteam.android;

import java.nio.charset.StandardCharsets;
import java.util.Collection;
import java.util.List;

/** SSH reconnect decisions for remote projects. Pure logic: the server decides, this only classifies. */
final class SshState {
    enum Link { UNKNOWN, CONNECTING, CONNECTED, OFFLINE }
    enum Kind { READY, NEEDS_CREDENTIAL, HOST_KEY, INSTALL, VAULT_UNAVAILABLE, OFFLINE }
    static final int SECRET_LIMIT = 64 * 1024, SUDO_LIMIT = 1024;
    /** engine.RemoteOfflineSummaryPrefix */
    static final String OFFLINE_PREFIX = "SSH not connected";

    private SshState() {}

    static boolean remote(String kind) { return "ssh".equals(kind); }
    /** Workspace root shown to the user: the local folder, or the canonical remote root of an SSH project. */
    static String workRoot(org.json.JSONObject project) {
        if (project == null) return "";
        org.json.JSONObject workspace = project.optJSONObject("workspace");
        return workspace != null && remote(ChatState.string(workspace, "kind")) ? ChatState.string(workspace, "canonical_root") : ChatState.string(project, "root_path");
    }

    /** One row of GET /api/ssh/connections. */
    static final class Connection {
        final String id, profile, authority, stage, label;
        Connection(String id, String profile, String authority, String stage, String label) {
            this.id = text(id); this.profile = text(profile); this.authority = text(authority); this.stage = text(stage); this.label = text(label);
        }
    }

    /** Connected iff an entry has this authority and stage ready; unknown until the list was read. */
    static Link link(String authority, List<Connection> connections, boolean busy) {
        if (authority == null || authority.isEmpty()) return Link.UNKNOWN;
        if (connections != null) for (Connection value : connections) if (authority.equals(value.authority) && "ready".equals(value.stage)) return Link.CONNECTED;
        if (busy) return Link.CONNECTING;
        if (connections == null) return Link.UNKNOWN;
        for (Connection value : connections) if (authority.equals(value.authority) && inProgress(value.stage)) return Link.CONNECTING;
        return Link.OFFLINE;
    }
    static Connection match(String authority, List<Connection> connections) {
        if (authority == null || authority.isEmpty() || connections == null) return null;
        Connection found = null;
        for (Connection value : connections) if (authority.equals(value.authority)) { if ("ready".equals(value.stage)) return value; if (found == null) found = value; }
        return found;
    }
    /** Stages where polling stops: a result or a human decision. */
    static boolean settled(String stage) {
        switch (text(stage)) {
            case "ready": case "awaiting_host_key": case "awaiting_install": case "error": case "blocked": case "lost": case "disconnected": return true;
            default: return false;
        }
    }
    static boolean failed(String stage) {
        switch (text(stage)) { case "error": case "blocked": case "lost": case "disconnected": return true; default: return false; }
    }
    private static boolean inProgress(String stage) { return !text(stage).isEmpty() && !settled(stage); }

    /** A pinned key exists and the offered one is not among them: never accept this on the phone. */
    static boolean hostKeyChanged(String fingerprint, Collection<String> known) {
        return known != null && !known.isEmpty() && !known.contains(text(fingerprint));
    }
    /** A failed login that a (new) password or passphrase can fix. */
    static boolean credentialReason(String reason) {
        String value = text(reason);
        return value.contains("no saved SSH password") || value.contains("unable to authenticate");
    }
    static boolean vaultUnavailable(String error) { return text(error).contains("credential storage unavailable"); }
    static boolean offlineSummary(String summary) { return text(summary).trim().startsWith(OFFLINE_PREFIX); }

    /** Result of POST /api/ssh/reconnect: 200 ready, 409 needs_credential / needs_decision, 502 offline. */
    static final class Outcome {
        final Kind kind; final String profile, connection, error;
        Outcome(Kind kind, String profile, String connection, String error) {
            this.kind = kind; this.profile = text(profile); this.connection = text(connection); this.error = bounded(error, 600);
        }
    }
    static Outcome outcome(int http, String status, String profile, String connection, String stage, String error) {
        String message = text(error).isEmpty() ? "HTTP " + http : error;
        if (http >= 200 && http < 300 && "ready".equals(status)) return new Outcome(Kind.READY, "", "", "");
        if ("needs_credential".equals(status)) return new Outcome(Kind.NEEDS_CREDENTIAL, profile, "", message);
        if ("needs_decision".equals(status) && !text(connection).isEmpty()) {
            if ("awaiting_host_key".equals(stage)) return new Outcome(Kind.HOST_KEY, "", connection, message);
            if ("awaiting_install".equals(stage)) return new Outcome(Kind.INSTALL, "", connection, message);
        }
        if (vaultUnavailable(message)) return new Outcome(Kind.VAULT_UNAVAILABLE, profile, "", message);
        return new Outcome(Kind.OFFLINE, profile, "", message);
    }

    /** Non-empty and within the byte limit (UTF-8); never trimmed or altered. */
    static boolean secretFits(String secret, int limit) {
        return secret != null && !secret.isEmpty() && secret.length() <= limit && secret.getBytes(StandardCharsets.UTF_8).length <= limit;
    }
    /** Plain single-block text for display: control characters dropped (newline/tab kept), length capped. */
    static String bounded(String value, int maximum) {
        String source = text(value); StringBuilder out = new StringBuilder(); int i = 0;
        for (; i < source.length() && out.length() < maximum; i++) {
            char c = source.charAt(i);
            if (c == '\n' || c == '\t' || !Character.isISOControl(c)) out.append(c);
        }
        if (out.length() > 0 && Character.isHighSurrogate(out.charAt(out.length() - 1))) out.setLength(out.length() - 1);
        return i < source.length() ? out + "…" : out.toString();
    }
    static String account(String user, String host, int port) { return text(user) + "@" + text(host) + (port > 0 ? ":" + port : ""); }
    private static String text(String value) { return value == null ? "" : value; }
}
