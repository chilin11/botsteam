package com.chi.botsteam.android;

import org.junit.Test;
import java.util.Arrays;
import java.util.Collections;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

public class RoleAvailabilityTest {
    @Test public void sshMCPReportsOnlyUsableGroups() {
        assertEquals("SSH MCP · remote files and remote commands", RoleAvailability.sshMCPHint(null, false));
        assertEquals("SSH MCP · remote commands", RoleAvailability.sshMCPHint(Arrays.asList("browser", "shell"), false));
        assertEquals("SSH MCP · 远程文件", RoleAvailability.sshMCPHint(Collections.singletonList("files"), true));
        assertEquals("", RoleAvailability.sshMCPHint(Collections.singletonList("browser"), false));
        assertEquals("", RoleAvailability.sshMCPHint(Collections.emptyList(), false));
    }

    @Test public void acpIsARoleDefaultNotAConversationOverride() {
        assertTrue(RoleAvailability.modelChoice(true, "antigravity-acp"));
        assertFalse(RoleAvailability.modelChoice(false, "antigravity-acp"));
        assertTrue(RoleAvailability.modelChoice(false, "cpa"));
    }

    @Test public void acpSupportsAutoCompactSetting() {
        // org.json is an unmocked Android stub in JVM tests: exercise the pure overload.
        assertTrue(RoleAvailability.canSetAutoCompact("antigravity-acp", "gemini-4-neon-high", Boolean.TRUE));
        assertFalse("setting not reported by the server", RoleAvailability.canSetAutoCompact("antigravity-acp", "gemini-4-neon-high", null));
        assertFalse("no model configured", RoleAvailability.canSetAutoCompact("antigravity-acp", " ", Boolean.TRUE));
        assertFalse("legacy placeholder model", RoleAvailability.canSetAutoCompact("default", "claude-sonnet-4", Boolean.TRUE));
    }

    @Test public void fallbackIsAnotherModelOfTheSameBot() {
        assertTrue(RoleAvailability.fallbackChoice(false, "cpa", "gpt-5", "claude", "opus"));
        assertTrue(RoleAvailability.fallbackChoice(false, "cpa", "gpt-5", "cpa", "gpt-6"));
        assertFalse("primary model is not its own fallback", RoleAvailability.fallbackChoice(false, "cpa", "gpt-5", "cpa", "gpt-5"));
        assertTrue(RoleAvailability.fallbackChoice(false, "cpa", "gpt-5", "antigravity-acp", "gemini"));
        assertFalse("coordinator cannot switch to ACP implicitly", RoleAvailability.fallbackChoice(true, "cpa", "gpt-5", "antigravity-acp", "gemini"));
        assertTrue("the Coordinator may have a fallback model", RoleAvailability.fallbackChoice(true, "cpa", "gpt-5", "claude", "opus"));
        assertFalse(RoleAvailability.fallbackChoice(false, "cpa", "gpt-5", "", "opus"));
    }
    @Test public void fallbackThinkingNeedsTheServerFieldAndAFallbackModel() {
        // org.json is an unmocked stub in JVM tests: exercise the pure overload.
        assertTrue("legacy empty value still means the server supports the field", RoleAvailability.canSetFallbackThinking("", "cpa", "opus"));
        assertTrue(RoleAvailability.canSetFallbackThinking("high", "cpa", "opus"));
        assertFalse("older computer omits the field", RoleAvailability.canSetFallbackThinking(null, "cpa", "opus"));
        assertFalse(RoleAvailability.canSetFallbackThinking(Boolean.TRUE, "cpa", "opus"));
        assertFalse("no fallback model", RoleAvailability.canSetFallbackThinking("", "", ""));
        assertFalse(RoleAvailability.canSetFallbackThinking("", "cpa", " "));
    }

    @Test public void newFallbackModelUsesItsOwnDefaultLevel() {
        assertEquals("high", RoleAvailability.fallbackThinkingFor("cpa", "opus", Arrays.asList("off", "low", "high"), "high"));
        assertEquals("unsupported default falls back to medium", "medium", RoleAvailability.fallbackThinkingFor("cpa", "opus", Arrays.asList("low", "medium", "high"), "xhigh"));
        assertEquals("first level that is not off", "low", RoleAvailability.fallbackThinkingFor("cpa", "opus", Arrays.asList("off", "low", "high"), ""));
        assertEquals("off", RoleAvailability.fallbackThinkingFor("cpa", "fast", Collections.singletonList("off"), ""));
        assertEquals("clearing the fallback clears its level", "", RoleAvailability.fallbackThinkingFor("", "", Arrays.asList("low", "high"), "high"));
        assertEquals("unlisted model: the computer picks its default", "", RoleAvailability.fallbackThinkingFor("cpa", "gone", null, ""));
    }

    @Test public void legacyEmptyFallbackLevelShowsTheEffectiveDefault() {
        assertEquals("默认(高)", RoleAvailability.fallbackThinkingLabel("", Arrays.asList("off", "low", "high"), "high", true));
        assertEquals("Default (Low)", RoleAvailability.fallbackThinkingLabel("", Arrays.asList("off", "low", "high"), "", false));
        assertEquals("Default", RoleAvailability.fallbackThinkingLabel("", null, "", false));
        assertEquals("超高", RoleAvailability.fallbackThinkingLabel("xhigh", Arrays.asList("low", "xhigh"), "low", true));
    }

    @Test public void defaultThinkingMatchesTheServerOrder() {
        assertEquals("low", MobileFeatures.defaultThinking(Arrays.asList("low", "medium"), "low"));
        assertEquals("medium", MobileFeatures.defaultThinking(Arrays.asList("low", "medium"), "max"));
        assertEquals("minimal", MobileFeatures.defaultThinking(Arrays.asList("off", "minimal", "low"), ""));
        assertEquals("off", MobileFeatures.defaultThinking(Collections.singletonList("off"), null));
        assertEquals("off", MobileFeatures.defaultThinking(Collections.emptyList(), ""));
        assertEquals("same model keeps a supported level", "low", MobileFeatures.preferredThinking(Arrays.asList("off", "low", "high"), "high", true, "low"));
        assertEquals("high", MobileFeatures.preferredThinking(Arrays.asList("off", "low", "high"), "high", false, "low"));
    }

    @Test public void fallbackNoticeUsesFixedCopyAndBoundedModelIds() {
        assertEquals("cpa/gpt-5 失败（服务商限流），此 Bot 已改用备用模型 claude/opus 继续本任务；失败那次可能留下部分改动。",
                ProviderNotice.fallbackText("cpa/gpt-5", "claude/opus", "rate_limit", "", true));
        assertEquals("cpa/gpt-5 failed (Provider quota or billing limit). This Bot continues the task on its fallback model claude/opus; the failed attempt may have left partial changes.",
                ProviderNotice.fallbackText("cpa/gpt-5", "claude/opus", "quota", "", false));
        assertEquals("cpa/gpt-5 failed (Selected model is unavailable). This Bot continues the task on its fallback model claude/opus; the failed attempt may have left partial changes.",
                ProviderNotice.fallbackText("cpa/gpt-5", "claude/opus", "model_unavailable", "", false));
        assertEquals("Fallback model claude/gone not used: the fallback model is no longer configured.",
                ProviderNotice.fallbackText("cpa/gpt-5", "claude/gone", "quota", "model_not_configured", false));
        assertEquals("", ProviderNotice.fallbackText("a/b", "c/d", "quota", "RAW secret", false));
        assertFalse(ProviderNotice.fallbackText("a/b", "c/d", "RAW secret", "", false).contains("RAW"));
    }
}
