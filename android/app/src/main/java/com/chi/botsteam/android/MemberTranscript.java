package com.chi.botsteam.android;

import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Member-only headline and delivery formatting. */
final class MemberTranscript {
    private MemberTranscript() {}
    private static final String ESCALATION = "ESCALATION_REQUIRED:";
    private static final Pattern VERDICT = Pattern.compile("^(?:\\*\\*|`)?(APPROVE|CHANGES_REQUESTED)\\b(?:\\*\\*|`)?[ \\t:：.\\-–—]*");
    private static final Pattern LIST = Pattern.compile("^(?:[-*+•]\\s+(?:\\[[ xX]\\]\\s+)?|>\\s?|\\d+[.)]\\s+)");
    private static final Pattern STOP = Pattern.compile("[。！？]|[.!?](?=\\s|$)");
    static boolean escalated(String text) { return text.trim().startsWith(ESCALATION); }

    static String conclusion(String headline, String speech) {
        String raw = speech.trim(), marker = "";
        Matcher verdict = VERDICT.matcher(raw);
        if (escalated(raw)) { marker = ESCALATION; raw = raw.substring(ESCALATION.length()).trim(); }
        else if (verdict.find()) { marker = verdict.group(1); raw = raw.substring(verdict.end()).trim(); }
        String sentence = firstSentence(headline);
        if (sentence.isEmpty()) sentence = firstSentence(raw);
        if (!marker.isEmpty()) return sentence.isEmpty() ? marker : marker + " " + sentence;
        // No prose (e.g. a code-only answer): quote a bounded excerpt rather than inventing success.
        return sentence.isEmpty() ? bounded(speech.trim()) : sentence;
    }
    static boolean longSpeech(String text) {
        String first = firstSentence(text);
        return !first.isEmpty() && text.replaceAll("[\\s*`#>|]", "").length() > first.replaceAll("\\s", "").length() + 8;
    }
    private static String firstSentence(String text) {
        String fence = "";
        for (int pos = 0, end; pos < text.length(); pos = end + 1) {
            end = text.indexOf('\n', pos); if (end < 0) end = text.length();
            String line = text.substring(pos, end).trim();
            if (line.startsWith("```") || line.startsWith("~~~")) {
                String token = line.substring(0, 3); if (fence.isEmpty()) fence = token; else if (fence.equals(token)) fence = "";
                continue;
            }
            if (!fence.isEmpty() || line.isEmpty() || line.startsWith("#") || line.startsWith("|") || line.endsWith(":") || line.endsWith("：")) continue;
            line = LIST.matcher(line).replaceFirst("").replace("**", "").replace("`", "").trim();
            if (line.isEmpty()) continue;
            Matcher stop = STOP.matcher(line); if (stop.find()) line = line.substring(0, stop.end());
            return bounded(line);
        }
        return "";
    }
    private static String bounded(String text) {
        return text.codePointCount(0, text.length()) > 120 ? text.substring(0, text.offsetByCodePoints(0, 119)).trim() + "…" : text;
    }
}
