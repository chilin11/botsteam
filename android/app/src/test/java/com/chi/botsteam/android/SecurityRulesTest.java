package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.*;

public class SecurityRulesTest {
    private static final String COOKIE = "botsteam_remote_session=opaque-value; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Strict";

    @Test public void normalizesOrigin() {
        assertEquals("https://example.com", SecurityRules.origin(" HTTPS://Example.COM:443/ "));
        assertEquals("https://example.com:8443", SecurityRules.origin("https://example.com:8443/"));
        assertEquals("https://[::1]", SecurityRules.origin("https://[::1]/"));
        assertEquals("https://xn--bcher-kva.example", SecurityRules.origin("https://xn--bcher-kva.example"));
    }

    @Test public void rejectsUnsafeOrNonOriginInputs() {
        String[] bad = {null, "", "example.com", "http://example.com", "http://localhost:8080/",
                "https://user:password@example.com", "https://token@example.com", "https://example.com/chat",
                "https://example.com//", "https://example.com/%2F", "https://example.com?token=secret",
                "https://example.com?", "https://example.com#", "https://example.com/#secret",
                "https://example.com:0", "https://example.com:65536", "https://example.com:",
                "https://example.com:-1", "https://example.com\\@evil.com", "javascript:alert(1)",
                "file:///private/data", "content://provider/file", "https://exa mple.com", "https:///example.com",
                "https://example.com\n.evil.com", "https://example.com%2Fevil.com"};
        for (String input : bad) {
            try { SecurityRules.origin(input); fail("Accepted an invalid origin"); }
            catch (IllegalArgumentException expected) { assertFalse(expected.getMessage().contains("secret")); }
        }
    }

    @Test public void sameOriginUsesSchemeHostAndEffectivePort() {
        assertTrue(SecurityRules.sameOrigin("https://example.com", "https://EXAMPLE.COM:443/api/events?q=1#event"));
        assertTrue(SecurityRules.sameOrigin("https://example.com:8443", "https://example.com:8443/chat"));
        assertFalse(SecurityRules.sameOrigin("https://example.com", "https://example.com:8443/"));
        assertFalse(SecurityRules.sameOrigin("https://example.com", "http://example.com/"));
        assertFalse(SecurityRules.sameOrigin("https://example.com", "https://example.com.evil.com/"));
        assertFalse(SecurityRules.sameOrigin("https://example.com", "https://example.com@evil.com/"));
        assertFalse(SecurityRules.sameOrigin(null, "https://example.com/"));
    }

    @Test public void allowsOnlySafeExternalHttpsUrls() {
        assertTrue(SecurityRules.externalHttps("https://external.example/doc#part"));
        for (String url : new String[]{"http://example.com", "javascript:alert(1)", "data:text/html,test",
                "blob:https://example.com/id", "intent://test", "tel:123", "file:///etc/passwd",
                "content://provider/item", "https://secret@example.com"}) {
            assertFalse(SecurityRules.externalHttps(url));
        }
    }

    @Test public void acceptsContractCookie() {
        assertTrue(SecurityRules.validSessionCookie(COOKIE));
        assertTrue(SecurityRules.validSessionCookie(COOKIE.replace("Max-Age=2592000", "Max-Age=60")));
    }

    @Test public void rejectsUnsafeCookies() {
        assertFalse(SecurityRules.validSessionCookie(null));
        for (String attribute : new String[]{"; HttpOnly", "; Secure", "; SameSite=Strict", "; Path=/", "; Max-Age=2592000"}) {
            assertFalse(SecurityRules.validSessionCookie(COOKIE.replace(attribute, "")));
        }
        for (String bad : new String[]{COOKIE + "; Domain=example.com", COOKIE + "; Secure", COOKIE + "\r\nX: value",
                COOKIE.replace("Strict", "None"), COOKIE.replace("2592000", "2592001"), COOKIE.replace("2592000", "0"),
                COOKIE.replace("2592000", "-1"), COOKIE.replace("2592000", "forever"), COOKIE.replace("Path=/", "Path=/api"),
                COOKIE.replace("opaque-value", ""), COOKIE.replace("opaque-value", "comma,value"),
                COOKIE.replace("opaque-value", "quoted\"value"), COOKIE.replace("opaque-value", "a".repeat(8200))}) {
            assertFalse(SecurityRules.validSessionCookie(bad));
        }
    }

