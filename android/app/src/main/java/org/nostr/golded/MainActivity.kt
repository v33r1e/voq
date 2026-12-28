package org.nostr.golded

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.OpenableColumns
import android.provider.Settings
import android.util.Log
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.core.content.ContextCompat
import androidx.compose.animation.*
import androidx.compose.animation.core.*
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.CutCornerShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import kotlinx.coroutines.launch
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.service.CallNotificationHelper
import org.nostr.golded.service.NostrCoreForegroundService
import org.nostr.golded.service.VoiceCallForegroundService
import org.nostr.golded.theme.*
import org.nostr.golded.ui.components.AttachmentSourceDialog
import org.nostr.golded.ui.components.BottomNavBar
import org.nostr.golded.ui.components.GoldEDSnackbarHost
import org.nostr.golded.ui.components.LinkConfirmDialog
import org.nostr.golded.ui.components.NavTab
import org.nostr.golded.ui.components.TopNetworkBar
import org.nostr.golded.ui.components.TopUpdateBanner
import org.nostr.golded.ui.components.NetworkPickerDialog
import org.nostr.golded.ui.screens.*
import org.nostr.golded.viewmodel.AreaModel
import org.nostr.golded.viewmodel.MainViewModel
import androidx.core.content.FileProvider
import android.graphics.BitmapFactory
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.foundation.Image
import androidx.compose.ui.layout.ContentScale
import java.io.File
import java.io.FileOutputStream
import org.json.JSONObject
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

class MainActivity : androidx.fragment.app.FragmentActivity() {

