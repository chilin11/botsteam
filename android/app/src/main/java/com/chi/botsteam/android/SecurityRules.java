package com.chi.botsteam.android;

import java.net.URI;
import java.net.URISyntaxException;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

/** Pure Java rules shared by native networking, navigation and tests. */
final class SecurityRules {
    static final int MAX_TOKEN_LENGTH = 8192;
    static final String SESSION_COOKIE = "botsteam_remote_session";

    private SecurityRules() {}

    /** HTTPS anywhere, or cleartext only to a private IPv4 literal (opt-in desktop LAN access). */
    static String origin(String input) {
        URI uri = serverUri(input == null ? "" : input.trim());
        String path = uri.getRawPath();
        if ((path != null && !path.isEmpty() && !path.equals("/"))
                || uri.getRawQuery() != null || uri.getRawFragment() != null) {
            throw new IllegalArgumentException("Use the server origin only, without a path, query or fragment.");
        }
        String host = uri.getHost().toLowerCase(Locale.ROOT), scheme = uri.getScheme().toLowerCase(Locale.ROOT);
        int fallback = scheme.equals("http") ? 80 : 443;
        return scheme + "://" + host + (port(uri) == fallback ? "" : ":" + port(uri));
    }

    /** BotsTeam's default listen port, assumed when a bare LAN IP is typed without one. */
    static final int DEFAULT_PORT = 8099;

    /**
     * What a person types on the sign-in form. Without a scheme, a private IPv4 literal
     * means the computer on this Wi‑Fi ({@code 192.168.1.5} → {@code http://192.168.1.5:8099})
     * and anything else means HTTPS ({@code bots.example.com} → {@code https://bots.example.com}).
     * An explicit scheme is kept as typed. The result passes the same {@link #origin} rules.
     */
    static String typedOrigin(String input) {
        String value = input == null ? "" : input.trim();
        if (!value.isEmpty() && !value.contains("://")) {
            String authority = value.endsWith("/") ? value.substring(0, value.length() - 1) : value;
            int colon = authority.lastIndexOf(':');
            String host = colon >= 0 ? authority.substring(0, colon) : authority;
            if (lanHost(host)) value = "http://" + authority + (colon >= 0 ? "" : ":" + DEFAULT_PORT);
            else value = "https://" + value;
        }
        return origin(value);
    }

    static boolean isLan(String origin) { return origin != null && origin.startsWith("http://"); }

    /** RFC 1918 or Tailscale 100.64/10 IPv4, written canonically (no DNS names: no rebinding). */
    static boolean lanHost(String host) {
        if (host == null) return false;
        String[] parts = host.split("\\.", -1);
        if (parts.length != 4) return false;
        int[] octets = new int[4];
        for (int i = 0; i < 4; i++) {
            if (!parts[i].matches("0|[1-9][0-9]{0,2}")) return false;
            octets[i] = Integer.parseInt(parts[i]);
            if (octets[i] > 255) return false;
        }
        int a = octets[0], b = octets[1];
        return a == 10 || (a == 172 && b >= 16 && b <= 31) || (a == 192 && b == 168) || (a == 100 && b >= 64 && b <= 127);
    }

    static URI serverUri(String value) {
        try {
            if (value != null && value.regionMatches(true, 0, "http://", 0, 7)) {
                URI uri = new URI(value);
                if (value.length() > 8192 || value.indexOf('\\') >= 0 || uri.getRawUserInfo() != null || !lanHost(uri.getHost())
                        || uri.getPort() == 0 || uri.getPort() > 65535 || uri.getPort() < -1 || uri.getRawAuthority().endsWith(":")) {
                    throw new URISyntaxException("", "LAN origin required");
                }
                return uri;
            }
        } catch (URISyntaxException exception) {
            throw new IllegalArgumentException("Enter an HTTPS origin, or a LAN address such as http://192.168.1.5:8099.");
        }
        return httpsUri(value);
    }

