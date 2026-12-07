package com.chi.botsteam.android;

import org.junit.Test;
import static org.junit.Assert.assertEquals;

public class PhoneSettingsTest {
    @Test public void sizesPreserveDefaultsAndRejectUnknownPreferences() {
        assertEquals(16.5f, PhoneSettings.sized(16.5f, 1), 0f);
        assertEquals(18.5f, PhoneSettings.sized(16.5f, 2), 0f);
        assertEquals(12f, PhoneSettings.sized(14f, 0), 0f);
        assertEquals(14f, PhoneSettings.sized(14f, 99), 0f);
        assertEquals(14f, PhoneSettings.sized(14f, -1), 0f);
    }

    @Test public void activityUsesDesktopToolNamesWithoutMiscountingNetworkReadsAsFiles() {
        assertEquals("search", ActivitySummary.category("code_query"));
        assertEquals("other", ActivitySummary.category("web_fetch"));
        assertEquals("代码查询", ActivitySummary.title("code_query", true));
        assertEquals("Read web page", ActivitySummary.title("web_fetch", false));
        assertEquals("Headless browser", ActivitySummary.title("headless_browser", false));
        assertEquals("写入", ActivitySummary.title("write", true));
        assertEquals("操作浏览器", ActivitySummary.title("Browser", true));
        assertEquals("Search memory", ActivitySummary.title("memory_search", false));
        assertEquals("custom_mcp_tool", ActivitySummary.title("custom_mcp_tool", true));
    }
}
