package org.nostr.golded.viewmodel

import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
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
import androidx.core.app.NotificationCompat
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import org.nostr.golded.BuildConfig
import org.nostr.golded.MainActivity
import org.nostr.golded.R
import org.nostr.golded.receiver.AppUpgradeReceiver
import java.io.File
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

interface UpdaterActions : mobile.UpdateListener {
    val updaterState: StateFlow<UpdaterUiSlice>

    fun parseUpdateStatusJSON(jsonStr: String)
    fun showUpdateSystemNotification(context: Context, info: AppUpdateInfo)
    fun cancelUpdateSystemNotification(context: Context)
    fun checkForUpdates()
    fun dismissUpdate(versionCode: Int)
    fun downloadAndInstallUpdate(context: Context)
    fun installPackageViaSession(context: Context, apkFile: File): Boolean
    fun launchPackageInstaller(context: Context, apkFile: File): Boolean
    fun installStagedApk(context: Context, apkFile: File): Boolean
    fun onInstallPermissionCheckFailed(context: Context)
    fun clearStagedApkPath()
    fun clearUpdateError()
}

class UpdaterSubViewModel(private val host: ViewModelHost) : UpdaterActions {
    override val updaterState: StateFlow<UpdaterUiSlice> = host.uiState.mapState(host.scope) { state ->
        UpdaterUiSlice(
            updateInfo = state.updateInfo,
            updateDownloadProgress = state.updateDownloadProgress,
            updateDownloadStatus = state.updateDownloadStatus,
            stagedApkPath = state.stagedApkPath
        )
    }

    private var lastNotifiedUpdateVersionCode: Int = 0
    private var isInstallingUpdate = false
    private var activeInstallerSessionId = -1
    private var fallbackActionViewTried = false
    @Volatile private var isManualChecking = false

    private val updatePrefsListener = android.content.SharedPreferences.OnSharedPreferenceChangeListener { prefs, key ->
        if (key == "fallback_action_view_ts" && !fallbackActionViewTried) {
            val staged = host.uiState.value.stagedApkPath
            if (!staged.isNullOrBlank()) {
                val apk = File(staged)
                if (apk.exists() && apk.length() > 0) {
                    fallbackActionViewTried = true
                    Log.w("NostrGoldED", "Session install blocked (Permission Denied), falling back to ACTION_VIEW installer")
                    if (launchPackageInstaller(host.app, apk)) {
                        prefs.edit().remove("last_install_error").apply()
                        host.uiState.update { it.copy(updateDownloadProgress = -1, updateDownloadStatus = null) }
                        return@OnSharedPreferenceChangeListener
                    }
                }
            }
        }
        if (key == "last_install_error") {
            val err = prefs.getString("last_install_error", null)
            if (!err.isNullOrBlank()) {
                host.uiState.update {
                    it.copy(
                        updateDownloadProgress = -1,
                        updateDownloadStatus = err
                    )
                }
            }
        }
    }

    init {
        try {
            val prefs = host.app.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
            prefs.registerOnSharedPreferenceChangeListener(updatePrefsListener)
        } catch (_: Throwable) {}
    }

    override fun onUpdateAvailable(updateJSON: String?) {
        if (updateJSON.isNullOrBlank()) return
        parseUpdateStatusJSON(updateJSON)
    }

    override fun onUpdateProgress(doneBytes: Long, totalBytes: Long, percent: Long, status: String?) {
        host.uiState.update {
            it.copy(
                updateDownloadProgress = percent.toInt(),
                updateDownloadStatus = status
            )
        }
    }

