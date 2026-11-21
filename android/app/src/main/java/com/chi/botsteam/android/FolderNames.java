package com.chi.botsteam.android;

import java.nio.charset.StandardCharsets;
import java.util.Locale;

/** Portable single folder component; mirrored by the computer endpoint (which is authoritative). */
final class FolderNames {
    private FolderNames() {}
    static boolean valid(String name) {
        if (name == null || name.isEmpty() || name.equals(".") || name.equals("..")
                || name.endsWith(".") || name.endsWith(" ") || name.getBytes(StandardCharsets.UTF_8).length > 255) return false;
        for (int i = 0; i < name.length(); i++) {
            char c = name.charAt(i);
            if (Character.isISOControl(c) || "/\\:*?\"<>|".indexOf(c) >= 0) return false;
            if (Character.isHighSurrogate(c)) { if (++i >= name.length() || !Character.isLowSurrogate(name.charAt(i))) return false; }
            else if (Character.isLowSurrogate(c)) return false;
        }
        String base = name.split("\\.", 2)[0].toUpperCase(Locale.ROOT);
        return !base.matches("CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³]");
    }
}
