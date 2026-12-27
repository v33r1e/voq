package org.nostr.golded.security

import android.app.KeyguardManager
import android.content.Context
import android.content.SharedPreferences
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.Log
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import java.io.File
import java.io.RandomAccessFile
import java.security.KeyStore
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Manages hardware-backed encryption keys in AndroidKeyStore.
 * - `VaultKey_NoAuth` wraps the default device DB key (no biometric prompt required) and migrates/zeroizes legacy `db.key` files.
 * - `VaultKey_Bio_<profile>` wraps per-profile DEKs requiring `BIOMETRIC_STRONG | DEVICE_CREDENTIAL` authentication.
 * Never writes plaintext `db.key` files to disk.
 */
object BiometricKeyManager {
    private const val TAG = "BiometricKeyManager"
    private const val KEYSTORE_PROVIDER = "AndroidKeyStore"
    private const val VAULT_ALIAS = "NostrGoldED_VaultKey_NoAuth"
    private const val LEGACY_VAULT_ALIAS = "NostrGoldED_MasterDBKey_v1"
    private const val BIO_ALIAS_PREFIX = "NostrGoldED_VaultKey_Bio_"
    private const val PREFS_NAME = "nostr_golded_secure_vault"
    private const val PREF_ENCRYPTED_DB_KEY = "encrypted_db_key_b64"
    private const val PREF_IV = "encrypted_db_key_iv_b64"
    private const val PREF_LEGACY_PLAIN_KEY = "db_master_key_hex"
    private const val PREF_BIO_DEK_PREFIX = "bio_dek_b64_"
    private const val PREF_BIO_IV_PREFIX = "bio_dek_iv_b64_"
    private const val PREF_BIO_ALIAS_PREFIX = "bio_dek_alias_"
    private const val GCM_TAG_LENGTH = 128

    @Volatile
    private var cachedMasterKeyHex: String? = null

    /**
     * Returns the 32-byte (64-hex-char) device master key in memory, migrating and zeroizing any
     * legacy plaintext `db.key` files on first run. Never writes plaintext `db.key` to disk.
     */
    @Synchronized
    fun getOrGenerateDatabaseKey(context: Context): String {
        cachedMasterKeyHex?.let { if (it.length >= 32) return it }

        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        var rawKeyBytes = decryptMasterKeyFromVault(prefs)

        if (rawKeyBytes == null) {
            rawKeyBytes = findExistingLegacyKey(context, prefs)
            if (rawKeyBytes != null) {
                Log.i(TAG, "Migrating legacy database key into AndroidKeyStore vault.")
                encryptAndStoreMasterKey(prefs, rawKeyBytes)
            }
        }

        if (rawKeyBytes == null) {
            Log.i(TAG, "Generating new 256-bit database key in AndroidKeyStore vault.")
            rawKeyBytes = ByteArray(32)
            SecureRandom().nextBytes(rawKeyBytes)
            encryptAndStoreMasterKey(prefs, rawKeyBytes)
        }

        zeroizeLegacyDiskKeys(context, prefs)

        val keyHex = bytesToHex(rawKeyBytes)
        rawKeyBytes.fill(0)
        cachedMasterKeyHex = keyHex
        return keyHex
    }

