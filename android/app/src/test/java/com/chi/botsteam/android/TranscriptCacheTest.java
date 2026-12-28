package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONObject;
import org.junit.Before;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.GeneralSecurityException;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Random;
import java.util.Set;

import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;

public final class TranscriptCacheTest {
    @Rule public final TemporaryFolder folder = new TemporaryFolder();
    private final Map<String, String> values = new HashMap<>();
    private final Map<String, SecretKey> keys = new HashMap<>();
    private boolean keysStuck, settingsStuck;
    private Runnable onKey = () -> {};
    private long clock = 1_800_000_000_000L;
    private File directory;
    private TranscriptCache cache;
    private static final String ORIGIN = "https://a.example";

    @Before public void create() { directory = new File(folder.getRoot(), "transcripts"); cache = open(); }
    /** A new process over the same phone. */
    private TranscriptCache open() {
        return new TranscriptCache(directory, new TranscriptCache.Settings() {
            @Override public String get(String key) { return values.get(key); }
            @Override public boolean put(String key, String value) { if (settingsStuck) return false; values.put(key, value); return true; }
        }, new TranscriptCipher.Keys() {
            @Override public SecretKey key(String generation, boolean create) throws Exception {
                if (!keys.containsKey(generation) && create) { KeyGenerator generator = KeyGenerator.getInstance("AES"); generator.init(256); keys.put(generation, generator.generateKey()); }
                SecretKey key = keys.get(generation); onKey.run(); return key;
            }
            @Override public void clear() throws Exception { if (keysStuck) throw new IOException("keystore"); keys.clear(); }
        }, () -> clock);
    }
    private static ChatState chat(SyncFixture host) throws Exception { ChatState chat = SyncFixture.chat(); chat.sync.accept(SyncFixture.read(host.tail(100))); return chat; }
    private static SyncFixture host(int turns) throws Exception {
        SyncFixture host = new SyncFixture();
        for (int i = 0; i < turns; i++) { host.task("t" + i, "", "completed"); host.event("t" + i, "text_delta", "Hello "); host.event("t" + i, "text_delta", "secret-" + i); }
        return host;
    }
    private boolean save(SyncCheckpoint checkpoint) throws Exception { return cache.save(cache.ticket(), ORIGIN, checkpoint); }
    private SyncCheckpoint load() { return cache.load(ORIGIN, SyncFixture.SCOPE, SyncFixture.HOST); }
    private File[] files() { File[] files = directory.listFiles(); return files == null ? new File[0] : files; }
    private static SyncCheckpoint as(SyncCheckpoint from, String conversation) { SyncCheckpoint out = new SyncCheckpoint(ChatScope.of("p", conversation, ""), from.host, from.through, new TaskPage()); out.roots.addAll(from.roots); return out; }

