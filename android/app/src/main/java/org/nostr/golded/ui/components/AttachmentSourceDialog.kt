package org.nostr.golded.ui.components

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CameraAlt
import androidx.compose.material.icons.filled.InsertDriveFile
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material.icons.filled.PhotoLibrary
import androidx.compose.material.icons.filled.Videocam
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*

@Composable
fun AttachmentSourceDialog(
    onDismiss: () -> Unit,
    onPickCamera: () -> Unit,
    onPickVideo: (() -> Unit)? = null,
    onPickGallery: () -> Unit,
    onPickFile: () -> Unit,
    onPickSecretNetwork: (() -> Unit)? = null
) {
    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        title = {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Text("📎", fontSize = 20.sp)
                Text(
                    text = stringResource(R.string.attach_file),
                    color = GoldPrimary,
                    fontSize = 17.sp,
                    fontWeight = FontWeight.Bold
                )
            }
        },
        text = {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = 4.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                AttachmentOptionRow(
                    icon = Icons.Default.CameraAlt,
                    title = stringResource(R.string.attachment_take_photo),
                    subtitle = stringResource(R.string.attachment_take_photo_sub),
                    onClick = {
                        onDismiss()
                        onPickCamera()
                    }
                )

                if (onPickVideo != null) {
                    AttachmentOptionRow(
                        icon = Icons.Default.Videocam,
                        title = stringResource(R.string.attachment_record_video),
                        subtitle = stringResource(R.string.attachment_record_video_sub),
                        onClick = {
                            onDismiss()
                            onPickVideo()
                        }
                    )
                }

                AttachmentOptionRow(
                    icon = Icons.Default.PhotoLibrary,
                    title = stringResource(R.string.attachment_gallery),
                    subtitle = stringResource(R.string.attachment_gallery_sub),
                    onClick = {
                        onDismiss()
                        onPickGallery()
                    }
                )

                AttachmentOptionRow(
                    icon = Icons.Default.InsertDriveFile,
                    title = stringResource(R.string.attachment_file_manager),
                    subtitle = stringResource(R.string.attachment_file_manager_sub),
                    onClick = {
                        onDismiss()
                        onPickFile()
                    }
                )

                if (onPickSecretNetwork != null) {
                    AttachmentOptionRow(
                        icon = Icons.Default.Lock,
                        title = stringResource(R.string.attachment_secret_network),
                        subtitle = stringResource(R.string.attachment_secret_network_sub),
                        onClick = {
                            onDismiss()
                            onPickSecretNetwork()
                        }
                    )
                }
            }
        },
        confirmButton = {},
        dismissButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(R.string.cancel), color = TextMuted, fontSize = 14.sp)
            }
        },
        shape = RoundedCornerShape(12.dp)
    )
}

@Composable
private fun AttachmentOptionRow(
    icon: ImageVector,
    title: String,
    subtitle: String,
    onClick: () -> Unit
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(8.dp))
            .background(SurfaceCard)
            .border(width = 1.dp, color = SurfaceCardBorder, shape = RoundedCornerShape(8.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Box(
            modifier = Modifier
                .size(40.dp)
                .clip(RoundedCornerShape(8.dp))
                .background(GoldPrimary.copy(alpha = 0.15f)),
            contentAlignment = Alignment.Center
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = GoldPrimary,
                modifier = Modifier.size(22.dp)
            )
        }

        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = title,
                color = TextPrimary,
                fontSize = 14.sp,
                fontWeight = FontWeight.SemiBold
            )
            Text(
                text = subtitle,
                color = TextMuted,
                fontSize = 12.sp
            )
        }
    }
}
