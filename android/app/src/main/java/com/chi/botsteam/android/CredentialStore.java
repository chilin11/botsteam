package com.chi.botsteam.android;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;

import org.json.JSONObject;

import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.Arrays;
import java.util.function.BooleanSupplier;

import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/** The only persisted connection data is an authenticated AES-GCM ciphertext. */
final class CredentialStore {
    private final SharedPreferences preferences;
    private final String alias;
    private static final byte[] AAD = "BotsTeam.connection.v1".getBytes(StandardCharsets.UTF_8);

    static final class Connection {
        final String origin;
        final String token;
        Connection(String origin, String token) {
            this.origin = origin;
            this.token = token;
        }
    }

    CredentialStore(Context context) {
        this(context, "encrypted_connection", "com.chi.botsteam.android.connection.v1");
    }

    CredentialStore(Context context, String preferenceName, String alias) {
        preferences = context.getSharedPreferences(preferenceName, Context.MODE_PRIVATE);
        this.alias = alias;
    }

    synchronized void save(String origin, String token) throws Exception {
        saveIfCurrent(origin, token, this, () -> true);
    }

    synchronized boolean saveIfCurrent(String origin, String token, Object gate, BooleanSupplier current) throws Exception {
        if (!current.getAsBoolean()) return false;
        byte[] plaintext = new JSONObject().put("origin", origin).put("token", token)
                .toString().getBytes(StandardCharsets.UTF_8);
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key(true));
            cipher.updateAAD(AAD);
            byte[] encrypted = cipher.doFinal(plaintext);
            byte[] iv = cipher.getIV();
            if (iv.length != 12) throw new IllegalStateException("Unexpected GCM nonce length");
            byte[] payload = ByteBuffer.allocate(iv.length + encrypted.length).put(iv).put(encrypted).array();
            // Encryption can finish after clear/destroy. Only the short commit is lifecycle-atomic.
            synchronized (gate) {
                if (!current.getAsBoolean()) return false;
                if (!preferences.edit().putString("payload", "1:" + Base64.encodeToString(payload, Base64.NO_WRAP))
                        .commit()) throw new IllegalStateException("Cannot persist encrypted connection");
            }
            return true;
        } finally {
            Arrays.fill(plaintext, (byte) 0);
        }
    }

    synchronized Connection load() throws Exception {
        String stored = preferences.getString("payload", null);
        if (stored == null) return null;
        if (!stored.startsWith("1:") || stored.length() > 100_000) {
            throw new IllegalStateException("Invalid encrypted connection");
        }
        byte[] payload = Base64.decode(stored.substring(2), Base64.NO_WRAP);
        if (payload.length < 29) throw new IllegalStateException("Invalid encrypted connection");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key(false), new GCMParameterSpec(128, payload, 0, 12));
        cipher.updateAAD(AAD);
        byte[] plaintext = cipher.doFinal(payload, 12, payload.length - 12);
        try {
            JSONObject json = new JSONObject(new String(plaintext, StandardCharsets.UTF_8));
            String origin = SecurityRules.origin(json.getString("origin"));
            String token = json.getString("token");
            if (token.isEmpty() || token.length() > SecurityRules.MAX_TOKEN_LENGTH) {
                throw new IllegalStateException("Invalid saved token");
            }
            return new Connection(origin, token);
        } finally {
            Arrays.fill(plaintext, (byte) 0);
        }
    }

    /** Whether these are the saved credentials: signing in with them again is the same connection. */
    synchronized boolean holds(String origin, String token) {
        try { Connection saved = load(); return saved != null && saved.origin.equals(SecurityRules.origin(origin)) && saved.token.equals(token); }
        catch (Exception unreadable) { return false; }
    }

    synchronized void clear() throws Exception {
        boolean removed = preferences.edit().clear().commit();
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        store.deleteEntry(alias);
        if (!removed) throw new IllegalStateException("Cannot remove encrypted connection");
    }

    private SecretKey key(boolean create) throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        if (store.containsAlias(alias)) return (SecretKey) store.getKey(alias, null);
        if (!create) throw new IllegalStateException("Connection key is unavailable");
        KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(alias,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setRandomizedEncryptionRequired(true)
                .build());
        return generator.generateKey();
    }
}
