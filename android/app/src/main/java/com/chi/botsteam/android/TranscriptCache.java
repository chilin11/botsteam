package com.chi.botsteam.android;

import android.content.Context;
import android.content.SharedPreferences;

import java.io.ByteArrayOutputStream;
import java.io.DataOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.StandardCopyOption;
import java.security.MessageDigest;
import java.util.Arrays;
import java.util.Comparator;
import java.util.HashMap;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.LongSupplier;

import javax.crypto.SecretKey;

/**
 * Encrypted copies of recent chats in this app's no-backup directory. A copy is bound to one
 * computer, one history, one chat and one local connection: signing in as someone else, pairing
 * again, turning the setting off or clearing the connection makes a new generation, and nothing
 * written for an older one can come back.
 */
final class TranscriptCache {
    static final int MAX_FILE = 4 << 20, MAX_CHATS = 12;
    static final long MAX_TOTAL = 32L << 20, MAX_AGE_MS = 7L * 24 * 60 * 60 * 1000;
    private static final String ENABLED = "enabled", GENERATION = "generation", SUFFIX = ".chat", DOMAIN = "BotsTeam.transcript";

    /** Small durable values; put reports whether it reached the disk. */
    interface Settings { String get(String key); boolean put(String key, String value); }

    private final Object gate = new Object();
    private final File directory;
    private final Settings settings;
    private final TranscriptCipher.Keys keys;
    private final LongSupplier clock;
    /** Order in which copies were taken; everything up to floor was revoked. Never waits for the disk. */
    private final AtomicLong taken = new AtomicLong();
    private volatile long floor;
    private volatile boolean doomed;
    /** Per chat the newest copy on disk. Guarded by gate. */
    private final Map<String, Long> written = new HashMap<>();

    TranscriptCache(File directory, Settings settings, TranscriptCipher.Keys keys, LongSupplier clock) {
        this.directory = directory; this.settings = settings; this.keys = keys; this.clock = clock;
    }

    // ---------------------------------------------------------------- Setting and connection

    boolean enabled() { return !"false".equals(settings.get(ENABLED)); }
    /** Off removes every copy and key at once; on starts empty. */
    void setEnabled(boolean on) throws Exception {
        synchronized (gate) {
            if (!settings.put(ENABLED, String.valueOf(on))) throw new IOException("The setting could not be saved.");
            if (!on) destroy();
        }
    }
    private String generation() throws IOException {
        String value = settings.get(GENERATION);
        if (value == null || value.isEmpty()) {
            value = UUID.randomUUID().toString().replace("-", "");
            if (!settings.put(GENERATION, value)) throw new IOException("The cache generation could not be saved.");
        }
        return value;
    }
    /** Removes keys and files, trying each whatever happened to the others; fails when any is left. */
    void destroy() throws Exception {
        revoke();
        synchronized (gate) {
            written.clear(); Exception failure = null;
            if (!settings.put(GENERATION, "")) failure = new IOException("The cache generation could not be cleared.");
            try { keys.clear(); } catch (Exception error) { failure = error; }
            if (!deleteFiles()) failure = new IOException("A cached chat could not be deleted.");
            if (failure != null) throw failure;
        }
    }
    /** Runs another removal and this one; neither is skipped because the other failed. */
    boolean destroyWith(Callable<?> other) throws Exception { try { other.call(); } finally { destroy(); } return true; }

