package org.nostr.golded.util

import android.app.Activity
import android.app.LocaleManager
import android.content.Context
import android.content.res.Configuration
import android.content.res.Resources
import android.os.Build
import android.os.LocaleList
import android.util.Log
import java.util.Locale

data class LanguageOption(
    val code: String, // "" for system, "en", "ru", "zh", "es", "de", "pt", "fa"
    val displayName: String,
    val nativeName: String,
    val flag: String,
    val isRtl: Boolean = false
)

object LocaleHelper {
    private const val TAG = "LocaleHelper"
    const val PREFS_NAME = "nostr_golded_prefs"
    const val KEY_APP_LANGUAGE = "app_language"

    val SUPPORTED_LANGUAGES = listOf(
        LanguageOption("", "System Default", "System Default", "🌐"),
        LanguageOption("en", "English", "English", "🇺🇸"),
        LanguageOption("ru", "Russian", "Русский", "🇷🇺"),
        LanguageOption("zh", "Chinese (Simplified)", "中文 (简体)", "🇨🇳"),
        LanguageOption("es", "Spanish", "Español", "🇪🇸"),
        LanguageOption("de", "German", "Deutsch", "🇩🇪"),
        LanguageOption("pt", "Portuguese (Brazil)", "Português", "🇧🇷"),
        LanguageOption("fa", "Persian / Farsi", "فارسی", "🇮🇷", isRtl = true)
    )

    fun getSelectedLanguage(context: Context): String {
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        return prefs.getString(KEY_APP_LANGUAGE, "") ?: ""
    }

    fun applyLocale(context: Context): Context {
        val langCode = getSelectedLanguage(context)
        if (langCode.isEmpty()) {
            return context
        }
        val locale = Locale.forLanguageTag(langCode)
        Locale.setDefault(locale)

        val config = Configuration(context.resources.configuration)
        config.setLocale(locale)
        config.setLayoutDirection(locale)
        return context.createConfigurationContext(config)
    }

    fun findActivity(context: Context): Activity? {
        var ctx = context
        while (ctx is android.content.ContextWrapper) {
            if (ctx is Activity) return ctx
            ctx = ctx.baseContext
        }
        return null
    }

    fun setLocale(context: Context, langCode: String) {
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        prefs.edit().putString(KEY_APP_LANGUAGE, langCode).apply()

        // 1. Android 13+ (API 33+) official LocaleManager support
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            try {
                val localeManager = context.getSystemService(LocaleManager::class.java)
                if (langCode.isEmpty()) {
                    localeManager?.applicationLocales = LocaleList.getEmptyLocaleList()
                } else {
                    localeManager?.applicationLocales = LocaleList.forLanguageTags(langCode)
                }
            } catch (t: Throwable) {
                Log.w(TAG, "LocaleManager update notice: ${t.message}")
            }
        }

        // 2. Compatibility configuration update for app resources
        val locale = if (langCode.isEmpty()) {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                Resources.getSystem().configuration.locales[0]
            } else {
                @Suppress("DEPRECATION")
                Resources.getSystem().configuration.locale
            }
        } else {
            Locale.forLanguageTag(langCode)
        }
        Locale.setDefault(locale)

        try {
            val appRes = context.applicationContext.resources
            val appConfig = Configuration(appRes.configuration)
            appConfig.setLocale(locale)
            appConfig.setLayoutDirection(locale)
            @Suppress("DEPRECATION")
            appRes.updateConfiguration(appConfig, appRes.displayMetrics)
        } catch (_: Throwable) {}

        val res = context.resources
        val config = Configuration(res.configuration)
        config.setLocale(locale)
        config.setLayoutDirection(locale)
        @Suppress("DEPRECATION")
        res.updateConfiguration(config, res.displayMetrics)

        // 3. Recreate activity (unwrapping ContextWrapper if needed) to immediately refresh Compose UI
        val activity = findActivity(context)
        if (activity != null) {
            val actRes = activity.resources
            val actConfig = Configuration(actRes.configuration)
            actConfig.setLocale(locale)
            actConfig.setLayoutDirection(locale)
            @Suppress("DEPRECATION")
            actRes.updateConfiguration(actConfig, actRes.displayMetrics)
            activity.recreate()
        }
    }
}

