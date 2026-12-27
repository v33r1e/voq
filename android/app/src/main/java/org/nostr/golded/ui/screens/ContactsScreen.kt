package org.nostr.golded.ui.screens

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import androidx.activity.compose.rememberLauncherForActivityResult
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
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import org.nostr.golded.theme.*
import org.nostr.golded.ui.components.QrCodeDialog
import org.nostr.golded.util.QrCodeUtils
import org.nostr.golded.viewmodel.ChatDialogModel
import org.nostr.golded.viewmodel.ContactModel
import org.nostr.golded.viewmodel.DirectoryUserModel

private val DISAMBIG_REGEX = Regex("\\s*\\([0-9a-fA-F]+\\)$")
private fun stripDisambig(name: String): String = name.replace(DISAMBIG_REGEX, "").trim()

data class EnrichedContactItem(
    val nick: String,
    val pubkey: String,
    val status: String, // "ONLINE", "AWAY", "OFFLINE"
    val label: String,
    val lastMessage: String?,
    val lastMessageTime: String?,
    val lastMessageTS: Long,
    val unreadCount: Int,
    val isExplicitContact: Boolean
)

@Composable
fun ContactsScreen(
    contacts: List<ContactModel>,
    chatDialogs: List<ChatDialogModel>,
    searchQuery: String = "",
    myNick: String = "You",
    myNpub: String = "",
    directoryUsers: List<DirectoryUserModel> = emptyList(),
    isDirectoryPublished: Boolean = false,
    isDirectoryLoading: Boolean = false,
    isDirectoryOpen: Boolean = false,
    currentNetworkName: String = "",
    currentNetworkKey: String = "",
    onOpenDirectory: () -> Unit = {},
    onCloseDirectory: () -> Unit = {},
    onPublishToDirectory: (about: String) -> Unit = {},
    onRemoveFromDirectory: () -> Unit = {},
    onRefreshDirectory: () -> Unit = {},
    onOpenChat: (nick: String, pubkey: String) -> Unit,
    onStartCall: (nickOrPubkey: String) -> Unit,
    onAddContact: (nick: String, addr: String, initialMessage: String) -> Unit,
    onDeleteContact: (pubkey: String) -> Unit,
    modifier: Modifier = Modifier
) {
    var showMyQrDialog by remember { mutableStateOf(false) }
    var showAddContactDialog by remember { mutableStateOf(false) }
    var newContactNick by remember { mutableStateOf("") }
    var newContactAddr by remember { mutableStateOf("") }
    val defaultGreeting = stringResource(R.string.initial_greeting)
    var initialGreetingMessage by remember { mutableStateOf(defaultGreeting) }
    var sendGreeting by remember { mutableStateOf(true) }
    var contactToDelete by remember { mutableStateOf<EnrichedContactItem?>(null) }

    val qrScannerLauncher = rememberLauncherForActivityResult(
        contract = ScanContract()
    ) { result ->
        if (result.contents != null) {
            val raw = result.contents
            val parsed = QrCodeUtils.parseContactUri(raw)
            if (parsed != null) {
                newContactAddr = parsed.address
                if (!parsed.name.isNullOrBlank()) {
                    newContactNick = parsed.name
                }
            } else {
                newContactAddr = raw.trim()
            }
            showAddContactDialog = true
        }
    }

    val qrPromptUser = stringResource(R.string.qr_scan_prompt_user)
    val launchQrScanner = {
        val options = ScanOptions().apply {
            setPrompt(qrPromptUser)
            setBeepEnabled(true)
            setOrientationLocked(true)
            setCaptureActivity(org.nostr.golded.ui.components.PortraitCaptureActivity::class.java)
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setCameraId(0)
        }
        qrScannerLauncher.launch(options)
    }

    // Combine contacts and chat dialogs, enrich with messages, and sort
    val enrichedContacts = remember(contacts, chatDialogs) {
        val items = mutableListOf<EnrichedContactItem>()
        val seenPubkeys = mutableSetOf<String>()

        // Pre-index chatDialogs by pubkey, npub, and clean nickname for O(1) matching
        val dialogByPK = HashMap<String, ChatDialogModel>(chatDialogs.size * 2)
        val dialogByNpub = HashMap<String, ChatDialogModel>(chatDialogs.size * 2)
        val dialogByNick = HashMap<String, ChatDialogModel>(chatDialogs.size * 2)

        for (d in chatDialogs) {
            val dPK = d.peerPK.lowercase().trim()
            val dNpub = d.peerNpub.lowercase().trim()
            val cleanDNick = stripDisambig(d.peerNick).lowercase()

            if (dPK.isNotEmpty() && !dialogByPK.containsKey(dPK)) {
                dialogByPK[dPK] = d
            }
            if (dNpub.isNotEmpty() && !dialogByNpub.containsKey(dNpub)) {
                dialogByNpub[dNpub] = d
            }
            if (cleanDNick.isNotEmpty() && !dialogByNick.containsKey(cleanDNick)) {
                dialogByNick[cleanDNick] = d
            }
        }

        // Pre-index contacts for fast lookup in step 2
        val contactPKs = HashSet<String>(contacts.size * 2)
        val contactNpubs = HashSet<String>(contacts.size * 2)
        val contactNicks = HashSet<String>(contacts.size * 2)

        // 1. Process explicit contacts
        for (c in contacts) {
            val lowerPK = c.pubkey.lowercase().trim()
            val lowerNpub = c.npub.lowercase().trim()
            val cleanCNick = stripDisambig(c.nick)
            val cleanCNickLow = cleanCNick.lowercase()

            if (cleanCNick.equals("anonymous", ignoreCase = true) || cleanCNick.equals("anon", ignoreCase = true) || lowerPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1") {
                continue
            }
            if (lowerPK.isNotEmpty()) {
                seenPubkeys.add(lowerPK)
                contactPKs.add(lowerPK)
            }
            if (lowerNpub.isNotEmpty()) {
                seenPubkeys.add(lowerNpub)
                contactNpubs.add(lowerNpub)
            }
            if (cleanCNickLow.isNotEmpty()) {
                contactNicks.add(cleanCNickLow)
            }

            // O(1) Dialog lookup
            var dialog: ChatDialogModel? = null
            if (lowerPK.isNotEmpty()) {
                dialog = dialogByPK[lowerPK] ?: dialogByNpub[lowerPK]
            }
            if (dialog == null && lowerNpub.isNotEmpty()) {
                dialog = dialogByNpub[lowerNpub] ?: dialogByPK[lowerNpub]
            }
            if (dialog == null && cleanCNickLow.isNotEmpty()) {
                dialog = dialogByNick[cleanCNickLow]
            }
            // Fallback for short prefix pubkeys if length < 64
            if (dialog == null && lowerPK.length in 8..63) {
                dialog = chatDialogs.firstOrNull { d ->
                    val dpk = d.peerPK.lowercase().trim()
                    dpk.isNotEmpty() && (dpk.startsWith(lowerPK) || lowerPK.startsWith(dpk))
                }
            }

            if (dialog != null) {
                if (dialog.peerPK.isNotBlank()) seenPubkeys.add(dialog.peerPK.lowercase().trim())
                if (dialog.peerNpub.isNotBlank()) seenPubkeys.add(dialog.peerNpub.lowercase().trim())
            }

            val hasMsg = dialog != null && dialog.lastMessage.isNotBlank()
            val lastMsg = if (hasMsg) dialog!!.lastMessage else null
            val lastTime = if (hasMsg) dialog!!.lastMessageTime else null
            val ts = if (hasMsg) dialog!!.ts else 0L
            val unread = dialog?.unreadCount ?: 0

            val status = when {
                dialog != null && dialog.status == "ONLINE" -> "ONLINE"
                c.status == "ONLINE" -> "ONLINE"
                dialog != null && dialog.status == "AWAY" -> "AWAY"
                c.status == "AWAY" -> "AWAY"
                else -> "OFFLINE"
            }

            // Effective pubkey: prefer verified 64-hex key from dialog, then contact's pubkey, then npub
            val effectivePubkey = when {
                dialog != null && dialog.peerPK.trim().length == 64 -> dialog.peerPK.trim().lowercase()
                c.pubkey.trim().length == 64 -> c.pubkey.trim().lowercase()
                dialog != null && dialog.peerPK.isNotBlank() -> dialog.peerPK.trim()
                c.pubkey.isNotBlank() -> c.pubkey.trim()
                dialog != null && dialog.peerNpub.isNotBlank() -> dialog.peerNpub.trim()
                c.npub.isNotBlank() -> c.npub.trim()
                else -> ""
            }

            items.add(
                EnrichedContactItem(
                    nick = c.nick,
                    pubkey = effectivePubkey,
                    status = status,
                    label = c.label,
                    lastMessage = lastMsg,
                    lastMessageTime = lastTime,
                    lastMessageTS = ts,
                    unreadCount = unread,
                    isExplicitContact = true
                )
            )
        }

        // 2. Also include any chat dialog peers who might not be in contacts list yet
        for (d in chatDialogs) {
            val lowerPK = d.peerPK.lowercase().trim()
            val lowerNpub = d.peerNpub.lowercase().trim()
            val cleanDNick = stripDisambig(d.peerNick)
            val cleanDNickLow = cleanDNick.lowercase()

            if (cleanDNick.equals("anonymous", ignoreCase = true) || cleanDNick.equals("anon", ignoreCase = true) || lowerPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1") {
                continue
            }

            // O(1) Check if this dialog corresponds to any known contact
            val isAlreadyContact = (lowerPK.isNotEmpty() && contactPKs.contains(lowerPK)) ||
                (lowerNpub.isNotEmpty() && contactNpubs.contains(lowerNpub)) ||
                (cleanDNickLow.isNotEmpty() && contactNicks.contains(cleanDNickLow))

            if (isAlreadyContact) {
                // Already represented by explicit contact in step 1!
                continue
            }

            val matched = (lowerPK.isNotEmpty() && seenPubkeys.contains(lowerPK)) ||
                (lowerNpub.isNotEmpty() && seenPubkeys.contains(lowerNpub))

            if (!matched && (d.peerPK.isNotBlank() || d.peerNick.isNotBlank())) {
                val hasMsg = d.lastMessage.isNotBlank()
                if (!hasMsg) {
                    continue
                }
                var dispNick = d.peerNick
                if (dispNick.isBlank() || dispNick == d.peerPK || dispNick.length == 64 || dispNick.startsWith("npub1")) {
                    dispNick = if (d.peerNpub.isNotBlank()) d.peerNpub.take(12) + "..." else if (d.peerPK.isNotBlank()) d.peerPK.take(8) else "Peer"
                }
                val effectivePubkey = when {
                    d.peerPK.trim().length == 64 -> d.peerPK.trim().lowercase()
                    d.peerPK.isNotBlank() -> d.peerPK.trim()
                    d.peerNpub.isNotBlank() -> d.peerNpub.trim()
                    else -> ""
                }
                items.add(
                    EnrichedContactItem(
                        nick = dispNick,
                        pubkey = effectivePubkey,
                        status = d.status,
                        label = "",
                        lastMessage = if (hasMsg) d.lastMessage else null,
                        lastMessageTime = if (hasMsg) d.lastMessageTime else null,
                        lastMessageTS = if (hasMsg) d.ts else 0L,
                        unreadCount = d.unreadCount,
                        isExplicitContact = true
                    )
                )
                if (lowerPK.isNotEmpty()) seenPubkeys.add(lowerPK)
                if (lowerNpub.isNotEmpty()) seenPubkeys.add(lowerNpub)
            }
        }

        // Disambiguate duplicate nicknames with pubkey prefix
        val nickCounts = items.groupingBy { it.nick.lowercase().trim() }.eachCount()
        val disambiguated = items.map { item ->
            val low = item.nick.lowercase().trim()
            if ((nickCounts[low] ?: 0) > 1 && item.pubkey.length >= 6 && !item.nick.endsWith(")")) {
                item.copy(nick = "${item.nick} (${item.pubkey.take(6)})")
            } else {
                item
            }
        }.toMutableList()

        // 3. Sorting requirements:
        //    1) Active chats with messages first (descending by last message time)
        //    2) For contacts with equal time (or no messages): online / offline, then alphabetical
        disambiguated.sortWith(
            Comparator { a, b ->
                val hasMsgA = a.lastMessageTS > 0L
                val hasMsgB = b.lastMessageTS > 0L

                // 1. Conversations with messages always take precedence over empty contacts
                if (hasMsgA && !hasMsgB) return@Comparator -1
                if (!hasMsgA && hasMsgB) return@Comparator 1

                // 2. If both have messages, latest message comes first
                if (hasMsgA && hasMsgB) {
                    if (a.lastMessageTS != b.lastMessageTS) {
                        return@Comparator b.lastMessageTS.compareTo(a.lastMessageTS)
                    }
                }

                // 3. Online status
                val rankA = when (a.status.uppercase()) {
                    "ONLINE" -> 0
                    "AWAY" -> 1
                    else -> 2 // OFFLINE
                }
                val rankB = when (b.status.uppercase()) {
                    "ONLINE" -> 0
                    "AWAY" -> 1
                    else -> 2 // OFFLINE
                }
                if (rankA != rankB) {
                    return@Comparator rankA.compareTo(rankB)
                }

                // 4. Alphabetical by nickname
                a.nick.compareTo(b.nick, ignoreCase = true)
            }
        )

        disambiguated
    }

    // Filter by search query
    val filteredContacts = remember(enrichedContacts, searchQuery) {
        if (searchQuery.isBlank()) {
            enrichedContacts
        } else {
            val q = searchQuery.trim()
            enrichedContacts.filter { item ->
                item.nick.contains(q, ignoreCase = true) ||
                item.pubkey.contains(q, ignoreCase = true) ||
                item.label.contains(q, ignoreCase = true) ||
                (item.lastMessage != null && item.lastMessage.contains(q, ignoreCase = true))
            }
        }
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
    ) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(horizontal = 16.dp, vertical = 12.dp)
        ) {
            // Header Row
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(
                    text = stringResource(R.string.contacts_count_format, filteredContacts.size),
                    fontSize = 15.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    color = GoldPrimary
                )

                Row(verticalAlignment = Alignment.CenterVertically) {
                    IconButton(
                        onClick = { showMyQrDialog = true },
                        modifier = Modifier.size(36.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.QrCode,
                            contentDescription = stringResource(R.string.qr_profile_title),
                            tint = GoldPrimary
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.height(10.dp))

            if (filteredContacts.isEmpty()) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(bottom = 60.dp),
                    contentAlignment = Alignment.Center
                ) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center
                    ) {
                        Text(
                            text = if (searchQuery.isNotBlank()) "🔍" else "👥",
                            fontSize = 42.sp
                        )
                        Spacer(modifier = Modifier.height(10.dp))
                        Text(
                            text = if (searchQuery.isNotBlank()) stringResource(R.string.nothing_found) else stringResource(R.string.contacts_empty_title),
                            fontSize = 16.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            color = GoldPrimary
                        )
                        Spacer(modifier = Modifier.height(6.dp))
                        Text(
                            text = if (searchQuery.isNotBlank())
                                stringResource(R.string.contacts_no_match, searchQuery)
                            else
                                stringResource(R.string.contacts_empty_hint),
                            fontSize = 12.sp,
                            fontFamily = FontFamily.Monospace,
                            color = TextMuted,
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center
                        )
                    }
                }
            } else {
                LazyColumn(
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                    contentPadding = PaddingValues(bottom = 80.dp),
                    modifier = Modifier.fillMaxSize()
                ) {
                    itemsIndexed(
                        items = filteredContacts,
                        key = { index, item -> "${item.pubkey}_${item.nick}_$index" }
                    ) { _, item ->
                        val statusColor = when (item.status) {
                            "ONLINE" -> NeonEmerald
                            "AWAY" -> GoldSecondary
                            else -> TextMuted
                        }

                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(SurfaceDark)
                                .clickable {
                                    val cleanNick = stripDisambig(item.nick)
                                    onOpenChat(cleanNick.ifBlank { item.nick }, item.pubkey.trim().lowercase())
                                }
                                .padding(12.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            // Avatar with presence indicator ring
                            Box(
                                modifier = Modifier
                                    .size(42.dp)
                                    .clip(CircleShape)
                                    .background(SurfaceCard)
                                    .border(
                                        1.5.dp,
                                        when (item.status) {
                                            "ONLINE" -> NeonEmerald
                                            "AWAY" -> GoldSecondary
                                            else -> GoldPrimary.copy(alpha = 0.35f)
                                        },
                                        CircleShape
                                    ),
                                contentAlignment = Alignment.Center
                            ) {
                                Text(
                                    text = item.nick.take(2).uppercase(),
                                    color = if (item.status == "ONLINE") NeonEmerald else GoldPrimary,
                                    fontWeight = FontWeight.Bold,
                                    fontSize = 14.sp,
                                    fontFamily = FontFamily.Monospace
                                )
                            }

                            Spacer(modifier = Modifier.width(12.dp))

                            // Contact info + message preview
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
                                            text = item.nick,
                                            fontWeight = FontWeight.Bold,
                                            color = TextPrimary,
                                            fontSize = 14.sp,
                                            fontFamily = FontFamily.Monospace,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis
                                        )
                                        Spacer(modifier = Modifier.width(6.dp))
                                        // Status dot
                                        Box(
                                            modifier = Modifier
                                                .size(7.dp)
                                                .clip(CircleShape)
                                                .background(statusColor)
                                        )
                                    }

                                    // Timestamp of last message (if any)
                                    val displayDateTime = remember(item.lastMessageTS, item.lastMessageTime) {
                                        if (item.lastMessageTS > 0L) {
                                            java.text.SimpleDateFormat("dd.MM.yy HH:mm", java.util.Locale.getDefault())
                                                .format(java.util.Date(item.lastMessageTS * 1000L))
                                        } else {
                                            item.lastMessageTime
                                        }
                                    }
                                    if (!displayDateTime.isNullOrBlank()) {
                                        Spacer(modifier = Modifier.width(6.dp))
                                        Text(
                                            text = displayDateTime,
                                            fontSize = 10.5.sp,
                                            fontFamily = FontFamily.Monospace,
                                            color = TextMuted
                                        )
                                    }
                                }

                                Spacer(modifier = Modifier.height(3.dp))

                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    if (item.lastMessage != null) {
                                        Text(
                                            text = item.lastMessage,
                                            fontSize = 12.sp,
                                            color = TextSecondary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f, fill = false)
                                        )
                                    } else {
                                        Text(
                                            text = when {
                                                item.status == "ONLINE" -> stringResource(R.string.status_online)
                                                item.status == "AWAY" -> stringResource(R.string.status_away)
                                                item.label.isNotBlank() -> item.label
                                                else -> stringResource(R.string.status_offline)
                                            },
                                            fontSize = 11.sp,
                                            fontFamily = FontFamily.Monospace,
                                            color = statusColor
                                        )
                                    }

                                    if (item.unreadCount > 0) {
                                        Spacer(modifier = Modifier.width(8.dp))
                                        Box(
                                            modifier = Modifier
                                                .clip(CircleShape)
                                                .background(GoldPrimary)
                                                .padding(horizontal = 7.dp, vertical = 2.dp)
                                        ) {
                                            Text(
                                                text = "${item.unreadCount}",
                                                fontSize = 10.sp,
                                                fontWeight = FontWeight.Bold,
                                                color = BackgroundDark
                                            )
                                        }
                                    }
                                }
                            }

                            Spacer(modifier = Modifier.width(8.dp))

                            // Call button
                            Box(
                                modifier = Modifier
                                    .size(34.dp)
                                    .clip(CircleShape)
                                    .background(NeonEmerald.copy(alpha = 0.15f))
                                    .border(1.dp, NeonEmerald.copy(alpha = 0.45f), CircleShape)
                                    .clickable { onStartCall(item.pubkey.ifBlank { item.nick }) },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Call,
                                    contentDescription = stringResource(R.string.call),
                                    tint = NeonEmerald,
                                    modifier = Modifier.size(17.dp)
                                )
                            }

                            Spacer(modifier = Modifier.width(8.dp))

                            // Delete button (prominent and available for every contact or chat dialog)
                            Box(
                                modifier = Modifier
                                    .size(34.dp)
                                    .clip(CircleShape)
                                    .background(HangupRed.copy(alpha = 0.15f))
                                    .border(1.dp, HangupRed.copy(alpha = 0.5f), CircleShape)
                                    .clickable { contactToDelete = item },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Delete,
                                    contentDescription = stringResource(R.string.delete_contact),
                                    tint = HangupRed,
                                    modifier = Modifier.size(17.dp)
                                )
                            }
                        }
                    }
                }
            }
        }

        // Floating Action Button to Add Contact
        FloatingActionButton(
            onClick = { showAddContactDialog = true },
            containerColor = GoldPrimary,
            contentColor = BackgroundDark,
            shape = CircleShape,
            modifier = Modifier
                .align(Alignment.BottomEnd)
                .padding(24.dp)
                .size(56.dp)
        ) {
            Icon(
                imageVector = Icons.Default.PersonAdd,
                contentDescription = stringResource(R.string.new_contact_title)
            )
        }

        // My QR Code Dialog
        if (showMyQrDialog) {
            QrCodeDialog(
                title = stringResource(R.string.qr_profile_title),
                nickname = myNick,
                address = myNpub.ifBlank { myNick },
                onDismiss = { showMyQrDialog = false }
            )
        }

        // Add Contact / New Chat Dialog
        if (showAddContactDialog) {
            val rawAddrCandidate = newContactAddr.trim().ifBlank {
                val nickCandidate = newContactNick.trim()
                if (nickCandidate.startsWith("npub1", ignoreCase = true) || nickCandidate.length == 64 || nickCandidate.startsWith("voq:", ignoreCase = true) || nickCandidate.startsWith("ngold:", ignoreCase = true) || nickCandidate.startsWith("nostr:", ignoreCase = true)) {
                    nickCandidate
                } else {
                    ""
                }
            }
            val canSubmit = rawAddrCandidate.isNotBlank()

            AlertDialog(
                onDismissRequest = { showAddContactDialog = false },
                containerColor = SurfaceCard,
                title = { Text(stringResource(R.string.new_contact_title), color = GoldPrimary, fontWeight = FontWeight.Bold) },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        OutlinedTextField(
                            value = newContactAddr,
                            onValueChange = { newContactAddr = it },
                            label = { Text(stringResource(R.string.contact_pubkey_label)) },
                            placeholder = { Text(stringResource(R.string.contact_pubkey_placeholder), color = TextMuted) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            trailingIcon = {
                                IconButton(onClick = { launchQrScanner() }) {
                                    Icon(
                                        imageVector = Icons.Default.QrCodeScanner,
                                        contentDescription = stringResource(R.string.contact_scan_qr),
                                        tint = GoldPrimary
                                    )
                                }
                            },
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                unfocusedBorderColor = SurfaceCardBorder,
                                focusedTextColor = TextPrimary,
                                unfocusedTextColor = TextPrimary
                            )
                        )

                        OutlinedTextField(
                            value = newContactNick,
                            onValueChange = { newContactNick = it },
                            label = { Text(stringResource(R.string.contact_nick_label)) },
                            placeholder = { Text(stringResource(R.string.contact_nick_placeholder), color = TextMuted) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedBorderColor = GoldPrimary,
                                unfocusedBorderColor = SurfaceCardBorder,
                                focusedTextColor = TextPrimary,
                                unfocusedTextColor = TextPrimary
                            )
                        )

                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { sendGreeting = !sendGreeting }
                                .padding(vertical = 2.dp)
                        ) {
                            Checkbox(
                                checked = sendGreeting,
                                onCheckedChange = { sendGreeting = it },
                                colors = CheckboxDefaults.colors(
                                    checkedColor = GoldPrimary,
                                    uncheckedColor = TextMuted,
                                    checkmarkColor = BackgroundDark
                                )
                            )
                            Spacer(modifier = Modifier.width(4.dp))
                            Text(
                                text = stringResource(R.string.send_greeting_checkbox),
                                fontSize = 12.5.sp,
                                color = TextPrimary
                            )
                        }

                        if (sendGreeting) {
                            OutlinedTextField(
                                value = initialGreetingMessage,
                                onValueChange = { initialGreetingMessage = it },
                                label = { Text(stringResource(R.string.default_greeting_label)) },
                                singleLine = true,
                                modifier = Modifier.fillMaxWidth(),
                                colors = OutlinedTextFieldDefaults.colors(
                                    focusedBorderColor = GoldPrimary,
                                    unfocusedBorderColor = SurfaceCardBorder,
                                    focusedTextColor = TextPrimary,
                                    unfocusedTextColor = TextPrimary
                                )
                            )
                        }
                    }
                },
                confirmButton = {
                    Button(
                        onClick = {
                            if (canSubmit) {
                                val rawNick = if (newContactAddr.isNotBlank()) newContactNick.trim() else ""
                                val cleanAddr = QrCodeUtils.parseNpubUri(rawAddrCandidate) ?: rawAddrCandidate
                                val effectiveNick = if (rawNick.isNotBlank()) {
                                    rawNick
                                } else if (cleanAddr.startsWith("npub1", ignoreCase = true) && cleanAddr.length > 12) {
                                    cleanAddr.take(12) + "..."
                                } else if (cleanAddr.length >= 8) {
                                    cleanAddr.take(8)
                                } else {
                                    "Peer"
                                }
                                val greeting = if (sendGreeting) initialGreetingMessage.trim().ifBlank { defaultGreeting } else ""
                                onAddContact(effectiveNick, cleanAddr, greeting)

                                newContactNick = ""
                                newContactAddr = ""
                                initialGreetingMessage = defaultGreeting
                                sendGreeting = true
                                showAddContactDialog = false
                            }
                        },
                        enabled = canSubmit,
                        colors = ButtonDefaults.buttonColors(
                            containerColor = GoldPrimary,
                            contentColor = BackgroundDark,
                            disabledContainerColor = GoldPrimary.copy(alpha = 0.3f),
                            disabledContentColor = BackgroundDark.copy(alpha = 0.5f)
                        )
                    ) {
                        Text(stringResource(R.string.add_and_start_chat), color = BackgroundDark, fontWeight = FontWeight.Bold)
                    }
                },
                dismissButton = {
                    TextButton(onClick = {
                        showAddContactDialog = false
                        newContactNick = ""
                        newContactAddr = ""
                    }) {
                        Text(stringResource(R.string.cancel), color = TextMuted)
                    }
                }
            )
        }

        // Delete Contact Confirmation Dialog
        contactToDelete?.let { target ->
            val cleanNick = stripDisambig(target.nick)
            AlertDialog(
                onDismissRequest = { contactToDelete = null },
                containerColor = SurfaceCard,
                title = { Text(stringResource(R.string.delete_contact_confirm_title), color = GoldPrimary, fontWeight = FontWeight.Bold) },
                text = {
                    Text(
                        stringResource(R.string.delete_contact_confirm_format, target.nick),
                        color = TextPrimary,
                        fontSize = 13.sp
                    )
                },
                confirmButton = {
                    Button(
                        onClick = {
                            val targetKey = target.pubkey.ifBlank { cleanNick }
                            onDeleteContact(targetKey)
                            if (target.pubkey.isNotBlank() && cleanNick.isNotBlank() && target.pubkey != cleanNick) {
                                onDeleteContact(cleanNick)
                            }
                            contactToDelete = null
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
                    TextButton(onClick = { contactToDelete = null }) {
                        Text(stringResource(R.string.cancel), color = TextMuted)
                    }
                }
            )
        }
    }
}