    /** For another sign-in or a revoked one, where nobody can be asked to retry. */
    void forget() { try { destroy(); } catch (Exception leftover) { /* a file without its key or generation is unreadable and expires */ } }
    /** Copies taken before this moment are never written, however far their write has come. */
    void revoke() { floor = taken.incrementAndGet(); }
    /** The history these copies continue is gone. Takes effect at once; the files go when the disk is next used. */
    void discard() { revoke(); doomed = true; run(() -> { synchronized (gate) { sweep(); } }); }
    /** One chat is gone from the computer: its copy goes, with every write of it still under way. Other chats keep theirs. */
    void drop(String origin, ChatScope scope, MobileSyncProtocol.Host host) { long ticket = ticket(); run(() -> remove(ticket, origin, scope, host)); }
    void remove(long ticket, String origin, ChatScope scope, MobileSyncProtocol.Host host) {
        synchronized (gate) {
            String generation = settings.get(GENERATION); if (generation == null || generation.isEmpty()) return;
            String name; try { name = name(identity(origin, generation, scope, host)); } catch (Exception impossible) { throw new IllegalStateException(impossible); }
            written.merge(name, ticket, Math::max); new File(directory, name).delete();
        }
    }
    private void sweep() { if (doomed) { doomed = false; written.clear(); deleteFiles(); } }
    private boolean deleteFiles() {
        boolean gone = true; File[] files = directory.listFiles();
        if (files != null) for (File file : files) gone &= file.delete() || !file.exists();
        return gone;
    }

    // ---------------------------------------------------------------- Copies

    /** Length-prefixed, so no two different sets of parts read the same. */
    private static byte[] join(String... parts) {
        try {
            ByteArrayOutputStream bytes = new ByteArrayOutputStream(); DataOutputStream out = new DataOutputStream(bytes);
            for (String part : parts) { byte[] text = part.getBytes(StandardCharsets.UTF_8); out.writeInt(text.length); out.write(text); }
            return bytes.toByteArray();
        } catch (IOException impossible) { throw new IllegalStateException(impossible); }
    }
    private static byte[] identity(String origin, String generation, ChatScope scope, MobileSyncProtocol.Host host) {
        return join(DOMAIN, String.valueOf(SyncCheckpoint.SCHEMA), String.valueOf(MobileSyncProtocol.VERSION), origin, host.instance, generation, scope.project, scope.channel, scope.conversation, scope.employee);
    }
    private static byte[] bound(byte[] identity, MobileSyncProtocol.Host host) {
        byte[] epoch = join(host.epoch), out = Arrays.copyOf(identity, identity.length + epoch.length);
        System.arraycopy(epoch, 0, out, identity.length, epoch.length); return out;
    }
    private static String name(byte[] identity) throws Exception {
        StringBuilder out = new StringBuilder();
        for (byte value : MessageDigest.getInstance("SHA-256").digest(identity)) out.append(String.format("%02x", value & 255));
        return out.append(SUFFIX).toString();
    }

    /** The place of a copy in time; taken together with the copy itself. */
    long ticket() { return taken.incrementAndGet(); }
    private boolean current(long ticket) { return enabled() && ticket > floor; }