    override fun parseUpdateStatusJSON(jsonStr: String) {
        try {
            val obj = JSONObject(jsonStr)
            val updateVersionCode = obj.optInt("update_version_code", 0)
            val updateVersionName = obj.optString("update_version_name", "")
            val curCode = BuildConfig.VERSION_CODE
            val curName = BuildConfig.VERSION_NAME

            val prefs = host.app.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
            val installingVer = prefs.getInt("installing_version", 0)
            val lastDismissed = prefs.getInt("last_dismissed_version", 0)

            val cleanCur = curName.trim().lowercase().removePrefix("v")
            val cleanUpd = updateVersionName.trim().lowercase().removePrefix("v")
            val isSameOrOlder = (updateVersionCode > 0 && updateVersionCode <= curCode) ||
                    (cleanCur.isNotBlank() && cleanUpd.isNotBlank() && cleanCur == cleanUpd)

            val isCurrentlyInstalling = isInstallingUpdate
            var hasUpdate = obj.optBoolean("has_update", false) &&
                    !isSameOrOlder &&
                    (updateVersionCode > curCode)

            if (hasUpdate && !isCurrentlyInstalling && installingVer > 0 && installingVer <= updateVersionCode) {
                // If not currently running download, clear any lingering stale installing_version
                prefs.edit().remove("installing_version").apply()
            }
            val dismissed = maxOf(obj.optInt("dismissed_version", 0), lastDismissed)

            if (isSameOrOlder) {
                val releasedAt = obj.optLong("released_at", 0L)
                if (releasedAt > 0) {
                    try { host.engine?.advanceUpdateSince(releasedAt) } catch (_: Throwable) {}
                }
            }

            if (!hasUpdate && !isCurrentlyInstalling) {
                cancelUpdateSystemNotification(host.app)
                val existingStaged = host.uiState.value.stagedApkPath
                if (!existingStaged.isNullOrBlank()) {
                    try { File(existingStaged).delete() } catch (_: Throwable) {}
                    host.uiState.update { it.copy(stagedApkPath = null) }
                }
            }

            if (!hasUpdate && isCurrentlyInstalling) {
                return
            }

            val info = if (hasUpdate) {
                val signers = mutableListOf<String>()
                val sArr = obj.optJSONArray("signer_ids")
                if (sArr != null) {
                    for (i in 0 until sArr.length()) {
                        signers.add(sArr.getString(i))
                    }
                }
                AppUpdateInfo(
                    hasUpdate = true,
                    currentVersionCode = curCode,
                    currentVersionName = curName,
                    updateVersionCode = updateVersionCode,
                    updateVersionName = obj.optString("update_version_name", ""),
                    releasedAt = obj.optLong("released_at", 0L),
                    releaseNotes = obj.optString("release_notes", ""),
                    validSignerCount = obj.optInt("valid_signer_count", 0),
                    signerIds = signers,
                    artifactFileName = obj.optString("artifact_file_name", ""),
                    artifactSize = obj.optLong("artifact_size", 0L),
                    artifactSha256 = obj.optString("artifact_sha256", ""),
                    dismissedVersion = dismissed,
                    isChecking = false
                )
            } else {
                AppUpdateInfo(
                    hasUpdate = false,
                    currentVersionCode = curCode,
                    currentVersionName = curName,
                    updateVersionCode = 0,
                    updateVersionName = "",
                    releasedAt = 0L,
                    releaseNotes = "",
                    validSignerCount = 0,
                    signerIds = emptyList(),
                    artifactFileName = "",
                    artifactSize = 0L,
                    artifactSha256 = "",
                    dismissedVersion = dismissed,
                    isChecking = isManualChecking
                )
            }
            host.uiState.update { it.copy(updateInfo = info) }
            if (info.hasUpdate && !isSameOrOlder && info.updateVersionCode > curCode && info.updateVersionCode > info.dismissedVersion && info.updateVersionCode != lastNotifiedUpdateVersionCode) {
                lastNotifiedUpdateVersionCode = info.updateVersionCode
                showUpdateSystemNotification(host.app, info)
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "Error parsing update status JSON: ${e.message}")
        }
    }

