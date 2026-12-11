package com.chi.botsteam.android;

import java.util.List;

/**
 * Chronological chat rows for one Bot run: speech and tool groups only. Thinking stays out of the
 * chat and is shown, in the same event order, in execution details. Only member speech is shortened
 * in team chat; consecutive main/direct rows are joined again by {@link ChatState#stretches}.
 */
final class RunTranscript {
    private RunTranscript() {}
    static void add(List<ChatState.Message> out, ChatState.Message source, String headline, String summary) {
        ChatState.Run run = source.run;
        if (run != null && run.unconfirmed && run.segments.isEmpty() && !run.captured.isEmpty()) {
            out.add(row(source, ":captured", run.settledOrder, run.settledTime, run.captured));
            return;
        }
        ChatState.Segment tail = null;
        int visible = 0;
        if (run != null) for (ChatState.Segment segment : run.segments) if (segment.kind != ChatState.Kind.THOUGHT) { tail = segment; visible++; }
        if (!source.member && (run == null || visible == 0) && (run == null || !run.unconfirmed)) {
            if (run != null && run.settledOrder > 0) { source.order = run.settledOrder; source.time = run.settledTime; }
            out.add(source); return;
        }
        String delivery = "";
        if (!source.historical && run != null && run.unconfirmed) delivery = run.captured;
        else if (!source.historical && (source.status.equals("completed") || source.status.equals("failed"))) {
            if (run != null) delivery = run.reply;
            if (!source.member && delivery.isEmpty() && run.text.length() == 0) delivery = source.text;
            if (source.member && delivery.isEmpty()) {
                String saved = run != null && !run.summary.isEmpty() ? run.summary : summary;
                // Raw execution errors are not deliveries. Leave them to the existing safe diagnostics.
                if (source.status.equals("completed")) delivery = saved.isEmpty() ? headline : saved;
                else if (source.startup == null && MemberTranscript.escalated(saved) && (source.failure == null || source.failure == ProviderNotice.UNKNOWN_FAILURE)) delivery = saved;
            }
        }
        int first = out.size();
        String finalSpeech = delivery;
        boolean replaceTail = false;
        if (!delivery.isEmpty() && tail != null && tail.kind == ChatState.Kind.SPEECH && tail.messageIndex == run.messageIndex && !run.speechBreak) {
            String last = tail.text.toString(), joined = run.text.toString();
            // Some logs saved the concatenation; others saved only the last Pi message. Don't echo either.
            if (delivery.startsWith(joined)) {
                finalSpeech = delivery.substring(joined.length() - last.length()); replaceTail = true;
            } else if (run.reply.isEmpty() && delivery.endsWith("\n[bounded]")
                    // Older events can carry only the bounded summary; keep the matching full streamed tail.
                    && last.trim().startsWith(delivery.substring(0, delivery.length() - "\n[bounded]".length()))) {
                finalSpeech = delivery = last; replaceTail = true;
            } else replaceTail = !last.trim().isEmpty() && delivery.trim().startsWith(last.trim())
                    || !source.member && visible == 1; // An authoritative root reply can replace a partial preview.
        } else if (run != null && !delivery.isEmpty() && run.text.length() > 0 && delivery.startsWith(run.text.toString())) {
            // The terminal payload may repeat speech from before a tool or a steer.
            delivery = delivery.substring(run.text.length());
        }
        // Tool calls separated only by thinking (hidden in chat) fold into one activity row, e.g.
        // "Read 3 files, edited 1 file". Speech or a steer always starts a new row.
        ChatState.Message tools = null;
        if (run != null) for (ChatState.Segment segment : run.segments) {
            if (segment.steered) tools = null;
            if (segment.kind == ChatState.Kind.THOUGHT) continue; // Execution details only.
            String text = segment.kind == ChatState.Kind.SPEECH ? segment.text.toString() : "";
            if (segment.kind == ChatState.Kind.SPEECH && text.trim().isEmpty()) continue;
            if (segment.kind == ChatState.Kind.TOOLS && tools != null) { tools.calls.addAll(segment.calls); continue; }
            boolean finalRow = segment == tail && replaceTail;
            String speech = finalRow ? (source.member ? delivery : finalSpeech) : text;
            ChatState.Message row = row(source, ":part:" + segment.order, segment.order, segment.time, speech);
            row.calls = segment.calls == null ? null : new java.util.ArrayList<>(segment.calls);
            tools = segment.kind == ChatState.Kind.TOOLS ? row : null;
            if (finalRow && source.member) row.conclusion = MemberTranscript.conclusion(headline, finalSpeech);
            // Like desktop: the shared chat shows only each speech's main-chat
            // sentence, live too, so a report never streams into it in full.
            else if (source.member && segment.kind == ChatState.Kind.SPEECH && MemberTranscript.longSpeech(text)) row.conclusion = MemberTranscript.conclusion("", text);
            out.add(row);
        }
        boolean hasParts = out.size() > first;
        boolean stopped = source.status.equals("interrupted") || source.status.equals("cancelled");
        boolean statusRow = run != null && hasParts && !source.historical && (source.status.equals("failed")
                || stopped && !run.unconfirmed && run.text.length() == 0 && !source.text.isEmpty());
        if (!replaceTail && (!delivery.isEmpty() || statusRow)) {
            long order = run == null ? source.order : run.settledOrder > 0 ? run.settledOrder : run.lastId;
            String time = run == null ? source.time : run.settledTime.isEmpty() ? run.lastTime : run.settledTime;
            ChatState.Message result = row(source, run == null ? "" : ":result", order, time, stopped && !run.unconfirmed ? source.text : delivery);
            if (source.member && !delivery.isEmpty()) result.conclusion = MemberTranscript.conclusion(headline, delivery);
            out.add(result);
        }
        if (out.size() == first) out.add(source);
        // Only the last row owns live/retry/failed state and the execution notice.
        for (int i = first; i < out.size() - 1; i++) out.get(i).historical = true;
    }

    private static ChatState.Message row(ChatState.Message source, String suffix, long order, String time, String text) {
        ChatState.Message row = new ChatState.Message(source.key + suffix, source.task, source.runId, false, text, source.employee, source.status, source.run)
                .member(source.member).at(time);
        row.historical = source.historical; row.failure = source.failure; row.startup = source.startup; row.order = order;
        return row;
    }
}
