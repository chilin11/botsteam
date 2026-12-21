package com.chi.botsteam.android;

import org.junit.Test;

import java.util.Arrays;
import java.util.Collections;
import java.util.List;

import static org.junit.Assert.*;

public class PermissionModesTest {
    private static final List<String> TRUSTED = Arrays.asList("file_write", "shell", "plugin_execute", "mcp_execute",
            "network", "browser_read", "browser_observe", "browser_control");

    @Test public void presetsMatchTheDesktopLists() {
        assertEquals(Collections.emptyList(), PermissionModes.preset(PermissionModes.ASK));
        assertEquals(Collections.singletonList("file_write"), PermissionModes.preset(PermissionModes.FILES));
        assertEquals(TRUSTED, PermissionModes.preset(PermissionModes.TRUSTED));
        assertNull(PermissionModes.preset(PermissionModes.CUSTOM));
        assertNull(PermissionModes.preset("anything"));
    }

    @Test public void modeIsThePresetWithTheSameSetInAnyOrder() {
        assertEquals(PermissionModes.ASK, PermissionModes.mode(Collections.emptyList()));
        assertEquals(PermissionModes.FILES, PermissionModes.mode(Collections.singletonList("file_write")));
        List<String> shuffled = Arrays.asList("browser_control", "network", "shell", "file_write", "mcp_execute",
                "browser_observe", "plugin_execute", "browser_read");
        assertEquals(PermissionModes.TRUSTED, PermissionModes.mode(shuffled));
    }

    @Test public void anythingElseIsCustomAndUnreadIsNeverAPreset() {
        assertEquals(PermissionModes.CUSTOM, PermissionModes.mode(Collections.singletonList("shell")));
        assertEquals(PermissionModes.CUSTOM, PermissionModes.mode(Arrays.asList("file_write", "shell")));
        // Trusted plus sudo, and trusted minus one, are not trusted.
        List<String> more = new java.util.ArrayList<>(TRUSTED); more.add("sudo");
        assertEquals(PermissionModes.CUSTOM, PermissionModes.mode(more));
        assertEquals(PermissionModes.CUSTOM, PermissionModes.mode(TRUSTED.subList(0, 7)));
        // Same length as a preset but different members.
        assertEquals(PermissionModes.CUSTOM, PermissionModes.mode(Collections.singletonList("sudo")));
        assertEquals(PermissionModes.CUSTOM, PermissionModes.mode(null));
    }

    @Test public void onlyANewCapabilityIsAnEscalation() {
        assertFalse(PermissionModes.escalates(TRUSTED, Collections.emptyList()));
        assertFalse(PermissionModes.escalates(TRUSTED, Collections.singletonList("file_write")));
        assertFalse(PermissionModes.escalates(TRUSTED, TRUSTED));
        assertTrue(PermissionModes.escalates(Collections.emptyList(), Collections.singletonList("file_write")));
        assertTrue(PermissionModes.escalates(Collections.singletonList("file_write"), TRUSTED));
        // Dropping seven capabilities while adding one still needs confirmation.
        assertTrue(PermissionModes.escalates(TRUSTED, Collections.singletonList("sudo")));
        assertTrue(PermissionModes.escalates(null, Collections.singletonList("shell")));
        assertFalse(PermissionModes.escalates(null, null));
    }

    @Test public void elevenCapabilitiesWithDesktopWording() {
        assertEquals(11, PermissionModes.CAPABILITIES.length);
        for (String[] row : PermissionModes.CAPABILITIES) {
            assertEquals(5, row.length);
            for (String cell : row) assertFalse(cell.isEmpty());
        }
        assertEquals("终端命令", PermissionModes.title("shell", true));
        assertEquals("Desktop control", PermissionModes.title("computer_control", false));
        assertEquals("unknown_cap", PermissionModes.title("unknown_cap", false));
        assertEquals("Project file writes, SSH sudo elevation, future_cap",
                PermissionModes.titles(Arrays.asList("future_cap", "sudo", "file_write"), false));
        assertEquals("项目文件写入、终端命令", PermissionModes.titles(Arrays.asList("shell", "file_write"), true));
    }

    @Test public void approvalScopesFollowTheComputer() throws Exception {
        assertTrue("an older computer omits allowed_scopes", PermissionModes.projectScopeAllowed(new org.json.JSONObject().put("id", "x")));
        assertTrue(PermissionModes.projectScopeAllowed(new org.json.JSONObject().put("allowed_scopes", new org.json.JSONArray().put("once").put("project"))));
        assertFalse(PermissionModes.projectScopeAllowed(new org.json.JSONObject().put("allowed_scopes", new org.json.JSONArray().put("once"))));
    }

    @Test public void policyWritesEchoTheBindingOnlyWhenKnown() throws Exception {
        assertNull(PermissionModes.bindingRevision(new org.json.JSONObject().put("capabilities", new org.json.JSONArray())));
        assertEquals(Long.valueOf(7), PermissionModes.bindingRevision(new org.json.JSONObject().put("binding_revision", 7)));
        org.json.JSONObject old = PermissionModes.policyWrite("p", Collections.singletonList("shell"), null);
        assertFalse(old.has("expected_binding_revision")); assertEquals("shell", old.getJSONArray("capabilities").getString(0));
        assertEquals(7L, PermissionModes.policyWrite("p", Collections.emptyList(), 7L).getLong("expected_binding_revision"));
        assertTrue(PermissionModes.staleBinding(409, "{\"error\":\"project permission binding changed\",\"code\":\"stale_binding\"}"));
        assertFalse(PermissionModes.staleBinding(409, "{\"code\":\"other\"}"));
        assertFalse(PermissionModes.staleBinding(500, "{\"code\":\"stale_binding\"}"));
    }
}
