package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class PairingLinkTest {
    private static final String CODE = "btp_" + "0123456789abcdef".repeat(4);
    private static String link(String query) { return "botsteam://pair?" + query; }
    private static String good() { return link("v=1&url=https%3A%2F%2Fbots.example.com%3A8443&code=" + CODE + "&name=Chi%27s+Mac"); }

    @Test public void parsesTheDesktopIntentLink() {
        PairingLink parsed = PairingLink.parse(good());
        assertEquals("https://bots.example.com:8443", parsed.origin);
        assertEquals(CODE, parsed.code);
        assertEquals("Chi's Mac", parsed.name);
        assertEquals("", PairingLink.parse(link("v=1&url=https%3A%2F%2Fbots.example.com&code=" + CODE)).name);
        assertEquals("http://192.168.1.5:8099", PairingLink.parse(link("v=1&url=http%3A%2F%2F192.168.1.5%3A8099&code=" + CODE)).origin);
    }

    @Test public void rejectsTamperedOrUnsafeLinks() {
        for (String bad : new String[]{null, "", "https://pair?v=1", "botsteam://other?v=1&url=https%3A%2F%2Fa.com&code=" + CODE,
                link("v=2&url=https%3A%2F%2Fa.com&code=" + CODE), link("v=1&url=http%3A%2F%2Fa.com&code=" + CODE), link("v=1&url=http%3A%2F%2F8.8.8.8%3A8099&code=" + CODE),
                link("v=1&url=https%3A%2F%2Fa.com%2Fapi&code=" + CODE), link("v=1&url=https%3A%2F%2Fuser%40a.com&code=" + CODE),
                link("v=1&url=HTTPS%3A%2F%2FA.com&code=" + CODE), link("v=1&url=https%3A%2F%2Fa.com&code=" + CODE.toUpperCase()),
                link("v=1&url=https%3A%2F%2Fa.com&code=bt_" + CODE.substring(4)), link("v=1&url=https%3A%2F%2Fa.com"),
                link("v=1&url=https%3A%2F%2Fa.com&code=" + CODE + "&code=" + CODE), link("v=1&url=https%3A%2F%2Fa.com&code=" + CODE + "&token=x"),
                link("v=1&url=https%3A%2F%2Fa.com&code=" + CODE) + "#frag", "botsteam://pair/x?v=1&url=https%3A%2F%2Fa.com&code=" + CODE,
                "botsteam://evil@pair?v=1&url=https%3A%2F%2Fa.com&code=" + CODE, link("v=1&url=https%3A%2F%2Fa.com&code=" + CODE + "&name=" + "a".repeat(1100))}) {
            try { PairingLink.parse(bad); fail("accepted " + bad); }
            catch (IllegalArgumentException expected) { assertFalse(expected.getMessage().contains(CODE)); }
        }
    }

    @Test public void cleansDisplayNameAndManualCode() {
        assertEquals("Mac mini", PairingLink.cleanName(" Mac\u0000\u202e  mini "));
        assertEquals(60, PairingLink.cleanName("x".repeat(100)).length());
        assertEquals("123456", PairingLink.manualCode("123 456"));
        assertEquals("000042", PairingLink.manualCode("000042"));
        assertNull(PairingLink.manualCode("12345"));
        assertNull(PairingLink.manualCode("bt_123456"));
        assertNull(PairingLink.manualCode(null));
    }
}
