package com.chi.botsteam.android;

import java.io.UnsupportedEncodingException;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.URLDecoder;
import java.util.HashMap;
import java.util.Map;

/**
 * botsteam://pair?v=1&url=<https origin>&code=btp_<64 hex>&name=<computer>
 * opened from the desktop's pairing page. The code is a two-minute,
 * single-use credential; it is only redeemed after the user confirms.
 */
final class PairingLink {
    static final int MAX_LENGTH = 1024;
    final String origin;
    final String code;
    final String name;

    private PairingLink(String origin, String code, String name) { this.origin = origin; this.code = code; this.name = name; }

    static PairingLink parse(String input) {
        if (input == null || input.length() > MAX_LENGTH) throw invalid();
        final URI uri;
        try { uri = new URI(input); } catch (URISyntaxException error) { throw invalid(); }
        if (!"botsteam".equals(uri.getScheme()) || !"pair".equals(uri.getHost()) || uri.getRawUserInfo() != null || uri.getPort() != -1
                || (uri.getRawPath() != null && !uri.getRawPath().isEmpty()) || uri.getRawFragment() != null || uri.getRawQuery() == null) throw invalid();
        Map<String, String> fields = new HashMap<>();
        for (String pair : uri.getRawQuery().split("&", -1)) {
            int eq = pair.indexOf('=');
            if (eq <= 0) throw invalid();
            String key = pair.substring(0, eq), value;
            try { value = URLDecoder.decode(pair.substring(eq + 1), "UTF-8"); }
            catch (UnsupportedEncodingException | IllegalArgumentException error) { throw invalid(); }
            if (!(key.equals("v") || key.equals("url") || key.equals("code") || key.equals("name")) || fields.put(key, value) != null) throw invalid();
        }
        String code = fields.get("code");
        if (!"1".equals(fields.get("v")) || code == null || !code.matches("btp_[0-9a-f]{64}") || fields.get("url") == null) throw invalid();
        String origin;
        try { origin = SecurityRules.origin(fields.get("url")); } catch (IllegalArgumentException error) { throw invalid(); }
        if (!origin.equals(fields.get("url"))) throw invalid(); // the desktop always sends a normalized origin
        return new PairingLink(origin, code, cleanName(fields.get("name")));
    }

    /** Untrusted display text: no control/format characters, bounded. */
    static String cleanName(String raw) {
        if (raw == null) return "";
        StringBuilder out = new StringBuilder();
        for (int i = 0; i < raw.length() && out.length() < 60; i++) {
            char c = raw.charAt(i);
            out.append(Character.isISOControl(c) || Character.getType(c) == Character.FORMAT ? ' ' : c);
        }
        return out.toString().trim().replaceAll("\\s+", " ");
    }

    /** Six digits typed on the sign-in form, optionally grouped "123 456". */
    static String manualCode(String input) {
        String digits = input == null ? "" : input.replace(" ", "");
        return digits.matches("[0-9]{6}") ? digits : null;
    }

    private static IllegalArgumentException invalid() {
        return new IllegalArgumentException("Invalid pairing link. Create a new QR code on the computer.");
    }
}
