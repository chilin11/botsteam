package com.chi.botsteam.android;

import org.junit.Test;
import java.util.Arrays;
import static org.junit.Assert.*;

public class ReplyArtifactsTest {
    @Test public void normalizedLinksCodeAndBarePathsDeduplicate() {
        String message = "[Install](</work/app/build/My App.apk>) or `build/My App.apk`\n[again](./build/My%20App.apk)\n```text\nout/archive.zip\n```\napp.APK";
        assertEquals(Arrays.asList("build/My App.apk", "out/archive.zip", "app.APK"), ReplyArtifacts.paths(message, "/work/app"));
    }
    @Test public void neverUsesExternalOrOutsideWorkspaceTargets() {
        String message = "[app.apk](https://other.test/app.apk)\n`../outside.apk`\n/work/other/app.apk\nscript.sh\n[bad](%2e%2e/out.apk)\nadb install build/app.apk";
        assertTrue(ReplyArtifacts.paths(message, "/work/app").isEmpty());
        assertTrue(ReplyArtifacts.paths("build/output.apk", "").isEmpty());
    }
}
