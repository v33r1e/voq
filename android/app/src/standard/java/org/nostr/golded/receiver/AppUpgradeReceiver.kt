package org.nostr.golded.receiver

import android.app.ActivityOptions
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import android.util.Log
import androidx.core.app.NotificationCompat
import org.nostr.golded.BuildConfig
import org.nostr.golded.R

/**
 * AppUpgradeReceiver handles:
 * 1. PackageInstaller session callbacks (ACTION_INSTALL_STATUS) to prompt user confirmation.
 * 2. Automatic relaunch of Nostr GoldED when an in-app APK upgrade finishes (ACTION_MY_PACKAGE_REPLACED).
 */
class AppUpgradeReceiver : BroadcastReceiver() {
    companion object {
        val ACTION_INSTALL_STATUS = "${BuildConfig.APPLICATION_ID}.ACTION_INSTALL_STATUS"
    }

    override fun onReceive(context: Context, intent: Intent?) {
        val action = intent?.action ?: return
        Log.i("NostrGoldED", "AppUpgradeReceiver received action: $action")

        if (action == ACTION_INSTALL_STATUS) {
            val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
            val message = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
            Log.i("NostrGoldED", "PackageInstaller install status: $status ($message)")

            when (status) {
                PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                    // System prompt required: user needs to confirm the installation dialog
                    val confirmIntent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                        intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
                    } else {
                        @Suppress("DEPRECATION")
                        intent.getParcelableExtra(Intent.EXTRA_INTENT)
                    }
                    if (confirmIntent != null) {
                        confirmIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                        try {
                            val options = if (Build.VERSION.SDK_INT >= 34) {
                                ActivityOptions.makeBasic().apply {
                                    setPendingIntentBackgroundActivityStartMode(
                                        ActivityOptions.MODE_BACKGROUND_ACTIVITY_START_ALLOWED
                                    )
                                }.toBundle()
                            } else null
                            context.startActivity(confirmIntent, options)
                        } catch (e: Exception) {
                            Log.e("NostrGoldED", "Failed to start user action confirmation intent: ${e.message}", e)
                        }
                    }
                }
                PackageInstaller.STATUS_SUCCESS -> {
                    Log.i("NostrGoldED", "Package installed successfully via Session API!")
                    cleanupUpdateState(context)
                }
                else -> {
                    Log.e("NostrGoldED", "PackageInstaller session failed with status $status: $message")
                    val humanReason = formatInstallFailure(status, message)
                    val isPermDenied = message?.contains("Permission Denied", ignoreCase = true) == true ||
                        message?.contains("INSTALL_FAILED_INTERNAL_ERROR", ignoreCase = true) == true
                    try {
                        val editor = context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                            .edit()
                            .putString("last_install_error", humanReason)
                        if (isPermDenied) {
                            editor.putLong("fallback_action_view_ts", System.currentTimeMillis())
                        }
                        editor.apply()
                    } catch (_: Throwable) {}
                }
            }
            return
        }

        if (action == Intent.ACTION_MY_PACKAGE_REPLACED) {
            Log.i("NostrGoldED", "App upgraded successfully (ACTION_MY_PACKAGE_REPLACED received)! Auto-restarting application.")
            cleanupUpdateState(context)
            try {
                val launchIntent = context.packageManager.getLaunchIntentForPackage(context.packageName)?.apply {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
                    putExtra("EXTRA_APP_JUST_UPDATED", true)
                }
                if (launchIntent != null) {
                    val pendingIntent = PendingIntent.getActivity(
                        context,
                        0,
                        launchIntent,
                        PendingIntent.FLAG_UPDATE_CURRENT or (if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) PendingIntent.FLAG_IMMUTABLE else 0)
                    )

                    // Post high-priority notification with fullScreenIntent so Android allows immediate foregrounding
                    val channelId = "app_updates"
                    val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && nm != null) {
                        val ch = NotificationChannel(
                            channelId,
                            "App Updates",
                            NotificationManager.IMPORTANCE_HIGH
                        ).apply {
                            description = "Nostr GoldED upgrade notifications"
                            enableLights(true)
                            enableVibration(true)
                        }
                        nm.createNotificationChannel(ch)
                    }

                    if (nm != null) {
                        val notif = NotificationCompat.Builder(context, channelId)
                            .setSmallIcon(R.drawable.ic_launcher_foreground)
                            .setContentTitle("Nostr GoldED")
                            .setContentText("Application updated successfully. Tap to open.")
                            .setPriority(NotificationCompat.PRIORITY_HIGH)
                            .setFullScreenIntent(pendingIntent, true)
                            .setContentIntent(pendingIntent)
                            .setAutoCancel(true)
                            .build()
                        nm.notify(9901, notif)
                    }

                    try {
                        val options = if (Build.VERSION.SDK_INT >= 34) {
                            ActivityOptions.makeBasic().apply {
                                setPendingIntentBackgroundActivityStartMode(
                                    ActivityOptions.MODE_BACKGROUND_ACTIVITY_START_ALLOWED
                                )
                            }.toBundle()
                        } else null
                        context.startActivity(launchIntent, options)
                    } catch (_: Throwable) {
                        context.startActivity(launchIntent)
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Failed to auto-restart app after upgrade: ${e.message}", e)
            }
        }
    }

    private fun formatInstallFailure(status: Int, rawMessage: String?): String {
        val detail = rawMessage?.trim().orEmpty()
        val detailSuffix = if (detail.isNotEmpty()) "\nSystem code: $detail" else ""
        if (detail.contains("Permission Denied", ignoreCase = true) ||
            detail.contains("INSTALL_FAILED_INTERNAL_ERROR", ignoreCase = true)
        ) {
            return "System (often MIUI / HyperOS on Xiaomi) blocked session installation (Permission Denied).$detailSuffix\n\nAllow unknown sources in Settings or tap Save APK and install manually."
        }
        return when (status) {
            PackageInstaller.STATUS_FAILURE_CONFLICT ->
                "Failed to install update: signature or version conflict.$detailSuffix\n\nUninstall the existing build or tap Save APK to install manually."
            PackageInstaller.STATUS_FAILURE_STORAGE ->
                "Insufficient storage space to install update.$detailSuffix\n\nFree up storage space and tap Retry."
            PackageInstaller.STATUS_FAILURE_INCOMPATIBLE ->
                "Update package is incompatible with this device or Android version.$detailSuffix\n\nDownload a build matching your device architecture."
            PackageInstaller.STATUS_FAILURE_INVALID ->
                "Downloaded APK is corrupted or incomplete.$detailSuffix\n\nWhat to do: tap Retry to download the package again."
            PackageInstaller.STATUS_FAILURE_BLOCKED ->
                "Installation blocked by system or security policy.$detailSuffix\n\nAllow unknown sources or tap Save APK."
            PackageInstaller.STATUS_FAILURE_ABORTED ->
                "Installation cancelled. Tap Retry to start installation again."
            else ->
                "Failed to install update (code $status).$detailSuffix\n\nTap Retry or save the APK and install manually."
        }
    }

    private fun cleanupUpdateState(context: Context) {
        try {
            val prefs = context.getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
            val staged = prefs.getString("pending_staged_apk", null)
            prefs.edit()
                .remove("waiting_for_install_permission")
                .remove("pending_staged_apk")
                .remove("installing_version")
                .remove("last_install_error")
                .remove("fallback_action_view_ts")
                .apply()
            if (!staged.isNullOrBlank()) {
                val f = java.io.File(staged)
                if (f.exists()) f.delete()
            }
            val updatesDir = java.io.File(context.filesDir, "updates")
            if (updatesDir.exists()) {
                updatesDir.listFiles()?.forEach { it.delete() }
            }
            try {
                mobile.Mobile.advanceUpdateSince(System.currentTimeMillis() / 1000L)
            } catch (_: Throwable) {}
        } catch (e: Exception) {
            Log.w("NostrGoldED", "cleanupUpdateState error: ${e.message}")
        }
    }
}
