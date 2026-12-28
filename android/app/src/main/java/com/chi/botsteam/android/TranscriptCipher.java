package com.chi.botsteam.android;

import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;

import java.nio.ByteBuffer;
import java.security.GeneralSecurityException;
import java.security.KeyStore;
import java.util.Collections;

import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/** AES-256-GCM for cached transcripts: {version, 12-byte IV, ciphertext + 128-bit tag}. Never a plaintext fallback. */
final class TranscriptCipher {
    static final int OVERHEAD = 1 + 12 + 16;
    private static final byte VERSION = 1;
    private TranscriptCipher() {}

    /** One key per local connection generation, apart from the saved connection's own key. */
    interface Keys {
        /** Null when it does not exist and create is false. */
        SecretKey key(String generation, boolean create) throws Exception;
        /** Every generation's key. */
        void clear() throws Exception;
    }

    static byte[] seal(SecretKey key, byte[] identity, byte[] plain) throws GeneralSecurityException {
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, key); // the provider draws a fresh random IV
        byte[] iv = cipher.getIV();
        if (iv == null || iv.length != 12) throw new GeneralSecurityException("Unexpected GCM nonce length");
        cipher.updateAAD(identity);
        byte[] body = cipher.doFinal(plain);
        return ByteBuffer.allocate(1 + iv.length + body.length).put(VERSION).put(iv).put(body).array();
    }
    /** Fails unless key, chat, history and every byte are the ones it was sealed with. */
    static byte[] open(SecretKey key, byte[] identity, byte[] sealed) throws GeneralSecurityException {
        if (sealed.length < OVERHEAD || sealed[0] != VERSION) throw new GeneralSecurityException("Unknown transcript format");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(128, sealed, 1, 12));
        cipher.updateAAD(identity);
        return cipher.doFinal(sealed, 13, sealed.length - 13);
    }

    static final class DeviceKeys implements Keys {
        static final String ALIAS = "com.chi.botsteam.android.transcript.v1.";
        private static KeyStore store() throws Exception { KeyStore store = KeyStore.getInstance("AndroidKeyStore"); store.load(null); return store; }
        @Override public SecretKey key(String generation, boolean create) throws Exception {
            KeyStore store = store(); String alias = ALIAS + generation;
            if (store.containsAlias(alias)) return (SecretKey) store.getKey(alias, null);
            if (!create) return null;
            KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
            generator.init(new KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT).setKeySize(256)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).setRandomizedEncryptionRequired(true).build());
            return generator.generateKey();
        }
        @Override public void clear() throws Exception {
            KeyStore store = store();
            for (String alias : Collections.list(store.aliases())) if (alias.startsWith(ALIAS)) store.deleteEntry(alias);
        }
    }
}
