package org.nostr.golded.ui.screens

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import android.Manifest
import android.content.pm.PackageManager
import android.graphics.BitmapFactory
import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import java.io.File
import java.io.FileOutputStream
import kotlinx.coroutines.launch
import org.nostr.golded.theme.*
import org.nostr.golded.ui.components.AttachmentSourceDialog
import org.nostr.golded.ui.components.AuthorBanDialog
import org.nostr.golded.ui.components.FileAttachmentCard
import org.nostr.golded.ui.components.GoldedHeaderCard
import org.nostr.golded.ui.components.ImageAttachmentView
import org.nostr.golded.ui.components.QuoteText
import org.nostr.golded.ui.components.VideoAttachmentPlayer
import org.nostr.golded.viewmodel.BlockedUserModel
import org.nostr.golded.viewmodel.MessageModel

@Composable
fun MessageReaderScreen(
    message: MessageModel,
    threadMessages: List<MessageModel> = emptyList(),
    targetMsgId: String = "",
    onSelectActiveMessage: ((MessageModel) -> Unit)? = null,
    onBackClick: () -> Unit,
    onReplySend: (replyText: String, attachPath: String?, targetMsgId: String?) -> Unit,
    onStartCallWithAuthor: (String) -> Unit,
    onSaveAttachment: ((msgId: String) -> Unit)? = null,
    onOpenAttachment: ((msgId: String) -> Unit)? = null,
    onOpenExplorer: ((msgId: String) -> Unit)? = null,
    onDeleteMessage: ((msgId: String) -> Unit)? = null,
    onDeleteBranch: ((msgId: String) -> Unit)? = null,
    onBlockAuthor: ((pubkey: String, nick: String, reason: String, asModerator: Boolean) -> Unit)? = null,
    onUnblockAuthor: ((pubkey: String) -> Unit)? = null,
    blockedUsers: List<BlockedUserModel> = emptyList(),
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    onForwardToDM: ((org.nostr.golded.viewmodel.PendingForwardDraft) -> Unit)? = null,
    isKnownPeer: ((pubkey: String) -> Boolean)? = null,
    onOpenGroupChat: ((area: String) -> Unit)? = null,
    onRetryMessage: ((msgId: String) -> Unit)? = null,
    onUrlClick: ((String) -> Unit)? = null,
    downloadingAttachmentMsgIds: Set<String> = emptySet(),
    onPinMessage: ((area: String, msgId: String) -> Unit)? = null,
    onUnpinMessage: ((area: String) -> Unit)? = null,
    isAreaModerator: Boolean = false,
    onJoinSecretNetwork: ((name: String, key: String, uri: String) -> Unit)? = null,
    onOpenSecretGroup: ((groupId: String) -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    var replyText by remember { mutableStateOf("") }
    var replyTargetMsg by remember { mutableStateOf<MessageModel?>(null) }
    var authorToBlock by remember { mutableStateOf<MessageModel?>(null) }
    var messageToDelete by remember { mutableStateOf<MessageModel?>(null) }

    val coroutineScope = rememberCoroutineScope()
    val context = LocalContext.current
    var selectedAttachmentPath by remember { mutableStateOf<String?>(null) }
    var selectedAttachmentName by remember { mutableStateOf<String?>(null) }
    var showAttachmentDialog by remember { mutableStateOf(false) }
    var pendingCameraUri by remember { mutableStateOf<Uri?>(null) }
    var pendingCameraFile by remember { mutableStateOf<File?>(null) }

    val copyUriToCache: (Uri, String?) -> Pair<String, String>? = { uri, defaultExt ->
        try {
            val contentResolver = context.contentResolver
            var name: String? = null
            contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                val nameIndex = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (cursor.moveToFirst() && nameIndex >= 0) {
                    name = cursor.getString(nameIndex)
                }
            }
            val fileName: String = name?.takeIf { it.isNotBlank() }
                ?: "attachment_${System.currentTimeMillis()}.${defaultExt ?: "bin"}"
            val tempFile = File(context.cacheDir, fileName)
            contentResolver.openInputStream(uri)?.use { input ->
                FileOutputStream(tempFile).use { output ->
                    input.copyTo(output)
                }
            }
            Pair(tempFile.absolutePath, fileName)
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

    val blockedPks = remember(blockedUsers) { blockedUsers.map { it.pubkey.lowercase() }.toSet() }
    val displayMessages = remember(message, threadMessages, blockedPks) {
        val raw = if (threadMessages.isNotEmpty()) threadMessages else listOf(message)
        raw.filter { it.fromPK.isBlank() || !blockedPks.contains(it.fromPK.lowercase()) }
    }

    var activeMsgId by remember(message.id, targetMsgId) {
        mutableStateOf(if (targetMsgId.isNotBlank()) targetMsgId else message.id)
    }

    val activeMessage = displayMessages.firstOrNull { it.id == activeMsgId } ?: message

    val listState = rememberLazyListState()
    var hasAutoScrolled by remember(message.id, targetMsgId) { mutableStateOf(false) }

    val targetIndex = remember(displayMessages, activeMsgId) {
        val idx = displayMessages.indexOfFirst { it.id == activeMsgId }
        if (idx >= 0) idx else 0
    }

    LaunchedEffect(targetIndex, displayMessages) {
        if (!hasAutoScrolled && targetIndex in displayMessages.indices) {
            listState.scrollToItem(targetIndex, 0)
            hasAutoScrolled = true
        }
    }

    // Auto-scroll to newly sent message or newly added reply at the bottom
    var prevMessageCount by remember { mutableStateOf(displayMessages.size) }
    LaunchedEffect(displayMessages.size) {
        if (displayMessages.size > prevMessageCount) {
            val lastMsg = displayMessages.lastOrNull()
            if (lastMsg != null && (lastMsg.status == "pending" || lastMsg.status == "sending" || lastMsg.isOwn)) {
                activeMsgId = lastMsg.id
                listState.animateScrollToItem(displayMessages.size - 1)
            }
        }
        prevMessageCount = displayMessages.size
    }

    val peerNick = if (activeMessage.isOwn) {
        if (activeMessage.to.isNotBlank() && !activeMessage.to.equals("All", ignoreCase = true)) activeMessage.to else ""
    } else {
        activeMessage.from
    }
    val peerPK = if (activeMessage.isOwn) {
        activeMessage.peerPK
    } else {
        if (activeMessage.peerPK.isNotBlank()) activeMessage.peerPK else activeMessage.fromPK
    }
    val hasDirectPeer = peerNick.isNotBlank()

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
    ) {
        // Top Header
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(SurfaceDark)
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onBackClick, modifier = Modifier.size(28.dp)) {
                    Icon(
                        imageVector = Icons.Default.ArrowBack,
                        contentDescription = "Back",
                        tint = GoldPrimary
                    )
                }
                Spacer(modifier = Modifier.width(12.dp))
                Column {
                    Text(
                        text = "AREA: ${activeMessage.area}",
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = GoldPrimary
                    )
                    if (displayMessages.size > 1) {
                        val activePos = (displayMessages.indexOfFirst { it.id == activeMessage.id } + 1).coerceAtLeast(1)
                        Text(
                            text = stringResource(R.string.thread_count_format, activePos, displayMessages.size),
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = TextMuted
                        )
                    }
                }
            }

            Row(verticalAlignment = Alignment.CenterVertically) {
                if (activeMessage.id.isNotBlank() && !activeMessage.isE2E && !activeMessage.area.equals("NETMAIL", ignoreCase = true)) {
                    IconButton(
                        onClick = {
                            org.nostr.golded.util.DeepLinkShareHelper.share(
                                context = context,
                                kind = "post",
                                targetId = activeMessage.id,
                                areaOrHint = activeMessage.area
                            )
                        },
                        modifier = Modifier
                            .size(32.dp)
                            .clip(CircleShape)
                            .background(GoldPrimary.copy(alpha = 0.2f))
                    ) {
                        Icon(
                            imageVector = Icons.Default.Share,
                            contentDescription = stringResource(R.string.deeplink_share_link),
                            tint = GoldPrimary,
                            modifier = Modifier.size(16.dp)
                        )
                    }
                    Spacer(modifier = Modifier.width(8.dp))
                }
                if (onForwardToDM != null && !activeMessage.isE2E) {
                    IconButton(
                        onClick = {
                            onForwardToDM.invoke(
                                org.nostr.golded.viewmodel.PendingForwardDraft(
                                    area = activeMessage.area,
                                    eventId = activeMessage.id,
                                    author = activeMessage.from,
                                    subject = activeMessage.subject,
                                    body = activeMessage.body,
                                    attachRef = activeMessage.imageUrl ?: activeMessage.attachmentPath ?: ""
                                )
                            )
                        },
                        modifier = Modifier
                            .size(32.dp)
                            .clip(CircleShape)
                            .background(NeonCyan.copy(alpha = 0.18f))
                    ) {
                        Text("↪", fontSize = 14.sp, color = NeonCyan)
                    }
                    Spacer(modifier = Modifier.width(8.dp))
                }
                val canBlock = (onBlockAuthor != null || onUnblockAuthor != null) && activeMessage.fromPK.isNotBlank() && !activeMessage.isOwn
                val canDelete = activeMessage.canDelete && onDeleteMessage != null
                val canPin = isAreaModerator && onPinMessage != null && onUnpinMessage != null
                if (canBlock || canDelete || canPin) {
                    var showReaderOverflow by remember { mutableStateOf(false) }
                    Box {
                        IconButton(
                            onClick = { showReaderOverflow = true },
                            modifier = Modifier.size(32.dp)
                        ) {
                            Icon(
                                imageVector = Icons.Default.MoreVert,
                                contentDescription = stringResource(R.string.more_actions),
                                tint = TextSecondary,
                                modifier = Modifier.size(18.dp)
                            )
                        }
                        DropdownMenu(
                            expanded = showReaderOverflow,
                            onDismissRequest = { showReaderOverflow = false },
                            modifier = Modifier.background(SurfaceDark)
                        ) {
                            if (canPin) {
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            text = if (activeMessage.isPinned) "📌 Unpin" else "📍 Pin",
                                            color = GoldPrimary,
                                            fontSize = 13.sp
                                        )
                                    },
                                    onClick = {
                                        showReaderOverflow = false
                                        if (activeMessage.isPinned) {
                                            onUnpinMessage!!.invoke(activeMessage.area)
                                        } else {
                                            onPinMessage!!.invoke(activeMessage.area, activeMessage.id)
                                        }
                                    }
                                )
                            }
                            if (canBlock) {
                                val isBlocked = blockedUsers.any { it.pubkey.equals(activeMessage.fromPK, ignoreCase = true) }
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            text = if (isBlocked) "Unblock Author" else "Block Author",
                                            color = if (isBlocked) NeonEmerald else HangupRed,
                                            fontSize = 13.sp
                                        )
                                    },
                                    leadingIcon = {
                                        Icon(
                                            imageVector = if (isBlocked) Icons.Default.Check else Icons.Default.Block,
                                            contentDescription = null,
                                            tint = if (isBlocked) NeonEmerald else HangupRed
                                        )
                                    },
                                    onClick = {
                                        showReaderOverflow = false
                                        if (isBlocked) {
                                            onUnblockAuthor?.invoke(activeMessage.fromPK)
                                        } else {
                                            authorToBlock = activeMessage
                                        }
                                    }
                                )
                            }
                            if (canDelete) {
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            text = stringResource(R.string.delete),
                                            color = GoldSecondary,
                                            fontSize = 13.sp
                                        )
                                    },
                                    leadingIcon = {
                                        Icon(
                                            imageVector = Icons.Default.Delete,
                                            contentDescription = null,
                                            tint = GoldSecondary
                                        )
                                    },
                                    onClick = {
                                        showReaderOverflow = false
                                        messageToDelete = activeMessage
                                    }
                                )
                            }
                        }
                    }
                }
            }
        }

        val firstUnreadIdx = remember(displayMessages) {
            displayMessages.indexOfFirst { it.isUnread && !it.isOwn }
        }
        val unreadInThreadCount = remember(displayMessages) {
            displayMessages.count { it.isUnread && !it.isOwn }
        }

        // Scrollable Thread Stream (LazyColumn)
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
        ) {
            LazyColumn(
                state = listState,
                modifier = Modifier
                    .fillMaxSize()
                    .padding(horizontal = 12.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp),
                contentPadding = PaddingValues(top = 12.dp, bottom = 20.dp)
            ) {
                itemsIndexed(displayMessages, key = { index, msg -> if (msg.id.isNotBlank()) "${msg.id}_$index" else "msg_idx_$index" }) { index, msg ->
                    // Glowing Unread Divider above the first unread message
                    if (index == firstUnreadIdx && unreadInThreadCount > 0) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Box(
                                modifier = Modifier
                                    .weight(1f)
                                    .height(1.dp)
                                    .background(GoldPrimary.copy(alpha = 0.6f))
                            )
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(GoldPrimary.copy(alpha = 0.15f))
                                    .border(1.dp, GoldPrimary.copy(alpha = 0.8f), RoundedCornerShape(12.dp))
                                    .padding(horizontal = 10.dp, vertical = 3.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(6.dp)
                                        .clip(CircleShape)
                                        .background(GoldPrimary)
                                )
                                Spacer(modifier = Modifier.width(6.dp))
                                Text(
                                    text = "NEW REPLIES ($unreadInThreadCount)",
                                    fontSize = 10.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary
                                )
                            }
                            Box(
                                modifier = Modifier
                                    .weight(1f)
                                    .height(1.dp)
                                    .background(GoldPrimary.copy(alpha = 0.6f))
                            )
                        }
                    }
                val msgPeerNick = if (msg.isOwn) {
                    if (msg.to.isNotBlank() && !msg.to.equals("All", ignoreCase = true)) msg.to else ""
                } else {
                    msg.from
                }
                val msgPeerPK = if (msg.isOwn) {
                    msg.peerPK
                } else {
                    if (msg.peerPK.isNotBlank()) msg.peerPK else msg.fromPK
                }
                val msgHasDirectPeer = msgPeerNick.isNotBlank()

                val isSelected = (msg.id == activeMessage.id)
                val isMultiple = displayMessages.size > 1
                val isPending = (msg.status == "pending" || msg.status == "sending" || msg.status == "queue")
                val isFailed = (msg.status == "failed" || msg.status == "error")

                Card(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .border(
                            width = if (msg.isPinned) 1.5.dp else if (isPending) 1.dp else if (isSelected && isMultiple) 1.5.dp else 1.dp,
                            color = when {
                                isPending -> TextMuted.copy(alpha = 0.45f)
                                isFailed -> HangupRed.copy(alpha = 0.6f)
                                msg.isPinned -> NeonEmerald
                                isSelected && isMultiple -> GoldPrimary
                                else -> SurfaceCardBorder
                            },
                            shape = RoundedCornerShape(12.dp)
                        )
                        .clickable {
                            activeMsgId = msg.id
                            onSelectActiveMessage?.invoke(msg)
                        },
                    colors = CardDefaults.cardColors(
                        containerColor = when {
                            isPending -> SurfaceDark.copy(alpha = 0.55f)
                            isSelected && isMultiple -> SurfaceDark
                            else -> SurfaceCard
                        }
                    ),
                    shape = RoundedCornerShape(12.dp)
                ) {
                    Column(
                        modifier = Modifier
                            .padding(14.dp)
                            .then(if (isPending) Modifier.alpha(0.72f) else Modifier)
                    ) {
                        // Thread Sequence Header Badge
                        if (isMultiple) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(bottom = 8.dp),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    Box(
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(4.dp))
                                            .background(if (isPending) SurfaceCardBorder else if (isSelected) GoldPrimary else SurfaceCardBorder)
                                            .padding(horizontal = 6.dp, vertical = 2.dp)
                                    ) {
                                        Text(
                                            text = "#${index + 1}/${displayMessages.size}",
                                            fontSize = 11.sp,
                                            fontWeight = FontWeight.Bold,
                                            color = if (isPending) TextMuted else if (isSelected) BackgroundDark else TextMuted,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                    if (isPending) {
                                        Spacer(modifier = Modifier.width(8.dp))
                                        Text(
                                            text = "⏳ " + stringResource(R.string.status_sending),
                                            fontSize = 11.sp,
                                            fontWeight = FontWeight.Bold,
                                            color = TextMuted,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    } else if (msg.isPinned) {
                                        Spacer(modifier = Modifier.width(8.dp))
                                        Box(
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(NeonEmerald.copy(alpha = 0.15f))
                                                .border(1.dp, NeonEmerald.copy(alpha = 0.6f), RoundedCornerShape(4.dp))
                                                .padding(horizontal = 6.dp, vertical = 2.dp)
                                        ) {
                                            Text(
                                                text = stringResource(R.string.pinned_badge),
                                                fontSize = 11.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = NeonEmerald,
                                                fontFamily = FontFamily.Monospace
                                            )
                                        }
                                    }
                                    if (isSelected && !isPending) {
                                        Spacer(modifier = Modifier.width(8.dp))
                                        Text(
                                            text = stringResource(R.string.active_message_badge),
                                            fontSize = 11.sp,
                                            fontWeight = FontWeight.Bold,
                                            color = GoldPrimary,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                }
                                if (!isSelected && !isPending) {
                                    Text(
                                        text = stringResource(R.string.tap_to_focus),
                                        fontSize = 10.sp,
                                        color = TextMuted,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                            }
                        }

                        val replyLabel = when {
                            msg.replyToIndex > 0 && msg.replyToAuthor.isNotBlank() -> "#${msg.replyToIndex} @${msg.replyToAuthor}"
                            msg.replyToAuthor.isNotBlank() -> "@${msg.replyToAuthor}"
                            else -> ""
                        }
                        val parentMsgIndex = if (msg.replyToId.isNotBlank()) displayMessages.indexOfFirst { it.id == msg.replyToId } else -1

                        GoldedHeaderCard(
                            from = msg.from,
                            to = msg.to,
                            date = msg.formattedDate,
                            subject = msg.subject,
                            securityBadge = msg.securityBadge.ifBlank { if (msg.isE2E) "🔒 E2E" else "" },
                            status = msg.status,
                            isOwn = msg.isOwn,
                            isReplyToMe = msg.isReplyToMe,
                            replyToLabel = replyLabel,
                            onReplyToClick = if (parentMsgIndex >= 0) {
                                {
                                    activeMsgId = msg.replyToId
                                    coroutineScope.launch { listState.animateScrollToItem(parentMsgIndex) }
                                }
                            } else null,
                            onAuthorClick = if (!msg.isOwn && (msg.fromPK.isNotBlank() || msg.from.isNotBlank())) {
                                {
                                    val apk = msg.fromPK.ifBlank { msg.peerPK }
                                    if (apk.isNotBlank() && isKnownPeer?.invoke(apk) == true && onOpenChatWithAuthor != null) {
                                        onOpenChatWithAuthor.invoke(msg.from, apk)
                                    } else {
                                        authorToBlock = msg
                                    }
                                }
                            } else null,
                            onRecipientClick = if (msg.to.isNotBlank() && !msg.to.equals("All", ignoreCase = true)) {
                                {
                                    if (msg.peerPK.isNotBlank() && isKnownPeer?.invoke(msg.peerPK) == true && onOpenChatWithAuthor != null) {
                                        onOpenChatWithAuthor.invoke(msg.to, msg.peerPK)
                                    } else if (msg.peerPK.isNotBlank()) {
                                        authorToBlock = msg.copy(from = msg.to, fromPK = msg.peerPK, isOwn = false)
                                    } else {
                                        onOpenChatWithAuthor?.invoke(msg.to, msg.peerPK)
                                    }
                                }
                            } else null,
                            onRetry = if (onRetryMessage != null) { { onRetryMessage(msg.id) } } else null
                        )

                        // Deduplicated 1-line parent quote pill (only shown if body doesn't already contain a > quote)
                        val bodyHasQuote = msg.body.trimStart().startsWith(">")
                        if (msg.replyToSnippet.isNotBlank() && !bodyHasQuote) {
                            Spacer(modifier = Modifier.height(8.dp))
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(SurfaceDark.copy(alpha = 0.6f))
                                    .border(1.dp, QuoteLevel1.copy(alpha = 0.35f), RoundedCornerShape(6.dp))
                                    .then(
                                        if (parentMsgIndex >= 0) Modifier.clickable {
                                            activeMsgId = msg.replyToId
                                            coroutineScope.launch { listState.animateScrollToItem(parentMsgIndex) }
                                        } else Modifier
                                    )
                                    .padding(horizontal = 8.dp, vertical = 5.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = "↩ ${if (msg.replyToAuthor.isNotBlank()) "@${msg.replyToAuthor}: " else ""}\"${msg.replyToSnippet}\"",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = TextMuted,
                                    maxLines = 1,
                                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                )
                            }
                        }

                        Spacer(modifier = Modifier.height(14.dp))

                        QuoteText(body = msg.body, onUrlClick = onUrlClick)

                        if (msg.isE2E || msg.area.equals("NETMAIL", ignoreCase = true)) {
                            val secretInvites = org.nostr.golded.util.NetworkProfileDefaults.extractSecretNetworkInvites(msg.body)
                            secretInvites.forEach { invite ->
                                Spacer(modifier = Modifier.height(10.dp))
                                Surface(
                                    shape = RoundedCornerShape(10.dp),
                                    color = BackgroundDark.copy(alpha = 0.7f),
                                    border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.65f)),
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .padding(horizontal = 12.dp, vertical = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween
                                    ) {
                                        Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                                            Text(
                                                text = "🔒 ${invite.name}",
                                                color = GoldPrimary,
                                                fontWeight = FontWeight.Bold,
                                                fontSize = 14.sp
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
                                                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp)
                                            ) {
                                                Text(stringResource(R.string.join_btn), fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                                            }
                                        }
                                    }
                                }
                            }
                            val groupInvites = org.nostr.golded.util.NetworkProfileDefaults.extractSecretGroupInvites(msg.body)
                            groupInvites.forEach { gInv ->
                                Spacer(modifier = Modifier.height(10.dp))
                                Surface(
                                    shape = RoundedCornerShape(10.dp),
                                    color = BackgroundDark.copy(alpha = 0.7f),
                                    border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.65f)),
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .padding(horizontal = 12.dp, vertical = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween
                                    ) {
                                        Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                                            Text(
                                                text = "👥 ${gInv.title}",
                                                color = GoldPrimary,
                                                fontWeight = FontWeight.Bold,
                                                fontSize = 14.sp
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
                                                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp)
                                            ) {
                                                Text("Open", fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                                            }
                                        }
                                    }
                                }
                            }
                        }

                        val isImage = org.nostr.golded.util.ImageUtils.isImageAttachment(msg.attachmentName, msg.imageUrl) ||
                                org.nostr.golded.util.ImageUtils.isImageAttachment(msg.attachmentName, msg.attachmentPath)
                        val isVideo = org.nostr.golded.util.ImageUtils.isVideoAttachment(msg.attachmentName, msg.imageUrl) ||
                                org.nostr.golded.util.ImageUtils.isVideoAttachment(msg.attachmentName, msg.attachmentPath)
                        val isMsgDownloading = downloadingAttachmentMsgIds.contains(msg.id)
                        val localImageExists = !msg.attachmentPath.isNullOrBlank() && java.io.File(msg.attachmentPath).let { it.exists() && it.isFile && it.length() > 0 }
                        val imageSource = when {
                            !msg.imageUrl.isNullOrBlank() -> msg.imageUrl
                            localImageExists -> msg.attachmentPath
                            else -> null
                        }

                        if (isImage && !imageSource.isNullOrBlank()) {
                            Spacer(modifier = Modifier.height(14.dp))
                            ImageAttachmentView(
                                imageUrl = imageSource,
                                attachmentName = msg.attachmentName,
                                onSaveClick = { onSaveAttachment?.invoke(msg.id) }
                            )
                        } else if (isVideo) {
                            Spacer(modifier = Modifier.height(14.dp))
                            VideoAttachmentPlayer(
                                fileName = msg.attachmentName ?: "video.mp4",
                                fileSize = msg.attachmentSize,
                                localFilePath = msg.attachmentPath,
                                isDownloading = isMsgDownloading,
                                onOpenClick = if (onOpenAttachment != null) { { onOpenAttachment(msg.id) } } else null,
                                onSaveClick = { onSaveAttachment?.invoke(msg.id) }
                            )
                        } else if (msg.hasAttachment || !msg.attachmentName.isNullOrBlank()) {
                            Spacer(modifier = Modifier.height(14.dp))
                            FileAttachmentCard(
                                fileName = msg.attachmentName ?: "attachment.bin",
                                fileSize = msg.attachmentSize,
                                localFilePath = msg.attachmentPath,
                                isDownloading = isMsgDownloading,
                                onOpenClick = if (onOpenAttachment != null) { { onOpenAttachment(msg.id) } } else null,
                                onSaveClick = { onSaveAttachment?.invoke(msg.id) },
                                onOpenExplorer = if (onOpenExplorer != null) { { onOpenExplorer(msg.id) } } else null
                            )
                        }

                        Spacer(modifier = Modifier.height(10.dp))

                        // Modern Streamlined Action Footer: Quick Reply + Overflow Menu (···)
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(top = 4.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            // Quick Reply Pill
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(SurfaceDark)
                                    .border(1.dp, GoldPrimary.copy(alpha = 0.5f), RoundedCornerShape(8.dp))
                                    .clickable {
                                        activeMsgId = msg.id
                                        replyTargetMsg = msg
                                        onSelectActiveMessage?.invoke(msg)
                                        replyText = "Hi ${msg.from}!\n\n"
                                    }
                                    .padding(horizontal = 10.dp, vertical = 6.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Icon(
                                    imageVector = Icons.Default.ChatBubbleOutline,
                                    contentDescription = stringResource(R.string.reply),
                                    tint = GoldPrimary,
                                    modifier = Modifier.size(14.dp)
                                )
                                Spacer(modifier = Modifier.width(5.dp))
                                Text(
                                    text = stringResource(R.string.reply),
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary
                                )
                            }

                            // Overflow Menu Button [···]
                            Box {
                                var cardMenuExpanded by remember { mutableStateOf(false) }

                                IconButton(
                                    onClick = { cardMenuExpanded = true },
                                    modifier = Modifier.size(32.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.MoreVert,
                                        contentDescription = stringResource(R.string.actions),
                                        tint = TextMuted,
                                        modifier = Modifier.size(18.dp)
                                    )
                                }

                                DropdownMenu(
                                    expanded = cardMenuExpanded,
                                    onDismissRequest = { cardMenuExpanded = false }
                                ) {
                                    // ❝ Quote
                                    DropdownMenuItem(
                                        text = { Text("❝ " + stringResource(R.string.quote), fontSize = 13.sp) },
                                        onClick = {
                                            cardMenuExpanded = false
                                            activeMsgId = msg.id
                                            replyTargetMsg = msg
                                            onSelectActiveMessage?.invoke(msg)
                                            replyText = formatFidonetQuote(msg.from, msg.body)
                                        }
                                    )

                                    // 💬 Direct Chat
                                    if (onOpenChatWithAuthor != null && msgHasDirectPeer) {
                                        val chatLabel = if (msg.isOwn) {
                                            if (msgPeerNick.isNotBlank()) stringResource(R.string.direct_chat_with_format, msgPeerNick) else stringResource(R.string.chat_quick_button)
                                        } else {
                                            if (msg.isE2E || msg.area.equals("NETMAIL", ignoreCase = true)) stringResource(R.string.reader_p2p_chat) else stringResource(R.string.reader_author_chat)
                                        }
                                        DropdownMenuItem(
                                            text = { Text(chatLabel, fontSize = 13.sp) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                onOpenChatWithAuthor.invoke(msgPeerNick, msgPeerPK)
                                            }
                                        )
                                    }

                                    // 👥 Echo Chat
                                    if (!msg.isE2E && !msg.area.equals("NETMAIL", ignoreCase = true) && onOpenGroupChat != null) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.echo_chat_area_format, msg.area), fontSize = 13.sp) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                onOpenGroupChat(msg.area)
                                            }
                                        )
                                    }

                                    // 🔗 Copy voq:// direct link
                                    if (!msg.isE2E && !msg.area.equals("NETMAIL", ignoreCase = true) && msg.id.isNotBlank()) {
                                        DropdownMenuItem(
                                            text = { Text("🔗 ${stringResource(R.string.copy)} voq://", fontSize = 13.sp, color = GoldPrimary) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                org.nostr.golded.util.DeepLinkShareHelper.share(
                                                    context = context,
                                                    kind = "post",
                                                    targetId = msg.id,
                                                    areaOrHint = msg.area,
                                                    asWeb = false,
                                                    openShareSheet = false
                                                )
                                            }
                                        )
                                    }

                                    // 📞 Call
                                    if (msgHasDirectPeer) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.direct_call_with_format, msgPeerNick), fontSize = 13.sp, color = NeonEmerald) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                onStartCallWithAuthor(if (msgPeerPK.isNotBlank()) msgPeerPK else msgPeerNick)
                                            }
                                        )
                                    }

                                    // 💾 Save attachment
                                    if (msg.hasAttachment) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.reader_save_attachment_format, msg.attachmentName ?: "attachment"), fontSize = 13.sp) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                onSaveAttachment?.invoke(msg.id)
                                            }
                                        )
                                    }

                                    // 📌 Pin / 📍 Unpin
                                    if (isAreaModerator && onPinMessage != null && onUnpinMessage != null) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(if (msg.isPinned) R.string.unpin_message_btn else R.string.pin_message_btn), fontSize = 13.sp) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                if (msg.isPinned) {
                                                    onUnpinMessage.invoke(msg.area)
                                                } else {
                                                    onPinMessage.invoke(msg.area, msg.id)
                                                }
                                            }
                                        )
                                    }

                                    // 🚫 Block author / ✓ Unblock author
                                    if (!msg.isOwn && msg.fromPK.isNotBlank() && (onBlockAuthor != null || onUnblockAuthor != null)) {
                                        val isBlocked = blockedUsers.any { it.pubkey.equals(msg.fromPK, ignoreCase = true) }
                                        DropdownMenuItem(
                                            text = {
                                                Text(
                                                    text = stringResource(if (isBlocked) R.string.unblock_author_format else R.string.block_author_format, msg.from),
                                                    fontSize = 13.sp,
                                                    color = if (isBlocked) NeonEmerald else Color(0xFFEF4444)
                                                )
                                            },
                                            onClick = {
                                                cardMenuExpanded = false
                                                if (isBlocked) {
                                                    onUnblockAuthor?.invoke(msg.fromPK)
                                                } else {
                                                    authorToBlock = msg
                                                }
                                            }
                                        )
                                    }

                                    // 🗑 Delete
                                    if (msg.canDelete && onDeleteMessage != null) {
                                        DropdownMenuItem(
                                            text = { Text(stringResource(R.string.delete_message_btn), fontSize = 13.sp, color = Color(0xFFEF4444)) },
                                            onClick = {
                                                cardMenuExpanded = false
                                                messageToDelete = msg
                                            }
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

            // Floating Jump to Unread Pill [ ↓ New / @ Me ]
            val lastVisibleIdx = remember {
                derivedStateOf {
                    listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0
                }
            }
            val unreadBelowCount = remember(displayMessages) {
                derivedStateOf {
                    displayMessages.mapIndexedNotNull { i, m ->
                        if (i > lastVisibleIdx.value && m.isUnread && !m.isOwn) i else null
                    }
                }
            }

            if (unreadBelowCount.value.isNotEmpty()) {
                val hasToMeBelow = displayMessages.slice(unreadBelowCount.value).any { it.isReplyToMe }
                val jumpColor = if (hasToMeBelow) NeonCyan else GoldPrimary
                Box(
                    modifier = Modifier
                        .align(Alignment.BottomEnd)
                        .padding(end = 16.dp, bottom = 12.dp)
                        .clip(RoundedCornerShape(20.dp))
                        .background(SurfaceDark)
                        .border(1.dp, jumpColor, RoundedCornerShape(20.dp))
                        .clickable {
                            val nextTarget = unreadBelowCount.value.first()
                            coroutineScope.launch { listState.animateScrollToItem(nextTarget) }
                        }
                        .padding(horizontal = 12.dp, vertical = 6.dp)
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = if (hasToMeBelow) {
                                stringResource(R.string.jump_unread_to_me, unreadBelowCount.value.size)
                            } else {
                                stringResource(R.string.jump_unread_new, unreadBelowCount.value.size)
                            },
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = jumpColor
                        )
                    }
                }
            }
        }

        // Bottom Fast Reply Input Bar
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .background(SurfaceDark)
                .border(1.dp, SurfaceCardBorder)
                .padding(horizontal = 12.dp, vertical = 8.dp)
        ) {
            // Reply target chip if replying to specific message
            if (replyTargetMsg != null) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(bottom = 6.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .background(SurfaceCard)
                        .border(1.dp, QuoteLevel1.copy(alpha = 0.5f), RoundedCornerShape(8.dp))
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    val targetAuthor = replyTargetMsg?.from ?: stringResource(R.string.author_default)
                    Text(
                        text = stringResource(R.string.reply_target_format, targetAuthor),
                        fontSize = 11.sp,
                        color = QuoteLevel1,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold
                    )
                    IconButton(
                        onClick = { replyTargetMsg = null },
                        modifier = Modifier.size(20.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.Close,
                            contentDescription = stringResource(R.string.cancel_selection_btn),
                            tint = TextMuted,
                            modifier = Modifier.size(14.dp)
                        )
                    }
                }
            }

            // Attachment preview chip if selected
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
                        if (isImg && File(selectedAttachmentPath!!).exists()) {
                            val bitmap = remember(selectedAttachmentPath) {
                                try {
                                    BitmapFactory.decodeFile(selectedAttachmentPath!!)?.asImageBitmap()
                                } catch (_: Exception) {
                                    null
                                }
                            }
                            if (bitmap != null) {
                                Image(
                                    bitmap = bitmap,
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

            // Input row with Paperclip + TextField + Send
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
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

                val replyTargetHint = if (activeMessage.area.equals("NETMAIL", ignoreCase = true)) {
                    activeMessage.from
                } else {
                    activeMessage.area
                }
                OutlinedTextField(
                    value = replyText,
                    onValueChange = { replyText = it },
                    placeholder = {
                        Text(
                            stringResource(R.string.reply_target_placeholder_format, replyTargetHint, activeMessage.from),
                            fontSize = 12.sp,
                            color = TextMuted,
                            maxLines = 1
                        )
                    },
                    modifier = Modifier.weight(1f),
                    shape = RoundedCornerShape(24.dp),
                    colors = OutlinedTextFieldDefaults.colors(
                        focusedBorderColor = GoldPrimary,
                        unfocusedBorderColor = SurfaceCardBorder,
                        focusedContainerColor = SurfaceCard,
                        unfocusedContainerColor = SurfaceCard
                    )
                )

                IconButton(
                    onClick = {
                        if (replyText.isNotBlank() || !selectedAttachmentPath.isNullOrBlank()) {
                            val effectiveTargetId = replyTargetMsg?.id ?: activeMsgId.ifBlank { message.id }
                            onReplySend(replyText.trim(), selectedAttachmentPath, effectiveTargetId)
                            replyText = ""
                            replyTargetMsg = null
                            selectedAttachmentPath = null
                            selectedAttachmentName = null
                        }
                    },
                    modifier = Modifier
                        .size(42.dp)
                        .clip(CircleShape)
                        .background(GoldPrimary)
                ) {
                    Icon(
                        imageVector = Icons.Default.Send,
                        contentDescription = "Send",
                        tint = BackgroundDark
                    )
                }
            }
        }

        // Dialog: Author Profile & Ban Modal (Nick + copyable key + Ban)
        authorToBlock?.let { targetAuthorMsg ->
            val targetPk = targetAuthorMsg.fromPK.ifBlank { targetAuthorMsg.peerPK }
            AuthorBanDialog(
                authorNick = targetAuthorMsg.from,
                authorPubkey = targetPk,
                authorNpub = targetAuthorMsg.fromNpub,
                isAreaModerator = isAreaModerator,
                currentArea = targetAuthorMsg.area,
                isBlocked = targetPk.isNotBlank() && blockedUsers.any { it.pubkey.equals(targetPk, ignoreCase = true) },
                onDismiss = { authorToBlock = null },
                onConfirmBlock = { pk, nick, reason, area, asMod ->
                    onBlockAuthor?.invoke(pk, nick, reason, asMod)
                    authorToBlock = null
                    if (displayMessages.size <= 1) {
                        onBackClick()
                    }
                },
                onUnblock = if (onUnblockAuthor != null) { pk ->
                    onUnblockAuthor(pk)
                    authorToBlock = null
                } else null,
                onOpenChat = if (onOpenChatWithAuthor != null && !targetAuthorMsg.isOwn) {
                    {
                        authorToBlock = null
                        onOpenChatWithAuthor(targetAuthorMsg.from, targetPk)
                    }
                } else null
            )
        }

        // Dialog: Delete Message Confirmation
        messageToDelete?.let { delMsg ->
            AlertDialog(
                onDismissRequest = { messageToDelete = null },
                title = { Text(stringResource(R.string.delete_message_title), color = GoldPrimary) },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        Text(
                            text = stringResource(R.string.delete_msg_prompt_format, delMsg.from),
                            fontSize = 14.sp,
                            color = TextSecondary
                        )
                        Button(
                            onClick = {
                                onDeleteMessage?.invoke(delMsg.id)
                                messageToDelete = null
                                if (displayMessages.size <= 1) {
                                    onBackClick()
                                }
                            },
                            colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard),
                            shape = RoundedCornerShape(8.dp),
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Text(stringResource(R.string.delete_only_this), color = GoldPrimary)
                        }
                        if (onDeleteBranch != null) {
                            Button(
                                onClick = {
                                    onDeleteBranch.invoke(delMsg.id)
                                    messageToDelete = null
                                    onBackClick()
                                },
                                colors = ButtonDefaults.buttonColors(containerColor = GoldSecondary, contentColor = BackgroundDark),
                                shape = RoundedCornerShape(8.dp),
                                modifier = Modifier.fillMaxWidth()
                            ) {
                                Text(stringResource(R.string.delete_thread_all), color = BackgroundDark, fontWeight = FontWeight.Bold)
                            }
                        }
                    }
                },
                confirmButton = {},
                dismissButton = {
                    TextButton(onClick = { messageToDelete = null }) {
                        Text(stringResource(R.string.cancel), color = TextMuted)
                    }
                }
            )
        }

        if (showAttachmentDialog) {
            AttachmentSourceDialog(
                onDismiss = { showAttachmentDialog = false },
                onPickCamera = { triggerCamera() },
                onPickVideo = { triggerVideoCamera() },
                onPickGallery = { galleryPickerLauncher.launch("image/*") },
                onPickFile = { filePickerLauncher.launch("*/*") }
            )
        }
    }
}

/**
 * Formats a message body with Fidonet-style multi-level quotes (> , >> , >>> ).
 * Existing quotes automatically advance to the next level: > becomes >>, >> becomes >>>.
 */
fun formatFidonetQuote(author: String, body: String): String {
    val clean = body.trim()
    if (clean.isEmpty()) return ""
    val lines = clean.split("\n")
    val takenLines = if (lines.size > 25) lines.take(25) + listOf("...") else lines
    val quotedLines = takenLines.map { line ->
        val trimmed = line.trimStart()
        when {
            trimmed.startsWith(">>>") -> ">>>> $line"
            trimmed.startsWith(">>") -> ">>> $line"
            trimmed.startsWith(">") -> ">> $line"
            else -> "> $line"
        }
    }
    val authorPrefix = if (author.isNotBlank()) "> $author:\n" else ""
    return "$authorPrefix${quotedLines.joinToString("\n")}\n\n"
}
