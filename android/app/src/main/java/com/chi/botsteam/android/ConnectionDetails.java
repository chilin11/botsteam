package com.chi.botsteam.android;

/** Bounded, secret-safe connection text. This is not a URI or a network request. */
final class ConnectionDetails {
    static final String HEADER = "BOTSTEAM-CONNECT-1";
    static final int MAX_ORIGIN_LENGTH = 2048;
    static final int MAX_TEXT_LENGTH = 4096;
    final String origin;
    final String token;

    private ConnectionDetails(String origin, String token) { this.origin = origin; this.token = token; }

    static ConnectionDetails parse(CharSequence input) {
        if (input == null || input.length() > MAX_TEXT_LENGTH) throw invalid();
        String text = input.toString().replace("\r\n", "\n");
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            if ((Character.isISOControl(c) && c != '\n') || Character.getType(c) == Character.FORMAT) throw invalid();
        }
        int start = 0, end = text.length();
        while (start < end && Character.isWhitespace(text.charAt(start))) start++;
        while (end > start && Character.isWhitespace(text.charAt(end - 1))) end--;
        String[] lines = text.substring(start, end).split("\n", -1);
        if (lines.length != 3 || !HEADER.equals(lines[0]) || lines[1].length() > MAX_ORIGIN_LENGTH
                || !lines[1].equals(lines[1].trim()) || !lines[2].matches("bt_[0-9a-f]{64}")) throw invalid();
        // The shared Token never travels over cleartext LAN; that route is pairing-only.
        try { String origin = SecurityRules.origin(lines[1]); if (SecurityRules.isLan(origin)) throw invalid(); return new ConnectionDetails(origin, lines[2]); }
        catch (IllegalArgumentException ignored) { throw invalid(); }
    }

    private static IllegalArgumentException invalid() {
        return new IllegalArgumentException("Invalid connection details. Copy the three-line connection text from computer Settings.");
    }
}