    override fun showUpdateSystemNotification(context: Context, info: AppUpdateInfo) {
        try {
            val targetContext = org.nostr.golded.util.LocaleHelper.applyLocale(context)
            val notificationManager = targetContext.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                val existing = notificationManager.getNotificationChannel(MainViewModel.UPDATE_CHANNEL_ID)
                if (existing == null) {
                    val channel = NotificationChannel(
                        MainViewModel.UPDATE_CHANNEL_ID,
                        targetContext.getString(R.string.update_notif_channel_name),
                        NotificationManager.IMPORTANCE_HIGH
                    ).apply {
                        description = targetContext.getString(R.string.update_notif_channel_desc)
                        enableLights(true)
                        lightColor = android.graphics.Color.parseColor("#FFD700")
                        enableVibration(true)
                        lockscreenVisibility = NotificationCompat.VISIBILITY_PUBLIC
                        setShowBadge(true)
                    }
                    notificationManager.createNotificationChannel(channel)
                }
            }

            val openIntent = Intent(targetContext, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
                putExtra("EXTRA_NAVIGATE_TO", "settings_updates")
                putExtra("EXTRA_UPDATE_AVAILABLE", true)
            }
            val openPendingIntent = PendingIntent.getActivity(
                targetContext,
                9010,
                openIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val installIntent = Intent(targetContext, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
                action = MainViewModel.ACTION_START_UPDATE_INSTALL
                putExtra("EXTRA_START_UPDATE_INSTALL", true)
            }
            val installPendingIntent = PendingIntent.getActivity(
                targetContext,
                9011,
                installIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val dismissIntent = Intent(targetContext, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
                action = MainViewModel.ACTION_DISMISS_UPDATE
                putExtra("EXTRA_DISMISS_VERSION", info.updateVersionCode)
            }
            val dismissPendingIntent = PendingIntent.getActivity(
                targetContext,
                9012,
                dismissIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val mb = if (info.artifactSize > 0) {
                String.format("%.1f MB", info.artifactSize.toDouble() / (1024 * 1024))
            } else ""

            val dateStr = if (info.releasedAt > 0) {
                try {
                    val sdf = SimpleDateFormat("dd.MM.yyyy HH:mm", Locale.getDefault())
                    sdf.format(Date(info.releasedAt * 1000L))
                } catch (_: Throwable) { "" }
            } else ""

            val title = targetContext.getString(R.string.update_notif_available_title, info.updateVersionName)
            val signersText = if (info.signerIds.isNotEmpty()) info.signerIds.joinToString(", ") else ""
            val signerShort = if (signersText.isNotEmpty()) " • by $signersText" else ""
            val dateShort = if (dateStr.isNotEmpty()) " • $dateStr" else ""
            val shortText = targetContext.getString(R.string.update_notif_available_short, info.updateVersionCode, if (mb.isNotEmpty()) " • $mb" else "") + dateShort + signerShort

            val bigText = buildString {
                append("⚡ v${info.updateVersionName} (build ${info.updateVersionCode})\n")
                if (dateStr.isNotEmpty()) {
                    append("📅 " + targetContext.getString(R.string.update_released_at, dateStr) + "\n")
                }
                if (signersText.isNotEmpty()) {
                    val quorumStr = if (info.validSignerCount > 0) " (${info.validSignerCount}/10 PQC)" else ""
                    append(targetContext.getString(R.string.update_signers, signersText) + quorumStr + "\n")
                }
                if (mb.isNotEmpty()) {
                    append(targetContext.getString(R.string.update_size, mb, info.artifactFileName) + "\n")
                }
                val rn = if (info.releaseNotes.isNotBlank()) info.releaseNotes else targetContext.getString(R.string.update_default_release_notes)
                append("\n📋 " + targetContext.getString(R.string.update_release_notes_label) + ":\n" + rn)
            }

            val builder = NotificationCompat.Builder(targetContext, MainViewModel.UPDATE_CHANNEL_ID)
                .setSmallIcon(android.R.drawable.stat_sys_download_done)
                .setContentTitle(title)
                .setContentText(shortText)
                .setStyle(
                    NotificationCompat.BigTextStyle()
                        .setBigContentTitle(title)
                        .bigText(bigText)
                )
                .setPriority(NotificationCompat.PRIORITY_HIGH)
                .setCategory(NotificationCompat.CATEGORY_STATUS)
                .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
                .setColor(android.graphics.Color.parseColor("#FFD700"))
                .setAutoCancel(true)
                .setContentIntent(openPendingIntent)
                .addAction(
                    android.R.drawable.stat_sys_download,
                    targetContext.getString(R.string.update_install_short),
                    installPendingIntent
                )
                .addAction(
                    android.R.drawable.ic_menu_close_clear_cancel,
                    targetContext.getString(R.string.update_later_btn),
                    dismissPendingIntent
                )
                .setDefaults(NotificationCompat.DEFAULT_ALL)

            notificationManager.notify(MainViewModel.UPDATE_NOTIFICATION_ID, builder.build())
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Error posting update notification: ${e.message}", e)
        }
    }

    override fun cancelUpdateSystemNotification(context: Context) {
        try {
            val notificationManager = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            notificationManager.cancel(MainViewModel.UPDATE_NOTIFICATION_ID)
        } catch (_: Throwable) {}
    }

    override fun checkForUpdates() {
        val eng = host.requireOrGetEngine()
        Log.i("NostrGoldED", "UpdaterSubViewModel.checkForUpdates: engine=$eng")
        if (eng == null) return
        isManualChecking = true
        host.uiState.update { state ->
            val cur = state.updateInfo ?: AppUpdateInfo(
                hasUpdate = false,
                currentVersionCode = BuildConfig.VERSION_CODE,
                currentVersionName = BuildConfig.VERSION_NAME,
                updateVersionCode = 0,
                updateVersionName = "",
                releasedAt = 0L,
                releaseNotes = "",
                validSignerCount = 0,
                signerIds = emptyList(),
                artifactFileName = "",
                artifactSize = 0L,
                artifactSha256 = "",
                dismissedVersion = 0,
                isChecking = true
            )
            state.copy(updateInfo = cur.copy(dismissedVersion = 0, isChecking = true))
        }
        host.scope.launch(Dispatchers.IO) {
            try {
                host.app.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                    .edit()
                    .remove("last_dismissed_version")
                    .remove("installing_version")
                    .apply()
                eng.checkForUpdates()
                for (attempt in 0 until 6) {
                    delay(500)
                    val st = eng.updateStatusJSON
                    val found = try {
                        JSONObject(st).optBoolean("has_update", false)
                    } catch (_: Exception) {
                        false
                    }
                    withContext(Dispatchers.Main) {
                        parseUpdateStatusJSON(st)
                    }
                    if (found) break
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Check for updates error: ${e.message}")
            } finally {
                isManualChecking = false
                withContext(Dispatchers.Main) {
                    host.uiState.update { state ->
                        val cur = state.updateInfo ?: return@update state
                        if (!cur.isChecking) state
                        else state.copy(updateInfo = cur.copy(isChecking = false))
                    }
                }
            }
        }
    }

    override fun dismissUpdate(versionCode: Int) {
        host.scope.launch(Dispatchers.IO) {
            try {
                host.app.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                    .edit()
                    .putInt("last_dismissed_version", versionCode)
                    .apply()
                val eng = host.requireOrGetEngine()
                eng?.dismissUpdate(versionCode.toLong())
                cancelUpdateSystemNotification(host.app)
                host.uiState.update {
                    it.copy(updateInfo = it.updateInfo?.copy(dismissedVersion = versionCode))
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Dismiss update error: ${e.message}")
            }
        }
    }

    override fun downloadAndInstallUpdate(context: Context) {
        if (isInstallingUpdate) {
            Log.i("NostrGoldED", "downloadAndInstallUpdate is already running, skipping duplicate invocation")
            return
        }
        isInstallingUpdate = true
        cancelUpdateSystemNotification(context)
        host.uiState.update {
            it.copy(
                updateDownloadProgress = 0,
                updateDownloadStatus = context.getString(R.string.update_starting_download)
            )
        }
        val targetVersionCode = host.uiState.value.updateInfo?.updateVersionCode ?: 0

        if (targetVersionCode > 0) {
            context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                .edit()
                .putInt("installing_version", targetVersionCode)
                .apply()
        }

        host.scope.launch(Dispatchers.IO) {
            org.nostr.golded.service.NostrCoreForegroundService.instance?.acquireUpdateLocks()
            try {
                val eng = host.requireOrGetEngine()
                    ?: throw IllegalStateException("Engine not available")
                try {
                    eng.setCurrentAppVersion(BuildConfig.VERSION_CODE.toLong(), BuildConfig.VERSION_NAME)
                    eng.setUpdateListener(this@UpdaterSubViewModel)
                } catch (_: Throwable) {}

                val updatesDir = File(context.filesDir, "updates")
                if (!updatesDir.exists()) updatesDir.mkdirs()

                val existingApks = updatesDir.listFiles { _, name -> name.endsWith(".apk") } ?: emptyArray()
                var matchingStagedApk: File? = null
                for (f in existingApks) {
                    val pi = context.packageManager.getPackageArchiveInfo(f.absolutePath, 0)
                    val archiveCode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                        pi?.longVersionCode ?: -1L
                    } else {
                        @Suppress("DEPRECATION")
                        pi?.versionCode?.toLong() ?: -1L
                    }
                    if (targetVersionCode > 0 && archiveCode == targetVersionCode.toLong() && f.length() > 1000000L) {
                        matchingStagedApk = f
                    } else {
                        try { f.delete() } catch (_: Throwable) {}
                    }
                }

                val stagedPath = if (matchingStagedApk != null) {
                    Log.i("NostrGoldED", "Reusing valid cached APK for build $targetVersionCode at ${matchingStagedApk.absolutePath}")
                    matchingStagedApk.absolutePath
                } else {
                    host.uiState.update {
                        it.copy(
                            updateDownloadProgress = 0,
                            updateDownloadStatus = context.getString(R.string.update_starting_download)
                        )
                    }
                    eng.downloadAndStageUpdate(updatesDir.absolutePath)
                }

                withContext(Dispatchers.Main) {
                    val apkFile = File(stagedPath)
                    if (apkFile.exists() && apkFile.length() > 0) {
                        if (!host.isAppInForeground || org.nostr.golded.service.NostrCoreForegroundService.isScreenOff) {
                            Log.i("NostrGoldED", "APK staged while backgrounded/screen-off; deferring installer launch until resume: $stagedPath")
                            context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                                .edit()
                                .putBoolean("waiting_for_foreground_install", true)
                                .putString("pending_staged_apk", stagedPath)
                                .putInt("installing_version", targetVersionCode)
                                .apply()
                            host.uiState.update {
                                it.copy(
                                    updateDownloadProgress = -1,
                                    updateDownloadStatus = context.getString(R.string.update_launching_installer),
                                    stagedApkPath = stagedPath
                                )
                            }
                            return@withContext
                        }

                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !context.packageManager.canRequestPackageInstalls()) {
                            context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                                .edit()
                                .putBoolean("waiting_for_install_permission", true)
                                .putString("pending_staged_apk", stagedPath)
                                .putInt("installing_version", targetVersionCode)
                                .apply()

                            onInstallPermissionCheckFailed(context)

                            val manageIntent = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES).apply {
                                data = Uri.parse("package:${context.packageName}")
                                if (context !is android.app.Activity) {
                                    flags = Intent.FLAG_ACTIVITY_NEW_TASK
                                }
                            }
                            context.startActivity(manageIntent)
                            return@withContext
                        }

                        context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                            .edit()
                            .remove("waiting_for_install_permission")
                            .remove("waiting_for_foreground_install")
                            .remove("pending_staged_apk")
                            .apply()
                        clearStagedApkPath()

                        installStagedApk(context, apkFile)
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Failed to download/install update: ${e.message}", e)
                context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                    .edit()
                    .remove("installing_version")
                    .apply()

                val isMirrorsUnavailable = e.message?.contains("mirrors and Nostr relays unavailable", ignoreCase = true) == true
                    || e.message?.contains("all download mirrors", ignoreCase = true) == true
                val cleanMsg = if (isMirrorsUnavailable) {
                    context.getString(R.string.update_error_mirrors_unavailable)
                } else {
                    "Error: ${e.message}"
                }

                host.uiState.update {
                    it.copy(
                        updateDownloadProgress = -1,
                        updateDownloadStatus = cleanMsg
                    )
                }
            } finally {
                org.nostr.golded.service.NostrCoreForegroundService.instance?.releaseUpdateLocks()
                isInstallingUpdate = false
            }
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

    override fun installStagedApk(context: Context, apkFile: File): Boolean {
        val stagedPath = apkFile.absolutePath
        fallbackActionViewTried = false
        try {
            context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                .edit()
                .remove("last_install_error")
                .remove("fallback_action_view_ts")
                .apply()
        } catch (_: Throwable) {}
        host.uiState.update {
            it.copy(
                stagedApkPath = stagedPath,
                updateDownloadProgress = -1,
                updateDownloadStatus = null
            )
        }
        val launched = installPackageViaSession(context, apkFile) || launchPackageInstaller(context, apkFile)
        if (!launched) {
            host.uiState.update {
                it.copy(
                    stagedApkPath = stagedPath,
                    updateDownloadProgress = -1,
                    updateDownloadStatus = "Failed to open system installer"
                )
            }
        }
        return launched
    }

    override fun onInstallPermissionCheckFailed(context: Context) {
        host.uiState.update {
            it.copy(
                updateDownloadProgress = -1,
                updateDownloadStatus = context.getString(R.string.update_allow_unknown_sources)
            )
        }
    }

    override fun clearStagedApkPath() {
        host.uiState.update { it.copy(stagedApkPath = null) }
        try {
            host.app.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                .edit()
                .remove("pending_staged_apk")
                .apply()
        } catch (_: Throwable) {}
    }

    override fun clearUpdateError() {
        host.uiState.update { it.copy(updateDownloadStatus = null) }
        try {
            host.app.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                .edit()
                .remove("last_install_error")
                .apply()
        } catch (_: Throwable) {}
    }
}
