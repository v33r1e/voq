package org.nostr.golded.updater

import android.content.Context
import java.io.File

/**
 * F-Droid distribution build no-op installer.
 * Omits PackageInstaller, unknown-sources settings, and APK installation intents.
 */
object PlatformApkInstaller : ApkInstaller {
    override val isSupported: Boolean = false

    override fun canRequestPackageInstalls(context: Context): Boolean = false

    override fun openUnknownAppSourcesSettings(context: Context) {
        // Updates are managed exclusively by the app store in the fdroid flavor.
    }

    override fun installPackageViaSession(context: Context, apkFile: File): Boolean = false

    override fun launchPackageInstaller(context: Context, apkFile: File): Boolean = false
}
