package org.nostr.golded.service

import android.app.*
import android.content.Context
import android.content.Intent
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import androidx.core.app.NotificationCompat
import org.nostr.golded.MainActivity

class VoiceCallForegroundService : Service() {

    companion object {
        const val CHANNEL_ID = "nostr_golded_call_channel"
        const val NOTIFICATION_ID = 101

        private var wakeLock: PowerManager.WakeLock? = null
        private var wifiLock: WifiManager.WifiLock? = null

        fun startService(context: Context, peerNick: String) {
            try {
                val intent = Intent(context, VoiceCallForegroundService::class.java).apply {
                    putExtra("PEER_NICK", peerNick)
                }
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    context.startForegroundService(intent)
                } else {
                    context.startService(intent)
                }
            } catch (e: Throwable) {
                Log.w("VoiceCallService", "Failed to start VoiceCallForegroundService: ${e.message}")
            }
        }

        fun stopService(context: Context) {
            try {
                val intent = Intent(context, VoiceCallForegroundService::class.java)
                context.stopService(intent)
            } catch (e: Throwable) {
                Log.w("VoiceCallService", "Failed to stop VoiceCallForegroundService: ${e.message}")
            }
        }
    }

    override fun onCreate() {
        super.onCreate()
        createNotificationChannel()

        // 1. Acquire partial wake lock so CPU never sleeps while streaming voice
        try {
            val powerManager = getSystemService(Context.POWER_SERVICE) as? PowerManager
            if (wakeLock == null) {
                wakeLock = powerManager?.newWakeLock(
                    PowerManager.PARTIAL_WAKE_LOCK,
                    "NostrGoldED::VoiceCallWakeLock"
                )?.apply {
                    setReferenceCounted(false)
                    acquire(2 * 60 * 60 * 1000L) // 2 hours safety timeout
                }
                Log.d("VoiceCallService", "VoiceCall partial WakeLock acquired")
            }
        } catch (e: Throwable) {
            Log.w("VoiceCallService", "WakeLock acquire warning: ${e.message}")
        }

        // 2. Acquire High-Performance / Low-Latency Wi-Fi lock to eliminate jitter and packet drops
        try {
            val wifiManager = applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
            if (wifiLock == null) {
                val wifiMode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                } else {
                    @Suppress("DEPRECATION")
                    WifiManager.WIFI_MODE_FULL_HIGH_PERF
                }
                wifiLock = wifiManager?.createWifiLock(wifiMode, "NostrGoldED::VoiceCallWifiLock")?.apply {
                    setReferenceCounted(false)
                    acquire()
                }
                Log.d("VoiceCallService", "VoiceCall low-latency WifiLock acquired")
            }
        } catch (e: Throwable) {
            Log.w("VoiceCallService", "WifiLock acquire warning: ${e.message}")
        }

        // Guarantee startForeground is called immediately upon service creation
        try {
            val initialNotification = buildNotification("Connecting...")
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                startForeground(
                    NOTIFICATION_ID,
                    initialNotification,
                    android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE or android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                )
            } else {
                startForeground(NOTIFICATION_ID, initialNotification)
            }
        } catch (e: Throwable) {
            Log.w("VoiceCallService", "startForeground in onCreate error: ${e.message}")
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val peerNick = intent?.getStringExtra("PEER_NICK") ?: "Peer"
        try {
            val notification = buildNotification(peerNick)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                startForeground(
                    NOTIFICATION_ID,
                    notification,
                    android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE or android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                )
            } else {
                startForeground(NOTIFICATION_ID, notification)
            }
        } catch (e: Throwable) {
            Log.w("VoiceCallService", "startForeground in onStartCommand error: ${e.message}")
        }
        return START_NOT_STICKY
    }

    private fun buildNotification(peerNick: String): Notification {
        val pendingIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE
        )

        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle("🔒 Nostr Encrypted Call")
            .setContentText("Call with $peerNick (16kHz Linear PCM · AES-256-GCM)")
            .setSmallIcon(android.R.drawable.ic_menu_call)
            .setContentIntent(pendingIntent)
            .setOngoing(true)
            .build()
    }

    override fun onDestroy() {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                stopForeground(STOP_FOREGROUND_REMOVE)
            } else {
                @Suppress("DEPRECATION")
                stopForeground(true)
            }
            val manager = getSystemService(NotificationManager::class.java)
            manager?.cancel(NOTIFICATION_ID)
        } catch (_: Throwable) {}

        try {
            if (wakeLock?.isHeld == true) {
                wakeLock?.release()
                Log.d("VoiceCallService", "VoiceCall WakeLock released")
            }
            wakeLock = null
        } catch (_: Throwable) {}

        try {
            if (wifiLock?.isHeld == true) {
                wifiLock?.release()
                Log.d("VoiceCallService", "VoiceCall WifiLock released")
            }
            wifiLock = null
        } catch (_: Throwable) {}

        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun createNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val channel = NotificationChannel(
                CHANNEL_ID,
                "P2P voice calls",
                NotificationManager.IMPORTANCE_LOW
            ).apply {
                description = "Background audio stream and Tor encryption service"
            }
            val manager = getSystemService(NotificationManager::class.java)
            manager?.createNotificationChannel(channel)
        }
    }
}
