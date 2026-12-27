package org.nostr.golded.util

import android.net.Uri
import org.nostr.golded.BuildConfig
import java.util.Locale

data class SecretNetworkInvite(
    val name: String,
    val key: String,
    val uri: String
)

object NetworkProfileDefaults {
    const val TEST_NETWORK_KEY = "nostr_bbs_network_v1"
    const val LEGACY_TEST_NETWORK_HASH = "net_470b26ea7e06269d92328f3e9933ff5a"
    const val LEGACY_TEST_NETWORK_MASKED_DIR = "net_75a33af2a1ebd00f"
    const val TEST_NETWORK_NAME = "NOSTR.BBS"
    const val TEST_DEFAULT_AREA = "NOSTR.GENERAL"

    const val VOQ_NETWORK_NAME = "VOQ.BBS"
    const val VOQ_NETWORK_KEY = "7a9c3e5f1b2d4a6c8e0f1a3b5c7d9e2f4a6b8c0d1e3f5a7b9c2d4e6f8a0b1c3d"
    const val LEGACY_V33RLEVOX_NETWORK_NAME = "V33RLEVOX.BBS"

    private val supportedLangs = setOf("ru", "en", "de", "es", "zh", "pt", "fa")
    private val secretUriRegex = Regex("""(?:voq|ngold)://secret-net(?:\?[^\s<>"'\)\]]*)?""", RegexOption.IGNORE_CASE)

    fun isProdChannel(): Boolean = BuildConfig.BUILD_CHANNEL.equals("prod", ignoreCase = true)

    fun isLegacyTestNetworkKey(key: String?): Boolean {
        if (!isProdChannel()) return false
        val k = key?.trim().orEmpty()
        return k.equals(TEST_NETWORK_KEY, ignoreCase = true) ||
            k.equals(LEGACY_TEST_NETWORK_HASH, ignoreCase = true) ||
            k.equals(LEGACY_TEST_NETWORK_MASKED_DIR, ignoreCase = true)
    }

    fun defaultNetworkKey(): String =
        if (isProdChannel()) VOQ_NETWORK_KEY else TEST_NETWORK_KEY

    fun defaultNetworkName(): String =
        if (isProdChannel()) VOQ_NETWORK_NAME else TEST_NETWORK_NAME

    fun defaultGeneralArea(lang: String = Locale.getDefault().language): String {
        if (!isProdChannel()) return TEST_DEFAULT_AREA
        val code = lang.trim().lowercase(Locale.US).substringBefore('-').substringBefore('_')
        val normalized = if (code in supportedLangs) code else "en"
        return "${normalized.uppercase(Locale.US)}.VOQ.GENERAL"
    }

    fun isDefaultNetworkKey(key: String?): Boolean {
        val k = key?.trim().orEmpty()
        if (k.isEmpty() || k.equals("default", ignoreCase = true)) return true
        return if (isProdChannel()) {
            k.equals(VOQ_NETWORK_KEY, ignoreCase = true) ||
                k.equals(VOQ_NETWORK_NAME, ignoreCase = true) ||
                k.equals("voq", ignoreCase = true) ||
                k.equals(LEGACY_V33RLEVOX_NETWORK_NAME, ignoreCase = true) ||
                k.equals("v33rlevox", ignoreCase = true)
        } else {
            k.equals(TEST_NETWORK_KEY, ignoreCase = true) ||
                k.equals(TEST_NETWORK_NAME, ignoreCase = true) ||
                k.equals("Public Nostr BBS", ignoreCase = true) ||
                k.equals("Nostr BBS Global", ignoreCase = true) ||
                k.equals("Nostr BBS", ignoreCase = true) ||
                k.equals("nostr_public.onion", ignoreCase = true)
        }
    }

    fun isAnyPublicDefaultKey(key: String?): Boolean {
        val k = key?.trim().orEmpty()
        if (k.isEmpty() || k.equals("default", ignoreCase = true)) return true
        return k.equals(TEST_NETWORK_KEY, ignoreCase = true) ||
            k.equals(TEST_NETWORK_NAME, ignoreCase = true) ||
            k.equals(VOQ_NETWORK_KEY, ignoreCase = true) ||
            k.equals(VOQ_NETWORK_NAME, ignoreCase = true) ||
            k.equals(LEGACY_V33RLEVOX_NETWORK_NAME, ignoreCase = true)
    }

    fun buildSecretNetworkInviteUri(name: String, key: String): String? {
        val cleanKey = key.trim()
        if (cleanKey.isEmpty() || isAnyPublicDefaultKey(cleanKey)) return null
        val cleanName = name.trim().ifEmpty { "Secret Network" }
        return Uri.Builder()
            .scheme("voq")
            .authority("secret-net")
            .appendQueryParameter("name", cleanName)
            .appendQueryParameter("key", cleanKey)
            .build()
            .toString()
    }

