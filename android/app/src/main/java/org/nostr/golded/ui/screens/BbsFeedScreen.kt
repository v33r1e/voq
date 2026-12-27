package org.nostr.golded.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.CutCornerShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.ChatBubbleOutline
import androidx.compose.material.icons.filled.Share
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.DialogProperties
import org.nostr.golded.R
import org.nostr.golded.theme.*
import org.nostr.golded.viewmodel.AreaModel
import org.nostr.golded.viewmodel.BlockedUserModel
import org.nostr.golded.viewmodel.MessageModel
import org.nostr.golded.ui.components.AuthorBanDialog

import androidx.compose.animation.*
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.spring
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.TextStyle
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Search
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.input.pointer.pointerInput
import kotlinx.coroutines.launch
import kotlin.math.roundToInt

@Composable
fun BbsFeedScreen(
    listState: LazyListState = rememberLazyListState(),
    areas: List<AreaModel>,
    selectedArea: String,
    messages: List<MessageModel>,
    searchQuery: String = "",
    timeFilter: String = "all",
    filterUnreadOnly: Boolean = false,
    filterOwnOnly: Boolean = false,
    sortMode: String = "activity",
    selectedMessageId: String? = null,
    onSelectArea: (String) -> Unit,
    onSelectMessage: (MessageModel) -> Unit,
    onToggleFold: (String) -> Unit = {},
    onCreateArea: (String, String) -> Unit = { _, _ -> },
    onOpenGroupChat: () -> Unit = {},
    onOpenChatWithAuthor: ((nick: String, pubkey: String) -> Unit)? = null,
    isKnownPeer: ((pubkey: String) -> Boolean)? = null,
    onRetryMessage: ((msgId: String) -> Unit)? = null,
    onComposeClick: () -> Unit,
    onSetTimeFilter: (String) -> Unit = {},
    onToggleFilterUnread: () -> Unit = {},
    onToggleFilterOwn: () -> Unit = {},
    onSetSortMode: (String) -> Unit = {},
    onPurgeMessages: ((area: String, days: Int, keepOwn: Boolean) -> Unit)? = null,
    onPinMessage: ((area: String, msgId: String) -> Unit)? = null,
    onUnpinMessage: ((area: String) -> Unit)? = null,
    isAreaModerator: Boolean = false,
    onBlockAuthor: ((pubkey: String, nick: String, reason: String, asModerator: Boolean) -> Unit)? = null,
    onUnblockAuthor: ((pubkey: String) -> Unit)? = null,
    blockedUsers: List<BlockedUserModel> = emptyList(),
    networkName: String = "Public",
    isTorConnected: Boolean = false,
    isTorRunning: Boolean = false,
    currentProfile: String? = null,
    isSearchOpen: Boolean = false,
    onSearchQueryChange: (String) -> Unit = {},
    onSearchClose: () -> Unit = {},
    onNetworkClick: () -> Unit = {},
    onProfileClick: () -> Unit = {},
    onSearchClick: () -> Unit = {},
    onRefreshClick: () -> Unit = {},
    modifier: Modifier = Modifier
) {
    var showAreaPickerModal by remember { mutableStateOf(false) }
    var showCreateAreaDialog by remember { mutableStateOf(false) }
    var showPurgeModal by remember { mutableStateOf(false) }
    var authorToBan by remember { mutableStateOf<MessageModel?>(null) }

    val unreadSessionKeptIds = remember { mutableStateListOf<String>() }

    var prevArea by remember { mutableStateOf(selectedArea) }
    LaunchedEffect(selectedArea) {
        if (prevArea != selectedArea) {
            prevArea = selectedArea
            listState.scrollToItem(0)
        }
    }

    LaunchedEffect(selectedArea, filterUnreadOnly) {
        unreadSessionKeptIds.clear()
    }

    LaunchedEffect(selectedMessageId) {
        if (selectedMessageId != null && filterUnreadOnly && !unreadSessionKeptIds.contains(selectedMessageId)) {
            unreadSessionKeptIds.add(selectedMessageId)
        }
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
    ) {
        val coroutineScope = rememberCoroutineScope()
        var isHeaderCollapsed by remember { mutableStateOf(false) }

        val nestedScrollConnection = remember {
            object : NestedScrollConnection {
                override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                    if (available.y < -10f) {
                        isHeaderCollapsed = true
                    } else if (available.y > 10f) {
                        isHeaderCollapsed = false
                    }
                    return Offset.Zero
                }
            }
        }

        LaunchedEffect(listState) {
            snapshotFlow { listState.firstVisibleItemIndex == 0 && listState.firstVisibleItemScrollOffset < 15 }
                .collect { isAtTop ->
                    if (isAtTop) {
                        isHeaderCollapsed = false
                    }
                }
        }

        val effectivelyCollapsed = isHeaderCollapsed && !isSearchOpen && searchQuery.isEmpty()

        Column(
            modifier = Modifier
                .fillMaxSize()
                .nestedScroll(nestedScrollConnection)
        ) {
            // Collapsed Compact Header (Concept 3: 1 single row when scrolling down)
            AnimatedVisibility(
                visible = effectivelyCollapsed,
                enter = fadeIn() + expandVertically(),
                exit = fadeOut() + shrinkVertically()
            ) {
                Surface(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(40.dp),
                    color = SurfaceDark,
                    tonalElevation = 3.dp,
                    shadowElevation = 2.dp
                ) {
                    val currentAreaModel = areas.firstOrNull { it.name == selectedArea }
                    val displayAreaName = if (areas.isEmpty() || selectedArea.isBlank() || selectedArea == "NETMAIL") stringResource(R.string.no_conferences_count) else selectedArea

                    Row(
                        modifier = Modifier
                            .fillMaxSize()
                            .clickable {
                                coroutineScope.launch {
                                    listState.animateScrollToItem(0)
                                    isHeaderCollapsed = false
                                }
                            }
                            .padding(horizontal = 14.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier.weight(1f, fill = false)
                        ) {
                            Text(
                                text = "↑",
                                fontSize = 16.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary
                            )
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(
                                text = "⚡ $displayAreaName",
                                fontSize = 13.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = GoldPrimary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.clickable { showAreaPickerModal = true }
                            )
                            if (currentAreaModel != null && currentAreaModel.unreadCount > 0) {
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    text = "· ${currentAreaModel.unreadCount} ${stringResource(R.string.filter_new)}",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = Color(0xFFEF4444)
                                )
                            }
                        }

                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            if (areas.isNotEmpty() && selectedArea.isNotBlank() && selectedArea != "NETMAIL") {
                                Box(
                                    modifier = Modifier
                                        .size(28.dp)
                                        .clip(CircleShape)
                                        .background(GoldPrimary.copy(alpha = 0.15f))
                                        .clickable { onOpenGroupChat() },
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text("💬", fontSize = 13.sp)
                                }
                            }
                            Box(
                                modifier = Modifier
                                    .size(28.dp)
                                    .clip(CircleShape)
                                    .background(SurfaceCard)
                                    .clickable { onSearchClick() },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Search,
                                    contentDescription = stringResource(R.string.search_messages),
                                    tint = GoldPrimary,
                                    modifier = Modifier.size(15.dp)
                                )
                            }
                        }
                    }
                }
            }

            // Expanded Header (Concept 3: 2 clean streamlined rows when at top or scrolling up)
            AnimatedVisibility(
                visible = !effectivelyCollapsed,
                enter = fadeIn() + expandVertically(),
                exit = fadeOut() + shrinkVertically()
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(SurfaceDark.copy(alpha = 0.4f))
                ) {
                    val currentAreaModel = areas.firstOrNull { it.name == selectedArea }
                    val displayAreaName = if (areas.isEmpty() || selectedArea.isBlank() || selectedArea == "NETMAIL") stringResource(R.string.no_conferences_count) else selectedArea
                    val shortNetName = when {
                        networkName.isBlank() || networkName == "Public Nostr BBS" || networkName == "Public" -> "PUBLIC"
                        networkName.length > 10 -> networkName.take(9).uppercase() + "…"
                        else -> networkName.uppercase()
                    }

                    // Row 1: Unified [ NET ] > [ ⚡ AREA (N) ▾ ] Breadcrumb + Quick Actions [💬] [🔍] [👤]
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 14.dp, vertical = 6.dp),
                        horizontalArrangement = Arrangement.Start,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Box(
                            modifier = Modifier.weight(1f),
                            contentAlignment = Alignment.CenterStart
                        ) {
                            // Unified Terminal Breadcrumb: [ ● NET ] > [ ⚡ AREA (N) ▾ ]
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(SurfaceCard)
                                    .border(
                                        width = 1.dp,
                                        color = GoldPrimary.copy(alpha = 0.75f),
                                        shape = RoundedCornerShape(8.dp)
                                    ),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                            // Network segment
                            Row(
                                modifier = Modifier
                                    .clickable { onNetworkClick() }
                                    .padding(start = 9.dp, end = 6.dp, top = 7.dp, bottom = 7.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(6.dp)
                                        .clip(CircleShape)
                                        .background(if (isTorConnected) TorGreen else GoldSecondary)
                                )
                                Spacer(modifier = Modifier.width(5.dp))
                                Text(
                                    text = shortNetName,
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = if (shortNetName != "PUBLIC") NeonEmerald else TextSecondary,
                                    maxLines = 1
                                )
                            }

                            Text(
                                text = "›",
                                fontSize = 13.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = TextMuted
                            )

                            // Conference segment
                            Row(
                                modifier = Modifier
                                    .weight(1f, fill = false)
                                    .clickable { showAreaPickerModal = true }
                                    .padding(start = 6.dp, end = 8.dp, top = 7.dp, bottom = 7.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = "⚡ $displayAreaName",
                                    fontSize = 13.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f, fill = false)
                                )
                                if (currentAreaModel != null && currentAreaModel.unreadCount > 0) {
                                    Spacer(modifier = Modifier.width(5.dp))
                                    Box(
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(4.dp))
                                            .background(AccentCrimson)
                                            .padding(horizontal = 5.dp, vertical = 1.dp)
                                    ) {
                                        Text(
                                            text = "${currentAreaModel.unreadCount}",
                                            fontSize = 10.sp,
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = FontWeight.Bold,
                                            color = Color.White
                                        )
                                    }
                                }
                                Spacer(modifier = Modifier.width(3.dp))
                                Icon(
                                    imageVector = Icons.Default.ArrowDropDown,
                                    contentDescription = stringResource(R.string.conferences_title),
                                    tint = GoldPrimary,
                                    modifier = Modifier.size(16.dp)
                                )
                            }
                            }
                        }

                        Spacer(modifier = Modifier.width(8.dp))

                        // Right Group: [🔗 Share] [💬] [🔍] [Profile]
                        val feedContext = androidx.compose.ui.platform.LocalContext.current
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            // Share Echo Conference Link Button
                            if (areas.isNotEmpty() && selectedArea.isNotBlank() && selectedArea != "NETMAIL") {
                                Box(
                                    modifier = Modifier
                                        .size(32.dp)
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(SurfaceDark)
                                        .border(1.dp, GoldPrimary.copy(alpha = 0.6f), RoundedCornerShape(8.dp))
                                        .clickable {
                                            org.nostr.golded.util.DeepLinkShareHelper.share(
                                                context = feedContext,
                                                kind = "echo",
                                                targetId = selectedArea
                                            )
                                        },
                                    contentAlignment = Alignment.Center
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.Share,
                                        contentDescription = stringResource(R.string.deeplink_share_link),
                                        tint = GoldPrimary,
                                        modifier = Modifier.size(15.dp)
                                    )
                                }
                            }

                            // Quick "💬" Chat Button
                            if (areas.isNotEmpty() && selectedArea.isNotBlank() && selectedArea != "NETMAIL") {
                                Box(
                                    modifier = Modifier
                                        .size(32.dp)
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(SurfaceDark)
                                        .border(1.dp, GoldPrimary.copy(alpha = 0.6f), RoundedCornerShape(8.dp))
                                        .clickable { onOpenGroupChat() },
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text(text = "💬", fontSize = 13.sp)
                                }
                            }

                            // Search Toggle
                            val isSearchActive = isSearchOpen || searchQuery.isNotEmpty()
                            Box(
                                modifier = Modifier
                                    .size(32.dp)
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (isSearchActive) GoldPrimary.copy(alpha = 0.25f) else SurfaceCard)
                                    .border(
                                        1.dp,
                                        if (isSearchActive) GoldPrimary else SurfaceCardBorder,
                                        RoundedCornerShape(10.dp)
                                    )
                                    .clickable { onSearchClick() },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Default.Search,
                                    contentDescription = stringResource(R.string.search_messages),
                                    tint = if (isSearchActive) GoldPrimary else TextSecondary,
                                    modifier = Modifier.size(16.dp)
                                )
                            }

                            // Profile Avatar Pill
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(SurfaceCard)
                                    .border(1.dp, GoldPrimary.copy(alpha = 0.5f), RoundedCornerShape(12.dp))
                                    .clickable { onProfileClick() }
                                    .padding(horizontal = 6.dp, vertical = 5.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(18.dp)
                                        .clip(CircleShape)
                                        .background(GoldPrimary),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text(
                                        text = (currentProfile?.firstOrNull() ?: 'P').uppercase(),
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 10.sp,
                                        color = BackgroundDark
                                    )
                                }
                            }
                        }
                    }

                    // Animated Search Input Bar
                    AnimatedVisibility(
                        visible = isSearchOpen || searchQuery.isNotEmpty(),
                        enter = fadeIn() + expandVertically(),
                        exit = fadeOut() + shrinkVertically()
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 14.dp, vertical = 4.dp)
                                .clip(RoundedCornerShape(12.dp))
                                .background(SurfaceCard)
                                .border(1.dp, GoldPrimary, RoundedCornerShape(12.dp))
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Icon(
                                imageVector = Icons.Default.Search,
                                contentDescription = stringResource(R.string.search),
                                tint = GoldPrimary,
                                modifier = Modifier.size(16.dp)
                            )

                            Spacer(modifier = Modifier.width(6.dp))

                            Box(
                                modifier = Modifier.weight(1f),
                                contentAlignment = Alignment.CenterStart
                            ) {
                                if (searchQuery.isEmpty()) {
                                    Text(
                                        text = stringResource(R.string.search_placeholder_bbs),
                                        color = TextSecondary.copy(alpha = 0.6f),
                                        fontSize = 13.sp,
                                        fontFamily = FontFamily.SansSerif,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis
                                    )
                                }
                                BasicTextField(
                                    value = searchQuery,
                                    onValueChange = onSearchQueryChange,
                                    singleLine = true,
                                    textStyle = TextStyle(
                                        color = TextPrimary,
                                        fontSize = 13.sp,
                                        fontFamily = FontFamily.SansSerif
                                    ),
                                    cursorBrush = SolidColor(GoldPrimary),
                                    modifier = Modifier.fillMaxWidth()
                                )
                            }

                            if (searchQuery.isNotEmpty()) {
                                IconButton(
                                    onClick = { onSearchQueryChange("") },
                                    modifier = Modifier.size(24.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.Close,
                                        contentDescription = stringResource(R.string.clear_search),
                                        tint = TextSecondary,
                                        modifier = Modifier.size(14.dp)
                                    )
                                }
                            }

                            IconButton(
                                onClick = onSearchClose,
                                modifier = Modifier.size(24.dp)
                            ) {
                                Text("✕", color = GoldPrimary, fontSize = 13.sp, fontWeight = FontWeight.Bold)
                            }
                        }
                    }

                    // Row 2: Streamlined Filter Strip ([ ALL ], [ ● NEW (N) ], [ @ ME (M) ]) + Sort/Filter Menu [ 🔥 ▾ ]
                    val unreadInArea = currentAreaModel?.unreadCount ?: messages.count { it.isUnread }
                    val replyToMeInArea = currentAreaModel?.unreadReplyToMeCount ?: messages.count { it.isUnread && (it.isReplyToMe || it.unreadReplyToMeCount > 0) }
                    val isAllActive = timeFilter == "all" && !filterUnreadOnly && !filterOwnOnly
                    var sortMenuExpanded by remember { mutableStateOf(false) }

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(SurfaceDark.copy(alpha = 0.75f))
                            .drawBehind {
                                drawLine(
                                    color = SurfaceCardBorder,
                                    start = Offset(0f, size.height),
                                    end = Offset(size.width, size.height),
                                    strokeWidth = 1.dp.toPx()
                                )
                            }
                            .padding(horizontal = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween
                    ) {
                        Row(
                            modifier = Modifier.weight(1f),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            // [ ALL ]
                            Column(
                                horizontalAlignment = Alignment.CenterHorizontally,
                                modifier = Modifier
                                    .clickable {
                                        unreadSessionKeptIds.clear()
                                        onSetTimeFilter("all")
                                        if (filterUnreadOnly) onToggleFilterUnread()
                                        if (filterOwnOnly) onToggleFilterOwn()
                                    }
                                    .padding(horizontal = 6.dp, vertical = 6.dp)
                            ) {
                                Text(
                                    text = "[ ${stringResource(R.string.filter_all).uppercase()} ]",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = if (isAllActive) FontWeight.Bold else FontWeight.Medium,
                                    color = if (isAllActive) GoldPrimary else TextMuted
                                )
                                Spacer(modifier = Modifier.height(4.dp))
                                Box(
                                    modifier = Modifier
                                        .height(2.dp)
                                        .width(36.dp)
                                        .background(if (isAllActive) GoldPrimary else Color.Transparent)
                                )
                            }

                            // [ ● NEW (N) ]
                            Column(
                                horizontalAlignment = Alignment.CenterHorizontally,
                                modifier = Modifier
                                    .clickable {
                                        unreadSessionKeptIds.clear()
                                        if (filterOwnOnly) onToggleFilterOwn()
                                        onToggleFilterUnread()
                                    }
                                    .padding(horizontal = 6.dp, vertical = 6.dp)
                            ) {
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    Text(
                                        text = "[ ",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = if (filterUnreadOnly) FontWeight.Bold else FontWeight.Medium,
                                        color = if (filterUnreadOnly) GoldPrimary else TextMuted
                                    )
                                    Box(
                                        modifier = Modifier
                                            .size(6.dp)
                                            .clip(CircleShape)
                                            .background(if (unreadInArea > 0 || filterUnreadOnly) GoldPrimary else TextMuted.copy(alpha = 0.5f))
                                    )
                                    Text(
                                        text = " ${stringResource(R.string.filter_new).uppercase()}" + (if (unreadInArea > 0) " ($unreadInArea)" else "") + " ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = if (filterUnreadOnly) FontWeight.Bold else FontWeight.Medium,
                                        color = if (filterUnreadOnly) GoldPrimary else (if (unreadInArea > 0) TextPrimary else TextMuted)
                                    )
                                }
                                Spacer(modifier = Modifier.height(4.dp))
                                Box(
                                    modifier = Modifier
                                        .height(2.dp)
                                        .width(52.dp)
                                        .background(if (filterUnreadOnly) GoldPrimary else Color.Transparent)
                                )
                            }

                            // [ @ ME (M) ]
                            Column(
                                horizontalAlignment = Alignment.CenterHorizontally,
                                modifier = Modifier
                                    .clickable {
                                        unreadSessionKeptIds.clear()
                                        if (filterUnreadOnly) onToggleFilterUnread()
                                        onToggleFilterOwn()
                                    }
                                    .padding(horizontal = 6.dp, vertical = 6.dp)
                            ) {
                                Text(
                                    text = "[ @ ${stringResource(R.string.filter_mine).uppercase()}" + (if (replyToMeInArea > 0) " ($replyToMeInArea)" else "") + " ]",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = if (filterOwnOnly) FontWeight.Bold else FontWeight.Medium,
                                    color = if (filterOwnOnly) NeonCyan else (if (replyToMeInArea > 0) NeonCyan.copy(alpha = 0.85f) else TextMuted)
                                )
                                Spacer(modifier = Modifier.height(4.dp))
                                Box(
                                    modifier = Modifier
                                        .height(2.dp)
                                        .width(46.dp)
                                        .background(if (filterOwnOnly) NeonCyan else Color.Transparent)
                                )
                            }
                        }

                        // Right: Single Compact Sort & Period Dropdown [ 🔥 ▾ ] / [ 🆕 ▾ ]
                        Box {
                            val sortIcon = if (sortMode == "new_topics") "🆕" else "🔥"
                            val timeSuffix = if (timeFilter != "all") "·$timeFilter" else ""
                            Row(
                                modifier = Modifier
                                    .clip(CutCornerShape(4.dp))
                                    .background(SurfaceCard)
                                    .border(1.dp, if (timeFilter != "all" || sortMode != "activity") GoldPrimary else SurfaceCardBorder, CutCornerShape(4.dp))
                                    .clickable { sortMenuExpanded = true }
                                    .padding(horizontal = 7.dp, vertical = 4.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = "$sortIcon$timeSuffix ▾",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = if (timeFilter != "all" || sortMode != "activity") GoldPrimary else TextSecondary
                                )
                            }

                            DropdownMenu(
                                expanded = sortMenuExpanded,
                                onDismissRequest = { sortMenuExpanded = false }
                            ) {
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            text = "🔥 Active (by replies)",
                                            fontSize = 12.sp,
                                            fontWeight = if (sortMode == "activity") FontWeight.Bold else FontWeight.Normal,
                                            color = if (sortMode == "activity") GoldPrimary else TextPrimary
                                        )
                                    },
                                    onClick = {
                                        onSetSortMode("activity")
                                        sortMenuExpanded = false
                                    }
                                )
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            text = "🆕 Newest topics (by date)",
                                            fontSize = 12.sp,
                                            fontWeight = if (sortMode == "new_topics") FontWeight.Bold else FontWeight.Normal,
                                            color = if (sortMode == "new_topics") GoldPrimary else TextPrimary
                                        )
                                    },
                                    onClick = {
                                        onSetSortMode("new_topics")
                                        sortMenuExpanded = false
                                    }
                                )
                                HorizontalDivider(modifier = Modifier.padding(vertical = 4.dp), color = SurfaceCardBorder)
                                DropdownMenuItem(
                                    text = { Text(stringResource(R.string.filter_time_all), fontSize = 12.sp, fontWeight = if (timeFilter == "all") FontWeight.Bold else FontWeight.Normal) },
                                    onClick = {
                                        onSetTimeFilter("all")
                                        sortMenuExpanded = false
                                    }
                                )
                                DropdownMenuItem(
                                    text = { Text(stringResource(R.string.filter_time_1d), fontSize = 12.sp, fontWeight = if (timeFilter == "1d") FontWeight.Bold else FontWeight.Normal) },
                                    onClick = {
                                        onSetTimeFilter("1d")
                                        sortMenuExpanded = false
                                    }
                                )
                                DropdownMenuItem(
                                    text = { Text(stringResource(R.string.filter_time_2d), fontSize = 12.sp, fontWeight = if (timeFilter == "2d") FontWeight.Bold else FontWeight.Normal) },
                                    onClick = {
                                        onSetTimeFilter("2d")
                                        sortMenuExpanded = false
                                    }
                                )
                                DropdownMenuItem(
                                    text = { Text(stringResource(R.string.filter_time_7d), fontSize = 12.sp, fontWeight = if (timeFilter == "7d") FontWeight.Bold else FontWeight.Normal) },
                                    onClick = {
                                        onSetTimeFilter("7d")
                                        sortMenuExpanded = false
                                    }
                                )
                                DropdownMenuItem(
                                    text = { Text(stringResource(R.string.filter_time_30d), fontSize = 12.sp, fontWeight = if (timeFilter == "30d") FontWeight.Bold else FontWeight.Normal) },
                                    onClick = {
                                        onSetTimeFilter("30d")
                                        sortMenuExpanded = false
                                    }
                                )
                            }
                        }
                    }

                    // 1-Line Pinned Message Banner (Telegram-style pinned bar)
                    val pinnedBannerMsg = remember(messages) { messages.firstOrNull { it.isPinned } }
                    if (pinnedBannerMsg != null) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .background(NeonEmerald.copy(alpha = 0.08f))
                                .drawBehind {
                                    drawLine(
                                        color = NeonEmerald,
                                        start = Offset(0f, 0f),
                                        end = Offset(0f, size.height),
                                        strokeWidth = 3.dp.toPx()
                                    )
                                    drawLine(
                                        color = NeonEmerald.copy(alpha = 0.25f),
                                        start = Offset(0f, size.height),
                                        end = Offset(size.width, size.height),
                                        strokeWidth = 1.dp.toPx()
                                    )
                                }
                                .clickable { onSelectMessage(pinnedBannerMsg) }
                                .padding(horizontal = 12.dp, vertical = 5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                modifier = Modifier.weight(1f)
                            ) {
                                Text(
                                    text = "|| PIN // ",
                                    fontSize = 10.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Bold,
                                    color = NeonEmerald
                                )
                                Text(
                                    text = pinnedBannerMsg.subject.ifBlank { pinnedBannerMsg.body.take(60) },
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.SemiBold,
                                    color = TextPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                            Text(
                                text = "→",
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = NeonEmerald
                            )
                        }
                    }
                }
            }

            // Area Picker Modal Dialog
            if (showAreaPickerModal) {
                var areaFilter by remember { mutableStateOf("") }
                val filteredAreas = remember(areas, areaFilter) {
                    if (areaFilter.isBlank()) areas
                    else areas.filter {
                        it.name.contains(areaFilter, ignoreCase = true) ||
                        it.description.contains(areaFilter, ignoreCase = true)
                    }
                }

                AlertDialog(
                    onDismissRequest = { showAreaPickerModal = false },
                    properties = DialogProperties(usePlatformDefaultWidth = false),
                    modifier = Modifier
                        .fillMaxWidth(0.92f)
                        .widthIn(max = 420.dp),
                    title = {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Row(
                                modifier = Modifier.weight(1f, fill = false),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text("📡", fontSize = 18.sp)
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    text = stringResource(R.string.conferences_title),
                                    fontSize = 18.sp,
                                    fontWeight = FontWeight.Bold,
                                    color = GoldPrimary,
                                    fontFamily = FontFamily.Monospace,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(
                                text = "${areas.size}",
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace,
                                color = TextMuted,
                                maxLines = 1,
                                softWrap = false
                            )
                        }
                    },
                    text = {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(max = 420.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            if (areas.size > 4) {
                                OutlinedTextField(
                                    value = areaFilter,
                                    onValueChange = { areaFilter = it },
                                    placeholder = { Text(stringResource(R.string.search_conference_placeholder), color = TextMuted, fontSize = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                    leadingIcon = {
                                        Icon(
                                            imageVector = Icons.Default.Search,
                                            contentDescription = null,
                                            tint = TextMuted,
                                            modifier = Modifier.size(18.dp)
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
                            }

                            if (filteredAreas.isEmpty()) {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = 20.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    Text("📡", fontSize = 32.sp)
                                    Text(
                                        text = if (areaFilter.isNotBlank()) stringResource(R.string.search_not_found, areaFilter) else stringResource(R.string.no_conferences_in_net),
                                        fontWeight = FontWeight.Bold,
                                        fontSize = 14.sp,
                                        color = GoldPrimary,
                                        fontFamily = FontFamily.Monospace,
                                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                                    )
                                    Text(
                                        text = if (areaFilter.isNotBlank()) stringResource(R.string.area_search_try_another) else stringResource(R.string.area_create_first_hint),
                                        fontSize = 12.sp,
                                        color = TextMuted,
                                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                                    )
                                }
                            } else {
                                LazyColumn(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(max = 300.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    itemsIndexed(filteredAreas, key = { index, area -> "${area.name}_$index" }) { _, area ->
                                        val isSelected = area.name == selectedArea
                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(10.dp))
                                                .background(if (isSelected) SurfaceCard else SurfaceDark)
                                                .border(
                                                    width = 1.dp,
                                                    color = if (isSelected) GoldPrimary else SurfaceCardBorder,
                                                    shape = RoundedCornerShape(10.dp)
                                                )
                                                .clickable {
                                                    onSelectArea(area.name)
                                                    showAreaPickerModal = false
                                                }
                                                .padding(horizontal = 14.dp, vertical = 10.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween
                                        ) {
                                            Column(
                                                modifier = Modifier
                                                    .weight(1f)
                                                    .padding(end = 8.dp)
                                            ) {
                                                Text(
                                                    text = "⚡ ${area.name}",
                                                    fontSize = 14.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    fontWeight = if (isSelected) FontWeight.Bold else FontWeight.Medium,
                                                    color = if (isSelected) GoldPrimary else TextPrimary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis
                                                )
                                                if (isSelected) {
                                                    Spacer(modifier = Modifier.height(2.dp))
                                                    Text(
                                                        text = stringResource(R.string.area_active_status),
                                                        fontSize = 11.sp,
                                                        fontFamily = FontFamily.Monospace,
                                                        color = GoldPrimary.copy(alpha = 0.8f),
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis
                                                    )
                                                }
                                                if (area.description.isNotBlank()) {
                                                    Spacer(modifier = Modifier.height(2.dp))
                                                    Text(
                                                        text = area.description,
                                                        fontSize = 11.sp,
                                                        color = TextMuted,
                                                        maxLines = 2,
                                                        overflow = TextOverflow.Ellipsis
                                                    )
                                                }
                                            }

                                            Row(verticalAlignment = Alignment.CenterVertically) {
                                                if (area.unreadCount > 0) {
                                                    Box(
                                                        modifier = Modifier
                                                            .clip(CircleShape)
                                                            .background(GoldPrimary)
                                                            .padding(horizontal = 7.dp, vertical = 2.dp)
                                                    ) {
                                                        Text(
                                                            text = "${area.unreadCount}",
                                                            fontSize = 10.sp,
                                                            fontWeight = FontWeight.Bold,
                                                            color = BackgroundDark,
                                                            maxLines = 1,
                                                            softWrap = false
                                                        )
                                                    }
                                                    Spacer(modifier = Modifier.width(6.dp))
                                                } else if (area.totalCount > 0) {
                                                    Text(
                                                        text = stringResource(R.string.messages_count, area.totalCount),
                                                        fontSize = 11.sp,
                                                        fontFamily = FontFamily.Monospace,
                                                        color = TextMuted,
                                                        maxLines = 1,
                                                        softWrap = false
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    },
                    confirmButton = {
                        Button(
                            onClick = {
                                showAreaPickerModal = false
                                showCreateAreaDialog = true
                            },
                            colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark)
                        ) {
                            Text(
                                text = stringResource(R.string.new_echo_btn),
                                color = BackgroundDark,
                                fontWeight = FontWeight.Bold,
                                maxLines = 1,
                                softWrap = false
                            )
                        }
                    },
                    dismissButton = {
                        TextButton(onClick = { showAreaPickerModal = false }) {
                            Text(
                                text = stringResource(R.string.close),
                                color = TextMuted,
                                maxLines = 1,
                                softWrap = false
                            )
                        }
                    },
                    containerColor = SurfaceDark,
                    tonalElevation = 6.dp
                )
            }

            // Create Echo Area Modal Dialog
            if (showCreateAreaDialog) {
                var newAreaName by remember { mutableStateOf("") }
                var newAreaDesc by remember { mutableStateOf("") }

                AlertDialog(
                    onDismissRequest = { showCreateAreaDialog = false },
                    title = { Text(stringResource(R.string.create_echo_title), color = GoldPrimary) },
                    text = {
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            Text(
                                stringResource(R.string.area_create_desc),
                                fontSize = 12.sp,
                                color = TextMuted
                            )
                            OutlinedTextField(
                                value = newAreaName,
                                onValueChange = { newAreaName = it.uppercase() },
                                label = { Text(stringResource(R.string.echo_name_label)) },
                                singleLine = true,
                                modifier = Modifier.fillMaxWidth()
                            )
                            OutlinedTextField(
                                value = newAreaDesc,
                                onValueChange = { newAreaDesc = it },
                                label = { Text(stringResource(R.string.echo_desc_label)) },
                                modifier = Modifier.fillMaxWidth()
                            )
                        }
                    },
                    confirmButton = {
                        Button(
                            onClick = {
                                if (newAreaName.isNotBlank()) {
                                    onCreateArea(newAreaName.trim().uppercase(), newAreaDesc.trim())
                                    showCreateAreaDialog = false
                                }
                            },
                            colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark)
                        ) {
                            Text(stringResource(R.string.create_in_network_btn), color = BackgroundDark, fontWeight = FontWeight.Bold)
                        }
                    },
                    dismissButton = {
                        TextButton(onClick = { showCreateAreaDialog = false }) {
                            Text(stringResource(R.string.cancel))
                        }
                    }
                )
            }

            // Purge Messages Modal Dialog
            if (showPurgeModal && onPurgeMessages != null) {
                var purgeDays by remember { mutableIntStateOf(7) }
                var keepOwn by remember { mutableStateOf(true) }
                var onlyCurrentArea by remember { mutableStateOf(selectedArea.isNotBlank() && selectedArea != "NETMAIL") }

                AlertDialog(
                    onDismissRequest = { showPurgeModal = false },
                    title = {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text("🧹", fontSize = 18.sp)
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(stringResource(R.string.purge_messages_title), fontSize = 16.sp, fontWeight = FontWeight.Bold, color = GoldPrimary)
                        }
                    },
                    text = {
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            Text(
                                stringResource(R.string.purge_desc),
                                fontSize = 12.sp,
                                color = TextMuted
                            )

                            Text(stringResource(R.string.purge_older_than), fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)

                            val daysOptions = listOf(
                                0 to stringResource(R.string.purge_all_messages),
                                1 to stringResource(R.string.purge_older_1d),
                                2 to stringResource(R.string.purge_older_2d),
                                7 to stringResource(R.string.purge_older_7d),
                                30 to stringResource(R.string.purge_older_30d)
                            )
                            daysOptions.forEach { (days, label) ->
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clickable { purgeDays = days },
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    RadioButton(
                                        selected = purgeDays == days,
                                        onClick = { purgeDays = days }
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(label, fontSize = 13.sp, color = TextPrimary)
                                }
                            }

                            if (purgeDays == 0) {
                                Text(
                                    stringResource(R.string.purge_watermark_warning),
                                    fontSize = 11.sp,
                                    color = GoldPrimary
                                )
                            }

                            Spacer(modifier = Modifier.height(4.dp))

                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clickable { keepOwn = !keepOwn },
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Checkbox(
                                    checked = keepOwn,
                                    onCheckedChange = { keepOwn = it }
                                )
                                Spacer(modifier = Modifier.width(4.dp))
                                Text(stringResource(R.string.purge_keep_own), fontSize = 13.sp, color = TextPrimary)
                            }

                            if (!keepOwn) {
                                Text(
                                    stringResource(R.string.purge_servers_recall_hint),
                                    fontSize = 11.sp,
                                    color = NeonEmerald
                                )
                            }

                            if (selectedArea.isNotBlank() && selectedArea != "NETMAIL") {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clickable { onlyCurrentArea = !onlyCurrentArea },
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Checkbox(
                                        checked = onlyCurrentArea,
                                        onCheckedChange = { onlyCurrentArea = it }
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(stringResource(R.string.purge_only_current_area_format, selectedArea), fontSize = 13.sp, color = TextPrimary)
                                }
                            }

                            Text(
                                stringResource(R.string.purge_netmail_protected),
                                fontSize = 11.sp,
                                color = TextMuted
                            )
                        }
                    },
                    confirmButton = {
                        Button(
                            onClick = {
                                val target = if (onlyCurrentArea) selectedArea else ""
                                onPurgeMessages(target, purgeDays, keepOwn)
                                showPurgeModal = false
                            },
                            colors = ButtonDefaults.buttonColors(containerColor = Color(0xFFEF4444))
                        ) {
                            Text(stringResource(R.string.purge_btn), color = Color.White, fontWeight = FontWeight.Bold)
                        }
                    },
                    dismissButton = {
                        TextButton(onClick = { showPurgeModal = false }) {
                            Text(stringResource(R.string.cancel))
                        }
                    }
                )
            }

            // Dialog: Author profile (nick + copyable key + Ban)
            authorToBan?.let { targetMsg ->
                val targetPk = targetMsg.fromPK.ifBlank { targetMsg.peerPK }
                AuthorBanDialog(
                    authorNick = targetMsg.from,
                    authorPubkey = targetPk,
                    authorNpub = targetMsg.fromNpub,
                    isAreaModerator = isAreaModerator,
                    currentArea = selectedArea,
                    isBlocked = targetPk.isNotBlank() && blockedUsers.any { it.pubkey.equals(targetPk, ignoreCase = true) },
                    onDismiss = { authorToBan = null },
                    onConfirmBlock = { pk, nick, reason, area, asMod ->
                        onBlockAuthor?.invoke(pk, nick, reason, asMod)
                        authorToBan = null
                    },
                    onUnblock = if (onUnblockAuthor != null) { pk ->
                        onUnblockAuthor(pk)
                        authorToBan = null
                    } else null,
                    onOpenChat = if (onOpenChatWithAuthor != null && !targetMsg.isOwn) {
                        {
                            authorToBan = null
                            onOpenChatWithAuthor(targetMsg.from, targetPk)
                        }
                    } else null
                )
            }

            val isSearching = searchQuery.isNotBlank()
            val blockedPks = remember(blockedUsers) { blockedUsers.map { it.pubkey.lowercase() }.toSet() }
            val filteredMessages = remember(
                messages,
                searchQuery,
                timeFilter,
                filterUnreadOnly,
                filterOwnOnly,
                sortMode,
                unreadSessionKeptIds.toList(),
                selectedMessageId,
                blockedPks
            ) {
                val nowSec = System.currentTimeMillis() / 1000L
                val cutoffSec: Long = when (timeFilter) {
                    "1d" -> nowSec - 86400L
                    "2d" -> nowSec - 2 * 86400L
                    "7d" -> nowSec - 7 * 86400L
                    "30d" -> nowSec - 30 * 86400L
                    else -> 0L
                }

                val q = searchQuery.trim()
                var list = messages.filter { m ->
                    if (m.fromPK.isNotBlank() && blockedPks.contains(m.fromPK.lowercase())) {
                        return@filter false
                    }

                    if (isSearching) {
                        val matches = m.from.contains(q, ignoreCase = true) ||
                            m.fromPK.contains(q, ignoreCase = true) ||
                            m.to.contains(q, ignoreCase = true) ||
                            m.subject.contains(q, ignoreCase = true) ||
                            m.body.contains(q, ignoreCase = true) ||
                            m.formattedDate.contains(q, ignoreCase = true)
                        if (!matches) return@filter false
                    }

                    if (cutoffSec > 0 && m.ts > 0 && m.ts < cutoffSec) {
                        return@filter false
                    }

                    if (filterUnreadOnly && !m.isUnread && m.unreadCount <= 0 && !unreadSessionKeptIds.contains(m.id) && m.id != selectedMessageId) {
                        return@filter false
                    }

                    if (filterOwnOnly && !m.isOwn && !m.hasOwnMessages && !m.isReplyToMe && m.unreadReplyToMeCount <= 0) {
                        return@filter false
                    }

                    true
                }

                // Thread-aware sort: keep each root together with its unfolded replies (original order inside the group)
                val groups = LinkedHashMap<String, MutableList<MessageModel>>()
                list.forEach { m ->
                    val key = m.threadKey.ifBlank { m.id }
                    groups.getOrPut(key) { mutableListOf() }.add(m)
                }
                val groupComparator: Comparator<List<MessageModel>> = when (sortMode) {
                    "new_topics" -> compareByDescending<List<MessageModel>> { g -> if (g.first().isPinned) 1 else 0 }
                        .thenByDescending { g -> g.first().rootTs.takeIf { it > 0 } ?: g.first().ts }
                    else -> compareByDescending<List<MessageModel>> { g -> if (g.first().isPinned) 1 else 0 }
                        .thenByDescending { g ->
                            if (g.any { it.unreadReplyToMeCount > 0 || (it.isUnread && it.isReplyToMe) }) 1 else 0
                        }
                        .thenByDescending { g ->
                            if (sortMode == "unread" && g.any { it.isUnread || it.unreadCount > 0 }) 1 else 0
                        }
                        .thenByDescending { g -> g.maxOf { it.ts } }
                }

                val visibleList = mutableListOf<MessageModel>()
                groups.values.sortedWith(groupComparator).forEach { group ->
                    if (group.isNotEmpty()) {
                        val root = group.first()
                        visibleList.add(root)
                        if (!root.isFolded) {
                            visibleList.addAll(group.drop(1))
                        }
                    }
                }
                list = visibleList

                list
            }

            // Ensure active or selected message is scrolled into view when returning from reader
            LaunchedEffect(selectedMessageId) {
                if (!selectedMessageId.isNullOrBlank() && filteredMessages.isNotEmpty()) {
                    val idx = filteredMessages.indexOfFirst { it.id == selectedMessageId }
                    if (idx >= 0) {
                        val visibleIndices = listState.layoutInfo.visibleItemsInfo.map { it.index }
                        if (idx !in visibleIndices) {
                            listState.scrollToItem(idx)
                        }
                    }
                }
            }

            if (areas.isEmpty()) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(32.dp),
                    contentAlignment = Alignment.Center
                ) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(12.dp)
                    ) {
                        Text("📡", fontSize = 48.sp)
                        Text(
                            text = stringResource(R.string.feed_no_areas_in_net),
                            fontSize = 18.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            color = GoldPrimary,
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center
                        )
                        Text(
                            text = stringResource(R.string.feed_no_areas_empty_desc),
                            fontSize = 13.sp,
                            fontFamily = FontFamily.Monospace,
                            color = TextMuted,
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center
                        )
                        Spacer(modifier = Modifier.height(6.dp))
                        Button(
                            onClick = { showCreateAreaDialog = true },
                            colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = BackgroundDark),
                            shape = RoundedCornerShape(10.dp)
                        ) {
                            Icon(
                                imageVector = Icons.Default.Add,
                                contentDescription = null,
                                tint = BackgroundDark,
                                modifier = Modifier.size(18.dp)
                            )
                            Spacer(modifier = Modifier.width(6.dp))
                            Text(
                                text = stringResource(R.string.feed_create_area_btn),
                                color = BackgroundDark,
                                fontWeight = FontWeight.Bold,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                    }
                }
            } else if (filteredMessages.isEmpty()) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(32.dp),
                    contentAlignment = Alignment.Center
                ) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally) {
                        Text(
                            text = if (isSearching) stringResource(R.string.search_no_results) else stringResource(R.string.feed_conference_title_format, selectedArea.ifBlank { "..." }),
                            fontSize = 16.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            color = GoldPrimary
                        )
                        Spacer(modifier = Modifier.height(8.dp))
                        Text(
                            text = if (isSearching) stringResource(R.string.search_no_results_details_format, searchQuery) else stringResource(R.string.empty_feed_be_first),
                            fontSize = 13.sp,
                            fontFamily = FontFamily.Monospace,
                            color = TextMuted,
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center
                        )
                    }
                }
            } else {
                // Message Tree List
                LazyColumn(
                    state = listState,
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(horizontal = 12.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                    contentPadding = PaddingValues(top = 6.dp, bottom = 84.dp)
                ) {
                    itemsIndexed(
                        items = filteredMessages,
                        key = { index, msg -> "${msg.area}_${msg.id}_${msg.threadKey}_${msg.isFolded}_${msg.itemType}_${msg.status}_$index" }
                    ) { _, msg ->
                        val isReply = msg.depth > 0
                        val indentPadding = ((msg.depth - 1).coerceAtLeast(0) * 12).dp
                        val canFoldThread = (msg.depth == 0 || msg.itemType == "subthread_root") && (msg.replyCount > 1 || msg.hasChildren)
                        val foldKey = if (msg.threadKey.isNotBlank()) msg.threadKey else msg.id
                        val swipeOffsetX = remember(msg.id) { Animatable(0f) }

                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(start = indentPadding)
                        ) {
                            // Background swipe action indicators
                            if (swipeOffsetX.value < -20f) {
                                Box(
                                    modifier = Modifier
                                        .matchParentSize()
                                        .clip(CutCornerShape(topEnd = 10.dp, bottomEnd = 6.dp))
                                        .background(GoldPrimary.copy(alpha = 0.18f))
                                        .padding(end = 16.dp),
                                    contentAlignment = Alignment.CenterEnd
                                ) {
                                    Text(
                                        text = "[ ↩ REPLY ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = GoldPrimary
                                    )
                                }
                            } else if (swipeOffsetX.value > 20f && canFoldThread) {
                                Box(
                                    modifier = Modifier
                                        .matchParentSize()
                                        .clip(CutCornerShape(topEnd = 10.dp, bottomEnd = 6.dp))
                                        .background(NeonCyan.copy(alpha = 0.15f))
                                        .padding(start = 16.dp),
                                    contentAlignment = Alignment.CenterStart
                                ) {
                                    Text(
                                        text = if (msg.isFolded) "[ ▾ UNFOLD ]" else "[ ▸ FOLD ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = NeonCyan
                                    )
                                }
                            }

                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .offset { IntOffset(swipeOffsetX.value.roundToInt(), 0) }
                                    .pointerInput(msg.id, canFoldThread) {
                                        detectHorizontalDragGestures(
                                            onDragEnd = {
                                                val current = swipeOffsetX.value
                                                if (current < -100f) {
                                                    if (filterUnreadOnly && !unreadSessionKeptIds.contains(msg.id)) {
                                                        unreadSessionKeptIds.add(msg.id)
                                                    }
                                                    onSelectMessage(msg)
                                                } else if (current > 100f && canFoldThread) {
                                                    onToggleFold(foldKey)
                                                }
                                                coroutineScope.launch {
                                                    swipeOffsetX.animateTo(
                                                        targetValue = 0f,
                                                        animationSpec = spring(stiffness = Spring.StiffnessMediumLow)
                                                    )
                                                }
                                            },
                                            onDragCancel = {
                                                coroutineScope.launch {
                                                    swipeOffsetX.animateTo(0f, spring(stiffness = Spring.StiffnessMediumLow))
                                                }
                                            },
                                            onHorizontalDrag = { change, dragAmount ->
                                                change.consume()
                                                val next = (swipeOffsetX.value + dragAmount).coerceIn(
                                                    -160f,
                                                    if (canFoldThread) 160f else 0f
                                                )
                                                coroutineScope.launch {
                                                    swipeOffsetX.snapTo(next)
                                                }
                                            }
                                        )
                                    },
                                verticalAlignment = Alignment.Top
                            ) {
                                // Continuous Canvas tree connector for replies
                                if (isReply) {
                                    val isLast = msg.isLastReply
                                    Box(
                                        modifier = Modifier
                                            .width(16.dp)
                                            .height(54.dp)
                                            .drawBehind {
                                                val strokePx = 1.5.dp.toPx()
                                                val xMid = size.width * 0.42f
                                                val yMid = 22.dp.toPx()
                                                val lineColor = GoldPrimary.copy(alpha = 0.5f)
                                                // Vertical stem
                                                drawLine(
                                                    color = lineColor,
                                                    start = Offset(xMid, 0f),
                                                    end = Offset(xMid, if (isLast) yMid else size.height),
                                                    strokeWidth = strokePx
                                                )
                                                // Horizontal branch to card
                                                drawLine(
                                                    color = lineColor,
                                                    start = Offset(xMid, yMid),
                                                    end = Offset(size.width, yMid),
                                                    strokeWidth = strokePx
                                                )
                                            }
                                    )
                                }

                                val isSelected = !selectedMessageId.isNullOrBlank() && msg.id == selectedMessageId
                                val cardShape = CutCornerShape(topEnd = 10.dp, bottomEnd = 6.dp)
                                val hasUnreadToMeCard = msg.unreadReplyToMeCount > 0 || (msg.isUnread && msg.isReplyToMe)
                                val hasUnreadCard = msg.isUnread || msg.unreadCount > 0
                                val cardBorderColor = when {
                                    msg.isPinned -> NeonEmerald.copy(alpha = 0.7f)
                                    isSelected -> GoldPrimary
                                    hasUnreadToMeCard -> NeonCyan.copy(alpha = 0.6f)
                                    hasUnreadCard -> GoldPrimary.copy(alpha = 0.45f)
                                    isReply -> SurfaceCardBorder.copy(alpha = 0.55f)
                                    else -> SurfaceCardBorder
                                }
                                val leftAccentColor = when {
                                    msg.isPinned -> NeonEmerald
                                    hasUnreadToMeCard -> NeonCyan
                                    isSelected -> GoldPrimary
                                    hasUnreadCard -> GoldPrimary
                                    msg.isOwn -> NeonCyan.copy(alpha = 0.4f)
                                    else -> SurfaceCardBorder
                                }
                                val cardBackground = when {
                                    msg.isPinned -> NeonEmerald.copy(alpha = 0.08f)
                                    isSelected -> GoldPrimary.copy(alpha = 0.09f)
                                    isReply -> SurfaceCard.copy(alpha = 0.65f)
                                    else -> SurfaceDark
                                }

                                Column(
                                    modifier = Modifier
                                        .weight(1f)
                                        .clip(cardShape)
                                        .background(cardBackground)
                                        .border(1.dp, cardBorderColor, cardShape)
                                        .drawBehind {
                                            drawLine(
                                                color = leftAccentColor,
                                                start = Offset(0f, 0f),
                                                end = Offset(0f, size.height),
                                                strokeWidth = 3.5.dp.toPx()
                                            )
                                        }
                                        .clickable {
                                            if (filterUnreadOnly && !unreadSessionKeptIds.contains(msg.id)) {
                                                unreadSessionKeptIds.add(msg.id)
                                            }
                                            onSelectMessage(msg)
                                        }
                                        .padding(start = 11.dp, end = 10.dp, top = 8.dp, bottom = 8.dp)
                                ) {
                                    // Single-Line Top Header: Left (Unread dot + Author [YOU] → Recipient) | Right (Date + ✓ + Pin + ⋮)
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            modifier = Modifier.weight(1f, fill = false)
                                        ) {
                                            if (msg.isUnread) {
                                                Box(
                                                    modifier = Modifier
                                                        .size(7.dp)
                                                        .clip(CircleShape)
                                                        .background(if (msg.isReplyToMe) NeonCyan else GoldPrimary)
                                                )
                                                Spacer(modifier = Modifier.width(5.dp))
                                            }

                                            val hasRecipient = msg.to.isNotBlank() && !msg.to.equals("All", ignoreCase = true)
                                            val authorPK = msg.fromPK.ifBlank { msg.peerPK }
                                            val canOpenAuthor = !msg.isOwn && (authorPK.isNotBlank() || msg.from.isNotBlank())

                                            Text(
                                                text = msg.from,
                                                fontSize = 12.5.sp,
                                                fontFamily = FontFamily.Monospace,
                                                fontWeight = if (!isReply || msg.isOwn) FontWeight.Bold else FontWeight.Medium,
                                                color = if (msg.isOwn) NeonCyan else (if (!isReply) GoldPrimary else TextSecondary),
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                                softWrap = false,
                                                modifier = Modifier
                                                    .weight(1f, fill = false)
                                                    .then(
                                                        if (canOpenAuthor) Modifier
                                                            .clip(RoundedCornerShape(3.dp))
                                                            .clickable {
                                                                if (authorPK.isNotBlank() && isKnownPeer?.invoke(authorPK) == true && onOpenChatWithAuthor != null) {
                                                                    onOpenChatWithAuthor(msg.from, authorPK)
                                                                } else {
                                                                    authorToBan = msg
                                                                }
                                                            }
                                                        else Modifier
                                                    )
                                            )

                                            if (msg.isOwn) {
                                                Spacer(modifier = Modifier.width(4.dp))
                                                Box(
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(3.dp))
                                                        .background(NeonCyan.copy(alpha = 0.18f))
                                                        .border(1.dp, NeonCyan.copy(alpha = 0.55f), RoundedCornerShape(3.dp))
                                                        .padding(horizontal = 4.dp, vertical = 0.5.dp)
                                                ) {
                                                    Text(
                                                        text = stringResource(R.string.you),
                                                        fontSize = 8.5.sp,
                                                        fontFamily = FontFamily.Monospace,
                                                        fontWeight = FontWeight.Bold,
                                                        color = NeonCyan
                                                    )
                                                }
                                            }

                                            if (hasRecipient) {
                                                val canClickRecipient = msg.peerPK.isNotBlank()
                                                Text(
                                                    text = " → ${msg.to}",
                                                    fontSize = 11.5.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    color = TextSecondary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    softWrap = false,
                                                    modifier = Modifier
                                                        .weight(1f, fill = false)
                                                        .then(
                                                            if (canClickRecipient) Modifier
                                                                .clip(RoundedCornerShape(3.dp))
                                                                .clickable {
                                                                    if (isKnownPeer?.invoke(msg.peerPK) == true && onOpenChatWithAuthor != null) {
                                                                        onOpenChatWithAuthor(msg.to, msg.peerPK)
                                                                    } else {
                                                                        authorToBan = msg.copy(from = msg.to, fromPK = msg.peerPK, isOwn = false)
                                                                    }
                                                                }
                                                            else Modifier
                                                        )
                                                )
                                            }
                                        }

                                        Spacer(modifier = Modifier.width(6.dp))

                                        // Right metadata on the same row: Date, Status, Pin, Menu
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.End
                                        ) {
                                            // Single priority badge: @ ME > ● +N > 🆕
                                            val nowSecBadge = System.currentTimeMillis() / 1000L
                                            val toMeBadge = msg.unreadReplyToMeCount > 0 || (msg.isUnread && msg.isReplyToMe)
                                            val (badgeText, badgeColor) = when {
                                                toMeBadge -> (if (msg.unreadReplyToMeCount > 1) "@ ME ${msg.unreadReplyToMeCount}" else "@ ME") to NeonCyan
                                                msg.unreadCount > 0 && canFoldThread -> "● +${msg.unreadCount}" to GoldPrimary
                                                !isReply && msg.rootTs > 0 && nowSecBadge - msg.rootTs < 86400L -> "🆕" to NeonEmerald
                                                else -> "" to TextMuted
                                            }
                                            if (badgeText.isNotEmpty()) {
                                                Text(
                                                    text = badgeText,
                                                    fontSize = 9.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    fontWeight = FontWeight.Bold,
                                                    color = badgeColor,
                                                    maxLines = 1,
                                                    softWrap = false,
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(3.dp))
                                                        .background(badgeColor.copy(alpha = 0.15f))
                                                        .border(1.dp, badgeColor.copy(alpha = 0.55f), RoundedCornerShape(3.dp))
                                                        .padding(horizontal = 4.dp, vertical = 0.5.dp)
                                                )
                                                Spacer(modifier = Modifier.width(5.dp))
                                            }

                                            if (msg.isPinned) {
                                                Text(
                                                    text = "📌",
                                                    fontSize = 10.sp
                                                )
                                                Spacer(modifier = Modifier.width(4.dp))
                                            }

                                            Text(
                                                text = msg.formattedDate,
                                                fontSize = 10.sp,
                                                fontFamily = FontFamily.Monospace,
                                                color = TextMuted,
                                                maxLines = 1,
                                                softWrap = false
                                            )

                                            if (msg.status == "pending") {
                                                Spacer(modifier = Modifier.width(4.dp))
                                                Text(
                                                    text = "⟳",
                                                    fontSize = 11.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    fontWeight = FontWeight.Bold,
                                                    color = Color(0xFFF59E0B),
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(3.dp))
                                                        .background(Color(0xFFF59E0B).copy(alpha = 0.15f))
                                                        .clickable { onRetryMessage?.invoke(msg.id) }
                                                        .padding(horizontal = 4.dp, vertical = 0.5.dp)
                                                )
                                            } else if (msg.status == "sent") {
                                                Spacer(modifier = Modifier.width(3.dp))
                                                Text(
                                                    text = "✓",
                                                    fontSize = 10.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    fontWeight = FontWeight.Bold,
                                                    color = NeonEmerald
                                                )
                                            }

                                            val canPin = isAreaModerator && onPinMessage != null && onUnpinMessage != null
                                            val canModAuthor = !msg.isOwn && (msg.fromPK.isNotBlank() || msg.from.isNotBlank()) && (onBlockAuthor != null || onUnblockAuthor != null)
                                            val canChatAuthor = onOpenChatWithAuthor != null && !msg.isOwn && msg.from.isNotBlank()

                                            if (canPin || canModAuthor || canChatAuthor) {
                                                Spacer(modifier = Modifier.width(2.dp))
                                                var cardMenuExpanded by remember { mutableStateOf(false) }
                                                val isBlocked = blockedUsers.any { it.pubkey.equals(msg.fromPK, ignoreCase = true) }
                                                Box {
                                                    Icon(
                                                        imageVector = Icons.Default.MoreVert,
                                                        contentDescription = "Options",
                                                        tint = TextMuted,
                                                        modifier = Modifier
                                                            .size(16.dp)
                                                            .clickable { cardMenuExpanded = true }
                                                    )
                                                    DropdownMenu(
                                                        expanded = cardMenuExpanded,
                                                        onDismissRequest = { cardMenuExpanded = false }
                                                    ) {
                                                        if (canChatAuthor) {
                                                            DropdownMenuItem(
                                                                text = { Text("💬 " + stringResource(R.string.chat_btn), fontSize = 12.sp) },
                                                                onClick = {
                                                                    cardMenuExpanded = false
                                                                    onOpenChatWithAuthor?.invoke(msg.from, msg.fromPK.ifBlank { msg.peerPK })
                                                                }
                                                            )
                                                        }
                                                        if (canPin) {
                                                            DropdownMenuItem(
                                                                text = {
                                                                    Text(
                                                                        text = stringResource(if (msg.isPinned) R.string.unpin_message_btn else R.string.pin_message_btn),
                                                                        fontSize = 12.sp,
                                                                        color = NeonEmerald
                                                                    )
                                                                },
                                                                onClick = {
                                                                    cardMenuExpanded = false
                                                                    if (msg.isPinned) {
                                                                        onUnpinMessage?.invoke(msg.area)
                                                                    } else {
                                                                        onPinMessage?.invoke(msg.area, msg.id)
                                                                    }
                                                                }
                                                            )
                                                        }
                                                        if (canModAuthor) {
                                                            if (isBlocked) {
                                                                DropdownMenuItem(
                                                                    text = { Text(stringResource(R.string.unban_btn), fontSize = 12.sp, color = NeonEmerald) },
                                                                    onClick = {
                                                                        cardMenuExpanded = false
                                                                        if (msg.fromPK.isNotBlank()) {
                                                                            onUnblockAuthor?.invoke(msg.fromPK)
                                                                        }
                                                                    }
                                                                )
                                                            } else {
                                                                DropdownMenuItem(
                                                                    text = { Text("🚫 " + stringResource(R.string.ban), fontSize = 12.sp, color = HangupRed) },
                                                                    onClick = {
                                                                        cardMenuExpanded = false
                                                                        authorToBan = msg
                                                                    }
                                                                )
                                                            }
                                                        }
                                                    }
                                                }
                                            }
                                        }
                                    }

                                    Spacer(modifier = Modifier.height(3.dp))

                                    // Line 2: Subject
                                    Text(
                                        text = msg.subject,
                                        fontSize = if (!isReply) 13.5.sp else 12.5.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = if (msg.isUnread || !isReply) FontWeight.Bold else FontWeight.Medium,
                                        color = if (msg.isUnread) Color.White else (if (!isReply) TextPrimary else TextSecondary),
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis
                                    )

                                    // Line 3: Context swap — latest reply pulse (folded) or body snippet
                                    val showLastReply = canFoldThread && msg.isFolded && msg.lastReplyText.isNotBlank()
                                    val hasUnreadReplies = msg.unreadCount > 0
                                    val hasUnreadToMe = msg.unreadReplyToMeCount > 0
                                    val togglePillColor = when {
                                        hasUnreadToMe -> NeonCyan
                                        hasUnreadReplies -> GoldPrimary
                                        else -> TextSecondary
                                    }

                                    if (showLastReply || msg.body.isNotBlank() || canFoldThread) {
                                        Spacer(modifier = Modifier.height(2.dp))
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            verticalAlignment = Alignment.CenterVertically
                                        ) {
                                            if (showLastReply) {
                                                val toPart = if (msg.lastReplyTo.isNotBlank() && !msg.lastReplyTo.equals("All", ignoreCase = true)) " → ${msg.lastReplyTo}" else ""
                                                Text(
                                                    text = "↳ ${msg.lastReplyFrom}$toPart: ${msg.lastReplyText.replace("\n", " ")}",
                                                    fontSize = 11.5.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    color = if (msg.lastReplyIsToMe) NeonCyan else TextSecondary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    modifier = Modifier.weight(1f)
                                                )
                                            } else {
                                                Text(
                                                    text = msg.body.take(160).replace("\n", " "),
                                                    fontSize = 11.5.sp,
                                                    color = TextMuted,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    modifier = Modifier.weight(1f)
                                                )
                                            }

                                            if (canFoldThread) {
                                                Spacer(modifier = Modifier.width(6.dp))
                                                Text(
                                                    text = "[ ${if (msg.isFolded) "▸" else "▾"} ${msg.replyCount} ]",
                                                    fontSize = 10.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    fontWeight = FontWeight.Bold,
                                                    color = togglePillColor,
                                                    maxLines = 1,
                                                    softWrap = false,
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(4.dp))
                                                        .background(
                                                            if (hasUnreadToMe || hasUnreadReplies) togglePillColor.copy(alpha = 0.14f) else SurfaceCard
                                                        )
                                                        .clickable { onToggleFold(foldKey) }
                                                        .padding(horizontal = 6.dp, vertical = 2.dp)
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

        // Chamfered Cyber-Gold Floating Action Button ([ + POST ])
        FloatingActionButton(
            onClick = {
                if (areas.isEmpty()) {
                    showCreateAreaDialog = true
                } else {
                    onComposeClick()
                }
            },
            containerColor = GoldPrimary,
            contentColor = BackgroundDark,
            shape = CutCornerShape(10.dp),
            modifier = Modifier
                .align(Alignment.BottomEnd)
                .padding(end = 18.dp, bottom = 18.dp)
                .height(44.dp)
        ) {
            Row(
                modifier = Modifier.padding(horizontal = 14.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(
                    text = "[ + POST ]",
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.ExtraBold,
                    color = BackgroundDark
                )
            }
        }
    }
}