    @Test public void sanitizesDownloadFilename() {
        assertEquals("download", SecurityRules.safeFilename(".."));
        assertEquals("download", SecurityRules.safeFilename(null));
        assertEquals(".._.._secret.txt", SecurityRules.safeFilename("../../secret.txt"));
        assertEquals("report_.pdf", SecurityRules.safeFilename("report\n.pdf"));
        assertEquals(120, SecurityRules.safeFilename("a".repeat(200)).length());
    }

    @Test public void typedAddressesNeedNoSchemeOrPort() {
        assertEquals("http://192.168.1.5:8099", SecurityRules.typedOrigin(" 192.168.1.5 "));
        assertEquals("http://192.168.1.5:8099", SecurityRules.typedOrigin("192.168.1.5/"));
        assertEquals("http://10.0.0.2:18099", SecurityRules.typedOrigin("10.0.0.2:18099"));
        assertEquals("https://bots.example.com", SecurityRules.typedOrigin("bots.example.com"));
        assertEquals("https://bots.example.com:8443", SecurityRules.typedOrigin("Bots.Example.com:8443/"));
        // An explicit scheme is never rewritten, and the strict rules still apply.
        assertEquals("http://192.168.1.5:8099", SecurityRules.typedOrigin("http://192.168.1.5:8099"));
        assertEquals("https://192.168.1.5", SecurityRules.typedOrigin("https://192.168.1.5"));
        assertEquals("https://8.8.8.8", SecurityRules.typedOrigin("8.8.8.8")); // public IP: HTTPS, never cleartext
        for (String bad : new String[]{"", "  ", "http://localhost:8099", "http://8.8.8.8:8099", "192.168.1.5:8099/api",
                "bots.example.com/chat", "user@192.168.1.5", "bots.example.com?token=secret", "192.168.1.5:0"}) {
            try { SecurityRules.typedOrigin(bad); fail("accepted " + bad); } catch (IllegalArgumentException expected) { }
        }
    }

    @Test public void lanOriginsArePrivateIPv4Only() {
        assertEquals("http://192.168.1.5:8099", SecurityRules.origin("http://192.168.1.5:8099/"));
        assertEquals("http://10.0.0.2", SecurityRules.origin("HTTP://10.0.0.2:80"));
        assertEquals("http://100.101.102.103:8099", SecurityRules.origin("http://100.101.102.103:8099"));
        assertTrue(SecurityRules.isLan(SecurityRules.origin("http://172.16.0.9:8099")));
        assertFalse(SecurityRules.isLan(SecurityRules.origin("https://192.168.1.5:8443")));
        for (String bad : new String[]{"http://8.8.8.8:8099", "http://127.0.0.1:8099", "http://bots.local:8099", "http://192.168.1.5.nip.io",
                "http://172.32.0.1", "http://100.128.0.1", "http://192.168.01.5", "http://[fd00::1]:8099", "http://user@192.168.1.5",
                "http://192.168.1.5:8099/api", "http://192.168.1.5:0", "http://192.168.1.5:"}) {
            try { SecurityRules.origin(bad); fail("accepted " + bad); } catch (IllegalArgumentException expected) { }
        }
        assertFalse(SecurityRules.sameOrigin("http://192.168.1.5:8099", "https://192.168.1.5:8099/api/x"));
        assertTrue(SecurityRules.sameOrigin("http://192.168.1.5:8099", "http://192.168.1.5:8099/api/x"));
        String lanCookie = SecurityRules.SESSION_COOKIE + "=v; HttpOnly; SameSite=Strict; Path=/; Max-Age=60";
        assertFalse(SecurityRules.validSessionCookie(lanCookie));
        assertTrue(SecurityRules.validSessionCookie(lanCookie, false));
        assertFalse(SecurityRules.externalHttps("http://192.168.1.5:8099"));
    }
}
