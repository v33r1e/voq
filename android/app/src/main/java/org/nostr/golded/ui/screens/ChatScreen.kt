package org.nostr.golded.ui.screens

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import org.nostr.golded.theme.*
import org.nostr.golded.ui.components.AttachmentSourceDialog
import org.nostr.golded.ui.components.AuthorBanDialog
import org.nostr.golded.ui.components.FileAttachmentCard
import org.nostr.golded.ui.components.GoldEDSnackbarHost
import org.nostr.golded.viewmodel.PendingForwardDraft
import org.nostr.golded.viewmodel.ReplyQuoteModel
import org.nostr.golded.ui.components.ImageAttachmentView
import org.nostr.golded.ui.components.LinkifyText
import org.nostr.golded.viewmodel.ActiveChatState
import org.nostr.golded.viewmodel.BurnMediaModel
import org.nostr.golded.viewmodel.ActiveFileTransferState
import org.nostr.golded.viewmodel.BlockedUserModel
import org.nostr.golded.viewmodel.NetworkModel
import org.nostr.golded.viewmodel.ChatItemModel
import org.nostr.golded.viewmodel.FailedTransferInfo
import androidx.core.content.FileProvider
import android.Manifest
import android.content.pm.PackageManager
import androidx.core.content.ContextCompat
import android.graphics.BitmapFactory
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.foundation.Image
import androidx.compose.ui.layout.ContentScale
import java.io.File
import java.io.FileOutputStream

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ChatScreen(
    chatState: ActiveChatState,
    isGiftWrap: Boolean = true,
    isBurnOnRead: Boolean = false,
    isEphemeral: Boolean = false,
    activeFileTransfer: ActiveFileTransferState? = null,
    lastFailedTransfer: FailedTransferInfo? = null,
    onCancelTransfer: (String) -> Unit = {},
    onRetryTransfer: (String) -> Unit = {},
    onDismissFailedTransfer: () -> Unit = {},
    onTogglePrivacy: (Boolean, Boolean, Boolean) -> Unit = { _, _, _ -> },
    onBack: () -> Unit,
    onStartCall: (String) -> Unit,
    onSendMessage: (String, String) -> Unit,
    onDeleteMessage: (String) -> Unit,
    onSaveAttachment: (String) -> Unit,
    onOpenAttachment: ((String) -> Unit)? = null,
    onOpenExplorer: ((String) -> Unit)? = null,
    onCopyPubkey: ((String) -> Unit)? = null,
    onRetryMessage: ((String) -> Unit)? = null,
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    isKnownPeer: ((pubkey: String) -> Boolean)? = null,
    onUrlClick: ((String) -> Unit)? = null,
    onResetRatchetSession: ((String) -> Unit)? = null,
    onClearChat: ((String) -> Unit)? = null,
    onDeleteContact: ((String) -> Unit)? = null,
    onBlockAuthor: ((pubkey: String, nick: String, reason: String, asModerator: Boolean) -> Unit)? = null,
    onUnblockAuthor: ((pubkey: String) -> Unit)? = null,
    blockedUsers: List<BlockedUserModel> = emptyList(),
    isAreaModerator: Boolean = false,
    searchQuery: String = "",
    snackbarHostState: SnackbarHostState? = null,
    savedNetworks: List<NetworkModel> = emptyList(),
    onJoinSecretNetwork: ((name: String, key: String, uri: String) -> Unit)? = null,
    onOpenSecretGroup: ((groupId: String) -> Unit)? = null,
    onSendMessageWithReply: ((text: String, attachPath: String, replyTo: ReplyQuoteModel) -> Unit)? = null,
    onForwardEchoToDM: ((draft: PendingForwardDraft, commentary: String) -> Unit)? = null,
    onClearPendingForward: (() -> Unit)? = null,
    onNavigateToEchoPost: ((area: String, eventId: String) -> Unit)? = null,
    onPrepareOutboundImage: ((srcPath: String) -> String?)? = null,
    onSendBurnImage: ((imagePath: String, ttlSeconds: Int, caption: String) -> Unit)? = null,
    onUnblurBurnImage: (suspend (msgId: String) -> ByteArray?)? = null,
    onBurnImageNow: ((msgId: String, burnId: String) -> Unit)? = null,
    blossomStatus: String = "unknown",
    blossomReachableCount: Int = 0,
    blossomTotalCount: Int = 5,
    mediaTransportMode: String = "auto",
    onSetMediaTransportMode: ((String) -> Unit)? = null,
    onCheckBlossom: (() -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    val context = LocalContext.current
    var inputText by remember { mutableStateOf("") }
    var pendingReply by remember { mutableStateOf<ReplyQuoteModel?>(null) }
    var fragmentQuoteTarget by remember { mutableStateOf<ChatItemModel?>(null) }
    var highlightedMsgId by remember { mutableStateOf<String?>(null) }
    var highlightedFragment by remember { mutableStateOf<String?>(null) }
    var showJumpToBottom by remember { mutableStateOf(false) }
    var showSecretSharePicker by remember { mutableStateOf(false) }
    val shareableSecretNets = remember(savedNetworks) {
        savedNetworks.filter { !org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(it.key) }
    }
    var selectedAttachmentPath by remember { mutableStateOf<String?>(null) }
    var selectedAttachmentName by remember { mutableStateOf<String?>(null) }
    var pendingVideoSend by remember { mutableStateOf<Triple<String, File, org.nostr.golded.util.VideoMetadata>?>(null) }
    var videoCompressionProgress by remember { mutableStateOf<Int?>(null) }
    var videoCompressionJob by remember { mutableStateOf<kotlinx.coroutines.Job?>(null) }
    var burnEnabled by remember { mutableStateOf(false) }
    var burnTTL by remember { mutableIntStateOf(10) }
    var activeBurnViewer by remember { mutableStateOf<Triple<String, BurnMediaModel, ByteArray>?>(null) }
    var showAttachmentDialog by remember { mutableStateOf(false) }
    var showClearConfirmDialog by remember { mutableStateOf(false) }
    var showDeleteContactDialog by remember { mutableStateOf(false) }
    var authorToBlock by remember { mutableStateOf<Pair<String, String>?>(null) }
    var pendingCameraUri by remember { mutableStateOf<Uri?>(null) }
    var pendingCameraFile by remember { mutableStateOf<File?>(null) }

    val copyUriToCache: (Uri, String?) -> Pair<String, String>? = { uri, defaultExt ->
        try {
            val contentResolver = context.contentResolver
            val mimeType = try { contentResolver.getType(uri) } catch (_: Exception) { null }
            val mimeExt = when {
                mimeType == "image/jpeg" || mimeType == "image/jpg" -> "jpg"
                mimeType == "image/png" -> "png"
                mimeType == "image/webp" -> "webp"
                mimeType == "image/gif" -> "gif"
                mimeType?.startsWith("image/") == true -> "jpg"
                mimeType == "video/mp4" -> "mp4"
                mimeType?.startsWith("video/") == true -> "mp4"
                else -> null
            }

            var name: String? = null
            contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                val nameIndex = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (cursor.moveToFirst() && nameIndex >= 0) {
                    name = cursor.getString(nameIndex)
                }
            }
            if (name.isNullOrBlank()) {
                val ext = defaultExt ?: mimeExt ?: "bin"
                name = "attachment_${System.currentTimeMillis()}.$ext"
            } else if (!name!!.contains(".") && mimeExt != null) {
                name = "$name.$mimeExt"
            }
            val tempFile = File(context.cacheDir, name!!)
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
                val isImage = org.nostr.golded.util.ImageUtils.isImageAttachment(origFile.name, null) ||
                        (context.contentResolver.getType(it)?.startsWith("image/") == true)
                if (isImage) {
                    val optimizedFile = org.nostr.golded.util.ImageUtils.processAndCompressImageForNostr(origFile)
                    selectedAttachmentPath = optimizedFile.absolutePath
                    selectedAttachmentName = optimizedFile.name
                } else {
                    selectedAttachmentPath = result.first
                    selectedAttachmentName = result.second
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
                selectedAttachmentPath = optimizedFile.absolutePath
                selectedAttachmentName = optimizedFile.name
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
                    selectedAttachmentPath = optimizedFile.absolutePath
                    selectedAttachmentName = optimizedFile.name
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
                    selectedAttachmentPath = file.absolutePath
                    selectedAttachmentName = file.name
                    if (org.nostr.golded.util.VideoStorageUtils.isSaveVideoToGalleryEnabled(context)) {
                        kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.Dispatchers.IO).launch {
                            org.nostr.golded.util.VideoStorageUtils.saveVideoToGallery(context.applicationContext, file)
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
                val photoFile = File(context.cacheDir, "photo_${System.currentTimeMillis()}.jpg")
                val photoUri = FileProvider.getUriForFile(
                    context,
                    "${context.packageName}.fileprovider",
                    photoFile
                )
                pendingCameraFile = photoFile
                pendingCameraUri = photoUri
                cameraLauncher.launch(photoUri)
            } catch (e: Exception) {
                android.util.Log.e("NostrGoldED", "Error launching camera: ${e.message}")
            }
        } else {
            android.widget.Toast.makeText(context, context.getString(R.string.camera_permission_required), android.widget.Toast.LENGTH_SHORT).show()
        }
    }

    val triggerCamera: () -> Unit = {
        val hasCamPermission = ContextCompat.checkSelfPermission(
            context,
            Manifest.permission.CAMERA
        ) == PackageManager.PERMISSION_GRANTED

        if (hasCamPermission) {
            try {
                val photoFile = File(context.cacheDir, "photo_${System.currentTimeMillis()}.jpg")
                val photoUri = FileProvider.getUriForFile(
                    context,
                    "${context.packageName}.fileprovider",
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
            context,
            Manifest.permission.CAMERA
        ) == PackageManager.PERMISSION_GRANTED

        if (hasCamPermission) {
            try {
                val videoFile = org.nostr.golded.util.VideoStorageUtils.createOutboxVideoFile(context)
                val videoUri = FileProvider.getUriForFile(
                    context,
                    "${context.packageName}.fileprovider",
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



    val listState = rememberLazyListState()
    val scope = rememberCoroutineScope()

    // Auto-scroll to bottom when new messages arrive
    LaunchedEffect(chatState.messages.size) {
        if (chatState.messages.isNotEmpty()) {
            listState.animateScrollToItem(chatState.messages.size - 1)
        }
    }

    Scaffold(
        modifier = modifier.fillMaxSize(),
        containerColor = BackgroundDark,
        snackbarHost = { snackbarHostState?.let { GoldEDSnackbarHost(it) } },
        topBar = {
            // Header: Row 1 [ Back, Avatar, Title/Subtitle, Call ] + Row 2 [ Privacy Modes Strip (if E2E) ]
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(SurfaceDark)
                    .border(width = 1.dp, color = SurfaceCardBorder)
            ) {
                // Row 1: Back Button, Avatar, Title & Subtitle, and Call action
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 8.dp, vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        modifier = Modifier.weight(1f)
                    ) {
                        IconButton(onClick = onBack) {
                            Icon(
                                imageVector = Icons.Default.ArrowBack,
                                contentDescription = stringResource(R.string.back),
                                tint = GoldPrimary
                            )
                        }

                        Spacer(modifier = Modifier.width(4.dp))

                        // Avatar circle
                        Box(
                            modifier = Modifier
                                .size(36.dp)
                                .clip(CircleShape)
                                .background(
                                    if (chatState.chatType == "e2e") SurfaceCard else GoldPrimary.copy(alpha = 0.2f)
                                )
                                .border(
                                    width = 1.dp,
                                    color = if (chatState.peerStatus == "ONLINE") NeonEmerald else GoldPrimary,
                                    shape = CircleShape
                                ),
                            contentAlignment = Alignment.Center
                        ) {
                            Text(
                                text = if (chatState.chatType == "e2e") {
                                    chatState.title.take(2).uppercase()
                                } else "👥",
                                color = GoldPrimary,
                                fontWeight = FontWeight.Bold,
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace
                            )
                        }

                        Spacer(modifier = Modifier.width(8.dp))

                        Column {
                            Text(
                                text = chatState.title,
                                color = TextPrimary,
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1
                            )
                            Spacer(modifier = Modifier.height(2.dp))
                            Text(
                                text = chatState.subtitle,
                                color = if (chatState.peerStatus == "ONLINE") NeonEmerald else TextMuted,
                                fontSize = 10.sp,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                    }

                    if (chatState.chatType == "e2e") {
                        var showChatHeaderMenu by remember { mutableStateOf(false) }
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(34.dp)
                                    .clip(CircleShape)
                                    .background(NeonEmerald.copy(alpha = 0.15f))
                                    .border(1.dp, NeonEmerald.copy(alpha = 0.5f), CircleShape)
                                    .clickable { onStartCall(chatState.target.ifBlank { chatState.title }) },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Call,
                                    contentDescription = stringResource(R.string.call),
                                    tint = NeonEmerald,
                                    modifier = Modifier.size(18.dp)
                                )
                            }

                            Box {
                                Box(
                                    modifier = Modifier
                                        .size(34.dp)
                                        .clip(CircleShape)
                                        .background(SurfaceCard)
                                        .border(1.dp, SurfaceCardBorder, CircleShape)
                                        .clickable { showChatHeaderMenu = true },
                                    contentAlignment = Alignment.Center
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.MoreVert,
                                        contentDescription = stringResource(R.string.more_actions),
                                        tint = TextSecondary,
                                        modifier = Modifier.size(18.dp)
                                    )
                                }
                                DropdownMenu(
                                    expanded = showChatHeaderMenu,
                                    onDismissRequest = { showChatHeaderMenu = false },
                                    modifier = Modifier.background(SurfaceDark)
                                ) {
                                    if (onClearChat != null) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.clear_chat_history), color = HangupRed, fontSize = 13.sp) },
                                            leadingIcon = { Icon(Icons.Default.DeleteSweep, contentDescription = null, tint = HangupRed) },
                                            onClick = {
                                                showChatHeaderMenu = false
                                                showClearConfirmDialog = true
                                            }
                                        )
                                    }
                                    if (onDeleteContact != null) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.delete_contact), color = HangupRed, fontSize = 13.sp) },
                                            leadingIcon = { Icon(Icons.Default.Delete, contentDescription = null, tint = HangupRed) },
                                            onClick = {
                                                showChatHeaderMenu = false
                                                showDeleteContactDialog = true
                                            }
                                        )
                                    }
                                    if (onResetRatchetSession != null) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.reset_e2e_session), color = GoldPrimary, fontSize = 13.sp) },
                                            leadingIcon = { Icon(Icons.Default.Refresh, contentDescription = null, tint = GoldPrimary) },
                                            onClick = {
                                                showChatHeaderMenu = false
                                                onResetRatchetSession.invoke(chatState.target.ifBlank { chatState.title })
                                            }
                                        )
                                    }
                                }
                            }
                        }
                    }
                }

                // Row 2: Slim Privacy Mode Buttons Strip (when in E2E chat)
                if (chatState.chatType == "e2e") {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(SurfaceCard.copy(alpha = 0.5f))
                            .padding(horizontal = 12.dp, vertical = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        Text(
                            text = stringResource(R.string.chat_mode_label),
                            fontSize = 10.sp,
                            fontFamily = FontFamily.Monospace,
                            color = TextMuted
                        )

                        // Ephemeral mode badge / toggle
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(if (isEphemeral) Color(0xFFF59E0B).copy(alpha = 0.2f) else SurfaceCard)
                                .border(
                                    width = 1.dp,
                                    color = if (isEphemeral) Color(0xFFF59E0B) else SurfaceCardBorder,
                                    shape = RoundedCornerShape(6.dp)
                                )
                                .clickable {
                                    val nextEph = !isEphemeral
                                    val nextBurn = if (nextEph) false else isBurnOnRead
                                    onTogglePrivacy(isGiftWrap, nextBurn, nextEph)
                                }
                                .padding(horizontal = 7.dp, vertical = 3.dp)
                        ) {
                            Text(
                                text = "⚡ Eph",
                                color = if (isEphemeral) Color(0xFFF59E0B) else TextMuted,
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace
                            )
                        }

                        // Burn on Read badge / toggle
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(if (isBurnOnRead) Color(0xFFEF4444).copy(alpha = 0.2f) else SurfaceCard)
                                .border(
                                    width = 1.dp,
                                    color = if (isBurnOnRead) Color(0xFFEF4444) else SurfaceCardBorder,
                                    shape = RoundedCornerShape(6.dp)
                                )
                                .clickable {
                                    val nextBurn = !isBurnOnRead
                                    val nextEph = if (nextBurn) false else isEphemeral
                                    onTogglePrivacy(isGiftWrap, nextBurn, nextEph)
                                }
                                .padding(horizontal = 7.dp, vertical = 3.dp)
                        ) {
                            Text(
                                text = "🔥 Burn",
                                color = if (isBurnOnRead) Color(0xFFEF4444) else TextMuted,
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace
                            )
                        }

                        // Hybrid PQC badge indicator if GiftWrap is active (GiftWrap uses ML-KEM-768 hybrid)
                        if (isGiftWrap) {
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(Color(0xFFA855F7).copy(alpha = 0.2f))
                                    .border(
                                        width = 1.dp,
                                        color = Color(0xFFA855F7).copy(alpha = 0.6f),
                                        shape = RoundedCornerShape(6.dp)
                                    )
                                    .padding(horizontal = 7.dp, vertical = 3.dp)
                            ) {
                                Text(
                                    text = "⚛️ PQC",
                                    color = Color(0xFFA855F7),
                                    fontSize = 10.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }
                    }
                }

                // Active File Transfer Banner if currently streaming chunks
                if (activeFileTransfer != null && activeFileTransfer.isActive && activeFileTransfer.progress < 100.0 && activeFileTransfer.status != "completed") {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(SurfaceCard)
                            .padding(horizontal = 12.dp, vertical = 6.dp)
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("🌐 📥 ", fontSize = 12.sp)
                                Text(
                                    text = stringResource(R.string.file_transferring_format, activeFileTransfer.speed.ifBlank { "Nostr Relay" }),
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary
                                )
                            }
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    text = "${activeFileTransfer.progress.toInt()}%",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = NeonEmerald
                                )
                                Spacer(modifier = Modifier.width(6.dp))
                                IconButton(
                                    onClick = { onCancelTransfer(activeFileTransfer.sessionId) },
                                    modifier = Modifier.size(22.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.Close,
                                        contentDescription = stringResource(R.string.transfer_abort),
                                        tint = HangupRed,
                                        modifier = Modifier.size(16.dp)
                                    )
                                }
                            }
                        }
                        Spacer(modifier = Modifier.height(4.dp))
                        LinearProgressIndicator(
                            progress = { (activeFileTransfer.progress / 100.0).toFloat().coerceIn(0f, 1f) },
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(4.dp)
                                .clip(RoundedCornerShape(2.dp)),
                            color = NeonEmerald,
                            trackColor = SurfaceCardBorder,
                        )
                    }
                }

                // Failed Transfer Banner with Retry Action
                if (lastFailedTransfer != null) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(Color(0xFFEF4444).copy(alpha = 0.15f))
                            .border(1.dp, Color(0xFFEF4444).copy(alpha = 0.35f))
                            .padding(horizontal = 12.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier.weight(1f)
                        ) {
                            Text("⚠️ ", fontSize = 12.sp)
                            Text(
                                text = stringResource(R.string.file_transfer_failed),
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                color = TextPrimary
                            )
                        }
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            TextButton(
                                onClick = { onRetryTransfer(lastFailedTransfer.sessionId) },
                                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp)
                            ) {
                                Text(
                                    text = stringResource(R.string.retry),
                                    color = GoldPrimary,
                                    fontSize = 11.sp,
                                    fontWeight = FontWeight.Bold
                                )
                            }
                            IconButton(
                                onClick = onDismissFailedTransfer,
                                modifier = Modifier.size(22.dp)
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Close,
                                    contentDescription = stringResource(R.string.hide),
                                    tint = TextMuted,
                                    modifier = Modifier.size(14.dp)
                                )
                            }
                        }
                    }
                }
            }
        },
        bottomBar = {
            // Input Bar
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .imePadding()
                    .background(SurfaceDark)
                    .border(width = 1.dp, color = SurfaceCardBorder)
                    .padding(8.dp)
            ) {
                // Preview selected attachment if any
                if (!selectedAttachmentPath.isNullOrBlank()) {
                    val isImg = selectedAttachmentName?.let { name ->
                        val lower = name.lowercase()
                        lower.endsWith(".jpg") || lower.endsWith(".jpeg") || lower.endsWith(".png") || lower.endsWith(".webp") || lower.endsWith(".gif")
                    } ?: false

                    val isVideo = selectedAttachmentName?.let { name ->
                        val lower = name.lowercase()
                        lower.endsWith(".mp4") || lower.endsWith(".mov") || lower.endsWith(".webm") || lower.endsWith(".mkv") || lower.endsWith(".3gp")
                    } ?: (selectedAttachmentPath?.lowercase()?.let { p ->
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
                            if (isImg) {
                                val bitmap by produceState<androidx.compose.ui.graphics.ImageBitmap?>(initialValue = null, selectedAttachmentPath) {
                                    value = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
                                        try {
                                            val path = selectedAttachmentPath ?: return@withContext null
                                            val f = File(path)
                                            if (!f.exists() || f.length() <= 0L) return@withContext null
                                            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                                            BitmapFactory.decodeFile(path, bounds)
                                            var sample = 1
                                            while ((bounds.outWidth / (sample * 2)) >= 128 && (bounds.outHeight / (sample * 2)) >= 128) {
                                                sample *= 2
                                            }
                                            val opts = BitmapFactory.Options().apply { inSampleSize = sample }
                                            BitmapFactory.decodeFile(path, opts)?.asImageBitmap()
                                        } catch (_: Exception) {
                                            null
                                        }
                                    }
                                }
                                val previewBmp = bitmap
                                if (previewBmp != null) {
                                    Image(
                                        bitmap = previewBmp,
                                        contentDescription = stringResource(R.string.chat_photo_preview),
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
                                    text = selectedAttachmentName ?: selectedAttachmentPath!!.substringAfterLast("/"),
                                    color = TextPrimary,
                                    fontSize = 12.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Medium,
                                    maxLines = 1
                                )
                                val fileSize = remember(selectedAttachmentPath) {
                                    try {
                                        val bytes = File(selectedAttachmentPath!!).length()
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
                            var keepInGallery by remember { mutableStateOf(org.nostr.golded.util.VideoStorageUtils.isSaveVideoToGalleryEnabled(context)) }
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                modifier = Modifier.padding(end = 4.dp)
                            ) {
                                Checkbox(
                                    checked = keepInGallery,
                                    onCheckedChange = { chk ->
                                        keepInGallery = chk
                                        org.nostr.golded.util.VideoStorageUtils.setSaveVideoToGalleryEnabled(context, chk)
                                        if (chk && !selectedAttachmentPath.isNullOrBlank()) {
                                            val f = File(selectedAttachmentPath!!)
                                            if (f.exists()) {
                                                org.nostr.golded.util.VideoStorageUtils.saveVideoToGallery(context, f)
                                            }
                                        }
                                    },
                                    colors = CheckboxDefaults.colors(checkedColor = GoldPrimary)
                                )
                                Text(stringResource(R.string.to_gallery), fontSize = 10.sp, color = TextPrimary)
                            }
                        }
                        IconButton(
                            onClick = {
                                selectedAttachmentPath = null
                                selectedAttachmentName = null
                            },
                            modifier = Modifier.size(24.dp)
                        ) {
                            Icon(
                                imageVector = Icons.Default.Close,
                                contentDescription = stringResource(R.string.chat_remove_attachment),
                                tint = HangupRed,
                                modifier = Modifier.size(16.dp)
                            )
                        }
                    }
                }

                Column(
                    modifier = Modifier.fillMaxWidth()
                ) {
                    // Unified Composer Context Banner (Forward or Reply Quote)
                    val activeFwd = chatState.pendingForward
                    if (activeFwd != null) {
                        org.nostr.golded.ui.components.ComposerContextBanner(
                            title = "↪ ${stringResource(R.string.forward_from_label)} ${activeFwd.area}${if (activeFwd.author.isNotBlank()) " · ${activeFwd.author}" else ""}",
                            snippet = activeFwd.subject.ifBlank { activeFwd.body }.take(120),
                            accentColor = NeonCyan,
                            onClear = { onClearPendingForward?.invoke() }
                        )
                    } else if (pendingReply != null) {
                        val r = pendingReply!!
                        org.nostr.golded.ui.components.ComposerContextBanner(
                            title = "↩ ${stringResource(R.string.reply_to_label)} ${r.nick}",
                            snippet = if (r.isPartial) "«${r.snippet}»" else r.snippet,
                            accentColor = GoldPrimary,
                            onClear = { pendingReply = null }
                        )
                    }

                    // Burn-after-unblur controls strictly for 1-on-1 E2E DM raster images (never public conferences)
                    val canBurnSelected = chatState.chatType == "e2e" &&
                        org.nostr.golded.ui.components.isRasterImagePath(selectedAttachmentPath)
                    LaunchedEffect(canBurnSelected) {
                        if (!canBurnSelected) burnEnabled = false
                    }
                    if (canBurnSelected) {
                        org.nostr.golded.ui.components.BurnComposerControlRow(
                            burnEnabled = burnEnabled,
                            ttlSeconds = burnTTL,
                            onToggle = { burnEnabled = !burnEnabled },
                            onSelectTTL = { burnTTL = it }
                        )
                    }

                    videoCompressionProgress?.let { pct ->
                        org.nostr.golded.ui.components.VideoCompressionProgressBanner(
                            progress = pct,
                            onCancel = {
                                videoCompressionJob?.cancel()
                                videoCompressionJob = null
                                videoCompressionProgress = null
                            },
                            modifier = Modifier.padding(bottom = 6.dp)
                        )
                    }

                    pendingVideoSend?.let { (captionText, origVideoFile, videoMeta) ->
                        org.nostr.golded.ui.components.VideoQualityPickerDialog(
                            fileName = origVideoFile.name,
                            meta = videoMeta,
                            blossomStatus = blossomStatus,
                            blossomReachableCount = blossomReachableCount,
                            blossomTotalCount = blossomTotalCount,
                            defaultRelayOnly = mediaTransportMode.equals("relay_only", ignoreCase = true),
                            onDismiss = { pendingVideoSend = null },
                            onConfirm = { preset, useRelayOnly ->
                                pendingVideoSend = null
                                val prevMode = mediaTransportMode
                                val tempRelayOverride = useRelayOnly && !prevMode.equals("relay_only", ignoreCase = true)
                                if (tempRelayOverride) {
                                    onSetMediaTransportMode?.invoke("relay_only")
                                }
                                val replySnap = pendingReply
                                pendingReply = null
                                inputText = ""
                                selectedAttachmentPath = null
                                selectedAttachmentName = null

                                videoCompressionJob?.cancel()
                                videoCompressionJob = scope.launch(kotlinx.coroutines.Dispatchers.IO) {
                                    var sent = false
                                    try {
                                        var finalFile = origVideoFile
                                        if (preset != org.nostr.golded.util.VideoQualityPreset.ORIGINAL) {
                                            kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Main) {
                                                videoCompressionProgress = 0
                                            }
                                            val res = org.nostr.golded.util.VideoCompressor.compressVideo(
                                                context = context.applicationContext,
                                                inputFile = origVideoFile,
                                                preset = preset,
                                                onProgress = { p ->
                                                    scope.launch(kotlinx.coroutines.Dispatchers.Main) {
                                                        videoCompressionProgress = p
                                                    }
                                                }
                                            )
                                            finalFile = res.file
                                            if (res.fellBackToOriginal) {
                                                val fallbackMsg = context.getString(R.string.video_compress_fallback_notice)
                                                kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Main) {
                                                    snackbarHostState?.showSnackbar(fallbackMsg)
                                                }
                                            }
                                        }
                                        kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Main) {
                                            videoCompressionProgress = null
                                            if (replySnap != null && onSendMessageWithReply != null) {
                                                onSendMessageWithReply(captionText, finalFile.absolutePath, replySnap)
                                            } else {
                                                onSendMessage(captionText, finalFile.absolutePath)
                                            }
                                            sent = true
                                            if (chatState.messages.isNotEmpty()) {
                                                listState.animateScrollToItem(chatState.messages.size - 1)
                                            }
                                        }
                                        if (tempRelayOverride) {
                                            // Allow Go upload worker to read relay_only mode before restoring persisted preference
                                            kotlinx.coroutines.delay(1500L)
                                            onSetMediaTransportMode?.invoke(prevMode)
                                        }
                                    } finally {
                                        kotlinx.coroutines.withContext(kotlinx.coroutines.NonCancellable + kotlinx.coroutines.Dispatchers.Main) {
                                            videoCompressionProgress = null
                                            videoCompressionJob = null
                                            if (tempRelayOverride && !sent) {
                                                onSetMediaTransportMode?.invoke(prevMode)
                                            }
                                        }
                                    }
                                }
                            }
                        )
                    }

                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        IconButton(
                            onClick = { showAttachmentDialog = true },
                            modifier = Modifier
                                .size(42.dp)
                                .clip(CircleShape)
                                .background(SurfaceCard)
                                .border(width = 1.dp, color = SurfaceCardBorder, shape = CircleShape)
                        ) {
                            Icon(
                                imageVector = Icons.Default.AttachFile,
                                contentDescription = stringResource(R.string.attach_file),
                                tint = GoldPrimary,
                                modifier = Modifier.size(20.dp)
                            )
                        }

                        IconButton(
                            onClick = {
                                val clipFile = org.nostr.golded.util.ImageClipboardHelper.readImageFromClipboard(context)
                                if (clipFile != null) {
                                    val prepared = onPrepareOutboundImage?.invoke(clipFile.absolutePath) ?: clipFile.absolutePath
                                    selectedAttachmentPath = prepared
                                    selectedAttachmentName = File(prepared).name
                                    scope.launch {
                                        snackbarHostState?.showSnackbar(context.getString(R.string.paste_image_staged))
                                    }
                                } else {
                                    scope.launch {
                                        snackbarHostState?.showSnackbar(context.getString(R.string.unsupported_image_format))
                                    }
                                }
                            },
                            modifier = Modifier
                                .size(38.dp)
                                .clip(CircleShape)
                                .background(SurfaceCard)
                                .border(width = 1.dp, color = SurfaceCardBorder, shape = CircleShape)
                        ) {
                            Icon(
                                imageVector = Icons.Default.ContentPaste,
                                contentDescription = stringResource(R.string.paste_image_btn),
                                tint = NeonCyan,
                                modifier = Modifier.size(18.dp)
                            )
                        }

                        OutlinedTextField(
                            value = inputText,
                            onValueChange = { inputText = it },
                            placeholder = {
                                Text(
                                    if (chatState.chatType == "e2e") stringResource(R.string.chat_direct_placeholder) else stringResource(R.string.chat_group_placeholder),
                                    color = TextMuted,
                                    fontSize = 13.sp
                                )
                            },
                            modifier = Modifier
                                .weight(1f)
                                .heightIn(min = 44.dp, max = 110.dp),
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                unfocusedBorderColor = SurfaceCardBorder,
                                focusedTextColor = TextPrimary,
                                unfocusedTextColor = TextPrimary
                            ),
                            shape = RoundedCornerShape(20.dp)
                        )

                        IconButton(
                            onClick = {
                                val trimmed = inputText.trim()
                                if (chatState.chatType != "e2e" && trimmed.contains("voq://secret-net", ignoreCase = true)) {
                                    scope.launch {
                                        snackbarHostState?.showSnackbar("Secret network invites can only be sent in 1-on-1 DMs")
                                    }
                                    return@IconButton
                                }
                                if (canBurnSelected && burnEnabled && !selectedAttachmentPath.isNullOrBlank() && onSendBurnImage != null) {
                                    onSendBurnImage(selectedAttachmentPath!!, burnTTL, trimmed)
                                    burnEnabled = false
                                    inputText = ""
                                    selectedAttachmentPath = null
                                    selectedAttachmentName = null
                                    return@IconButton
                                }
                                val fwd = chatState.pendingForward
                                if (fwd != null && onForwardEchoToDM != null) {
                                    onForwardEchoToDM(fwd, trimmed)
                                    inputText = ""
                                    selectedAttachmentPath = null
                                    selectedAttachmentName = null
                                    return@IconButton
                                }
                                val attPath = selectedAttachmentPath?.trim() ?: ""
                                if (attPath.isNotBlank() && org.nostr.golded.util.VideoCompressionPolicy.isVideoFileName(attPath)) {
                                    val videoFile = File(attPath)
                                    if (videoFile.exists() && videoFile.length() > 0L) {
                                        if (blossomStatus == "unknown") {
                                            onCheckBlossom?.invoke()
                                        }
                                        scope.launch(kotlinx.coroutines.Dispatchers.IO) {
                                            val meta = org.nostr.golded.util.VideoCompressor.probeMetadata(videoFile)
                                            kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Main) {
                                                pendingVideoSend = Triple(trimmed, videoFile, meta)
                                            }
                                        }
                                        return@IconButton
                                    }
                                }
                                if (trimmed.isNotBlank() || attPath.isNotBlank()) {
                                    val r = pendingReply
                                    if (r != null && onSendMessageWithReply != null) {
                                        onSendMessageWithReply(trimmed, attPath, r)
                                        pendingReply = null
                                    } else {
                                        onSendMessage(trimmed, attPath)
                                    }
                                    inputText = ""
                                    selectedAttachmentPath = null
                                    selectedAttachmentName = null
                                    scope.launch {
                                        if (chatState.messages.isNotEmpty()) {
                                            listState.animateScrollToItem(chatState.messages.size - 1)
                                        }
                                    }
                                }
                            },
                            modifier = Modifier
                                .size(44.dp)
                                .clip(CircleShape)
                                .background(GoldPrimary)
                        ) {
                            Icon(
                                imageVector = Icons.Default.Send,
                                contentDescription = stringResource(R.string.send),
                                tint = BackgroundDark,
                                modifier = Modifier.size(20.dp)
                            )
                        }
                    }
                }
            }
        }
    ) { paddingValues ->
        val isSearching = searchQuery.isNotBlank()
        val blockedPks = remember(blockedUsers) { blockedUsers.map { it.pubkey.lowercase() }.toSet() }
        val filteredMessages = remember(chatState.messages, searchQuery, blockedPks) {
            val nonBlocked = chatState.messages.filter { it.fromPK.isBlank() || !blockedPks.contains(it.fromPK.lowercase()) }
            if (!isSearching) nonBlocked
            else {
                val q = searchQuery.trim()
                nonBlocked.filter { msg ->
                    msg.from.contains(q, ignoreCase = true) ||
                    msg.fromPK.contains(q, ignoreCase = true) ||
                    msg.to.contains(q, ignoreCase = true) ||
                    msg.body.contains(q, ignoreCase = true) ||
                    msg.formattedDate.contains(q, ignoreCase = true) ||
                    msg.formattedTime.contains(q, ignoreCase = true)
                }
            }
        }

        if (filteredMessages.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(paddingValues),
                contentAlignment = Alignment.Center
            ) {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Text(if (isSearching) "🔍" else "💬", fontSize = 40.sp)
                    Text(
                        if (isSearching) stringResource(R.string.chat_search_nothing_found_format, searchQuery)
                        else if (chatState.chatType == "e2e") stringResource(R.string.chat_direct_empty_history)
                        else stringResource(R.string.chat_conference_empty_history),
                        color = TextMuted,
                        fontSize = 13.sp,
                        fontFamily = FontFamily.Monospace,
                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                    )
                }
            }
        } else {
            Box(modifier = Modifier.fillMaxSize().padding(paddingValues)) {
                LazyColumn(
                    state = listState,
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    items(
                        items = filteredMessages,
                        key = { it.id.ifBlank { "msg_${it.ts}_${it.body.hashCode()}" } }
                    ) { msg ->
                        ChatBubbleItem(
                            msg = msg,
                            isGroup = chatState.chatType != "e2e",
                            isDirectMessage = chatState.chatType == "e2e",
                            blockedUsers = blockedUsers,
                            isHighlighted = highlightedMsgId == msg.id,
                            highlightFragment = if (highlightedMsgId == msg.id) highlightedFragment else null,
                            onDelete = { onDeleteMessage(msg.id) },
                            onSaveAttachment = { onSaveAttachment(msg.id) },
                            onOpenAttachment = if (onOpenAttachment != null) { { onOpenAttachment(msg.id) } } else null,
                            onOpenExplorer = if (onOpenExplorer != null) { { onOpenExplorer(msg.id) } } else null,
                            onCopyPubkey = onCopyPubkey,
                            onRetryTransfer = onRetryTransfer,
                            onRetryMessage = onRetryMessage,
                            onOpenChatWithAuthor = onOpenChatWithAuthor,
                            isKnownPeer = isKnownPeer,
                            onUrlClick = onUrlClick,
                            onJoinSecretNetwork = onJoinSecretNetwork,
                            onOpenSecretGroup = onOpenSecretGroup,
                            onUnblockAuthor = onUnblockAuthor,
                            onPromptBlockAuthor = { pk, nick ->
                                authorToBlock = Pair(pk, nick)
                            },
                            onReplyFull = {
                                pendingReply = ReplyQuoteModel(
                                    mid = msg.id,
                                    nick = msg.from,
                                    snippet = msg.body.ifBlank { msg.attachmentName ?: "" }.take(240),
                                    isPartial = false
                                )
                            },
                            onQuoteFragment = {
                                fragmentQuoteTarget = msg
                            },
                            onJumpToMessage = { targetId, fragment ->
                                val idx = filteredMessages.indexOfFirst { it.id == targetId }
                                if (idx >= 0) {
                                    scope.launch {
                                        listState.animateScrollToItem(idx)
                                        highlightedMsgId = targetId
                                        highlightedFragment = fragment
                                        showJumpToBottom = true
                                        kotlinx.coroutines.delay(1700)
                                        if (highlightedMsgId == targetId) {
                                            highlightedMsgId = null
                                            highlightedFragment = null
                                        }
                                    }
                                } else {
                                    scope.launch {
                                        snackbarHostState?.showSnackbar(context.getString(R.string.quote_orig_not_found))
                                    }
                                }
                            },
                            onNavigateToEchoPost = onNavigateToEchoPost,
                            onTapBurnMedia = { burnMsg, bm ->
                                if (onUnblurBurnImage != null && !bm.burned) {
                                    scope.launch {
                                        val bytes = onUnblurBurnImage(burnMsg.id)
                                        if (bytes != null && bytes.isNotEmpty()) {
                                            activeBurnViewer = Triple(burnMsg.id, bm, bytes)
                                        } else {
                                            snackbarHostState?.showSnackbar(context.getString(R.string.burn_already_burned))
                                        }
                                    }
                                }
                            }
                        )
                    }
                }
                if (showJumpToBottom && filteredMessages.isNotEmpty()) {
                    SmallFloatingActionButton(
                        onClick = {
                            scope.launch {
                                listState.animateScrollToItem(filteredMessages.size - 1)
                                showJumpToBottom = false
                            }
                        },
                        containerColor = SurfaceDark,
                        contentColor = GoldPrimary,
                        modifier = Modifier
                            .align(Alignment.BottomEnd)
                            .padding(14.dp)
                    ) {
                        Text("↓", fontSize = 16.sp, fontWeight = FontWeight.Bold)
                    }
                }
            }
            fragmentQuoteTarget?.let { targetMsg ->
                org.nostr.golded.ui.components.FragmentQuoteDialog(
                    authorNick = targetMsg.from,
                    fullText = targetMsg.body,
                    onDismiss = { fragmentQuoteTarget = null },
                    onQuoteSelected = { snippet, isPartial ->
                        pendingReply = ReplyQuoteModel(
                            mid = targetMsg.id,
                            nick = targetMsg.from,
                            snippet = snippet.take(240),
                            isPartial = isPartial
                        )
                        fragmentQuoteTarget = null
                    }
                )
            }
        }
    }

    if (showClearConfirmDialog) {
        AlertDialog(
            onDismissRequest = { showClearConfirmDialog = false },
            containerColor = SurfaceCard,
            title = { Text(stringResource(R.string.clear_chat_history_confirm_title), color = HangupRed, fontWeight = FontWeight.Bold) },
            text = {
                Text(
                    stringResource(R.string.chat_delete_history_confirm),
                    color = TextPrimary,
                    fontSize = 13.sp
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        showClearConfirmDialog = false
                        onClearChat?.invoke(chatState.target.ifBlank { chatState.title })
                    },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = HangupRed,
                        contentColor = Color.White
                    )
                ) {
                    Text(stringResource(R.string.clear), fontWeight = FontWeight.Bold)
                }
            },
            dismissButton = {
                TextButton(onClick = { showClearConfirmDialog = false }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            }
        )
    }

    if (showDeleteContactDialog) {
        AlertDialog(
            onDismissRequest = { showDeleteContactDialog = false },
            containerColor = SurfaceCard,
            title = { Text(stringResource(R.string.delete_contact_confirm_title), color = HangupRed, fontWeight = FontWeight.Bold) },
            text = {
                Text(
                    stringResource(R.string.chat_delete_contact_confirm_format, chatState.title),
                    color = TextPrimary,
                    fontSize = 13.sp
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        showDeleteContactDialog = false
                        onDeleteContact?.invoke(chatState.target.ifBlank { chatState.title })
                    },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = HangupRed,
                        contentColor = Color.White
                    )
                ) {
                    Text(stringResource(R.string.delete), fontWeight = FontWeight.Bold)
                }
            },
            dismissButton = {
                TextButton(onClick = { showDeleteContactDialog = false }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            }
        )
    }

    if (authorToBlock != null) {
        val (targetPK, targetNick) = authorToBlock!!
        AuthorBanDialog(
            authorNick = targetNick,
            authorPubkey = targetPK,
            isAreaModerator = isAreaModerator && chatState.chatType != "e2e",
            currentArea = if (chatState.chatType != "e2e") chatState.target else "",
            onDismiss = { authorToBlock = null },
            onOpenChat = if (onOpenChatWithAuthor != null) {
                { onOpenChatWithAuthor(targetNick, targetPK) }
            } else null,
            onConfirmBlock = { pk, nick, reason, area, asMod ->
                onBlockAuthor?.invoke(pk, nick, reason, asMod)
            }
        )
    }

    if (showAttachmentDialog) {
        AttachmentSourceDialog(
            onDismiss = { showAttachmentDialog = false },
            onPickCamera = { triggerCamera() },
            onPickVideo = { triggerVideoCamera() },
            onPickGallery = { galleryPickerLauncher.launch("image/*") },
            onPickFile = { filePickerLauncher.launch("*/*") },
            onPickSecretNetwork = if (chatState.chatType == "e2e" && shareableSecretNets.isNotEmpty()) {
                { showSecretSharePicker = true }
            } else {
                null
            }
        )
    }

    if (showSecretSharePicker) {
        AlertDialog(
            onDismissRequest = { showSecretSharePicker = false },
            containerColor = SurfaceCard,
            title = { Text("🔒 Share Secret Network", color = GoldPrimary, fontWeight = FontWeight.Bold) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        "Only secret networks you belong to can be shared, and only in 1-on-1 DMs.",
                        color = TextMuted,
                        fontSize = 12.sp
                    )
                    shareableSecretNets.forEach { net ->
                        Surface(
                            shape = RoundedCornerShape(8.dp),
                            color = BackgroundDark,
                            border = BorderStroke(1.dp, SurfaceCardBorder),
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable {
                                    val uri = org.nostr.golded.util.NetworkProfileDefaults.buildSecretNetworkInviteUri(net.name, net.key)
                                    showSecretSharePicker = false
                                    if (uri != null) {
                                        onSendMessage(uri, "")
                                    }
                                }
                        ) {
                            Column(modifier = Modifier.padding(10.dp)) {
                                Text(net.name, color = TextPrimary, fontWeight = FontWeight.SemiBold, fontSize = 14.sp)
                                Text(
                                    net.key.take(24) + if (net.key.length > 24) "…" else "",
                                    color = TextMuted,
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }
                    }
                }
            },
            confirmButton = {},
            dismissButton = {
                TextButton(onClick = { showSecretSharePicker = false }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            }
        )
    }

    activeBurnViewer?.let { (burnMsgId, bm, bytes) ->
        org.nostr.golded.ui.components.BurnImageViewerDialog(
            burnId = bm.burnId,
            ttlSeconds = bm.ttlSeconds,
            imageBytes = bytes,
            onDismissAndBurn = {
                activeBurnViewer = null
                onBurnImageNow?.invoke(burnMsgId, bm.burnId)
            }
        )
    }
}

