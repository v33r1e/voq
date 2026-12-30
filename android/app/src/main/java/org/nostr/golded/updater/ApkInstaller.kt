package org.nostr.golded.updater

import android.content.Context
import java.io.File

/**
 * Flavor-specific APK installation bridge.
 * - `standard` flavor integrates with Android PackageInstaller and FileProvider system installers.
 * - `fdroid` flavor provides a no-op implementation with zero APK installation APIs.
 */
interface ApkInstaller {
    val isSupported: Boolean

    fun canRequestPackageInstalls(context: Context): Boolean

    fun openUnknownAppSourcesSettings(context: Context)

    fun installPackageViaSession(context: Context, apkFile: File): Boolean

    fun launchPackageInstaller(context: Context, apkFile: File): Boolean
}