    /**
     * Checks whether the device supports strong biometric or device credential (PIN/pattern/password) auth.
     */
    fun canAuthenticateBiometricOrCredential(context: Context): Boolean {
        val bm = BiometricManager.from(context)
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            val res = bm.canAuthenticate(
                BiometricManager.Authenticators.BIOMETRIC_STRONG or
                    BiometricManager.Authenticators.DEVICE_CREDENTIAL
            )
            res == BiometricManager.BIOMETRIC_SUCCESS
        } else {
            val km = context.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
            val bioOk = bm.canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_WEAK) == BiometricManager.BIOMETRIC_SUCCESS
            bioOk || (km?.isDeviceSecure == true)
        }
    }

    fun hasBiometricWrappedProfileDEK(context: Context, profileKey: String): Boolean {
        val san = sanitizeKey(profileKey)
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        val enc = prefs.getString(PREF_BIO_DEK_PREFIX + san, "") ?: ""
        val iv = prefs.getString(PREF_BIO_IV_PREFIX + san, "") ?: ""
        return enc.isNotBlank() && iv.isNotBlank()
    }

    fun clearProfileBiometricDEK(context: Context, profileKey: String) {
        val san = sanitizeKey(profileKey)
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        val storedAlias = prefs.getString(PREF_BIO_ALIAS_PREFIX + san, "") ?: ""
        prefs.edit()
            .remove(PREF_BIO_DEK_PREFIX + san)
            .remove(PREF_BIO_IV_PREFIX + san)
            .remove(PREF_BIO_ALIAS_PREFIX + san)
            .apply()
        try {
            val ks = KeyStore.getInstance(KEYSTORE_PROVIDER)
            ks.load(null)
            listOf(storedAlias, BIO_ALIAS_PREFIX + san).filter { it.isNotBlank() }.forEach { alias ->
                if (ks.containsAlias(alias)) {
                    ks.deleteEntry(alias)
                }
            }
        } catch (t: Throwable) {
            Log.w(TAG, "Failed to delete KeyStore alias for $san: ${t.message}")
        }
    }

    /**
     * Wraps a profile's 64-char hex DEK under a biometric/device-credential-bound AndroidKeyStore key.
     * Uses a fresh timestamped alias so cancelling BiometricPrompt never clobbers an existing key.
     */
    fun wrapProfileDEKWithBiometric(
        activity: FragmentActivity,
        profileKey: String,
        dekHex: String,
        title: String,
        subtitle: String,
        onSuccess: () -> Unit,
        onError: (String, Boolean) -> Unit
    ) {
        if (!canAuthenticateBiometricOrCredential(activity)) {
            onError("Device lock screen (PIN/biometric) is not configured on this device", false)
            return
        }
        val san = sanitizeKey(profileKey)
        val newAlias = "${BIO_ALIAS_PREFIX}${san}_${System.currentTimeMillis()}"
        val dekBytes = hexToBytes(dekHex)
        try {
            val secretKey = createOrGetBiometricVaultKey(newAlias, forceRecreate = true)
            val preAuthedCipher: Cipher? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                Cipher.getInstance("AES/GCM/NoPadding").apply {
                    init(Cipher.ENCRYPT_MODE, secretKey)
                }
            } else {
                null
            }
            val promptInfo = buildPromptInfo(title, subtitle)
            val executor = ContextCompat.getMainExecutor(activity)
            val prompt = BiometricPrompt(activity, executor, object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                    try {
                        val authedCipher = result.cryptoObject?.cipher
                            ?: preAuthedCipher
                            ?: Cipher.getInstance("AES/GCM/NoPadding").apply {
                                init(Cipher.ENCRYPT_MODE, secretKey)
                            }
                        val iv = authedCipher.iv
                        val ciphertext = authedCipher.doFinal(dekBytes)
                        dekBytes.fill(0)
                        val prefs = activity.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                        val oldAlias = prefs.getString(PREF_BIO_ALIAS_PREFIX + san, "") ?: ""
                        prefs.edit()
                            .putString(PREF_BIO_DEK_PREFIX + san, Base64.encodeToString(ciphertext, Base64.NO_WRAP))
                            .putString(PREF_BIO_IV_PREFIX + san, Base64.encodeToString(iv, Base64.NO_WRAP))
                            .putString(PREF_BIO_ALIAS_PREFIX + san, newAlias)
                            .apply()
                        if (oldAlias.isNotBlank() && oldAlias != newAlias) {
                            try {
                                val ks = KeyStore.getInstance(KEYSTORE_PROVIDER)
                                ks.load(null)
                                if (ks.containsAlias(oldAlias)) ks.deleteEntry(oldAlias)
                            } catch (_: Throwable) {}
                        }
                        onSuccess()
                    } catch (t: Throwable) {
                        Log.e(TAG, "wrapProfileDEKWithBiometric onAuthenticationSucceeded failed", t)
                        dekBytes.fill(0)
                        deleteAliasQuietly(newAlias)
                        onError(t.message ?: "Failed to wrap DEK", false)
                    }
                }

                override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                    Log.w(TAG, "wrapProfileDEKWithBiometric onAuthenticationError($errorCode): $errString")
                    dekBytes.fill(0)
                    deleteAliasQuietly(newAlias)
                    onError(errString.toString(), false)
                }

                override fun onAuthenticationFailed() {
                    // BiometricPrompt stays open for retry
                }
            })
            if (preAuthedCipher != null) {
                prompt.authenticate(promptInfo, BiometricPrompt.CryptoObject(preAuthedCipher))
            } else {
                prompt.authenticate(promptInfo)
            }
        } catch (t: Throwable) {
            Log.e(TAG, "wrapProfileDEKWithBiometric failed", t)
            dekBytes.fill(0)
            deleteAliasQuietly(newAlias)
            onError(t.message ?: "KeyStore initialization failed", false)
        }
    }

    /**
     * Prompts the user via BiometricPrompt (`BIOMETRIC_STRONG | DEVICE_CREDENTIAL`) and unwraps
     * the profile's DEK hex string. Reports `keyInvalidated = true` on `KeyPermanentlyInvalidatedException`
     * or `AEADBadTagException` (mismatched KeyStore key).
     */
    fun unwrapProfileDEKWithBiometric(
        activity: FragmentActivity,
        profileKey: String,
        title: String,
        subtitle: String,
        onSuccess: (String) -> Unit,
        onError: (String, Boolean) -> Unit
    ) {
        val san = sanitizeKey(profileKey)
        val prefs = activity.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        val alias = (prefs.getString(PREF_BIO_ALIAS_PREFIX + san, "") ?: "").ifBlank { BIO_ALIAS_PREFIX + san }
        val encB64 = prefs.getString(PREF_BIO_DEK_PREFIX + san, "") ?: ""
        val ivB64 = prefs.getString(PREF_BIO_IV_PREFIX + san, "") ?: ""
        if (encB64.isBlank() || ivB64.isBlank()) {
            onError("No biometric DEK stored for profile", false)
            return
        }

        try {
            val ks = KeyStore.getInstance(KEYSTORE_PROVIDER)
            ks.load(null)
            val entry = ks.getEntry(alias, null) as? KeyStore.SecretKeyEntry
            if (entry == null) {
                onError("KeyStore key missing — use Recovery Password", true)
                return
            }
            val encBytes = Base64.decode(encB64, Base64.NO_WRAP)
            val iv = Base64.decode(ivB64, Base64.NO_WRAP)
            val preAuthedCipher: Cipher? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                Cipher.getInstance("AES/GCM/NoPadding").apply {
                    init(Cipher.DECRYPT_MODE, entry.secretKey, GCMParameterSpec(GCM_TAG_LENGTH, iv))
                }
            } else {
                null
            }

            val promptInfo = buildPromptInfo(title, subtitle)
            val executor = ContextCompat.getMainExecutor(activity)
            val prompt = BiometricPrompt(activity, executor, object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                    try {
                        val authedCipher = result.cryptoObject?.cipher
                            ?: preAuthedCipher
                            ?: Cipher.getInstance("AES/GCM/NoPadding").apply {
                                init(Cipher.DECRYPT_MODE, entry.secretKey, GCMParameterSpec(GCM_TAG_LENGTH, iv))
                            }
                        val plain = authedCipher.doFinal(encBytes)
                        val hex = bytesToHex(plain)
                        plain.fill(0)
                        onSuccess(hex)
                    } catch (e: KeyPermanentlyInvalidatedException) {
                        Log.e(TAG, "KeyPermanentlyInvalidatedException on decrypt", e)
                        onError("Biometrics changed; key invalidated. Use Recovery Password.", true)
                    } catch (e: javax.crypto.AEADBadTagException) {
                        Log.e(TAG, "AEADBadTagException on decrypt for $san (alias=$alias)", e)
                        onError("KeyStore key mismatch — use Recovery Password.", true)
                    } catch (t: Throwable) {
                        Log.e(TAG, "Failed to decrypt profile DEK for $san: ${t.javaClass.name}: ${t.message}", t)
                        onError("Failed to decrypt profile DEK (${t.javaClass.simpleName})", false)
                    }
                }

                override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                    onError(errString.toString(), false)
                }

                override fun onAuthenticationFailed() {}
            })
            if (preAuthedCipher != null) {
                prompt.authenticate(promptInfo, BiometricPrompt.CryptoObject(preAuthedCipher))
            } else {
                prompt.authenticate(promptInfo)
            }
        } catch (e: KeyPermanentlyInvalidatedException) {
            onError("Biometrics changed; key invalidated. Use Recovery Password.", true)
        } catch (t: Throwable) {
            onError(t.message ?: "Failed to initialize biometric unlock", false)
        }
    }

    private fun deleteAliasQuietly(alias: String) {
        try {
            val ks = KeyStore.getInstance(KEYSTORE_PROVIDER)
            ks.load(null)
            if (ks.containsAlias(alias)) ks.deleteEntry(alias)
        } catch (_: Throwable) {}
    }

    private fun buildPromptInfo(title: String, subtitle: String): BiometricPrompt.PromptInfo {
        val builder = BiometricPrompt.PromptInfo.Builder()
            .setTitle(title)
            .setSubtitle(subtitle)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            builder.setAllowedAuthenticators(
                BiometricManager.Authenticators.BIOMETRIC_STRONG or
                    BiometricManager.Authenticators.DEVICE_CREDENTIAL
            )
        } else {
            @Suppress("DEPRECATION")
            builder.setDeviceCredentialAllowed(true)
        }
        return builder.build()
    }

    private fun createOrGetBiometricVaultKey(alias: String, forceRecreate: Boolean): SecretKey {
        val ks = KeyStore.getInstance(KEYSTORE_PROVIDER)
        ks.load(null)
        if (forceRecreate && ks.containsAlias(alias)) {
            ks.deleteEntry(alias)
        } else if (ks.containsAlias(alias)) {
            val entry = ks.getEntry(alias, null) as? KeyStore.SecretKeyEntry
            if (entry != null) return entry.secretKey
        }

        fun buildSpec(invalidateOnEnrollment: Boolean): KeyGenParameterSpec {
            val builder = KeyGenParameterSpec.Builder(
                alias,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .setUserAuthenticationRequired(true)

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                builder.setUserAuthenticationParameters(
                    0,
                    KeyProperties.AUTH_BIOMETRIC_STRONG or KeyProperties.AUTH_DEVICE_CREDENTIAL
                )
            } else {
                @Suppress("DEPRECATION")
                builder.setUserAuthenticationValidityDurationSeconds(30)
            }
            if (invalidateOnEnrollment && Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                builder.setInvalidatedByBiometricEnrollment(true)
            }
            return builder.build()
        }

        val kg = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE_PROVIDER)
        return try {
            kg.init(buildSpec(invalidateOnEnrollment = true))
            kg.generateKey()
        } catch (t: Throwable) {
            // Some PIN-only or vendor Keymaster HALs reject setInvalidatedByBiometricEnrollment(true)
            // when no strong biometric is enrolled. Retry without enrollment invalidation.
            Log.w(TAG, "KeyStore keygen with enrollment invalidation failed, retrying without: ${t.message}")
            kg.init(buildSpec(invalidateOnEnrollment = false))
            kg.generateKey()
        }
    }

    private fun getOrCreateVaultSecretKey(): SecretKey {
        val keyStore = KeyStore.getInstance(KEYSTORE_PROVIDER)
        keyStore.load(null)

        if (keyStore.containsAlias(VAULT_ALIAS)) {
            val entry = keyStore.getEntry(VAULT_ALIAS, null) as? KeyStore.SecretKeyEntry
            if (entry != null) {
                return entry.secretKey
            }
        }

        val keyGenerator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE_PROVIDER)
        val spec = KeyGenParameterSpec.Builder(
            VAULT_ALIAS,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        keyGenerator.init(spec)
        return keyGenerator.generateKey()
    }

    private fun encryptAndStoreMasterKey(prefs: SharedPreferences, rawKeyBytes: ByteArray) {
        val secretKey = getOrCreateVaultSecretKey()
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, secretKey)
        val iv = cipher.iv
        val ciphertext = cipher.doFinal(rawKeyBytes)

        prefs.edit()
            .putString(PREF_ENCRYPTED_DB_KEY, Base64.encodeToString(ciphertext, Base64.NO_WRAP))
            .putString(PREF_IV, Base64.encodeToString(iv, Base64.NO_WRAP))
            .remove(PREF_LEGACY_PLAIN_KEY)
            .apply()
    }

    private fun decryptMasterKeyFromVault(prefs: SharedPreferences): ByteArray? {
        val encBase64 = prefs.getString(PREF_ENCRYPTED_DB_KEY, "") ?: ""
        val ivBase64 = prefs.getString(PREF_IV, "") ?: ""
        if (encBase64.isBlank() || ivBase64.isBlank()) return null

        try {
            val keyStore = KeyStore.getInstance(KEYSTORE_PROVIDER)
            keyStore.load(null)
            val aliases = listOf(VAULT_ALIAS, LEGACY_VAULT_ALIAS)
            for (alias in aliases) {
                if (keyStore.containsAlias(alias)) {
                    val entry = keyStore.getEntry(alias, null) as? KeyStore.SecretKeyEntry ?: continue
                    val encBytes = Base64.decode(encBase64, Base64.NO_WRAP)
                    val iv = Base64.decode(ivBase64, Base64.NO_WRAP)
                    val cipher = Cipher.getInstance("AES/GCM/NoPadding")
                    cipher.init(Cipher.DECRYPT_MODE, entry.secretKey, GCMParameterSpec(GCM_TAG_LENGTH, iv))
                    val decrypted = cipher.doFinal(encBytes)
                    if (decrypted != null && decrypted.size >= 16) {
                        return decrypted
                    }
                }
            }
        } catch (t: Throwable) {
            Log.w(TAG, "Notice decrypting AndroidKeyStore vault key: ${t.message}")
        }
        return null
    }

    private fun legacyCandidateFiles(context: Context): List<File> {
        val filesDir = context.filesDir ?: return emptyList()
        val candidates = mutableListOf(
            File(filesDir, "db.key"),
            File(filesDir, "networks/${org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()}/db.key"),
            File(filesDir, "networks/nostr_bbs_network_v1/db.key"),
            File(filesDir, "networks/default/db.key")
        )
        filesDir.parentFile?.let {
            candidates.add(File(it, "databases/db.key"))
            candidates.add(File(it, "files/db.key"))
        }
        val networksDir = File(filesDir, "networks")
        if (networksDir.exists() && networksDir.isDirectory) {
            networksDir.listFiles()?.forEach { netDir ->
                if (netDir.isDirectory) {
                    candidates.add(File(netDir, "db.key"))
                }
            }
        }
        return candidates
    }

    private fun findExistingLegacyKey(context: Context, prefs: SharedPreferences): ByteArray? {
        val savedHex = prefs.getString(PREF_LEGACY_PLAIN_KEY, "") ?: ""
        if (savedHex.length >= 32) {
            return hexToBytes(savedHex)
        }
        for (cand in legacyCandidateFiles(context)) {
            if (cand.exists() && cand.isFile && cand.length() > 0) {
                try {
                    val hexStr = cand.readText().trim()
                    if (hexStr.length >= 32) {
                        return hexToBytes(hexStr)
                    }
                } catch (_: Exception) {}
            }
        }
        return null
    }

    private fun zeroizeLegacyDiskKeys(context: Context, prefs: SharedPreferences) {
        if (prefs.contains(PREF_LEGACY_PLAIN_KEY)) {
            prefs.edit().remove(PREF_LEGACY_PLAIN_KEY).apply()
        }
        for (cand in legacyCandidateFiles(context)) {
            if (cand.exists() && cand.isFile) {
                zeroizeAndDeleteFile(cand)
            }
        }
    }

    private fun zeroizeAndDeleteFile(file: File) {
        try {
            val len = file.length().toInt().coerceAtLeast(0)
            if (len > 0) {
                RandomAccessFile(file, "rw").use { raf ->
                    raf.seek(0)
                    raf.write(ByteArray(len))
                    raf.fd.sync()
                }
            }
            file.delete()
        } catch (t: Throwable) {
            Log.w(TAG, "Failed to zeroize legacy key file ${file.name}: ${t.message}")
            try { file.delete() } catch (_: Throwable) {}
        }
    }

    private fun sanitizeKey(key: String): String {
        return key.lowercase().replace(Regex("[^a-z0-9_.-]"), "_")
    }

    private fun hexToBytes(hex: String): ByteArray {
        val len = hex.length
        val data = ByteArray(len / 2)
        var i = 0
        while (i < len) {
            data[i / 2] = ((Character.digit(hex[i], 16) shl 4) + Character.digit(hex[i + 1], 16)).toByte()
            i += 2
        }
        return data
    }

    private fun bytesToHex(bytes: ByteArray): String {
        val hexChars = "0123456789abcdef"
        val result = StringBuilder(bytes.size * 2)
        for (b in bytes) {
            val i = b.toInt() and 0xff
            result.append(hexChars[i shr 4])
            result.append(hexChars[i and 0x0f])
        }
        return result.toString()
    }
}