    private val viewModel: MainViewModel by viewModels()

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(org.nostr.golded.util.LocaleHelper.applyLocale(newBase))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        try {
            // Lock screen orientation to portrait strictly across all rotations
            try {
                requestedOrientation = android.content.pm.ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
            } catch (_: Throwable) {}

            val keyHex = try {
                org.nostr.golded.security.BiometricKeyManager.getOrGenerateDatabaseKey(this)
            } catch (_: Throwable) { "" }
            viewModel.unlockDatabase(keyHex)
            try {
                androidx.lifecycle.ProcessLifecycleOwner.get().lifecycle.addObserver(
                    androidx.lifecycle.LifecycleEventObserver { _, event ->
                        when (event) {
                            androidx.lifecycle.Lifecycle.Event.ON_STOP -> viewModel.checkAutoLockOnBackground()
                            androidx.lifecycle.Lifecycle.Event.ON_START -> viewModel.checkAutoLockOnForeground()
                            else -> {}
                        }
                    }
                )
            } catch (_: Throwable) {}
            handleNotificationIntent(intent)
        } catch (t: Throwable) {
            Log.e("NostrGoldED", "FATAL in onCreate initialization", t)
            val sw = java.io.StringWriter()
            t.printStackTrace(java.io.PrintWriter(sw))
            val cIntent = Intent(this, org.nostr.golded.ui.CrashReportActivity::class.java).apply {
                putExtra("error", sw.toString())
                putExtra("thread", "MainActivity.onCreate")
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK)
            }
            startActivity(cIntent)
            finish()
            return
        }

        setContent {
            NostrGoldEDTheme {
                val uiState by viewModel.uiState.collectAsState()
                val isCallActive = uiState.activeCall.isActive || uiState.incomingCall.isIncoming
                LaunchedEffect(isCallActive) {
                    setLockscreenDisplayEnabled(isCallActive)
                }
                val coroutineScope = rememberCoroutineScope()
                var selectedTab by remember { mutableStateOf(NavTab.BBS) }
                var isViewingReader by remember { mutableStateOf(false) }
                val bbsFeedListState = rememberLazyListState()
                var showComposeDialog by remember { mutableStateOf(false) }
                var showContactPickerInCompose by remember { mutableStateOf(false) }
                var showAccountPickerModal by remember { mutableStateOf(false) }
                var showNetworkPickerModal by remember { mutableStateOf(false) }
                var showExitConfirmDialog by remember { mutableStateOf(false) }
                var showUpdateModalDialog by remember { mutableStateOf(false) }
                var suppressedUpdateDialogVersion by remember { mutableStateOf(0) }
                var callTargetPeer by remember { mutableStateOf<String?>(null) }
                val snackbarHostState = remember { SnackbarHostState() }

                fun exitApp() {
                    try {
                        NostrCoreForegroundService.stopService(this@MainActivity)
                        VoiceCallForegroundService.stopService(this@MainActivity)
                    } catch (_: Exception) {}
                    finishAffinity()
                    android.os.Process.killProcess(android.os.Process.myPid())
                    kotlin.system.exitProcess(0)
                }

                // Handle Back button navigation: close modals, exit reader, or return to home BBS tab
                val hasOpenModal = isViewingReader || uiState.activeChat.isOpen || uiState.isSearchOpen ||
                    showNetworkPickerModal || showAccountPickerModal || showComposeDialog
                val shouldHandleBack = hasOpenModal || selectedTab != NavTab.BBS

                BackHandler(enabled = shouldHandleBack) {
                    if (uiState.activeChat.isOpen) {
                        viewModel.closeChat()
                    } else if (uiState.activeCall.isActive && !uiState.activeCall.isMinimized) {
                        // Minimize active full-screen call on back press rather than trapping navigation
                        viewModel.minimizeCall()
                    } else if (isViewingReader) {
                        isViewingReader = false
                    } else if (uiState.isSearchOpen) {
                        viewModel.toggleSearch(false)
                    } else if (showNetworkPickerModal) {
                        showNetworkPickerModal = false
                    } else if (showAccountPickerModal) {
                        showAccountPickerModal = false
                    } else if (showComposeDialog) {
                        showComposeDialog = false
                    } else if (selectedTab != NavTab.BBS) {
                        selectedTab = NavTab.BBS
                        isViewingReader = false
                        val echoAreas = uiState.areas.filter { it.name != "NETMAIL" }
                        if (echoAreas.isNotEmpty() && (uiState.selectedArea == "NETMAIL" || uiState.selectedArea.isBlank())) {
                            viewModel.selectArea(echoAreas.first().name)
                        }
                    }
                }

                // Runtime Permissions for Voice Calls & Audio Streaming
                val permissionLauncher = rememberLauncherForActivityResult(
                    ActivityResultContracts.RequestMultiplePermissions()
                ) { permissions ->
                    val recordGranted = permissions[Manifest.permission.RECORD_AUDIO] ?: false
                    Log.d("NostrGoldED", "RECORD_AUDIO granted: $recordGranted")
                }

                LaunchedEffect(Unit) {
                    val needed = mutableListOf<String>()
                    if (ContextCompat.checkSelfPermission(this@MainActivity, Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                        needed.add(Manifest.permission.RECORD_AUDIO)
                    }
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                        if (ContextCompat.checkSelfPermission(this@MainActivity, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                            needed.add(Manifest.permission.POST_NOTIFICATIONS)
                        }
                    }
                    if (needed.isNotEmpty()) {
                        try {
                            permissionLauncher.launch(needed.toTypedArray())
                        } catch (e: Throwable) {
                            Log.w("NostrGoldED", "Permission launcher error: ${e.message}")
                        }
                    }

                    // Safely check battery optimization exemption without aggressive intent pileup
                    try {
                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                            val powerManager = getSystemService(Context.POWER_SERVICE) as? PowerManager
                            val prefs = getSharedPreferences("nostr_golded_prefs", Context.MODE_PRIVATE)
                            val prompted = try { prefs.getBoolean("battery_opt_prompted", false) } catch (_: Throwable) { false }
                            if (powerManager != null && !powerManager.isIgnoringBatteryOptimizations(packageName) && !prompted) {
                                prefs.edit().putBoolean("battery_opt_prompted", true).apply()
                                try {
                                    val bIntent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS).apply {
                                        data = Uri.parse("package:$packageName")
                                    }
                                    startActivity(bIntent)
                                } catch (_: Throwable) {}
                            }
                        }
                    } catch (e: Throwable) {
                        Log.w("NostrGoldED", "Battery opt check warning: ${e.message}")
                    }
                }

                // 🌐 Network Picker Dialog
                if (showNetworkPickerModal) {
                    NetworkPickerDialog(
                        networks = uiState.networks,
                        accounts = uiState.accounts,
                        currentNetworkName = uiState.currentNetworkName,
                        currentNetworkKey = uiState.currentNetworkKey,
                        onSelectNetwork = { net ->
                            showNetworkPickerModal = false
                            isViewingReader = false
                            selectedTab = NavTab.BBS
                            coroutineScope.launch {
                                bbsFeedListState.scrollToItem(0)
                            }
                            viewModel.selectNetwork(net)
                        },
                        onOpenSettings = {
                            showNetworkPickerModal = false
                            selectedTab = NavTab.SETTINGS
                        },
                        onDismiss = { showNetworkPickerModal = false }
                    )
                }

                // 🧅 Tor unavailable: show direct HTTPS upload confirmation dialog
                if (uiState.torConfirmRequired) {
                    AlertDialog(
                        onDismissRequest = { viewModel.cancelPendingUpload() },
                        containerColor = org.nostr.golded.theme.SurfaceCard,
                        title = {
                            Text(
                                "🧅 Tor not detected",
                                color = org.nostr.golded.theme.GoldPrimary,
                                fontWeight = androidx.compose.ui.text.font.FontWeight.Bold
                            )
                        },
                        text = {
                            Text(
                                "Upload the encrypted file over a direct HTTPS connection?\n\n" +
                                "Your real IP address will be visible to the Blossom server, but the file itself remains securely encrypted with an AES-256-GCM key.",
                                color = org.nostr.golded.theme.TextPrimary,
                                fontSize = 13.sp
                            )
                        },
                        confirmButton = {
                            Button(
                                onClick = { viewModel.confirmDirectUpload() },
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = org.nostr.golded.theme.GoldPrimary,
                                    contentColor = org.nostr.golded.theme.BackgroundDark
                                )
                            ) {
                                Text("Upload directly", color = org.nostr.golded.theme.BackgroundDark, fontWeight = FontWeight.Bold)
                            }
                        },
                        dismissButton = {
                            TextButton(onClick = { viewModel.cancelPendingUpload() }) {
                                Text("Cancel", color = org.nostr.golded.theme.TextMuted)
                            }
                        }
                    )
                }



                // ⚠️ Database error dialog (with copyable error text)
                if (!uiState.corruptedDbError.isNullOrBlank()) {
                    val errorText = uiState.corruptedDbError ?: ""
                    val target = uiState.corruptedDbTarget
                    var showRecreateConfirm by remember { mutableStateOf(false) }
                    var showGenKeyConfirm by remember { mutableStateOf(false) }

                    if (showGenKeyConfirm && target != null) {
                        AlertDialog(
                            onDismissRequest = { showGenKeyConfirm = false },
                            containerColor = SurfaceDark,
                            shape = RoundedCornerShape(16.dp),
                            title = {
                                Text(
                                    "Generate new master key?",
                                    color = GoldPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 17.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            },
                            text = {
                                Text(
                                    text = "A brand new 256-bit AES master encryption key will be generated for your device.\n\nThe database for profile \"${target.profileName}\" will be initialized with this fresh key. Profile identity and contacts will be preserved.",
                                    color = TextSecondary,
                                    fontSize = 13.sp,
                                    lineHeight = 18.sp
                                )
                            },
                            confirmButton = {
                                Button(
                                    onClick = {
                                        showGenKeyConfirm = false
                                        viewModel.resetMasterKeyAndRecreate(target)
                                    },
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = GoldPrimary,
                                        contentColor = BackgroundDark
                                    ),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Text("Yes, generate new key", fontWeight = FontWeight.Bold, fontSize = 12.sp)
                                }
                            },
                            dismissButton = {
                                OutlinedButton(
                                    onClick = { showGenKeyConfirm = false },
                                    shape = RoundedCornerShape(8.dp),
                                    border = BorderStroke(1.dp, SurfaceCardBorder)
                                ) {
                                    Text("Cancel", color = TextSecondary, fontSize = 12.sp)
                                }
                            }
                        )
                    }

                    if (showRecreateConfirm && target != null) {
                        AlertDialog(
                            onDismissRequest = { showRecreateConfirm = false },
                            containerColor = SurfaceDark,
                            shape = RoundedCornerShape(16.dp),
                            title = {
                                Text(
                                    "Recreate the database?",
                                    color = Color(0xFFEF4444),
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 17.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            },
                            text = {
                                Text(
                                    text = "Old unreadable local messages for profile \"${target.profileName}\" will be wiped, and the database will be recreated from scratch with the current unified encryption master key.\n\nProfile, keys and contacts will be preserved.",
                                    color = TextSecondary,
                                    fontSize = 13.sp,
                                    lineHeight = 18.sp
                                )
                            },
                            confirmButton = {
                                Button(
                                    onClick = {
                                        showRecreateConfirm = false
                                        viewModel.recreateCorruptedDatabase(target)
                                    },
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = Color(0xFFEF4444),
                                        contentColor = Color.White
                                    ),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Text("Yes, recreate", fontWeight = FontWeight.Bold, fontSize = 12.sp)
                                }
                            },
                            dismissButton = {
                                OutlinedButton(
                                    onClick = { showRecreateConfirm = false },
                                    shape = RoundedCornerShape(8.dp),
                                    border = BorderStroke(1.dp, SurfaceCardBorder)
                                ) {
                                    Text("Cancel", color = TextSecondary, fontSize = 12.sp)
                                }
                            }
                        )
                    }

                    AlertDialog(
                        onDismissRequest = { viewModel.clearCorruptedDbError() },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(16.dp),
                        title = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("⚠️", fontSize = 22.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    "Key or database",
                                    color = Color(0xFFEF4444),
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 18.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        },
                        text = {
                            Column(modifier = Modifier.fillMaxWidth()) {
                                Text(
                                    "Failed to open or decrypt the local database with the current master key. If the key has changed or the database is corrupted, you can recreate it or generate a fresh key.",
                                    color = TextSecondary,
                                    fontSize = 12.sp,
                                    lineHeight = 16.sp
                                )
                                Spacer(modifier = Modifier.height(10.dp))
                                Text(
                                    "Error details:",
                                    color = TextPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 12.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                                Spacer(modifier = Modifier.height(4.dp))
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(max = 160.dp)
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(Color(0xFF0F172A))
                                        .border(1.dp, Color(0xFFEF4444).copy(alpha = 0.5f), RoundedCornerShape(8.dp))
                                        .padding(10.dp)
                                ) {
                                    val scrollState = androidx.compose.foundation.rememberScrollState()
                                    Text(
                                        text = errorText,
                                        color = Color(0xFFFCA5A5),
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        modifier = Modifier.verticalScroll(scrollState)
                                    )
                                }
                            }
                        },
                        confirmButton = {
                            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                if (target != null) {
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                        Button(
                                            onClick = { showRecreateConfirm = true },
                                            colors = ButtonDefaults.buttonColors(
                                                containerColor = Color(0xFFEF4444),
                                                contentColor = Color.White
                                            ),
                                            shape = RoundedCornerShape(8.dp)
                                        ) {
                                            Text("🔄 Recreate", fontWeight = FontWeight.Bold, fontSize = 11.sp)
                                        }
                                        Button(
                                            onClick = { showGenKeyConfirm = true },
                                            colors = ButtonDefaults.buttonColors(
                                                containerColor = Color(0xFF334155),
                                                contentColor = Color.White
                                            ),
                                            shape = RoundedCornerShape(8.dp)
                                        ) {
                                            Text("🔑 New key", fontWeight = FontWeight.Bold, fontSize = 11.sp)
                                        }
                                    }
                                }
                                Button(
                                    onClick = {
                                        viewModel.copyToClipboard(errorText, "DB Error")
                                        android.widget.Toast.makeText(
                                            this@MainActivity,
                                            "Error text copied to clipboard",
                                            android.widget.Toast.LENGTH_SHORT
                                        ).show()
                                    },
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = GoldPrimary,
                                        contentColor = BackgroundDark
                                    ),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Text("📋 Copy", color = BackgroundDark, fontWeight = FontWeight.Bold, fontSize = 11.sp)
                                }
                            }
                        },
                        dismissButton = {
                            OutlinedButton(
                                onClick = { viewModel.clearCorruptedDbError() },
                                shape = RoundedCornerShape(8.dp),
                                border = BorderStroke(1.dp, SurfaceCardBorder)
                            ) {
                                Text("Close", color = TextSecondary, fontSize = 12.sp)
                            }
                        }
                    )
                }

                // 🛡️ Notice about automatic repair/cleanup of corrupted encrypted database data
                if (!uiState.databaseResetNotice.isNullOrBlank()) {
                    val noticeText = uiState.databaseResetNotice ?: ""
                    AlertDialog(
                        onDismissRequest = { viewModel.clearDatabaseResetNotice() },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(16.dp),
                        title = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("🛡️", fontSize = 22.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    "Database updated",
                                    color = GoldPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 17.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        },
                        text = {
                            Column {
                                Text(
                                    text = noticeText,
                                    color = TextSecondary,
                                    fontSize = 13.sp,
                                    lineHeight = 18.sp
                                )
                            }
                        },
                        confirmButton = {
                            Button(
                                onClick = { viewModel.clearDatabaseResetNotice() },
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = GoldPrimary,
                                    contentColor = BackgroundDark
                                ),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text("OK", fontWeight = FontWeight.Bold, fontSize = 12.sp)
                            }
                        }
                    )
                }

                // 🔒 Secret Network Deep-Link Access Denied Dialog (7-language localized)
                if (uiState.deepLinkAccessDeniedDialog) {
                    AlertDialog(
                        onDismissRequest = { viewModel.dismissDeepLinkDialogs() },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(16.dp),
                        title = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("🔒", fontSize = 22.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    stringResource(R.string.deeplink_secret_access_denied_title),
                                    color = GoldPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 17.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        },
                        text = {
                            Text(
                                text = stringResource(R.string.deeplink_secret_access_denied),
                                color = TextSecondary,
                                fontSize = 13.sp,
                                lineHeight = 18.sp
                            )
                        },
                        confirmButton = {
                            Button(
                                onClick = { viewModel.dismissDeepLinkDialogs() },
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = GoldPrimary,
                                    contentColor = BackgroundDark
                                ),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text("OK", fontWeight = FontWeight.Bold, fontSize = 12.sp)
                            }
                        }
                    )
                }

                // 👤 Unknown-User Deep-Link Confirmation Dialog (never auto-sends without confirmation)
                uiState.deepLinkUnknownUser?.let { prompt ->
                    AlertDialog(
                        onDismissRequest = { viewModel.dismissDeepLinkDialogs() },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(16.dp),
                        title = {
                            Text(
                                text = if (prompt.nameHint.isNotBlank()) "${stringResource(R.string.deeplink_unknown_user_title)}: ${prompt.nameHint}"
                                else stringResource(R.string.deeplink_unknown_user_title),
                                color = GoldPrimary,
                                fontWeight = FontWeight.Bold,
                                fontSize = 16.sp,
                                fontFamily = FontFamily.Monospace
                            )
                        },
                        text = {
                            Column {
                                Text(
                                    text = prompt.npub.ifBlank { prompt.pubkeyHex },
                                    color = TextSecondary,
                                    fontSize = 12.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        },
                        dismissButton = {
                            OutlinedButton(
                                onClick = {
                                    viewModel.copyToClipboard(prompt.npub.ifBlank { prompt.pubkeyHex }, "npub")
                                    viewModel.dismissDeepLinkDialogs()
                                },
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text(stringResource(R.string.deeplink_copy_key), fontSize = 12.sp)
                            }
                        },
                        confirmButton = {
                            Button(
                                onClick = {
                                    val nick = prompt.nameHint.ifBlank { prompt.npub.take(12) + "..." }
                                    val pk = prompt.pubkeyHex.ifBlank { prompt.npub }
                                    viewModel.dismissDeepLinkDialogs()
                                    viewModel.openP2pChat(nick, pk)
                                },
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = GoldPrimary,
                                    contentColor = BackgroundDark
                                ),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text(stringResource(R.string.deeplink_start_chat), fontWeight = FontWeight.Bold, fontSize = 12.sp)
                            }
                        }
                    )
                }

                // 🛡️ Notice about automatic migration of plaintext keys / secret groups to encrypted SQLite
                if (!uiState.securityUpgradeNotice.isNullOrBlank()) {
                    val secText = uiState.securityUpgradeNotice ?: ""
                    AlertDialog(
                        onDismissRequest = { viewModel.clearSecurityUpgradeNotice() },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(16.dp),
                        title = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("🛡️", fontSize = 22.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    "Security Upgrade",
                                    color = GoldPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 17.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        },
                        text = {
                            Column {
                                Text(
                                    text = secText,
                                    color = TextSecondary,
                                    fontSize = 13.sp,
                                    lineHeight = 18.sp
                                )
                            }
                        },
                        confirmButton = {
                            Button(
                                onClick = { viewModel.clearSecurityUpgradeNotice() },
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = GoldPrimary,
                                    contentColor = BackgroundDark
                                ),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text("OK", fontWeight = FontWeight.Bold, fontSize = 12.sp)
                            }
                        }
                    )
                }

                // 👤 Login / profile switch in progress: show a fullscreen dialog with a spinner
                if (uiState.isProfileLoading) {
                    Dialog(
                        onDismissRequest = { /* non-cancelable during profile initialization */ },
                        properties = DialogProperties(
                            dismissOnBackPress = false,
                            dismissOnClickOutside = false
                        )
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth(0.92f)
                                .clip(RoundedCornerShape(16.dp))
                                .background(SurfaceDark)
                                .border(1.dp, GoldPrimary.copy(alpha = 0.5f), RoundedCornerShape(16.dp))
                                .padding(28.dp),
                            contentAlignment = Alignment.Center
                        ) {
                            Column(
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(16.dp)
                            ) {
                                CircularProgressIndicator(
                                    color = GoldPrimary,
                                    strokeWidth = 3.5.dp,
                                    modifier = Modifier.size(50.dp)
                                )
                                Text(
                                    text = uiState.profileLoadingTitle.ifBlank { "Logging in" },
                                    color = TextPrimary,
                                    fontSize = 17.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace,
                                    textAlign = androidx.compose.ui.text.style.TextAlign.Center
                                )
                                Text(
                                    text = uiState.profileLoadingStatus.ifBlank { "Loading profile and connecting to Nostr BBS..." },
                                    color = TextMuted,
                                    fontSize = 13.sp,
                                    fontFamily = FontFamily.Monospace,
                                    textAlign = androidx.compose.ui.text.style.TextAlign.Center
                                )
                            }
                        }
                    }
                }

                // Show transient status messages
                LaunchedEffect(uiState.statusMessage) {
                    uiState.statusMessage?.let { msg ->
                        snackbarHostState.showSnackbar(msg)
                        viewModel.clearStatusMessage()
                    }
                }

                // Manage foreground service and prevent screen sleep/lock during active calls
                DisposableEffect(uiState.activeCall.isActive) {
                    if (uiState.activeCall.isActive) {
                        window.addFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
                        VoiceCallForegroundService.startService(this@MainActivity, uiState.activeCall.peerNick)
                    } else {
                        window.clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
                        VoiceCallForegroundService.stopService(this@MainActivity)
                    }
                    onDispose {
                        window.clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
                    }
                }

                Column(modifier = Modifier.fillMaxSize()) {
                    val activeUpdate = uiState.updateInfo
                    val curCode = BuildConfig.VERSION_CODE
                    val curName = BuildConfig.VERSION_NAME
                    val cleanCur = curName.trim().lowercase().removePrefix("v")
                    val cleanUpd = activeUpdate?.updateVersionName?.trim()?.lowercase()?.removePrefix("v") ?: ""
                    val isSameOrOlderActive = activeUpdate != null && (
                        (activeUpdate.updateVersionCode > 0 && activeUpdate.updateVersionCode <= curCode) ||
                        (cleanCur.isNotBlank() && cleanUpd.isNotBlank() && cleanCur == cleanUpd)
                    )
                    val isDownloadingUpdate = uiState.updateDownloadProgress >= 0
                    val showTopBanner = (activeUpdate != null && activeUpdate.hasUpdate && !isSameOrOlderActive) || isDownloadingUpdate
                    if (showTopBanner) {
                        val bannerInfo = activeUpdate?.takeIf { it.hasUpdate || isDownloadingUpdate }
                            ?: org.nostr.golded.viewmodel.AppUpdateInfo(
                                hasUpdate = true,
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
                                dismissedVersion = 0
                            )
                        TopUpdateBanner(
                            updateInfo = bannerInfo,
                            isDownloading = isDownloadingUpdate,
                            downloadProgress = uiState.updateDownloadProgress,
                            downloadStatus = uiState.updateDownloadStatus,
                            onInstallClick = {
                                viewModel.downloadAndInstallUpdate(this@MainActivity)
                            },
                            onBannerClick = {
                                showUpdateModalDialog = true
                            }
                        )
                    }

                    LaunchedEffect(uiState.isStartupPickerOpen) {
                        if (uiState.isStartupPickerOpen) {
                            showAccountPickerModal = false
                            isViewingReader = false
                        }
                    }

                    Box(modifier = Modifier.fillMaxSize().weight(1f)) {
                        if (uiState.isStartupPickerOpen || showAccountPickerModal) {
                        val activeNetKey = uiState.currentNetworkKey.ifBlank {
                            val accWithNet = uiState.accounts.firstOrNull { it.networkKey.isNotBlank() && !org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(it.networkKey) }
                            accWithNet?.networkKey
                                ?: uiState.networks.firstOrNull { it.name.equals(uiState.currentNetworkName, ignoreCase = true) }?.key
                                ?: org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()
                        }
                        val activeNetName = uiState.currentNetworkName.ifBlank {
                            uiState.accounts.firstOrNull { it.networkKey.equals(activeNetKey, ignoreCase = true) }?.networkName?.ifBlank { null }
                                ?: uiState.networks.firstOrNull { it.key.equals(activeNetKey, ignoreCase = true) }?.name
                                ?: "Nostr BBS"
                        }
                        AccountPickerScreen(
                            accounts = uiState.accounts,
                            networks = uiState.networks,
                            discoveredUsers = uiState.discoveredUsers,
                            isCreating = uiState.isCreatingAccount,
                            errorMessage = uiState.errorMessage,
                            initialStep = if (!uiState.isStartupPickerOpen && showAccountPickerModal && uiState.currentProfile != null) 2 else 1,
                            initialNetName = activeNetName,
                            initialNetKey = activeNetKey,
                            onCheckCollision = { viewModel.checkNicknameCollision(it) },
                            onRestoreBackup = { viewModel.restoreProfilesAndSettings(manual = true) },
                            onRefreshAccounts = { viewModel.loadAccountsFromEngine() },
                            onSelectAccount = {
                                isViewingReader = false
                                selectedTab = NavTab.BBS
                                viewModel.selectAccount(it)
                                showAccountPickerModal = false
                                coroutineScope.launch {
                                    bbsFeedListState.scrollToItem(0)
                                }
                            },
                            onDeleteAccount = {
                                viewModel.deleteAccount(it.profileName)
                            },
                            onRenameAccount = { acc, newNick ->
                                viewModel.renameAccount(acc.profileName, newNick)
                            },
                            onCreateAccount = { nick, netName, netKey ->
                                viewModel.createAccount(nick, netName, netKey)
                                showAccountPickerModal = false
                            },
                            onCreateAccountWithKey = { nick, privKey, netName, netKey ->
                                viewModel.createAccount(nick, netName, netKey, privKey)
                                showAccountPickerModal = false
                            },
                            onSelectNetwork = { netName, netKey ->
                                if (netKey.isNotBlank()) {
                                    val existing = uiState.networks.firstOrNull {
                                        it.key.equals(netKey, ignoreCase = true) || it.name.equals(netName, ignoreCase = true)
                                    }
                                    if (existing == null) {
                                        viewModel.addCustomNetwork(netName, netKey, autoSelect = false)
                                    }
                                }
                            },
                            onBackClick = if (showAccountPickerModal) {
                                { showAccountPickerModal = false }
                            } else null,
                            onExitClick = {
                                if (showAccountPickerModal) {
                                    showAccountPickerModal = false
                                } else {
                                    showExitConfirmDialog = true
                                }
                            }
                        )
                    } else if (uiState.activeCall.isActive && !uiState.activeCall.isMinimized) {
                        // Full Screen Active Voice Call
                        VoiceCallScreen(
                            callState = uiState.activeCall,
                            onToggleMute = { viewModel.toggleMute() },
                            onToggleSpeakerphone = { viewModel.toggleSpeakerphone() },
                            onCycleScrambler = { viewModel.cycleVoiceScrambler() },
                            onToggleForcedCodec = { viewModel.toggleCallForcedCodec() },
                            onToggleASCIIVideo = { viewModel.toggleASCIIVideo() },
                            onHangup = { viewModel.endVoiceCall() },
                            onMinimize = { viewModel.minimizeCall() },
                            onCycleRelay = { viewModel.cycleVoiceRelay() }
                        )
                    } else if (uiState.activeChat.isOpen) {
                        // Modern Flat P2P / Group Chat View
                        Box(modifier = Modifier.fillMaxSize()) {
                            ChatScreen(
                                chatState = uiState.activeChat,
                                isGiftWrap = uiState.isGiftWrapEnabled,
                                isBurnOnRead = uiState.isBurnOnReadEnabled,
                                isEphemeral = uiState.isEphemeralDmEnabled,
                                onTogglePrivacy = { wrap, burn, eph ->
                                    viewModel.setPrivacyOptions(wrap, burn, eph)
                                },
                                onBack = { viewModel.closeChat() },
                                onStartCall = { nick ->
                                    val target = uiState.activeChat?.target?.ifBlank { nick } ?: nick
                                    callTargetPeer = target
                                },
                                onSendMessage = { text, attach -> viewModel.sendChatMessage(text, attach) },
                                onSendMessageWithReply = { text, attach, replyTo ->
                                    viewModel.sendChatMessageWithReply(text, attach, replyTo)
                                },
                                onForwardEchoToDM = { draft, commentary ->
                                    viewModel.forwardEchoMessageToDM(draft, commentary)
                                },
                                onClearPendingForward = { viewModel.clearPendingForward() },
                                onNavigateToEchoPost = { area, eventId ->
                                    viewModel.closeChat()
                                    if (area.isNotBlank()) {
                                        viewModel.selectArea(area)
                                    }
                                    val found = uiState.messages.firstOrNull { it.id == eventId }
                                    if (found != null) {
                                        viewModel.selectMessage(found)
                                        isViewingReader = true
                                    }
                                },
                                onPrepareOutboundImage = { srcPath ->
                                    viewModel.prepareOutboundImageFile(srcPath)
                                },
                                onSendBurnImage = { imagePath, ttl, caption ->
                                    val target = uiState.activeChat.target
                                    if (target.isNotBlank()) {
                                        viewModel.sendBurnImageDM(target, imagePath, ttl, caption)
                                    }
                                },
                                onUnblurBurnImage = { msgId ->
                                    viewModel.unblurBurnImageBytes("dm", uiState.activeChat.target, msgId)
                                },
                                onBurnImageNow = { msgId, burnId ->
                                    viewModel.burnImageNow("dm", uiState.activeChat.target, msgId, burnId)
                                },
                                blossomStatus = uiState.blossomStatus,
                                blossomReachableCount = uiState.blossomReachableCount,
                                blossomTotalCount = uiState.blossomTotalCount,
                                mediaTransportMode = uiState.mediaTransportMode,
                                onSetMediaTransportMode = { mode -> viewModel.setMediaTransportMode(mode) },
                                onCheckBlossom = { viewModel.checkBlossomAvailability() },
                                onDeleteMessage = { id -> viewModel.deleteMessage(id) },
                                onSaveAttachment = { id -> viewModel.saveAttachment(id, this@MainActivity) },
                                onOpenAttachment = { id -> viewModel.openAttachment(id, this@MainActivity) },
                                onOpenExplorer = { id -> viewModel.openAttachmentInExplorer(id, this@MainActivity) },
                                activeFileTransfer = uiState.activeFileTransfer,
                                lastFailedTransfer = uiState.lastFailedTransfer,
                                onCancelTransfer = { sessionId -> viewModel.cancelActiveTransfer(sessionId) },
                                onRetryTransfer = { sessionId -> viewModel.retryFileTransfer(sessionId) },
                                onDismissFailedTransfer = { viewModel.dismissFailedTransfer() },
                                onCopyPubkey = { text -> viewModel.copyToClipboard(text) },
                                onRetryMessage = { id -> viewModel.retryMessage(id) },
                                onOpenChatWithAuthor = { nick, pk -> viewModel.openP2pChat(nick, pk) },
                                isKnownPeer = { pk ->
                                    val clean = pk.trim().lowercase()
                                    clean.isNotBlank() && (
                                        uiState.contacts.any { it.pubkey.equals(clean, ignoreCase = true) || it.npub.equals(clean, ignoreCase = true) } ||
                                        uiState.chatDialogs.any { it.peerPK.equals(clean, ignoreCase = true) }
                                    )
                                },
                                onResetRatchetSession = { pk -> viewModel.resetRatchetSession(pk) },
                                onClearChat = { pk -> viewModel.clearChatHistory(pk) },
                                onDeleteContact = { target ->
                                    viewModel.deleteContact(target)
                                    viewModel.closeChat()
                                },
                                onUrlClick = { url -> viewModel.confirmUrl(url) },
                                onBlockAuthor = { pubkey, nick, reason, asMod ->
                                    val area = if (asMod && uiState.activeChat.chatType != "e2e") uiState.activeChat.target else ""
                                    viewModel.blockAuthor(pubkey, nick, reason, area, asMod)
                                },
                                onUnblockAuthor = { pubkey ->
                                    viewModel.unblockAuthor(pubkey)
                                },
                                blockedUsers = uiState.blockedUsers,
                                isAreaModerator = uiState.isAreaModerator,
                                searchQuery = "",
                                snackbarHostState = snackbarHostState,
                                savedNetworks = uiState.networks,
                                onJoinSecretNetwork = { _, _, uri -> viewModel.joinSecretNetworkFromLink(uri) },
                                onOpenSecretGroup = { gid ->
                                    viewModel.closeChat()
                                    selectedTab = NavTab.GROUPS
                                    viewModel.selectSecretGroup(gid)
                                }
                            )
                        }
                    } else {
                        // Main Container
                        Scaffold(
                        snackbarHost = {
                            val bottomOffset = if (selectedTab == NavTab.BBS || selectedTab == NavTab.CHATS || selectedTab == NavTab.DIRECTORY) 84.dp else 12.dp
                            GoldEDSnackbarHost(
                                hostState = snackbarHostState,
                                modifier = Modifier.padding(bottom = bottomOffset)
                            )
                        },
                        topBar = {
                            if (selectedTab != NavTab.BBS && selectedTab != NavTab.DIRECTORY && !isViewingReader) {
                                val searchPlaceholder = when (selectedTab) {
                                    NavTab.CHATS, NavTab.GROUPS -> stringResource(R.string.search_placeholder_chat)
                                    else -> stringResource(R.string.search)
                                }
                                TopNetworkBar(
                                    networkName = uiState.currentNetworkName,
                                    isTorConnected = uiState.isTorConnected,
                                    currentProfile = uiState.currentProfile,
                                    showSearch = selectedTab == NavTab.CHATS || selectedTab == NavTab.GROUPS,
                                    showRefresh = selectedTab != NavTab.CHATS && selectedTab != NavTab.GROUPS,
                                    isSearchOpen = uiState.isSearchOpen,
                                    searchQuery = uiState.searchQuery,
                                    searchPlaceholder = searchPlaceholder,
                                    onSearchQueryChange = { viewModel.setSearchQuery(it) },
                                    onSearchClose = { viewModel.toggleSearch(false) },
                                    onNetworkClick = { showNetworkPickerModal = true },
                                    onProfileClick = { showAccountPickerModal = true },
                                    onSearchClick = { viewModel.toggleSearch() },
                                    onRefreshClick = { viewModel.triggerManualRefresh() }
                                )
                            }
                        },
                        bottomBar = {
                            BottomNavBar(
                                selectedTab = selectedTab,
                                onTabSelected = { tab ->
                                    if (selectedTab != tab) {
                                        viewModel.toggleSearch(false)
                                        viewModel.setSearchQuery("")
                                    }
                                    selectedTab = tab
                                    isViewingReader = false
                                    if (tab == NavTab.CHATS) {
                                        viewModel.loadContactsFromEngine()
                                        viewModel.loadChatDialogs()
                                    } else if (tab == NavTab.DIRECTORY) {
                                        viewModel.loadDirectoryFromEngine()
                                        viewModel.refreshDirectoryFromNetwork(force = false)
                                    } else if (tab == NavTab.GROUPS) {
                                        viewModel.loadSecretGroupsFromEngine()
                                    } else if (tab == NavTab.SETTINGS) {
                                        viewModel.loadNetworksFromEngine()
                                        viewModel.loadBlockedUsersFromEngine()
                                        viewModel.loadDownloadedFiles()
                                        viewModel.loadFileTransfers()
                                    } else if (tab == NavTab.BBS) {
                                        val echoAreas = uiState.areas.filter { it.name != "NETMAIL" }
                                        if (echoAreas.isNotEmpty() && (uiState.selectedArea == "NETMAIL" || uiState.selectedArea.isBlank())) {
                                            viewModel.selectArea(echoAreas.first().name)
                                        }
                                    }
                                }
                            )
                        }
                    ) { innerPadding ->
                        Box(
                            modifier = Modifier
                                .fillMaxSize()
                                .background(BackgroundDark)
                                .padding(innerPadding)
                        ) {
                            when (selectedTab) {
                                NavTab.BBS -> {
                                    Box(modifier = Modifier.fillMaxSize()) {
                                        BbsFeedScreen(
                                            listState = bbsFeedListState,
                                            areas = uiState.areas.filter { it.name != "NETMAIL" },
                                            selectedArea = if (uiState.selectedArea == "NETMAIL") "" else uiState.selectedArea,
                                            messages = if (uiState.areas.none { it.name != "NETMAIL" }) emptyList() else uiState.messages.filter { it.area != "NETMAIL" },
                                            searchQuery = uiState.searchQuery,
                                            timeFilter = uiState.timeFilter,
                                            filterUnreadOnly = uiState.filterUnreadOnly,
                                            filterOwnOnly = uiState.filterOwnOnly,
                                            sortMode = uiState.sortMode,
                                            selectedMessageId = uiState.selectedMessage?.id,
                                            onSelectArea = { viewModel.selectArea(it) },
                                            onSelectMessage = { msg ->
                                                viewModel.selectMessage(msg)
                                                isViewingReader = true
                                            },
                                            onToggleFold = { viewModel.toggleThreadFold(it) },
                                            onCreateArea = { name, desc -> viewModel.createArea(name, desc) },
                                            onOpenGroupChat = { viewModel.openGroupChat(uiState.selectedArea) },
                                            onOpenChatWithAuthor = { nick, pk ->
                                                viewModel.openP2pChat(nick, pk)
                                            },
                                            isKnownPeer = { pk ->
                                                val clean = pk.trim().lowercase()
                                                clean.isNotBlank() && (
                                                    uiState.contacts.any { it.pubkey.equals(clean, ignoreCase = true) || it.npub.equals(clean, ignoreCase = true) } ||
                                                    uiState.chatDialogs.any { it.peerPK.equals(clean, ignoreCase = true) }
                                                )
                                            },
                                            onRetryMessage = { id -> viewModel.retryMessage(id) },
                                            onComposeClick = { showComposeDialog = true },
                                            onSetTimeFilter = { viewModel.setTimeFilter(it) },
                                            onToggleFilterUnread = { viewModel.toggleFilterUnreadOnly() },
                                            onToggleFilterOwn = { viewModel.toggleFilterOwnOnly() },
                                            onSetSortMode = { viewModel.setSortMode(it) },
                                            onPurgeMessages = { area, days, keepOwn -> viewModel.purgeMessages(area, days, keepOwn) },
                                            onPinMessage = { area, id -> viewModel.pinMessage(area, id) },
                                            onUnpinMessage = { area -> viewModel.unpinMessage(area) },
                                            isAreaModerator = uiState.isAreaModerator,
                                            onBlockAuthor = { pubkey, nick, reason, asMod ->
                                                viewModel.blockAuthor(pubkey, nick, reason, if (asMod) uiState.selectedArea else "", asMod)
                                            },
                                            onUnblockAuthor = { pubkey ->
                                                viewModel.unblockAuthor(pubkey)
                                            },
                                            blockedUsers = uiState.blockedUsers,
                                            networkName = uiState.currentNetworkName,
                                            isTorConnected = uiState.isTorConnected,
                                            isTorRunning = uiState.isTorRunning,
                                            currentProfile = uiState.currentProfile,
                                            isSearchOpen = uiState.isSearchOpen,
                                            onSearchQueryChange = { viewModel.setSearchQuery(it) },
                                            onSearchClose = { viewModel.toggleSearch(false) },
                                            onNetworkClick = { showNetworkPickerModal = true },
                                            onProfileClick = { showAccountPickerModal = true },
                                            onSearchClick = { viewModel.toggleSearch() },
                                            onRefreshClick = { viewModel.triggerManualRefresh() }
                                        )

                                        if (isViewingReader && uiState.selectedMessage != null) {
                                            var forwardDraftToPick by remember { mutableStateOf<org.nostr.golded.viewmodel.PendingForwardDraft?>(null) }
                                            forwardDraftToPick?.let { draft ->
                                                org.nostr.golded.ui.components.ForwardRecipientPickerDialog(
                                                    dialogs = uiState.chatDialogs,
                                                    contacts = uiState.contacts,
                                                    onDismiss = { forwardDraftToPick = null },
                                                    onSelectRecipient = { nick, pk ->
                                                        forwardDraftToPick = null
                                                        isViewingReader = false
                                                        viewModel.stageForwardToDM(nick, pk, draft)
                                                    }
                                                )
                                            }
                                            MessageReaderScreen(
                                                modifier = Modifier.fillMaxSize(),
                                                message = uiState.selectedMessage!!,
                                                threadMessages = uiState.currentReadingThread,
                                                targetMsgId = uiState.readingTargetMsgId,
                                                onForwardToDM = { draft ->
                                                    viewModel.loadChatDialogs()
                                                    viewModel.loadContactsFromEngine()
                                                    forwardDraftToPick = draft
                                                },
                                                onPinMessage = { area, id -> viewModel.pinMessage(area, id) },
                                                onUnpinMessage = { area -> viewModel.unpinMessage(area) },
                                                isAreaModerator = uiState.isAreaModerator,
                                                onSelectActiveMessage = { msg -> viewModel.setActiveReadingMessage(msg) },
                                                onJoinSecretNetwork = { _, _, uri -> viewModel.joinSecretNetworkFromLink(uri) },
                                                onOpenSecretGroup = { gid ->
                                                    isViewingReader = false
                                                    selectedTab = NavTab.GROUPS
                                                    viewModel.selectSecretGroup(gid)
                                                },
                                                onBackClick = { isViewingReader = false },
                                                onReplySend = { replyText, attachPath, targetMsgId ->
                                                    val activeMsg = if (!targetMsgId.isNullOrBlank()) {
                                                        uiState.currentReadingThread.firstOrNull { it.id == targetMsgId } ?: uiState.selectedMessage
                                                    } else {
                                                        uiState.selectedMessage
                                                    } ?: return@MessageReaderScreen
                                                    val subj = if (activeMsg.subject.startsWith("Re:", ignoreCase = true)) activeMsg.subject else "Re: ${activeMsg.subject}"
                                                    viewModel.sendMessage("All", subj, replyText, isPrivate = false, replyToId = activeMsg.id, attachPath = attachPath, area = uiState.selectedArea.ifBlank { activeMsg.area })
                                                },
                                                onStartCallWithAuthor = { author ->
                                                    val authorPK = uiState.selectedMessage?.fromPK
                                                    callTargetPeer = if (!authorPK.isNullOrBlank()) authorPK else author
                                                },
                                                onSaveAttachment = { msgId ->
                                                    viewModel.saveAttachment(msgId, this@MainActivity)
                                                },
                                                onOpenAttachment = { msgId ->
                                                    viewModel.openAttachment(msgId, this@MainActivity)
                                                },
                                                onOpenExplorer = { msgId ->
                                                    viewModel.openAttachmentInExplorer(msgId, this@MainActivity)
                                                },
                                                downloadingAttachmentMsgIds = uiState.downloadingAttachmentMsgIds,
                                                onDeleteMessage = { msgId ->
                                                    viewModel.deleteMessage(msgId)
                                                    if (uiState.currentReadingThread.size <= 1) {
                                                        isViewingReader = false
                                                    }
                                                },
                                                onDeleteBranch = { msgId ->
                                                    viewModel.deleteMessageBranch(msgId)
                                                    isViewingReader = false
                                                },
                                                onBlockAuthor = { pubkey, nick, reason, asMod ->
                                                    viewModel.blockAuthor(pubkey, nick, reason, if (asMod) uiState.selectedArea else "", asMod)
                                                },
                                                onUnblockAuthor = { pubkey ->
                                                    viewModel.unblockAuthor(pubkey)
                                                },
                                                blockedUsers = uiState.blockedUsers,
                                                onOpenChatWithAuthor = { nick, pk ->
                                                    viewModel.openP2pChat(nick, pk)
                                                },
                                                isKnownPeer = { pk ->
                                                    val clean = pk.trim().lowercase()
                                                    clean.isNotBlank() && (
                                                        uiState.contacts.any { it.pubkey.equals(clean, ignoreCase = true) || it.npub.equals(clean, ignoreCase = true) } ||
                                                        uiState.chatDialogs.any { it.peerPK.equals(clean, ignoreCase = true) }
                                                    )
                                                },
                                                onOpenGroupChat = { area ->
                                                    viewModel.openGroupChat(area)
                                                },
                                                onRetryMessage = { id -> viewModel.retryMessage(id) },
                                                onUrlClick = { url -> viewModel.confirmUrl(url) }
                                            )
                                        }
                                    }
                                }
                                NavTab.DIRECTORY -> {
                                    DirectoryScreen(
                                        currentNetworkName = uiState.currentNetworkName,
                                        currentNetworkKey = uiState.currentNetworkKey,
                                        directoryUsers = uiState.directoryUsers,
                                        contacts = uiState.contacts,
                                        isDirectoryPublished = uiState.isDirectoryPublished,
                                        isLoading = uiState.isDirectoryLoading,
                                        onPublishSelf = { about -> viewModel.publishSelfToDirectory(about) },
                                        onRemoveSelf = { viewModel.removeSelfFromDirectory() },
                                        onAddContact = { nick, addr, initialMsg -> viewModel.addContact(nick, addr, initialMsg) },
                                        onOpenChat = { nick, pk -> viewModel.openP2pChat(nick, pk) },
                                        onRefresh = { viewModel.refreshDirectoryFromNetwork(force = true) }
                                    )
                                }
                                NavTab.CHATS -> {
                                    ContactsScreen(
                                        contacts = uiState.contacts,
                                        chatDialogs = uiState.chatDialogs,
                                        searchQuery = uiState.searchQuery,
                                        myNick = uiState.currentProfile ?: "You",
                                        myNpub = uiState.myNpub.ifBlank { uiState.myPubkey },
                                        directoryUsers = uiState.directoryUsers,
                                        isDirectoryPublished = uiState.isDirectoryPublished,
                                        isDirectoryLoading = uiState.isDirectoryLoading,
                                        isDirectoryOpen = uiState.isDirectoryOpen,
                                        currentNetworkName = uiState.currentNetworkName,
                                        currentNetworkKey = uiState.currentNetworkKey,
                                        onOpenDirectory = { viewModel.setDirectoryOpen(true) },
                                        onCloseDirectory = { viewModel.setDirectoryOpen(false) },
                                        onPublishToDirectory = { about -> viewModel.publishSelfToDirectory(about) },
                                        onRemoveFromDirectory = { viewModel.removeSelfFromDirectory() },
                                        onRefreshDirectory = { viewModel.refreshDirectoryFromNetwork(force = true) },
                                        onOpenChat = { nick, pk -> viewModel.openP2pChat(nick, pk) },
                                        onStartCall = { target -> callTargetPeer = target },
                                        onAddContact = { nick, addr, initialMsg -> viewModel.addContact(nick, addr, initialMsg) },
                                        onDeleteContact = { pk -> viewModel.deleteContact(pk) }
                                    )
                                }
                                NavTab.GROUPS -> {
                                    SecretGroupsScreen(
                                        groups = uiState.secretGroups,
                                        selectedGroupId = uiState.selectedSecretGroupId,
                                        messages = uiState.secretGroupMessages,
                                        voiceState = uiState.secretGroupVoiceState,
                                        contacts = uiState.contacts,
                                        searchQuery = uiState.searchQuery,
                                        chatDialogs = uiState.chatDialogs,
                                        discoveredUsers = uiState.discoveredUsers,
                                        myPubkey = uiState.myPubkey,
                                        myNpub = uiState.myNpub,
                                        onRefreshInviteContacts = {
                                            viewModel.loadContactsFromEngine()
                                            viewModel.loadChatDialogs()
                                            viewModel.loadDiscoveredUsersFromEngine()
                                        },
                                        onSelectGroup = { gid -> viewModel.selectSecretGroup(gid) },
                                        onBackFromGroup = { viewModel.backFromSecretGroup() },
                                        onCreateGroup = { title -> viewModel.createSecretGroup(title) },
                                        onInviteContact = { gid, pk -> viewModel.inviteToSecretGroup(gid, pk) },
                                        onLeaveGroup = { gid -> viewModel.leaveSecretGroup(gid) },
                                        onForceLeaveGroup = { gid -> viewModel.forceLeaveSecretGroup(gid) },
                                        onUpgradeGroupToV2 = { gid -> viewModel.upgradeSecretGroupToV2(gid) },
                                        onEnableGroupEnvSig = { gid -> viewModel.enableSecretGroupEnvSig(gid) },
                                        onPromoteAdmin = { gid, pk -> viewModel.promoteSecretGroupAdmin(gid, pk) },
                                        onDemoteAdmin = { gid, pk -> viewModel.demoteSecretGroupAdmin(gid, pk) },
                                        onRemoveMember = { gid, pk -> viewModel.removeSecretGroupMember(gid, pk) },
                                        onSendMessage = { gid, text -> viewModel.sendSecretGroupMessage(gid, text) },
                                        onSendMessageWithReply = { gid, text, replyTo -> viewModel.sendSecretGroupMessageWithReply(gid, text, replyTo) },
                                        onPrepareOutboundImage = { srcPath -> viewModel.prepareOutboundImageFile(srcPath) },
                                        onSendFile = { gid, path -> viewModel.sendSecretGroupFile(gid, path) },
                                        onDownloadFile = { gid, sid -> viewModel.downloadSecretGroupFile(gid, sid) },
                                        onJoinVoice = { gid, forceCodec2 -> viewModel.joinSecretGroupVoice(gid, forceCodec2) },
                                        onToggleForcedCodec = { viewModel.toggleSecretGroupForcedCodec() },
                                        onCycleScrambler = { viewModel.cycleSecretGroupVoiceScrambler() },
                                        onLeaveVoice = { viewModel.leaveSecretGroupVoice() },
                                        onToggleVoiceMute = { viewModel.toggleSecretGroupVoiceMute() },
                                        onToggleVoiceSpeakerphone = { viewModel.toggleSecretGroupVoiceSpeakerphone() },
                                        onSetVoicePTT = { active -> viewModel.setSecretGroupVoicePTT(active) },
                                        onOpenFile = { file -> viewModel.openFile(this@MainActivity, file) },
                                        onUrlClick = { url -> viewModel.confirmUrl(url) },
                                        onOpenChatWithAuthor = { nick, pk -> viewModel.openP2pChat(nick, pk) },
                                        onSendBurnImage = { gid, path, ttl, cap -> viewModel.sendSecretGroupBurnImage(gid, path, ttl, cap) },
                                        onUnblurBurnImage = { gid, msgId -> viewModel.unblurBurnImageBytes("sg", gid, msgId) },
                                        onBurnImageNow = { gid, msgId, burnId -> viewModel.burnImageNow("sg", gid, msgId, burnId) }
                                    )
                                }
                                NavTab.SETTINGS -> {
                                    SettingsScreen(
                                        networks = uiState.networks,
                                        blockedUsers = uiState.blockedUsers,
                                        activeFileTransfer = uiState.activeFileTransfer,
                                        fileTransfers = uiState.fileTransfers,
                                        downloadedFiles = uiState.downloadedFiles,
                                        onRefreshNetworks = { viewModel.loadNetworksFromEngine() },
                                        isTorRunning = uiState.isTorRunning,
                                        isTorConnected = uiState.isTorConnected,
                                        torProxyAddr = uiState.torProxyAddr,
                                        onSelectNetwork = { net ->
                                            isViewingReader = false
                                            selectedTab = NavTab.BBS
                                            coroutineScope.launch {
                                                bbsFeedListState.scrollToItem(0)
                                            }
                                            viewModel.selectNetwork(net)
                                        },
                                        onAddSecretNetwork = { name, key ->
                                            isViewingReader = false
                                            selectedTab = NavTab.BBS
                                            coroutineScope.launch {
                                                bbsFeedListState.scrollToItem(0)
                                            }
                                            viewModel.addCustomNetwork(name, key)
                                        },
                                        onRemoveNetwork = { key -> viewModel.removeCustomNetwork(key) },
                                        onUnblockAuthor = { pk -> viewModel.unblockAuthor(pk) },
                                        onBackupSettings = { viewModel.backupProfilesAndSettings(manual = true) },
                                        onRestoreSettings = { viewModel.restoreProfilesAndSettings(manual = true) },
                                        onCleanupContactsNoChat = { viewModel.cleanupContactsWithoutChat() },
                                        onPurgeMessages = { area, days, keepOwn -> viewModel.purgeMessages(area, days, keepOwn) },
                                        onCancelTransfer = { sessionId -> viewModel.cancelActiveTransfer(sessionId) },
                                        onRetryTransfer = { sessionId -> viewModel.retryFileTransfer(sessionId) },
                                        onDeleteTransfer = { sessionId -> viewModel.deleteTransfer(sessionId) },
                                        onAcceptTransfer = { sessionId -> viewModel.acceptIncomingFileOffer(sessionId) },
                                        onOpenFile = { file -> viewModel.openFile(this@MainActivity, file) },
                                        onShareFile = { file -> viewModel.shareFile(this@MainActivity, file) },
                                        onDeleteFile = { file -> viewModel.deleteDownloadedFile(file) },
                                        onRefreshFiles = {
                                            viewModel.loadDownloadedFiles()
                                            viewModel.loadFileTransfers()
                                        },
                                        initialSection = 0,
                                        updateInfo = uiState.updateInfo,
                                        updateProgress = uiState.updateDownloadProgress,
                                        updateStatus = uiState.updateDownloadStatus,
                                        onCheckForUpdates = { viewModel.checkForUpdates() },
                                        onInstallUpdate = { viewModel.downloadAndInstallUpdate(this@MainActivity) },
                                        privacyMode = uiState.privacyMode,
                                        onSelectPrivacyMode = { mode -> viewModel.setPrivacyMode(mode) },
                                        profileCoverTrafficEnabled = uiState.profileCoverTrafficEnabled,
                                        profileAutoLockTimeoutSec = uiState.profileAutoLockTimeoutSec,
                                        profileLockMode = uiState.profileLockMode,
                                        onUpdateProfileSecurityPolicy = { cover, sec -> viewModel.updateProfileSecurityPolicy(cover, sec) },
                                        onLockProfileNow = { viewModel.lockActiveProfile() },
                                        onConfigureProfileLock = { viewModel.openSecuritySetupForActiveProfile() },
                                        echoSigRandomEnabled = uiState.echoSigRandomEnabled,
                                        echoSigCustomText = uiState.echoSigCustomText,
                                        onSaveEchoSignature = { rand, custom -> viewModel.setEchoSignatureSettings(rand, custom) },
                                        onCheckClockStatus = { viewModel.checkClockStatusJson() },
                                        blossomStatus = uiState.blossomStatus,
                                        blossomReachableCount = uiState.blossomReachableCount,
                                        blossomTotalCount = uiState.blossomTotalCount,
                                        mediaTransportMode = uiState.mediaTransportMode,
                                        onCheckBlossom = { viewModel.checkBlossomAvailability() },
                                        onSelectMediaTransportMode = { mode -> viewModel.setMediaTransportMode(mode) }
                                    )
                                }
                            }



                            // Compose New Message Dialog with Attachment File Picker
                            if (showComposeDialog) {
                                val isDms = selectedTab == NavTab.CONTACTS || uiState.selectedArea == "NETMAIL"
                                var composeTo by remember { mutableStateOf(if (isDms) "" else "All") }
                                var composeSubj by remember { mutableStateOf(if (isDms) "Private messages" else "") }
                                var composeBody by remember { mutableStateOf("") }
                                var attachedFilePath by remember { mutableStateOf<String?>(null) }
                                var attachedFileName by remember { mutableStateOf<String?>(null) }
                                var showComposeAttachmentDialog by remember { mutableStateOf(false) }
                                var pendingCameraUri by remember { mutableStateOf<Uri?>(null) }
                                var pendingCameraFile by remember { mutableStateOf<File?>(null) }

                                val copyUriToCache: (Uri, String?) -> Pair<String, String>? = { uri, defaultExt ->
                                    try {
                                        val contentResolver = this@MainActivity.contentResolver
                                        var name: String? = null
                                        contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                                            val nameIndex = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                                            if (cursor.moveToFirst() && nameIndex >= 0) {
                                                name = cursor.getString(nameIndex)
                                            }
                                        }
                                        if (name.isNullOrBlank()) {
                                            val ext = defaultExt ?: "bin"
                                            name = "attachment_${System.currentTimeMillis()}.$ext"
                                        }
                                        val tempFile = File(this@MainActivity.cacheDir, name!!)
                                        contentResolver.openInputStream(uri)?.use { input ->
                                            FileOutputStream(tempFile).use { output ->
                                                input.copyTo(output)
                                            }
                                        }
                                        Pair(tempFile.absolutePath, name!!)
                                    } catch (e: Exception) {
                                        android.util.Log.e("NostrGoldED", "Error copying attachment: ${e.message}")
                                        null
                                    }
                                }

                                val filePickerLauncher = rememberLauncherForActivityResult(
                                    contract = ActivityResultContracts.GetContent()
                                ) { uri: Uri? ->
                                    uri?.let {
                                        val result = copyUriToCache(it, null)
                                        if (result != null) {
                                            val origFile = File(result.first)
                                            if (org.nostr.golded.util.ImageUtils.isImageAttachment(origFile.name, null)) {
                                                val optimizedFile = org.nostr.golded.util.ImageUtils.processAndCompressImageForNostr(origFile)
                                                attachedFilePath = optimizedFile.absolutePath
                                                attachedFileName = optimizedFile.name
                                            } else {
                                                attachedFilePath = result.first
                                                attachedFileName = result.second
                                            }
                                        }
                                    }
                                }

                                val galleryPickerLauncher = rememberLauncherForActivityResult(
                                    contract = ActivityResultContracts.GetContent()
                                ) { uri: Uri? ->
                                    uri?.let {
                                        val result = copyUriToCache(it, "jpg")
                                        if (result != null) {
                                            val optimizedFile = org.nostr.golded.util.ImageUtils.processAndCompressImageForNostr(File(result.first))
                                            attachedFilePath = optimizedFile.absolutePath
                                            attachedFileName = optimizedFile.name
                                        }
                                    }
                                }

                                val cameraLauncher = rememberLauncherForActivityResult(
                                    contract = ActivityResultContracts.TakePicture()
                                ) { success: Boolean ->
                                    if (success) {
                                        pendingCameraFile?.let { file ->
                                            if (file.exists() && file.length() > 0) {
                                                val optimizedFile = org.nostr.golded.util.ImageUtils.processAndCompressImageForNostr(file)
                                                attachedFilePath = optimizedFile.absolutePath
                                                attachedFileName = optimizedFile.name
                                            }
                                        }
                                    }
                                    pendingCameraUri = null
                                    pendingCameraFile = null
                                }

                                val videoLauncher = rememberLauncherForActivityResult(
                                    contract = ActivityResultContracts.CaptureVideo()
                                ) { success: Boolean ->
                                    if (success) {
                                        pendingCameraFile?.let { file ->
                                            if (file.exists() && file.length() > 0) {
                                                attachedFilePath = file.absolutePath
                                                attachedFileName = file.name
                                                if (org.nostr.golded.util.VideoStorageUtils.isSaveVideoToGalleryEnabled(this@MainActivity)) {
                                                    kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.Dispatchers.IO).launch {
                                                        org.nostr.golded.util.VideoStorageUtils.saveVideoToGallery(this@MainActivity.applicationContext, file)
                                                    }
                                                }
                                            }
                                        }
                                    }
                                    pendingCameraUri = null
                                    pendingCameraFile = null
                                }

                                val cameraPermissionLauncher = rememberLauncherForActivityResult(
                                    contract = ActivityResultContracts.RequestPermission()
                                ) { granted: Boolean ->
                                    if (granted) {
                                        try {
                                            val photoFile = File(this@MainActivity.cacheDir, "photo_${System.currentTimeMillis()}.jpg")
                                            val photoUri = FileProvider.getUriForFile(
                                                this@MainActivity,
                                                "${this@MainActivity.packageName}.fileprovider",
                                                photoFile
                                            )
                                            pendingCameraFile = photoFile
                                            pendingCameraUri = photoUri
                                            cameraLauncher.launch(photoUri)
                                        } catch (e: Exception) {
                                            android.util.Log.e("NostrGoldED", "Error launching camera: ${e.message}")
                                        }
                                    } else {
                                        android.widget.Toast.makeText(this@MainActivity, "Camera permission is required", android.widget.Toast.LENGTH_SHORT).show()
                                    }
                                }

                                val triggerCamera: () -> Unit = {
                                    val hasCamPermission = ContextCompat.checkSelfPermission(
                                        this@MainActivity,
                                        Manifest.permission.CAMERA
                                    ) == PackageManager.PERMISSION_GRANTED

                                    if (hasCamPermission) {
                                        try {
                                            val photoFile = File(this@MainActivity.cacheDir, "photo_${System.currentTimeMillis()}.jpg")
                                            val photoUri = FileProvider.getUriForFile(
                                                this@MainActivity,
                                                "${this@MainActivity.packageName}.fileprovider",
                                                photoFile
                                            )
                                            pendingCameraFile = photoFile
                                            pendingCameraUri = photoUri
                                            cameraLauncher.launch(photoUri)
                                        } catch (e: Exception) {
                                            android.util.Log.e("NostrGoldED", "Error launching camera: ${e.message}")
                                        }
                                    } else {
                                        cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
                                    }
                                }

                                val triggerVideoCamera: () -> Unit = {
                                    val hasCamPermission = ContextCompat.checkSelfPermission(
                                        this@MainActivity,
                                        Manifest.permission.CAMERA
                                    ) == PackageManager.PERMISSION_GRANTED

                                    if (hasCamPermission) {
                                        try {
                                            val videoFile = org.nostr.golded.util.VideoStorageUtils.createOutboxVideoFile(this@MainActivity)
                                            val videoUri = FileProvider.getUriForFile(
                                                this@MainActivity,
                                                "${this@MainActivity.packageName}.fileprovider",
                                                videoFile
                                            )
                                            pendingCameraFile = videoFile
                                            pendingCameraUri = videoUri
                                            videoLauncher.launch(videoUri)
                                        } catch (e: Exception) {
                                            android.util.Log.e("NostrGoldED", "Error launching video camera: ${e.message}")
                                        }
                                    } else {
                                        cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
                                    }
                                }

                                AlertDialog(
                                    onDismissRequest = { showComposeDialog = false },
                                    title = {
                                        Text(
                                            if (isDms) "New private message (Netmail)" else "New message in ${uiState.selectedArea}",
                                            color = GoldPrimary
                                        )
                                    },
                                    text = {
                                        Column(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .verticalScroll(rememberScrollState())
                                                .imePadding(),
                                            verticalArrangement = Arrangement.spacedBy(8.dp)
                                        ) {
                                            OutlinedTextField(
                                                value = composeTo,
                                                onValueChange = { composeTo = it },
                                                label = { Text(if (isDms) "To (nickname or npub)" else "To (All or nick)") },
                                                trailingIcon = {
                                                    IconButton(onClick = { showContactPickerInCompose = true }) {
                                                        Icon(
                                                            imageVector = Icons.Default.Contacts,
                                                            contentDescription = "Contacts",
                                                            tint = GoldPrimary
                                                        )
                                                    }
                                                },
                                                modifier = Modifier.fillMaxWidth()
                                            )

                                            val contactSuggestions = remember(composeTo, uiState.contacts) {
                                                if (composeTo.isBlank()) emptyList()
                                                else uiState.contacts.filter {
                                                    it.nick.contains(composeTo.trim(), ignoreCase = true) ||
                                                    it.pubkey.contains(composeTo.trim(), ignoreCase = true)
                                                }.take(5)
                                            }
                                            if (contactSuggestions.isNotEmpty()) {
                                                Row(
                                                    modifier = Modifier
                                                        .fillMaxWidth()
                                                        .padding(vertical = 2.dp),
                                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                    verticalAlignment = Alignment.CenterVertically
                                                ) {
                                                    Text("👤", fontSize = 12.sp)
                                                    Row(
                                                        modifier = Modifier
                                                            .fillMaxWidth()
                                                            .horizontalScroll(rememberScrollState()),
                                                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                                                    ) {
                                                        contactSuggestions.forEach { c ->
                                                            Surface(
                                                                shape = RoundedCornerShape(12.dp),
                                                                color = SurfaceCard,
                                                                border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.5f)),
                                                                modifier = Modifier.clickable { composeTo = c.nick }
                                                            ) {
                                                                Row(
                                                                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 3.dp),
                                                                    verticalAlignment = Alignment.CenterVertically
                                                                ) {
                                                                    Text(c.nick, fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold)
                                                                    if (c.status == "ONLINE") {
                                                                        Spacer(modifier = Modifier.width(4.dp))
                                                                        Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(NeonEmerald))
                                                                    }
                                                                }
                                                            }
                                                        }
                                                    }
                                                }
                                            }
                                            OutlinedTextField(
                                                value = composeSubj,
                                                onValueChange = { composeSubj = it },
                                                label = { Text("Subject") },
                                                modifier = Modifier.fillMaxWidth()
                                            )
                                            OutlinedTextField(
                                                value = composeBody,
                                                onValueChange = { composeBody = it },
                                                label = { Text("Message text") },
                                                modifier = Modifier.fillMaxWidth().height(120.dp)
                                            )

                                            // Privacy options row for DMs / Netmail
                                            if (isDms) {
                                                Row(
                                                    modifier = Modifier.fillMaxWidth(),
                                                    verticalAlignment = Alignment.CenterVertically,
                                                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                                                ) {
                                                    // Eph
                                                    Box(
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(6.dp))
                                                            .background(if (uiState.isEphemeralDmEnabled) Color(0xFFF59E0B).copy(alpha = 0.2f) else SurfaceCard)
                                                            .border(
                                                                width = 1.dp,
                                                                color = if (uiState.isEphemeralDmEnabled) Color(0xFFF59E0B) else SurfaceCardBorder,
                                                                shape = RoundedCornerShape(6.dp)
                                                            )
                                                            .clickable {
                                                                val nextEph = !uiState.isEphemeralDmEnabled
                                                                val nextBurn = if (nextEph) false else uiState.isBurnOnReadEnabled
                                                                viewModel.setPrivacyOptions(uiState.isGiftWrapEnabled, nextBurn, nextEph)
                                                            }
                                                            .padding(horizontal = 8.dp, vertical = 4.dp)
                                                    ) {
                                                        Text(
                                                            text = "⚡ Eph: ${if (uiState.isEphemeralDmEnabled) "ON" else "OFF"}",
                                                            color = if (uiState.isEphemeralDmEnabled) Color(0xFFF59E0B) else TextMuted,
                                                            fontSize = 11.sp,
                                                            fontWeight = FontWeight.Bold,
                                                            fontFamily = FontFamily.Monospace
                                                        )
                                                    }

                                                    // Burn
                                                    Box(
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(6.dp))
                                                            .background(if (uiState.isBurnOnReadEnabled) Color(0xFFEF4444).copy(alpha = 0.2f) else SurfaceCard)
                                                            .border(
                                                                width = 1.dp,
                                                                color = if (uiState.isBurnOnReadEnabled) Color(0xFFEF4444) else SurfaceCardBorder,
                                                                shape = RoundedCornerShape(6.dp)
                                                            )
                                                            .clickable {
                                                                val nextBurn = !uiState.isBurnOnReadEnabled
                                                                val nextEph = if (nextBurn) false else uiState.isEphemeralDmEnabled
                                                                viewModel.setPrivacyOptions(uiState.isGiftWrapEnabled, nextBurn, nextEph)
                                                            }
                                                            .padding(horizontal = 8.dp, vertical = 4.dp)
                                                    ) {
                                                        Text(
                                                            text = "🔥 Burn: ${if (uiState.isBurnOnReadEnabled) "ON" else "OFF"}",
                                                            color = if (uiState.isBurnOnReadEnabled) Color(0xFFEF4444) else TextMuted,
                                                            fontSize = 11.sp,
                                                            fontWeight = FontWeight.Bold,
                                                            fontFamily = FontFamily.Monospace
                                                        )
                                                    }
                                                }
                                            }

                                            // Attachment Preview & Picker Bar
                                            if (!attachedFilePath.isNullOrBlank()) {
                                                val isImg = attachedFileName?.let { name ->
                                                    val lower = name.lowercase()
                                                    lower.endsWith(".jpg") || lower.endsWith(".jpeg") || lower.endsWith(".png") || lower.endsWith(".webp") || lower.endsWith(".gif")
                                                } ?: false

                                            val isVideo = attachedFileName?.let { name ->
                                                val lower = name.lowercase()
                                                lower.endsWith(".mp4") || lower.endsWith(".mov") || lower.endsWith(".webm") || lower.endsWith(".mkv") || lower.endsWith(".3gp")
                                            } ?: (attachedFilePath?.lowercase()?.let { p ->
                                                p.endsWith(".mp4") || p.endsWith(".mov") || p.endsWith(".webm") || p.endsWith(".mkv") || p.endsWith(".3gp")
                                            } ?: false)

                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .padding(bottom = 6.dp)
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(SurfaceCard)
                                                    .border(width = 1.dp, color = GoldPrimary.copy(alpha = 0.3f), shape = RoundedCornerShape(8.dp))
                                                    .padding(horizontal = 8.dp, vertical = 6.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.SpaceBetween
                                            ) {
                                                Row(
                                                    verticalAlignment = Alignment.CenterVertically,
                                                    modifier = Modifier.weight(1f)
                                                ) {
                                                    if (isImg && File(attachedFilePath!!).exists()) {
                                                        val bitmap = remember(attachedFilePath) {
                                                            try {
                                                                val p = attachedFilePath!!
                                                                val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                                                                BitmapFactory.decodeFile(p, bounds)
                                                                var sample = 1
                                                                while (bounds.outWidth / (sample * 2) >= 128 && bounds.outHeight / (sample * 2) >= 128) sample *= 2
                                                                BitmapFactory.decodeFile(p, BitmapFactory.Options().apply { inSampleSize = sample })?.asImageBitmap()
                                                            } catch (_: Exception) {
                                                                null
                                                            }
                                                        }
                                                        if (bitmap != null) {
                                                            Image(
                                                                bitmap = bitmap,
                                                                contentDescription = "Photo preview",
                                                                modifier = Modifier
                                                                    .size(36.dp)
                                                                    .clip(RoundedCornerShape(4.dp))
                                                                    .border(1.dp, GoldPrimary, RoundedCornerShape(4.dp)),
                                                                contentScale = ContentScale.Crop
                                                            )
                                                            Spacer(modifier = Modifier.width(8.dp))
                                                        } else {
                                                            Icon(
                                                                imageVector = Icons.Default.Image,
                                                                contentDescription = null,
                                                                tint = GoldPrimary,
                                                                modifier = Modifier.size(20.dp)
                                                            )
                                                            Spacer(modifier = Modifier.width(8.dp))
                                                        }
                                                    } else if (isVideo) {
                                                        Icon(
                                                            imageVector = Icons.Default.Videocam,
                                                            contentDescription = null,
                                                            tint = NeonEmerald,
                                                            modifier = Modifier.size(24.dp)
                                                        )
                                                        Spacer(modifier = Modifier.width(8.dp))
                                                    } else {
                                                        Icon(
                                                            imageVector = Icons.Default.InsertDriveFile,
                                                            contentDescription = null,
                                                            tint = GoldPrimary,
                                                            modifier = Modifier.size(20.dp)
                                                        )
                                                        Spacer(modifier = Modifier.width(8.dp))
                                                    }

                                                    Column {
                                                        Text(
                                                            text = attachedFileName ?: attachedFilePath!!.substringAfterLast("/"),
                                                            color = TextPrimary,
                                                            fontSize = 12.sp,
                                                            fontFamily = FontFamily.Monospace,
                                                            fontWeight = FontWeight.Medium,
                                                            maxLines = 1
                                                        )
                                                        val fileSize = remember(attachedFilePath) {
                                                            try {
                                                                val bytes = File(attachedFilePath!!).length()
                                                                if (bytes > 1024 * 1024) String.format("%.1f MB", bytes.toDouble() / (1024.0 * 1024.0))
                                                                else String.format("%d KB", bytes / 1024)
                                                            } catch (_: Exception) { "" }
                                                        }
                                                        if (fileSize.isNotEmpty()) {
                                                            Text(
                                                                text = fileSize,
                                                                color = TextMuted,
                                                                fontSize = 10.sp,
                                                                fontFamily = FontFamily.Monospace
                                                            )
                                                        }
                                                    }
                                                }
                                                if (isVideo) {
                                                    var keepInGallery by remember { mutableStateOf(org.nostr.golded.util.VideoStorageUtils.isSaveVideoToGalleryEnabled(this@MainActivity)) }
                                                    Row(
                                                        verticalAlignment = Alignment.CenterVertically,
                                                        modifier = Modifier.padding(end = 4.dp)
                                                    ) {
                                                        Checkbox(
                                                            checked = keepInGallery,
                                                            onCheckedChange = { chk ->
                                                                keepInGallery = chk
                                                                org.nostr.golded.util.VideoStorageUtils.setSaveVideoToGalleryEnabled(this@MainActivity, chk)
                                                                if (chk && !attachedFilePath.isNullOrBlank()) {
                                                                    val f = File(attachedFilePath!!)
                                                                    if (f.exists()) {
                                                                        org.nostr.golded.util.VideoStorageUtils.saveVideoToGallery(this@MainActivity, f)
                                                                    }
                                                                }
                                                            },
                                                            colors = CheckboxDefaults.colors(checkedColor = GoldPrimary)
                                                        )
                                                        Text("To gallery", fontSize = 10.sp, color = TextPrimary)
                                                    }
                                                }
                                                IconButton(
                                                    onClick = {
                                                        attachedFilePath = null
                                                        attachedFileName = null
                                                    },
                                                    modifier = Modifier.size(24.dp)
                                                ) {
                                                    Icon(
                                                        imageVector = Icons.Default.Close,
                                                        contentDescription = "Remove attachment",
                                                        tint = HangupRed,
                                                        modifier = Modifier.size(16.dp)
                                                    )
                                                }
                                            }
                                            }

                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.SpaceBetween
                                            ) {
                                                Button(
                                                    onClick = { showComposeAttachmentDialog = true },
                                                    colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard),
                                                    border = androidx.compose.foundation.BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.5f)),
                                                    shape = RoundedCornerShape(8.dp)
                                                ) {
                                                    Icon(imageVector = Icons.Default.AttachFile, contentDescription = "Attach", tint = GoldPrimary)
                                                    Spacer(modifier = Modifier.width(4.dp))
                                                    Text(if (attachedFilePath == null) "Attach file / photo" else "Change attachment", fontSize = 12.sp, color = GoldPrimary)
                                                }
                                            }
                                        }
                                    },
                                    confirmButton = {
                                        Button(
                                            onClick = {
                                                if (composeBody.isNotBlank() || attachedFilePath != null) {
                                                    val targetVal = composeTo.ifBlank { if (isDms) "Unknown" else "All" }
                                                    viewModel.sendMessage(
                                                        target = targetVal,
                                                        subject = composeSubj.ifBlank { if (isDms) "Private messages" else "(No subject)" },
                                                        body = composeBody,
                                                        isPrivate = isDms,
                                                        attachPath = attachedFilePath,
                                                        area = if (isDms) "NETMAIL" else uiState.selectedArea
                                                    )
                                                    showComposeDialog = false
                                                    if (isDms) {
                                                        val matchedPK = uiState.contacts.firstOrNull { it.nick.equals(targetVal, ignoreCase = true) }?.pubkey ?: ""
                                                        viewModel.openP2pChat(targetVal, matchedPK)
                                                    }
                                                }
                                            },
                                            colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark)
                                        ) {
                                            Text(if (isDms) "Send E2E" else "Send", color = BackgroundDark, fontWeight = FontWeight.Bold)
                                        }
                                    },
                                    dismissButton = {
                                        TextButton(onClick = { showComposeDialog = false }) {
                                            Text("Cancel")
                                        }
                                    }
                                )

                                if (showComposeAttachmentDialog) {
                                    AttachmentSourceDialog(
                                        onDismiss = { showComposeAttachmentDialog = false },
                                        onPickCamera = { triggerCamera() },
                                        onPickVideo = { triggerVideoCamera() },
                                        onPickGallery = { galleryPickerLauncher.launch("image/*") },
                                        onPickFile = { filePickerLauncher.launch("*/*") }
                                    )
                                }

                                if (showContactPickerInCompose) {
                                    AlertDialog(
                                        onDismissRequest = { showContactPickerInCompose = false },
                                        title = { Text("👤 Select contact", color = GoldPrimary, fontFamily = FontFamily.Monospace) },
                                        text = {
                                            LazyColumn(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .heightIn(max = 240.dp),
                                                verticalArrangement = Arrangement.spacedBy(6.dp)
                                            ) {
                                                itemsIndexed(uiState.contacts, key = { index, c -> "${c.pubkey}_$index" }) { _, c ->
                                                    Row(
                                                        modifier = Modifier
                                                            .fillMaxWidth()
                                                            .clip(RoundedCornerShape(8.dp))
                                                            .background(SurfaceCard)
                                                            .clickable {
                                                                composeTo = c.nick
                                                                showContactPickerInCompose = false
                                                            }
                                                            .padding(horizontal = 10.dp, vertical = 8.dp),
                                                        verticalAlignment = Alignment.CenterVertically,
                                                        horizontalArrangement = Arrangement.SpaceBetween
                                                    ) {
                                                        Column(modifier = Modifier.weight(1f)) {
                                                            Text(c.nick, color = TextPrimary, fontWeight = FontWeight.Bold, fontSize = 13.sp)
                                                            if (c.pubkey.isNotBlank()) {
                                                                Text(c.pubkey.take(16) + "...", color = TextMuted, fontSize = 10.sp, fontFamily = FontFamily.Monospace)
                                                            }
                                                        }
                                                        Row(verticalAlignment = Alignment.CenterVertically) {
                                                            Text(c.status, color = if (c.status == "ONLINE") NeonEmerald else TextMuted, fontSize = 11.sp)
                                                            Spacer(modifier = Modifier.width(8.dp))
                                                            IconButton(
                                                                onClick = {
                                                                    val k = c.pubkey.ifBlank { c.nick }
                                                                    viewModel.deleteContact(k)
                                                                    if (c.pubkey.isNotBlank() && c.nick.isNotBlank()) {
                                                                        viewModel.deleteContact(c.nick)
                                                                    }
                                                                },
                                                                modifier = Modifier
                                                                    .size(28.dp)
                                                                    .clip(CircleShape)
                                                                    .background(HangupRed.copy(alpha = 0.15f))
                                                            ) {
                                                                Icon(
                                                                    imageVector = Icons.Default.Delete,
                                                                    contentDescription = "Delete contact",
                                                                    tint = HangupRed,
                                                                    modifier = Modifier.size(16.dp)
                                                                )
                                                            }
                                                        }
                                                    }
                                                }
                                            }
                                        },
                                        confirmButton = {
                                            TextButton(onClick = { showContactPickerInCompose = false }) {
                                                Text("Close", color = TextMuted)
                                            }
                                        },
                                        containerColor = SurfaceDark
                                    )
                                }
                            }

                        }
                    }
                } // closes innerPadding Box
            } // closes Scaffold

                // Voice Call Mode Selection Modal with dynamic capability pre-flight discovery
                callTargetPeer?.let { target ->
                    var matrixJson by remember(target) { mutableStateOf(viewModel.getCallCompatibilityMatrixSync(target)) }
                    LaunchedEffect(target) {
                        viewModel.probePeerCapabilities(target)
                        kotlinx.coroutines.delay(200)
                        matrixJson = viewModel.getCallCompatibilityMatrixSync(target)
                        kotlinx.coroutines.delay(400)
                        matrixJson = viewModel.getCallCompatibilityMatrixSync(target)
                    }

                    val modesObj = matrixJson.optJSONObject("modes")
                    val relayObj = modesObj?.optJSONObject("relay") ?: matrixJson.optJSONObject("relay")
                    val directObj = modesObj?.optJSONObject("direct") ?: matrixJson.optJSONObject("direct")

                    val relayAvail = relayObj?.optBoolean("available", true) ?: true
                    val relayRec = relayObj?.optBoolean("recommended", true) ?: true
                    val relayReason = relayObj?.optString("reason", "E2E via Nostr relays (works everywhere)") ?: "E2E via Nostr relays"

                    val isTorActive = uiState.isTorEnabled || matrixJson.optBoolean("local_tor", false) || matrixJson.optBoolean("peer_tor", false)
                    val directAvail = if (isTorActive) false else (directObj?.optBoolean("available", false) ?: false)
                    val directRec = false
                    val directReason = if (isTorActive) {
                        "Direct UDP is blocked while Tor is enabled to protect your IP address."
                    } else {
                        directObj?.optString("reason", "Direct UDP P2P (Clearnet)") ?: "Direct UDP P2P"
                    }

                    AlertDialog(
                        onDismissRequest = { callTargetPeer = null },
                        title = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("📞", fontSize = 20.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Column {
                                    Text("Voice call", color = GoldPrimary, fontWeight = FontWeight.Bold, fontSize = 16.sp, fontFamily = FontFamily.Monospace)
                                    val contactMatch = uiState.contacts.find { it.pubkey.equals(target, ignoreCase = true) || it.nick.equals(target, ignoreCase = true) }
                                    val labelText = when {
                                        contactMatch != null && contactMatch.nick != target -> "${contactMatch.nick} (${target.take(8)}...)"
                                        target.length == 64 -> "${target.take(8)}...${target.takeLast(8)}"
                                        else -> target
                                    }
                                    Text("Peer: $labelText", color = TextPrimary, fontSize = 13.sp)
                                }
                            }
                        },
                        text = {
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .verticalScroll(rememberScrollState()),
                                verticalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                Text(
                                    "Select the call transport. Compatibility is checked automatically:",
                                    fontSize = 12.sp,
                                    color = TextMuted
                                )

                                // 1. Relay Mode Card (Default)
                                Card(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clickable(enabled = relayAvail) {
                                            viewModel.startVoiceCall(target, "relay")
                                            callTargetPeer = null
                                        },
                                    colors = CardDefaults.cardColors(
                                        containerColor = if (relayRec) GoldPrimary.copy(alpha = 0.12f) else SurfaceCard
                                    ),
                                    border = BorderStroke(
                                        1.dp,
                                        if (relayRec) GoldPrimary else if (relayAvail) SurfaceCardBorder else SurfaceCardBorder.copy(alpha = 0.4f)
                                    ),
                                    shape = RoundedCornerShape(10.dp)
                                ) {
                                    Column(modifier = Modifier.padding(12.dp)) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween
                                        ) {
                                            Row(verticalAlignment = Alignment.CenterVertically) {
                                                Text("🌐", fontSize = 16.sp)
                                                Spacer(modifier = Modifier.width(8.dp))
                                                Text(
                                                    "1. Via Nostr relays",
                                                    fontWeight = FontWeight.Bold,
                                                    color = if (relayAvail) GoldPrimary else TextMuted,
                                                    fontSize = 13.sp
                                                )
                                            }
                                            Surface(
                                                color = GoldPrimary,
                                                shape = RoundedCornerShape(4.dp)
                                            ) {
                                                Text(
                                                    "DEFAULT",
                                                    color = BackgroundDark,
                                                    fontWeight = FontWeight.Bold,
                                                    fontSize = 9.sp,
                                                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp)
                                                )
                                            }
                                        }
                                        Spacer(modifier = Modifier.height(4.dp))
                                        Text(
                                            relayReason,
                                            fontSize = 11.sp,
                                            color = if (relayAvail) TextMuted else TextMuted.copy(alpha = 0.6f)
                                        )
                                    }
                                }

                                // 2. Direct P2P UDP Card (Unavailable when Tor is active)
                                Card(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clickable(enabled = directAvail) {
                                            viewModel.startVoiceCall(target, "direct")
                                            callTargetPeer = null
                                        },
                                    colors = CardDefaults.cardColors(
                                        containerColor = if (directRec) GoldPrimary.copy(alpha = 0.12f) else if (!directAvail) SurfaceCard.copy(alpha = 0.45f) else SurfaceCard
                                    ),
                                    border = BorderStroke(
                                        1.dp,
                                        if (directRec) GoldPrimary else if (directAvail) SurfaceCardBorder else SurfaceCardBorder.copy(alpha = 0.4f)
                                    ),
                                    shape = RoundedCornerShape(10.dp)
                                ) {
                                    Column(modifier = Modifier.padding(12.dp)) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween
                                        ) {
                                            Row(verticalAlignment = Alignment.CenterVertically) {
                                                Text("⚡", fontSize = 16.sp)
                                                Spacer(modifier = Modifier.width(8.dp))
                                                Text(
                                                    "2. Direct P2P (UDP)",
                                                    fontWeight = FontWeight.Bold,
                                                    color = if (directAvail) TextPrimary else TextMuted,
                                                    fontSize = 13.sp
                                                )
                                            }
                                            if (!directAvail) {
                                                Text(
                                                    if (isTorActive) "UNAVAILABLE WITH TOR" else "UNAVAILABLE",
                                                    color = HangupRed,
                                                    fontSize = 9.sp,
                                                    fontWeight = FontWeight.Bold
                                                )
                                            }
                                        }
                                        Spacer(modifier = Modifier.height(4.dp))
                                        Text(
                                            directReason,
                                            fontSize = 11.sp,
                                            color = if (directAvail) TextMuted else TextMuted.copy(alpha = 0.6f)
                                        )
                                    }
                                }
                            }
                        },
                        confirmButton = {},
                        dismissButton = {
                            TextButton(onClick = { callTargetPeer = null }) {
                                Text("Cancel", color = TextMuted)
                            }
                        },
                        containerColor = SurfaceDark,
                        tonalElevation = 6.dp
                    )
                }


                if (uiState.pendingSecuritySetupProfile.isNotBlank()) {
                    val canBio = remember(uiState.pendingSecuritySetupProfile) {
                        org.nostr.golded.security.BiometricKeyManager.canAuthenticateBiometricOrCredential(this@MainActivity)
                    }
                    val isExistingActive = uiState.currentProfileName.orEmpty().equals(uiState.pendingSecuritySetupProfile, ignoreCase = true) ||
                        uiState.currentProfile.orEmpty().equals(uiState.pendingSecuritySetupProfile, ignoreCase = true)
                    org.nostr.golded.ui.components.ProfileSecuritySetupDialog(
                        profileName = uiState.pendingSecuritySetupProfile,
                        canUseBiometric = canBio,
                        initialPrivacyMode = if (isExistingActive) uiState.privacyMode else "secret",
                        isSaving = uiState.isSecuritySetupSaving,
                        externalError = uiState.securitySetupError,
                        onConfirm = { pMode, csPreset, lockMode, autoLockSec, coverTraffic, pass, rec ->
                            viewModel.finalizeProfileSecuritySetup(
                                activity = this@MainActivity,
                                privacyMode = pMode,
                                csPreset = csPreset,
                                lockMode = lockMode,
                                autoLockTimeoutSec = autoLockSec,
                                coverTrafficEnabled = coverTraffic,
                                passphrase = pass,
                                recoveryPassword = rec
                            )
                        }
                    )
                }

                uiState.pendingUnlockAccount?.let { unlockAcc ->
                    org.nostr.golded.ui.components.ProfileUnlockDialog(
                        profileName = unlockAcc.nickname.ifBlank { unlockAcc.profileName },
                        lockMode = uiState.pendingUnlockLockMode,
                        hasRecovery = uiState.pendingUnlockHasRecovery,
                        keyInvalidated = uiState.pendingUnlockKeyInvalidated,
                        errorMessage = uiState.pendingUnlockError,
                        onUnlockBiometric = { viewModel.unlockPendingAccountWithBiometric(this@MainActivity) },
                        onUnlockPassphrase = { pass -> viewModel.unlockPendingAccountWithPassphrase(pass) },
                        onUnlockRecovery = { rec, rebind ->
                            viewModel.unlockPendingAccountWithRecovery(rec, rebind, this@MainActivity)
                        },
                        onCancel = { viewModel.dismissPendingUnlock() }
                    )
                }

                if (uiState.showPrivacyModeOnboardingDialog) {
                    org.nostr.golded.ui.components.PrivacyModeOnboardingDialog(
                        initialMode = uiState.privacyMode,
                        onConfirm = { mode -> viewModel.setPrivacyMode(mode) }
                    )
                }

                if (uiState.showOrbotRequiredDialog) {
                    org.nostr.golded.ui.components.OrbotRequiredDialog(
                        onDismiss = { viewModel.dismissOrbotRequiredDialog() }
                    )
                }

                // Incoming DM / E2E Direct Message Notification Modal
                if (uiState.incomingDM.isIncoming && !uiState.activeChat.isOpen) {
                    val dm = uiState.incomingDM
                    AlertDialog(
                        onDismissRequest = { viewModel.dismissIncomingDM() },
                        title = {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(40.dp)
                                        .clip(CircleShape)
                                        .background(GoldPrimary.copy(alpha = 0.2f))
                                        .border(1.dp, GoldPrimary, CircleShape),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text(
                                        text = dm.fromNick.take(2).uppercase(),
                                        color = GoldPrimary,
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 14.sp,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                                Spacer(modifier = Modifier.width(10.dp))
                                Column {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        Text("✉️", fontSize = 14.sp)
                                        Spacer(modifier = Modifier.width(4.dp))
                                        Text(
                                            text = "Private message",
                                            fontWeight = FontWeight.Bold,
                                            color = GoldPrimary,
                                            fontSize = 15.sp,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                    Text(
                                        text = "From: ${dm.fromNick}${if (dm.dateStr.isNotBlank()) " · " + dm.dateStr else ""}",
                                        fontSize = 11.sp,
                                        color = TextMuted,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                            }
                        },
                        text = {
                            Column(
                                modifier = Modifier.fillMaxWidth(),
                                verticalArrangement = Arrangement.spacedBy(8.dp)
                            ) {
                                if (dm.subject.isNotBlank()) {
                                    Text(
                                        text = "Subject: ${dm.subject}",
                                        fontSize = 13.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = TextPrimary,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(SurfaceCard)
                                        .border(1.dp, SurfaceCardBorder, RoundedCornerShape(10.dp))
                                        .padding(12.dp)
                                ) {
                                    Text(
                                        text = dm.snippet.ifBlank { dm.body }.ifBlank { "🔒 Encrypted E2E message" },
                                        fontSize = 12.sp,
                                        color = TextSecondary,
                                        fontFamily = FontFamily.Monospace,
                                        maxLines = 5
                                    )
                                }
                            }
                        },
                        confirmButton = {
                            Column(
                                modifier = Modifier.fillMaxWidth(),
                                verticalArrangement = Arrangement.spacedBy(8.dp)
                            ) {
                                Button(
                                    onClick = {
                                        viewModel.openIncomingDMInChat(dm.fromNick, dm.fromPK)
                                    },
                                    modifier = Modifier.fillMaxWidth(),
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Text(
                                        text = "💬 Open private chat",
                                        color = BackgroundDark,
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 13.sp
                                    )
                                }



                                TextButton(
                                    onClick = { viewModel.dismissIncomingDM() },
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Text(
                                        text = "✕ Close (read later)",
                                        color = TextMuted,
                                        fontSize = 12.sp
                                    )
                                }
                            }
                        },
                        containerColor = SurfaceDark,
                        tonalElevation = 8.dp
                    )
                }

                // Incoming Large File Offer Modal Dialog (Always on top of all screens including Chat)
                if (uiState.incomingFileOffer != null && uiState.incomingFileOffer!!.isIncoming) {
                    val offer = uiState.incomingFileOffer!!
                    AlertDialog(
                        onDismissRequest = { viewModel.rejectIncomingFileOffer(offer.sessionId) },
                        title = {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(40.dp)
                                        .clip(CircleShape)
                                        .background(GoldPrimary.copy(alpha = 0.2f)),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text("📁", fontSize = 20.sp)
                                }
                                Spacer(modifier = Modifier.width(12.dp))
                                Column {
                                    Text(
                                        text = "Incoming file",
                                        fontSize = 15.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = TextPrimary
                                    )
                                    Text(
                                        text = "from ${offer.senderNick}",
                                        fontSize = 12.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = GoldPrimary
                                    )
                                }
                            }
                        },
                        text = {
                            Column(
                                modifier = Modifier.fillMaxWidth(),
                                verticalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(SurfaceCard)
                                        .border(1.dp, SurfaceCardBorder, RoundedCornerShape(10.dp))
                                        .padding(12.dp)
                                ) {
                                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                        Row(verticalAlignment = Alignment.CenterVertically) {
                                            Text("📄 ", fontSize = 16.sp)
                                            Text(
                                                text = offer.fileName,
                                                fontSize = 14.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = TextPrimary,
                                                fontFamily = FontFamily.Monospace,
                                                maxLines = 2
                                            )
                                        }
                                        Text(
                                            text = "Size: ${viewModel.formatFileSize(offer.fileSize)} · 🌐 Nostr Relay E2E",
                                            fontSize = 12.sp,
                                            color = NeonEmerald,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                }
                                if (offer.text.isNotBlank()) {
                                    Text(
                                        text = "\"${offer.text}\"",
                                        fontSize = 12.sp,
                                        color = TextSecondary,
                                        fontFamily = FontFamily.Monospace,
                                        fontStyle = androidx.compose.ui.text.font.FontStyle.Italic
                                    )
                                }
                            }
                        },
                        confirmButton = {
                            Button(
                                onClick = { viewModel.acceptIncomingFileOffer(offer.sessionId) },
                                modifier = Modifier.fillMaxWidth(),
                                colors = ButtonDefaults.buttonColors(containerColor = NeonEmerald),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text(
                                    text = "📥 Accept and download",
                                    color = BackgroundDark,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 13.sp
                                )
                            }
                        },
                        dismissButton = {
                            TextButton(
                                onClick = { viewModel.rejectIncomingFileOffer(offer.sessionId) },
                                modifier = Modifier.fillMaxWidth()
                            ) {
                                Text(
                                    text = "✕ Decline",
                                    color = Color(0xFFEF4444),
                                    fontSize = 12.sp
                                )
                            }
                        },
                        containerColor = SurfaceDark,
                        tonalElevation = 8.dp
                    )
                }

                // Exit Confirmation Dialog
                if (showExitConfirmDialog) {
                    AlertDialog(
                        onDismissRequest = { showExitConfirmDialog = false },
                        title = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    text = "■ EXIT APPLICATION",
                                    color = Color(0xFFEF4444),
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 15.sp
                                )
                            }
                        },
                        text = {
                            Text(
                                text = "Exit VOQ?\nThe background network service and message delivery will be stopped.",
                                color = TextSecondary,
                                fontFamily = FontFamily.Monospace,
                                fontSize = 13.sp
                            )
                        },
                        confirmButton = {
                            Button(
                                onClick = {
                                    showExitConfirmDialog = false
                                    exitApp()
                                },
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = Color(0xFFEF4444),
                                    contentColor = Color.White
                                ),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text("Exit", fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Bold)
                            }
                        },
                        dismissButton = {
                            OutlinedButton(
                                onClick = { showExitConfirmDialog = false },
                                colors = ButtonDefaults.outlinedButtonColors(
                                    contentColor = TextSecondary
                                ),
                                border = BorderStroke(1.dp, SurfaceCardBorder),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text("Cancel", fontFamily = FontFamily.Monospace)
                            }
                        },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(12.dp)
                    )
                }

                // External Link Confirmation Dialog ("open or block")
                uiState.activeUrlConfirm?.let { url ->
                    LinkConfirmDialog(
                        url = url,
                        isBlocked = viewModel.isDomainBlocked(url),
                        onProceed = {
                            viewModel.proceedUrl(this@MainActivity, url)
                            viewModel.dismissUrlConfirm()
                        },
                        onBlock = {
                            viewModel.toggleBlockDomain(url)
                        },
                        onCopy = {
                            viewModel.copyToClipboard(url)
                        },
                        onDismiss = {
                            viewModel.dismissUrlConfirm()
                        }
                    )
                }

                // Large Encrypted Media Confirmation Dialog (>64 MiB default Android limit)
                uiState.pendingLargeMediaConfirm?.let { pending ->
                    AlertDialog(
                        onDismissRequest = { viewModel.dismissLargeMediaConfirm() },
                        title = {
                            Text(
                                text = "Large Encrypted Media",
                                color = Color(0xFFF59E0B),
                                fontWeight = FontWeight.Bold
                            )
                        },
                        text = {
                            Text(
                                text = "This encrypted file exceeds the default 64 MiB mobile decryption limit. Whole-file decryption requires holding the file in memory and may cause high RAM usage or an out-of-memory crash.\n\n${pending.reason}\n\nDownload and decrypt anyway?",
                                color = TextPrimary
                            )
                        },
                        confirmButton = {
                            Button(
                                onClick = { viewModel.confirmLargeMediaDownload() },
                                colors = ButtonDefaults.buttonColors(containerColor = Color(0xFFF59E0B), contentColor = BackgroundDark)
                            ) {
                                Text("Download Anyway", fontWeight = FontWeight.Bold)
                            }
                        },
                        dismissButton = {
                            TextButton(onClick = { viewModel.dismissLargeMediaConfirm() }) {
                                Text("Cancel", color = TextSecondary)
                            }
                        },
                        containerColor = SurfaceDark,
                        shape = RoundedCornerShape(12.dp)
                    )
                }

                uiState.pendingBlockedBlossomDownload?.let { blocked ->
                    org.nostr.golded.ui.components.BlossomBlockedDownloadDialog(
                        pending = blocked,
                        onRequestViaRelays = { msgId -> viewModel.requestMediaViaRelays(msgId) },
                        onDismiss = { viewModel.dismissBlockedBlossomDialog() }
                    )
                }

                // Blocking overlay while idle temporary-file cleanup is running
                uiState.maintenanceMessage?.let { maintMsg ->
                    Box(
                        modifier = Modifier
                            .fillMaxSize()
                            .background(Color.Black.copy(alpha = 0.80f))
                            .clickable(enabled = true, onClick = {}),
                        contentAlignment = Alignment.Center
                    ) {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            modifier = Modifier
                                .background(SurfaceDark, RoundedCornerShape(12.dp))
                                .border(1.dp, Color(0xFFF59E0B), RoundedCornerShape(12.dp))
                                .padding(horizontal = 24.dp, vertical = 20.dp)
                        ) {
                            CircularProgressIndicator(
                                color = Color(0xFFF59E0B),
                                modifier = Modifier.size(32.dp)
                            )
                            Spacer(modifier = Modifier.height(12.dp))
                            Text(
                                text = maintMsg,
                                color = Color(0xFFF59E0B),
                                fontWeight = FontWeight.Bold
                            )
                        }
                    }
                }

                // 👁️‍🗨️ L/33/ Cyber-Masonic Super-Elevated Incoming Call Card (Over Lockscreen & App)
                AnimatedVisibility(
                    visible = uiState.incomingCall.isIncoming,
                    enter = slideInVertically(initialOffsetY = { -it }) + fadeIn(),
                    exit = slideOutVertically(targetOffsetY = { -it }) + fadeOut(),
                    modifier = Modifier.fillMaxWidth()
                ) {
                    val incoming = uiState.incomingCall
                    val isPqcCall = incoming.isPQC
                    val modeColor = when (incoming.mode) {
                        "tor" -> GoldPrimary
                        "relay" -> Color(0xFF38BDF8)
                        else -> NeonEmerald
                    }

                    // Pulsing Glow Animation for 80s Cyberpunk / Esoteric Matrix effect
                    val infiniteTransition = rememberInfiniteTransition(label = "pulse_glow")
                    val glowAlpha by infiniteTransition.animateFloat(
                        initialValue = 0.45f,
                        targetValue = 1.0f,
                        animationSpec = infiniteRepeatable(
                            animation = tween(durationMillis = 750, easing = LinearEasing),
                            repeatMode = RepeatMode.Reverse
                        ),
                        label = "glow_alpha"
                    )

                    val callerHash = remember(incoming.caller, incoming.callerPK) {
                        if (incoming.callerPK.length >= 8) {
                            incoming.callerPK.take(8)
                        } else {
                            try {
                                val md5 = java.security.MessageDigest.getInstance("MD5")
                                val digest = md5.digest(incoming.caller.toByteArray())
                                digest.joinToString("") { "%02x".format(it) }.take(8)
                            } catch (_: Exception) {
                                "33a10f9b"
                            }
                        }
                    }

                    Surface(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 10.dp, vertical = 18.dp)
                            .clip(CutCornerShape(topStart = 16.dp, bottomEnd = 16.dp, topEnd = 6.dp, bottomStart = 6.dp))
                            .border(
                                width = 1.5.dp,
                                brush = Brush.linearGradient(
                                    if (isPqcCall) {
                                        listOf(
                                            Color(0xFFA855F7).copy(alpha = glowAlpha),
                                            GoldPrimary.copy(alpha = glowAlpha),
                                            Color(0xFFA855F7).copy(alpha = 0.6f)
                                        )
                                    } else {
                                        listOf(
                                            GoldPrimary.copy(alpha = glowAlpha),
                                            NeonEmerald.copy(alpha = glowAlpha),
                                            GoldSecondary.copy(alpha = 0.6f)
                                        )
                                    }
                                ),
                                shape = CutCornerShape(topStart = 16.dp, bottomEnd = 16.dp, topEnd = 6.dp, bottomStart = 6.dp)
                            ),
                        color = Color(0xFF0A0D0C),
                        tonalElevation = 24.dp,
                        shadowElevation = 32.dp,
                        shape = CutCornerShape(topStart = 16.dp, bottomEnd = 16.dp, topEnd = 6.dp, bottomStart = 6.dp)
                    ) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .background(
                                    Brush.verticalGradient(
                                        listOf(
                                            Color(0xFF0D1210),
                                            Color(0xFF060807)
                                        )
                                    )
                                )
                                .padding(16.dp)
                        ) {
                            // Top Bar: Masonic Lodge Emblem + Transport Security Badge
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = if (isPqcCall) "⚛️ L/33/ · 33°" else "👁️‍🗨️ L/33/ · 33°",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Black,
                                    color = if (isPqcCall) Color(0xFFA855F7) else GoldPrimary,
                                    letterSpacing = 0.5.sp,
                                    maxLines = 1,
                                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                )
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp)
                                ) {
                                    if (isPqcCall) {
                                        Surface(
                                            color = Color(0xFFA855F7).copy(alpha = 0.18f),
                                            shape = RoundedCornerShape(4.dp),
                                            border = BorderStroke(0.8.dp, Color(0xFFA855F7).copy(alpha = 0.8f))
                                        ) {
                                            Text(
                                                text = "⚛️ PQC",
                                                fontSize = 9.sp,
                                                fontFamily = FontFamily.Monospace,
                                                fontWeight = FontWeight.Bold,
                                                color = Color(0xFFA855F7),
                                                modifier = Modifier.padding(horizontal = 5.dp, vertical = 2.dp)
                                            )
                                        }
                                    }
                                    Surface(
                                        color = modeColor.copy(alpha = 0.12f),
                                        shape = RoundedCornerShape(4.dp),
                                        border = BorderStroke(0.5.dp, modeColor.copy(alpha = 0.6f))
                                    ) {
                                        val shortBadge = when (incoming.mode) {
                                            "tor" -> "🧅 TOR"
                                            "relay" -> "🌐 RELAY"
                                            else -> "⚡ P2P"
                                        }
                                        Text(
                                            text = shortBadge,
                                            fontSize = 9.sp,
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = FontWeight.Bold,
                                            color = modeColor,
                                            modifier = Modifier.padding(horizontal = 5.dp, vertical = 2.dp)
                                        )
                                    }
                                }
                            }

                            Spacer(modifier = Modifier.height(14.dp))

                            // Middle: Cyber-Seal Avatar + Caller Data
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                // Sacred Geometry / Masonic Hexagonal Avatar Box
                                Box(
                                    modifier = Modifier
                                        .size(50.dp)
                                        .clip(CutCornerShape(10.dp))
                                        .background(Color(0xFF0F1713))
                                        .border(
                                            width = 1.5.dp,
                                            brush = Brush.sweepGradient(
                                                if (isPqcCall) {
                                                    listOf(Color(0xFFA855F7), GoldPrimary, Color(0xFFA855F7))
                                                } else {
                                                    listOf(NeonEmerald, GoldPrimary, NeonEmerald)
                                                }
                                            ),
                                            shape = CutCornerShape(10.dp)
                                        ),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text(
                                        text = incoming.caller.take(2).uppercase().ifBlank { "🗝️" },
                                        color = if (isPqcCall) Color(0xFFA855F7) else NeonEmerald,
                                        fontSize = 17.sp,
                                        fontWeight = FontWeight.Black,
                                        fontFamily = FontFamily.Monospace
                                    )
                                    // Small 33° degree marker in bottom corner
                                    Box(
                                        modifier = Modifier
                                            .align(Alignment.BottomEnd)
                                            .padding(2.dp)
                                            .clip(RoundedCornerShape(2.dp))
                                            .background(if (isPqcCall) Color(0xFFA855F7) else GoldPrimary)
                                            .padding(horizontal = 2.dp)
                                    ) {
                                        Text(
                                            text = if (isPqcCall) "PQC" else "33°",
                                            fontSize = 7.sp,
                                            fontWeight = FontWeight.Bold,
                                            fontFamily = FontFamily.Monospace,
                                            color = Color.Black
                                        )
                                    }
                                }

                                Spacer(modifier = Modifier.width(12.dp))

                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = incoming.caller.ifBlank { "SOVEREIGN_PEER" },
                                        fontSize = 17.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Black,
                                        color = TextPrimary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                    Spacer(modifier = Modifier.height(2.dp))
                                    Text(
                                        text = "ID: $callerHash",
                                        fontSize = 10.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Medium,
                                        color = if (isPqcCall) Color(0xFFA855F7) else GoldSecondary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                    Text(
                                        text = "Secure voice stream",
                                        fontSize = 9.5.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = if (isPqcCall) Color(0xFFA855F7).copy(alpha = 0.8f) else TextSecondary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                }
                            }

                            Spacer(modifier = Modifier.height(12.dp))

                            // Cryptographic Oscilloscope Waveform & Handshake Banner
                            Surface(
                                modifier = Modifier.fillMaxWidth(),
                                color = Color(0xFF060A08),
                                shape = RoundedCornerShape(6.dp),
                                border = BorderStroke(
                                    0.5.dp,
                                    if (isPqcCall) Color(0xFFA855F7).copy(alpha = 0.5f) else NeonEmerald.copy(alpha = 0.3f)
                                )
                            ) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 8.dp, vertical = 5.dp),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Text(
                                        text = if (isPqcCall) "▶ ∿ ∿ QUANTUM STREAM ∿ ∿" else "▶ ∿ ∿ SECURE STREAM ∿ ∿",
                                        fontSize = 9.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = if (isPqcCall) Color(0xFFA855F7).copy(alpha = glowAlpha) else NeonEmerald.copy(alpha = glowAlpha),
                                        modifier = Modifier.weight(1f),
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                    Spacer(modifier = Modifier.width(6.dp))
                                    Text(
                                        text = if (isPqcCall) "FIPS-203" else "ZERO-LOG",
                                        fontSize = 8.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Black,
                                        color = if (isPqcCall) Color(0xFFA855F7) else GoldPrimary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(2.dp))
                                            .background(
                                                (if (isPqcCall) Color(0xFFA855F7) else GoldPrimary).copy(alpha = 0.18f)
                                            )
                                            .padding(horizontal = 4.dp, vertical = 1.dp)
                                    )
                                }
                            }

                            Spacer(modifier = Modifier.height(14.dp))

                            // Retro-Terminal 80s/90s Cyber Action Buttons
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                // 🔴 SEVER LINK / DECLINE
                                Button(
                                    onClick = { viewModel.rejectIncomingCall() },
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(46.dp),
                                    shape = CutCornerShape(topStart = 8.dp, bottomEnd = 8.dp),
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = Color(0xFF2A0D0D)
                                    ),
                                    border = BorderStroke(1.dp, Color(0xFFEF4444)),
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.CallEnd,
                                        contentDescription = "Decline",
                                        tint = Color(0xFFF87171),
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(
                                        text = "[ ✕ DECLINE ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = Color(0xFFFCA5A5)
                                    )
                                }

                                // 🟢 DECRYPT & CONNECT / ACCEPT
                                Button(
                                    onClick = { viewModel.acceptIncomingCall() },
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(46.dp),
                                    shape = CutCornerShape(topStart = 8.dp, bottomEnd = 8.dp),
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = NeonEmerald.copy(alpha = 0.25f)
                                    ),
                                    border = BorderStroke(
                                        width = 1.5.dp,
                                        brush = Brush.horizontalGradient(
                                            listOf(NeonEmerald, GoldPrimary.copy(alpha = glowAlpha))
                                        )
                                    ),
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.Call,
                                        contentDescription = "Accept",
                                        tint = NeonEmerald,
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(
                                        text = "[ ⚡ ACCEPT ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Black,
                                        color = NeonEmerald
                                    )
                                }
                            }
                        }
                    }

                    // Floating Minimized Call Bar
                    if (uiState.activeCall.isActive && uiState.activeCall.isMinimized) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(top = 10.dp, start = 12.dp, end = 12.dp),
                            contentAlignment = Alignment.TopCenter
                        ) {
                            Surface(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clickable { viewModel.maximizeCall() },
                                color = SurfaceDark,
                                shape = RoundedCornerShape(12.dp),
                                border = BorderStroke(1.5.dp, NeonEmerald),
                                shadowElevation = 10.dp
                            ) {
                                Row(
                                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween
                                ) {
                                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                                        Box(
                                            modifier = Modifier
                                                .size(10.dp)
                                                .clip(CircleShape)
                                                .background(if (uiState.activeCall.isPeerSpeaking || uiState.activeCall.isMeSpeaking) NeonEmerald else GoldPrimary)
                                        )
                                        Spacer(modifier = Modifier.width(8.dp))
                                        Column {
                                            val scramblerSuffix = when (uiState.activeCall.scramblerMode) {
                                                "deep" -> " · 🎭 Cyber"
                                                "female" -> " · 👩 Female"
                                                else -> ""
                                            }
                                            Text(
                                                text = "📞 Call: ${uiState.activeCall.peerNick} (${uiState.activeCall.durationFormatted})$scramblerSuffix",
                                                fontFamily = FontFamily.Monospace,
                                                fontWeight = FontWeight.Bold,
                                                fontSize = 12.sp,
                                                color = GoldPrimary
                                            )
                                            Text(
                                                text = if (uiState.activeCall.isMuted) "Microphone muted · Tap to expand" else "On air · Tap to expand",
                                                fontFamily = FontFamily.Monospace,
                                                fontSize = 10.sp,
                                                color = TextMuted
                                            )
                                        }
                                    }
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        IconButton(
                                            onClick = { viewModel.toggleMute() },
                                            modifier = Modifier.size(36.dp)
                                        ) {
                                            Icon(
                                                imageVector = if (uiState.activeCall.isMuted) Icons.Default.MicOff else Icons.Default.Mic,
                                                contentDescription = "Mute",
                                                tint = if (uiState.activeCall.isMuted) HangupRed else NeonEmerald,
                                                modifier = Modifier.size(20.dp)
                                            )
                                        }
                                        Spacer(modifier = Modifier.width(4.dp))
                                        IconButton(
                                            onClick = { viewModel.endVoiceCall() },
                                            modifier = Modifier.size(36.dp)
                                        ) {
                                            Icon(
                                                imageVector = Icons.Default.CallEnd,
                                                contentDescription = "End",
                                                tint = HangupRed,
                                                modifier = Modifier.size(20.dp)
                                            )
                                        }
                                    }
                                }
                            }
                        }
                    }
                }

                            // Software Update Notification Dialog / Banner
                            val upd = uiState.updateInfo
                            val curCodeUpd = BuildConfig.VERSION_CODE
                            val curNameUpd = BuildConfig.VERSION_NAME
                            val cleanCurUpd = curNameUpd.trim().lowercase().removePrefix("v")
                            val cleanUpdName = upd?.updateVersionName?.trim()?.lowercase()?.removePrefix("v") ?: ""
                            val isSameOrOlderUpd = upd != null && (
                                (upd.updateVersionCode > 0 && upd.updateVersionCode <= curCodeUpd) ||
                                (cleanCurUpd.isNotBlank() && cleanUpdName.isNotBlank() && cleanCurUpd == cleanUpdName)
                            )
                            val hasInstallError = uiState.updateDownloadProgress < 0 && !uiState.updateDownloadStatus.isNullOrBlank()
                            if (upd != null && upd.hasUpdate && !isSameOrOlderUpd && ((upd.updateVersionCode > upd.dismissedVersion && upd.updateVersionCode != suppressedUpdateDialogVersion) || showUpdateModalDialog || hasInstallError)) {
                                androidx.compose.ui.window.Dialog(
                                    onDismissRequest = {
                                        suppressedUpdateDialogVersion = upd.updateVersionCode
                                        showUpdateModalDialog = false
                                        viewModel.clearUpdateError()
                                        viewModel.dismissUpdate(upd.updateVersionCode)
                                    }
                                ) {
                                    Surface(
                                        shape = RoundedCornerShape(16.dp),
                                        color = Color(0xFF13151F),
                                        border = BorderStroke(
                                            1.5.dp,
                                            Brush.horizontalGradient(
                                                listOf(GoldPrimary, GoldPrimary.copy(alpha = 0.5f), GoldPrimary)
                                            )
                                        ),
                                        shadowElevation = 24.dp,
                                        modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 16.dp)
                                    ) {
                                        Column(
                                            modifier = Modifier.padding(18.dp)
                                        ) {
                                            // Top Header Row
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                                modifier = Modifier.fillMaxWidth()
                                            ) {
                                                Row(verticalAlignment = Alignment.CenterVertically) {
                                                    Box(
                                                        modifier = Modifier
                                                            .size(40.dp)
                                                            .clip(RoundedCornerShape(10.dp))
                                                            .background(GoldPrimary.copy(alpha = 0.15f))
                                                            .border(1.dp, GoldPrimary.copy(alpha = 0.4f), RoundedCornerShape(10.dp)),
                                                        contentAlignment = Alignment.Center
                                                    ) {
                                                        Text(text = "🚀", fontSize = 22.sp)
                                                    }
                                                    Spacer(modifier = Modifier.width(10.dp))
                                                    Column {
                                                        Text(
                                                            text = stringResource(R.string.update_new_available),
                                                            fontSize = 10.sp,
                                                            fontWeight = FontWeight.Bold,
                                                            color = GoldPrimary,
                                                            fontFamily = FontFamily.Monospace,
                                                            letterSpacing = 1.sp
                                                        )
                                                        Text(
                                                            text = "VOQ v${upd.updateVersionName}",
                                                            fontSize = 15.sp,
                                                            fontWeight = FontWeight.Bold,
                                                            color = Color.White,
                                                            fontFamily = FontFamily.Monospace
                                                        )
                                                    }
                                                }
                                            }

                                            Spacer(modifier = Modifier.height(12.dp))

                                            // Metadata Badges (Version diff, Size, Signers)
                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(Color(0xFF1B1E2B))
                                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                                verticalAlignment = Alignment.CenterVertically
                                            ) {
                                                Text(
                                                    text = "v${upd.currentVersionName} (${upd.currentVersionCode}) ➜ v${upd.updateVersionName} (${upd.updateVersionCode})",
                                                    fontSize = 11.sp,
                                                    color = Color(0xFF38BDF8),
                                                    fontWeight = FontWeight.Medium,
                                                    fontFamily = FontFamily.Monospace
                                                )
                                                if (upd.artifactSize > 0) {
                                                    val mb = String.format("%.1f MB", upd.artifactSize.toDouble() / (1024 * 1024))
                                                    Text(
                                                        text = "📦 $mb",
                                                        fontSize = 11.sp,
                                                        color = TextMuted,
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                }
                                            }

                                            if (upd.releasedAt > 0) {
                                                val dateStr = try {
                                                    java.text.SimpleDateFormat("dd.MM.yyyy HH:mm", java.util.Locale.getDefault()).format(java.util.Date(upd.releasedAt * 1000L))
                                                } catch (_: Throwable) { "" }
                                                if (dateStr.isNotEmpty()) {
                                                    Spacer(modifier = Modifier.height(4.dp))
                                                    Text(
                                                        text = "📅 " + stringResource(R.string.update_released_at, dateStr),
                                                        fontSize = 10.sp,
                                                        color = Color(0xFFE2E8F0),
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                }
                                            }

                                            if (upd.signerIds.isNotEmpty()) {
                                                Spacer(modifier = Modifier.height(4.dp))
                                                val quorumStr = if (upd.validSignerCount > 0) " (${upd.validSignerCount}/10 PQC)" else ""
                                                Text(
                                                    text = "✍️ " + stringResource(R.string.update_signers, upd.signerIds.joinToString(", ")) + quorumStr,
                                                    fontSize = 10.sp,
                                                    color = Color(0xFFA5B4FC),
                                                    fontFamily = FontFamily.Monospace
                                                )
                                            }

                                            // Release Notes Container
                                            Spacer(modifier = Modifier.height(10.dp))
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                modifier = Modifier.padding(bottom = 4.dp)
                                            ) {
                                                Text(text = "📋", fontSize = 12.sp)
                                                Spacer(modifier = Modifier.width(6.dp))
                                                Text(
                                                    text = stringResource(R.string.update_release_notes_label) + ":",
                                                    fontSize = 10.sp,
                                                    fontWeight = FontWeight.Bold,
                                                    color = GoldPrimary,
                                                    fontFamily = FontFamily.Monospace,
                                                    letterSpacing = 0.5.sp
                                                )
                                            }

                                            Box(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .heightIn(min = 60.dp, max = 200.dp)
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(Color(0xFF0A0C14))
                                                    .border(1.dp, Color(0xFF282C3C), RoundedCornerShape(8.dp))
                                                    .verticalScroll(rememberScrollState())
                                                    .padding(10.dp)
                                            ) {
                                                Text(
                                                    text = if (upd.releaseNotes.isNotBlank()) upd.releaseNotes else stringResource(R.string.update_default_release_notes),
                                                    fontSize = 11.sp,
                                                    color = TextPrimary,
                                                    fontFamily = FontFamily.Monospace,
                                                    lineHeight = 16.sp
                                                )
                                            }

                                            // Progress / Error Indicator
                                            if (uiState.updateDownloadProgress >= 0) {
                                                Spacer(modifier = Modifier.height(10.dp))
                                                Text(
                                                    text = uiState.updateDownloadStatus ?: stringResource(R.string.update_downloading, uiState.updateDownloadProgress),
                                                    fontSize = 11.sp,
                                                    color = GoldPrimary,
                                                    fontFamily = FontFamily.Monospace
                                                )
                                                Spacer(modifier = Modifier.height(4.dp))
                                                LinearProgressIndicator(
                                                    progress = { (uiState.updateDownloadProgress.coerceIn(0, 100)) / 100f },
                                                    modifier = Modifier.fillMaxWidth().height(6.dp),
                                                    color = GoldPrimary,
                                                    trackColor = SurfaceCard
                                                )
                                            } else if (!uiState.updateDownloadStatus.isNullOrBlank()) {
                                                Spacer(modifier = Modifier.height(10.dp))
                                                Surface(
                                                    color = Color(0xFF2B1215),
                                                    border = BorderStroke(1.dp, Color(0xFFF87171).copy(alpha = 0.5f)),
                                                    shape = RoundedCornerShape(8.dp),
                                                    modifier = Modifier.fillMaxWidth()
                                                ) {
                                                    Text(
                                                        text = "⚠️ ${uiState.updateDownloadStatus}",
                                                        fontSize = 11.sp,
                                                        lineHeight = 16.sp,
                                                        color = Color(0xFFF87171),
                                                        fontFamily = FontFamily.Monospace,
                                                        modifier = Modifier.padding(10.dp)
                                                    )
                                                }
                                            }

                                            Spacer(modifier = Modifier.height(14.dp))
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                horizontalArrangement = Arrangement.End,
                                                verticalAlignment = Alignment.CenterVertically
                                            ) {
                                                Button(
                                                    onClick = {
                                                        suppressedUpdateDialogVersion = upd.updateVersionCode
                                                        showUpdateModalDialog = false
                                                        viewModel.clearUpdateError()
                                                        viewModel.dismissUpdate(upd.updateVersionCode)
                                                    },
                                                    colors = ButtonDefaults.buttonColors(containerColor = Color(0xFF1F2330)),
                                                    border = BorderStroke(1.dp, Color(0xFF333A4D)),
                                                    shape = RoundedCornerShape(8.dp),
                                                    contentPadding = PaddingValues(horizontal = 14.dp, vertical = 9.dp)
                                                ) {
                                                    Text(
                                                        text = stringResource(R.string.update_later_btn),
                                                        fontSize = 12.sp,
                                                        color = TextSecondary,
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                }
                                                if (uiState.updateDownloadProgress < 0) {
                                                    Spacer(modifier = Modifier.width(10.dp))
                                                    Button(
                                                        onClick = {
                                                            suppressedUpdateDialogVersion = upd.updateVersionCode
                                                            showUpdateModalDialog = false
                                                            viewModel.downloadAndInstallUpdate(this@MainActivity)
                                                        },
                                                        colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary),
                                                        shape = RoundedCornerShape(8.dp),
                                                        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 9.dp)
                                                    ) {
                                                        Text(
                                                            text = if (!uiState.updateDownloadStatus.isNullOrBlank()) stringResource(R.string.update_retry_btn) else stringResource(R.string.update_install_btn),
                                                            fontSize = 12.sp,
                                                            color = BackgroundDark,
                                                            fontWeight = FontWeight.Bold,
                                                            fontFamily = FontFamily.Monospace
                                                        )
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                            }

                            var showInstallPermPrompt by remember {
                                val prefs = getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                                val alreadyAsked = prefs.getBoolean("asked_install_permission_on_launch", false)
                                val needsPerm = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !packageManager.canRequestPackageInstalls()
                                mutableStateOf(needsPerm && !alreadyAsked)
                            }
                            if (showInstallPermPrompt && Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                                androidx.compose.ui.window.Dialog(
                                    onDismissRequest = {
                                        getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                                            .edit().putBoolean("asked_install_permission_on_launch", true).apply()
                                        showInstallPermPrompt = false
                                    }
                                ) {
                                    Surface(
                                        shape = RoundedCornerShape(14.dp),
                                        color = Color(0xFF141720),
                                        border = BorderStroke(1.5.dp, GoldPrimary),
                                        modifier = Modifier.fillMaxWidth()
                                    ) {
                                        Column(modifier = Modifier.padding(18.dp)) {
                                            Text(
                                                text = "🔐 Update Permission",
                                                fontSize = 15.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = GoldPrimary,
                                                fontFamily = FontFamily.Monospace
                                            )
                                            Spacer(modifier = Modifier.height(10.dp))
                                            Text(
                                                text = "To allow VOQ to install OTA updates directly without extra prompts, please allow installing apps from this source.",
                                                fontSize = 12.sp,
                                                lineHeight = 18.sp,
                                                color = TextPrimary
                                            )
                                            Spacer(modifier = Modifier.height(14.dp))
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                horizontalArrangement = Arrangement.End,
                                                verticalAlignment = Alignment.CenterVertically
                                            ) {
                                                Button(
                                                    onClick = {
                                                        getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                                                            .edit().putBoolean("asked_install_permission_on_launch", true).apply()
                                                        showInstallPermPrompt = false
                                                    },
                                                    colors = ButtonDefaults.buttonColors(containerColor = Color(0xFF1F2330)),
                                                    border = BorderStroke(1.dp, Color(0xFF333A4D)),
                                                    shape = RoundedCornerShape(8.dp),
                                                    contentPadding = PaddingValues(horizontal = 14.dp, vertical = 9.dp)
                                                ) {
                                                    Text(
                                                        text = stringResource(R.string.update_later_btn),
                                                        fontSize = 12.sp,
                                                        color = TextSecondary,
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                }
                                                Spacer(modifier = Modifier.width(10.dp))
                                                Button(
                                                    onClick = {
                                                        getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
                                                            .edit().putBoolean("asked_install_permission_on_launch", true).apply()
                                                        showInstallPermPrompt = false
                                                        try {
                                                            startActivity(
                                                                Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES).apply {
                                                                    data = Uri.parse("package:$packageName")
                                                                }
                                                            )
                                                        } catch (_: Throwable) {}
                                                    },
                                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary),
                                                    shape = RoundedCornerShape(8.dp),
                                                    contentPadding = PaddingValues(horizontal = 16.dp, vertical = 9.dp)
                                                ) {
                                                    Text(
                                                        text = "Allow",
                                                        fontSize = 12.sp,
                                                        color = BackgroundDark,
                                                        fontWeight = FontWeight.Bold,
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                    }
                }
            }
        }

    override fun onStart() {
        super.onStart()
        viewModel.onAppForegrounded()
    }

    private var lastUserActivityTouchMs: Long = 0L

    override fun onUserInteraction() {
        super.onUserInteraction()
        val now = System.currentTimeMillis()
        if (now - lastUserActivityTouchMs >= 60_000L) {
            lastUserActivityTouchMs = now
            viewModel.touchUserActivity()
        }
    }

    override fun onResume() {
        super.onResume()
        viewModel.touchUserActivity()
        viewModel.onResume()
        checkPendingUpdateInstallation()
    }

    private fun checkPendingUpdateInstallation() {
        val prefs = getSharedPreferences("golded_updates", Context.MODE_PRIVATE)
        val isWaitingPermission = prefs.getBoolean("waiting_for_install_permission", false)
        val isWaitingForeground = prefs.getBoolean("waiting_for_foreground_install", false)
        if (!isWaitingPermission && !isWaitingForeground) {
            return
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !packageManager.canRequestPackageInstalls()) {
            if (isWaitingPermission) {
                viewModel.onInstallPermissionCheckFailed(this)
            } else {
                val staged = prefs.getString("pending_staged_apk", null)
                prefs.edit()
                    .remove("waiting_for_foreground_install")
                    .putBoolean("waiting_for_install_permission", true)
                    .apply()
                viewModel.onInstallPermissionCheckFailed(this)
                if (!staged.isNullOrBlank()) {
                    val manageIntent = Intent(android.provider.Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES).apply {
                        data = android.net.Uri.parse("package:$packageName")
                    }
                    startActivity(manageIntent)
                }
            }
            return
        }
        val staged = prefs.getString("pending_staged_apk", null)
        prefs.edit()
            .remove("waiting_for_install_permission")
            .remove("waiting_for_foreground_install")
            .remove("pending_staged_apk")
            .apply()
        viewModel.clearStagedApkPath()
        if (staged != null) {
            val apk = java.io.File(staged)
            if (apk.exists() && apk.length() > 0) {
                Log.i("NostrGoldED", "Resuming pending update installation for APK: $staged")
                viewModel.installStagedApk(this, apk)
            }
        }
    }

    override fun onStop() {
        super.onStop()
        viewModel.onAppBackgrounded()
    }

    override fun onNewIntent(intent: Intent?) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleNotificationIntent(intent)
    }

    fun setLockscreenDisplayEnabled(enabled: Boolean) {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
                setShowWhenLocked(enabled)
                setTurnScreenOn(enabled)
            }
            @Suppress("DEPRECATION")
            if (enabled) {
                window.addFlags(
                    WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
                    WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON or
                    WindowManager.LayoutParams.FLAG_DISMISS_KEYGUARD or
                    WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
                )
            } else {
                window.clearFlags(
                    WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
                    WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON or
                    WindowManager.LayoutParams.FLAG_DISMISS_KEYGUARD or
                    WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
                )
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "Lockscreen display setup error: ${e.message}")
        }
    }

    private fun setupLockscreenDisplay() {
        setLockscreenDisplayEnabled(true)
    }

    private fun handleNotificationIntent(intent: Intent?) {
        if (intent == null) return
        if ((intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0) {
            Log.d("NostrGoldED", "Activity launched from history, ignoring stale notification intent actions")
            return
        }
        try {
            val action = intent.action
            try {
                intent.action = null
            } catch (_: Throwable) {}

            when (action) {
                org.nostr.golded.viewmodel.MainViewModel.ACTION_START_UPDATE_INSTALL -> {
                    viewModel.downloadAndInstallUpdate(this)
                    return
                }
                org.nostr.golded.viewmodel.MainViewModel.ACTION_DISMISS_UPDATE -> {
                    val ver = try { intent.getIntExtra("EXTRA_DISMISS_VERSION", 0) } catch (_: Throwable) { 0 }
                    if (ver > 0) {
                        viewModel.dismissUpdate(ver)
                    }
                    return
                }
                CallNotificationHelper.ACTION_ACCEPT_CALL -> {
                    CallNotificationHelper.stopVibration(this)
                    CallNotificationHelper.dismissIncomingCallNotification(this)
                    viewModel.acceptIncomingCall()
                    return
                }
                CallNotificationHelper.ACTION_DECLINE_CALL -> {
                    CallNotificationHelper.stopVibration(this)
                    CallNotificationHelper.dismissIncomingCallNotification(this)
                    viewModel.rejectIncomingCall()
                    return
                }
            }
            val langExtra = try { intent.getStringExtra("EXTRA_SET_LANGUAGE") } catch (_: Throwable) { null }
            if (langExtra != null) {
                try { intent.removeExtra("EXTRA_SET_LANGUAGE") } catch (_: Throwable) {}
                org.nostr.golded.util.LocaleHelper.setLocale(this, langExtra)
                recreate()
                return
            }
            val isIncomingCall = try { intent.getBooleanExtra("EXTRA_INCOMING_CALL", false) } catch (_: Throwable) { false }
            try { intent.removeExtra("EXTRA_INCOMING_CALL") } catch (_: Throwable) {}
            if (isIncomingCall) {
                setupLockscreenDisplay()
            }
            val nick = try { intent.getStringExtra("EXTRA_OPEN_CHAT_NICK") } catch (_: Throwable) { null }
            val pk = try { intent.getStringExtra("EXTRA_OPEN_CHAT_PK") } catch (_: Throwable) { null }
            try { intent.removeExtra("EXTRA_OPEN_CHAT_NICK") } catch (_: Throwable) {}
            try { intent.removeExtra("EXTRA_OPEN_CHAT_PK") } catch (_: Throwable) {}
            if (!nick.isNullOrBlank() || !pk.isNullOrBlank()) {
                viewModel.openIncomingDMInChat(nick ?: "Peer", pk ?: "")
            }

            // Handle OS-level voq:// deep links (queued safely until profile/unlock completes)
            val dataUri = intent.data
            if (dataUri != null) {
                val rawUri = dataUri.toString()
                try {
                    intent.data = null
                } catch (_: Throwable) {}
                val scheme = dataUri.scheme?.lowercase()
                if (scheme == "voq") {
                    viewModel.enqueueDeepLink(rawUri)
                }
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "handleNotificationIntent warning: ${e.message}")
        }
    }
}

