package org.nostr.golded.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CutCornerShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Chat
import androidx.compose.material.icons.filled.Forum
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material.icons.filled.MenuBook
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.R
import org.nostr.golded.theme.*

enum class NavTab(val titleRes: Int, val icon: ImageVector) {
    BBS(R.string.nav_bbs, Icons.AutoMirrored.Filled.Chat),
    DIRECTORY(R.string.nav_directory, Icons.Default.MenuBook),
    CHATS(R.string.nav_chat, Icons.Default.Forum),
    GROUPS(R.string.nav_groups, Icons.Default.Lock),
    SETTINGS(R.string.nav_settings, Icons.Default.Settings);

    companion object {
        val CONTACTS get() = CHATS
        val DMS get() = CHATS
        val CALLS get() = CHATS
        val FILES get() = SETTINGS
        val NETWORKS get() = SETTINGS
    }
}

@Composable
fun BottomNavBar(
    selectedTab: NavTab,
    onTabSelected: (NavTab) -> Unit,
    modifier: Modifier = Modifier
) {
    val tabs = NavTab.values()

    Row(
        modifier = modifier
            .fillMaxWidth()
            .background(SurfaceDark)
            .border(width = 1.dp, color = SurfaceCardBorder)
            .padding(horizontal = 6.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.SpaceAround,
        verticalAlignment = Alignment.CenterVertically
    ) {
        tabs.forEach { tab ->
            val isSelected = tab == selectedTab
            val tabTitle = stringResource(tab.titleRes)

            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.Center,
                modifier = Modifier
                    .weight(1f)
                    .clip(CutCornerShape(topStart = 6.dp, topEnd = 6.dp, bottomStart = 4.dp, bottomEnd = 4.dp))
                    .background(if (isSelected) GoldPrimary.copy(alpha = 0.14f) else Color.Transparent)
                    .clickable { onTabSelected(tab) }
                    .padding(bottom = 5.dp)
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(0.65f)
                        .height(2.dp)
                        .background(if (isSelected) GoldPrimary else Color.Transparent)
                )
                Spacer(modifier = Modifier.height(5.dp))
                Icon(
                    imageVector = tab.icon,
                    contentDescription = tabTitle,
                    tint = if (isSelected) GoldPrimary else TextMuted,
                    modifier = Modifier.size(20.dp)
                )
                Spacer(modifier = Modifier.height(2.dp))
                Text(
                    text = tabTitle.uppercase(),
                    fontSize = 10.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = if (isSelected) FontWeight.Bold else FontWeight.Medium,
                    color = if (isSelected) GoldPrimary else TextMuted,
                    maxLines = 1,
                    softWrap = false,
                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                )
            }
        }
    }
}
