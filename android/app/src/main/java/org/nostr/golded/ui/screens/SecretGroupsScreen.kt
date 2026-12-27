package org.nostr.golded.ui.screens

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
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
import org.nostr.golded.viewmodel.*
import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import org.nostr.golded.ui.components.ImageAttachmentView
import org.nostr.golded.ui.components.LinkifyText
import org.nostr.golded.util.ImageUtils
import org.nostr.golded.util.QrCodeUtils
import java.io.File
import java.io.FileOutputStream
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

data class GroupInviteCandidate(
    val nick: String,
    val pubkey: String,
    val npub: String = "",
    val status: String = "OFFLINE",
    val label: String = "",
    val hasChat: Boolean = false,
    val lastMessage: String = "",
    val lastMessageTime: String = "",
    val lastMessageTS: Long = 0L,
    val isExplicitContact: Boolean = false
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SecretGroupsScreen(
    groups: List<SecretGroupModel>,
    selectedGroupId: String?,
    messages: List<SecretGroupMessageModel>,
    voiceState: SecretGroupVoiceState,
    contacts: List<ContactModel>,
    searchQuery: String = "",
    chatDialogs: List<ChatDialogModel> = emptyList(),
    discoveredUsers: List<DiscoveredUserModel> = emptyList(),
    myPubkey: String = "",
    myNpub: String = "",
    onRefreshInviteContacts: () -> Unit = {},
    onSelectGroup: (String) -> Unit,
    onBackFromGroup: () -> Unit,
    onCreateGroup: (String) -> Unit,
    onInviteContact: (groupId: String, contactPk: String) -> Unit,
    onLeaveGroup: (String) -> Unit,
    onForceLeaveGroup: (String) -> Unit = onLeaveGroup,
    onUpgradeGroupToV2: (String) -> Unit = {},
    onEnableGroupEnvSig: (String) -> Unit = {},
    onPromoteAdmin: (groupId: String, memberPk: String) -> Unit = { _, _ -> },
    onDemoteAdmin: (groupId: String, memberPk: String) -> Unit = { _, _ -> },
    onRemoveMember: (groupId: String, memberPk: String) -> Unit = { _, _ -> },
    onSendMessage: (groupId: String, text: String) -> Unit,
    onSendMessageWithReply: ((groupId: String, text: String, replyTo: ReplyQuoteModel) -> Unit)? = null,
    onPrepareOutboundImage: ((srcPath: String) -> String?)? = null,
    onSendFile: (groupId: String, filePath: String) -> Unit,
    onDownloadFile: (groupId: String, streamId: String) -> Unit,
    onJoinVoice: (groupId: String, forceCodec2: Boolean) -> Unit,
    onToggleForcedCodec: () -> Unit = {},
    onCycleScrambler: () -> Unit = {},
    onLeaveVoice: () -> Unit,
    onToggleVoiceMute: () -> Unit,
    onToggleVoiceSpeakerphone: () -> Unit = {},
    onSetVoicePTT: (Boolean) -> Unit,
    onOpenFile: (File) -> Unit = {},
    onUrlClick: ((String) -> Unit)? = null,
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    onSendBurnImage: ((groupId: String, imagePath: String, ttlSeconds: Int, caption: String) -> Unit)? = null,
    onUnblurBurnImage: (suspend (groupId: String, msgId: String) -> ByteArray?)? = null,
    onBurnImageNow: ((groupId: String, msgId: String, burnId: String) -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    val context = LocalContext.current
    var showCreateDialog by remember { mutableStateOf(false) }
    var showInviteDialogForGroupId by remember { mutableStateOf<String?>(null) }
    var showLeaveConfirmGroupId by remember { mutableStateOf<String?>(null) }
    var showUpgradeConfirmGroupId by remember { mutableStateOf<String?>(null) }
    var showEnableEnvSigConfirmGroupId by remember { mutableStateOf<String?>(null) }
    var showMembersGroupId by remember { mutableStateOf<String?>(null) }

    val activeGroup = groups.firstOrNull { it.id == selectedGroupId }

    val filteredGroups = remember(groups, searchQuery) {
        if (searchQuery.isBlank()) {
            groups
        } else {
            val q = searchQuery.trim()
            groups.filter { grp ->
                grp.title.contains(q, ignoreCase = true) ||
                grp.id.contains(q, ignoreCase = true) ||
                grp.members.any { it.nick.contains(q, ignoreCase = true) || (it.canOpenChat && it.pubkey.contains(q, ignoreCase = true)) }
            }
        }
    }

    val filteredMessages = remember(messages, searchQuery) {
        if (searchQuery.isBlank()) {
            messages
        } else {
            val q = searchQuery.trim()
            messages.filter { msg ->
                msg.text.contains(q, ignoreCase = true) ||
                msg.senderNick.contains(q, ignoreCase = true) ||
                (msg.attachment?.fileName?.contains(q, ignoreCase = true) == true)
            }
        }
    }

    if (selectedGroupId != null && activeGroup != null) {
        // --- 1. Detail Chat View for Selected Group ---
        SecretGroupChatView(
            group = activeGroup,
            myPubkey = myPubkey,
            messages = filteredMessages,
            voiceState = voiceState,
            contacts = contacts,
            onBack = onBackFromGroup,
            onInvite = { showInviteDialogForGroupId = activeGroup.id },
            onLeave = { showLeaveConfirmGroupId = activeGroup.id },
            onOpenMembers = { showMembersGroupId = activeGroup.id },
            onRequestUpgradeV2 = { showUpgradeConfirmGroupId = activeGroup.id },
            onRequestEnableEnvSig = { showEnableEnvSigConfirmGroupId = activeGroup.id },
            onSendMessage = { text -> onSendMessage(activeGroup.id, text) },
            onSendMessageWithReply = if (onSendMessageWithReply != null) { { text, r -> onSendMessageWithReply(activeGroup.id, text, r) } } else null,
            onPrepareOutboundImage = onPrepareOutboundImage,
            onSendFile = { path -> onSendFile(activeGroup.id, path) },
            onDownloadFile = { streamId -> onDownloadFile(activeGroup.id, streamId) },
            onJoinVoice = { forceCodec2 -> onJoinVoice(activeGroup.id, forceCodec2) },
            onToggleForcedCodec = onToggleForcedCodec,
            onCycleScrambler = onCycleScrambler,
            onLeaveVoice = onLeaveVoice,
            onToggleVoiceMute = onToggleVoiceMute,
            onToggleVoiceSpeakerphone = onToggleVoiceSpeakerphone,
            onSetVoicePTT = onSetVoicePTT,
            onOpenFile = onOpenFile,
            onUrlClick = onUrlClick,
            onOpenChatWithAuthor = onOpenChatWithAuthor,
            onSendBurnImage = if (onSendBurnImage != null) { { path, ttl, cap -> onSendBurnImage(activeGroup.id, path, ttl, cap) } } else null,
            onUnblurBurnImage = if (onUnblurBurnImage != null) { { msgId -> onUnblurBurnImage(activeGroup.id, msgId) } } else null,
            onBurnImageNow = if (onBurnImageNow != null) { { msgId, burnId -> onBurnImageNow(activeGroup.id, msgId, burnId) } } else null,
            modifier = modifier
        )
    } else {
        // --- 2. Groups List View ---
        Scaffold(
            modifier = modifier.fillMaxSize(),
            containerColor = BackgroundDark,
            topBar = {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(SurfaceDark)
                        .border(1.dp, SurfaceCardBorder)
                        .padding(horizontal = 16.dp, vertical = 12.dp)
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Column {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("🔒 ", fontSize = 16.sp)
                                Text(
                                    text = stringResource(R.string.secret_groups_title),
                                    fontSize = 17.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace,
                                    color = GoldPrimary
                                )
                            }
                            Spacer(modifier = Modifier.height(2.dp))
                            Text(
                                text = stringResource(R.string.secret_groups_subtitle),
                                fontSize = 10.sp,
                                fontFamily = FontFamily.Monospace,
                                color = TextMuted
                            )
                        }

                        IconButton(
                            onClick = { showCreateDialog = true },
                            modifier = Modifier
                                .size(36.dp)
                                .clip(CircleShape)
                                .background(GoldPrimary.copy(alpha = 0.15f))
                                .border(1.dp, GoldPrimary, CircleShape)
                        ) {
                            Icon(
                                imageVector = Icons.Default.Add,
                                contentDescription = stringResource(R.string.secret_group_create_title),
                                tint = GoldPrimary,
                                modifier = Modifier.size(20.dp)
                            )
                        }
                    }
                }
            }
        ) { paddingValues ->
            if (groups.isEmpty()) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(paddingValues),
                    contentAlignment = Alignment.Center
                ) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                        modifier = Modifier.padding(24.dp)
                    ) {
                        Text("🛡️", fontSize = 48.sp)
                        Text(
                            text = stringResource(R.string.no_secret_groups_title),
                            color = TextPrimary,
                            fontWeight = FontWeight.Bold,
                            fontSize = 15.sp,
                            fontFamily = FontFamily.Monospace
                        )
                        Text(
                            text = stringResource(R.string.secret_group_empty_hint),
                            color = TextMuted,
                            fontSize = 12.sp,
                            fontFamily = FontFamily.Monospace,
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center
                        )
                        Spacer(modifier = Modifier.height(8.dp))
                        Button(
                            onClick = { showCreateDialog = true },
                            colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary),
                            shape = RoundedCornerShape(8.dp)
                        ) {
                            Text(stringResource(R.string.create_group), color = BackgroundDark, fontWeight = FontWeight.Bold)
                        }
                    }
                }
            } else if (filteredGroups.isEmpty()) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(paddingValues),
                    contentAlignment = Alignment.Center
                ) {
                    Text(
                        text = stringResource(R.string.search_not_found, searchQuery),
                        color = TextMuted,
                        fontSize = 12.sp,
                        fontFamily = FontFamily.Monospace
                    )
                }
            } else {
                LazyColumn(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(paddingValues)
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    items(filteredGroups, key = { it.id }) { grp ->
                        SecretGroupCard(
                            group = grp,
                            isVoiceActive = voiceState.isConnected && voiceState.groupId == grp.id,
                            onClick = { onSelectGroup(grp.id) },
                            onInvite = { showInviteDialogForGroupId = grp.id },
                            onLeave = { showLeaveConfirmGroupId = grp.id }
                        )
                    }
                }
            }
        }
    }

    // --- Dialog: Create Group ---
    if (showCreateDialog) {
        var groupTitle by remember { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { showCreateDialog = false },
            title = {
                Text(
                    text = stringResource(R.string.create_secret_group_title),
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    fontSize = 15.sp,
                    color = GoldPrimary
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        text = stringResource(R.string.secret_group_keygen_hint),
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextMuted
                    )
                    OutlinedTextField(
                        value = groupTitle,
                        onValueChange = { groupTitle = it },
                        label = { Text(stringResource(R.string.group_title_label)) },
                        placeholder = { Text(stringResource(R.string.secret_group_default_title)) },
                        singleLine = true,
                        colors = OutlinedTextFieldDefaults.colors(
                            focusedBorderColor = GoldPrimary,
                            unfocusedBorderColor = SurfaceCardBorder,
                            focusedTextColor = TextPrimary,
                            unfocusedTextColor = TextPrimary
                        ),
                        modifier = Modifier.fillMaxWidth()
                    )
                }
            },
            confirmButton = {
                val fallbackTitle = stringResource(R.string.secret_group_type_label)
                Button(
                    onClick = {
                        val t = groupTitle.trim().ifBlank { fallbackTitle }
                        onCreateGroup(t)
                        showCreateDialog = false
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary)
                ) {
                    Text(stringResource(R.string.create_group), color = BackgroundDark, fontWeight = FontWeight.Bold)
                }
            },
            dismissButton = {
                TextButton(onClick = { showCreateDialog = false }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            },
            containerColor = SurfaceDark,
            tonalElevation = 8.dp
        )
    }

    // --- Dialog: Invite Contact ---
    if (showInviteDialogForGroupId != null) {
        val targetGid = showInviteDialogForGroupId!!
        LaunchedEffect(targetGid) {
            onRefreshInviteContacts()
        }

        var inviteSearchQuery by remember(targetGid) { mutableStateOf("") }
        val query = inviteSearchQuery.trim()
        val isDirectKey = (query.startsWith("npub1", ignoreCase = true) && query.length >= 20) ||
                (query.length == 64 && query.all { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' })

        val emptyHint = stringResource(R.string.secret_group_start_dialog)
        val defaultBbsLabel = stringResource(R.string.bbs_network_label)
        val allCandidates = remember(contacts, chatDialogs, discoveredUsers, myPubkey, myNpub, emptyHint, defaultBbsLabel) {
            val items = mutableListOf<GroupInviteCandidate>()
            val seenPubkeys = mutableSetOf<String>()
            val seenNicks = mutableSetOf<String>()

            val myCleanPK = myPubkey.trim().lowercase()
            val myCleanNpub = myNpub.trim().lowercase()
            if (myCleanPK.isNotEmpty()) seenPubkeys.add(myCleanPK)
            if (myCleanNpub.isNotEmpty()) seenPubkeys.add(myCleanNpub)

            fun findDialog(pk: String, nick: String): ChatDialogModel? {
                val lowerPK = pk.trim().lowercase()
                val lowerNick = nick.trim().lowercase()
                return chatDialogs.firstOrNull { d ->
                    val dPK = d.peerPK.trim().lowercase()
                    val dNick = d.peerNick.trim().lowercase()
                    if (lowerPK.isNotEmpty() && dPK.isNotEmpty()) {
                        lowerPK == dPK || lowerPK.startsWith(dPK) || dPK.startsWith(lowerPK)
                    } else {
                        lowerNick.isNotEmpty() && dNick.isNotEmpty() && lowerNick == dNick
                    }
                }
            }

            // 1. Process explicit contacts from address book
            for (c in contacts) {
                val lowerPK = c.pubkey.trim().lowercase()
                val lowerNpub = c.npub.trim().lowercase()
                val lowerNick = c.nick.trim().lowercase()

                if ((lowerPK.isNotEmpty() && lowerPK == myCleanPK) || (lowerNpub.isNotEmpty() && lowerNpub == myCleanNpub)) {
                    continue
                }

                val dialog = findDialog(c.pubkey, c.nick)
                val hasMsg = dialog != null && dialog.lastMessage.isNotBlank() && dialog.lastMessage != emptyHint
                val lastTS = if (hasMsg) dialog!!.ts else 0L
                val lastMsg = if (hasMsg) dialog!!.lastMessage else ""
                val lastTime = if (hasMsg) dialog!!.lastMessageTime else ""

                val effectiveStatus = when {
                    dialog != null && dialog.status == "ONLINE" -> "ONLINE"
                    c.status == "ONLINE" -> "ONLINE"
                    dialog != null && dialog.status == "AWAY" -> "AWAY"
                    c.status == "AWAY" -> "AWAY"
                    else -> "OFFLINE"
                }

                items.add(
                    GroupInviteCandidate(
                        nick = c.nick.ifBlank { c.pubkey.take(8) },
                        pubkey = c.pubkey,
                        npub = c.npub,
                        status = effectiveStatus,
                        label = c.label,
                        hasChat = hasMsg || lastTS > 0L,
                        lastMessage = lastMsg,
                        lastMessageTime = lastTime,
                        lastMessageTS = lastTS,
                        isExplicitContact = true
                    )
                )

                if (lowerPK.isNotEmpty()) seenPubkeys.add(lowerPK)
                if (lowerNpub.isNotEmpty()) seenPubkeys.add(lowerNpub)
                if (lowerNick.isNotEmpty()) seenNicks.add(lowerNick)
            }

            // 2. Process chat dialog peers who might not be in contacts yet
            for (d in chatDialogs) {
                val lowerPK = d.peerPK.trim().lowercase()
                val lowerNick = d.peerNick.trim().lowercase()

                if (lowerPK.isNotEmpty() && lowerPK == myCleanPK) continue

                val matched = if (lowerPK.isNotEmpty()) {
                    seenPubkeys.any { it == lowerPK || it.startsWith(lowerPK) || lowerPK.startsWith(it) }
                } else {
                    lowerNick.isNotEmpty() && seenNicks.contains(lowerNick)
                }

                if (!matched && (d.peerPK.isNotBlank() || d.peerNick.isNotBlank())) {
                    val hasMsg = d.lastMessage.isNotBlank() && d.lastMessage != emptyHint
                    items.add(
                        GroupInviteCandidate(
                            nick = d.peerNick.ifBlank { d.peerPK.take(8) },
                            pubkey = d.peerPK,
                            npub = d.peerPK,
                            status = d.status,
                            label = "",
                            hasChat = hasMsg || d.ts > 0L,
                            lastMessage = if (hasMsg) d.lastMessage else "",
                            lastMessageTime = if (hasMsg) d.lastMessageTime else "",
                            lastMessageTS = d.ts,
                            isExplicitContact = hasMsg
                        )
                    )
                    if (lowerPK.isNotEmpty()) seenPubkeys.add(lowerPK)
                    if (lowerNick.isNotEmpty()) seenNicks.add(lowerNick)
                }
            }

            // 3. Process discovered BBS users & local profiles
            for (u in discoveredUsers) {
                val lowerPK = u.pubkey.trim().lowercase()
                val lowerNpub = u.npub.trim().lowercase()
                val lowerNick = u.nickname.trim().lowercase()

                if ((lowerPK.isNotEmpty() && lowerPK == myCleanPK) || (lowerNpub.isNotEmpty() && lowerNpub == myCleanNpub)) {
                    continue
                }

                val matched = if (lowerPK.isNotEmpty()) {
                    seenPubkeys.contains(lowerPK)
                } else if (lowerNpub.isNotEmpty()) {
                    seenPubkeys.contains(lowerNpub)
                } else {
                    lowerNick.isNotEmpty() && seenNicks.contains(lowerNick)
                }

                if (!matched && (u.pubkey.isNotBlank() || u.nickname.isNotBlank())) {
                    val dialog = findDialog(u.pubkey, u.nickname)
                    val hasMsg = dialog != null && dialog.lastMessage.isNotBlank() && dialog.lastMessage != emptyHint
                    val lastTS = if (hasMsg) dialog!!.ts else 0L
                    val lastMsg = if (hasMsg) dialog!!.lastMessage else ""
                    val lastTime = if (hasMsg) dialog!!.lastMessageTime else ""

                    items.add(
                        GroupInviteCandidate(
                            nick = u.nickname,
                            pubkey = u.pubkey,
                            npub = u.npub,
                            status = dialog?.status ?: "OFFLINE",
                            label = u.source.ifBlank { defaultBbsLabel },
                            hasChat = hasMsg || lastTS > 0L,
                            lastMessage = lastMsg,
                            lastMessageTime = lastTime,
                            lastMessageTS = lastTS,
                            isExplicitContact = false
                        )
                    )
                    if (lowerPK.isNotEmpty()) seenPubkeys.add(lowerPK)
                    if (lowerNpub.isNotEmpty()) seenNicks.add(lowerNpub)
                    if (lowerNick.isNotEmpty()) seenNicks.add(lowerNick)
                }
            }

            // 4. Sort:
            //    Priority 1: Users with active correspondence (hasChat = true) FIRST, sorted by lastMessageTS descending
            //    Priority 2: Users without correspondence:
            //                - ONLINE first, then AWAY, then OFFLINE
            //                - Explicit contacts before discovered
            //                - Alphabetical by nickname
            items.sortWith(
                Comparator { a, b ->
                    if (a.hasChat != b.hasChat) {
                        return@Comparator if (a.hasChat) -1 else 1
                    }
                    if (a.hasChat && b.hasChat) {
                        if (a.lastMessageTS != b.lastMessageTS) {
                            return@Comparator b.lastMessageTS.compareTo(a.lastMessageTS)
                        }
                    }

                    val rankA = when (a.status.uppercase()) {
                        "ONLINE" -> 0
                        "AWAY" -> 1
                        else -> 2
                    }
                    val rankB = when (b.status.uppercase()) {
                        "ONLINE" -> 0
                        "AWAY" -> 1
                        else -> 2
                    }
                    if (rankA != rankB) {
                        return@Comparator rankA.compareTo(rankB)
                    }

                    if (a.isExplicitContact != b.isExplicitContact) {
                        return@Comparator if (a.isExplicitContact) -1 else 1
                    }

                    a.nick.compareTo(b.nick, ignoreCase = true)
                }
            )

            items
        }

        val filteredCandidates = remember(allCandidates, query) {
            if (query.isEmpty()) {
                allCandidates
            } else {
                allCandidates.filter { c ->
                    c.nick.contains(query, ignoreCase = true) ||
                    c.npub.contains(query, ignoreCase = true) ||
                    c.pubkey.contains(query, ignoreCase = true) ||
                    c.label.contains(query, ignoreCase = true) ||
                    (c.lastMessage.isNotBlank() && c.lastMessage.contains(query, ignoreCase = true))
                }
            }
        }

        AlertDialog(
            onDismissRequest = { showInviteDialogForGroupId = null },
            title = {
                Text(
                    text = stringResource(R.string.group_invite_title),
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    fontSize = 15.sp,
                    color = GoldPrimary
                )
            },
            text = {
                Column(
                    modifier = Modifier.fillMaxWidth(),
                    verticalArrangement = Arrangement.spacedBy(10.dp)
                ) {
                    Text(
                        text = stringResource(R.string.secret_group_invite_hint),
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextMuted
                    )

                    OutlinedTextField(
                        value = inviteSearchQuery,
                        onValueChange = { inviteSearchQuery = it },
                        modifier = Modifier.fillMaxWidth(),
                        placeholder = {
                            Text(
                                stringResource(R.string.secret_group_search_users),
                                color = TextMuted,
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace
                            )
                        },
                        leadingIcon = {
                            Icon(
                                imageVector = Icons.Default.Search,
                                contentDescription = stringResource(R.string.search),
                                tint = GoldPrimary,
                                modifier = Modifier.size(18.dp)
                            )
                        },
                        trailingIcon = {
                            if (inviteSearchQuery.isNotEmpty()) {
                                IconButton(
                                    onClick = { inviteSearchQuery = "" },
                                    modifier = Modifier.size(24.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.Clear,
                                        contentDescription = stringResource(R.string.clear),
                                        tint = TextMuted,
                                        modifier = Modifier.size(16.dp)
                                    )
                                }
                            }
                        },
                        singleLine = true,
                        textStyle = androidx.compose.ui.text.TextStyle(
                            color = TextPrimary,
                            fontSize = 13.sp,
                            fontFamily = FontFamily.Monospace
                        ),
                        colors = OutlinedTextFieldDefaults.colors(
                            focusedBorderColor = GoldPrimary,
                            unfocusedBorderColor = SurfaceCardBorder,
                            focusedContainerColor = BackgroundDark,
                            unfocusedContainerColor = BackgroundDark,
                            cursorColor = GoldPrimary
                        ),
                        shape = RoundedCornerShape(8.dp)
                    )

                    if (isDirectKey) {
                        Card(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable {
                                    onInviteContact(targetGid, query)
                                    showInviteDialogForGroupId = null
                                },
                            shape = RoundedCornerShape(8.dp),
                            colors = CardDefaults.cardColors(containerColor = GoldPrimary.copy(alpha = 0.12f)),
                            border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.5f))
                        ) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Icon(
                                    imageVector = Icons.Default.PersonAdd,
                                    contentDescription = null,
                                    tint = GoldPrimary,
                                    modifier = Modifier.size(20.dp)
                                )
                                Spacer(modifier = Modifier.width(10.dp))
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = stringResource(R.string.secret_group_invite_by_key),
                                        color = GoldPrimary,
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 12.sp,
                                        fontFamily = FontFamily.Monospace
                                    )
                                    Text(
                                        text = if (query.length > 24) query.take(12) + "..." + query.takeLast(8) else query,
                                        color = TextMuted,
                                        fontSize = 10.sp,
                                        fontFamily = FontFamily.Monospace,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis
                                    )
                                }
                                Text(
                                    text = "E2E",
                                    color = GoldPrimary,
                                    fontSize = 10.sp,
                                    fontFamily = FontFamily.Monospace,
                                    modifier = Modifier
                                        .background(GoldPrimary.copy(alpha = 0.15f), RoundedCornerShape(4.dp))
                                        .padding(horizontal = 6.dp, vertical = 2.dp)
                                )
                            }
                        }
                    }

                    if (allCandidates.isEmpty()) {
                        Text(
                            text = stringResource(R.string.secret_group_no_contacts),
                            fontSize = 12.sp,
                            color = HangupRed
                        )
                    } else if (filteredCandidates.isEmpty() && !isDirectKey) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 16.dp),
                            contentAlignment = Alignment.Center
                        ) {
                            Text(
                                text = stringResource(R.string.secret_group_no_users_match),
                                color = TextMuted,
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                    } else {
                        LazyColumn(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(max = 280.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            items(filteredCandidates, key = { "${it.pubkey}_${it.nick}" }) { c ->
                                val statusColor = when (c.status) {
                                    "ONLINE" -> NeonEmerald
                                    "AWAY" -> GoldSecondary
                                    else -> TextMuted
                                }
                                val formattedNpub = if (c.npub.isNotBlank()) {
                                    if (c.npub.length > 20) c.npub.take(10) + "..." + c.npub.takeLast(6) else c.npub
                                } else {
                                    c.pubkey.take(10) + "..." + c.pubkey.takeLast(6)
                                }

                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(SurfaceDark)
                                        .border(
                                            1.dp,
                                            if (c.hasChat) GoldPrimary.copy(alpha = 0.35f) else SurfaceCardBorder,
                                            RoundedCornerShape(8.dp)
                                        )
                                        .clickable {
                                            onInviteContact(targetGid, if (c.npub.isNotBlank() && c.npub.startsWith("npub1")) c.npub else c.pubkey)
                                            showInviteDialogForGroupId = null
                                        }
                                        .padding(horizontal = 10.dp, vertical = 8.dp),
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(34.dp)
                                            .clip(CircleShape)
                                            .background(SurfaceCard)
                                            .border(
                                                1.dp,
                                                when {
                                                    c.status == "ONLINE" -> NeonEmerald
                                                    c.status == "AWAY" -> GoldSecondary
                                                    c.hasChat -> GoldPrimary.copy(alpha = 0.6f)
                                                    else -> SurfaceCardBorder
                                                },
                                                CircleShape
                                            ),
                                        contentAlignment = Alignment.Center
                                    ) {
                                        Text(
                                            text = c.nick.take(2).uppercase().ifBlank { "??" },
                                            color = when {
                                                c.status == "ONLINE" -> NeonEmerald
                                                c.status == "AWAY" -> GoldSecondary
                                                c.hasChat -> GoldPrimary
                                                else -> TextSecondary
                                            },
                                            fontWeight = FontWeight.Bold,
                                            fontSize = 11.sp,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }

                                    Spacer(modifier = Modifier.width(10.dp))

                                    Column(modifier = Modifier.weight(1f)) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                            verticalAlignment = Alignment.CenterVertically
                                        ) {
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                modifier = Modifier.weight(1f, fill = false)
                                            ) {
                                                Text(
                                                    text = c.nick.ifBlank { c.pubkey.take(8) },
                                                    color = TextPrimary,
                                                    fontWeight = FontWeight.Bold,
                                                    fontSize = 13.sp,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis
                                                )
                                                if (c.hasChat) {
                                                    Spacer(modifier = Modifier.width(6.dp))
                                                    Text(
                                                        text = stringResource(R.string.chat_dialog_badge),
                                                        color = GoldPrimary,
                                                        fontSize = 9.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        fontFamily = FontFamily.Monospace,
                                                        modifier = Modifier
                                                            .background(GoldPrimary.copy(alpha = 0.15f), RoundedCornerShape(3.dp))
                                                            .padding(horizontal = 4.dp, vertical = 1.dp)
                                                    )
                                                } else if (c.label.isNotBlank()) {
                                                    Spacer(modifier = Modifier.width(6.dp))
                                                    Text(
                                                        text = c.label,
                                                        color = GoldPrimary,
                                                        fontSize = 9.sp,
                                                        fontFamily = FontFamily.Monospace,
                                                        modifier = Modifier
                                                            .background(GoldPrimary.copy(alpha = 0.12f), RoundedCornerShape(3.dp))
                                                            .padding(horizontal = 4.dp, vertical = 1.dp)
                                                    )
                                                }
                                            }
                                            if (c.hasChat && c.lastMessageTime.isNotBlank()) {
                                                Text(
                                                    text = c.lastMessageTime,
                                                    color = TextMuted,
                                                    fontSize = 10.sp,
                                                    fontFamily = FontFamily.Monospace
                                                )
                                            }
                                        }

                                        if (c.hasChat && c.lastMessage.isNotBlank()) {
                                            Text(
                                                text = c.lastMessage,
                                                color = TextSecondary,
                                                fontSize = 11.sp,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis
                                            )
                                        }

                                        Text(
                                            text = formattedNpub,
                                            color = TextMuted,
                                            fontSize = 10.sp,
                                            fontFamily = FontFamily.Monospace,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis
                                        )
                                    }

                                    Spacer(modifier = Modifier.width(6.dp))

                                    Icon(
                                        imageVector = Icons.Default.PersonAdd,
                                        contentDescription = stringResource(R.string.invite),
                                        tint = GoldPrimary,
                                        modifier = Modifier.size(18.dp)
                                    )
                                }
                            }
                        }
                    }
                }
            },
            confirmButton = {},
            dismissButton = {
                TextButton(onClick = { showInviteDialogForGroupId = null }) {
                    Text(stringResource(R.string.close), color = TextMuted)
                }
            },
            containerColor = SurfaceDark
        )
    }

    // --- Dialog: Confirm Leave (with last-admin handover guard for Rules v2) ---
    if (showLeaveConfirmGroupId != null) {
        val targetGid = showLeaveConfirmGroupId!!
        val targetGrp = groups.firstOrNull { it.id == targetGid }
        val isLocalAdmin = targetGrp?.members?.any {
            it.pubkey.equals(myPubkey, ignoreCase = true) && it.role.equals("admin", ignoreCase = true)
        } == true
        val adminCount = targetGrp?.members?.count { it.role.equals("admin", ignoreCase = true) } ?: 0
        val isLastAdmin = targetGrp != null && targetGrp.rulesVersion >= 2 && isLocalAdmin && adminCount == 1 && targetGrp.members.size > 1

        AlertDialog(
            onDismissRequest = { showLeaveConfirmGroupId = null },
            title = {
                Text(
                    text = if (isLastAdmin) "You are the last admin" else stringResource(R.string.leave_group_confirm_title),
                    color = HangupRed,
                    fontWeight = FontWeight.Bold
                )
            },
            text = {
                Text(
                    text = if (isLastAdmin) {
                        "Promote another admin in Members & Roles before leaving, or this Rules v2 group will have no active admin governance. Leave anyway?"
                    } else {
                        stringResource(R.string.secret_group_leave_confirm)
                    },
                    color = TextMuted,
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        if (isLastAdmin) {
                            onForceLeaveGroup(targetGid)
                        } else {
                            onLeaveGroup(targetGid)
                        }
                        showLeaveConfirmGroupId = null
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = HangupRed)
                ) {
                    Text(if (isLastAdmin) "Leave anyway" else stringResource(R.string.leave_group), color = Color.White, fontWeight = FontWeight.Bold)
                }
            },
            dismissButton = {
                TextButton(onClick = { showLeaveConfirmGroupId = null }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            },
            containerColor = SurfaceDark
        )
    }

    // --- Dialog: Confirm Upgrade to Rules v2 ---
    if (showUpgradeConfirmGroupId != null) {
        val targetGid = showUpgradeConfirmGroupId!!
        AlertDialog(
            onDismissRequest = { showUpgradeConfirmGroupId = null },
            title = { Text("⚡ Upgrade to Rules v2?", color = GoldPrimary, fontWeight = FontWeight.Bold) },
            text = {
                Text(
                    text = "This irreversible upgrade restricts member invites, removals, and role changes to admins. All active group members must run R2.1+ to stay in sync. Continue?",
                    color = TextMuted,
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        onUpgradeGroupToV2(targetGid)
                        showUpgradeConfirmGroupId = null
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary)
                ) {
                    Text("Upgrade to v2", color = BackgroundDark, fontWeight = FontWeight.Bold)
                }
            },
            dismissButton = {
                TextButton(onClick = { showUpgradeConfirmGroupId = null }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            },
            containerColor = SurfaceDark
        )
    }

    // --- Dialog: Confirm Enable Strict Author Signatures ---
    if (showEnableEnvSigConfirmGroupId != null) {
        val targetGid = showEnableEnvSigConfirmGroupId!!
        AlertDialog(
            onDismissRequest = { showEnableEnvSigConfirmGroupId = null },
            title = { Text("🔐 Enable Strict Signatures?", color = GoldPrimary, fontWeight = FontWeight.Bold) },
            text = {
                Text(
                    text = "This irreversible security upgrade requires every group message to carry a cryptographic author signature, blocking insider impersonation. Ensure all active group members have updated to v1.0.81+ before enabling. Continue?",
                    color = TextMuted,
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        onEnableGroupEnvSig(targetGid)
                        showEnableEnvSigConfirmGroupId = null
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary)
                ) {
                    Text("Enable", color = BackgroundDark, fontWeight = FontWeight.Bold)
                }
            },
            dismissButton = {
                TextButton(onClick = { showEnableEnvSigConfirmGroupId = null }) {
                    Text(stringResource(R.string.cancel), color = TextMuted)
                }
            },
            containerColor = SurfaceDark
        )
    }

    // --- Dialog: Members & Roles ---
    if (showMembersGroupId != null) {
        val targetGid = showMembersGroupId!!
        val targetGrp = groups.firstOrNull { it.id == targetGid }
        if (targetGrp != null) {
            val isLocalAdmin = targetGrp.members.any {
                it.pubkey.equals(myPubkey, ignoreCase = true) && it.role.equals("admin", ignoreCase = true)
            }
            val adminCount = targetGrp.members.count { it.role.equals("admin", ignoreCase = true) }
            val isV2 = targetGrp.rulesVersion >= 2

            AlertDialog(
                onDismissRequest = { showMembersGroupId = null },
                title = {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text("👥 Members & Roles", color = GoldPrimary, fontWeight = FontWeight.Bold, fontSize = 15.sp)
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(4.dp))
                                .background(if (isV2) NeonEmerald.copy(alpha = 0.2f) else TextMuted.copy(alpha = 0.2f))
                                .padding(horizontal = 5.dp, vertical = 1.dp)
                        ) {
                            Text(
                                text = if (targetGrp.requireEnvSig) "v${targetGrp.rulesVersion} 🔐" else "v${targetGrp.rulesVersion}",
                                color = if (isV2) NeonEmerald else TextMuted,
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                    }
                },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(
                            text = if (isV2) {
                                val sigText = if (targetGrp.requireEnvSig) " • Strict Signatures" else ""
                                "Rules v2 (Admin-governed)$sigText • $adminCount admin(s)"
                            } else "Rules v1 (Legacy)",
                            color = TextMuted,
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace
                        )
                        LazyColumn(
                            modifier = Modifier.heightIn(max = 320.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            items(targetGrp.members) { mem ->
                                val isSelf = mem.pubkey.isNotBlank() && mem.pubkey.equals(myPubkey, ignoreCase = true)
                                val isMemAdmin = mem.role.equals("admin", ignoreCase = true)
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(SurfaceCard)
                                        .padding(horizontal = 10.dp, vertical = 8.dp),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = (mem.nick.ifBlank { mem.pubkey.take(8).ifBlank { "Member" } }) + if (isSelf) " (You)" else "",
                                            color = TextPrimary,
                                            fontWeight = FontWeight.SemiBold,
                                            fontSize = 12.sp,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis
                                        )
                                        Text(
                                            text = if (isMemAdmin) "🛡️ Admin" else "Member",
                                            color = if (isMemAdmin) NeonEmerald else TextMuted,
                                            fontSize = 10.sp,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                    if (isLocalAdmin && mem.pubkey.isNotBlank()) {
                                        Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                            if (isV2) {
                                                if (!isMemAdmin) {
                                                    TextButton(
                                                        onClick = { onPromoteAdmin(targetGid, mem.pubkey) },
                                                        contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                                    ) {
                                                        Text("Promote", fontSize = 10.sp, color = GoldPrimary)
                                                    }
                                                } else if (adminCount > 1) {
                                                    TextButton(
                                                        onClick = { onDemoteAdmin(targetGid, mem.pubkey) },
                                                        contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                                    ) {
                                                        Text("Demote", fontSize = 10.sp, color = TextMuted)
                                                    }
                                                }
                                            }
                                            if (!isSelf && (!isV2 || !isMemAdmin || adminCount > 1)) {
                                                TextButton(
                                                    onClick = { onRemoveMember(targetGid, mem.pubkey) },
                                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 2.dp)
                                                ) {
                                                    Text("− Remove", fontSize = 10.sp, color = HangupRed)
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                },
                confirmButton = {
                    TextButton(onClick = { showMembersGroupId = null }) {
                        Text("Close", color = TextMuted)
                    }
                },
                dismissButton = if (isLocalAdmin) {
                    {
                        Button(
                            onClick = {
                                showMembersGroupId = null
                                showInviteDialogForGroupId = targetGid
                            },
                            colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary)
                        ) {
                            Icon(Icons.Default.PersonAdd, contentDescription = null, tint = Color.Black, modifier = Modifier.size(16.dp))
                            Spacer(modifier = Modifier.width(6.dp))
                            Text("Invite Member", color = Color.Black, fontWeight = FontWeight.Bold, fontSize = 12.sp)
                        }
                    }
                } else null,
                containerColor = SurfaceDark
            )
        }
    }
}

@Composable
fun SecretGroupCard(
    group: SecretGroupModel,
    isVoiceActive: Boolean,
    onClick: () -> Unit,
    onInvite: () -> Unit,
    onLeave: () -> Unit
) {
    Card(
        modifier = Modifier
            .fillMaxWidth()
            .clickable { onClick() },
        colors = CardDefaults.cardColors(containerColor = SurfaceDark),
        border = BorderStroke(1.dp, if (isVoiceActive) NeonEmerald else SurfaceCardBorder),
        shape = RoundedCornerShape(10.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.weight(1f)
                ) {
                    Box(
                        modifier = Modifier
                            .size(38.dp)
                            .clip(CircleShape)
                            .background(GoldPrimary.copy(alpha = 0.15f))
                            .border(1.dp, if (isVoiceActive) NeonEmerald else GoldPrimary, CircleShape),
                        contentAlignment = Alignment.Center
                    ) {
                        Text(if (isVoiceActive) "🎙️" else "🔒", fontSize = 16.sp)
                    }
                    Spacer(modifier = Modifier.width(10.dp))
                    Column {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(
                                text = group.title,
                                color = TextPrimary,
                                fontWeight = FontWeight.Bold,
                                fontSize = 14.sp,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false)
                            )
                            Spacer(modifier = Modifier.width(6.dp))
                            val isV2 = group.rulesVersion >= 2
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(4.dp))
                                    .background(if (isV2) NeonEmerald.copy(alpha = 0.2f) else TextMuted.copy(alpha = 0.2f))
                                    .padding(horizontal = 4.dp, vertical = 1.dp)
                            ) {
                                Text(
                                    text = if (group.requireEnvSig) "v${group.rulesVersion} 🔐" else "v${group.rulesVersion}",
                                    color = if (isV2) NeonEmerald else TextMuted,
                                    fontSize = 8.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace
                                )
                            }
                        }
                        Spacer(modifier = Modifier.height(2.dp))
                        Text(
                            text = stringResource(R.string.group_members_count_format, group.members.size),
                            color = TextMuted,
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }

                Row(verticalAlignment = Alignment.CenterVertically) {
                    if (group.isPQC) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(Color(0xFFA855F7).copy(alpha = 0.2f))
                                .border(1.dp, Color(0xFFA855F7).copy(alpha = 0.6f), RoundedCornerShape(6.dp))
                                .padding(horizontal = 6.dp, vertical = 2.dp)
                        ) {
                            Text("⚛️ PQC", color = Color(0xFFA855F7), fontSize = 9.sp, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
                        }
                        Spacer(modifier = Modifier.width(6.dp))
                    }

                    if (group.isActiveVoice || isVoiceActive) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(NeonEmerald.copy(alpha = 0.2f))
                                .border(1.dp, NeonEmerald, RoundedCornerShape(6.dp))
                                .padding(horizontal = 6.dp, vertical = 2.dp)
                        ) {
                            Text(stringResource(R.string.secret_group_call_badge), color = NeonEmerald, fontSize = 9.sp, fontWeight = FontWeight.Bold)
                        }
                        Spacer(modifier = Modifier.width(6.dp))
                    }

                    if (group.unreadCount > 0) {
                        Box(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(GoldPrimary)
                                .padding(horizontal = 6.dp, vertical = 2.dp)
                        ) {
                            Text("+${group.unreadCount}", color = BackgroundDark, fontSize = 10.sp, fontWeight = FontWeight.Bold)
                        }
                        Spacer(modifier = Modifier.width(6.dp))
                    }

                    IconButton(onClick = onInvite, modifier = Modifier.size(28.dp)) {
                        Icon(Icons.Default.PersonAdd, contentDescription = stringResource(R.string.invite), tint = GoldPrimary, modifier = Modifier.size(16.dp))
                    }
                    IconButton(onClick = onLeave, modifier = Modifier.size(28.dp)) {
                        Icon(Icons.Default.ExitToApp, contentDescription = stringResource(R.string.leave_group), tint = TextMuted, modifier = Modifier.size(16.dp))
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SecretGroupChatView(
    group: SecretGroupModel,
    myPubkey: String = "",
    messages: List<SecretGroupMessageModel>,
    voiceState: SecretGroupVoiceState,
    contacts: List<ContactModel>,
    onBack: () -> Unit,
    onInvite: () -> Unit,
    onLeave: () -> Unit,
    onOpenMembers: () -> Unit = {},
    onRequestUpgradeV2: () -> Unit = {},
    onRequestEnableEnvSig: () -> Unit = {},
    onSendMessage: (String) -> Unit,
    onSendMessageWithReply: ((String, ReplyQuoteModel) -> Unit)? = null,
    onPrepareOutboundImage: ((String) -> String?)? = null,
    onSendFile: (String) -> Unit,
    onDownloadFile: (String) -> Unit,
    onJoinVoice: (forceCodec2: Boolean) -> Unit,
    onToggleForcedCodec: () -> Unit = {},
    onCycleScrambler: () -> Unit = {},
    onLeaveVoice: () -> Unit,
    onToggleVoiceMute: () -> Unit,
    onToggleVoiceSpeakerphone: () -> Unit = {},
    onSetVoicePTT: (Boolean) -> Unit,
    onOpenFile: (File) -> Unit = {},
    onUrlClick: ((String) -> Unit)? = null,
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    onSendBurnImage: ((imagePath: String, ttlSeconds: Int, caption: String) -> Unit)? = null,
    onUnblurBurnImage: (suspend (msgId: String) -> ByteArray?)? = null,
    onBurnImageNow: ((msgId: String, burnId: String) -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    val context = LocalContext.current
    var inputText by remember { mutableStateOf("") }
    var pendingReply by remember { mutableStateOf<ReplyQuoteModel?>(null) }
    var fragmentQuoteTarget by remember { mutableStateOf<SecretGroupMessageModel?>(null) }
    var highlightedMsgId by remember { mutableStateOf<String?>(null) }
    var highlightedFragment by remember { mutableStateOf<String?>(null) }
    var showJumpToBottom by remember { mutableStateOf(false) }
    var selectedAttachmentPath by remember { mutableStateOf<String?>(null) }
    var selectedAttachmentName by remember { mutableStateOf<String?>(null) }
    var burnEnabled by remember { mutableStateOf(false) }
    var burnTTL by remember { mutableIntStateOf(10) }
    var activeBurnViewer by remember { mutableStateOf<Triple<String, BurnMediaModel, ByteArray>?>(null) }
    val listState = rememberLazyListState()
    val scope = rememberCoroutineScope()
    var showVoiceSettingsDialog by remember { mutableStateOf(false) }

    val isLocalAdmin = remember(group.members, myPubkey) {
        group.members.any {
            it.pubkey.equals(myPubkey, ignoreCase = true) && it.role.equals("admin", ignoreCase = true)
        }
    }
    val isV2 = group.rulesVersion >= 2

    // File picker launcher for encrypted streaming
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        uri?.let {
            val name = resolveDisplayName(context, it) ?: "secret_file.bin"
            val tempFile = File(context.cacheDir, name)
            context.contentResolver.openInputStream(it)?.use { input ->
                FileOutputStream(tempFile).use { output -> input.copyTo(output) }
            }
            if (ImageUtils.isImageAttachment(name, null)) {
                try {
                    ImageUtils.fixImageRotation(tempFile)
                    if (tempFile.length() > 150 * 1024) {
                        ImageUtils.processAndCompressImageForNostr(tempFile, maxDimension = 1080, targetMaxBytes = 120 * 1024)
                    }
                } catch (e: Exception) {
                    android.util.Log.w("NostrGoldED", "Could not optimize picked image: ${e.message}")
                }
            }
            selectedAttachmentPath = tempFile.absolutePath
            selectedAttachmentName = name
        }
    }

    LaunchedEffect(messages.size) {
        if (messages.isNotEmpty()) {
            listState.animateScrollToItem(messages.size - 1)
        }
    }

    Scaffold(
        modifier = modifier.fillMaxSize(),
        containerColor = BackgroundDark,
        topBar = {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(SurfaceDark)
                    .border(1.dp, SurfaceCardBorder)
            ) {
                // Top header bar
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
                            Icon(Icons.Default.ArrowBack, contentDescription = stringResource(R.string.back), tint = GoldPrimary)
                        }
                        Spacer(modifier = Modifier.width(4.dp))
                        Column {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    text = group.title,
                                    color = TextPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 14.sp,
                                    fontFamily = FontFamily.Monospace,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f, fill = false)
                                )
                                Spacer(modifier = Modifier.width(6.dp))
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(4.dp))
                                        .background(if (isV2) NeonEmerald.copy(alpha = 0.2f) else TextMuted.copy(alpha = 0.2f))
                                        .border(
                                            1.dp,
                                            if (isV2) NeonEmerald.copy(alpha = 0.55f) else TextMuted.copy(alpha = 0.4f),
                                            RoundedCornerShape(4.dp)
                                        )
                                        .padding(horizontal = 4.dp, vertical = 1.dp)
                                ) {
                                    Text(
                                        text = if (group.requireEnvSig) "v${group.rulesVersion} 🔐" else "v${group.rulesVersion}",
                                        color = if (isV2) NeonEmerald else TextMuted,
                                        fontSize = 8.sp,
                                        fontWeight = FontWeight.Bold,
                                        fontFamily = FontFamily.Monospace,
                                        maxLines = 1,
                                        softWrap = false
                                    )
                                }
                                if (group.isPQC) {
                                    Spacer(modifier = Modifier.width(6.dp))
                                    Box(
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(4.dp))
                                            .background(Color(0xFFA855F7).copy(alpha = 0.2f))
                                            .border(1.dp, Color(0xFFA855F7).copy(alpha = 0.6f), RoundedCornerShape(4.dp))
                                            .padding(horizontal = 4.dp, vertical = 1.dp)
                                    ) {
                                        Text(
                                            text = "⚛️ PQC",
                                            color = Color(0xFFA855F7),
                                            fontSize = 8.sp,
                                            fontWeight = FontWeight.Bold,
                                            fontFamily = FontFamily.Monospace,
                                            maxLines = 1,
                                            softWrap = false
                                        )
                                    }
                                }
                            }
                            Text(
                                text = if (group.isPQC) "⚛️ " + stringResource(R.string.group_members_count_format, group.members.size) else "🔒 " + stringResource(R.string.group_members_count_format, group.members.size),
                                color = if (group.isPQC) Color(0xFFA855F7) else TextMuted,
                                fontSize = 10.sp,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1,
                                softWrap = false
                            )
                        }
                    }

                    Row(verticalAlignment = Alignment.CenterVertically) {
                        if (!isV2 && isLocalAdmin) {
                            IconButton(onClick = onRequestUpgradeV2, modifier = Modifier.size(32.dp)) {
                                Icon(Icons.Default.Upgrade, contentDescription = "Upgrade to Rules v2", tint = NeonEmerald, modifier = Modifier.size(18.dp))
                            }
                        }
                        if (isV2 && isLocalAdmin && !group.requireEnvSig) {
                            IconButton(onClick = onRequestEnableEnvSig, modifier = Modifier.size(32.dp)) {
                                Icon(Icons.Default.VerifiedUser, contentDescription = "Enable Strict Signatures", tint = NeonEmerald, modifier = Modifier.size(18.dp))
                            }
                        }
                        IconButton(onClick = onOpenMembers, modifier = Modifier.size(32.dp)) {
                            Icon(Icons.Default.Group, contentDescription = "Members & Roles", tint = GoldPrimary, modifier = Modifier.size(18.dp))
                        }
                        if (!isV2 || isLocalAdmin) {
                            IconButton(onClick = onInvite, modifier = Modifier.size(32.dp)) {
                                Icon(Icons.Default.PersonAdd, contentDescription = stringResource(R.string.invite), tint = GoldPrimary, modifier = Modifier.size(18.dp))
                            }
                        }
                        IconButton(onClick = onLeave, modifier = Modifier.size(32.dp)) {
                            Icon(Icons.Default.ExitToApp, contentDescription = stringResource(R.string.leave_group), tint = HangupRed, modifier = Modifier.size(18.dp))
                        }
                    }
                }

                // Voice Room Strip at top of chat
                val isConnectedToVoice = voiceState.isConnected && voiceState.groupId == group.id
                if (!isConnectedToVoice) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(SurfaceCard.copy(alpha = 0.55f))
                            .border(1.dp, SurfaceCardBorder)
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier.weight(1f)
                        ) {
                            Text("🎙️ ", fontSize = 12.sp, maxLines = 1, softWrap = false)
                            Text(
                                text = stringResource(R.string.voice_air),
                                color = TextPrimary,
                                fontSize = 11.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false)
                            )
                            if (voiceState.speakers.isNotEmpty()) {
                                Spacer(modifier = Modifier.width(4.dp))
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(4.dp))
                                        .background(NeonEmerald.copy(alpha = 0.2f))
                                        .padding(horizontal = 4.dp, vertical = 1.dp)
                                ) {
                                    Text(
                                        text = stringResource(R.string.secret_group_on_air_format, voiceState.speakers.size),
                                        color = NeonEmerald,
                                        fontSize = 9.sp,
                                        fontWeight = FontWeight.Bold,
                                        fontFamily = FontFamily.Monospace,
                                        maxLines = 1,
                                        softWrap = false
                                    )
                                }
                            }
                        }
                        Spacer(modifier = Modifier.width(6.dp))
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            // Quick join with forced Codec2 (Codec2)
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(Color(0xFFF59E0B).copy(alpha = 0.18f))
                                    .border(1.dp, Color(0xFFF59E0B).copy(alpha = 0.5f), RoundedCornerShape(6.dp))
                                    .clickable { onJoinVoice(true) }
                                    .padding(horizontal = 7.dp, vertical = 4.dp)
                            ) {
                                Text(
                                    text = stringResource(R.string.radio_special_comms),
                                    color = Color(0xFFF59E0B),
                                    fontSize = 10.sp,
                                    fontWeight = FontWeight.Bold,
                                    maxLines = 1,
                                    softWrap = false
                                )
                            }
                            // Default HD Join
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(NeonEmerald.copy(alpha = 0.18f))
                                    .border(1.dp, NeonEmerald.copy(alpha = 0.5f), RoundedCornerShape(6.dp))
                                    .clickable { onJoinVoice(false) }
                                    .padding(horizontal = 8.dp, vertical = 4.dp)
                            ) {
                                Text(
                                    text = stringResource(R.string.voice_enter),
                                    color = NeonEmerald,
                                    fontSize = 10.sp,
                                    fontWeight = FontWeight.Bold,
                                    maxLines = 1,
                                    softWrap = false
                                )
                            }
                        }
                    }
                } else {
                    // Active voice room bar: Sleek Voice Pill
                    val activeSpeaker = voiceState.activeSpeaker
                    val hasActiveSpeaker = activeSpeaker.isNotBlank()

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(SurfaceDark.copy(alpha = 0.95f))
                            .border(1.dp, NeonEmerald.copy(alpha = 0.45f))
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween
                    ) {
                        // Left: Voice Pill info (Live speaker indicator + title + badges)
                        Row(
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(6.dp))
                                .clickable { showVoiceSettingsDialog = true }
                                .padding(vertical = 2.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(8.dp)
                                    .clip(CircleShape)
                                    .background(if (hasActiveSpeaker) NeonEmerald else GoldPrimary)
                            )
                            Spacer(modifier = Modifier.width(6.dp))
                            Text(
                                text = if (hasActiveSpeaker) "🗣️ $activeSpeaker" else stringResource(R.string.voice_count_format, voiceState.speakers.size),
                                color = if (hasActiveSpeaker) NeonEmerald else GoldPrimary,
                                fontSize = 11.sp,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1,
                                softWrap = false,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false)
                            )
                            if (voiceState.forcedCodec || voiceState.initialForcedCodec) {
                                Spacer(modifier = Modifier.width(6.dp))
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(4.dp))
                                        .background(Color(0xFFF59E0B).copy(alpha = 0.18f))
                                        .border(1.dp, Color(0xFFF59E0B).copy(alpha = 0.5f), RoundedCornerShape(4.dp))
                                        .padding(horizontal = 5.dp, vertical = 1.dp)
                                ) {
                                    Text(
                                        text = "📻 1.2k",
                                        color = Color(0xFFF59E0B),
                                        fontSize = 10.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        maxLines = 1,
                                        softWrap = false
                                    )
                                }
                            }
                            if (voiceState.scramblerMode != "off" && voiceState.scramblerMode.isNotBlank()) {
                                Spacer(modifier = Modifier.width(6.dp))
                                Text(
                                    text = "🎭",
                                    fontSize = 10.sp,
                                    maxLines = 1,
                                    softWrap = false
                                )
                            }
                        }

                        Spacer(modifier = Modifier.width(8.dp))

                        // Right: Action controls (Mute, Settings ⚙️, Hangup ✆)
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            // Mute Toggle Button
                            Box(
                                modifier = Modifier
                                    .size(30.dp)
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(if (voiceState.isMuted) Color(0xFFEF4444).copy(alpha = 0.22f) else NeonEmerald.copy(alpha = 0.18f))
                                    .border(1.dp, if (voiceState.isMuted) Color(0xFFEF4444) else NeonEmerald.copy(alpha = 0.5f), RoundedCornerShape(6.dp))
                                    .clickable { onToggleVoiceMute() },
                                contentAlignment = Alignment.Center
                            ) {
                                Text(
                                    text = if (voiceState.isMuted) "🔇" else "🎙️",
                                    fontSize = 13.sp
                                )
                            }

                            // Voice Settings Dialog Button (⚙️)
                            Box(
                                modifier = Modifier
                                    .size(30.dp)
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(SurfaceCard)
                                    .border(1.dp, SurfaceCardBorder, RoundedCornerShape(6.dp))
                                    .clickable { showVoiceSettingsDialog = true },
                                contentAlignment = Alignment.Center
                            ) {
                                Text(text = "⚙️", fontSize = 13.sp)
                            }

                            // Hangup Button
                            Box(
                                modifier = Modifier
                                    .size(30.dp)
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(Color(0xFFEF4444).copy(alpha = 0.20f))
                                    .border(1.dp, Color(0xFFEF4444).copy(alpha = 0.6f), RoundedCornerShape(6.dp))
                                    .clickable { onLeaveVoice() },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Default.CallEnd,
                                    contentDescription = stringResource(R.string.voice_leave),
                                    tint = HangupRed,
                                    modifier = Modifier.size(15.dp)
                                )
                            }
                        }
                    }

                    // Voice Settings Dialog
                    if (showVoiceSettingsDialog) {
                        AlertDialog(
                            onDismissRequest = { showVoiceSettingsDialog = false },
                            containerColor = SurfaceCard,
                            title = {
                                Text(stringResource(R.string.voice_settings_title), color = GoldPrimary, fontSize = 15.sp, fontWeight = FontWeight.Bold)
                            },
                            text = {
                                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                                    // Codec2 mode toggle
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(SurfaceDark)
                                            .clickable {
                                                if (!voiceState.initialForcedCodec) {
                                                    onToggleForcedCodec()
                                                }
                                            }
                                            .padding(10.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(
                                                text = if (voiceState.initialForcedCodec) stringResource(R.string.radio_codec2_fixed)
                                                       else if (voiceState.forcedCodec) stringResource(R.string.radio_codec2_on)
                                                       else stringResource(R.string.radio_codec2_mode),
                                                fontSize = 13.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = if (voiceState.initialForcedCodec || voiceState.forcedCodec) Color(0xFFF59E0B) else TextPrimary
                                            )
                                            Text(stringResource(R.string.voice_radio_desc), fontSize = 10.sp, color = TextMuted)
                                        }
                                        Switch(
                                            checked = voiceState.initialForcedCodec || voiceState.forcedCodec,
                                            onCheckedChange = {
                                                if (!voiceState.initialForcedCodec) {
                                                    onToggleForcedCodec()
                                                }
                                            },
                                            enabled = !voiceState.initialForcedCodec
                                        )
                                    }

                                    // Voice Scrambler Mode
                                    val (scramblerText, scramblerColor) = when (voiceState.scramblerMode) {
                                        "deep" -> stringResource(R.string.scrambler_cyber) to Color(0xFFA855F7)
                                        "female" -> stringResource(R.string.scrambler_female) to Color(0xFFEC4899)
                                        else -> stringResource(R.string.scrambler_off) to TextSecondary
                                    }
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(SurfaceDark)
                                            .clickable { onCycleScrambler() }
                                            .padding(10.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(stringResource(R.string.voice_scrambler_title), fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                                            Text(stringResource(R.string.voice_scrambler_label, scramblerText), fontSize = 11.sp, color = scramblerColor)
                                        }
                                        OutlinedButton(
                                            onClick = { onCycleScrambler() },
                                            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp)
                                        ) {
                                            Text(stringResource(R.string.change), fontSize = 11.sp)
                                        }
                                    }

                                    // Speakerphone Switch
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(SurfaceDark)
                                            .clickable { onToggleVoiceSpeakerphone() }
                                            .padding(10.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(
                                                text = stringResource(if (voiceState.isSpeakerphoneOn) R.string.audio_output_speaker else R.string.audio_output_earpiece),
                                                fontSize = 13.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = if (voiceState.isSpeakerphoneOn) NeonEmerald else TextPrimary
                                            )
                                            Text(stringResource(R.string.audio_output_title), fontSize = 10.sp, color = TextMuted)
                                        }
                                        Switch(
                                            checked = voiceState.isSpeakerphoneOn,
                                            onCheckedChange = { onToggleVoiceSpeakerphone() }
                                        )
                                    }

                                    // Encryption & Network Info
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(SurfaceDark)
                                            .padding(10.dp),
                                        verticalArrangement = Arrangement.spacedBy(4.dp)
                                    ) {
                                        if (voiceState.isPQC) {
                                            Text(stringResource(R.string.pqc_protection_label), fontSize = 11.sp, color = Color(0xFFA855F7), fontWeight = FontWeight.Bold)
                                        }
                                        if (voiceState.primaryRelay.isNotBlank()) {
                                            Text(stringResource(R.string.relay_label_format, voiceState.primaryRelay), fontSize = 11.sp, color = TextSecondary)
                                        }
                                        if (voiceState.speakers.isNotEmpty()) {
                                            Text(stringResource(R.string.voice_participants_format, voiceState.speakers.size, voiceState.speakers.joinToString(", ") { it.nick }), fontSize = 11.sp, color = TextMuted)
                                        }
                                    }
                                }
                            },
                            confirmButton = {
                                Button(
                                    onClick = { showVoiceSettingsDialog = false },
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark)
                                ) {
                                    Text(stringResource(R.string.close), color = BackgroundDark, fontWeight = FontWeight.Bold)
                                }
                            }
                        )
                    }
                }
            }
        },
        bottomBar = {
            // Compose Input Bar
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .imePadding()
                    .background(SurfaceDark)
                    .border(1.dp, SurfaceCardBorder)
                    .padding(8.dp)
            ) {
                // Staged Attachment Preview
                if (selectedAttachmentPath != null) {
                    val ext = selectedAttachmentName?.substringAfterLast('.', "")?.lowercase() ?: ""
                    val isImg = ext in listOf("jpg", "jpeg", "png", "webp", "gif", "bmp")
                    Surface(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(bottom = 6.dp),
                        shape = RoundedCornerShape(8.dp),
                        color = SurfaceCard,
                        border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.3f))
                    ) {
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
                                                .size(38.dp)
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
                                            modifier = Modifier.size(24.dp)
                                        )
                                        Spacer(modifier = Modifier.width(8.dp))
                                    }
                                } else {
                                    Icon(
                                        imageVector = Icons.Default.InsertDriveFile,
                                        contentDescription = null,
                                        tint = GoldPrimary,
                                        modifier = Modifier.size(24.dp)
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
                                            text = "$fileSize • " + stringResource(R.string.secret_stream_badge),
                                            color = TextMuted,
                                            fontSize = 10.sp,
                                            fontFamily = FontFamily.Monospace
                                        )
                                    }
                                }
                            }

                            IconButton(
                                onClick = {
                                    selectedAttachmentPath = null
                                    selectedAttachmentName = null
                                },
                                modifier = Modifier.size(28.dp)
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Close,
                                    contentDescription = stringResource(R.string.chat_remove_attachment),
                                    tint = TextMuted,
                                    modifier = Modifier.size(16.dp)
                                )
                            }
                        }
                    }
                }

                if (pendingReply != null) {
                    val r = pendingReply!!
                    org.nostr.golded.ui.components.ComposerContextBanner(
                        title = "↩ ${stringResource(R.string.reply_to_label)} ${r.nick}",
                        snippet = if (r.isPartial) "«${r.snippet}»" else r.snippet,
                        accentColor = GoldPrimary,
                        onClear = { pendingReply = null }
                    )
                }

                val canBurnSelected = org.nostr.golded.ui.components.isRasterImagePath(selectedAttachmentPath)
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

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    IconButton(
                        onClick = { filePicker.launch("*/*") },
                        modifier = Modifier
                            .size(42.dp)
                            .clip(CircleShape)
                            .background(SurfaceCard)
                            .border(1.dp, SurfaceCardBorder, CircleShape)
                    ) {
                        Icon(
                            imageVector = Icons.Default.AttachFile,
                            contentDescription = stringResource(R.string.secret_group_send_encrypted_file),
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
                            }
                        },
                        modifier = Modifier
                            .size(38.dp)
                            .clip(CircleShape)
                            .background(SurfaceCard)
                            .border(1.dp, SurfaceCardBorder, CircleShape)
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
                            Text(stringResource(R.string.secret_group_message_placeholder), color = TextMuted, fontSize = 12.5.sp)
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

                    val canSend = inputText.isNotBlank() || selectedAttachmentPath != null
                    IconButton(
                        onClick = {
                            if (canSend) {
                                val attachPath = selectedAttachmentPath
                                val text = inputText.trim()
                                if (canBurnSelected && burnEnabled && attachPath != null && onSendBurnImage != null) {
                                    onSendBurnImage(attachPath, burnTTL, text)
                                    burnEnabled = false
                                    selectedAttachmentPath = null
                                    selectedAttachmentName = null
                                    inputText = ""
                                    return@IconButton
                                }
                                if (attachPath != null) {
                                    onSendFile(attachPath)
                                    selectedAttachmentPath = null
                                    selectedAttachmentName = null
                                }
                                if (text.isNotBlank()) {
                                    val r = pendingReply
                                    if (r != null && onSendMessageWithReply != null) {
                                        onSendMessageWithReply(text, r)
                                        pendingReply = null
                                    } else {
                                        onSendMessage(text)
                                    }
                                    inputText = ""
                                }
                                scope.launch {
                                    if (messages.isNotEmpty()) {
                                        listState.animateScrollToItem(messages.size - 1)
                                    }
                                }
                            }
                        },
                        enabled = canSend,
                        modifier = Modifier
                            .size(44.dp)
                            .clip(CircleShape)
                            .background(if (canSend) GoldPrimary else SurfaceCard)
                    ) {
                        Icon(
                            imageVector = Icons.Default.Send,
                            contentDescription = stringResource(R.string.send),
                            tint = if (canSend) BackgroundDark else TextMuted,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                }
            }
        }
    ) { paddingValues ->
        if (messages.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(paddingValues),
                contentAlignment = Alignment.Center
            ) {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    Text("🔒", fontSize = 36.sp)
                    Text(
                        text = stringResource(R.string.secret_group_no_messages),
                        color = TextMuted,
                        fontSize = 12.sp,
                        fontFamily = FontFamily.Monospace,
                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                    )
                }
            }
        } else {
            val safeMessages = remember(messages) {
                messages.distinctBy { it.id }
            }
            Box(modifier = Modifier.fillMaxSize().padding(paddingValues)) {
                LazyColumn(
                    state = listState,
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    itemsIndexed(safeMessages, key = { index, msg ->
                        if (msg.id.isNotBlank()) "${msg.id}_$index" else "sg_msg_$index"
                    }) { _, msg ->
                        SecretGroupBubbleItem(
                            msg = msg,
                            isHighlighted = highlightedMsgId == msg.id,
                            highlightFragment = if (highlightedMsgId == msg.id) highlightedFragment else null,
                            onDownloadFile = { onDownloadFile(msg.attachment!!.streamId) },
                            onOpenFile = onOpenFile,
                            onUrlClick = onUrlClick,
                            onOpenChatWithAuthor = onOpenChatWithAuthor,
                            onReplyFull = {
                                pendingReply = ReplyQuoteModel(
                                    mid = msg.id,
                                    nick = if (msg.isSelf) context.getString(R.string.you_label) else msg.senderNick,
                                    snippet = msg.text.ifBlank { msg.attachment?.fileName ?: "" }.take(240),
                                    isPartial = false
                                )
                            },
                            onQuoteFragment = {
                                fragmentQuoteTarget = msg
                            },
                            onJumpToMessage = { targetId, fragment ->
                                val idx = safeMessages.indexOfFirst { it.id == targetId }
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
                                }
                            },
                            onTapBurnMedia = { burnMsg, bm ->
                                if (onUnblurBurnImage != null && !bm.burned) {
                                    scope.launch {
                                        val bytes = onUnblurBurnImage(burnMsg.id)
                                        if (bytes != null && bytes.isNotEmpty()) {
                                            activeBurnViewer = Triple(burnMsg.id, bm, bytes)
                                        } else {
                                            android.widget.Toast.makeText(context, context.getString(R.string.burn_already_burned), android.widget.Toast.LENGTH_SHORT).show()
                                        }
                                    }
                                }
                            }
                        )
                    }
                }
                if (showJumpToBottom && safeMessages.isNotEmpty()) {
                    SmallFloatingActionButton(
                        onClick = {
                            scope.launch {
                                listState.animateScrollToItem(safeMessages.size - 1)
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
                    authorNick = if (targetMsg.isSelf) stringResource(R.string.you_label) else targetMsg.senderNick,
                    fullText = targetMsg.text,
                    onDismiss = { fragmentQuoteTarget = null },
                    onQuoteSelected = { snippet, isPartial ->
                        pendingReply = ReplyQuoteModel(
                            mid = targetMsg.id,
                            nick = if (targetMsg.isSelf) context.getString(R.string.you_label) else targetMsg.senderNick,
                            snippet = snippet.take(240),
                            isPartial = isPartial
                        )
                        fragmentQuoteTarget = null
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
    }
}

@Composable
fun SecretGroupBubbleItem(
    msg: SecretGroupMessageModel,
    isHighlighted: Boolean = false,
    highlightFragment: String? = null,
    onDownloadFile: () -> Unit,
    onOpenFile: (File) -> Unit = {},
    onUrlClick: ((String) -> Unit)? = null,
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    onReplyFull: (() -> Unit)? = null,
    onQuoteFragment: (() -> Unit)? = null,
    onJumpToMessage: ((targetId: String, fragment: String?) -> Unit)? = null,
    onTapBurnMedia: ((msg: SecretGroupMessageModel, bm: BurnMediaModel) -> Unit)? = null
) {
    val ctx = LocalContext.current
    val align = if (msg.isSelf) Alignment.End else Alignment.Start
    val bg = when {
        isHighlighted -> GoldPrimary.copy(alpha = 0.28f)
        msg.isSelf -> SurfaceCard.copy(alpha = 0.85f)
        else -> SurfaceDark
    }
    val borderCol = when {
        isHighlighted -> GoldPrimary
        msg.isSelf -> GoldPrimary.copy(alpha = 0.35f)
        else -> SurfaceCardBorder
    }
    val timeStr = remember(msg.timestamp) {
        val sdf = SimpleDateFormat("HH:mm", Locale.getDefault())
        sdf.format(Date(msg.timestamp * 1000L))
    }
    var showMenu by remember { mutableStateOf(false) }
    var swipeAccum by remember { mutableStateOf(0f) }

    Column(
        modifier = Modifier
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
        horizontalAlignment = align
    ) {
        Box(
            modifier = Modifier
                .widthIn(max = 300.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(bg)
                .border(if (isHighlighted) 2.dp else 1.dp, borderCol, RoundedCornerShape(10.dp))
                .clickable { showMenu = true }
                .padding(10.dp)
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    val canChatSender = !msg.isSelf && msg.canOpenChat && msg.senderPk.isNotBlank() && onOpenChatWithAuthor != null
                    Text(
                        text = if (msg.isSelf) stringResource(R.string.you_label) else msg.senderNick,
                        color = if (msg.isSelf) GoldPrimary else NeonEmerald,
                        fontSize = 11.sp,
                        fontWeight = FontWeight.Bold,
                        fontFamily = FontFamily.Monospace,
                        modifier = if (canChatSender) {
                            Modifier
                                .clip(RoundedCornerShape(3.dp))
                                .clickable { onOpenChatWithAuthor?.invoke(msg.senderNick, msg.senderPk) }
                        } else {
                            Modifier
                        }
                    )
                    Text(
                        text = timeStr,
                        color = TextMuted,
                        fontSize = 9.5.sp,
                        fontFamily = FontFamily.Monospace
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

                if (!highlightFragment.isNullOrBlank() && msg.text.isNotBlank()) {
                    Text(
                        text = org.nostr.golded.ui.components.buildHighlightedMessageText(msg.text, highlightFragment),
                        color = TextPrimary,
                        fontSize = 13.sp
                    )
                }

                DropdownMenu(
                    expanded = showMenu,
                    onDismissRequest = { showMenu = false }
                ) {
                    if (onReplyFull != null) {
                        DropdownMenuItem(
                            text = { Text(stringResource(R.string.reply_action), color = GoldPrimary) },
                            leadingIcon = { Icon(Icons.Default.Reply, contentDescription = null, tint = GoldPrimary) },
                            onClick = {
                                showMenu = false
                                onReplyFull()
                            }
                        )
                    }
                    if (onQuoteFragment != null && msg.text.isNotBlank()) {
                        DropdownMenuItem(
                            text = { Text(stringResource(R.string.reply_quote_fragment), color = NeonCyan) },
                            leadingIcon = { Icon(Icons.Default.FormatQuote, contentDescription = null, tint = NeonCyan) },
                            onClick = {
                                showMenu = false
                                onQuoteFragment()
                            }
                        )
                    }
                    val localAttPath = msg.attachment?.localPath
                    if (!localAttPath.isNullOrBlank() && !org.nostr.golded.util.ImageClipboardHelper.isBurnMediaPath(localAttPath, false)) {
                        DropdownMenuItem(
                            text = { Text(stringResource(R.string.copy_image_btn)) },
                            leadingIcon = { Icon(Icons.Default.Image, contentDescription = null) },
                            onClick = {
                                showMenu = false
                                org.nostr.golded.util.ImageClipboardHelper.copyImageFileToClipboard(ctx, localAttPath, false)
                            }
                        )
                    }
                }

                if (msg.text.isNotBlank()) {
                    var displayText = msg.text
                    val fileSentPrefixes = listOf("📎 File sent:", "📁 File sent:")
                    val matchedPrefix = fileSentPrefixes.find { displayText.startsWith(it) }
                    if (matchedPrefix != null) {
                        val rest = displayText.removePrefix(matchedPrefix).trim()
                        displayText = "📎 " + stringResource(R.string.chat_file_sent) + ": " + rest
                    }
                    LinkifyText(
                        text = displayText,
                        color = TextPrimary,
                        fontSize = 13.sp,
                        fontFamily = FontFamily.Monospace,
                        onUrlClick = onUrlClick
                    )
                }

                // File Attachment Card
                if (msg.attachment != null) {
                    val att = msg.attachment
                    val ext = att.fileName.substringAfterLast('.', "").lowercase()
                    val isImg = ext in listOf("jpg", "jpeg", "png", "webp", "gif", "bmp")
                    val hasLocal = !att.localPath.isNullOrBlank() && File(att.localPath).exists()
                    val localFile = if (hasLocal) File(att.localPath!!) else null

                    // Inline Image Preview if local file exists or thumbnail is delivered
                    if (isImg && (hasLocal || !att.thumbB64.isNullOrBlank())) {
                        val imgSource = if (hasLocal) att.localPath!! else att.thumbB64!!
                        Spacer(modifier = Modifier.height(4.dp))
                        ImageAttachmentView(
                            imageUrl = imgSource,
                            attachmentName = att.fileName
                        )
                    }

                    Spacer(modifier = Modifier.height(4.dp))
                    Card(
                        colors = CardDefaults.cardColors(containerColor = SurfaceCard),
                        border = BorderStroke(1.dp, GoldPrimary.copy(alpha = 0.3f)),
                        shape = RoundedCornerShape(6.dp)
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                modifier = Modifier.weight(1f)
                            ) {
                                Text(if (isImg) "🖼️ " else "📁 ", fontSize = 16.sp)
                                Column {
                                    Text(
                                        text = att.fileName,
                                        color = TextPrimary,
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 11.5.sp,
                                        fontFamily = FontFamily.Monospace,
                                        maxLines = 1
                                    )
                                    Text(
                                        text = "${formatSize(att.fileSize)} • " + stringResource(R.string.secret_file_badge),
                                        color = TextMuted,
                                        fontSize = 9.5.sp,
                                        fontFamily = FontFamily.Monospace
                                    )
                                }
                            }

                            if (hasLocal && localFile != null) {
                                OutlinedButton(
                                    onClick = { onOpenFile(localFile) },
                                    modifier = Modifier.height(30.dp),
                                    contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                                    border = BorderStroke(1.dp, NeonEmerald),
                                    shape = RoundedCornerShape(4.dp)
                                ) {
                                    Text(androidx.compose.ui.res.stringResource(org.nostr.golded.R.string.secret_group_open_file), color = NeonEmerald, fontSize = 10.sp, fontWeight = FontWeight.Bold)
                                }
                            } else {
                                Button(
                                    onClick = onDownloadFile,
                                    modifier = Modifier.height(30.dp),
                                    contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary),
                                    shape = RoundedCornerShape(4.dp)
                                ) {
                                    Icon(Icons.Default.Download, contentDescription = androidx.compose.ui.res.stringResource(org.nostr.golded.R.string.secret_group_download_file), tint = BackgroundDark, modifier = Modifier.size(14.dp))
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(androidx.compose.ui.res.stringResource(org.nostr.golded.R.string.secret_group_download_file), color = BackgroundDark, fontSize = 10.sp, fontWeight = FontWeight.Bold)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun formatSize(bytes: Long): String {
    if (bytes < 1024) return "$bytes B"
    val kb = bytes / 1024.0
    if (kb < 1024) return String.format("%.1f KB", kb)
    val mb = kb / 1024.0
    return String.format("%.1f MB", mb)
}

private fun resolveDisplayName(context: android.content.Context, uri: Uri): String? {
    context.contentResolver.query(uri, null, null, null, null)?.use { cursor ->
        val nameIndex = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
        if (cursor.moveToFirst() && nameIndex >= 0) {
            return cursor.getString(nameIndex)
        }
    }
    return uri.lastPathSegment
}