    static URI httpsUri(String value) {
        try {
            if (value == null || value.length() > 8192 || value.indexOf('\\') >= 0) {
                throw new URISyntaxException("", "Invalid URL");
            }
            URI uri = new URI(value);
            if (!"https".equalsIgnoreCase(uri.getScheme()) || uri.getHost() == null
                    || uri.getRawUserInfo() != null || uri.getPort() == 0
                    || uri.getPort() > 65535 || uri.getPort() < -1
                    || uri.getRawAuthority().endsWith(":")) {
                throw new URISyntaxException("", "HTTPS origin required");
            }
            return uri;
        } catch (URISyntaxException exception) {
            // Do not reflect URL input into errors: it might contain pasted secrets.
            throw new IllegalArgumentException("Enter an HTTPS server origin, for example https://bots.example.com.");
        }
    }

    static boolean sameOrigin(String origin, String url) {
        try {
            URI a = serverUri(origin);
            URI b = serverUri(url);
            return a.getScheme().equalsIgnoreCase(b.getScheme()) && a.getHost().equalsIgnoreCase(b.getHost()) && port(a) == port(b);
        } catch (IllegalArgumentException exception) {
            return false;
        }
    }

    static boolean externalHttps(String url) {
        try {
            httpsUri(url);
            return true;
        } catch (IllegalArgumentException exception) {
            return false;
        }
    }

    private static int port(URI uri) {
        return uri.getPort() >= 0 ? uri.getPort() : "http".equalsIgnoreCase(uri.getScheme()) ? 80 : 443;
    }

    /** Accept only the host-only, bounded, secure session cookie in the API contract. */
    static boolean validSessionCookie(String header) { return validSessionCookie(header, true); }

    /** LAN sessions are cleartext by design, so only they may omit Secure. */
    static boolean validSessionCookie(String header, boolean requireSecure) {
        if (header == null || header.length() > 8192) return false;
        for (int i = 0; i < header.length(); i++) {
            char c = header.charAt(i);
            if (c < 32 || c >= 127) return false;
        }
        String[] parts = header.split(";", -1);
        String prefix = SESSION_COOKIE + "=";
        if (!parts[0].startsWith(prefix)) return false;
        String value = parts[0].substring(prefix.length());
        if (value.isEmpty()) return false;
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (c <= 32 || c == '"' || c == ',' || c == '\\') return false;
        }
        boolean secure = false, httpOnly = false, strict = false, root = false, maxAge = false;
        Set<String> seen = new HashSet<>();
        for (int i = 1; i < parts.length; i++) {
            String part = parts[i].trim();
            if (part.isEmpty()) continue;
            int equals = part.indexOf('=');
            String name = (equals < 0 ? part : part.substring(0, equals)).toLowerCase(Locale.ROOT);
            String argument = equals < 0 ? "" : part.substring(equals + 1);
            if (!seen.add(name)) return false;
            switch (name) {
                case "domain": return false;
                case "secure": secure = equals < 0; break;
                case "httponly": httpOnly = equals < 0; break;
                case "samesite": strict = argument.equalsIgnoreCase("Strict"); break;
                case "path": root = argument.equals("/"); break;
                case "max-age":
                    try {
                        long seconds = Long.parseLong(argument);
                        maxAge = seconds > 0 && seconds <= 30L * 24 * 60 * 60;
                    } catch (NumberFormatException exception) {
                        return false;
                    }
                    break;
                default: break;
            }
        }
        return (secure || !requireSecure) && httpOnly && strict && root && maxAge;
    }

    static String safeFilename(String name) {
        if (name == null) return "download";
        String clean = name.replaceAll("[\\p{Cntrl}\\\\/:*?\"<>|]", "_").trim();
        if (clean.isEmpty() || clean.equals(".") || clean.equals("..")) return "download";
        return clean.substring(0, Math.min(clean.length(), 120));
    }
}
