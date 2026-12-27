package org.nostr.golded.service

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import androidx.core.app.NotificationCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import mobile.EventListener
import mobile.Mobile
import org.nostr.golded.MainActivity

class NostrCoreForegroundService : Service() {

    companion object {
        const val CHANNEL_ID = "nostr_golded_core_channel"
        const val NOTIFICATION_ID = 102
        const val ACTION_CANCEL_TRANSFER = "org.nostr.golded.ACTION_CANCEL_TRANSFER"
        const val EXTRA_TRANSFER_SESSION_ID = "EXTRA_TRANSFER_SESSION_ID"

        var instance: NostrCoreForegroundService? = null
            private set

        @Volatile
        var isScreenOff: Boolean = false
            private set

        fun startService(context: Context, profileNick: String, networkName: String, networkKey: String = "") {
            val intent = Intent(context, NostrCoreForegroundService::class.java).apply {
                putExtra("PROFILE_NICK", profileNick)
                putExtra("NETWORK_NAME", networkName)
                putExtra("NETWORK_KEY", networkKey)
            }
            try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    try {
                        context.startForegroundService(intent)
                    } catch (e: Throwable) {
                        context.startService(intent)
                    }
                } else {
                    context.startService(intent)
                }
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "Could not start NostrCoreForegroundService: ${e.message}")
            }
        }

        fun stopService(context: Context) {
            try {
                val intent = Intent(context, NostrCoreForegroundService::class.java)
                context.stopService(intent)
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Could not stop NostrCoreForegroundService: ${e.message}")
            }
        }
    }

    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var transferWakeLock: PowerManager.WakeLock? = null
    private var transferWifiLock: WifiManager.WifiLock? = null
    private var updateWakeLock: PowerManager.WakeLock? = null
    private var updateWifiLock: WifiManager.WifiLock? = null
    private var screenReceiver: BroadcastReceiver? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private var backgroundListener: EventListener? = null
    @Volatile private var activeNetworkHandle: Long? = null
    @Volatile private var networkWasLost: Boolean = false

    override fun onCreate() {
        super.onCreate()
        instance = this
        createNotificationChannel()
        CallNotificationHelper.createCallNotificationChannel(this)

        try {
            val dbKey = org.nostr.golded.security.BiometricKeyManager.getOrGenerateDatabaseKey(this)
            if (dbKey.isNotBlank()) {
                Mobile.setDatabaseKey(dbKey)
                Mobile.getEngine()?.setDatabaseKey(dbKey)
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Service key init notice: ${e.message}")
        }

        val bgListener = BackgroundEventListener(this)
        backgroundListener = bgListener
        try {
            Mobile.getEngine()?.registerListener(bgListener)
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "registerListener in onCreate error: ${e.message}")
        }

        try {
            val pendingIntent = PendingIntent.getActivity(
                this,
                0,
                Intent(this, MainActivity::class.java),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
            )

            val initialNotification = NotificationCompat.Builder(this, CHANNEL_ID)
                .setContentTitle("🟢 VOQ")
                .setContentText("Background relay connection is active")
                .setSmallIcon(android.R.drawable.stat_notify_sync)
                .setContentIntent(pendingIntent)
                .setOngoing(true)
                .setPriority(NotificationCompat.PRIORITY_LOW)
                .build()

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                startForeground(
                    NOTIFICATION_ID,
                    initialNotification,
                    android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                )
            } else {
                startForeground(NOTIFICATION_ID, initialNotification)
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "startForeground in onCreate error: ${e.message}")
            try {
                val fallbackNotification = NotificationCompat.Builder(this, CHANNEL_ID)
                    .setContentTitle("🟢 VOQ")
                    .setContentText("Background relay connection is active")
                    .setSmallIcon(android.R.drawable.stat_notify_sync)
                    .setOngoing(true)
                    .build()
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    startForeground(
                        NOTIFICATION_ID,
                        fallbackNotification,
                        android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                    )
                } else {
                    startForeground(NOTIFICATION_ID, fallbackNotification)
                }
            } catch (_: Throwable) {}
        }

        // Doze & Battery Optimization:
        // Do NOT acquire permanent WakeLock or low-latency WifiLock in the background idle state!
        // NostrCoreForegroundService runs as a registered ForegroundService with ongoing notification.
        // Linux TCP sockets are kept open by the kernel and wake up the CPU via hardware IRQ
        // on incoming WebSocket packets. WakeLock/WifiLock are acquired dynamically ONLY during
        // active file transfers (acquireTransferLocks) and active voice calls (VoiceCallForegroundService).
        Log.i("NostrGoldED", "NostrCoreForegroundService initialized in energy-efficient background mode (no idle WakeLock)")

        // 1. Listen for screen off and user unlock (ignore bare ACTION_SCREEN_ON so lock-screen notifications do not wake relays)
        try {
            val filter = IntentFilter().apply {
                addAction(Intent.ACTION_SCREEN_OFF)
                addAction(Intent.ACTION_USER_PRESENT)
            }
            screenReceiver = object : BroadcastReceiver() {
                override fun onReceive(context: Context?, intent: Intent?) {
                    when (intent?.action) {
                        Intent.ACTION_SCREEN_OFF -> {
                            isScreenOff = true
                            Log.i("NostrGoldED", "Screen turned off, entering low-power background mode (DMs & Call Signaling only)...")
                            CoroutineScope(Dispatchers.IO).launch {
                                try {
                                    Mobile.getEngine()?.enterLowPowerMode()
                                } catch (e: Throwable) {
                                    Log.w("NostrGoldED", "enterLowPowerMode error: ${e.message}")
                                }
                            }
                        }
                        Intent.ACTION_USER_PRESENT -> {
                            isScreenOff = false
                            Log.i("NostrGoldED", "Screen unlock detected, exiting low-power mode and syncing conferences...")
                            CoroutineScope(Dispatchers.IO).launch {
                                try {
                                    Mobile.getEngine()?.exitLowPowerMode()
                                } catch (e: Throwable) {
                                    Log.w("NostrGoldED", "exitLowPowerMode error: ${e.message}")
                                }
                            }
                        }
                    }
                }
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                registerReceiver(screenReceiver, filter, Context.RECEIVER_NOT_EXPORTED)
            } else {
                registerReceiver(screenReceiver, filter)
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Screen receiver register error: ${e.message}")
        }

        // 2. Listen for network changes (Wi-Fi reconnection / LTE switch)
        try {
            val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
            val request = NetworkRequest.Builder()
                .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .build()
            networkCallback = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    val curHandle = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                        network.networkHandle
                    } else {
                        network.hashCode().toLong()
                    }
                    val prevHandle = activeNetworkHandle
                    val wasLost = networkWasLost
                    activeNetworkHandle = curHandle
                    networkWasLost = false
                    val shouldReconnect = prevHandle != null && (prevHandle != curHandle || wasLost)
                    CoroutineScope(Dispatchers.IO).launch {
                        try {
                            val caps = cm?.getNetworkCapabilities(network)
                            val isNotMetered = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) ?: false
                            Mobile.getEngine()?.setMeteredNetwork(!isNotMetered)
                        } catch (_: Throwable) {}
                        if (shouldReconnect) {
                            Log.i("NostrGoldED", "Network changed or recovered, reconnecting Nostr relays...")
                            try {
                                Mobile.getEngine()?.reconnectRelays()
                            } catch (e: Exception) {
                                Log.w("NostrGoldED", "reconnectRelays error: ${e.message}")
                            }
                        } else {
                            Log.i("NostrGoldED", "Initial/unchanged network available, skipping redundant reconnectRelays")
                        }
                    }
                }

                override fun onLost(network: Network) {
                    val lostHandle = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                        network.networkHandle
                    } else {
                        network.hashCode().toLong()
                    }
                    if (activeNetworkHandle == lostHandle) {
                        networkWasLost = true
                    }
                }

                override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) {
                    val isNotMetered = capabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
                    CoroutineScope(Dispatchers.IO).launch {
                        Log.i("NostrGoldED", "Network capabilities changed: notMetered=$isNotMetered")
                        try {
                            Mobile.getEngine()?.setMeteredNetwork(!isNotMetered)
                        } catch (e: Throwable) {
                            Log.w("NostrGoldED", "setMeteredNetwork error: ${e.message}")
                        }
                    }
                }
            }
            cm?.registerNetworkCallback(request, networkCallback!!)
        } catch (e: Exception) {
            Log.w("NostrGoldED", "Network callback register error: ${e.message}")
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // Handle call decline action from notification buttons
        if (intent?.action == CallNotificationHelper.ACTION_DECLINE_CALL) {
            CallNotificationHelper.stopVibration(this)
            CallNotificationHelper.dismissIncomingCallNotification(this)
            try {
                Mobile.getEngine()?.endVoiceCall()
            } catch (_: Exception) {}
            return START_STICKY
        }

        // Handle file transfer cancel action from notification button
        if (intent?.action == ACTION_CANCEL_TRANSFER) {
            val sessId = intent.getStringExtra(EXTRA_TRANSFER_SESSION_ID) ?: ""
            try {
                Mobile.getEngine()?.cancelTransfer(sessId)
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Cancel transfer from notification error: ${e.message}")
            }
            clearTransferNotification()
            return START_STICKY
        }

        val prefs = getSharedPreferences("nostr_golded_prefs", Context.MODE_PRIVATE)
        val nick = intent?.getStringExtra("PROFILE_NICK") ?: prefs.getString("last_profile", null) ?: "Nostr"
        val net = intent?.getStringExtra("NETWORK_NAME") ?: prefs.getString("last_network_name", "Public Nostr BBS") ?: "Public Nostr BBS"
        val netKey = intent?.getStringExtra("NETWORK_KEY") ?: prefs.getString("last_network_key", "") ?: ""

        val pendingIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )

        val notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle("🟢 VOQ — $nick")
            .setContentText("Network: $net · Background relay connection is active")
            .setSmallIcon(android.R.drawable.stat_notify_sync)
            .setContentIntent(pendingIntent)
            .setOngoing(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .build()

        createNotificationChannel()
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                startForeground(
                    NOTIFICATION_ID,
                    notification,
                    android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                )
            } else {
                startForeground(NOTIFICATION_ID, notification)
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "startForeground in onStartCommand error: ${e.message}")
            try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    startForeground(
                        NOTIFICATION_ID,
                        notification,
                        android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                    )
                } else {
                    startForeground(NOTIFICATION_ID, notification)
                }
            } catch (_: Throwable) {}
        }

        // If service was recreated by OS in background (intent == null), safely restore engine on Dispatchers.IO
        if (intent == null) {
            CoroutineScope(Dispatchers.IO).launch {
                try {
                    val engine = Mobile.getEngine()
                    if (engine != null && !engine.isClientActive()) {
                        val savedProfile = prefs.getString("last_profile", null)
                        if (!savedProfile.isNullOrBlank()) {
                            engine.selectAccount(savedProfile, net, netKey)
                            Log.i("NostrGoldED", "Background engine connection restored for profile '$savedProfile'")
                        }
                    }
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Background engine check warning: ${e.message}")
                }
            }
        }

        // Ensure background listener is registered
        backgroundListener?.let {
            try {
                Mobile.getEngine()?.registerListener(it)
            } catch (_: Throwable) {}
        }

        return START_STICKY
    }

    fun acquireTransferLocks() {
        try {
            if (transferWakeLock == null) {
                val powerManager = getSystemService(Context.POWER_SERVICE) as? PowerManager
                transferWakeLock = powerManager?.newWakeLock(
                    PowerManager.PARTIAL_WAKE_LOCK,
                    "NostrGoldED::FileTransferWakeLock"
                )?.apply {
                    setReferenceCounted(false)
                    acquire(60 * 60 * 1000L)
                }
            }
            if (transferWifiLock == null) {
                val wifiManager = applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
                val wifiMode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                } else {
                    @Suppress("DEPRECATION")
                    WifiManager.WIFI_MODE_FULL_HIGH_PERF
                }
                transferWifiLock = wifiManager?.createWifiLock(
                    wifiMode,
                    "NostrGoldED::FileTransferWifiLock"
                )?.apply {
                    setReferenceCounted(false)
                    acquire()
                }
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "acquireTransferLocks warning: ${e.message}")
        }
    }

    fun releaseTransferLocks() {
        try {
            if (transferWakeLock?.isHeld == true) {
                transferWakeLock?.release()
            }
        } catch (_: Exception) {}
        transferWakeLock = null

        try {
            if (transferWifiLock?.isHeld == true) {
                transferWifiLock?.release()
            }
        } catch (_: Exception) {}
        transferWifiLock = null
    }

    fun acquireUpdateLocks() {
        try {
            if (updateWakeLock == null) {
                val powerManager = getSystemService(Context.POWER_SERVICE) as? PowerManager
                updateWakeLock = powerManager?.newWakeLock(
                    PowerManager.PARTIAL_WAKE_LOCK,
                    "NostrGoldED::UpdateWakeLock"
                )?.apply {
                    setReferenceCounted(false)
                    acquire(30 * 60 * 1000L)
                }
            }
            if (updateWifiLock == null) {
                val wifiManager = applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
                val wifiMode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                } else {
                    @Suppress("DEPRECATION")
                    WifiManager.WIFI_MODE_FULL_HIGH_PERF
                }
                updateWifiLock = wifiManager?.createWifiLock(
                    wifiMode,
                    "NostrGoldED::UpdateWifiLock"
                )?.apply {
                    setReferenceCounted(false)
                    acquire()
                }
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "acquireUpdateLocks warning: ${e.message}")
        }
    }

    fun releaseUpdateLocks() {
        try {
            if (updateWakeLock?.isHeld == true) {
                updateWakeLock?.release()
            }
        } catch (_: Exception) {}
        updateWakeLock = null

        try {
            if (updateWifiLock?.isHeld == true) {
                updateWifiLock?.release()
            }
        } catch (_: Exception) {}
        updateWifiLock = null
    }

    fun updateTransferProgress(sessionId: String, status: String, progress: Double, speed: String) {
        val notificationManager = getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
        if (status == "transferring" || status == "pending") {
            acquireTransferLocks()

            val cancelIntent = Intent(this, NostrCoreForegroundService::class.java).apply {
                action = ACTION_CANCEL_TRANSFER
                putExtra(EXTRA_TRANSFER_SESSION_ID, sessionId)
            }
            val cancelPendingIntent = PendingIntent.getService(
                this,
                sessionId.hashCode(),
                cancelIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val pendingIntent = PendingIntent.getActivity(
                this,
                0,
                Intent(this, MainActivity::class.java),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
            )

            val progressInt = progress.toInt().coerceIn(0, 100)
            val builder = NotificationCompat.Builder(this, CHANNEL_ID)
                .setContentTitle("📁 File transfer ($progressInt%)")
                .setContentText("${if (speed.isNotBlank()) "$speed · " else ""}Nostr Relay E2E")
                .setSmallIcon(android.R.drawable.stat_sys_download)
                .setContentIntent(pendingIntent)
                .setProgress(100, progressInt, false)
                .addAction(android.R.drawable.ic_menu_close_clear_cancel, "Abort", cancelPendingIntent)
                .setOngoing(true)
                .setSilent(true)
                .setPriority(NotificationCompat.PRIORITY_HIGH)

            notificationManager.notify(NOTIFICATION_ID, builder.build())
        } else if (status == "completed" || progress >= 100.0 || status == "error") {
            clearTransferNotification()
        }
    }

    fun clearTransferNotification() {
        releaseTransferLocks()

        val prefs = getSharedPreferences("nostr_golded_prefs", Context.MODE_PRIVATE)
        val nick = prefs.getString("last_profile", null) ?: "Nostr"
        val net = prefs.getString("last_network_name", "Public Nostr BBS") ?: "Public Nostr BBS"
        val pendingIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle("🟢 VOQ — $nick")
            .setContentText("Network: $net · Background relay connection is active")
            .setSmallIcon(android.R.drawable.stat_notify_sync)
            .setContentIntent(pendingIntent)
            .setOngoing(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .build()
        val notificationManager = getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager
        notificationManager?.notify(NOTIFICATION_ID, notification)
    }

    override fun onDestroy() {
        super.onDestroy()
        instance = null
        backgroundListener?.let {
            try {
                Mobile.getEngine()?.unregisterListener(it)
            } catch (_: Throwable) {}
        }
        backgroundListener = null
        clearTransferNotification()
        releaseUpdateLocks()
        CallNotificationHelper.dismissIncomingCallNotification(this)
        try {
            screenReceiver?.let { unregisterReceiver(it) }
        } catch (_: Exception) {}
        screenReceiver = null

        try {
            val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
            networkCallback?.let { cm?.unregisterNetworkCallback(it) }
        } catch (_: Exception) {}
        networkCallback = null

        try {
            if (wakeLock?.isHeld == true) {
                wakeLock?.release()
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "WakeLock release warning: ${e.message}")
        }
        try {
            if (wifiLock?.isHeld == true) {
                wifiLock?.release()
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "WifiLock release warning: ${e.message}")
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun createNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val channel = NotificationChannel(
                CHANNEL_ID,
                "VOQ background service",
                NotificationManager.IMPORTANCE_LOW
            ).apply {
                description = "Maintaining connection to Nostr relays and the P2P network while the screen is off"
                setShowBadge(false)
            }
            val manager = getSystemService(NotificationManager::class.java)
            manager.createNotificationChannel(channel)
        }
    }

    private class BackgroundEventListener(private val context: Context) : EventListener {
        override fun onNewMessage(area: String?, messageJSON: String?) {}

        override fun onIncomingDM(dmJSON: String?) {
            if (dmJSON.isNullOrBlank() || dmJSON == "{}") return
            try {
                val obj = org.json.JSONObject(dmJSON)
                val fromNick = obj.optString("from_nick", "").ifBlank { "Peer" }
                val fromPK = obj.optString("from_pk", "")
                val subject = obj.optString("subject", "").ifBlank { "Private message (E2E)" }
                val body = obj.optString("body", "")
                val snippet = obj.optString("snippet", "").ifBlank { body.take(120) }
                val msgType = obj.optString("type", "")

                // Do not post chat message notification for voice call signaling events (handled by onCallStateChanged)
                if (body.contains("VOICE_CALL_") || subject.contains("Voice Call") || msgType.contains("VOICE_CALL")) {
                    return
                }

                val notificationManager = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
                val channelId = "nostr_golded_messages_channel"
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    val channel = NotificationChannel(
                        channelId,
                        "Private messages (Netmail / DM)",
                        NotificationManager.IMPORTANCE_HIGH
                    ).apply {
                        description = "System notifications about new VOQ private messages"
                        enableLights(true)
                        lightColor = android.graphics.Color.parseColor("#FFD700")
                        enableVibration(true)
                        vibrationPattern = longArrayOf(0, 250, 150, 250)
                        lockscreenVisibility = NotificationCompat.VISIBILITY_PUBLIC
                        setShowBadge(true)
                    }
                    notificationManager.createNotificationChannel(channel)
                }

                val intent = Intent(context, MainActivity::class.java).apply {
                    flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
                    putExtra("EXTRA_OPEN_CHAT_NICK", fromNick)
                    putExtra("EXTRA_OPEN_CHAT_PK", fromPK)
                }
                val pendingIntent = PendingIntent.getActivity(
                    context,
                    fromPK.hashCode(),
                    intent,
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
                )

                val openChatAction = NotificationCompat.Action.Builder(
                    android.R.drawable.stat_notify_chat,
                    "💬 Open chat",
                    pendingIntent
                ).build()

                val msgTitle = "✉️ Message from $fromNick"
                val msgContent = if (snippet.isNotBlank()) snippet else subject

                val builder = NotificationCompat.Builder(context, channelId)
                    .setSmallIcon(android.R.drawable.stat_notify_chat)
                    .setContentTitle(msgTitle)
                    .setContentText(msgContent)
                    .setStyle(
                        NotificationCompat.BigTextStyle()
                            .bigText(msgContent)
                            .setBigContentTitle(msgTitle)
                            .setSummaryText("Private message")
                    )
                    .setPriority(NotificationCompat.PRIORITY_HIGH)
                    .setCategory(NotificationCompat.CATEGORY_MESSAGE)
                    .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
                    .setColor(android.graphics.Color.parseColor("#FFD700"))
                    .setAutoCancel(true)
                    .setContentIntent(pendingIntent)
                    .addAction(openChatAction)
                    .setDefaults(NotificationCompat.DEFAULT_ALL)

                notificationManager.notify(fromPK.hashCode(), builder.build())
            } catch (_: Exception) {}
        }

        override fun onCallStateChanged(state: String?, peerNick: String?, duration: String?) {
            val s = state?.lowercase()?.trim() ?: ""
            Log.i("NostrGoldED", "NostrCoreForegroundService onCallStateChanged: state='$s', peerNick='$peerNick'")
            if (s == "incoming") {
                var callMode = "direct"
                var callerPK = ""
                var isPQC = false
                var callerDisplayName = peerNick ?: "Peer"
                try {
                    val incJson = Mobile.getEngine()?.getIncomingCallJSON()
                    if (!incJson.isNullOrBlank()) {
                        val obj = org.json.JSONObject(incJson)
                        val m = obj.optString("mode", "")
                        if (m.isNotBlank()) {
                            callMode = m
                        }
                        callerPK = obj.optString("caller_pk", "")
                        isPQC = obj.optBoolean("is_pqc", false)
                        val cNick = obj.optString("caller", "")
                        if (cNick.isNotBlank()) {
                            callerDisplayName = cNick
                        }
                    }
                } catch (_: Throwable) {}
                CallNotificationHelper.showIncomingCallNotification(context, callerDisplayName, callMode, callerPK, isPQC)
            } else if (s == "idle" || s == "connected" || s == "hangup" || s == "active") {
                CallNotificationHelper.dismissIncomingCallNotification(context)
            }
        }

        override fun onCallAudioActivity(isMeSpeaking: Boolean, isPeerSpeaking: Boolean, myLevel: Long, peerLevel: Long) {}
        override fun onP2PTransferUpdate(fileId: String?, status: String?, progress: Double, speed: String?) {
            (context as? NostrCoreForegroundService)?.updateTransferProgress(fileId ?: "", status ?: "", progress, speed ?: "")
        }
        override fun onIncomingFileOffer(offerJSON: String?) {
            if (offerJSON.isNullOrBlank() || offerJSON == "{}") return
            try {
                val obj = org.json.JSONObject(offerJSON)
                val senderNick = obj.optString("sender_nick", "").ifBlank { "Peer" }
                val fileName = obj.optString("file_name", "").ifBlank { "file" }
                val fileSize = obj.optLong("file_size", 0L)
                val sizeStr = if (fileSize > 1024 * 1024) {
                    String.format("%.1f MB", fileSize.toDouble() / (1024.0 * 1024.0))
                } else {
                    String.format("%d KB", fileSize / 1024)
                }

                val notificationManager = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
                val channelId = "nostr_golded_files_channel"
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    val channel = NotificationChannel(
                        channelId,
                        "Incoming files",
                        NotificationManager.IMPORTANCE_HIGH
                    ).apply {
                        description = "Notifications about incoming VOQ files"
                        enableLights(true)
                        enableVibration(true)
                    }
                    notificationManager.createNotificationChannel(channel)
                }

                val intent = Intent(context, MainActivity::class.java).apply {
                    flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
                }
                val pendingIntent = PendingIntent.getActivity(
                    context,
                    fileName.hashCode(),
                    intent,
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
                )

                val builder = NotificationCompat.Builder(context, channelId)
                    .setSmallIcon(android.R.drawable.stat_sys_download)
                    .setContentTitle("📁 Incoming file from $senderNick")
                    .setContentText("$fileName ($sizeStr)")
                    .setPriority(NotificationCompat.PRIORITY_HIGH)
                    .setAutoCancel(true)
                    .setContentIntent(pendingIntent)
                    .setDefaults(NotificationCompat.DEFAULT_ALL)

                notificationManager.notify(fileName.hashCode(), builder.build())
            } catch (_: Exception) {}
        }
        override fun onNetworkChanged(netName: String?, onionAddr: String?, torConnected: Boolean) {}
        override fun onLogMessage(level: String?, message: String?) {}
    }
}
