package org.nostr.golded.updater

import android.app.Activity
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.util.Log
import androidx.core.content.FileProvider
import org.nostr.golded.receiver.AppUpgradeReceiver
import java.io.File

object PlatformApkInstaller : ApkInstaller {
    override val isSupported: Boolean = true

    @Volatile
    private var activeInstallerSessionId = -1

    override fun canRequestPackageInstalls(context: Context): Boolean {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.packageManager.canRequestPackageInstalls()
        } else {
            true
        }
    }

    override fun openUnknownAppSourcesSettings(context: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        try {
            val manageIntent = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES).apply {
                data = Uri.parse("package:${context.packageName}")
                if (context !is Activity) {
                    flags = Intent.FLAG_ACTIVITY_NEW_TASK
                }
            }
            context.startActivity(manageIntent)
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Failed to open unknown app sources settings: ${e.message}")
        }
    }

    override fun installPackageViaSession(context: Context, apkFile: File): Boolean {
        if (!apkFile.exists() || apkFile.length() == 0L) {
            Log.e("NostrGoldED", "installPackageViaSession: invalid APK file ${apkFile.absolutePath}")
            return false
        }

        var sessionId = -1
        val packageInstaller = context.packageManager.packageInstaller
        return try {
            if (activeInstallerSessionId != -1) {
                try {
                    packageInstaller.abandonSession(activeInstallerSessionId)
                } catch (_: Throwable) {}
                activeInstallerSessionId = -1
            }

            val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_REQUIRED)
                }
            }

            sessionId = packageInstaller.createSession(params)
            packageInstaller.openSession(sessionId).use { session ->
                apkFile.inputStream().use { input ->
                    session.openWrite("nostr_golded_update", 0, apkFile.length()).use { output ->
                        input.copyTo(output)
                        session.fsync(output)
                    }
                }

                val callbackIntent = Intent(context, AppUpgradeReceiver::class.java).apply {
                    action = AppUpgradeReceiver.ACTION_INSTALL_STATUS
                    putExtra("EXTRA_SESSION_ID", sessionId)
                }
                val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE
                } else {
                    PendingIntent.FLAG_UPDATE_CURRENT
                }
                val pendingIntent = PendingIntent.getBroadcast(
                    context,
                    sessionId,
                    callbackIntent,
                    flags
                )

                session.commit(pendingIntent.intentSender)
            }
            activeInstallerSessionId = sessionId
            Log.i("NostrGoldED", "PackageInstaller session $sessionId committed successfully (${apkFile.length()} bytes)")
            true
        } catch (e: Exception) {
            Log.e("NostrGoldED", "installPackageViaSession failed: ${e.message}", e)
            if (sessionId != -1) {
                try {
                    packageInstaller.abandonSession(sessionId)
                } catch (_: Throwable) {}
            }
            false
        }
    }

    override fun launchPackageInstaller(context: Context, apkFile: File): Boolean {
        if (!apkFile.exists()) {
            Log.w("NostrGoldED", "launchPackageInstaller: APK file not found at ${apkFile.absolutePath}")
            return false
        }
        return try {
            val installFile = try {
                val cacheDest = File(context.externalCacheDir ?: context.cacheDir, "nostr_golded_update.apk")
                if (cacheDest.absolutePath != apkFile.absolutePath) {
                    apkFile.copyTo(cacheDest, overwrite = true)
                    cacheDest.setReadable(true, false)
                    cacheDest
                } else {
                    apkFile.setReadable(true, false)
                    apkFile
                }
            } catch (_: Throwable) {
                apkFile.setReadable(true, false)
                apkFile
            }

            val uri = FileProvider.getUriForFile(
                context,
                "${context.packageName}.fileprovider",
                installFile
            )

            val preferredSystemInstallers = listOf(
                "com.miui.packageinstaller",
                "com.miui.global.packageinstaller",
                "com.google.android.packageinstaller",
                "com.android.packageinstaller",
                "com.samsung.android.packageinstaller"
            )
            @Suppress("DEPRECATION")
            val candidateActions = listOf(
                Intent.ACTION_INSTALL_PACKAGE,
                Intent.ACTION_VIEW
            )

            val pm = context.packageManager
            var resolvedAction: String? = null
            var resolvedPkg: String? = null
            var resolvedCls: String? = null

            for (action in candidateActions) {
                val probe = Intent(action).apply {
                    setDataAndType(uri, "application/vnd.android.package-archive")
                }
                val systemMatches = try {
                    pm.queryIntentActivities(probe, PackageManager.MATCH_SYSTEM_ONLY)
                        .filter { info ->
                            val flags = info.activityInfo?.applicationInfo?.flags ?: 0
                            (flags and (ApplicationInfo.FLAG_SYSTEM or ApplicationInfo.FLAG_UPDATED_SYSTEM_APP)) != 0
                        }
                } catch (_: Throwable) {
                    emptyList()
                }
                if (systemMatches.isNotEmpty()) {
                    var chosen = systemMatches.firstOrNull { info ->
                        info.activityInfo?.packageName in preferredSystemInstallers
                    }
                    if (chosen != null) {
                        for (prefPkg in preferredSystemInstallers) {
                            val exact = systemMatches.firstOrNull { it.activityInfo?.packageName == prefPkg }
                            if (exact != null) {
                                chosen = exact
                                break
                            }
                        }
                    } else {
                        chosen = systemMatches.first()
                    }
                    resolvedAction = action
                    resolvedPkg = chosen?.activityInfo?.packageName
                    resolvedCls = chosen?.activityInfo?.name
                    break
                }
            }

            if (resolvedPkg.isNullOrBlank()) {
                for (prefPkg in preferredSystemInstallers) {
                    val isSys = try {
                        val appInfo = pm.getApplicationInfo(prefPkg, 0)
                        (appInfo.flags and (ApplicationInfo.FLAG_SYSTEM or ApplicationInfo.FLAG_UPDATED_SYSTEM_APP)) != 0
                    } catch (_: Throwable) {
                        false
                    }
                    if (!isSys) continue
                    for (action in candidateActions) {
                        val probe = Intent(action).apply {
                            setDataAndType(uri, "application/vnd.android.package-archive")
                            setPackage(prefPkg)
                        }
                        if (probe.resolveActivity(pm) != null) {
                            resolvedAction = action
                            resolvedPkg = prefPkg
                            break
                        }
                    }
                    if (!resolvedPkg.isNullOrBlank()) break
                }
            }

            @Suppress("DEPRECATION")
            val finalAction = resolvedAction ?: Intent.ACTION_INSTALL_PACKAGE
            val intent = Intent(finalAction).apply {
                setDataAndType(uri, "application/vnd.android.package-archive")
                if (!resolvedPkg.isNullOrBlank() && !resolvedCls.isNullOrBlank()) {
                    setClassName(resolvedPkg, resolvedCls)
                } else if (!resolvedPkg.isNullOrBlank()) {
                    setPackage(resolvedPkg)
                }
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP)
            }

            val grantPackages = buildSet {
                if (!resolvedPkg.isNullOrBlank()) add(resolvedPkg)
                addAll(preferredSystemInstallers)
            }
            for (pkg in grantPackages) {
                try {
                    context.grantUriPermission(pkg, uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
                } catch (_: Throwable) {}
            }

            Log.i("NostrGoldED", "Launching package installer for APK: ${installFile.absolutePath}, size=${installFile.length()}, uri=$uri, action=$finalAction, target=${resolvedPkg ?: "system"}/${resolvedCls ?: "*"}")
            context.startActivity(intent)
            true
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Failed to launch package installer: ${e.message}", e)
            false
        }
    }
}
