package org.nostr.golded.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*
import org.nostr.golded.viewmodel.ActiveFileTransferState
import org.nostr.golded.viewmodel.BlockedUserModel
import org.nostr.golded.viewmodel.ContactModel
import org.nostr.golded.viewmodel.DownloadedFileInfo
import org.nostr.golded.viewmodel.FileTransferModel
import org.nostr.golded.viewmodel.NetworkModel
import org.nostr.golded.ui.components.PortraitCaptureActivity
import org.nostr.golded.ui.components.QrCodeDialog
import org.nostr.golded.util.QrCodeUtils
import androidx.activity.compose.rememberLauncherForActivityResult
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import org.nostr.golded.BuildConfig
import java.io.File
import android.content.Context
import android.widget.Toast
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

@Composable
fun SettingsScreen(
    networks: List<NetworkModel>,
    blockedUsers: List<BlockedUserModel> = emptyList(),
    activeFileTransfer: ActiveFileTransferState? = null,
    fileTransfers: List<FileTransferModel> = emptyList(),
    downloadedFiles: List<DownloadedFileInfo> = emptyList(),
    onSelectNetwork: (NetworkModel) -> Unit = {},
    onAddSecretNetwork: (name: String, key: String) -> Unit = { _, _ -> },
    onRemoveNetwork: (key: String) -> Unit = {},
    onUnblockAuthor: (pubkey: String) -> Unit = {},
    onBackupSettings: () -> Unit = {},
    onRestoreSettings: () -> Unit = {},
    onCleanupContactsNoChat: () -> Unit = {},
    onPurgeMessages: ((area: String, days: Int, keepOwn: Boolean) -> Unit)? = null,
    onCancelTransfer: (sessionId: String) -> Unit = {},
    onRetryTransfer: (sessionId: String) -> Unit = {},
    onDeleteTransfer: (sessionId: String) -> Unit = {},
    onAcceptTransfer: (sessionId: String) -> Unit = {},
    onOpenFile: (File) -> Unit = {},
    onShareFile: (File) -> Unit = {},
    onDeleteFile: (File) -> Unit = {},
    onRefreshFiles: () -> Unit = {},
    onRefreshNetworks: () -> Unit = {},
    isTorRunning: Boolean = false,
    isTorConnected: Boolean = false,
    torProxyAddr: String = "",
    initialSection: Int = 0,
    updateInfo: org.nostr.golded.viewmodel.AppUpdateInfo? = null,
    updateProgress: Int = -1,
    updateStatus: String? = null,
    onCheckForUpdates: () -> Unit = {},
    onInstallUpdate: () -> Unit = {},
    privacyMode: String = "normal",
    onSelectPrivacyMode: (String) -> Unit = {},
    profileCoverTrafficEnabled: Boolean = true,
    profileAutoLockTimeoutSec: Int = -1,
    profileLockMode: String = "none",
    onUpdateProfileSecurityPolicy: (Boolean, Int) -> Unit = { _, _ -> },
    onLockProfileNow: () -> Unit = {},
    onConfigureProfileLock: () -> Unit = {},
    echoSigRandomEnabled: Boolean = false,
    echoSigCustomText: String = "",
    onSaveEchoSignature: (Boolean, String) -> Unit = { _, _ -> },
    onCheckClockStatus: () -> String = { """{"state":"local","status":"unknown","synced":false,"offset_sec":0,"relay_count":0,"last_sync_ts":0}""" },
    blossomStatus: String = "unknown",
    blossomReachableCount: Int = 0,
    blossomTotalCount: Int = 5,
    mediaTransportMode: String = "auto",
    onCheckBlossom: () -> Unit = {},
    onSelectMediaTransportMode: (String) -> Unit = {},
    modifier: Modifier = Modifier
) {
    val hasTorProxy = (isTorRunning || isTorConnected) && torProxyAddr.isNotBlank()
    val torParts = if (hasTorProxy && torProxyAddr.contains(":")) torProxyAddr.split(":") else listOf("127.0.0.1", "9050")
    val torIp = torParts.getOrNull(0) ?: "127.0.0.1"
    val torPort = torParts.getOrNull(1) ?: "9050"

    var selectedSection by remember(initialSection) { mutableStateOf(initialSection.coerceIn(0, 4)) }
    LaunchedEffect(initialSection) {
        selectedSection = initialSection.coerceIn(0, 4)
    }
    LaunchedEffect(Unit) {
        onRefreshNetworks()
    }
    var showAddNetworkDialog by remember { mutableStateOf(false) }
    var selectedNetworkForQr by remember { mutableStateOf<NetworkModel?>(null) }
    var networkToDelete by remember { mutableStateOf<NetworkModel?>(null) }
    var inputNetName by remember { mutableStateOf("") }
    var inputNetKey by remember { mutableStateOf("") }

    val qrScannerLauncher = rememberLauncherForActivityResult(
        contract = ScanContract()
    ) { result ->
        if (result.contents != null) {
            val netInfo = QrCodeUtils.parseNetworkUri(result.contents)
            if (netInfo != null) {
                inputNetKey = netInfo.key
                if (!netInfo.name.isNullOrBlank()) {
                    inputNetName = netInfo.name
                }
                showAddNetworkDialog = true
            }
        }
    }

    val qrPromptNet = stringResource(R.string.qr_scan_prompt_net)
    val launchQrScanner = {
        val options = ScanOptions().apply {
            setPrompt(qrPromptNet)
            setBeepEnabled(true)
            setOrientationLocked(true)
            setCaptureActivity(PortraitCaptureActivity::class.java)
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setCameraId(0)
        }
        qrScannerLauncher.launch(options)
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
            .padding(16.dp)
    ) {
        // App Info & Version Header Card
        Surface(
            shape = RoundedCornerShape(12.dp),
            color = SurfaceDark,
            border = androidx.compose.foundation.BorderStroke(1.dp, SurfaceCardBorder),
            modifier = Modifier.fillMaxWidth()
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(
                        modifier = Modifier
                            .size(34.dp)
                            .clip(CircleShape)
                            .background(GoldPrimary.copy(alpha = 0.15f))
                            .border(1.dp, GoldPrimary.copy(alpha = 0.5f), CircleShape),
                        contentAlignment = Alignment.Center
                    ) {
                        Icon(
                            imageVector = Icons.Default.Info,
                            contentDescription = "Version",
                            tint = GoldPrimary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                    Spacer(modifier = Modifier.width(10.dp))
                    Column {
                        Text(
                            text = "Nostr GoldEd Mobile",
                            color = TextPrimary,
                            fontWeight = FontWeight.Bold,
                            fontSize = 13.sp,
                            fontFamily = FontFamily.Monospace
                        )
                        Text(
                            text = stringResource(R.string.client_tagline),
                            color = TextMuted,
                            fontSize = 10.sp,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(6.dp))
                        .background(GoldPrimary.copy(alpha = 0.18f))
                        .border(1.dp, GoldPrimary, RoundedCornerShape(6.dp))
                        .padding(horizontal = 8.dp, vertical = 4.dp)
                ) {
                    Text(
                        text = "v${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})",
                        color = GoldPrimary,
                        fontWeight = FontWeight.Bold,
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(12.dp))

        // Section Switcher Tabs
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(10.dp))
                .background(SurfaceDark)
                .padding(4.dp)
        ) {
            val tabs = listOf(
                "🛡️ ${stringResource(R.string.settings_tab_mode)}" to 0,
                "🌐 ${stringResource(R.string.tab_networks)}" to 1,
                "📁 ${stringResource(R.string.tab_files)}" to 2,
                "🚫 ${stringResource(R.string.tab_blacklist)}" to 3,
                "⚙️ ${stringResource(R.string.tab_other)}" to 4
            )
            tabs.forEach { (title, idx) ->
                val isSelected = selectedSection == idx
                Button(
                    onClick = { selectedSection = idx },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (isSelected) GoldPrimary else SurfaceDark,
                        contentColor = if (isSelected) BackgroundDark else TextSecondary
                    ),
                    shape = RoundedCornerShape(8.dp),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 2.dp, vertical = 6.dp)
                ) {
                    Text(
                        text = title,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 10.sp,
                        maxLines = 1,
                        fontWeight = if (isSelected) FontWeight.Bold else FontWeight.Normal,
                        color = if (isSelected) BackgroundDark else TextSecondary
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(16.dp))

        when (selectedSection) {
            0 -> {
                val context = LocalContext.current
                val orbotInstalled = remember { org.nostr.golded.util.OrbotHelper.isOrbotInstalled(context) }
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    Text(
                        text = stringResource(R.string.privacy_mode_title),
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = GoldPrimary
                    )
                    Text(
                        text = stringResource(R.string.privacy_mode_subtitle),
                        fontSize = 12.sp,
                        color = TextSecondary
                    )
                    org.nostr.golded.ui.components.PrivacyModeOptionCard(
                        title = "🧅 ${stringResource(R.string.privacy_mode_secret_title)}",
                        description = stringResource(R.string.privacy_mode_secret_desc),
                        isSelected = privacyMode == "secret",
                        accentColor = TorGreen,
                        onClick = { onSelectPrivacyMode("secret") }
                    )
                    org.nostr.golded.ui.components.PrivacyModeOptionCard(
                        title = "🌐 ${stringResource(R.string.privacy_mode_normal_title)}",
                        description = stringResource(R.string.privacy_mode_normal_desc),
                        isSelected = privacyMode != "secret",
                        accentColor = GoldPrimary,
                        onClick = { onSelectPrivacyMode("normal") }
                    )
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(SurfaceDark)
                            .border(1.dp, GoldPrimary.copy(alpha = 0.25f), RoundedCornerShape(10.dp))
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Text(
                            text = "Profile Protection & Auto-Lock",
                            fontSize = 13.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = GoldPrimary
                        )
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { onUpdateProfileSecurityPolicy(!profileCoverTrafficEnabled, profileAutoLockTimeoutSec) }
                        ) {
                            Checkbox(
                                checked = profileCoverTrafficEnabled,
                                onCheckedChange = { checked -> onUpdateProfileSecurityPolicy(checked, profileAutoLockTimeoutSec) }
                            )
                            Text(stringResource(R.string.cover_traffic_label), fontSize = 12.sp, color = Color.White)
                        }
                        if (profileLockMode != "none") {
                            Text("Auto-Lock Timeout", fontSize = 11.sp, color = TextSecondary)
                            @OptIn(ExperimentalLayoutApi::class)
                            FlowRow(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                verticalArrangement = Arrangement.spacedBy(4.dp)
                            ) {
                                listOf(-1 to "Never", 0 to "Immediate", 60 to "1m", 300 to "5m", 900 to "15m").forEach { (sec, lbl) ->
                                    FilterChip(
                                        selected = profileAutoLockTimeoutSec == sec,
                                        onClick = { onUpdateProfileSecurityPolicy(profileCoverTrafficEnabled, sec) },
                                        label = { Text(lbl, fontSize = 11.sp) }
                                    )
                                }
                            }
                            Button(
                                onClick = onLockProfileNow,
                                colors = ButtonDefaults.buttonColors(containerColor = AccentCrimson, contentColor = Color.White),
                                modifier = Modifier.fillMaxWidth()
                            ) {
                                Text("🔒 Lock Profile Now", fontWeight = FontWeight.Bold)
                            }
                        }
                        OutlinedButton(
                            onClick = onConfigureProfileLock,
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Text("🛡️ Configure Profile Lock / Biometrics", fontSize = 12.sp)
                        }
                    }
                    if (privacyMode == "secret" && !hasTorProxy) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(AccentCrimson.copy(alpha = 0.1f))
                                .border(1.dp, AccentCrimson.copy(alpha = 0.5f), RoundedCornerShape(10.dp))
                                .padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            Text(
                                text = stringResource(R.string.privacy_mode_secret_waiting_tor),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace,
                                color = AccentCrimson
                            )
                            Text(
                                text = stringResource(R.string.orbot_required_desc),
                                fontSize = 11.sp,
                                color = TextSecondary,
                                lineHeight = 16.sp
                            )
                            if (orbotInstalled) {
                                Button(
                                    onClick = { org.nostr.golded.util.OrbotHelper.launchOrbot(context) },
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = TorGreen,
                                        contentColor = BackgroundDark
                                    ),
                                    shape = RoundedCornerShape(8.dp),
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Text(
                                        text = stringResource(R.string.orbot_launch_btn),
                                        fontWeight = FontWeight.Bold,
                                        fontFamily = FontFamily.Monospace,
                                        fontSize = 12.sp
                                    )
                                }
                            } else {
                                Text(
                                    text = stringResource(R.string.orbot_not_installed_hint),
                                    fontSize = 11.sp,
                                    color = TextMuted
                                )
                            }
                        }
                    }

                    // Blossom Media Servers Availability & Media Delivery Transport Card
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(SurfaceDark)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(10.dp))
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(
                                text = "🌐 ${stringResource(R.string.blossom_status_title)}",
                                fontSize = 13.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                            TextButton(
                                onClick = onCheckBlossom,
                                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp)
                            ) {
                                Text(
                                    text = stringResource(R.string.blossom_check_btn),
                                    color = GoldPrimary,
                                    fontFamily = FontFamily.Monospace,
                                    fontSize = 11.sp
                                )
                            }
                        }

                        val (statusLabel, statusColor, adviceText) = when (blossomStatus) {
                            "checking" -> Triple(stringResource(R.string.blossom_status_checking), GoldPrimary, "")
                            "reachable" -> Triple(
                                stringResource(R.string.blossom_status_reachable, blossomReachableCount, blossomTotalCount),
                                TorGreen,
                                stringResource(R.string.blossom_status_advice_reachable)
                            )
                            "degraded" -> Triple(
                                stringResource(R.string.blossom_status_degraded, blossomReachableCount, blossomTotalCount),
                                GoldPrimary,
                                stringResource(R.string.blossom_status_advice_blocked)
                            )
                            "blocked" -> Triple(
                                stringResource(R.string.blossom_status_blocked, blossomReachableCount, blossomTotalCount),
                                AccentCrimson,
                                stringResource(R.string.blossom_status_advice_blocked)
                            )
                            else -> Triple(stringResource(R.string.blossom_check_btn), TextMuted, "")
                        }

                        Text(
                            text = statusLabel,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            color = statusColor
                        )
                        if (adviceText.isNotBlank()) {
                            Text(
                                text = adviceText,
                                fontSize = 11.sp,
                                color = TextSecondary,
                                lineHeight = 15.sp
                            )
                        }

                        HorizontalDivider(color = SurfaceCardBorder)

                        Text(
                            text = stringResource(R.string.media_transport_title),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            color = TextPrimary
                        )
                        val transportOptions = listOf(
                            "auto" to stringResource(R.string.media_transport_auto),
                            "relay_only" to stringResource(R.string.media_transport_relay_only)
                        )
                        transportOptions.forEach { (modeKey, modeLabel) ->
                            val selected = mediaTransportMode.equals(modeKey, ignoreCase = true)
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(if (selected) GoldPrimary.copy(alpha = 0.14f) else BackgroundDark)
                                    .border(1.dp, if (selected) GoldPrimary else SurfaceCardBorder, RoundedCornerShape(6.dp))
                                    .clickable { onSelectMediaTransportMode(modeKey) }
                                    .padding(horizontal = 8.dp, vertical = 6.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                RadioButton(
                                    selected = selected,
                                    onClick = { onSelectMediaTransportMode(modeKey) },
                                    colors = RadioButtonDefaults.colors(selectedColor = GoldPrimary, unselectedColor = TextMuted),
                                    modifier = Modifier.size(18.dp)
                                )
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    text = modeLabel,
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = if (selected) GoldPrimary else TextSecondary
                                )
                            }
                        }
                    }

                    // Echo Auto-Signature Settings Card
                    var sigRandomState by remember(echoSigRandomEnabled) { mutableStateOf(echoSigRandomEnabled) }
                    var sigCustomState by remember(echoSigCustomText) { mutableStateOf(echoSigCustomText) }
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(SurfaceDark)
                            .border(1.dp, GoldPrimary.copy(alpha = 0.45f), RoundedCornerShape(10.dp))
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Text(
                            text = "✍️ ${stringResource(R.string.settings_echo_sig_title)}",
                            fontSize = 14.sp,
                            fontWeight = FontWeight.Bold,
                            color = GoldPrimary
                        )
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Text(
                                text = stringResource(R.string.settings_echo_sig_random_label),
                                fontSize = 12.sp,
                                color = TextSecondary,
                                modifier = Modifier.weight(1f).padding(end = 8.dp)
                            )
                            Switch(
                                checked = sigRandomState,
                                onCheckedChange = {
                                    sigRandomState = it
                                    onSaveEchoSignature(it, sigCustomState)
                                },
                                colors = SwitchDefaults.colors(
                                    checkedThumbColor = BackgroundDark,
                                    checkedTrackColor = GoldPrimary
                                )
                            )
                        }
                        OutlinedTextField(
                            value = sigCustomState,
                            onValueChange = { sigCustomState = it },
                            placeholder = {
                                Text(
                                    text = stringResource(R.string.settings_echo_sig_custom_placeholder),
                                    fontSize = 12.sp,
                                    color = TextMuted
                                )
                            },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                unfocusedBorderColor = SurfaceCardBorder,
                                focusedTextColor = TextPrimary,
                                unfocusedTextColor = TextPrimary
                            )
                        )
                        Button(
                            onClick = {
                                onSaveEchoSignature(sigRandomState, sigCustomState)
                                android.widget.Toast.makeText(
                                    context,
                                    context.getString(R.string.settings_echo_sig_saved),
                                    android.widget.Toast.LENGTH_SHORT
                                ).show()
                            },
                            colors = ButtonDefaults.buttonColors(
                                containerColor = GoldPrimary,
                                contentColor = BackgroundDark
                            ),
                            shape = RoundedCornerShape(8.dp),
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Text(
                                text = stringResource(R.string.settings_echo_sig_save_btn),
                                fontWeight = FontWeight.Bold
                            )
                        }
                    }
                }
            }
            1 -> {
                // Tor Status & SOCKS5 Proxy Card in Networks Section
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(SurfaceDark)
                        .border(
                            1.dp,
                            if (hasTorProxy) TorGreen.copy(alpha = 0.5f) else SurfaceCardBorder,
                            RoundedCornerShape(10.dp)
                        )
                        .padding(12.dp)
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(text = "🧅", fontSize = 16.sp)
                            Spacer(modifier = Modifier.width(8.dp))
                            Column {
                                Text(
                                    text = stringResource(R.string.tor_status_title),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.Bold,
                                    color = TextPrimary,
                                    fontFamily = FontFamily.Monospace
                                )
                                Text(
                                    text = stringResource(if (hasTorProxy) R.string.tor_status_active else R.string.tor_status_inactive),
                                    fontSize = 10.sp,
                                    color = if (hasTorProxy) TorGreen else TextMuted,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(if (hasTorProxy) TorGreen.copy(alpha = 0.15f) else AccentCrimson.copy(alpha = 0.15f))
                                .border(1.dp, if (hasTorProxy) TorGreen else AccentCrimson.copy(alpha = 0.6f), RoundedCornerShape(6.dp))
                                .padding(horizontal = 8.dp, vertical = 3.dp)
                        ) {
                            Text(
                                text = if (hasTorProxy) "SOCKS5 $torIp:$torPort" else stringResource(R.string.tor_missing_badge),
                                fontSize = 10.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = if (hasTorProxy) TorGreen else AccentCrimson
                            )
                        }
                    }
                }

                Spacer(modifier = Modifier.height(12.dp))

                // Networks List
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text(
                        text = stringResource(R.string.networks_available),
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = GoldPrimary
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        IconButton(
                            onClick = launchQrScanner,
                            modifier = Modifier.size(32.dp)
                        ) {
                            Icon(imageVector = Icons.Default.QrCodeScanner, contentDescription = "Scan Network QR", tint = GoldPrimary)
                        }
                        IconButton(
                            onClick = {
                                inputNetName = ""
                                inputNetKey = ""
                                showAddNetworkDialog = true
                            },
                            modifier = Modifier.size(32.dp)
                        ) {
                            Icon(imageVector = Icons.Default.Add, contentDescription = "Add Network", tint = GoldPrimary)
                        }
                    }
                }

                Spacer(modifier = Modifier.height(8.dp))

                val visibleNetworks = remember(networks) {
                    networks.filter {
                        !org.nostr.golded.util.NetworkProfileDefaults.isLegacyTestNetworkKey(it.key)
                    }
                }

                if (visibleNetworks.isEmpty()) {
                    Card(
                        shape = RoundedCornerShape(12.dp),
                        colors = CardDefaults.cardColors(containerColor = SurfaceDark),
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(vertical = 12.dp)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                    ) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(20.dp),
                            horizontalAlignment = Alignment.CenterHorizontally
                        ) {
                            Text(
                                text = stringResource(R.string.network_list_empty),
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                            Spacer(modifier = Modifier.height(8.dp))
                            Text(
                                text = stringResource(R.string.network_list_hint),
                                fontSize = 12.sp,
                                color = TextSecondary,
                                textAlign = androidx.compose.ui.text.style.TextAlign.Center
                            )
                            Row(
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Button(
                                    onClick = {
                                        inputNetName = ""
                                        inputNetKey = ""
                                        showAddNetworkDialog = true
                                    },
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Icon(imageVector = Icons.Default.Add, contentDescription = null, modifier = Modifier.size(16.dp))
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(stringResource(R.string.add_network), fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                                }
                                Button(
                                    onClick = onRefreshNetworks,
                                    colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard, contentColor = GoldPrimary),
                                    border = androidx.compose.foundation.BorderStroke(1.dp, GoldPrimary),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Text("🔄 " + stringResource(R.string.refresh), fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                                }
                            }
                        }
                    }
                } else {
                    LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                        modifier = Modifier.fillMaxSize()
                    ) {
                        itemsIndexed(visibleNetworks, key = { index, net -> "${net.name}_$index" }) { _, net ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(if (net.isActive) GoldPrimary.copy(alpha = 0.08f) else SurfaceDark)
                                    .border(
                                        1.dp,
                                        if (net.isActive) GoldPrimary else SurfaceCardBorder,
                                        RoundedCornerShape(12.dp)
                                    )
                                    .clickable { onSelectNetwork(net) }
                                    .padding(14.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(36.dp)
                                        .clip(CircleShape)
                                        .background(if (net.isSecret) GoldSecondary.copy(alpha = 0.2f) else TorGreen.copy(alpha = 0.2f)),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Icon(
                                        imageVector = if (net.isSecret) Icons.Default.Lock else Icons.Default.Public,
                                        contentDescription = "Net",
                                        tint = if (net.isSecret) GoldSecondary else TorGreen,
                                        modifier = Modifier.size(18.dp)
                                    )
                                }

                                Spacer(modifier = Modifier.width(12.dp))

                                Column(modifier = Modifier.weight(1f)) {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        Text(
                                            text = net.name,
                                            fontSize = 15.sp,
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = FontWeight.Bold,
                                            color = if (net.isActive) GoldPrimary else TextPrimary
                                        )
                                        if (net.isActive) {
                                            Spacer(modifier = Modifier.width(8.dp))
                                            Box(
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(4.dp))
                                                    .background(GoldPrimary.copy(alpha = 0.2f))
                                                    .padding(horizontal = 6.dp, vertical = 2.dp)
                                            ) {
                                                Text(
                                                    text = "✓ " + stringResource(R.string.network_active),
                                                    fontSize = 9.sp,
                                                    fontWeight = FontWeight.Bold,
                                                    color = GoldPrimary,
                                                    fontFamily = FontFamily.Monospace
                                                )
                                            }
                                        }
                                    }
                                    Text(
                                        text = net.onion.ifBlank { "nostr_public.onion" },
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = TextMuted
                                    )
                                }

                                val isDefaultNet = org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(net.key)
                                if (net.isSecret || !isDefaultNet) {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        if (net.isSecret && !org.nostr.golded.util.NetworkProfileDefaults.isAnyPublicDefaultKey(net.key)) {
                                            IconButton(
                                                onClick = { selectedNetworkForQr = net },
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.QrCode,
                                                    contentDescription = stringResource(R.string.net_qr_title),
                                                    tint = GoldPrimary,
                                                    modifier = Modifier.size(20.dp)
                                                )
                                            }
                                            Spacer(modifier = Modifier.width(4.dp))
                                        }
                                        if (!isDefaultNet) {
                                            IconButton(
                                                onClick = { networkToDelete = net },
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.Delete,
                                                    contentDescription = stringResource(R.string.net_delete_title),
                                                    tint = AccentCrimson,
                                                    modifier = Modifier.size(20.dp)
                                                )
                                            }
                                        }
                                    }
                                }

                                if (!net.isActive) {
                                    Spacer(modifier = Modifier.width(6.dp))
                                    Icon(
                                        imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                                        contentDescription = stringResource(R.string.net_select_title),
                                        tint = TextMuted,
                                        modifier = Modifier.size(20.dp)
                                    )
                                }
                            }
                        }
                    }
                }
            }
            2 -> {
                // P2P & Disk Files
                P2PFilesScreen(
                    activeFileTransfer = activeFileTransfer,
                    fileTransfers = fileTransfers,
                    downloadedFiles = downloadedFiles,
                    onCancelTransfer = onCancelTransfer,
                    onRetryTransfer = onRetryTransfer,
                    onDeleteTransfer = onDeleteTransfer,
                    onAcceptTransfer = onAcceptTransfer,
                    onOpenFile = onOpenFile,
                    onShareFile = onShareFile,
                    onDeleteFile = onDeleteFile,
                    onRefreshFiles = onRefreshFiles,
                    showHeader = false,
                    compactPadding = true,
                    modifier = Modifier.fillMaxSize()
                )
            }
            3 -> {
                // Blocked Users (Twit-list)
                Text(
                    text = stringResource(R.string.blacklist_title),
                    fontSize = 14.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    color = GoldPrimary
                )

                Spacer(modifier = Modifier.height(8.dp))

                if (blockedUsers.isEmpty()) {
                    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(
                            text = stringResource(R.string.blacklist_empty),
                            color = TextMuted,
                            fontSize = 13.sp,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                } else {
                    LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                        modifier = Modifier.fillMaxSize()
                    ) {
                        itemsIndexed(blockedUsers, key = { index, user -> "${user.pubkey}_$index" }) { _, user ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(SurfaceDark)
                                    .border(1.dp, SurfaceCardBorder, RoundedCornerShape(10.dp))
                                    .padding(12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween
                            ) {
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = user.nick.ifBlank { user.pubkey.take(16) + "..." },
                                        fontSize = 14.sp,
                                        fontWeight = FontWeight.Bold,
                                        fontFamily = FontFamily.Monospace,
                                        color = TextPrimary
                                    )
                                    if (user.reason.isNotBlank()) {
                                        Text(
                                            text = stringResource(R.string.net_ban_reason_format, user.reason),
                                            fontSize = 11.sp,
                                            fontFamily = FontFamily.Monospace,
                                            color = TextMuted
                                        )
                                    }
                                }

                                Button(
                                    onClick = { onUnblockAuthor(user.pubkey) },
                                    colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard),
                                    shape = RoundedCornerShape(6.dp),
                                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp)
                                ) {
                                    Text(stringResource(R.string.unblock_author), fontSize = 11.sp, color = GoldPrimary)
                                }
                            }
                        }
                    }
                }
            }
            4 -> {
                // Other (Provider Key, About & Build)
                val context = LocalContext.current
                val prefs = remember { context.getSharedPreferences("nostr_golded_prefs", Context.MODE_PRIVATE) }
                var providerKey by remember { mutableStateOf(prefs.getString("provider_key", "") ?: "") }

                val scrollState = rememberScrollState()
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .verticalScroll(scrollState),
                    verticalArrangement = Arrangement.spacedBy(14.dp)
                ) {
                    // Provider Key Card
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(SurfaceDark)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                            .padding(16.dp)
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Icon(
                                imageVector = Icons.Default.VpnKey,
                                contentDescription = null,
                                tint = GoldPrimary,
                                modifier = Modifier.size(20.dp)
                            )
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(
                                text = stringResource(R.string.provider_key_title),
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                        Spacer(modifier = Modifier.height(8.dp))
                        Text(
                            text = stringResource(R.string.provider_key_desc),
                            fontSize = 11.sp,
                            color = TextMuted,
                            fontFamily = FontFamily.Monospace,
                            lineHeight = 16.sp
                        )
                        Spacer(modifier = Modifier.height(12.dp))
                        OutlinedTextField(
                            value = providerKey,
                            onValueChange = {
                                providerKey = it
                                prefs.edit().putString("provider_key", it.trim()).apply()
                            },
                            placeholder = { Text("...", fontSize = 12.sp, color = TextMuted) },
                            label = { Text(stringResource(R.string.provider_key_title)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true,
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                unfocusedBorderColor = SurfaceCardBorder,
                                focusedLabelColor = GoldPrimary,
                                cursorColor = GoldPrimary
                            )
                        )
                    }

                    // Language Selection Card (Interface Language)
                    val selectedLang = remember { mutableStateOf(org.nostr.golded.util.LocaleHelper.getSelectedLanguage(context)) }
                    var showLangDialog by remember { mutableStateOf(false) }

                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(SurfaceDark)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                            .padding(16.dp)
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Icon(
                                imageVector = Icons.Default.Language,
                                contentDescription = null,
                                tint = GoldPrimary,
                                modifier = Modifier.size(20.dp)
                            )
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(
                                text = stringResource(R.string.interface_language_title),
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                        Spacer(modifier = Modifier.height(8.dp))
                        Text(
                            text = stringResource(R.string.interface_language_desc),
                            fontSize = 11.sp,
                            color = TextMuted,
                            fontFamily = FontFamily.Monospace,
                            lineHeight = 16.sp
                        )
                        Spacer(modifier = Modifier.height(12.dp))

                        val currentOpt = org.nostr.golded.util.LocaleHelper.SUPPORTED_LANGUAGES.firstOrNull { it.code == selectedLang.value }
                            ?: org.nostr.golded.util.LocaleHelper.SUPPORTED_LANGUAGES.first()

                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .background(SurfaceCard)
                                .border(1.dp, GoldPrimary.copy(alpha = 0.5f), RoundedCornerShape(8.dp))
                                .clickable { showLangDialog = true }
                                .padding(horizontal = 14.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(text = currentOpt.flag, fontSize = 20.sp)
                                Spacer(modifier = Modifier.width(10.dp))
                                Column {
                                    Text(
                                        text = currentOpt.nativeName,
                                        fontSize = 13.sp,
                                        fontWeight = FontWeight.Bold,
                                        color = TextPrimary,
                                        fontFamily = FontFamily.Monospace
                                    )
                                    if (currentOpt.displayName != currentOpt.nativeName) {
                                        Text(
                                            text = currentOpt.displayName,
                                            fontSize = 10.sp,
                                            color = TextMuted,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                }
                            }
                            Button(
                                onClick = { showLangDialog = true },
                                colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary),
                                shape = RoundedCornerShape(6.dp),
                                contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp)
                            ) {
                                Text(
                                    text = stringResource(R.string.change),
                                    fontSize = 11.sp,
                                    color = BackgroundDark,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }
                    }

                    if (showLangDialog) {
                        androidx.compose.ui.window.Dialog(
                            onDismissRequest = { showLangDialog = false }
                        ) {
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(14.dp))
                                    .background(BackgroundDark)
                                    .border(1.dp, GoldPrimary, RoundedCornerShape(14.dp))
                                    .padding(18.dp)
                            ) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        Icon(
                                            imageVector = Icons.Default.Language,
                                            contentDescription = null,
                                            tint = GoldPrimary,
                                            modifier = Modifier.size(20.dp)
                                        )
                                        Spacer(modifier = Modifier.width(8.dp))
                                        Text(
                                            text = stringResource(R.string.language_dialog_title),
                                            fontSize = 15.sp,
                                            fontWeight = FontWeight.Bold,
                                            color = GoldPrimary,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                    IconButton(
                                        onClick = { showLangDialog = false },
                                        modifier = Modifier.size(24.dp)
                                    ) {
                                        Icon(Icons.Default.Close, contentDescription = "Close", tint = TextMuted)
                                    }
                                }
                                Spacer(modifier = Modifier.height(14.dp))

                                LazyColumn(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(max = 380.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    items(org.nostr.golded.util.LocaleHelper.SUPPORTED_LANGUAGES.size) { idx ->
                                        val opt = org.nostr.golded.util.LocaleHelper.SUPPORTED_LANGUAGES[idx]
                                        val isChosen = opt.code == selectedLang.value

                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(if (isChosen) GoldPrimary.copy(alpha = 0.15f) else SurfaceDark)
                                                .border(
                                                    1.dp,
                                                    if (isChosen) GoldPrimary else SurfaceCardBorder,
                                                    RoundedCornerShape(8.dp)
                                                )
                                                .clickable {
                                                    selectedLang.value = opt.code
                                                    showLangDialog = false
                                                    org.nostr.golded.util.LocaleHelper.setLocale(context, opt.code)
                                                }
                                                .padding(horizontal = 12.dp, vertical = 10.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween
                                        ) {
                                            Row(verticalAlignment = Alignment.CenterVertically) {
                                                Text(text = opt.flag, fontSize = 20.sp)
                                                Spacer(modifier = Modifier.width(10.dp))
                                                Column {
                                                    Text(
                                                        text = opt.nativeName,
                                                        fontSize = 13.sp,
                                                        fontWeight = if (isChosen) FontWeight.Bold else FontWeight.Medium,
                                                        color = if (isChosen) GoldPrimary else TextPrimary,
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                    Text(
                                                        text = opt.displayName,
                                                        fontSize = 10.sp,
                                                        color = TextMuted,
                                                        fontFamily = FontFamily.Monospace
                                                    )
                                                }
                                            }
                                            if (isChosen) {
                                                Icon(
                                                    imageVector = Icons.Default.Check,
                                                    contentDescription = null,
                                                    tint = GoldPrimary,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }

                    // Purge Old Messages Card (moved out of BBS feed sort dropdown)
                    if (onPurgeMessages != null) {
                        var showPurgeDialog by remember { mutableStateOf(false) }
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(SurfaceDark)
                                .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                                .padding(16.dp)
                        ) {
                            Text(
                                text = "🧹 ${stringResource(R.string.purge_messages_title)}",
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                            Spacer(modifier = Modifier.height(6.dp))
                            Text(
                                text = stringResource(R.string.purge_desc),
                                fontSize = 11.sp,
                                color = TextMuted,
                                fontFamily = FontFamily.Monospace,
                                lineHeight = 15.sp
                            )
                            Spacer(modifier = Modifier.height(10.dp))
                            OutlinedButton(
                                onClick = { showPurgeDialog = true },
                                border = androidx.compose.foundation.BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.6f)),
                                colors = ButtonDefaults.outlinedButtonColors(contentColor = GoldPrimary),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text(
                                    text = stringResource(R.string.purge_btn),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }

                        if (showPurgeDialog) {
                            var purgeDays by remember { mutableStateOf(7) }
                            var keepOwn by remember { mutableStateOf(true) }
                            AlertDialog(
                                onDismissRequest = { showPurgeDialog = false },
                                containerColor = SurfaceDark,
                                title = {
                                    Text(
                                        stringResource(R.string.purge_messages_title),
                                        fontSize = 16.sp,
                                        fontWeight = FontWeight.Bold,
                                        color = GoldPrimary
                                    )
                                },
                                text = {
                                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                        Text(
                                            stringResource(R.string.purge_older_than),
                                            fontSize = 13.sp,
                                            fontWeight = FontWeight.Bold,
                                            color = TextPrimary
                                        )
                                        val options = listOf(
                                            0 to stringResource(R.string.purge_all_messages),
                                            1 to stringResource(R.string.purge_older_1d),
                                            7 to stringResource(R.string.purge_older_7d),
                                            30 to stringResource(R.string.purge_older_30d)
                                        )
                                        options.forEach { (days, label) ->
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .clickable { purgeDays = days }
                                            ) {
                                                RadioButton(
                                                    selected = purgeDays == days,
                                                    onClick = { purgeDays = days },
                                                    colors = RadioButtonDefaults.colors(selectedColor = GoldPrimary)
                                                )
                                                Text(label, fontSize = 13.sp, color = TextPrimary)
                                            }
                                        }
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clickable { keepOwn = !keepOwn }
                                        ) {
                                            Checkbox(
                                                checked = keepOwn,
                                                onCheckedChange = { keepOwn = it },
                                                colors = CheckboxDefaults.colors(checkedColor = GoldPrimary)
                                            )
                                            Text(stringResource(R.string.purge_keep_own), fontSize = 13.sp, color = TextPrimary)
                                        }
                                        Text(
                                            stringResource(R.string.purge_netmail_protected),
                                            fontSize = 11.sp,
                                            color = NeonEmerald
                                        )
                                    }
                                },
                                confirmButton = {
                                    Button(
                                        onClick = {
                                            onPurgeMessages("ALL", purgeDays, keepOwn)
                                            showPurgeDialog = false
                                        },
                                        colors = ButtonDefaults.buttonColors(containerColor = AccentCrimson)
                                    ) {
                                        Text(stringResource(R.string.purge_btn), color = Color.White, fontWeight = FontWeight.Bold)
                                    }
                                },
                                dismissButton = {
                                    TextButton(onClick = { showPurgeDialog = false }) {
                                        Text(stringResource(R.string.cancel), color = TextMuted)
                                    }
                                }
                            )
                        }
                    }

                    // System Details & Engine Card (About & Build)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(SurfaceDark)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                            .padding(16.dp)
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Icon(
                                imageVector = Icons.Default.Info,
                                contentDescription = null,
                                tint = GoldPrimary,
                                modifier = Modifier.size(20.dp)
                            )
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(
                                text = stringResource(R.string.about_system_title),
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                        Spacer(modifier = Modifier.height(12.dp))

                        val infoRows = listOf(
                            stringResource(R.string.app_version_label) to "v${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})",
                            stringResource(R.string.core_engine_label) to "Go Mobile / Cgo Core Engine",
                            stringResource(R.string.encryption_label) to "E2E",
                            stringResource(R.string.storage_label) to "SQLite",
                            stringResource(R.string.network_label) to "Clearnet WSS + Tor"
                        )

                        infoRows.forEach { (label, value) ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(vertical = 4.dp),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = label,
                                    fontSize = 11.sp,
                                    color = TextSecondary,
                                    fontFamily = FontFamily.Monospace
                                )
                                Text(
                                    text = value,
                                    fontSize = 11.sp,
                                    color = TextPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }
                    }

                    // Software Update Card (Post-Quantum 3-of-10 Quorum)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(SurfaceDark)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                            .padding(16.dp)
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(text = "🚀", fontSize = 18.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    text = stringResource(R.string.update_title),
                                    fontSize = 14.sp,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                            if (BuildConfig.SELF_UPDATER_ENABLED) {
                                val isCheckingUpdates = updateInfo?.isChecking == true
                                Button(
                                    onClick = {
                                        android.util.Log.i("NostrGoldED", "Update card: onCheckForUpdates button clicked")
                                        onCheckForUpdates()
                                    },
                                    enabled = !isCheckingUpdates,
                                    colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard),
                                    border = androidx.compose.foundation.BorderStroke(1.dp, GoldPrimary),
                                    shape = RoundedCornerShape(6.dp),
                                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp)
                                ) {
                                    Text(
                                        text = if (isCheckingUpdates) stringResource(R.string.update_checking) else stringResource(R.string.update_check),
                                        fontSize = 11.sp,
                                        color = GoldPrimary,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                            }
                        }

                        Spacer(modifier = Modifier.height(10.dp))
                        Text(
                            text = stringResource(R.string.update_current_version, BuildConfig.VERSION_NAME, BuildConfig.VERSION_CODE),
                            fontSize = 11.sp,
                            color = TextMuted,
                            fontFamily = FontFamily.Monospace
                        )

                        if (!BuildConfig.SELF_UPDATER_ENABLED) {
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(
                                text = stringResource(R.string.update_managed_by_store),
                                fontSize = 11.sp,
                                color = TorGreen,
                                fontFamily = FontFamily.Monospace
                            )
                        } else if (updateInfo != null && updateInfo.hasUpdate) {
                            Spacer(modifier = Modifier.height(8.dp))
                            HorizontalDivider(color = SurfaceCardBorder, thickness = 1.dp)
                            Spacer(modifier = Modifier.height(8.dp))

                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(4.dp))
                                        .background(TorGreen.copy(alpha = 0.2f))
                                        .border(1.dp, TorGreen.copy(alpha = 0.5f), RoundedCornerShape(4.dp))
                                        .padding(horizontal = 6.dp, vertical = 2.dp)
                                ) {
                                    Text(
                                        text = "⚡ v${updateInfo.updateVersionName} (build ${updateInfo.updateVersionCode})",
                                        color = TorGreen,
                                        fontSize = 11.sp,
                                        fontWeight = FontWeight.Bold,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                            }

                            Spacer(modifier = Modifier.height(6.dp))
                            if (updateInfo.artifactSize > 0) {
                                val mb = String.format("%.2f", updateInfo.artifactSize.toDouble() / (1024 * 1024))
                                Text(
                                    text = stringResource(R.string.update_size, mb, updateInfo.artifactFileName),
                                    fontSize = 10.sp,
                                    color = TextMuted,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                            val notesText = if (updateInfo.releaseNotes.isNotBlank()) updateInfo.releaseNotes else stringResource(R.string.update_default_release_notes)
                            Spacer(modifier = Modifier.height(8.dp))
                            Text(
                                text = "📋 " + stringResource(R.string.update_release_notes_label) + ":",
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                            Spacer(modifier = Modifier.height(4.dp))
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .heightIn(min = 40.dp, max = 160.dp)
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(Color.Black.copy(alpha = 0.4f))
                                    .border(1.dp, Color(0xFF282C3C), RoundedCornerShape(6.dp))
                                    .verticalScroll(rememberScrollState())
                                    .padding(8.dp)
                            ) {
                                Text(
                                    text = notesText,
                                    fontSize = 11.sp,
                                    color = TextPrimary,
                                    fontFamily = FontFamily.Monospace,
                                    lineHeight = 16.sp
                                )
                            }

                            Spacer(modifier = Modifier.height(10.dp))
                            if (updateProgress >= 0) {
                                LinearProgressIndicator(
                                    progress = { (updateProgress.coerceIn(0, 100)) / 100f },
                                    modifier = Modifier.fillMaxWidth().height(6.dp),
                                    color = GoldPrimary,
                                    trackColor = SurfaceCard
                                )
                                Spacer(modifier = Modifier.height(6.dp))
                                Text(
                                    text = updateStatus ?: stringResource(R.string.update_downloading, updateProgress),
                                    fontSize = 11.sp,
                                    color = GoldPrimary,
                                    fontFamily = FontFamily.Monospace
                                )
                            } else {
                                if (!updateStatus.isNullOrBlank()) {
                                    Text(
                                        text = "⚠️ $updateStatus",
                                        fontSize = 11.sp,
                                        color = Color(0xFFF87171),
                                        fontFamily = FontFamily.Monospace
                                    )
                                    Spacer(modifier = Modifier.height(8.dp))
                                }
                                Button(
                                    onClick = onInstallUpdate,
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary),
                                    shape = RoundedCornerShape(8.dp),
                                    modifier = Modifier.fillMaxWidth(),
                                    contentPadding = PaddingValues(vertical = 10.dp)
                                ) {
                                    Text(
                                        text = if (!updateStatus.isNullOrBlank()) stringResource(R.string.update_retry_btn) else stringResource(R.string.update_install_btn),
                                        color = BackgroundDark,
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 12.sp,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                            }
                        } else if (updateInfo?.isChecking == true) {
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(
                                text = stringResource(R.string.update_checking),
                                fontSize = 11.sp,
                                color = GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                        } else {
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(
                                text = stringResource(R.string.update_up_to_date),
                                fontSize = 11.sp,
                                color = TorGreen,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                    }
                }
            }
        }

        // Dialog: Add Custom Network
        if (showAddNetworkDialog) {
            val clipboardManager = androidx.compose.ui.platform.LocalClipboardManager.current
            val trimmedInputNetName = inputNetName.trim()
            val isDuplicateNetName = trimmedInputNetName.isNotEmpty() && (
                trimmedInputNetName.equals("Nostr BBS", ignoreCase = true) ||
                trimmedInputNetName.equals("Public Nostr BBS", ignoreCase = true) ||
                trimmedInputNetName.equals("Public", ignoreCase = true) ||
                trimmedInputNetName.equals("Nostr BBS Global", ignoreCase = true) ||
                networks.any { it.name.equals(trimmedInputNetName, ignoreCase = true) }
            )
            val isAddNetBtnEnabled = inputNetKey.isNotBlank() && !isDuplicateNetName

            AlertDialog(
                onDismissRequest = {
                    showAddNetworkDialog = false
                    inputNetName = ""
                    inputNetKey = ""
                },
                title = { Text(stringResource(R.string.add_network_title), color = GoldPrimary) },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        OutlinedTextField(
                            value = inputNetName,
                            onValueChange = { if (it.length <= 32) inputNetName = it },
                            label = { Text(stringResource(R.string.network_name_label)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true,
                            isError = isDuplicateNetName,
                            supportingText = if (isDuplicateNetName) {
                                { Text(stringResource(R.string.network_name_exists), color = AccentCrimson, fontSize = 11.sp) }
                            } else null,
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = if (isDuplicateNetName) AccentCrimson else GoldPrimary,
                                unfocusedBorderColor = if (isDuplicateNetName) AccentCrimson else SurfaceCardBorder,
                                errorBorderColor = AccentCrimson,
                                errorLabelColor = AccentCrimson,
                                focusedLabelColor = if (isDuplicateNetName) AccentCrimson else GoldPrimary
                            )
                        )
                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            Text(
                                text = stringResource(R.string.network_key_label),
                                fontSize = 11.sp,
                                color = TextSecondary,
                                fontFamily = FontFamily.Monospace
                            )
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(4.dp)
                            ) {
                                TextButton(
                                    onClick = launchQrScanner,
                                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 2.dp)
                                ) {
                                    Text(stringResource(R.string.scan_qr), fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold)
                                }
                                TextButton(
                                    onClick = {
                                        val bytes = ByteArray(32)
                                        java.security.SecureRandom().nextBytes(bytes)
                                        inputNetKey = bytes.joinToString("") { "%02x".format(it) }
                                    },
                                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 2.dp)
                                ) {
                                    Text(stringResource(R.string.generate_key), fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold)
                                }
                                TextButton(
                                    onClick = {
                                        val clip = clipboardManager.getText()?.text?.trim() ?: ""
                                        if (clip.isNotBlank()) {
                                            QrCodeUtils.parseNetworkUri(clip)?.let { (parsedKey, parsedName) ->
                                                inputNetKey = parsedKey
                                                if (inputNetName.isBlank() && !parsedName.isNullOrBlank()) {
                                                    inputNetName = parsedName.take(32)
                                                }
                                            } ?: run {
                                                inputNetKey = clip
                                            }
                                        }
                                    },
                                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 2.dp)
                                ) {
                                    Text("📋 Paste", fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold)
                                }
                            }
                        }
                        OutlinedTextField(
                            value = inputNetKey,
                            onValueChange = { inputNetKey = it },
                            label = { Text(stringResource(R.string.network_key_input_label)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true
                        )
                    }
                },
                confirmButton = {
                    Button(
                        onClick = {
                            if (isAddNetBtnEnabled) {
                                val cleanName = inputNetName.trim().ifBlank { inputNetKey.trim() }
                                onAddSecretNetwork(cleanName, inputNetKey.trim())
                                showAddNetworkDialog = false
                                inputNetName = ""
                                inputNetKey = ""
                            }
                        },
                        enabled = isAddNetBtnEnabled,
                        colors = ButtonDefaults.buttonColors(
                            containerColor = GoldPrimary,
                            contentColor = BackgroundDark,
                            disabledContainerColor = SurfaceCard,
                            disabledContentColor = TextMuted
                        )
                    ) {
                        Text(stringResource(R.string.add), color = if (isAddNetBtnEnabled) BackgroundDark else TextMuted, fontWeight = FontWeight.Bold)
                    }
                },
                dismissButton = {
                    TextButton(onClick = {
                        showAddNetworkDialog = false
                        inputNetName = ""
                        inputNetKey = ""
                    }) {
                        Text(stringResource(R.string.cancel))
                    }
                }
            )
        }

        // Dialog: Show Network QR Code
        selectedNetworkForQr?.let { net ->
            QrCodeDialog(
                title = stringResource(R.string.network_qr_title),
                nickname = net.name,
                address = QrCodeUtils.formatNetworkUri(net.key.ifBlank { net.onion }, net.name),
                badgeText = "voq:net URI",
                hintText = stringResource(R.string.network_qr_hint),
                onDismiss = { selectedNetworkForQr = null }
            )
        }

        // Dialog: Confirm Network Deletion
        networkToDelete?.let { net ->
            AlertDialog(
                onDismissRequest = { networkToDelete = null },
                containerColor = SurfaceDark,
                titleContentColor = GoldPrimary,
                textContentColor = TextPrimary,
                title = {
                    Text(
                        text = stringResource(R.string.delete_network_title),
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = GoldPrimary
                    )
                },
                text = {
                    Text(
                        text = stringResource(R.string.delete_network_confirm_format, net.name),
                        fontFamily = FontFamily.Monospace,
                        fontSize = 13.sp,
                        color = TextSecondary
                    )
                },
                confirmButton = {
                    Button(
                        onClick = {
                            onRemoveNetwork(net.key)
                            networkToDelete = null
                        },
                        colors = ButtonDefaults.buttonColors(
                            containerColor = AccentCrimson,
                            contentColor = Color.White
                        )
                    ) {
                        Text(stringResource(R.string.delete), fontWeight = FontWeight.Bold)
                    }
                },
                dismissButton = {
                    TextButton(onClick = { networkToDelete = null }) {
                        Text(stringResource(R.string.cancel), color = TextSecondary)
                    }
                }
            )
        }


    }
}



