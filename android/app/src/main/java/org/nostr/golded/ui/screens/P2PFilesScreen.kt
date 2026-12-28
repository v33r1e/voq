package org.nostr.golded.ui.screens

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*
import org.nostr.golded.viewmodel.ActiveFileTransferState
import org.nostr.golded.viewmodel.DownloadedFileInfo
import org.nostr.golded.viewmodel.FileTransferModel
import java.io.File

@Composable
fun P2PFilesScreen(
    activeFileTransfer: ActiveFileTransferState? = null,
    fileTransfers: List<FileTransferModel> = emptyList(),
    downloadedFiles: List<DownloadedFileInfo> = emptyList(),
    onCancelTransfer: (sessionId: String) -> Unit = {},
    onRetryTransfer: (sessionId: String) -> Unit = {},
    onDeleteTransfer: (sessionId: String) -> Unit = {},
    onAcceptTransfer: (sessionId: String) -> Unit = {},
    onOpenFile: (File) -> Unit = {},
    onShareFile: (File) -> Unit = {},
    onDeleteFile: (File) -> Unit = {},
    onRefreshFiles: () -> Unit = {},
    showHeader: Boolean = true,
    compactPadding: Boolean = false,
    modifier: Modifier = Modifier
) {
    var selectedFilesSubTab by remember { mutableStateOf(0) }
    val inboxTransfers = remember(fileTransfers) {
        fileTransfers.filter {
            it.direction.equals("INBOX", ignoreCase = true) || it.direction.equals("INCOMING", ignoreCase = true)
        }
    }
    val outboxTransfers = remember(fileTransfers) {
        fileTransfers.filter {
            it.direction.equals("OUTBOX", ignoreCase = true) || it.direction.equals("OUTGOING", ignoreCase = true)
        }
    }

    LaunchedEffect(Unit) {
        onRefreshFiles()
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
            .padding(if (compactPadding) 0.dp else 16.dp)
    ) {
        if (showHeader) {
            // Screen Title Header
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Icon(
                        imageVector = Icons.Default.Folder,
                        contentDescription = null,
                        tint = GoldPrimary,
                        modifier = Modifier.size(20.dp)
                    )
                    Spacer(modifier = Modifier.width(8.dp))
                    Text(
                        text = stringResource(R.string.files_manager_title),
                        fontSize = 15.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = GoldPrimary
                    )
                }
                IconButton(
                    onClick = onRefreshFiles,
                    modifier = Modifier.size(32.dp)
                ) {
                    Icon(
                        imageVector = Icons.Default.Refresh,
                        contentDescription = "Refresh",
                        tint = GoldPrimary,
                        modifier = Modifier.size(18.dp)
                    )
                }
            }
            Spacer(modifier = Modifier.height(10.dp))
        }

        // Sub-tabs row: Inbox / Outbox / Disk
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .clip(RoundedCornerShape(8.dp))
                    .background(SurfaceDark)
                    .padding(2.dp)
            ) {
                val subTabs = listOf(
                    stringResource(R.string.p2p_inbox_tab, inboxTransfers.size) to 0,
                    stringResource(R.string.p2p_outbox_tab, outboxTransfers.size) to 1,
                    stringResource(R.string.p2p_disk_tab, downloadedFiles.size) to 2
                )
                subTabs.forEach { (title, idx) ->
                    val isSubSelected = selectedFilesSubTab == idx
                    Button(
                        onClick = { selectedFilesSubTab = idx },
                        colors = ButtonDefaults.buttonColors(
                            containerColor = if (isSubSelected) GoldPrimary.copy(alpha = 0.2f) else Color.Transparent,
                            contentColor = if (isSubSelected) GoldPrimary else TextSecondary
                        ),
                        shape = RoundedCornerShape(6.dp),
                        modifier = Modifier.weight(1f),
                        contentPadding = PaddingValues(horizontal = 2.dp, vertical = 6.dp)
                    ) {
                        Text(
                            text = title,
                            fontFamily = FontFamily.Monospace,
                            fontSize = 10.sp,
                            fontWeight = if (isSubSelected) FontWeight.Bold else FontWeight.Normal,
                            color = if (isSubSelected) GoldPrimary else TextSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
            }

            if (!showHeader) {
                IconButton(
                    onClick = onRefreshFiles,
                    modifier = Modifier
                        .size(36.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .background(SurfaceDark)
                ) {
                    Icon(
                        imageVector = Icons.Default.Refresh,
                        contentDescription = "Refresh",
                        tint = GoldPrimary,
                        modifier = Modifier.size(18.dp)
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(10.dp))

        LazyColumn(
            verticalArrangement = Arrangement.spacedBy(10.dp),
            modifier = Modifier.fillMaxSize()
        ) {
            // Active file transfer live status card (visible in background or on any subtab)
            if (activeFileTransfer != null && activeFileTransfer.isActive) {
                item {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(SurfaceDark)
                            .border(1.dp, GoldPrimary, RoundedCornerShape(12.dp))
                            .padding(14.dp)
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                modifier = Modifier.weight(1f)
                            ) {
                                Icon(
                                    imageVector = Icons.Default.CloudDownload,
                                    contentDescription = "Transfer",
                                    tint = GoldPrimary,
                                    modifier = Modifier.size(20.dp)
                                )
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    text = activeFileTransfer.status.ifBlank { stringResource(R.string.file_transferring) },
                                    fontSize = 13.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                            Text(
                                text = "${activeFileTransfer.progress.toInt()}%",
                                fontSize = 13.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary
                            )
                        }

                        Spacer(modifier = Modifier.height(8.dp))

                        LinearProgressIndicator(
                            progress = { (activeFileTransfer.progress / 100.0).toFloat().coerceIn(0f, 1f) },
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(6.dp)
                                .clip(RoundedCornerShape(3.dp)),
                            color = GoldPrimary,
                            trackColor = SurfaceCard
                        )

                        Spacer(modifier = Modifier.height(8.dp))

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(
                                text = if (activeFileTransfer.speed.isNotBlank()) "Speed: ${activeFileTransfer.speed}" else "P2P / Blossom Relay",
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                color = TextMuted
                            )
                            Button(
                                onClick = { onCancelTransfer(activeFileTransfer.sessionId) },
                                colors = ButtonDefaults.buttonColors(containerColor = HangupRed.copy(alpha = 0.2f)),
                                border = androidx.compose.foundation.BorderStroke(1.dp, HangupRed),
                                shape = RoundedCornerShape(6.dp),
                                contentPadding = PaddingValues(horizontal = 10.dp, vertical = 2.dp),
                                modifier = Modifier.height(28.dp)
                            ) {
                                Text("Cancel", fontSize = 11.sp, color = HangupRed, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                            }
                        }
                    }
                }
            }

            when (selectedFilesSubTab) {
                0 -> {
                    // Inbox Transfers
                    if (inboxTransfers.isEmpty()) {
                        item {
                            EmptyTransfersCard(
                                icon = Icons.Default.Inbox,
                                title = stringResource(R.string.inbox_empty_title),
                                subtitle = stringResource(R.string.inbox_empty_desc)
                            )
                        }
                    } else {
                        itemsIndexed(inboxTransfers, key = { index, tr -> "${tr.id}_$index" }) { _, tr ->
                            FileTransferCard(
                                transfer = tr,
                                onAccept = { onAcceptTransfer(tr.id) },
                                onCancel = { onCancelTransfer(tr.id) },
                                onRetry = { onRetryTransfer(tr.id) },
                                onDelete = { onDeleteTransfer(tr.id) },
                                onOpen = {
                                    val p = tr.savedPath.ifBlank { tr.filePath }
                                    if (p.isNotBlank()) onOpenFile(File(p))
                                },
                                onShare = {
                                    val p = tr.savedPath.ifBlank { tr.filePath }
                                    if (p.isNotBlank()) onShareFile(File(p))
                                }
                            )
                        }
                    }
                }
                1 -> {
                    // Outbox Transfers
                    if (outboxTransfers.isEmpty()) {
                        item {
                            EmptyTransfersCard(
                                icon = Icons.Default.Outbox,
                                title = stringResource(R.string.outbox_empty_title),
                                subtitle = stringResource(R.string.outbox_empty_desc)
                            )
                        }
                    } else {
                        itemsIndexed(outboxTransfers, key = { index, tr -> "${tr.id}_$index" }) { _, tr ->
                            FileTransferCard(
                                transfer = tr,
                                onAccept = {},
                                onCancel = { onCancelTransfer(tr.id) },
                                onRetry = { onRetryTransfer(tr.id) },
                                onDelete = { onDeleteTransfer(tr.id) },
                                onOpen = {
                                    val p = tr.filePath.ifBlank { tr.savedPath }
                                    if (p.isNotBlank()) onOpenFile(File(p))
                                },
                                onShare = {
                                    val p = tr.filePath.ifBlank { tr.savedPath }
                                    if (p.isNotBlank()) onShareFile(File(p))
                                }
                            )
                        }
                    }
                }
                2 -> {
                    // Disk Files
                    if (downloadedFiles.isEmpty()) {
                        item {
                            EmptyTransfersCard(
                                icon = Icons.Default.FolderOpen,
                                title = stringResource(R.string.downloads_empty_title),
                                subtitle = stringResource(R.string.downloads_empty_desc)
                            )
                        }
                    } else {
                        itemsIndexed(downloadedFiles, key = { index, df -> "${df.file.absolutePath}_$index" }) { _, df ->
                            DownloadedFileCard(
                                fileInfo = df,
                                onOpen = { onOpenFile(df.file) },
                                onShare = { onShareFile(df.file) },
                                onDelete = { onDeleteFile(df.file) }
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun DownloadedFileCard(
    fileInfo: DownloadedFileInfo,
    onOpen: () -> Unit,
    onShare: () -> Unit,
    onDelete: () -> Unit
) {
    val fileIcon = when (fileInfo.extension) {
        "jpg", "jpeg", "png", "gif", "webp", "bmp" -> Icons.Default.Image
        "mp3", "wav", "ogg", "flac", "m4a" -> Icons.Default.Audiotrack
        "mp4", "mkv", "avi", "mov", "webm" -> Icons.Default.VideoFile
        "txt", "log", "md", "json", "pdf", "doc", "docx" -> Icons.Default.Description
        "zip", "tar", "gz", "bz2", "7z", "rar" -> Icons.Default.FolderZip
        else -> Icons.Default.InsertDriveFile
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(SurfaceDark)
            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(10.dp))
            .clickable { onOpen() }
            .padding(12.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        Box(
            modifier = Modifier
                .size(38.dp)
                .clip(CircleShape)
                .background(GoldPrimary.copy(alpha = 0.15f)),
            contentAlignment = Alignment.Center
        ) {
            Icon(
                imageVector = fileIcon,
                contentDescription = null,
                tint = GoldPrimary,
                modifier = Modifier.size(20.dp)
            )
        }

        Spacer(modifier = Modifier.width(10.dp))

        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = fileInfo.name,
                fontSize = 13.sp,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Bold,
                color = TextPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            Spacer(modifier = Modifier.height(2.dp))
            Text(
                text = "${fileInfo.sizeFormatted} · ${fileInfo.dateFormatted}",
                fontSize = 11.sp,
                fontFamily = FontFamily.Monospace,
                color = TextMuted
            )
        }

        Spacer(modifier = Modifier.width(6.dp))

        IconButton(
            onClick = onOpen,
            modifier = Modifier.size(32.dp)
        ) {
            Icon(
                imageVector = Icons.Default.OpenInNew,
                contentDescription = "Open",
                tint = GoldPrimary,
                modifier = Modifier.size(18.dp)
            )
        }

        IconButton(
            onClick = onShare,
            modifier = Modifier.size(32.dp)
        ) {
            Icon(
                imageVector = Icons.Default.Share,
                contentDescription = "Share",
                tint = TextSecondary,
                modifier = Modifier.size(18.dp)
            )
        }

        IconButton(
            onClick = onDelete,
            modifier = Modifier.size(32.dp)
        ) {
            Icon(
                imageVector = Icons.Default.DeleteOutline,
                contentDescription = "Delete",
                tint = HangupRed.copy(alpha = 0.8f),
                modifier = Modifier.size(18.dp)
            )
        }
    }
}

@Composable
private fun EmptyTransfersCard(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    title: String,
    subtitle: String
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(SurfaceDark)
            .border(1.dp, SurfaceCardBorder, RoundedCornerShape(12.dp))
            .padding(20.dp),
        horizontalAlignment = Alignment.CenterHorizontally
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = TextMuted,
            modifier = Modifier.size(36.dp)
        )
        Spacer(modifier = Modifier.height(8.dp))
        Text(
            text = title,
            fontSize = 13.sp,
            fontFamily = FontFamily.Monospace,
            fontWeight = FontWeight.Bold,
            color = TextSecondary
        )
        Spacer(modifier = Modifier.height(4.dp))
        Text(
            text = subtitle,
            fontSize = 11.sp,
            fontFamily = FontFamily.Monospace,
            color = TextMuted
        )
    }
}

@Composable
private fun FileTransferCard(
    transfer: FileTransferModel,
    onAccept: () -> Unit,
    onCancel: () -> Unit,
    onRetry: () -> Unit,
    onDelete: () -> Unit,
    onOpen: () -> Unit,
    onShare: () -> Unit
) {
    val isOutbox = transfer.direction.equals("OUTBOX", ignoreCase = true) || transfer.direction.equals("OUTGOING", ignoreCase = true)
    val statusUpper = transfer.status.uppercase()
    val isPending = statusUpper == "PENDING"
    val isTransferring = statusUpper == "TRANSFERRING" || statusUpper == "UPLOADING" || statusUpper == "DOWNLOADING"
    val isCompleted = statusUpper == "COMPLETED"
    val isError = statusUpper == "ERROR" || statusUpper == "FAILED"
    val isOffered = statusUpper == "OFFERED" || statusUpper == "OFFER"

    val (badgeText, badgeColor) = when {
        isCompleted -> stringResource(R.string.transfer_status_completed) to NeonEmerald
        isTransferring -> stringResource(R.string.transfer_status_progress, transfer.percent) to GoldPrimary
        isPending -> stringResource(R.string.transfer_status_queued) to GoldSecondary
        isError -> stringResource(R.string.transfer_status_error) to HangupRed
        isOffered -> stringResource(R.string.transfer_status_offer) to GoldPrimary
        else -> statusUpper to TextMuted
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(SurfaceDark)
            .border(1.dp, if (isTransferring) GoldPrimary else SurfaceCardBorder, RoundedCornerShape(10.dp))
            .padding(12.dp)
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Box(
                modifier = Modifier
                    .size(36.dp)
                    .clip(CircleShape)
                    .background(if (isOutbox) GoldPrimary.copy(alpha = 0.15f) else NeonEmerald.copy(alpha = 0.15f)),
                contentAlignment = Alignment.Center
            ) {
                Icon(
                    imageVector = if (isOutbox) Icons.Default.CloudUpload else Icons.Default.CloudDownload,
                    contentDescription = null,
                    tint = if (isOutbox) GoldPrimary else NeonEmerald,
                    modifier = Modifier.size(18.dp)
                )
            }

            Spacer(modifier = Modifier.width(10.dp))

            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = transfer.fileName.ifBlank { stringResource(R.string.p2p_file_unnamed) },
                    fontSize = 13.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    color = TextPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
                Spacer(modifier = Modifier.height(2.dp))
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        text = formatTransferSize(transfer.fileSize),
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextMuted
                    )
                    if (transfer.peerNick.isNotBlank()) {
                        Text(
                            text = " · ${if (isOutbox) "To: " else "From: "}${transfer.peerNick}",
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = TextSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.width(6.dp))

            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(4.dp))
                    .background(badgeColor.copy(alpha = 0.15f))
                    .border(1.dp, badgeColor.copy(alpha = 0.4f), RoundedCornerShape(4.dp))
                    .padding(horizontal = 6.dp, vertical = 2.dp)
            ) {
                Text(
                    text = badgeText,
                    fontSize = 9.sp,
                    fontWeight = FontWeight.Bold,
                    fontFamily = FontFamily.Monospace,
                    color = badgeColor
                )
            }
        }

        if (isTransferring) {
            Spacer(modifier = Modifier.height(8.dp))
            LinearProgressIndicator(
                progress = { (transfer.percent / 100.0).toFloat().coerceIn(0f, 1f) },
                modifier = Modifier
                    .fillMaxWidth()
                    .height(4.dp)
                    .clip(RoundedCornerShape(2.dp)),
                color = GoldPrimary,
                trackColor = SurfaceCard
            )
            Spacer(modifier = Modifier.height(4.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Text(
                    text = "${formatTransferSize(transfer.bytesDone)} / ${formatTransferSize(transfer.fileSize)}",
                    fontSize = 10.sp,
                    fontFamily = FontFamily.Monospace,
                    color = TextMuted
                )
                if (transfer.speed > 0) {
                    Text(
                        text = "${formatTransferSize(transfer.speed)}/s",
                        fontSize = 10.sp,
                        fontFamily = FontFamily.Monospace,
                        color = GoldPrimary
                    )
                }
            }
        }

        if (org.nostr.golded.viewmodel.OutboxRetryPolicy.shouldDisplayErrorMessage(transfer.status, transfer.errorMsg)) {
            Spacer(modifier = Modifier.height(6.dp))
            Text(
                text = stringResource(R.string.p2p_error_format, transfer.errorMsg),
                fontSize = 10.sp,
                fontFamily = FontFamily.Monospace,
                color = HangupRed
            )
        }

        Spacer(modifier = Modifier.height(8.dp))

        val canRetryCancelled = isOutbox && org.nostr.golded.viewmodel.OutboxRetryPolicy.canRetryOutgoingTransfer(
            transfer.status,
            transfer.filePath,
            transfer.filePath.isNotBlank() && File(transfer.filePath).exists()
        )

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.End,
            verticalAlignment = Alignment.CenterVertically
        ) {
            if (isOffered) {
                Button(
                    onClick = onAccept,
                    colors = ButtonDefaults.buttonColors(containerColor = NeonEmerald.copy(alpha = 0.2f)),
                    border = androidx.compose.foundation.BorderStroke(1.dp, NeonEmerald),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    modifier = Modifier.height(28.dp)
                ) {
                    Text(stringResource(R.string.accept), fontSize = 11.sp, color = NeonEmerald, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                }
                Spacer(modifier = Modifier.width(6.dp))
                Button(
                    onClick = onCancel,
                    colors = ButtonDefaults.buttonColors(containerColor = HangupRed.copy(alpha = 0.2f)),
                    border = androidx.compose.foundation.BorderStroke(1.dp, HangupRed),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    modifier = Modifier.height(28.dp)
                ) {
                    Text(stringResource(R.string.decline), fontSize = 11.sp, color = HangupRed, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                }
            } else if (isPending || isError || canRetryCancelled) {
                Button(
                    onClick = onRetry,
                    colors = ButtonDefaults.buttonColors(containerColor = SurfaceCard),
                    border = androidx.compose.foundation.BorderStroke(1.dp, GoldPrimary),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    modifier = Modifier.height(28.dp)
                ) {
                    Icon(imageVector = Icons.Default.Refresh, contentDescription = null, tint = GoldPrimary, modifier = Modifier.size(14.dp))
                    Spacer(modifier = Modifier.width(4.dp))
                    Text(stringResource(R.string.retry), fontSize = 11.sp, color = GoldPrimary, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                }
                Spacer(modifier = Modifier.width(6.dp))
                Button(
                    onClick = onDelete,
                    colors = ButtonDefaults.buttonColors(containerColor = HangupRed.copy(alpha = 0.15f)),
                    border = androidx.compose.foundation.BorderStroke(1.dp, HangupRed.copy(alpha = 0.5f)),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    modifier = Modifier.height(28.dp)
                ) {
                    Text(stringResource(R.string.delete), fontSize = 11.sp, color = HangupRed, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                }
            } else if (isTransferring) {
                Button(
                    onClick = onCancel,
                    colors = ButtonDefaults.buttonColors(containerColor = HangupRed.copy(alpha = 0.2f)),
                    border = androidx.compose.foundation.BorderStroke(1.dp, HangupRed),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    modifier = Modifier.height(28.dp)
                ) {
                    Text("Cancel", fontSize = 11.sp, color = HangupRed, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                }
            } else if (isCompleted) {
                val targetPath = transfer.savedPath.ifBlank { transfer.filePath }
                if (targetPath.isNotBlank() && File(targetPath).exists()) {
                    IconButton(onClick = onOpen, modifier = Modifier.size(28.dp)) {
                        Icon(imageVector = Icons.Default.OpenInNew, contentDescription = "Open", tint = GoldPrimary, modifier = Modifier.size(16.dp))
                    }
                    IconButton(onClick = onShare, modifier = Modifier.size(28.dp)) {
                        Icon(imageVector = Icons.Default.Share, contentDescription = "Share", tint = TextSecondary, modifier = Modifier.size(16.dp))
                    }
                }
                IconButton(onClick = onDelete, modifier = Modifier.size(28.dp)) {
                    Icon(imageVector = Icons.Default.DeleteOutline, contentDescription = "Delete", tint = HangupRed.copy(alpha = 0.8f), modifier = Modifier.size(16.dp))
                }
            } else {
                IconButton(onClick = onDelete, modifier = Modifier.size(28.dp)) {
                    Icon(imageVector = Icons.Default.DeleteOutline, contentDescription = "Delete", tint = TextMuted, modifier = Modifier.size(16.dp))
                }
            }
        }
    }
}

private fun formatTransferSize(bytes: Long): String {
    if (bytes <= 0) return "0 B"
    val units = arrayOf("B", "KB", "MB", "GB")
    var size = bytes.toDouble()
    var unitIdx = 0
    while (size >= 1024 && unitIdx < units.size - 1) {
        size /= 1024
        unitIdx++
    }
    return String.format(java.util.Locale.US, "%.1f %s", size, units[unitIdx])
}
