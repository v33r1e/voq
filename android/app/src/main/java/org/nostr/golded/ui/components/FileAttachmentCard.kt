package org.nostr.golded.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Download
import androidx.compose.material.icons.filled.InsertDriveFile
import androidx.compose.material.icons.filled.OpenInNew
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.res.stringResource
import org.nostr.golded.R
import org.nostr.golded.theme.*

import androidx.compose.foundation.clickable
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.FolderOpen

@Composable
fun FileAttachmentCard(
    fileName: String,
    fileSize: String? = null,
    localFilePath: String? = null,
    isDownloading: Boolean = false,
    onOpenClick: (() -> Unit)? = null,
    onSaveClick: (() -> Unit)? = null,
    onOpenExplorer: (() -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    val localFile = androidx.compose.runtime.remember(localFilePath) {
        if (!localFilePath.isNullOrBlank()) {
            val f = java.io.File(localFilePath)
            if (f.exists() && f.length() > 0) f else null
        } else null
    }

    val primaryAction: (() -> Unit)? = when {
        onOpenClick != null && localFile != null -> onOpenClick
        onSaveClick != null -> onSaveClick
        onOpenExplorer != null -> onOpenExplorer
        else -> null
    }

    Box(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(8.dp))
            .background(SurfaceCard)
            .border(1.dp, GoldPrimary.copy(alpha = 0.5f), RoundedCornerShape(8.dp))
            .then(
                if (primaryAction != null) Modifier.clickable { primaryAction() }
                else Modifier
            )
            .padding(10.dp)
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f)
            ) {
                Icon(
                    imageVector = Icons.Default.InsertDriveFile,
                    contentDescription = stringResource(R.string.file_label),
                    tint = GoldPrimary,
                    modifier = Modifier.size(24.dp)
                )
                Spacer(modifier = Modifier.width(10.dp))
                Column {
                    Text(
                        text = fileName,
                        color = TextPrimary,
                        fontSize = 13.sp,
                        fontWeight = FontWeight.Bold,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1
                    )
                    if (!fileSize.isNullOrBlank()) {
                        Text(
                            text = fileSize,
                            color = TextMuted,
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }
            }

            Row(verticalAlignment = Alignment.CenterVertically) {
                // Open in file manager / explorer button
                if (onOpenExplorer != null) {
                    IconButton(
                        onClick = onOpenExplorer,
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.FolderOpen,
                            contentDescription = androidx.compose.ui.res.stringResource(org.nostr.golded.R.string.open_in_file_manager),
                            tint = GoldPrimary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }

                // Open file directly in viewer/associated app
                if (onOpenClick != null && localFile != null) {
                    IconButton(
                        onClick = onOpenClick,
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.OpenInNew,
                            contentDescription = androidx.compose.ui.res.stringResource(org.nostr.golded.R.string.open_in_external_app),
                            tint = NeonEmerald,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }

                // Download / Save to Downloads folder button
                if (isDownloading) {
                    Box(
                        modifier = Modifier.size(32.dp),
                        contentAlignment = Alignment.Center
                    ) {
                        androidx.compose.material3.CircularProgressIndicator(
                            color = GoldPrimary,
                            strokeWidth = 2.dp,
                            modifier = Modifier.size(16.dp)
                        )
                    }
                } else if (onSaveClick != null) {
                    IconButton(
                        onClick = onSaveClick,
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.Download,
                            contentDescription = androidx.compose.ui.res.stringResource(org.nostr.golded.R.string.save_to_downloads_folder),
                            tint = if (localFile != null) TextSecondary else GoldPrimary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }
            }
        }
    }
}
