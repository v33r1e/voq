package org.nostr.golded.ui.screens

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material.icons.filled.PowerSettingsNew
import androidx.compose.material.icons.filled.Public
import androidx.compose.material.icons.filled.QrCode
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material.icons.filled.AccountCircle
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
import org.nostr.golded.ui.components.QrCodeDialog
import org.nostr.golded.ui.components.PortraitCaptureActivity
import org.nostr.golded.util.QrCodeUtils
import org.nostr.golded.viewmodel.AccountModel
import org.nostr.golded.viewmodel.NetworkModel
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions

@Composable
fun AccountPickerScreen(
    accounts: List<AccountModel>,
    networks: List<NetworkModel>,
    discoveredUsers: List<org.nostr.golded.viewmodel.DiscoveredUserModel> = emptyList(),
    onSelectAccount: (AccountModel) -> Unit,
    onDeleteAccount: (AccountModel) -> Unit = {},
    onRenameAccount: (AccountModel, String) -> Unit = { _, _ -> },
    onCreateAccount: (nick: String, netName: String, netKey: String) -> Unit,
    onCreateAccountWithKey: ((nick: String, privKey: String, netName: String, netKey: String) -> Unit)? = null,
    onSelectNetwork: (netName: String, netKey: String) -> Unit,
    onCheckCollision: suspend (String) -> org.nostr.golded.viewmodel.CollisionCheckResult = { org.nostr.golded.viewmodel.CollisionCheckResult() },
    isCreating: Boolean = false,
    errorMessage: String? = null,
    onBackClick: (() -> Unit)? = null,
    onExitClick: (() -> Unit)? = null,
    onRestoreBackup: (() -> Unit)? = null,
    onRefreshAccounts: () -> Unit = {},
    initialStep: Int = 1,
    initialNetName: String = "Nostr BBS",
    initialNetKey: String = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey(),
    modifier: Modifier = Modifier
) {
    val context = androidx.compose.ui.platform.LocalContext.current
    var currentStep by remember(initialStep) { mutableStateOf(initialStep) } // 1: Network Selection, 2: Account Selection
    var selectedProfileTabIdx by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf(if (accounts.isEmpty()) 1 else 0) } // 0: Accounts, 1: Create
    var userPickedCreateTab by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf(false) }
    var chosenNetName by remember(initialNetName) { mutableStateOf(initialNetName) }
    var chosenNetKey by remember(initialNetKey) { mutableStateOf(initialNetKey) }

    var newNick by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf("") }
    var customPrivKey by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf("") }
    var showPrivKeyField by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf(false) }
    var collisionInfo by remember { mutableStateOf<org.nostr.golded.viewmodel.CollisionCheckResult?>(null) }
    var accountToDelete by remember { mutableStateOf<AccountModel?>(null) }
    var accountToRename by remember { mutableStateOf<AccountModel?>(null) }
    var qrTargetAccount by remember { mutableStateOf<AccountModel?>(null) }
    var qrTargetNetwork by remember { mutableStateOf<NetworkModel?>(null) }
    var showAddNetworkDialog by remember { mutableStateOf(false) }
    var startupNetNameInput by remember { mutableStateOf("") }
    var startupNetKeyInput by remember { mutableStateOf("") }
    var loggingInAccountProf by remember { mutableStateOf<String?>(null) }

    val qrKeyScannerLauncher = rememberLauncherForActivityResult(
        contract = ScanContract()
    ) { result ->
        if (result.contents != null) {
            val raw = result.contents.trim()
            val parsed = raw.removePrefix("voq://").removePrefix("voq:").removePrefix("ngold://").removePrefix("ngold:").removePrefix("nostr:").removePrefix("web+nostr:")
            customPrivKey = parsed
            showPrivKeyField = true
        }
    }

    val qrNetScannerLauncher = rememberLauncherForActivityResult(
        contract = ScanContract()
    ) { result ->
        if (result.contents != null) {
            val netInfo = QrCodeUtils.parseNetworkUri(result.contents)
            if (netInfo != null) {
                startupNetKeyInput = netInfo.key
                if (!netInfo.name.isNullOrBlank()) {
                    startupNetNameInput = netInfo.name
                }
                showAddNetworkDialog = true
            }
        }
    }

    val launchNetQrScanner = {
        val options = ScanOptions().apply {
            setPrompt(context.getString(R.string.account_qr_scan_prompt))
            setBeepEnabled(true)
            setOrientationLocked(true)
            setCaptureActivity(PortraitCaptureActivity::class.java)
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setCameraId(0)
        }
        qrNetScannerLauncher.launch(options)
    }

    LaunchedEffect(errorMessage) {
        if (!errorMessage.isNullOrBlank()) {
            loggingInAccountProf = null
        }
    }

    LaunchedEffect(loggingInAccountProf) {
        if (loggingInAccountProf != null) {
            kotlinx.coroutines.delay(6000)
            loggingInAccountProf = null
        }
    }

    LaunchedEffect(Unit) {
        onRefreshAccounts()
    }

    LaunchedEffect(currentStep) {
        if (currentStep == 2) {
            userPickedCreateTab = false
            onRefreshAccounts()
            if (accounts.isEmpty()) {
                selectedProfileTabIdx = 1
            } else if (newNick.isBlank() && customPrivKey.isBlank()) {
                selectedProfileTabIdx = 0
            }
        }
    }

    LaunchedEffect(accounts.size) {
        if (accounts.isEmpty()) {
            selectedProfileTabIdx = 1
        } else if (!userPickedCreateTab && newNick.isBlank() && customPrivKey.isBlank()) {
            selectedProfileTabIdx = 0
        }
    }

    val trimmedNick = newNick.trim()

    val localMatch = remember(trimmedNick, accounts) {
        if (trimmedNick.isBlank()) null
        else accounts.firstOrNull { it.nickname.equals(trimmedNick, ignoreCase = true) || it.profileName.equals(trimmedNick, ignoreCase = true) }
    }

    val isDefaultBbsNetwork = { k: String?, n: String? ->
        val key = k?.trim() ?: ""
        val name = n?.trim() ?: ""
        if (key.isNotBlank()) {
            org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(key)
        } else {
            name.isBlank() ||
                name.equals("Public Nostr BBS", ignoreCase = true) ||
                name.equals("Nostr BBS Global", ignoreCase = true) ||
                name.equals("Nostr BBS", ignoreCase = true)
        }
    }

    val isAccountInNetwork = remember(accounts) {
        { acc: AccountModel, targetKey: String, targetName: String ->
            val targetIsDef = isDefaultBbsNetwork(targetKey, targetName)
            val accIsDef = isDefaultBbsNetwork(acc.networkKey, acc.networkName)
            if (targetIsDef && accIsDef) {
                true
            } else if (targetIsDef != accIsDef) {
                false
            } else {
                val cleanTargetKey = targetKey.trim()
                val cleanAccKey = acc.networkKey.trim()
                val keysMatch = (cleanTargetKey.isNotBlank() && cleanAccKey.isNotBlank() &&
                    (cleanTargetKey.equals(cleanAccKey, ignoreCase = true) ||
                     cleanTargetKey.removePrefix("net_").equals(cleanAccKey.removePrefix("net_"), ignoreCase = true)))
                val namesMatch = (targetName.isNotBlank() && acc.networkName.isNotBlank() &&
                    targetName.trim().equals(acc.networkName.trim(), ignoreCase = true))
                keysMatch || namesMatch
            }
        }
    }

    val defaultSecretNetworkName = stringResource(R.string.secret_network_default)
    val combinedNetworks = remember(networks, accounts, defaultSecretNetworkName) {
        val list = networks.toMutableList()
        accounts.forEach { acc ->
            if (acc.networkKey.isNotBlank() && !isDefaultBbsNetwork(acc.networkKey, acc.networkName)) {
                val alreadyPresent = list.any { it.key.equals(acc.networkKey, ignoreCase = true) || it.name.equals(acc.networkName, ignoreCase = true) }
                if (!alreadyPresent) {
                    val isLegacyPublic = org.nostr.golded.util.NetworkProfileDefaults.isAnyPublicDefaultKey(acc.networkKey)
                    list.add(NetworkModel(
                        name = if (isLegacyPublic) org.nostr.golded.util.NetworkProfileDefaults.TEST_NETWORK_NAME else acc.networkName.ifBlank { defaultSecretNetworkName },
                        key = acc.networkKey,
                        isSecret = !isLegacyPublic,
                        isActive = false,
                        onion = if (isLegacyPublic) "nostr_public.onion" else ""
                    ))
                }
            }
        }
        list
    }

    val canGoBack = onBackClick != null || currentStep == 2
    val handleBack = {
        if (onBackClick != null) {
            onBackClick()
        } else if (currentStep == 2) {
            currentStep = 1
        }
    }

    BackHandler(enabled = canGoBack) {
        handleBack()
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
            .padding(16.dp)
    ) {
        // App Header Banner
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f)
            ) {
                if (canGoBack) {
                    IconButton(
                        onClick = handleBack,
                        modifier = Modifier
                            .size(38.dp)
                            .clip(CircleShape)
                            .background(SurfaceDark)
                            .border(1.dp, GoldPrimary.copy(alpha = 0.6f), CircleShape)
                    ) {
                        Icon(
                            imageVector = Icons.AutoMirrored.Filled.ArrowBack,
                            contentDescription = stringResource(R.string.back),
                            tint = GoldPrimary,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                    Spacer(modifier = Modifier.width(12.dp))
                }
                Box(
                    modifier = Modifier
                        .size(36.dp)
                        .clip(CircleShape)
                        .background(GoldPrimary),
                    contentAlignment = Alignment.Center
                ) {
                    Text("⚡", fontSize = 18.sp)
                }
                Spacer(modifier = Modifier.width(10.dp))
                Column {
                    Text(
                        text = "NOSTR GOLDED",
                        fontSize = 20.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = GoldPrimary
                    )
                    Text(
                        text = if (currentStep == 1) stringResource(R.string.account_picker_stage_network) else stringResource(R.string.account_picker_stage_profile),
                        fontSize = 12.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextSecondary
                    )
                }
            }

        }

        Spacer(modifier = Modifier.height(16.dp))

        if (!errorMessage.isNullOrBlank()) {
            val clipboardManager = androidx.compose.ui.platform.LocalClipboardManager.current
            val context = androidx.compose.ui.platform.LocalContext.current
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .background(Color(0xFFEF4444).copy(alpha = 0.15f))
                    .border(1.dp, Color(0xFFEF4444).copy(alpha = 0.6f), RoundedCornerShape(10.dp))
                    .padding(10.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(
                    text = "❌ $errorMessage",
                    color = Color(0xFFFCA5A5),
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace,
                    modifier = Modifier.weight(1f)
                )
                Spacer(modifier = Modifier.width(8.dp))
                Button(
                    onClick = {
                        clipboardManager.setText(androidx.compose.ui.text.AnnotatedString(errorMessage))
                        android.widget.Toast.makeText(context, context.getString(R.string.toast_error_copied), android.widget.Toast.LENGTH_SHORT).show()
                    },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = GoldPrimary,
                        contentColor = BackgroundDark
                    ),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp)
                ) {
                    Text(stringResource(R.string.copy_btn), fontSize = 11.sp, fontWeight = FontWeight.Bold, color = BackgroundDark)
                }
            }
            Spacer(modifier = Modifier.height(12.dp))
        }

        if (currentStep == 1) {
            // STEP 1: Network Selection
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(
                    text = stringResource(R.string.choose_network_title),
                    fontSize = 14.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    color = GoldPrimary,
                    modifier = Modifier.weight(1f),
                    maxLines = 1,
                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                )
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {

                    Button(
                        onClick = {
                            startupNetNameInput = ""
                            startupNetKeyInput = ""
                            showAddNetworkDialog = true
                        },
                        colors = ButtonDefaults.buttonColors(containerColor = SurfaceDark),
                        border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.6f)),
                        shape = RoundedCornerShape(8.dp),
                        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 6.dp)
                    ) {
                        Icon(imageVector = Icons.Default.Add, contentDescription = "Add", tint = GoldPrimary, modifier = Modifier.size(14.dp))
                        Spacer(modifier = Modifier.width(4.dp))
                        Text(
                            text = stringResource(R.string.add_network_btn_title),
                            fontSize = 11.sp,
                            color = GoldPrimary,
                            fontWeight = FontWeight.Bold,
                            maxLines = 1,
                            softWrap = false
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.height(10.dp))

            LazyColumn(
                verticalArrangement = Arrangement.spacedBy(10.dp),
                modifier = Modifier.fillMaxSize()
            ) {

                // Featured Default Network: Nostr BBS
                item {
                    val isDefActive = org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(chosenNetKey)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(if (isDefActive) GoldPrimary.copy(alpha = 0.08f) else SurfaceDark)
                            .border(
                                1.dp,
                                if (isDefActive) GoldPrimary else SurfaceCardBorder,
                                RoundedCornerShape(12.dp)
                            )
                            .clickable {
                                val defName = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                                val defKey = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()
                                chosenNetName = defName
                                chosenNetKey = defKey
                                onSelectNetwork(defName, defKey)
                                onRefreshAccounts()
                                selectedProfileTabIdx = if (accounts.isEmpty()) 1 else 0
                                currentStep = 2
                            }
                            .padding(14.dp)
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(40.dp)
                                    .clip(CircleShape)
                                    .background(TorGreen.copy(alpha = 0.2f)),
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(Icons.Default.Public, contentDescription = "Public", tint = TorGreen, modifier = Modifier.size(22.dp))
                            }
                            Spacer(modifier = Modifier.width(12.dp))
                            Column(modifier = Modifier.weight(1f)) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    Text(
                                        text = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName(),
                                        fontSize = 16.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = GoldPrimary,
                                        maxLines = 1,
                                        softWrap = false
                                    )
                                    Box(
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(4.dp))
                                            .background(TorGreen.copy(alpha = 0.2f))
                                            .padding(horizontal = 6.dp, vertical = 2.dp)
                                    ) {
                                        Text(
                                            text = stringResource(R.string.main_network_badge),
                                            fontSize = 9.sp,
                                            fontWeight = FontWeight.Bold,
                                            color = TorGreen,
                                            fontFamily = FontFamily.Monospace,
                                            maxLines = 1,
                                            softWrap = false
                                        )
                                    }
                                }
                                Spacer(modifier = Modifier.height(2.dp))
                                val bbsAccounts = accounts.filter { isDefaultBbsNetwork(it.networkKey, it.networkName) }
                                val bbsAccountsCount = bbsAccounts.size
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                                ) {
                                    Text(
                                        text = stringResource(R.string.main_network_desc),
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = TextMuted,
                                        modifier = Modifier.weight(1f)
                                    )
                                    if (bbsAccountsCount > 0) {
                                        Box(
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(TorGreen.copy(alpha = 0.2f))
                                                .padding(horizontal = 6.dp, vertical = 2.dp)
                                        ) {
                                            Text(
                                                text = "👥 $bbsAccountsCount",
                                                fontSize = 10.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = TorGreen,
                                                fontFamily = FontFamily.Monospace,
                                                maxLines = 1,
                                                softWrap = false
                                            )
                                        }
                                    }
                                }
                                if (bbsAccounts.isNotEmpty()) {
                                    Spacer(modifier = Modifier.height(2.dp))
                                    Text(
                                        text = stringResource(R.string.profiles_label) + bbsAccounts.joinToString(", ") { it.nickname },
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = TorGreen,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                }
                            }
                            Spacer(modifier = Modifier.width(8.dp))
                            Icon(
                                imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                                contentDescription = stringResource(R.string.select_network_cd),
                                tint = if (isDefActive) GoldPrimary else TextMuted,
                                modifier = Modifier.size(24.dp)
                            )
                        }
                    }
                }

                // Other Saved Secret / Custom Networks
                itemsIndexed(
                    combinedNetworks.filter {
                        !isDefaultBbsNetwork(it.key, it.name) &&
                            !org.nostr.golded.util.NetworkProfileDefaults.isLegacyTestNetworkKey(it.key)
                    },
                    key = { index, net -> "${net.key}_${net.name}_$index" }
                ) { _, net ->
                    val isNetActive = (net.key == chosenNetKey)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(if (isNetActive) GoldPrimary.copy(alpha = 0.08f) else SurfaceDark)
                            .border(
                                1.dp,
                                if (isNetActive) GoldPrimary else SurfaceCardBorder,
                                RoundedCornerShape(12.dp)
                            )
                            .clickable {
                                chosenNetName = net.name
                                chosenNetKey = net.key
                                onSelectNetwork(net.name, net.key)
                                onRefreshAccounts()
                                selectedProfileTabIdx = if (accounts.isEmpty()) 1 else 0
                                currentStep = 2
                            }
                            .padding(14.dp)
                    ) {
                        val isNetSecret = net.isSecret && !org.nostr.golded.util.NetworkProfileDefaults.isAnyPublicDefaultKey(net.key)
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(40.dp)
                                    .clip(CircleShape)
                                    .background(if (isNetSecret) GoldSecondary.copy(alpha = 0.2f) else TorGreen.copy(alpha = 0.2f)),
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = if (isNetSecret) Icons.Default.Lock else Icons.Default.Public,
                                    contentDescription = if (isNetSecret) "Secret" else "Public",
                                    tint = if (isNetSecret) GoldSecondary else TorGreen,
                                    modifier = Modifier.size(20.dp)
                                )
                            }
                            Spacer(modifier = Modifier.width(12.dp))
                            Column(modifier = Modifier.weight(1f)) {
                                val netAccounts = accounts.filter { isAccountInNetwork(it, net.key, net.name) }
                                val netAccountsCount = netAccounts.size
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                                ) {
                                    Text(
                                        text = net.name,
                                        fontSize = 15.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = if (isNetActive) GoldPrimary else TextPrimary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f)
                                    )
                                    if (isNetSecret) {
                                        Box(
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(SurfaceDark)
                                                .padding(horizontal = 5.dp, vertical = 1.dp)
                                        ) {
                                            Text(
                                                text = stringResource(R.string.secret_network_badge),
                                                fontSize = 9.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = GoldSecondary,
                                                fontFamily = FontFamily.Monospace,
                                                maxLines = 1,
                                                softWrap = false
                                            )
                                        }
                                    }
                                    if (netAccountsCount > 0) {
                                        Box(
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(GoldPrimary.copy(alpha = 0.2f))
                                                .padding(horizontal = 5.dp, vertical = 1.dp)
                                        ) {
                                            Text(
                                                text = "👥 $netAccountsCount",
                                                fontSize = 9.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = GoldPrimary,
                                                fontFamily = FontFamily.Monospace,
                                                maxLines = 1,
                                                softWrap = false
                                            )
                                        }
                                    }
                                }
                                Spacer(modifier = Modifier.height(2.dp))
                                val shortNetKey = if (net.key.length > 18) {
                                    net.key.take(8) + "..." + net.key.takeLast(6)
                                } else {
                                    net.key
                                }
                                val context = androidx.compose.ui.platform.LocalContext.current
                                val clipboardManager = androidx.compose.ui.platform.LocalClipboardManager.current
                                Row(
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Text(
                                        text = stringResource(R.string.net_key_prefix, shortNetKey),
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = TextMuted,
                                        maxLines = 1
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    IconButton(
                                        onClick = {
                                            clipboardManager.setText(androidx.compose.ui.text.AnnotatedString(net.key))
                                            android.widget.Toast.makeText(context, context.getString(R.string.toast_net_key_copied), android.widget.Toast.LENGTH_SHORT).show()
                                        },
                                        modifier = Modifier.size(24.dp)
                                    ) {
                                        Text("📋", fontSize = 12.sp)
                                    }
                                    if (isNetSecret) {
                                        Spacer(modifier = Modifier.width(2.dp))
                                        IconButton(
                                            onClick = { qrTargetNetwork = net },
                                            modifier = Modifier.size(24.dp)
                                        ) {
                                            Icon(
                                                imageVector = Icons.Default.QrCode,
                                                contentDescription = stringResource(R.string.net_qr_title),
                                                tint = GoldPrimary,
                                                modifier = Modifier.size(16.dp)
                                            )
                                        }
                                    }
                                }
                                if (netAccounts.isNotEmpty()) {
                                    Spacer(modifier = Modifier.height(2.dp))
                                    Text(
                                        text = stringResource(R.string.profiles_label) + netAccounts.joinToString(", ") { it.nickname },
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = GoldSecondary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                }
                            }
                            Spacer(modifier = Modifier.width(8.dp))
                            Icon(
                                imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                                contentDescription = stringResource(R.string.select_network_cd),
                                tint = if (isNetActive) GoldPrimary else TextMuted,
                                modifier = Modifier.size(24.dp)
                            )
                        }
                    }
                }
            }
        } else {
            // STEP 2: Profile Selection within Chosen Network
            // Network navigation banner
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .background(SurfaceDark)
                    .border(1.dp, SurfaceCardBorder, RoundedCornerShape(10.dp))
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Button(
                    onClick = { currentStep = 1 },
                    colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard),
                    border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.5f)),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp)
                ) {
                    Text(
                        text = stringResource(R.string.change_network_btn),
                        fontSize = 11.sp,
                        color = GoldPrimary,
                        fontWeight = FontWeight.Bold,
                        maxLines = 1,
                        softWrap = false
                    )
                }

                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.padding(start = 8.dp)
                ) {
                    Text(stringResource(R.string.network_label_prefix), fontSize = 11.sp, color = TextMuted, fontFamily = FontFamily.Monospace)
                    val isDef = org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(chosenNetKey)
                    Text(
                        text = if (isDef) "🌐 ${org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()}" else "🔒 $chosenNetName",
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Bold,
                        color = if (isDef) TorGreen else GoldPrimary,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1,
                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                    )
                }
            }

            Spacer(modifier = Modifier.height(12.dp))

            val filteredAccounts = accounts.filter { acc ->
                isAccountInNetwork(acc, chosenNetKey, chosenNetName)
            }
            val otherAccounts = remember(accounts, filteredAccounts) {
                accounts
                    .filter { acc -> filteredAccounts.none { it.profileName.equals(acc.profileName, ignoreCase = true) } }
                    .distinctBy { it.profileName.lowercase() }
            }

            // 2-Tab Selector (Accounts / New Profile)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(SurfaceDark)
                    .padding(4.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                Button(
                    onClick = {
                        userPickedCreateTab = false
                        selectedProfileTabIdx = 0
                    },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (selectedProfileTabIdx == 0) GoldPrimary else SurfaceDark,
                        contentColor = if (selectedProfileTabIdx == 0) BackgroundDark else TextSecondary
                    ),
                    shape = RoundedCornerShape(8.dp),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 6.dp)
                ) {
                    val tabCountText = when {
                        accounts.isEmpty() -> "(0)"
                        filteredAccounts.size == accounts.size -> "(${accounts.size})"
                        filteredAccounts.isEmpty() -> "(${accounts.size})"
                        else -> "(${filteredAccounts.size}/${accounts.size})"
                    }
                    Text(
                        text = stringResource(R.string.profiles_tab_title, tabCountText),
                        fontFamily = FontFamily.Monospace,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Bold,
                        color = if (selectedProfileTabIdx == 0) BackgroundDark else TextSecondary,
                        maxLines = 1,
                        softWrap = false
                    )
                }
                Button(
                    onClick = {
                        userPickedCreateTab = true
                        selectedProfileTabIdx = 1
                    },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (selectedProfileTabIdx == 1) GoldPrimary else SurfaceDark,
                        contentColor = if (selectedProfileTabIdx == 1) BackgroundDark else TextSecondary
                    ),
                    shape = RoundedCornerShape(8.dp),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 6.dp)
                ) {
                    Text(
                        text = stringResource(R.string.create_new_tab_title),
                        fontFamily = FontFamily.Monospace,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Bold,
                        color = if (selectedProfileTabIdx == 1) BackgroundDark else TextSecondary,
                        maxLines = 1,
                        softWrap = false
                    )
                }
            }

            Spacer(modifier = Modifier.height(14.dp))

            when (selectedProfileTabIdx) {
                0 -> {
                    // Tab 0: Existing Accounts List on Device
                    if (accounts.isEmpty()) {
                        LazyColumn(
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            modifier = Modifier
                                .fillMaxSize()
                                .padding(horizontal = 16.dp, vertical = 24.dp)
                        ) {
                            item {
                                Box(
                                    modifier = Modifier
                                        .size(64.dp)
                                        .clip(CircleShape)
                                        .background(GoldPrimary.copy(alpha = 0.12f))
                                        .border(1.dp, GoldPrimary.copy(alpha = 0.4f), CircleShape),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.AccountCircle,
                                        contentDescription = null,
                                        tint = GoldPrimary,
                                        modifier = Modifier.size(36.dp)
                                    )
                                }
                            }
                            item {
                                Text(
                                    text = stringResource(R.string.no_local_profiles_found),
                                    color = GoldPrimary,
                                    fontFamily = FontFamily.Monospace,
                                    fontSize = 15.sp,
                                    fontWeight = FontWeight.Bold,
                                    textAlign = androidx.compose.ui.text.style.TextAlign.Center
                                )
                            }

                            item {
                                Row(
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                    modifier = Modifier.fillMaxWidth().padding(top = 8.dp)
                                ) {
                                    Button(
                                        onClick = { selectedProfileTabIdx = 1 },
                                        colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                                        shape = RoundedCornerShape(8.dp),
                                        modifier = Modifier.weight(1f)
                                    ) {
                                        Text(stringResource(R.string.create_new_tab_title), color = BackgroundDark, fontWeight = FontWeight.Bold, fontSize = 12.sp)
                                    }
                                    Button(
                                        onClick = { onRefreshAccounts() },
                                        colors = ButtonDefaults.buttonColors(containerColor = SurfaceDark),
                                        border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.6f)),
                                        shape = RoundedCornerShape(8.dp),
                                        modifier = Modifier.weight(1f)
                                    ) {
                                        Text(stringResource(R.string.refresh_btn_label), color = GoldPrimary, fontWeight = FontWeight.Bold, fontSize = 12.sp)
                                    }
                                }
                            }
                        }
                    } else {
                        LazyColumn(
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                            modifier = Modifier.fillMaxSize()
                        ) {
                            if (filteredAccounts.isNotEmpty()) {
                                if (otherAccounts.isNotEmpty()) {
                                    item {
                                        Text(
                                            text = stringResource(R.string.profiles_for_network_format, chosenNetName, filteredAccounts.size),
                                            fontSize = 12.sp,
                                            fontFamily = FontFamily.Monospace,
                                            color = TorGreen,
                                            fontWeight = FontWeight.Bold,
                                            modifier = Modifier.padding(start = 4.dp, bottom = 2.dp)
                                        )
                                    }
                                }
                                itemsIndexed(filteredAccounts, key = { index, acc -> "net_${acc.profileName}_${acc.networkKey}_$index" }) { _, acc ->
                                    val isThisLoggingIn = (loggingInAccountProf == acc.profileName)
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(12.dp))
                                            .background(if (isThisLoggingIn) GoldPrimary.copy(alpha = 0.08f) else SurfaceDark)
                                            .border(
                                                1.dp,
                                                if (isThisLoggingIn) GoldPrimary else SurfaceCardBorder,
                                                RoundedCornerShape(12.dp)
                                            )
                                            .clickable(enabled = loggingInAccountProf == null) {
                                                loggingInAccountProf = acc.profileName
                                                onSelectAccount(acc)
                                            }
                                            .padding(14.dp),
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        Box(
                                            modifier = Modifier
                                                .size(42.dp)
                                                .clip(CircleShape)
                                                .background(GoldPrimary.copy(alpha = 0.2f))
                                                .border(1.dp, GoldPrimary, CircleShape),
                                            contentAlignment = Alignment.Center
                                        ) {
                                            Text(
                                                text = acc.nickname.take(1).uppercase(),
                                                fontWeight = FontWeight.Bold,
                                                color = GoldPrimary,
                                                fontSize = 17.sp
                                            )
                                        }

                                        Spacer(modifier = Modifier.width(12.dp))

                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(
                                                text = acc.nickname,
                                                fontSize = 16.sp,
                                                fontFamily = FontFamily.Monospace,
                                                fontWeight = FontWeight.Bold,
                                                color = TextPrimary,
                                                maxLines = 1,
                                                overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                            )
                                            Row(verticalAlignment = Alignment.CenterVertically) {
                                                if (acc.isSecret) {
                                                    Icon(
                                                        imageVector = Icons.Default.Lock,
                                                        contentDescription = "Secret",
                                                        tint = GoldSecondary,
                                                        modifier = Modifier.size(12.dp)
                                                    )
                                                    Spacer(modifier = Modifier.width(4.dp))
                                                }
                                                Text(
                                                    text = if (acc.isSecret) acc.networkName else "🌐 Nostr BBS",
                                                    fontSize = 11.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    color = if (acc.isSecret) GoldSecondary else TextMuted,
                                                    maxLines = 1,
                                                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                                )
                                            }
                                        }

                                        Spacer(modifier = Modifier.width(6.dp))

                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(4.dp)
                                        ) {
                                            IconButton(
                                                onClick = { accountToRename = acc },
                                                enabled = loggingInAccountProf == null,
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.Edit,
                                                    contentDescription = stringResource(R.string.rename_profile_title),
                                                    tint = GoldPrimary,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }

                                            IconButton(
                                                onClick = { qrTargetAccount = acc },
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.QrCode,
                                                    contentDescription = stringResource(R.string.qr_profile_title),
                                                    tint = GoldPrimary,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }

                                            IconButton(
                                                onClick = { accountToDelete = acc },
                                                enabled = loggingInAccountProf == null,
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.Delete,
                                                    contentDescription = stringResource(R.string.delete_profile_title),
                                                    tint = TextMuted,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }
                                            if (isThisLoggingIn) {
                                                Box(
                                                    modifier = Modifier
                                                        .size(32.dp)
                                                        .clip(CircleShape)
                                                        .background(GoldPrimary.copy(alpha = 0.2f)),
                                                    contentAlignment = Alignment.Center
                                                ) {
                                                    CircularProgressIndicator(
                                                        modifier = Modifier.size(16.dp),
                                                        color = GoldPrimary,
                                                        strokeWidth = 2.dp
                                                    )
                                                }
                                            } else {
                                                Icon(
                                                    imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                                                    contentDescription = stringResource(R.string.btn_login_profile),
                                                    tint = GoldPrimary,
                                                    modifier = Modifier.size(24.dp)
                                                )
                                            }
                                        }
                                    }
                                }
                            }

                            if (otherAccounts.isNotEmpty()) {
                                item {
                                    Spacer(modifier = Modifier.height(6.dp))
                                    Text(
                                        text = if (filteredAccounts.isEmpty()) {
                                            stringResource(R.string.other_profiles_for_network_format, otherAccounts.size, chosenNetName)
                                        } else {
                                            stringResource(R.string.other_profiles_format, otherAccounts.size)
                                        },
                                        fontSize = 12.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = if (filteredAccounts.isEmpty()) GoldPrimary else TextSecondary,
                                        fontWeight = FontWeight.Bold,
                                        modifier = Modifier.padding(start = 4.dp, bottom = 2.dp)
                                    )
                                }
                                itemsIndexed(otherAccounts, key = { index, acc -> "other_${acc.profileName}_${acc.networkKey}_$index" }) { _, acc ->
                                    val isThisLoggingIn = (loggingInAccountProf == acc.profileName)
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(12.dp))
                                            .background(if (isThisLoggingIn) GoldPrimary.copy(alpha = 0.08f) else SurfaceDark)
                                            .border(
                                                1.dp,
                                                if (isThisLoggingIn) GoldPrimary else SurfaceCardBorder,
                                                RoundedCornerShape(12.dp)
                                            )
                                            .clickable(enabled = loggingInAccountProf == null) {
                                                loggingInAccountProf = acc.profileName
                                                val accForChosen = acc.copy(networkName = chosenNetName, networkKey = chosenNetKey)
                                                onSelectAccount(accForChosen)
                                            }
                                            .padding(14.dp),
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        Box(
                                            modifier = Modifier
                                                .size(42.dp)
                                                .clip(CircleShape)
                                                .background(GoldSecondary.copy(alpha = 0.2f))
                                                .border(1.dp, GoldSecondary, CircleShape),
                                            contentAlignment = Alignment.Center
                                        ) {
                                            Text(
                                                text = acc.nickname.take(1).uppercase(),
                                                fontWeight = FontWeight.Bold,
                                                color = GoldSecondary,
                                                fontSize = 17.sp
                                            )
                                        }
                                        Spacer(modifier = Modifier.width(12.dp))
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(
                                                text = acc.nickname,
                                                fontSize = 16.sp,
                                                fontFamily = FontFamily.Monospace,
                                                fontWeight = FontWeight.Bold,
                                                color = TextPrimary,
                                                maxLines = 1,
                                                overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                            )
                                            Text(
                                                text = stringResource(R.string.network_label_prefix) + acc.networkName.ifBlank { acc.networkKey.take(16) },
                                                fontSize = 11.sp,
                                                fontFamily = FontFamily.Monospace,
                                                color = TorGreen,
                                                maxLines = 1,
                                                overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                            )
                                        }
                                        Spacer(modifier = Modifier.width(6.dp))
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(4.dp)
                                        ) {
                                            IconButton(
                                                onClick = { accountToRename = acc },
                                                enabled = loggingInAccountProf == null,
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.Edit,
                                                    contentDescription = stringResource(R.string.rename_profile_title),
                                                    tint = GoldSecondary,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }

                                            IconButton(
                                                onClick = { qrTargetAccount = acc },
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.QrCode,
                                                    contentDescription = stringResource(R.string.qr_profile_title),
                                                    tint = GoldSecondary,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }
                                            IconButton(
                                                onClick = { accountToDelete = acc },
                                                enabled = loggingInAccountProf == null,
                                                modifier = Modifier.size(32.dp)
                                            ) {
                                                Icon(
                                                    imageVector = Icons.Default.Delete,
                                                    contentDescription = stringResource(R.string.delete_profile_title),
                                                    tint = TextMuted,
                                                    modifier = Modifier.size(18.dp)
                                                )
                                            }
                                            if (isThisLoggingIn) {
                                                Box(
                                                    modifier = Modifier
                                                        .size(32.dp)
                                                        .clip(CircleShape)
                                                        .background(GoldPrimary.copy(alpha = 0.2f)),
                                                    contentAlignment = Alignment.Center
                                                ) {
                                                    CircularProgressIndicator(
                                                        modifier = Modifier.size(16.dp),
                                                        color = GoldPrimary,
                                                        strokeWidth = 2.dp
                                                    )
                                                }
                                            } else {
                                                Icon(
                                                    imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                                                    contentDescription = stringResource(R.string.btn_login_profile),
                                                    tint = GoldSecondary,
                                                    modifier = Modifier.size(24.dp)
                                                )
                                            }
                                        }
                                    }
                                }
                            }

                            item {
                                Spacer(modifier = Modifier.height(10.dp))
                                Button(
                                    onClick = { selectedProfileTabIdx = 1 },
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                                    shape = RoundedCornerShape(8.dp),
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Text(stringResource(R.string.new_profile_btn), color = BackgroundDark, fontWeight = FontWeight.Bold, fontSize = 12.sp)
                                }
                            }
                        }
                    }
                }
                1 -> {
                    // Tab 2: Create new profile (Nickname ONLY - network is preselected!)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(SurfaceDark)
                            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
                            .padding(16.dp)
                    ) {
                        Text(
                            text = stringResource(R.string.register_new_profile_title),
                            fontSize = 15.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = GoldPrimary
                        )

                        Spacer(modifier = Modifier.height(12.dp))

                        if (!errorMessage.isNullOrBlank()) {
                            val clipboardManager = androidx.compose.ui.platform.LocalClipboardManager.current
                            val context = androidx.compose.ui.platform.LocalContext.current
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(TextError.copy(alpha = 0.15f))
                                    .border(1.dp, TextError, RoundedCornerShape(8.dp))
                                    .padding(10.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = "❌ $errorMessage",
                                    color = TextError,
                                    fontSize = 12.sp,
                                    fontFamily = FontFamily.Monospace,
                                    modifier = Modifier.weight(1f)
                                )
                                Spacer(modifier = Modifier.width(8.dp))
                                Button(
                                    onClick = {
                                        clipboardManager.setText(androidx.compose.ui.text.AnnotatedString(errorMessage))
                                        android.widget.Toast.makeText(context, context.getString(R.string.toast_error_copied), android.widget.Toast.LENGTH_SHORT).show()
                                    },
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                                    shape = RoundedCornerShape(6.dp),
                                    contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp)
                                ) {
                                    Text(stringResource(R.string.copy_btn), fontSize = 11.sp, fontWeight = FontWeight.Bold, color = BackgroundDark)
                                }
                            }
                            Spacer(modifier = Modifier.height(10.dp))
                        }

                        if (localMatch != null) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(GoldPrimary.copy(alpha = 0.12f))
                                    .border(1.dp, GoldPrimary.copy(alpha = 0.6f), RoundedCornerShape(8.dp))
                                    .padding(10.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = stringResource(R.string.profile_already_saved_format, trimmedNick),
                                    color = GoldPrimary,
                                    fontSize = 12.sp,
                                    fontFamily = FontFamily.Monospace,
                                    modifier = Modifier.weight(1f)
                                )
                                Spacer(modifier = Modifier.width(8.dp))
                                Button(
                                    onClick = { onSelectAccount(localMatch) },
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                                    shape = RoundedCornerShape(6.dp),
                                    contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp)
                                ) {
                                    Text(stringResource(R.string.btn_enter_action), fontSize = 11.sp, fontWeight = FontWeight.Bold, color = BackgroundDark)
                                }
                            }
                            Spacer(modifier = Modifier.height(10.dp))
                        }

                        OutlinedTextField(
                            value = newNick,
                            onValueChange = { newNick = it },
                            label = { Text(stringResource(R.string.nickname_input_label)) },
                            placeholder = { Text(stringResource(R.string.nickname_input_placeholder)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true,
                            isError = false,
                            supportingText = {
                                if (localMatch != null) {
                                    Text(stringResource(R.string.profile_already_saved_hint), color = GoldPrimary, fontSize = 11.sp)
                                }
                            },
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                unfocusedBorderColor = SurfaceCardBorder,
                                focusedLabelColor = GoldPrimary
                            )
                        )

                        Spacer(modifier = Modifier.height(12.dp))

                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { showPrivKeyField = !showPrivKeyField }
                                .padding(vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Icon(
                                imageVector = Icons.Default.Lock,
                                contentDescription = "Key",
                                tint = if (customPrivKey.isNotBlank()) GoldPrimary else TextMuted,
                                modifier = Modifier.size(14.dp)
                            )
                            Spacer(modifier = Modifier.width(6.dp))
                            Text(
                                text = if (showPrivKeyField) stringResource(R.string.hide_private_key_prompt) else stringResource(R.string.have_private_key_prompt),
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace,
                                color = if (customPrivKey.isNotBlank()) GoldPrimary else TextSecondary,
                                fontWeight = FontWeight.Medium
                            )
                        }

                        if (showPrivKeyField || customPrivKey.isNotBlank()) {
                            val clipboardManager = androidx.compose.ui.platform.LocalClipboardManager.current
                            Spacer(modifier = Modifier.height(6.dp))
                            OutlinedTextField(
                                value = customPrivKey,
                                onValueChange = { customPrivKey = it },
                                label = { Text(stringResource(R.string.private_key_input_label)) },
                                placeholder = { Text(stringResource(R.string.private_key_input_placeholder)) },
                                modifier = Modifier.fillMaxWidth(),
                                singleLine = true,
                                trailingIcon = {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        TextButton(
                                            onClick = {
                                                val clip = clipboardManager.getText()?.text?.trim() ?: ""
                                                if (clip.isNotBlank()) {
                                                    customPrivKey = clip
                                                }
                                            },
                                            contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                        ) {
                                            Text("📋", fontSize = 14.sp)
                                        }
                                        IconButton(onClick = {
                                            val options = ScanOptions().apply {
                                                setPrompt(context.getString(R.string.qr_scan_prompt_nsec))
                                                setBeepEnabled(true)
                                                setOrientationLocked(true)
                                                setCaptureActivity(PortraitCaptureActivity::class.java)
                                                setDesiredBarcodeFormats(ScanOptions.QR_CODE)
                                                setCameraId(0)
                                            }
                                            qrKeyScannerLauncher.launch(options)
                                        }) {
                                            Icon(Icons.Default.QrCode, contentDescription = "Scan Key QR", tint = GoldPrimary, modifier = Modifier.size(18.dp))
                                        }
                                    }
                                },
                                colors = OutlinedTextFieldDefaults.colors(
                                    focusedBorderColor = GoldPrimary,
                                    unfocusedBorderColor = SurfaceCardBorder,
                                    focusedLabelColor = GoldPrimary
                                )
                            )
                        }

                        Spacer(modifier = Modifier.height(16.dp))

                        val isCreateBtnEnabled = trimmedNick.isNotBlank() && !isCreating
                        Button(
                            onClick = {
                                if (isCreateBtnEnabled) {
                                    if (onCreateAccountWithKey != null && customPrivKey.isNotBlank()) {
                                        onCreateAccountWithKey(trimmedNick, customPrivKey.trim(), chosenNetName.trim(), chosenNetKey.trim())
                                    } else if (onCreateAccountWithKey != null) {
                                        onCreateAccountWithKey(trimmedNick, "", chosenNetName.trim(), chosenNetKey.trim())
                                    } else {
                                        onCreateAccount(trimmedNick, chosenNetName.trim(), chosenNetKey.trim())
                                    }
                                }
                            },
                            enabled = isCreateBtnEnabled,
                            modifier = Modifier.fillMaxWidth(),
                            colors = ButtonDefaults.buttonColors(
                                containerColor = GoldPrimary,
                                contentColor = BackgroundDark,
                                disabledContainerColor = SurfaceCard,
                                disabledContentColor = TextMuted
                            ),
                            shape = RoundedCornerShape(8.dp)
                        ) {
                            if (isCreating) {
                                CircularProgressIndicator(
                                    modifier = Modifier.size(20.dp),
                                    color = BackgroundDark,
                                    strokeWidth = 2.dp
                                )
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    text = if (customPrivKey.isNotBlank()) stringResource(R.string.restoring_profile) else stringResource(R.string.generating_keys),
                                    color = BackgroundDark,
                                    fontWeight = FontWeight.Bold
                                )
                            } else {
                                val btnText = when {
                                    customPrivKey.isNotBlank() -> stringResource(R.string.btn_restore_and_login)
                                    localMatch != null -> stringResource(R.string.btn_login_profile)
                                    else -> stringResource(R.string.btn_create_and_login)
                                }
                                Text(
                                    text = btnText,
                                    color = if (isCreateBtnEnabled) BackgroundDark else TextMuted,
                                    fontWeight = FontWeight.Bold
                                )
                            }
                        }
                    }
                }
            }
        }

        if (showAddNetworkDialog) {
            val clipboardManager = androidx.compose.ui.platform.LocalClipboardManager.current
            val trimmedStartupNetName = startupNetNameInput.trim()
            val isDuplicateStartupNetName = trimmedStartupNetName.isNotEmpty() && (
                trimmedStartupNetName.equals("Nostr BBS", ignoreCase = true) ||
                trimmedStartupNetName.equals("Public Nostr BBS", ignoreCase = true) ||
                trimmedStartupNetName.equals("Public", ignoreCase = true) ||
                trimmedStartupNetName.equals("Nostr BBS Global", ignoreCase = true) ||
                networks.any { it.name.equals(trimmedStartupNetName, ignoreCase = true) }
            )
            val isAddNetBtnEnabled = startupNetKeyInput.isNotBlank() && !isDuplicateStartupNetName

            AlertDialog(
                onDismissRequest = {
                    showAddNetworkDialog = false
                    startupNetNameInput = ""
                    startupNetKeyInput = ""
                },
                title = { Text(stringResource(R.string.connect_closed_net_dialog_title), color = GoldPrimary, fontFamily = FontFamily.Monospace) },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(
                            text = stringResource(R.string.connect_closed_net_dialog_desc),
                            fontSize = 12.sp,
                            color = TextSecondary,
                            fontFamily = FontFamily.Monospace
                        )
                        OutlinedTextField(
                            value = startupNetNameInput,
                            onValueChange = { if (it.length <= 32) startupNetNameInput = it },
                            label = { Text(stringResource(R.string.net_name_input_label)) },
                            placeholder = { Text(stringResource(R.string.net_name_input_placeholder)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true,
                            isError = isDuplicateStartupNetName,
                            supportingText = if (isDuplicateStartupNetName) {
                                { Text(stringResource(R.string.network_name_exists), color = TextError, fontSize = 11.sp) }
                            } else null,
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = if (isDuplicateStartupNetName) TextError else GoldPrimary,
                                unfocusedBorderColor = if (isDuplicateStartupNetName) TextError else SurfaceCardBorder,
                                errorBorderColor = TextError,
                                errorLabelColor = TextError,
                                focusedLabelColor = if (isDuplicateStartupNetName) TextError else GoldPrimary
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
                                    onClick = launchNetQrScanner,
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                ) {
                                    Text(stringResource(R.string.btn_scan_action), fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold, maxLines = 1, softWrap = false)
                                }
                                TextButton(
                                    onClick = {
                                        val bytes = ByteArray(32)
                                        java.security.SecureRandom().nextBytes(bytes)
                                        startupNetKeyInput = bytes.joinToString("") { "%02x".format(it) }
                                    },
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                ) {
                                    Text(stringResource(R.string.btn_generate_action), fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold, maxLines = 1, softWrap = false)
                                }
                                TextButton(
                                    onClick = {
                                        val clip = clipboardManager.getText()?.text?.trim() ?: ""
                                        if (clip.isNotBlank()) {
                                            QrCodeUtils.parseNetworkUri(clip)?.let { (parsedKey, parsedName) ->
                                                startupNetKeyInput = parsedKey
                                                if (startupNetNameInput.isBlank() && !parsedName.isNullOrBlank()) {
                                                    startupNetNameInput = parsedName.take(32)
                                                }
                                            } ?: run {
                                                startupNetKeyInput = clip
                                            }
                                        }
                                    },
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                ) {
                                    Text("📋 Paste", fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold, maxLines = 1, softWrap = false)
                                }
                            }
                        }
                        OutlinedTextField(
                            value = startupNetKeyInput,
                            onValueChange = { startupNetKeyInput = it },
                            label = { Text(stringResource(R.string.net_key_input_label)) },
                            placeholder = { Text(stringResource(R.string.net_key_input_placeholder)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true
                        )
                    }
                },
                confirmButton = {
                    Button(
                        onClick = {
                            if (isAddNetBtnEnabled) {
                                val cleanName = startupNetNameInput.trim().ifBlank { startupNetKeyInput.trim() }
                                val cleanKey = startupNetKeyInput.trim()
                                chosenNetName = cleanName
                                chosenNetKey = cleanKey
                                onSelectNetwork(cleanName, cleanKey)
                                showAddNetworkDialog = false
                                startupNetNameInput = ""
                                startupNetKeyInput = ""
                                currentStep = 2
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
                        Text(stringResource(R.string.btn_connect_action), color = if (isAddNetBtnEnabled) BackgroundDark else TextMuted, fontWeight = FontWeight.Bold)
                    }
                },
                dismissButton = {
                    TextButton(onClick = {
                        showAddNetworkDialog = false
                        startupNetNameInput = ""
                        startupNetKeyInput = ""
                    }) {
                        Text(stringResource(R.string.cancel), color = TextMuted)
                    }
                },
                containerColor = SurfaceDark
            )
        }

        accountToDelete?.let { acc ->
            AlertDialog(
                onDismissRequest = { accountToDelete = null },
                title = { Text(stringResource(R.string.delete_profile_dialog_title), color = GoldPrimary, fontFamily = FontFamily.Monospace) },
                text = { Text(stringResource(R.string.delete_profile_dialog_msg_format, acc.nickname), color = TextPrimary) },
                confirmButton = {
                    Button(
                        onClick = {
                            onDeleteAccount(acc)
                            accountToDelete = null
                        },
                        colors = ButtonDefaults.buttonColors(containerColor = AccentCrimson)
                    ) {
                        Text(stringResource(R.string.delete), color = Color.White, fontWeight = FontWeight.Bold)
                    }
                },
                dismissButton = {
                    TextButton(onClick = { accountToDelete = null }) {
                        Text(stringResource(R.string.cancel), color = TextMuted)
                    }
                },
                containerColor = SurfaceDark
            )
        }

        accountToRename?.let { acc ->
            var newNickInput by remember(acc) { mutableStateOf(acc.nickname) }
            val trimmedNewNick = newNickInput.trim()
            val isRenameEnabled = trimmedNewNick.isNotBlank() && !trimmedNewNick.equals(acc.nickname, ignoreCase = true)
            AlertDialog(
                onDismissRequest = { accountToRename = null },
                title = { Text(stringResource(R.string.rename_profile_dialog_title), color = GoldPrimary, fontFamily = FontFamily.Monospace) },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(
                            text = stringResource(R.string.rename_profile_dialog_desc),
                            fontSize = 12.sp,
                            color = TextSecondary,
                            fontFamily = FontFamily.Monospace
                        )
                        OutlinedTextField(
                            value = newNickInput,
                            onValueChange = { if (it.length <= 32) newNickInput = it },
                            label = { Text(stringResource(R.string.rename_profile_input_label)) },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true,
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                focusedLabelColor = GoldPrimary
                            )
                        )
                    }
                },
                confirmButton = {
                    Button(
                        onClick = {
                            if (isRenameEnabled) {
                                onRenameAccount(acc, trimmedNewNick)
                                accountToRename = null
                            }
                        },
                        enabled = isRenameEnabled,
                        colors = ButtonDefaults.buttonColors(
                            containerColor = GoldPrimary,
                            contentColor = BackgroundDark,
                            disabledContainerColor = SurfaceCard,
                            disabledContentColor = TextMuted
                        )
                    ) {
                        Text(stringResource(R.string.save), color = if (isRenameEnabled) BackgroundDark else TextMuted, fontWeight = FontWeight.Bold)
                    }
                },
                dismissButton = {
                    TextButton(onClick = { accountToRename = null }) {
                        Text(stringResource(R.string.cancel), color = TextMuted)
                    }
                },
                containerColor = SurfaceDark
            )
        }

        qrTargetAccount?.let { acc ->
            QrCodeDialog(
                title = stringResource(R.string.qr_profile_title),
                nickname = acc.nickname,
                address = acc.npub.ifBlank { acc.pubkeyHex },
                onDismiss = { qrTargetAccount = null }
            )
        }

        qrTargetNetwork?.let { net ->
            QrCodeDialog(
                title = stringResource(R.string.net_qr_title),
                nickname = net.name,
                address = QrCodeUtils.formatNetworkUri(net.key.ifBlank { net.onion }, net.name),
                badgeText = "voq:net URI",
                hintText = stringResource(R.string.network_qr_hint),
                onDismiss = { qrTargetNetwork = null }
            )
        }
    }
}
