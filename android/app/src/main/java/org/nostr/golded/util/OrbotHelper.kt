package org.nostr.golded.util

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build

object OrbotHelper {
    const val ORBOT_PACKAGE = "org.torproject.android"

    fun isOrbotInstalled(context: Context): Boolean {
        return try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                context.packageManager.getPackageInfo(
                    ORBOT_PACKAGE,
                    PackageManager.PackageInfoFlags.of(0)
                )
            } else {
                @Suppress("DEPRECATION")
                context.packageManager.getPackageInfo(ORBOT_PACKAGE, 0)
            }
            true
        } catch (_: Exception) {
            false
        }
    }

    fun launchOrbot(context: Context): Boolean {
        return try {
            val launchIntent = context.packageManager.getLaunchIntentForPackage(ORBOT_PACKAGE)
                ?: return false
            launchIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            context.startActivity(launchIntent)
            true
        } catch (_: Exception) {
            false
        }
    }
}