    fun parseSecretNetworkInvite(raw: String): SecretNetworkInvite? {
        return try {
            val uri = Uri.parse(raw.trim())
            val isKnownScheme = "voq".equals(uri.scheme, ignoreCase = true) ||
                "ngold".equals(uri.scheme, ignoreCase = true)
            if (!isKnownScheme || !"secret-net".equals(uri.host, ignoreCase = true)) {
                return null
            }
            val key = uri.getQueryParameter("key")?.trim().orEmpty()
            if (key.isEmpty() || isAnyPublicDefaultKey(key)) return null
            val name = uri.getQueryParameter("name")?.trim().orEmpty().ifEmpty { "Secret Network" }
            val canonical = buildSecretNetworkInviteUri(name, key) ?: raw.trim()
            SecretNetworkInvite(name = name, key = key, uri = canonical)
        } catch (_: Throwable) {
            null
        }
    }

    fun extractSecretNetworkInvites(text: String): List<SecretNetworkInvite> {
        if (!text.contains("voq://secret-net", ignoreCase = true) &&
            !text.contains("ngold://secret-net", ignoreCase = true)
        ) {
            return emptyList()
        }
        val seen = HashSet<String>()
        val result = ArrayList<SecretNetworkInvite>()
        for (match in secretUriRegex.findAll(text)) {
            val inv = parseSecretNetworkInvite(match.value) ?: continue
            val lower = inv.key.lowercase(Locale.US)
            if (seen.add(lower)) {
                result.add(inv)
            }
        }
        return result
    }

    data class SecretGroupInvite(
        val groupId: String,
        val title: String,
        val uri: String
    )

    private val secretGroupUriRegex = Regex("""(?:voq|ngold)://secret-group(?:\?[^\s<>"'\)\]]*)?""", RegexOption.IGNORE_CASE)

    fun extractSecretGroupInvites(text: String): List<SecretGroupInvite> {
        if (!text.contains("voq://secret-group", ignoreCase = true) &&
            !text.contains("ngold://secret-group", ignoreCase = true)
        ) {
            return emptyList()
        }
        val seen = HashSet<String>()
        val result = ArrayList<SecretGroupInvite>()
        for (match in secretGroupUriRegex.findAll(text)) {
            val raw = match.value.trim()
            try {
                val uri = Uri.parse(raw)
                val gid = (uri.getQueryParameter("id") ?: "").trim()
                if (gid.isBlank()) continue
                val title = (uri.getQueryParameter("title") ?: "Secret Group").trim().ifBlank { "Secret Group" }
                if (seen.add(gid.lowercase(Locale.US))) {
                    result.add(SecretGroupInvite(groupId = gid, title = title, uri = raw))
                }
            } catch (_: Throwable) {
                continue
            }
        }
        return result
    }

    fun neutralizeSecretNetworkLinks(text: String): String {
        var out = text
        if (out.contains("voq://secret-net", ignoreCase = true) ||
            out.contains("ngold://secret-net", ignoreCase = true)
        ) {
            out = secretUriRegex.replace(out, "[secret-net invite hidden in public feed]")
        }
        if (out.contains("voq://secret-group", ignoreCase = true) ||
            out.contains("ngold://secret-group", ignoreCase = true)
        ) {
            out = secretGroupUriRegex.replace(out, "[secret-group invite hidden in public feed]")
        }
        return out
    }

    fun areaLanguagePriority(name: String, lang: String = Locale.getDefault().language): Pair<Int, Int> {
        val upper = name.trim().uppercase(Locale.US)
        if (upper == "NETMAIL") return 0 to 0
        val code = lang.trim().lowercase(Locale.US).substringBefore('-').substringBefore('_')
        val target = (if (code in supportedLangs) code else "en").uppercase(Locale.US)
        if (upper.startsWith("$target.")) {
            val sub = when (upper) {
                "$target.VOQ.GENERAL", "$target.V33X.GENERAL" -> 0
                "$target.VOQ.MEET", "$target.V33X.MEET" -> 1
                "$target.VOQ.ANNOUNCE", "$target.V33X.ANNOUNCE" -> 2
                else -> 3
            }
            return 1 to sub
        }
        for (l in supportedLangs) {
            if (upper.startsWith("${l.uppercase(Locale.US)}.")) {
                return 3 to 0
            }
        }
        return 2 to 0
    }

    fun sortAreasByLanguage(
        areas: List<org.nostr.golded.viewmodel.AreaModel>,
        lang: String = Locale.getDefault().language
    ): MutableList<org.nostr.golded.viewmodel.AreaModel> {
        return areas.withIndex()
            .sortedWith(
                compareBy<IndexedValue<org.nostr.golded.viewmodel.AreaModel>>(
                    { areaLanguagePriority(it.value.name, lang).first },
                    { areaLanguagePriority(it.value.name, lang).second },
                    { it.index }
                )
            )
            .map { it.value }
            .toMutableList()
    }
}