    @Test public void aLaterStartShowsTheSameTextAndContinuesFromItsCursor() throws Exception {
        SyncFixture host = host(3); host.task("live", "", "running"); host.event("live", "text_delta", "Now"); ChatState before = chat(host);
        assertTrue(save(before.sync.checkpoint())); assertNull("nothing new to keep", before.sync.checkpoint());
        cache = open(); SyncCheckpoint kept = load(); assertNotNull(kept);
        ChatState after = SyncFixture.chat(); TaskReads.Result read = new TaskReads.Result(); read.restored = kept; after.sync.accept(read);
        assertEquals(SyncFixture.text(before), SyncFixture.text(after)); assertEquals(before.sync.through(), after.sync.through()); assertTrue(after.sync.started() && after.sync.restored() && after.replayed);
        assertNull("an unconfirmed copy is not kept again", after.sync.checkpoint()); assertEquals(java.util.Collections.singletonList("live"), after.sync.plan("").refresh);
        // Continue from C: the snapshot and the stream meet without a gap or a repeat.
        long id = host.event("live", "text_delta", "!"); after.sync.connect(); after.sync.offer(SyncFixture.open()); after.sync.offer(SyncFixture.frame(host.log.get(host.log.size() - 1))); after.sync.accept(SyncFixture.read(host.tail(1)));
        assertEquals(id, after.sync.through()); assertFalse(after.sync.restored()); assertEquals(SyncFixture.text(chat(host)), SyncFixture.text(after));
    }
    @Test public void nothingReadableReachesTheDisk() throws Exception {
        ChatState chat = chat(host(2)); assertTrue(save(chat.sync.checkpoint())); assertEquals(1, files().length);
        String raw = new String(Files.readAllBytes(files()[0].toPath()), StandardCharsets.ISO_8859_1); assertFalse(raw.contains("secret-1") || raw.contains("task_id") || raw.contains("ins"));
        assertTrue("name says nothing", files()[0].getName().matches("[0-9a-f]{64}\\.chat")); byte[] first = Files.readAllBytes(files()[0].toPath());
        chat.sync.accept(SyncFixture.read(host(2).tail(1).put("runtime_overlay", new JSONObject().put("epoch", "run2").put("revision", 1)))); assertTrue(save(chat.sync.checkpoint()));
        assertFalse("a fresh IV every time", Arrays.equals(Arrays.copyOfRange(first, 1, 13), Arrays.copyOfRange(Files.readAllBytes(files()[0].toPath()), 1, 13)));
    }
    @Test public void privateAndRuntimeDataAreLeftOut() throws Exception {
        SyncFixture host = host(0); host.task("t", "", "running").put("phase", "waiting_approval").put("plan_state", "awaiting_confirmation").put("input_handoff", new JSONObject().put("x", "HIDDEN"));
        host.event("t", "text_delta", "Text"); host.event("t", "permission_requested", "{\"id\":\"p\",\"command\":\"HIDDEN\"}"); host.event("t", "question_asked", "{\"question\":\"HIDDEN\"}"); host.event("t", "credential_requested", "{\"x\":\"HIDDEN\"}");
        host.event("t", "tool_execution_start", "{\"toolCallId\":\"a\",\"toolName\":\"bash\",\"args\":{\"command\":\"HIDDEN\"}}"); host.event("t", "tool_execution_end", "{\"toolCallId\":\"a\",\"toolName\":\"bash\",\"summary\":\"HIDDEN\",\"exitCode\":0}");
        host.event("t", "thinking_delta", "HIDDEN"); host.event("t", "thinking_summary", "{\"first_event_id\":1,\"last_event_id\":2,\"chars_utf16\":6,\"available\":true}"); host.event("t", "some_future_event", "{\"x\":\"HIDDEN\"}");
        ChatState chat = chat(host); SyncCheckpoint kept = SyncCheckpoint.decode(chat.sync.checkpoint().encode(1 << 20), SyncFixture.SCOPE, SyncFixture.HOST);
        StringBuilder all = new StringBuilder(kept.roots.get(0).tasks.toString()); for (StreamEvent event : kept.roots.get(0).events) all.append(event.type).append(event.payload);
        assertFalse(all.toString(), all.toString().contains("HIDDEN") || all.toString().contains("waiting_approval") || all.toString().contains("awaiting_confirmation")); assertTrue(all.toString().contains("Text") && all.toString().contains("chars_utf16") && all.toString().contains("exitCode"));
    }
    @Test public void everyPartOfTheIdentityMustMatch() throws Exception {
        assertTrue(save(chat(host(1)).sync.checkpoint()));
        assertNull(cache.load("https://b.example", SyncFixture.SCOPE, SyncFixture.HOST)); assertNull(cache.load(ORIGIN, ChatScope.of("p", "d", ""), SyncFixture.HOST)); assertNull(cache.load(ORIGIN, ChatScope.of("p", "", "c"), SyncFixture.HOST));
        assertNull(cache.load(ORIGIN, SyncFixture.SCOPE, new MobileSyncProtocol.Host("other", "e1"))); assertEquals("a different chat is not this one's fault", 1, files().length); assertNotNull(load());
        assertNull("history changed on the same computer", cache.load(ORIGIN, SyncFixture.SCOPE, new MobileSyncProtocol.Host("ins", "e2"))); assertEquals("and that copy is gone", 0, files().length);
    }
    @Test public void tamperedCopiesAreDeleted() throws Exception {
        for (int at : new int[]{0, 5, 40, -1}) {
            assertTrue(save(chat(host(1)).sync.checkpoint())); byte[] bytes = Files.readAllBytes(files()[0].toPath()); bytes[at < 0 ? bytes.length - 1 : at] ^= 1; Files.write(files()[0].toPath(), bytes);
            assertNull(load()); assertEquals(0, files().length);
        }
        assertTrue(save(chat(host(1)).sync.checkpoint())); Files.write(files()[0].toPath(), new byte[5]); assertNull(load());
        assertTrue(save(chat(host(1)).sync.checkpoint())); keys.clear(); assertNull("key gone", load()); assertEquals(0, files().length);
    }
    @Test public void theCipherBindsTheIdentity() throws Exception {
        KeyGenerator generator = KeyGenerator.getInstance("AES"); generator.init(256); SecretKey key = generator.generateKey(), other = generator.generateKey(); byte[] plain = "text".getBytes(StandardCharsets.UTF_8), aad = {1, 2};
        byte[] sealed = TranscriptCipher.seal(key, aad, plain); assertEquals(plain.length + TranscriptCipher.OVERHEAD, sealed.length); assertArrayEquals(plain, TranscriptCipher.open(key, aad, sealed));
        assertThrows(GeneralSecurityException.class, () -> TranscriptCipher.open(key, new byte[]{1, 3}, sealed)); assertThrows(GeneralSecurityException.class, () -> TranscriptCipher.open(other, aad, sealed)); assertThrows(GeneralSecurityException.class, () -> TranscriptCipher.open(key, aad, new byte[10]));
    }
    @Test public void aLateWriteCannotReplaceANewerCopyOrReturnAfterClearing() throws Exception {
        SyncFixture host = host(1); ChatState chat = chat(host); long early = cache.ticket(); SyncCheckpoint old = chat.sync.checkpoint();
        host.event("t0", "text_delta", " more"); chat.sync.accept(SyncFixture.read(host.tail(1))); assertTrue(save(chat.sync.checkpoint())); long newest = load().through;
        assertFalse(cache.save(early, ORIGIN, old)); assertEquals(newest, load().through);
        long pending = cache.ticket(); cache.destroy(); assertFalse(cache.save(pending, ORIGIN, old)); assertEquals(0, files().length); assertTrue(keys.isEmpty());
        // Cleared between fetching the key and committing the file.
        long racing = cache.ticket(); onKey = () -> { onKey = () -> {}; try { cache.destroy(); } catch (Exception error) { throw new IllegalStateException(error); } };
        assertFalse(cache.save(racing, ORIGIN, old)); assertEquals(0, files().length); assertNull(load());
    }
    @Test public void aChangedHistoryRevokesAtOnce() throws Exception {
        SyncCheckpoint copy = chat(host(1)).sync.checkpoint(); assertTrue(save(copy)); long pending = cache.ticket(); cache.discard();
        assertNull("not even before the files are deleted", load()); assertFalse(cache.save(pending, ORIGIN, copy)); assertTrue("a new copy may follow", save(copy)); assertNotNull(load());
    }
    @Test public void turningItOffRemovesEverythingAndWritesNothing() throws Exception {
        assertTrue("on unless turned off", cache.enabled()); SyncCheckpoint copy = chat(host(1)).sync.checkpoint(); assertTrue(save(copy)); String generation = values.get("generation");
        cache.setEnabled(false); assertEquals(0, files().length); assertTrue(keys.isEmpty()); assertFalse(save(copy)); assertNull(load()); assertEquals(0, files().length); assertTrue(keys.isEmpty()); assertFalse(open().enabled());
        cache.setEnabled(true); assertNull(load()); assertTrue(save(copy)); assertNotEquals("a new generation", generation, values.get("generation"));
    }
    @Test public void clearingTriesEveryPartAndReportsAnyFailure() throws Exception {
        SyncCheckpoint copy = chat(host(1)).sync.checkpoint(); assertTrue(save(copy)); boolean[] other = {false};
        keysStuck = true; assertThrows(IOException.class, () -> cache.destroyWith(() -> other[0] = true)); assertTrue(other[0]); assertEquals("files still go", 0, files().length); assertNull(load());
        keysStuck = false; assertTrue(save(copy)); assertThrows(IllegalStateException.class, () -> cache.destroyWith(() -> { throw new IllegalStateException("credentials"); })); assertEquals("cache cleared although the credentials failed", 0, files().length); assertTrue(keys.isEmpty());
        settingsStuck = true; assertThrows(IOException.class, () -> cache.destroy()); cache.forget(); settingsStuck = false; assertTrue(cache.destroyWith(() -> true));
    }
    @Test public void countAgeAndSizeAreBounded() throws Exception {
        SyncCheckpoint copy = chat(host(1)).sync.checkpoint();
        for (int i = 0; i < 14; i++) { clock += 1000; assertTrue(save(as(copy, "c" + i))); }
        assertEquals(TranscriptCache.MAX_CHATS, files().length); assertNull(cache.load(ORIGIN, ChatScope.of("p", "c1", ""), SyncFixture.HOST)); clock += 1000; assertNotNull("opening renews it", cache.load(ORIGIN, ChatScope.of("p", "c2", ""), SyncFixture.HOST));
        clock += 1000; assertTrue(save(as(copy, "c14"))); assertNotNull(cache.load(ORIGIN, ChatScope.of("p", "c2", ""), SyncFixture.HOST)); assertNull(cache.load(ORIGIN, ChatScope.of("p", "c3", ""), SyncFixture.HOST));
        for (File file : files()) assertTrue(file.length() < TranscriptCache.MAX_FILE);
        clock += TranscriptCache.MAX_AGE_MS; assertNull(cache.load(ORIGIN, ChatScope.of("p", "c2", ""), SyncFixture.HOST)); assertEquals(0, files().length);
        for (int i = 0; i < 9; i++) { File big = new File(directory, String.format("%064d.chat", i)); try (java.io.RandomAccessFile out = new java.io.RandomAccessFile(big, "rw")) { out.setLength(TranscriptCache.MAX_FILE); } big.setLastModified(clock - i * 1000L); }
        assertTrue(save(copy)); long total = 0; for (File file : files()) total += file.length(); assertTrue(total <= TranscriptCache.MAX_TOTAL); assertNotNull(load());
    }
    private static String noise(Random random, int length) { StringBuilder out = new StringBuilder(length); for (int i = 0; i < length; i++) out.append((char) (0x4e00 + random.nextInt(20_000))); return out.toString(); }
    @Test public void tooMuchHistoryLosesItsOldestFinishedTurnsWhole() throws Exception {
        Random random = new Random(3); SyncFixture host = new SyncFixture(); host.task("old-running", "", "running"); host.event("old-running", "text_delta", "Keep");
        for (int i = 0; i < 12; i++) { host.task("t" + i, "", "completed"); host.event("t" + i, "text_delta", noise(random, 20_000)); }
        ChatState chat = chat(host); SyncCheckpoint whole = chat.sync.checkpoint(); byte[] packed = whole.encode(300_000); assertTrue(packed.length <= 300_000);
        SyncCheckpoint kept = SyncCheckpoint.decode(packed, SyncFixture.SCOPE, SyncFixture.HOST); Set<String> ids = new HashSet<>(); for (SyncCheckpoint.Root root : kept.roots) ids.add(root.id);
        assertTrue(ids.size() > 2 && ids.size() < 13); assertTrue("unfinished and latest stay", ids.contains("old-running") && ids.contains("t11")); assertFalse(ids.contains("t0")); assertEquals(whole.through, kept.through);
        for (SyncCheckpoint.Root root : kept.roots) if (!root.id.equals("old-running")) assertEquals("never cut", 20_000, root.events.get(0).payload.length());
        ChatState after = SyncFixture.chat(); TaskReads.Result read = new TaskReads.Result(); read.restored = kept; after.sync.accept(read); assertNotNull("the missing stretch can be loaded", after.window.gapBefore(kept.roots.get(1).id));
        assertNull("not even the turns that must stay fit", whole.encode(10_000));
    }
    @Test public void anUnusableRootIsNotACheckpoint() throws Exception {
        byte[] packed = chat(host(1)).sync.checkpoint().encode(1 << 20);
        assertNull(SyncCheckpoint.decode(packed, ChatScope.of("p", "d", ""), SyncFixture.HOST)); assertNull(SyncCheckpoint.decode(packed, SyncFixture.SCOPE, new MobileSyncProtocol.Host("ins", "e2")));
    }
    @Test public void aDeletedChatTakesOnlyItsOwnCopyAlong() throws Exception {
        SyncCheckpoint copy = chat(host(1)).sync.checkpoint(); ChatScope other = ChatScope.of("p", "other", ""); assertTrue(save(copy)); assertTrue(save(as(copy, "other")));
        long pending = cache.ticket(); cache.remove(cache.ticket(), ORIGIN, SyncFixture.SCOPE, SyncFixture.HOST);
        assertNull(load()); assertNotNull(cache.load(ORIGIN, other, SyncFixture.HOST)); assertEquals(1, files().length); assertFalse("a write under way does not bring it back", cache.save(pending, ORIGIN, copy)); assertNull(load());
        assertTrue("others go on", cache.save(cache.ticket(), ORIGIN, as(copy, "other")));
    }
}
