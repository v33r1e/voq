package org.nostr.golded.service

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.PowerManager
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import androidx.core.app.NotificationCompat
import org.nostr.golded.BuildConfig
import org.nostr.golded.MainActivity
import org.nostr.golded.R
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.ui.IncomingCallActivity

object CallNotificationHelper {
    const val CALL_CHANNEL_ID = "nostr_golded_call_v8_ringing"
    const val CALL_NOTIFICATION_ID = 201
    val ACTION_ACCEPT_CALL = "${BuildConfig.APPLICATION_ID}.ACTION_ACCEPT_CALL"
    val ACTION_DECLINE_CALL = "${BuildConfig.APPLICATION_ID}.ACTION_DECLINE_CALL"

    private var vibrator: Vibrator? = null
    private var wakeLock: PowerManager.WakeLock? = null
    @Volatile private var isRinging = false

    fun stopVibration(context: Context) {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                val vm = context.getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as? VibratorManager
                vm?.cancel()
                vm?.defaultVibrator?.cancel()
            }
            val v = context.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
            v?.cancel()
            vibrator?.cancel()
            vibrator = null
        } catch (_: Throwable) {}
    }

    fun getCallSoundUri(context: Context): android.net.Uri {
        return try {
            android.net.Uri.parse("android.resource://${context.packageName}/${org.nostr.golded.R.raw.ringtone}")
        } catch (_: Exception) {
            android.media.RingtoneManager.getDefaultUri(android.media.RingtoneManager.TYPE_RINGTONE)
                ?: android.media.RingtoneManager.getDefaultUri(android.media.RingtoneManager.TYPE_NOTIFICATION)
        }
    }

    fun createCallNotificationChannel(context: Context) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val manager = context.getSystemService(NotificationManager::class.java) ?: return

            // Explicitly remove old channel IDs
            try {
                manager.deleteNotificationChannel("nostr_golded_calls_channel")
                manager.deleteNotificationChannel("nostr_golded_calls_channel_v2")
                manager.deleteNotificationChannel("nostr_golded_call_v3_silent")
                manager.deleteNotificationChannel("nostr_golded_call_v4_silent")
                manager.deleteNotificationChannel("nostr_golded_call_v5_silent")
                manager.deleteNotificationChannel("nostr_golded_call_v6_lockscreen")
                manager.deleteNotificationChannel("nostr_golded_call_v7_lockscreen")
            } catch (_: Exception) {}

            val soundUri = getCallSoundUri(context)
            val audioAttributes = android.media.AudioAttributes.Builder()
                .setContentType(android.media.AudioAttributes.CONTENT_TYPE_SONIFICATION)
                .setUsage(android.media.AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                .build()

            val channel = NotificationChannel(
                CALL_CHANNEL_ID,
                "Voice calls (L/33/ Calls)",
                NotificationManager.IMPORTANCE_HIGH
            ).apply {
                description = "Incoming encrypted voice calls L/33/ · Sovereign Mesh"
                setSound(soundUri, audioAttributes)
                enableVibration(true) // Required by Android OS to classify notification as active/noisy for FullScreenIntent!
                vibrationPattern = longArrayOf(0, 1000, 1000)
                lockscreenVisibility = NotificationCompat.VISIBILITY_PUBLIC
                setShowBadge(true)
                setBypassDnd(true)
            }
            manager.createNotificationChannel(channel)
        }
    }

    fun showIncomingCallNotification(context: Context, callerNick: String, callMode: String, callerPK: String = "", isPQC: Boolean = false) {
        createCallNotificationChannel(context)

        // Cancel any lingering vibrations before initiating a new call alert
        stopVibration(context)
        isRinging = true

        // 1. Force the physical screen on (Full WakeLock with ACQUIRE_CAUSES_WAKEUP)
        try {
            val powerManager = context.getSystemService(Context.POWER_SERVICE) as? PowerManager
            if (powerManager != null) {
                @Suppress("DEPRECATION")
                val flags = PowerManager.FULL_WAKE_LOCK or
                        PowerManager.SCREEN_BRIGHT_WAKE_LOCK or
                        PowerManager.ACQUIRE_CAUSES_WAKEUP or
                        PowerManager.ON_AFTER_RELEASE
                wakeLock = powerManager.newWakeLock(flags, "nostr_golded:incoming_call_screen_wake").apply {
                    setReferenceCounted(false)
                    acquire(30000L) // Keep screen awake up to 30 seconds while ringing
                }
            }
        } catch (e: Exception) {
            android.util.Log.w("NostrGoldED", "WakeLock error: ${e.message}")
        }

        // 2. Play Custom Ringtone exclusively via CyberSoundFX (MP3 or cyber synth)
        try {
            CyberSoundFX.startIncomingCallLoop(context)
        } catch (e: Exception) {
            android.util.Log.w("NostrGoldED", "Custom Ringtone error: ${e.message}")
        }

        // 3. Start Vibrator
        try {
            vibrator = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                val vm = context.getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as? VibratorManager
                vm?.defaultVibrator
            } else {
                @Suppress("DEPRECATION")
                context.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
            }
            val pattern = longArrayOf(0, 1000, 1000)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                vibrator?.vibrate(VibrationEffect.createWaveform(pattern, 0))
            } else {
                @Suppress("DEPRECATION")
                vibrator?.vibrate(pattern, 0)
            }
        } catch (e: Exception) {
            android.util.Log.w("NostrGoldED", "Vibrator error: ${e.message}")
        }

        // 4. Build FullScreen Intent targeting dedicated IncomingCallActivity for Lockscreen display
        val fullScreenIntent = Intent(context, IncomingCallActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or
                    Intent.FLAG_ACTIVITY_SINGLE_TOP or
                    Intent.FLAG_ACTIVITY_CLEAR_TOP
            putExtra("EXTRA_INCOMING_CALL", true)
            putExtra("EXTRA_CALLER_NICK", callerNick)
            putExtra("EXTRA_CALLER_PK", callerPK)
            putExtra("EXTRA_CALL_MODE", callMode)
            putExtra("EXTRA_IS_PQC", isPQC)
        }
        val fullScreenPendingIntent = PendingIntent.getActivity(
            context,
            100,
            fullScreenIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        val acceptIntent = Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or
                    Intent.FLAG_ACTIVITY_SINGLE_TOP or
                    Intent.FLAG_ACTIVITY_CLEAR_TOP
            action = ACTION_ACCEPT_CALL
            putExtra("EXTRA_CALLER_NICK", callerNick)
            putExtra("EXTRA_CALLER_PK", callerPK)
        }
        val acceptPendingIntent = PendingIntent.getActivity(
            context,
            101,
            acceptIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        val declineIntent = Intent(context, NostrCoreForegroundService::class.java).apply {
            action = ACTION_DECLINE_CALL
        }
        val declinePendingIntent = PendingIntent.getService(
            context,
            102,
            declineIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        val modeLabel = when (callMode) {
            "relay" -> "🌐 Nostr Relays"
            "tor" -> "🧅 Tor Onion"
            else -> "⚡ P2P Direct"
        }
        val pqcPrefix = if (isPQC) "⚛️ [PQC] " else ""
        val cipherLabel = if (isPQC) "ML-KEM-768 Hybrid" else "Encrypted call"

        val soundUri = getCallSoundUri(context)
        val notification = NotificationCompat.Builder(context, CALL_CHANNEL_ID)
            .setContentTitle("📞 ${pqcPrefix}Incoming call: $callerNick")
            .setContentText("L/33/ · $modeLabel · $cipherLabel")
            .setSmallIcon(android.R.drawable.stat_sys_phone_call)
            .setPriority(NotificationCompat.PRIORITY_MAX)
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .setSound(soundUri)
            .setFullScreenIntent(fullScreenPendingIntent, true)
            .setContentIntent(fullScreenPendingIntent)
            .setVibrate(longArrayOf(0, 1000, 1000))
            .setOngoing(true)
            .setAutoCancel(false)
            .addAction(android.R.drawable.ic_menu_close_clear_cancel, context.getString(R.string.call_decline_btn), declinePendingIntent)
            .addAction(android.R.drawable.ic_menu_call, context.getString(R.string.call_accept_btn), acceptPendingIntent)
            .build()

        val manager = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager
        manager?.notify(CALL_NOTIFICATION_ID, notification)

        // 5. Directly start IncomingCallActivity over Lockscreen
        try {
            context.startActivity(fullScreenIntent)
        } catch (e: Exception) {
            android.util.Log.w("NostrGoldED", "startActivity over lockscreen error: ${e.message}")
        }
    }

    fun dismissIncomingCallNotification(context: Context) {
        isRinging = false
        // Dismiss dedicated lockscreen activity
        try {
            IncomingCallActivity.dismiss()
        } catch (_: Exception) {}

        // Stop custom ringtone loop cleanly
        try {
            CyberSoundFX.stopIncomingCallLoop()
        } catch (_: Exception) {}

        stopVibration(context)

        try {
            if (wakeLock?.isHeld == true) {
                wakeLock?.release()
            }
            wakeLock = null
        } catch (_: Exception) {}

        try {
            val manager = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager
            manager?.cancel(CALL_NOTIFICATION_ID)
        } catch (_: Exception) {}
    }
}
