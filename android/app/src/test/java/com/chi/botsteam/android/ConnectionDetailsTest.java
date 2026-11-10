package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class ConnectionDetailsTest {
    private static final String TOKEN = "bt_" + "0123456789abcdef".repeat(4);
    private static String text(String origin, String token) { return "BOTSTEAM-CONNECT-1\n" + origin + "\n" + token; }

    @Test public void exactCrossPlatformTextAndNormalization() {
        ConnectionDetails details = ConnectionDetails.parse(text("HTTPS://Example.COM:443/", TOKEN));
        assertEquals("https://example.com", details.origin); assertEquals(TOKEN, details.token);
        assertEquals("https://[::1]:8443", ConnectionDetails.parse(text("https://[::1]:8443", TOKEN)).origin);
        assertEquals("https://example.com", ConnectionDetails.parse(" \r\n" + text("https://example.com", TOKEN).replace("\n", "\r\n") + "\r\n ").origin);
    }
    @Test public void rejectsExtraFieldsAndUnsafeOriginsWithoutSecrets() {
        for (String origin : new String[]{"http://example.com", "https://secret@example.com", "https://example.com/api",
                "https://example.com//", "https://example.com?token=secret", "https://example.com#secret", "https://example.com:0",
                "https://example.com:65536", "https://example.com\\@evil.com", "http://192.168.1.5:8099", " https://example.com", "https://exam\u202eple.com"}) reject(text(origin, TOKEN));
        for (String bad : new String[]{null, "", text("https://example.com", TOKEN) + "\nsecret", text("https://example.com", TOKEN) + "\n\nsecret",
                text("https://example.com", TOKEN).replace("\n", "\r"), "\t" + text("https://example.com", TOKEN),
                text("https://example.com", TOKEN) + "\u0000", text("https://example.com", TOKEN).replace("-1\n", "-2\n"),
                "https://example.com/?token=" + TOKEN, "BOTSTEAM-CONNECT-1\n\nhttps://example.com\n" + TOKEN}) reject(bad);
    }
    @Test public void strictLowercaseTokenAndBounds() {
        for (String token : new String[]{"", "secret", TOKEN.toUpperCase(), TOKEN.substring(1), TOKEN + "0", " " + TOKEN,
                TOKEN.substring(0, 66) + "g", TOKEN.substring(0, 30) + "\t" + TOKEN.substring(31)}) reject(text("https://example.com", token));
        reject(text("https://" + "a".repeat(ConnectionDetails.MAX_ORIGIN_LENGTH), TOKEN));
        reject(" ".repeat(ConnectionDetails.MAX_TEXT_LENGTH) + text("https://example.com", TOKEN));
    }
    @Test public void boundedBeforeConvertingExternalCharSequence() {
        CharSequence huge = new CharSequence() {
            public int length() { return ConnectionDetails.MAX_TEXT_LENGTH + 1; }
            public char charAt(int index) { throw new AssertionError("Must bound first"); }
            public CharSequence subSequence(int start, int end) { throw new AssertionError("Must bound first"); }
            public String toString() { throw new AssertionError("Must bound first"); }
        };
        try { ConnectionDetails.parse(huge); fail("Accepted oversized input"); } catch (IllegalArgumentException expected) { /* bounded */ }
    }
    private static void reject(String input) {
        try { ConnectionDetails.parse(input); fail("Accepted invalid connection text"); }
        catch (IllegalArgumentException expected) {
            assertFalse(expected.getMessage().contains(TOKEN)); assertFalse(expected.getMessage().contains("secret"));
            assertNull(expected.getCause());
        }
    }
}
