package org.nostr.golded.service

import android.Manifest
import android.app.*
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import org.nostr.golded.MainActivity

class VoiceCallForegroundService : Service() {

    companion object {
        const val CHANNEL_ID = "nostr_golded_call_channel"
        const val NOTIFICATION_ID = 101

        private val mainHandler = Handler(Looper.getMainLooper())
        private val lock = Any()

        @Volatile
        private var instance: VoiceCallForegroundService? = null
        @Volatile
        private var startRequested: Boolean = false
        @Volatile
        private var hasEnteredForeground: Boolean = false
        @Volatile
        private var onStartCommandCompleted: Boolean = false
        @Volatile
        private var lastStartId: Int = -1
        @Volatile
        private var pendingStop: Boolean = false

        private var wakeLock: PowerManager.WakeLock? = null
        private var wifiLock: WifiManager.WifiLock? = null

        fun startService(context: Context, peerNick: String) {
            val appCtx = context.applicationContext ?: context
            val existing: VoiceCallForegroundService?
            val shouldStartForeground: Boolean
            synchronized(lock) {
                pendingStop = false
                existing = instance
                if (existing != null && hasEnteredForeground) {
                    shouldStartForeground = false
                } else if (startRequested) {
                    // startForegroundService() is already in flight on main looper — avoid stacking
                    // duplicate foreground-promise tokens that race with stopService().
                    shouldStartForeground = false
                } else {
                    startRequested = true
                    onStartCommandCompleted = false
                    shouldStartForeground = true
                }
            }

            if (existing != null && hasEnteredForeground) {
                existing.updateNotification(peerNick)
                return
            }
            if (!shouldStartForeground) {
                return
            }

            try {
                val intent = Intent(appCtx, VoiceCallForegroundService::class.java).apply {
                    putExtra("PEER_NICK", peerNick)
                }
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    appCtx.startForegroundService(intent)
                } else {
                    appCtx.startService(intent)
                }
            } catch (e: Throwable) {
                synchronized(lock) {
                    startRequested = false
                }
                Log.w("VoiceCallService", "Failed to start VoiceCallForegroundService: ${e.message}")
            }
        }

        fun stopService(context: Context) {
            val existing: VoiceCallForegroundService?
            val canStopNow: Boolean
            val targetStartId: Int
            synchronized(lock) {
                pendingStop = true
                existing = instance
                canStopNow = existing != null && (hasEnteredForeground || onStartCommandCompleted)
                targetStartId = lastStartId
            }

            if (canStopNow && existing != null) {
                mainHandler.post {
                    val shouldStillStop = synchronized(lock) { pendingStop }
                    if (shouldStillStop) {
                        existing.stopSelfSafely(targetStartId)
                    }
                }
            }
            // If startForegroundService() is still in flight (existing == null || (!hasEnteredForeground && !onStartCommandCompleted)),
            // do NOT call context.stopService() yet — doing so on Android 12-16 destroys the service
            // before startForeground() executes and triggers ForegroundServiceDidNotStartInTimeException.
            // Instead, onStartCommand() checks pendingStop right AFTER promoteToForeground() runs and
            // stops cleanly with its startId.
        }
    }

    override fun onCreate() {
        super.onCreate()
        synchronized(lock) {
            instance = this
        }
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
        promoteToForeground("Connecting...")
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val peerNick = intent?.getStringExtra("PEER_NICK") ?: "Peer"
        val promoted = promoteToForeground(peerNick)

        val shouldStopNow = synchronized(lock) {
            lastStartId = startId
            onStartCommandCompleted = true
            if (!promoted && !hasEnteredForeground) {
                // Prevent permanent wedge and wakeLock/wifiLock leak when Android rejects startForeground().
                startRequested = false
                pendingStop = true
            }
            pendingStop
        }
        if (shouldStopNow) {
            stopSelfSafely(startId)
        }
        return START_NOT_STICKY
    }

    private fun promoteToForeground(peerNick: String): Boolean {
        val notification = buildNotification(peerNick)
        val hasMicPerm = ContextCompat.checkSelfPermission(
            this,
            Manifest.permission.RECORD_AUDIO
        ) == PackageManager.PERMISSION_GRANTED

        var succeeded = false
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val primaryType = if (hasMicPerm) {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE or ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
            } else {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
            }
            try {
                startForeground(NOTIFICATION_ID, notification, primaryType)
                succeeded = true
            } catch (e: Throwable) {
                Log.w("VoiceCallService", "startForeground(type=$primaryType) failed: ${e.message}; falling back to DATA_SYNC")
                if (primaryType != ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC) {
                    try {
                        startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
                        succeeded = true
                    } catch (e2: Throwable) {
                        Log.w("VoiceCallService", "startForeground(DATA_SYNC) fallback failed: ${e2.message}")
                    }
                }
            }
        }
        if (!succeeded) {
            try {
                startForeground(NOTIFICATION_ID, notification)
                succeeded = true
            } catch (e: Throwable) {
                Log.w("VoiceCallService", "startForeground fallback error: ${e.message}")
            }
        }
        if (succeeded) {
            synchronized(lock) {
                hasEnteredForeground = true
            }
        }
        return succeeded
    }

    private fun updateNotification(peerNick: String) {
        try {
            val manager = getSystemService(NotificationManager::class.java)
            manager?.notify(NOTIFICATION_ID, buildNotification(peerNick))
        } catch (e: Throwable) {
            Log.w("VoiceCallService", "updateNotification warning: ${e.message}")
        }
    }

    private fun stopSelfSafely(targetStartId: Int) {
        val effectiveStartId: Int
        synchronized(lock) {
            if (!pendingStop) return
            if (targetStartId > 0 && lastStartId > targetStartId) return
            hasEnteredForeground = false
            startRequested = false
            onStartCommandCompleted = false
            effectiveStartId = if (targetStartId > 0) targetStartId else lastStartId
        }
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                stopForeground(STOP_FOREGROUND_REMOVE)
            } else {
                @Suppress("DEPRECATION")
                stopForeground(true)
            }
        } catch (_: Throwable) {}
        try {
            if (effectiveStartId > 0) {
                stopSelf(effectiveStartId)
            } else {
                stopSelf()
            }
        } catch (_: Throwable) {}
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
        synchronized(lock) {
            if (instance === this) {
                instance = null
            }
            startRequested = false
            hasEnteredForeground = false
            onStartCommandCompleted = false
            lastStartId = -1
        }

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
