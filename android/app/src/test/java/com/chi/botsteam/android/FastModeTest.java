package com.chi.botsteam.android;

import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

/** Same model rule as web/bot-fast.js isGPTFastModel; the computer still validates the protocol. */
public class FastModeTest {
    @Test public void gptChatModelsShowTheToggle() {
        assertTrue(MobileFeatures.gptFastModel("gpt-5.5"));
        assertTrue(MobileFeatures.gptFastModel("GPT-6.2-astra"));
        assertTrue(MobileFeatures.gptFastModel("openai/gpt-5-mini"));
        assertTrue(MobileFeatures.gptFastModel("  gpt-4.1  "));
    }

    @Test public void otherModelsAndImageModelsDoNot() {
        assertFalse(MobileFeatures.gptFastModel(""));
        assertFalse(MobileFeatures.gptFastModel(null));
        assertFalse(MobileFeatures.gptFastModel("claude-sonnet-4"));
        assertFalse(MobileFeatures.gptFastModel("gpt-image-2.6"));
        assertFalse(MobileFeatures.gptFastModel("openai/gpt-image"));
        assertFalse(MobileFeatures.gptFastModel("my gpt-5"));
        assertFalse(MobileFeatures.gptFastModel("chatgpt-4o"));
    }
}
