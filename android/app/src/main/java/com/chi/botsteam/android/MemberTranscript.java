package com.chi.botsteam.android;

import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Projects real member speech/tool groups into timeline rows. Never summarizes a leader or direct reply. */
final class MemberTranscript {
    private MemberTranscript() {}
    private static final String ESCALATION = "ESCALATION_REQUIRED:";
    private static final Pattern VERDICT = Pattern.compile("^(?:\\*\\*|`)?(APPROVE|CHANGES_REQUESTED)\\b(?:\\*\\*|`)?[ \\t:：.\\-–—]*");
    private static final Pattern LIST = Pattern.compile("^(?:[-*+•]\\s+(?:\\[[ xX]\\]\\s+)?|>\\s?|\\d+[.)]\\s+)");
    private static final Pattern STOP = Pattern.compile("[。！？]|[.!?](?=\\s|$)");
    static boolean escalated(String text) { return text.trim().startsWith(ESCALATION); }

    static void add(List<ChatState.Message> out, ChatState.Message source, String headline, String summary) {
        if (!source.member) { out.add(source); return; }
        ChatState.Run run = source.run;
        String delivery = "";
        if (!source.historical && (source.status.equals("completed") || source.status.equals("failed"))) {
            if (run != null) delivery = run.reply;
            if (delivery.isEmpty()) {
                String saved = run != null && !run.summary.isEmpty() ? run.summary : summary;
                // Raw execution errors are not deliveries. Leave them to the existing safe diagnostics.
                if (source.status.equals("completed")) delivery = saved.isEmpty() ? headline : saved;
                else if (source.startup == null && escalated(saved) && (source.failure == null || source.failure == ProviderNotice.UNKNOWN_FAILURE)) delivery = saved;
            }
        }
        int first = out.size();
        ChatState.Segment tail = run == null || run.segments.isEmpty() ? null : run.segments.get(run.segments.size() - 1);
        String finalSpeech = delivery;
        boolean replaceTail = false;
        if (!delivery.isEmpty() && tail != null && tail.calls == null && tail.messageIndex == run.messageIndex && !run.speechBreak) {
            String last = tail.text.toString(), joined = run.text.toString();
            // Some logs saved the concatenation; others saved only the last Pi message. Don't echo either.
            if (delivery.startsWith(joined)) {
                finalSpeech = delivery.substring(joined.length() - last.length()); replaceTail = true;
            } else if (run.reply.isEmpty() && delivery.endsWith("\n[bounded]")
                    // Older events can carry only the bounded summary; keep the matching full streamed tail.
                    && last.trim().startsWith(delivery.substring(0, delivery.length() - "\n[bounded]".length()))) {
                finalSpeech = delivery = last; replaceTail = true;
            } else replaceTail = !last.trim().isEmpty() && delivery.trim().startsWith(last.trim());
        }
        if (run != null) for (ChatState.Segment segment : run.segments) {
            String text = segment.text.toString();
            if (segment.calls == null && text.trim().isEmpty()) continue;
            boolean finalRow = segment == tail && replaceTail;
            ChatState.Message row = row(source, ":part:" + segment.order, segment.order, segment.time, finalRow ? delivery : text);
            row.calls = segment.calls;
            if (finalRow) row.conclusion = conclusion(headline, finalSpeech);
            // Like desktop: the shared chat shows only each speech's main-chat
            // sentence, live too, so a report never streams into it in full.
            else if (segment.calls == null && longSpeech(text)) row.conclusion = conclusion("", text);
            out.add(row);
        }
        boolean hasParts = out.size() > first;
        boolean stopped = source.status.equals("interrupted") || source.status.equals("cancelled");
        boolean statusRow = run != null && hasParts && !source.historical && (source.status.equals("failed")
                || stopped && run.text.length() == 0 && !source.text.isEmpty());
        if (!replaceTail && (!delivery.isEmpty() || statusRow)) {
            long order = run == null ? source.order : run.settledOrder > 0 ? run.settledOrder : run.lastId;
            String time = run == null ? source.time : run.settledTime.isEmpty() ? run.lastTime : run.settledTime;
            ChatState.Message result = row(source, run == null ? "" : ":result", order, time, stopped ? source.text : delivery);
            if (!delivery.isEmpty()) result.conclusion = conclusion(headline, delivery);
            out.add(result);
        }
        if (out.size() == first) out.add(source);
        // Only the last row owns live/retry/failed state and the execution notice.
        for (int i = first; i < out.size() - 1; i++) out.get(i).historical = true;
    }

    private static ChatState.Message row(ChatState.Message source, String suffix, long order, String time, String text) {
        ChatState.Message row = new ChatState.Message(source.key + suffix, source.task, source.runId, false, text, source.employee, source.status, source.run)
                .member(true).at(time.isEmpty() ? source.time : time);
        row.historical = source.historical; row.failure = source.failure; row.startup = source.startup; row.order = order;
        return row;
    }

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
