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

    static String origin(String input) {
        URI uri = httpsUri(input == null ? "" : input.trim());
        String path = uri.getRawPath();
        if ((path != null && !path.isEmpty() && !path.equals("/"))
                || uri.getRawQuery() != null || uri.getRawFragment() != null) {
            throw new IllegalArgumentException("Use the server origin only, without a path, query or fragment.");
        }
        String host = uri.getHost().toLowerCase(Locale.ROOT);
        return "https://" + host + (port(uri) == 443 ? "" : ":" + port(uri));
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
            URI a = httpsUri(origin);
            URI b = httpsUri(url);
            return a.getHost().equalsIgnoreCase(b.getHost()) && port(a) == port(b);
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
        return uri.getPort() < 0 ? 443 : uri.getPort();
    }

    /** Accept only the host-only, bounded, secure session cookie in the API contract. */
    static boolean validSessionCookie(String header) {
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
        return secure && httpOnly && strict && root && maxAge;
    }

    static String safeFilename(String name) {
        if (name == null) return "download";
        String clean = name.replaceAll("[\\p{Cntrl}\\\\/:*?\"<>|]", "_").trim();
        if (clean.isEmpty() || clean.equals(".") || clean.equals("..")) return "download";
        return clean.substring(0, Math.min(clean.length(), 120));
    }
}