@Composable
fun ChatBubbleItem(
    msg: ChatItemModel,
    isGroup: Boolean,
    isDirectMessage: Boolean = false,
    blockedUsers: List<BlockedUserModel> = emptyList(),
    isHighlighted: Boolean = false,
    highlightFragment: String? = null,
    onDelete: () -> Unit,
    onSaveAttachment: () -> Unit,
    onOpenAttachment: (() -> Unit)? = null,
    onOpenExplorer: (() -> Unit)? = null,
    onCopyPubkey: ((String) -> Unit)? = null,
    onRetryTransfer: ((String) -> Unit)? = null,
    onRetryMessage: ((String) -> Unit)? = null,
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    isKnownPeer: ((pubkey: String) -> Boolean)? = null,
    onUrlClick: ((String) -> Unit)? = null,
    onJoinSecretNetwork: ((name: String, key: String, uri: String) -> Unit)? = null,
    onOpenSecretGroup: ((groupId: String) -> Unit)? = null,
    onUnblockAuthor: ((pubkey: String) -> Unit)? = null,
    onPromptBlockAuthor: ((pubkey: String, nick: String) -> Unit)? = null,
    onReplyFull: (() -> Unit)? = null,
    onQuoteFragment: (() -> Unit)? = null,
    onJumpToMessage: ((targetId: String, fragment: String?) -> Unit)? = null,
    onNavigateToEchoPost: ((area: String, eventId: String) -> Unit)? = null,
    onTapBurnMedia: ((msg: ChatItemModel, bm: BurnMediaModel) -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    var showContextMenu by remember { mutableStateOf(false) }
    var swipeAccum by remember { mutableStateOf(0f) }

    Box(
        modifier = modifier
            .fillMaxWidth()
            .pointerInput(msg.id, onReplyFull) {
                if (onReplyFull != null) {
                    detectHorizontalDragGestures(
                        onDragEnd = {
                            if (kotlin.math.abs(swipeAccum) > 72f) {
                                onReplyFull()
                            }
                            swipeAccum = 0f
                        },
                        onDragCancel = { swipeAccum = 0f },
                        onHorizontalDrag = { _, dragAmount -> swipeAccum += dragAmount }
                    )
                }
            },
        contentAlignment = if (msg.isMe) Alignment.CenterEnd else Alignment.CenterStart
    ) {
        Surface(
            shape = RoundedCornerShape(
                topStart = 14.dp,
                topEnd = 14.dp,
                bottomStart = if (msg.isMe) 14.dp else 2.dp,
                bottomEnd = if (msg.isMe) 2.dp else 14.dp
            ),
            color = when {
                isHighlighted -> GoldPrimary.copy(alpha = 0.34f)
                msg.isMe -> GoldPrimary.copy(alpha = 0.18f)
                else -> SurfaceCard
            },
            border = BorderStroke(
                width = if (isHighlighted) 2.dp else 1.dp,
                color = when {
                    isHighlighted -> GoldPrimary
                    msg.isMe -> GoldPrimary.copy(alpha = 0.8f)
                    else -> SurfaceCardBorder
                }
            ),
            modifier = Modifier
                .widthIn(max = 300.dp)
                .clickable { showContextMenu = true }
        ) {
            Column(modifier = Modifier.padding(10.dp)) {
                msg.forwardMeta?.let { fwd ->
                    org.nostr.golded.ui.components.ForwardEchoCard(
                        fwd = fwd,
                        onClick = { onNavigateToEchoPost?.invoke(fwd.area, fwd.eventId) }
                    )
                }
                msg.replyTo?.let { reply ->
                    org.nostr.golded.ui.components.ReplyQuoteCard(
                        replyTo = reply,
                        onClick = {
                            onJumpToMessage?.invoke(
                                reply.mid,
                                if (reply.isPartial && !reply.mismatch) reply.snippet else null
                            )
                        }
                    )
                }
                msg.burnMedia?.let { bm ->
                    org.nostr.golded.ui.components.BurnMediaCard(
                        burnMedia = bm,
                        onTapToView = { onTapBurnMedia?.invoke(msg, bm) }
                    )
                }
                if (!highlightFragment.isNullOrBlank() && msg.body.isNotBlank()) {
                    Text(
                        text = org.nostr.golded.ui.components.buildHighlightedMessageText(msg.body, highlightFragment),
                        color = TextPrimary,
                        fontSize = 13.sp,
                        modifier = Modifier.padding(bottom = 4.dp)
                    )
                }
                // Author name for incoming group messages - opens DM if known, else User/Ban dialog
                if (!msg.isMe && isGroup) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        modifier = Modifier
                            .clip(RoundedCornerShape(4.dp))
                            .clickable {
                                if (msg.fromPK.isNotBlank() && isKnownPeer?.invoke(msg.fromPK) == true && onOpenChatWithAuthor != null) {
                                    onOpenChatWithAuthor(msg.from, msg.fromPK)
                                } else if (msg.fromPK.isNotBlank() && onPromptBlockAuthor != null) {
                                    onPromptBlockAuthor(msg.fromPK, msg.from)
                                } else if (onOpenChatWithAuthor != null && msg.from.isNotBlank()) {
                                    onOpenChatWithAuthor(msg.from, msg.fromPK)
                                } else if (msg.fromPK.isNotBlank() && onCopyPubkey != null) {
                                    onCopyPubkey(msg.fromPK)
                                }
                            }
                            .padding(horizontal = 2.dp, vertical = 1.dp)
                    ) {
                        Text(
                            text = msg.from,
                            color = GoldPrimary,
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            softWrap = false
                        )
                    }
                    Spacer(modifier = Modifier.height(2.dp))
                }

                // Image / Video / File Attachment if present
                val chatContext = androidx.compose.ui.platform.LocalContext.current
                val resolvedLocal by produceState<Pair<String?, Boolean>>(
                    initialValue = Pair(msg.attachmentPath, false),
                    msg.attachmentPath,
                    msg.attachmentName
                ) {
                    value = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
                        val p = org.nostr.golded.util.ImageUtils.resolveAttachmentPath(chatContext, msg.attachmentPath, msg.attachmentName)
                        val exists = !p.isNullOrBlank() && java.io.File(p).let { it.exists() && it.isFile && it.length() > 0 }
                        Pair(p, exists)
                    }
                }
                val resolvedPath = resolvedLocal.first
                val localImageExists = resolvedLocal.second
                val isImage = org.nostr.golded.util.ImageUtils.isImageAttachment(msg.attachmentName, msg.imageUrl) ||
                        org.nostr.golded.util.ImageUtils.isImageAttachment(msg.attachmentName, resolvedPath)
                val isVideo = org.nostr.golded.util.ImageUtils.isVideoAttachment(msg.attachmentName, msg.imageUrl) ||
                        org.nostr.golded.util.ImageUtils.isVideoAttachment(msg.attachmentName, resolvedPath)
                val isEncryptedMediaUrl = !msg.imageUrl.isNullOrBlank() && (
                    msg.imageUrl.startsWith("nostr-media://", ignoreCase = true) ||
                    msg.imageUrl.substringAfter('#', "").let { frag ->
                        frag.contains("key=") || frag.contains("k2=") || frag.contains("k3=") ||
                        frag.contains("v=2") || frag.contains("v=3")
                    }
                )
                val imageSource = when {
                    localImageExists -> resolvedPath
                    !msg.imageUrl.isNullOrBlank() && !isEncryptedMediaUrl -> msg.imageUrl
                    else -> null
                }

                if (isImage && !imageSource.isNullOrBlank()) {
                    ImageAttachmentView(
                        imageUrl = imageSource,
                        attachmentName = msg.attachmentName,
                        onSaveClick = onSaveAttachment,
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(bottom = 6.dp)
                    )
                } else if (isVideo) {
                    org.nostr.golded.ui.components.VideoAttachmentPlayer(
                        fileName = msg.attachmentName ?: "video.mp4",
                        fileSize = msg.attachmentSize,
                        localFilePath = resolvedPath ?: msg.attachmentPath,
                        onOpenClick = onOpenAttachment,
                        onSaveClick = onSaveAttachment,
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(bottom = 6.dp)
                    )
                } else if (msg.hasAttachment || !msg.attachmentName.isNullOrBlank()) {
                    // Non-image file attachment card
                    FileAttachmentCard(
                        fileName = msg.attachmentName ?: "attachment.bin",
                        fileSize = msg.attachmentSize,
                        localFilePath = resolvedPath ?: msg.attachmentPath,
                        onOpenClick = onOpenAttachment,
                        onSaveClick = onSaveAttachment,
                        onOpenExplorer = onOpenExplorer,
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(bottom = 6.dp)
                    )
                }

                // Body text: do not render redundant placeholder (e.g. "📎 filename.jpg" or raw filename) if image card is already shown
                val isImagePlaceholder = isImage && msg.body.isNotBlank() && (
                    msg.body.trim().startsWith("📎") ||
                    msg.body.trim().equals(msg.attachmentName?.trim(), ignoreCase = true) ||
                    msg.body.trim().equals("📎 ${msg.attachmentName?.trim()}", ignoreCase = true)
                )
                if (msg.body.isNotBlank() && !isImagePlaceholder) {
                    val displayBody = if (isDirectMessage) {
                        msg.body
                    } else {
                        org.nostr.golded.util.NetworkProfileDefaults.neutralizeSecretNetworkLinks(msg.body)
                    }
                    LinkifyText(
                        text = displayBody,
                        color = TextPrimary,
                        fontSize = 14.sp,
                        lineHeight = 18.sp,
                        onUrlClick = onUrlClick,
                        onTextClick = { showContextMenu = true }
                    )
                    if (isDirectMessage) {
                        val secretInvites = org.nostr.golded.util.NetworkProfileDefaults.extractSecretNetworkInvites(msg.body)
                        secretInvites.forEach { invite ->
                            Spacer(modifier = Modifier.height(6.dp))
                            Surface(
                                shape = RoundedCornerShape(10.dp),
                                color = BackgroundDark.copy(alpha = 0.7f),
                                border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.65f)),
                                modifier = Modifier.fillMaxWidth()
                            ) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 10.dp, vertical = 8.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween
                                ) {
                                    Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                                        Text(
                                            text = "🔒 ${invite.name}",
                                            color = GoldPrimary,
                                            fontWeight = FontWeight.Bold,
                                            fontSize = 13.sp
                                        )
                                        Text(
                                            text = "Secret Network Invite",
                                            color = TextMuted,
                                            fontSize = 11.sp
                                        )
                                    }
                                    if (onJoinSecretNetwork != null) {
                                        OutlinedButton(
                                            onClick = { onJoinSecretNetwork(invite.name, invite.key, invite.uri) },
                                            colors = ButtonDefaults.outlinedButtonColors(contentColor = GoldPrimary),
                                            border = BorderStroke(1.dp, GoldPrimary),
                                            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp)
                                        ) {
                                            Text(stringResource(R.string.join_btn), fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                                        }
                                    }
                                }
                            }
                        }
                        val groupInvites = org.nostr.golded.util.NetworkProfileDefaults.extractSecretGroupInvites(msg.body)
                        groupInvites.forEach { gInv ->
                            Spacer(modifier = Modifier.height(6.dp))
                            Surface(
                                shape = RoundedCornerShape(10.dp),
                                color = BackgroundDark.copy(alpha = 0.7f),
                                border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.65f)),
                                modifier = Modifier.fillMaxWidth()
                            ) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 10.dp, vertical = 8.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween
                                ) {
                                    Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                                        Text(
                                            text = "👥 ${gInv.title}",
                                            color = GoldPrimary,
                                            fontWeight = FontWeight.Bold,
                                            fontSize = 13.sp
                                        )
                                        Text(
                                            text = "🔐 Secret Group",
                                            color = TextMuted,
                                            fontSize = 11.sp
                                        )
                                    }
                                    if (onOpenSecretGroup != null) {
                                        OutlinedButton(
                                            onClick = { onOpenSecretGroup(gInv.groupId) },
                                            colors = ButtonDefaults.outlinedButtonColors(contentColor = GoldPrimary),
                                            border = BorderStroke(1.dp, GoldPrimary),
                                            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp)
                                        ) {
                                            Text("Open", fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                                        }
                                    }
                                }
                            }
                        }
                    }
                }

                // Retry Button for interrupted / pending outgoing file transfers
                val isFileTransfer = msg.body.contains("File sent") || msg.hasAttachment || msg.id.startsWith("file_sess_")
                val isPendingOrFailed = msg.body.contains("Waiting") ||
                        msg.body.contains("Error") ||
                        msg.body.contains("interrupted") || msg.body.contains("failed")
                if (msg.isMe && onRetryTransfer != null && isFileTransfer && isPendingOrFailed) {
                    val retryId = msg.id.removePrefix("file_sess_")
                    Spacer(modifier = Modifier.height(6.dp))
                    OutlinedButton(
                        onClick = { onRetryTransfer(retryId) },
                        colors = ButtonDefaults.outlinedButtonColors(
                            contentColor = GoldPrimary
                        ),
                        border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.5f)),
                        shape = RoundedCornerShape(8.dp),
                        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp),
                        modifier = Modifier.height(28.dp)
                    ) {
                        Text(stringResource(R.string.repeat_sending), fontSize = 11.sp, fontFamily = FontFamily.Monospace)
                    }
                }

                Spacer(modifier = Modifier.height(4.dp))

                // Timestamp and Security Mode / E2E / Sent indicator
                Row(
                    modifier = Modifier.align(Alignment.End),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp)
                ) {
                    if (!isDirectMessage) {
                        if (msg.securityBadge.isNotBlank()) {
                            val badgeText = msg.securityBadge
                            val badgeColor = when {
                                badgeText.contains("PQC") -> Color(0xFFA855F7)
                                badgeText.contains("Burn") -> Color(0xFFEF4444)
                                badgeText.contains("Eph") -> Color(0xFFF59E0B)
                                badgeText.contains("Wrap") -> GoldPrimary
                                else -> NeonEmerald
                            }
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(4.dp))
                                    .background(badgeColor.copy(alpha = 0.15f))
                                    .border(0.5.dp, badgeColor.copy(alpha = 0.5f), RoundedCornerShape(4.dp))
                                    .padding(horizontal = 4.dp, vertical = 1.dp)
                            ) {
                                Text(
                                    text = badgeText,
                                    color = badgeColor,
                                    fontSize = 9.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        } else if (msg.isE2E) {
                            Text("🔒", fontSize = 9.sp)
                        }
                    }

                    val displayDateTime = remember(msg.ts, msg.formattedDate, msg.formattedTime) {
                        if (msg.ts > 0L) {
                            java.text.SimpleDateFormat("dd.MM.yy HH:mm", java.util.Locale.getDefault())
                                .format(java.util.Date(msg.ts * 1000L))
                        } else if (msg.formattedDate.isNotBlank()) {
                            msg.formattedDate
                        } else {
                            msg.formattedTime
                        }
                    }
                    Text(
                        text = displayDateTime,
                        color = TextMuted,
                        fontSize = 10.sp,
                        fontFamily = FontFamily.Monospace
                    )
                    if (msg.isMe) {
                        if (msg.status == "pending") {
                            Text(
                                text = stringResource(R.string.pending_retry_badge),
                                color = Color(0xFFF59E0B),
                                fontSize = 10.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(3.dp))
                                    .background(Color(0xFFF59E0B).copy(alpha = 0.15f))
                                    .clickable { onRetryMessage?.invoke(msg.id) }
                                    .padding(horizontal = 4.dp, vertical = 1.dp)
                            )
                        } else {
                            Text(
                                text = "✓ sent",
                                color = NeonEmerald,
                                fontSize = 10.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold
                            )
                        }
                    }
                }
            }
        }

        // Context menu popup
        DropdownMenu(
            expanded = showContextMenu,
            onDismissRequest = { showContextMenu = false }
        ) {
            if (onReplyFull != null) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.reply_action), color = GoldPrimary) },
                    leadingIcon = { Icon(Icons.Default.Reply, contentDescription = null, tint = GoldPrimary) },
                    onClick = {
                        showContextMenu = false
                        onReplyFull()
                    }
                )
            }
            if (onQuoteFragment != null && msg.body.isNotBlank()) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.reply_quote_fragment), color = NeonCyan) },
                    leadingIcon = { Icon(Icons.Default.FormatQuote, contentDescription = null, tint = NeonCyan) },
                    onClick = {
                        showContextMenu = false
                        onQuoteFragment()
                    }
                )
            }
            val copyImgPath = msg.attachmentPath ?: msg.imageUrl
            if (msg.hasAttachment && !copyImgPath.isNullOrBlank() && !org.nostr.golded.util.ImageClipboardHelper.isBurnMediaPath(copyImgPath, false)) {
                val menuCtx = LocalContext.current
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.copy_image_btn)) },
                    leadingIcon = { Icon(Icons.Default.Image, contentDescription = null) },
                    onClick = {
                        showContextMenu = false
                        val resolved = org.nostr.golded.util.ImageUtils.resolveAttachmentPath(menuCtx, msg.attachmentPath, msg.attachmentName) ?: copyImgPath
                        org.nostr.golded.util.ImageClipboardHelper.copyImageFileToClipboard(menuCtx, resolved, false)
                    }
                )
            }
            if (msg.isMe && msg.status == "pending" && onRetryMessage != null) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.retry_send_btn), color = Color(0xFFF59E0B)) },
                    leadingIcon = { Icon(Icons.Default.Refresh, contentDescription = null, tint = Color(0xFFF59E0B)) },
                    onClick = {
                        onRetryMessage(msg.id)
                        showContextMenu = false
                    }
                )
            }
            if (!msg.isMe && onOpenChatWithAuthor != null && msg.from.isNotBlank()) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.chat_with_author_format, msg.from)) },
                    leadingIcon = { Icon(Icons.Default.Chat, contentDescription = null, tint = GoldPrimary) },
                    onClick = {
                        onOpenChatWithAuthor(msg.from, msg.fromPK)
                        showContextMenu = false
                    }
                )
            }
            if (msg.body.isNotBlank() && onCopyPubkey != null) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.copy_text)) },
                    leadingIcon = { Icon(Icons.Default.ContentCopy, contentDescription = null) },
                    onClick = {
                        onCopyPubkey(msg.body)
                        showContextMenu = false
                    }
                )
            }
            if (msg.hasAttachment) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.save_attachment)) },
                    leadingIcon = { Icon(Icons.Default.Download, contentDescription = null) },
                    onClick = {
                        onSaveAttachment()
                        showContextMenu = false
                    }
                )
            }
            if (!msg.isMe && msg.fromPK.isNotBlank() && (onPromptBlockAuthor != null || onUnblockAuthor != null)) {
                val isBlocked = blockedUsers.any { it.pubkey.equals(msg.fromPK, ignoreCase = true) }
                if (isBlocked) {
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.unblock_author_format, msg.from), color = NeonEmerald) },
                        leadingIcon = { Icon(Icons.Default.Check, contentDescription = null, tint = NeonEmerald) },
                        onClick = {
                            showContextMenu = false
                            onUnblockAuthor?.invoke(msg.fromPK)
                        }
                    )
                } else {
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.block_author_format, msg.from), color = Color(0xFFEF4444)) },
                        leadingIcon = { Icon(Icons.Default.Block, contentDescription = null, tint = Color(0xFFEF4444)) },
                        onClick = {
                            showContextMenu = false
                            onPromptBlockAuthor?.invoke(msg.fromPK, msg.from)
                        }
                    )
                }
            }
            if (msg.canDelete) {
                DropdownMenuItem(
                    text = { Text(stringResource(R.string.delete_message), color = HangupRed) },
                    leadingIcon = { Icon(Icons.Default.Delete, contentDescription = null, tint = HangupRed) },
                    onClick = {
                        onDelete()
                        showContextMenu = false
                    }
                )
            }
        }
    }
}
