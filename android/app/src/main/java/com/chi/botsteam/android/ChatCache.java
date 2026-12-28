package com.chi.botsteam.android;

import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * Transcripts of this sign-in, one per project and conversation, most recently opened last.
 * Changing projects keeps them. Evicting a view drops its text and replay cursor together.
 */
final class ChatCache {
    static final int MAX_CHATS = 12;
    static final long MAX_BYTES = 32L * 1024 * 1024;
    private final int maxChats;
    private final long maxBytes;
    private long streamedBytes;
    private final LinkedHashMap<String, ChatState> chats = new LinkedHashMap<>(16, .75f, true);

    ChatCache() { this(MAX_CHATS, MAX_BYTES); }
    ChatCache(int maxChats, long maxBytes) { this.maxChats = maxChats; this.maxBytes = maxBytes; }

    private static String key(String project, String conversation, String employee) { return project + "|" + conversation + "|" + employee; }

    /** The cached view or a new one. The opened view itself is never evicted, whatever its size. */
    ChatState open(String project, String conversation) { return open(project, conversation, ""); }
    /** employee names one Bot's direct chat where that is a view of its own; empty for the project-wide older one. */
    ChatState open(String project, String conversation, String employee) {
        String key = key(project, conversation, employee);
        ChatState chat = chats.get(key);
        if (chat == null) { chat = new ChatState(project, conversation, employee, common(project)); chats.put(key, chat); }
        trim(chat);
        return chat;
    }
    /** Approvals and questions are read per project, so its open views share one inbox. */
    private ChatState.ProjectData common(String project) {
        for (ChatState chat : chats.values()) if (chat.project.equals(project)) return chat.common;
        return new ChatState.ProjectData();
    }
    void remove(ChatState chat) { if (chat != null) chats.remove(key(chat.project, chat.conversation, chat.employee), chat); }
    /** Its history moved elsewhere: nothing cached for this project is valid any more. */
    void removeProject(String project) { chats.values().removeIf(chat -> chat.project.equals(project)); }
    void clear() { chats.clear(); }
    int size() { return chats.size(); }

    void releaseInactive(ChatState keep) { chats.values().removeIf(chat -> chat != keep); }

    void streamed(ChatState keep, StreamEvent event) {
        if (chats.size() < 2) return;
        streamedBytes += 256L + 2L * event.payload.length();
        if (streamedBytes >= Math.min(maxBytes, 256L << 10)) trim(keep);
    }

    void trim(ChatState keep) {
        streamedBytes = 0;
        if (chats.size() < 2) return;
        long total = 0;
        for (ChatState chat : chats.values()) total += chat.bytes();
        for (Iterator<Map.Entry<String, ChatState>> oldest = chats.entrySet().iterator(); oldest.hasNext() && (chats.size() > maxChats || total > maxBytes); ) {
            ChatState chat = oldest.next().getValue();
            if (chat == keep) continue;
            total -= chat.bytes(); oldest.remove();
        }
    }
}
