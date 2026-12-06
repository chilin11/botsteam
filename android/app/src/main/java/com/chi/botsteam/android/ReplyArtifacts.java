package com.chi.botsteam.android;

import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Explicit build outputs in a Bot reply, not a filesystem scan. Existence is checked on tap. */
final class ReplyArtifacts {
    private ReplyArtifacts() {}
    private static final Pattern BARE = Pattern.compile("[^\\s`<>\\[\\]()\"'|;&$]+");
    private static final Pattern REFERENCE = Pattern.compile("`([^`\\r\\n]{1,4096})`|\\]\\(\\s*(?:<([^<>\\r\\n]{1,4096})>|([^\\s()]{1,4096}))\\s*\\)");
    static List<String> paths(String text, String root) {
        LinkedHashSet<String> paths = new LinkedHashSet<>();
        if (text == null || root == null || root.isEmpty()) return new ArrayList<>();
        String fence = null;
        for (String line : text.split("\n")) {
            String raw = line.trim();
            if (raw.startsWith("```") || raw.startsWith("~~~")) {
                String marker = raw.substring(0, 3);
                if (fence == null) fence = marker; else if (fence.equals(marker)) fence = null;
                continue;
            }
            if (fence == null) {
                Matcher links = REFERENCE.matcher(raw);
                while (paths.size() < 16 && links.find()) {
                    String target = links.group(1) != null ? links.group(1) : links.group(2) != null ? links.group(2) : links.group(3);
                    add(paths, target, root);
                }
            }
            if (paths.size() < 16 && BARE.matcher(raw).matches()) add(paths, raw, root);
            if (paths.size() >= 16) break;
        }
        return new ArrayList<>(paths);
    }
    private static void add(LinkedHashSet<String> paths, String target, String root) {
        String path = MobileFeatures.localPath(target.trim(), root);
        if (MobileFeatures.downloadableArtifact(path)) paths.add(path);
    }
}