    /** False when it was too large or no longer wanted; a previous copy then stays, with its own older cursor. */
    boolean save(long ticket, String origin, SyncCheckpoint checkpoint) throws Exception {
        String generation; SecretKey key;
        synchronized (gate) { if (!current(ticket)) return false; generation = generation(); key = keys.key(generation, true); }
        byte[] identity = identity(origin, generation, checkpoint.scope, checkpoint.host); String name = name(identity);
        byte[] plain = checkpoint.encode(MAX_FILE - TranscriptCipher.OVERHEAD);
        if (plain == null) return false;
        byte[] sealed;
        try { sealed = TranscriptCipher.seal(key, bound(identity, checkpoint.host), plain); } finally { Arrays.fill(plain, (byte) 0); }
        synchronized (gate) {
            sweep(); Long newest = written.get(name);
            if (!current(ticket) || !generation.equals(settings.get(GENERATION)) || newest != null && newest > ticket) return false;
            if (!directory.isDirectory() && !directory.mkdirs()) throw new IOException("The cache directory is unavailable.");
            File target = new File(directory, name), part = new File(directory, name + ".part");
            try {
                try (FileOutputStream out = new FileOutputStream(part)) { out.write(sealed); out.getFD().sync(); }
                Files.move(part.toPath(), target.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING);
            } finally { if (part.exists() && !part.delete()) part.deleteOnExit(); }
            target.setLastModified(clock.getAsLong()); written.put(name, ticket);
            trim(target); return true;
        }
    }
    /** The verified copy, or null. Whatever cannot be verified for this computer's current history is deleted. */
    SyncCheckpoint load(String origin, ChatScope scope, MobileSyncProtocol.Host host) {
        try {
            byte[] identity, sealed; SecretKey key; File file; String generation; long since = floor;
            synchronized (gate) {
                if (!enabled()) return null;
                sweep(); trim(null);
                generation = settings.get(GENERATION); if (generation == null || generation.isEmpty()) return null;
                identity = identity(origin, generation, scope, host); file = new File(directory, name(identity));
                if (!file.isFile()) return null;
                key = keys.key(generation, false); sealed = key == null || file.length() > MAX_FILE ? null : Files.readAllBytes(file.toPath());
            }
            SyncCheckpoint out = null;
            if (sealed != null) try {
                byte[] plain = TranscriptCipher.open(key, bound(identity, host), sealed);
                try { out = SyncCheckpoint.decode(plain, scope, host); } finally { Arrays.fill(plain, (byte) 0); }
            } catch (Exception | OutOfMemoryError unusable) { out = null; }
            synchronized (gate) {
                if (out == null) file.delete();
                else if (since != floor || !enabled() || !generation.equals(settings.get(GENERATION))) return null; // cleared while it was being read
                else file.setLastModified(clock.getAsLong());
            }
            return out;
        } catch (Exception unavailable) { return null; }
    }
    /** Seven days unopened, then the least recently opened beyond the count and size limits. */
    private void trim(File keep) {
        File[] files = directory.listFiles(); if (files == null) return;
        long now = clock.getAsLong(), total = 0; int count = 0;
        Arrays.sort(files, Comparator.comparingLong(File::lastModified).reversed());
        for (File file : files) {
            boolean stay = file.equals(keep) || file.getName().endsWith(SUFFIX) && now - file.lastModified() < MAX_AGE_MS && count < MAX_CHATS && total + file.length() <= MAX_TOTAL;
            if (stay) { count++; total += file.length(); } else file.delete();
        }
    }

    // ---------------------------------------------------------------- This app's instance

    /** One writer for the process: a last copy still finishes after its Activity left the screen. */
    private static final ExecutorService EXECUTOR = Executors.newSingleThreadExecutor(work -> { Thread thread = new Thread(work, "BotsTeam-transcripts"); thread.setPriority(Thread.MIN_PRIORITY); return thread; });
    private static TranscriptCache instance;
    private volatile long costMillis;

    static synchronized TranscriptCache get(Context context) {
        if (instance == null) {
            Context app = context.getApplicationContext(); SharedPreferences values = app.getSharedPreferences("transcript_cache", Context.MODE_PRIVATE);
            instance = new TranscriptCache(new File(app.getNoBackupFilesDir(), "transcripts"), new Settings() {
                @Override public String get(String key) { return values.getString(key, null); }
                @Override public boolean put(String key, String value) { return values.edit().putString(key, value).commit(); }
            }, new TranscriptCipher.DeviceKeys(), System::currentTimeMillis);
        }
        return instance;
    }
    static void run(Runnable work) { EXECUTOR.execute(work); }
    /** Between two copies while text streams in: two seconds, or longer where writing one is slow. */
    long delay() { return Math.max(2_000, Math.min(60_000, 10 * costMillis)); }
    /** Best effort in the background: without a copy the next start reads the computer as before. */
    void keep(String origin, SyncCheckpoint checkpoint) {
        if (checkpoint == null) return;
        long ticket = ticket();
        run(() -> {
            long start = System.nanoTime();
            try { save(ticket, origin, checkpoint); } catch (Exception | OutOfMemoryError unavailable) { /* see above */ }
            costMillis = (System.nanoTime() - start) / 1_000_000;
        });
    }
}
