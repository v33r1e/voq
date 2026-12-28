package org.nostr.golded.viewmodel

import java.io.File

data class DownloadedFileInfo(
    val file: File,
    val name: String,
    val sizeFormatted: String,
    val dateFormatted: String,
    val extension: String
)

// Data classes representing core BBS structures
data class AccountModel(
    val profileName: String,
    val nickname: String,
    val networkName: String,
    val networkKey: String,
    val isSecret: Boolean,
    val pubkeyHex: String,
    val npub: String = ""
)

data class CorruptedDbTarget(
    val profileName: String,
    val networkName: String,
    val networkKey: String,
    val isSecret: Boolean = false,
    val error: String = ""
)

data class AreaModel(
    val name: String,
    val description: String,
    val unreadCount: Int = 0,
    val totalCount: Int = 0,
    val unreadReplyToMeCount: Int = 0
)

data class MessageModel(
    val id: String,
    val threadKey: String = "",
    val itemType: String = "thread_root", // "thread_root", "thread_reply", "peer_root", "subthread_root"
    val depth: Int = 0,
    val isFolded: Boolean = true,
    val hasChildren: Boolean = false,
    val isLastReply: Boolean = false,
    val isUnread: Boolean = false,
    val unreadCount: Int = 0,
    val unreadReplyToMeCount: Int = 0,
    val isOwn: Boolean = false,
    val hasOwnMessages: Boolean = false,
    val isReplyToMe: Boolean = false,
    val ts: Long = 0L,
    val rootTs: Long = 0L,
    val area: String,
    val from: String,
    val fromPK: String = "",
    val fromNpub: String = "",
    val to: String,
    val peerPK: String = "",
    val subject: String,
    val body: String,
    val formattedDate: String,
    val replyCount: Int = 0,
    val isE2E: Boolean = false,
    val securityBadge: String = "",
    val hasAttachment: Boolean = false,
    val attachmentName: String? = null,
    val attachmentSize: String? = null,
    val attachmentPath: String? = null,
    val imageUrl: String? = null,
    val status: String = "sent",
    val canDelete: Boolean = false,
    val isPinned: Boolean = false,
    val replyToId: String = "",
    val replyToAuthor: String = "",
    val replyToSnippet: String = "",
    val replyToIndex: Int = 0,
    val lastReplyFrom: String = "",
    val lastReplyTo: String = "",
    val lastReplyText: String = "",
    val lastReplyDate: String = "",
    val lastReplyIsToMe: Boolean = false
)

data class ContactModel(
    val nick: String,
    val pubkey: String,
    val status: String = "OFFLINE", // "ONLINE", "AWAY", "OFFLINE"
    val label: String = "",
    val npub: String = ""
)

fun isDefaultBbsNetwork(k: String?, n: String? = null): Boolean {
    val key = k?.trim() ?: ""
    val name = n?.trim() ?: ""
    return if (key.isNotBlank()) {
        org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(key)
    } else {
        name.isBlank() ||
            name.equals("Public Nostr BBS", ignoreCase = true) ||
            name.equals("Nostr BBS Global", ignoreCase = true) ||
            name.equals("Nostr BBS", ignoreCase = true)
    }
}

data class DirectoryUserModel(
    val pubkey: String,
    val nick: String,
    val npub: String = "",
    val networkKey: String = "",
    val about: String = "",
    val updatedAt: Long = 0L,
    val isSelf: Boolean = false,
    val source: String = "network"
)

data class BlockedUserModel(
    val pubkey: String,
    val nick: String,
    val reason: String = "",
    val area: String = "",
    val isModerator: Boolean = false
)

data class IncomingCallState(
    val isIncoming: Boolean = false,
    val caller: String = "",
    val callerPK: String = "",
    val callerNpub: String = "",
    val mode: String = "relay",
    val isPQC: Boolean = false
)

data class IncomingDMState(
    val isIncoming: Boolean = false,
    val id: String = "",
    val fromNick: String = "",
    val fromPK: String = "",
    val subject: String = "",
    val body: String = "",
    val snippet: String = "",
    val dateStr: String = "",
    val ts: Long = 0L,
    val isLive: Boolean = true
)

data class IncomingFileOfferState(
    val isIncoming: Boolean = false,
    val sessionId: String = "",
    val fileName: String = "",
    val fileSize: Long = 0L,
    val senderNick: String = "",
    val senderPK: String = "",
    val senderNpub: String = "",
    val text: String = ""
)

data class ActiveFileTransferState(
    val isActive: Boolean = false,
    val sessionId: String = "",
    val status: String = "",
    val progress: Double = 0.0,
    val speed: String = ""
)

data class VoiceCallState(
    val isActive: Boolean = false,
    val isCaller: Boolean = false,
    val isAnswered: Boolean = false,
    val isMinimized: Boolean = false,
    val myNick: String = "",
    val peerNick: String = "",
    val peerPK: String = "",
    val peerNpub: String = "",
    val mode: String = "P2P Direct · Opus 24kbps · Full Duplex",
    val routeSchema: String = "",
    val durationFormatted: String = "00:00",
    val isMeSpeaking: Boolean = false,
    val isPeerSpeaking: Boolean = false,
    val myLevel: Int = 0,
    val peerLevel: Int = 0,
    val isMuted: Boolean = false,
    val isSpeakerphoneOn: Boolean = false,
    val scramblerMode: String = "off",
    val isPQC: Boolean = false,
    val forcedCodec: Boolean = false,
    val asciiEnabled: Boolean = false,
    val asciiPeerSupported: Boolean = false,
    val asciiReceiving: Boolean = false,
    val asciiFrame: String? = null,
    val asciiSelfFrame: String? = null
)

data class NetworkModel(
    val name: String,
    val key: String = "",
    val isSecret: Boolean = false,
    val isActive: Boolean = false,
    val onion: String = ""
)

data class CollisionCheckResult(
    val isCollision: Boolean = false,
    val owner: String = "",
    val npub: String = "",
    val source: String = ""
)

data class DiscoveredUserModel(
    val nickname: String,
    val pubkey: String,
    val npub: String,
    val source: String
)

data class ReplyQuoteModel(
    val mid: String,
    val nick: String,
    val snippet: String,
    val isPartial: Boolean = false,
    val mismatch: Boolean = false
)

data class ForwardMetaModel(
    val area: String,
    val author: String,
    val eventId: String,
    val subject: String = "",
    val excerpt: String = "",
    val attachment: String = "",
    val commentary: String = ""
)

data class PendingForwardDraft(
    val area: String,
    val eventId: String,
    val author: String,
    val subject: String = "",
    val body: String = "",
    val attachRef: String = ""
)

data class BurnMediaModel(
    val burnId: String,
    val ttlSeconds: Int = 10,
    val mimeType: String = "image/jpeg",
    val thumbBlurB64: String = "",
    val burned: Boolean = false,
    val burnedAt: Long = 0L
)

data class ChatItemModel(
    val id: String,
    val from: String,
    val fromPK: String,
    val to: String,
    val body: String,
    val formattedTime: String,
    val formattedDate: String,
    val ts: Long,
    val isMe: Boolean,
    val isE2E: Boolean,
    val securityBadge: String = "",
    val hasAttachment: Boolean = false,
    val attachmentName: String? = null,
    val attachmentSize: String? = null,
    val attachmentPath: String? = null,
    val imageUrl: String? = null,
    val status: String = "sent",
    val canDelete: Boolean = false,
    val replyTo: ReplyQuoteModel? = null,
    val forwardMeta: ForwardMetaModel? = null,
    val burnMedia: BurnMediaModel? = null
)

data class ChatDialogModel(
    val peerPK: String,
    val peerNick: String,
    val lastMessage: String,
    val lastMessageTime: String,
    val ts: Long,
    val unreadCount: Int = 0,
    val status: String = "OFFLINE",
    val peerNpub: String = ""
)

data class ActiveChatState(
    val isOpen: Boolean = false,
    val chatType: String = "e2e", // "e2e" or "group"
    val target: String = "",       // peerPK/nick for e2e, or areaName for group
    val title: String = "",        // e.g. "Nickname" or "RU.NOSTR.BBS"
    val subtitle: String = "",     // e.g. "ONLINE" or "👥 Conference chat"
    val peerStatus: String = "OFFLINE",
    val messages: List<ChatItemModel> = emptyList(),
    val pendingForward: PendingForwardDraft? = null
)

data class SecretGroupMemberModel(
    val pubkey: String,
    val nick: String,
    val joinedAt: Long,
    val role: String,
    val canOpenChat: Boolean = false
)

data class SecretGroupFileAttachment(
    val streamId: String,
    val fileName: String,
    val fileSize: Long,
    val sha256: String,
    val streamKeyHex: String,
    val localPath: String? = null,
    val thumbB64: String? = null
)

data class SecretGroupMessageModel(
    val id: String,
    val groupId: String,
    val senderPk: String,
    val senderNick: String,
    val text: String,
    val timestamp: Long,
    val isSelf: Boolean,
    val attachment: SecretGroupFileAttachment? = null,
    val canOpenChat: Boolean = false,
    val replyTo: ReplyQuoteModel? = null,
    val burnMedia: BurnMediaModel? = null
)

data class SecretGroupModel(
    val id: String,
    val title: String,
    val masterSecretHex: String,
    val createdAt: Long,
    val createdBy: String,
    val members: List<SecretGroupMemberModel> = emptyList(),
    val unreadCount: Int = 0,
    val isActiveVoice: Boolean = false,
    val isPQC: Boolean = false,
    val rulesVersion: Int = 1,
    val requireEnvSig: Boolean = false
)

data class SecretGroupVoiceSpeaker(
    val speakerId: String,
    val nick: String,
    val audioLevel: Float,
    val isSpeaking: Boolean,
    val isMuted: Boolean,
    val pubkey: String = "",
    val canOpenChat: Boolean = false
)

data class SecretGroupVoiceState(
    val groupId: String = "",
    val groupTitle: String = "",
    val isConnected: Boolean = false,
    val isMuted: Boolean = false,
    val isPtt: Boolean = false,
    val isSpeakerphoneOn: Boolean = false,
    val speakerCount: Int = 0,
    val speakers: List<SecretGroupVoiceSpeaker> = emptyList(),
    val activeSpeaker: String = "",
    val primaryRelay: String = "",
    val backupRelay: String = "",
    val codecMode: String = "adpcm",
    val forcedCodec: Boolean = false,
    val initialForcedCodec: Boolean = false,
    val isConstrained: Boolean = false,
    val scramblerMode: String = "off",
    val isPQC: Boolean = false
)

data class FailedTransferInfo(
    val sessionId: String = "",
    val fileName: String = "",
    val filePath: String = "",
    val target: String = "",
    val errorMsg: String = ""
)

data class FileTransferModel(
    val id: String,
    val direction: String, // "INBOX" or "OUTBOX"
    val status: String,    // "PENDING", "TRANSFERRING", "COMPLETED", "ERROR", "CANCELLED"
    val peerNick: String = "",
    val peerPk: String = "",
    val fileName: String = "",
    val fileSize: Long = 0L,
    val bytesDone: Long = 0L,
    val percent: Int = 0,
    val speed: Long = 0L,
    val savedPath: String = "",
    val filePath: String = "",
    val errorMsg: String = "",
    val createdAt: Long = 0L
)

data class AppUpdateInfo(
    val hasUpdate: Boolean,
    val currentVersionCode: Int,
    val currentVersionName: String,
    val updateVersionCode: Int,
    val updateVersionName: String,
    val releasedAt: Long,
    val releaseNotes: String,
    val validSignerCount: Int,
    val signerIds: List<String>,
    val artifactFileName: String,
    val artifactSize: Long,
    val artifactSha256: String,
    val dismissedVersion: Int,
    val isChecking: Boolean = false
)

data class AppUiState(
    val currentProfile: String? = null,
    val currentProfileName: String? = null,
    val currentNickname: String? = null,
    val myNpub: String = "",
    val myPubkey: String = "",
    val currentNetworkName: String = "Public Nostr BBS",
    val currentNetworkKey: String = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey(),
    val isTorConnected: Boolean = false,
    val isTorRunning: Boolean = false,
    val isTorEnabled: Boolean = false,
    val torProxyAddr: String = "",
    val isTorDialogOpen: Boolean = false,
    val accounts: List<AccountModel> = emptyList(),
    val discoveredUsers: List<DiscoveredUserModel> = emptyList(),
    val areas: List<AreaModel> = emptyList(),
    val selectedArea: String = "",
    val messages: List<MessageModel> = emptyList(),
    val netmailMessages: List<MessageModel> = emptyList(),
    val selectedMessage: MessageModel? = null,
    val currentReadingThread: List<MessageModel> = emptyList(),
    val readingTargetMsgId: String = "",
    val contacts: List<ContactModel> = emptyList(),
    val blockedUsers: List<BlockedUserModel> = emptyList(),
    val chatDialogs: List<ChatDialogModel> = emptyList(),
    val activeChat: ActiveChatState = ActiveChatState(),
    val activeCall: VoiceCallState = VoiceCallState(),
    val incomingCall: IncomingCallState = IncomingCallState(),
    val incomingDM: IncomingDMState = IncomingDMState(),
    val incomingFileOffer: IncomingFileOfferState? = null,
    val activeFileTransfer: ActiveFileTransferState? = null,
    val lastFailedTransfer: FailedTransferInfo? = null,
    val fileTransfers: List<FileTransferModel> = emptyList(),
    val networks: List<NetworkModel> = emptyList(),
    val isStartupPickerOpen: Boolean = true,
    val isCreatingAccount: Boolean = false,
    val isProfileLoading: Boolean = false,
    val profileLoadingTitle: String = "",
    val profileLoadingStatus: String = "",
    val isStealthMode: Boolean = false,
    val isGiftWrapEnabled: Boolean = true,
    val isBurnOnReadEnabled: Boolean = false,
    val isEphemeralDmEnabled: Boolean = false,
    val errorMessage: String? = null,
    val corruptedDbError: String? = null,
    val corruptedDbTarget: CorruptedDbTarget? = null,
    val statusMessage: String? = null,
    val downloadedFiles: List<DownloadedFileInfo> = emptyList(),
    val downloadingAttachmentMsgIds: Set<String> = emptySet(),
    val pendingLargeMediaConfirm: PendingLargeMediaConfirm? = null,
    val pendingBlockedBlossomDownload: PendingBlockedBlossomDownload? = null,
    val blossomStatus: String = "unknown",
    val blossomReachableCount: Int = 0,
    val blossomTotalCount: Int = 5,
    val mediaTransportMode: String = "auto",
    val maintenanceMessage: String? = null,
    // Media upload state
    val isUploadingMedia: Boolean = false,
    val uploadingFileName: String = "",
    // Tor confirmation dialog: shown when Tor is unavailable before upload
    val torConfirmRequired: Boolean = false,
    val pendingUploadTarget: String = "",
    val pendingUploadSubject: String = "",
    val pendingUploadBody: String = "",
    val pendingUploadIsPrivate: Boolean = false,
    val pendingUploadAttachPath: String = "",
    val pendingUploadReplyId: String = "",
    val pendingUploadChatType: String = "",
    val pendingUploadArea: String = "",
    val searchQuery: String = "",
    val isSearchOpen: Boolean = false,
    val timeFilter: String = "all", // "all", "1d", "2d", "7d", "30d"
    val filterUnreadOnly: Boolean = false,
    val filterOwnOnly: Boolean = false,
    val sortMode: String = "activity", // "activity", "unread", "flat"
    val isPurgeDialogOpen: Boolean = false,
    val isAreaModerator: Boolean = false,
    // Secret Groups state
    val secretGroups: List<SecretGroupModel> = emptyList(),
    val selectedSecretGroupId: String? = null,
    val secretGroupMessages: List<SecretGroupMessageModel> = emptyList(),
    val secretGroupVoiceState: SecretGroupVoiceState = SecretGroupVoiceState(),
    val isSecretGroupVoiceMuted: Boolean = false,
    val activeUrlConfirm: String? = null,
    val blockedLinkDomains: Set<String> = emptySet(),
    val databaseResetNotice: String? = null,
    val securityUpgradeNotice: String? = null,
    val directoryUsers: List<DirectoryUserModel> = emptyList(),
    val isDirectoryPublished: Boolean = false,
    val isDirectoryLoading: Boolean = false,
    val isDirectoryOpen: Boolean = false,
    val updateInfo: AppUpdateInfo? = null,
    val updateDownloadProgress: Int = -1,
    val updateDownloadStatus: String? = null,
    val stagedApkPath: String? = null,
    val privacyMode: String = "normal",
    val isPrivacyModeConfigured: Boolean = true,
    val showPrivacyModeOnboardingDialog: Boolean = false,
    val showOrbotRequiredDialog: Boolean = false,
    val deepLinkAccessDeniedDialog: Boolean = false,
    val deepLinkUnknownUser: DeepLinkUserPrompt? = null,
    val echoSigRandomEnabled: Boolean = false,
    val echoSigCustomText: String = "",
    val pendingSecuritySetupProfile: String = "",
    val pendingSecuritySetupNetName: String = "",
    val pendingSecuritySetupNetKey: String = "",
    val isSecuritySetupSaving: Boolean = false,
    val securitySetupError: String? = null,
    val pendingUnlockAccount: AccountModel? = null,
    val pendingUnlockLockMode: String = "none",
    val pendingUnlockHasRecovery: Boolean = false,
    val pendingUnlockKeyInvalidated: Boolean = false,
    val pendingUnlockError: String? = null,
    val profileLockMode: String = "none",
    val profileAutoLockTimeoutSec: Int = -1,
    val profileCoverTrafficEnabled: Boolean = true
)

data class DeepLinkUserPrompt(
    val pubkeyHex: String,
    val npub: String,
    val nameHint: String = ""
)

// Domain StateFlow slices exposed by each sub-ViewModel
data class BbsUiSlice(
    val areas: List<AreaModel> = emptyList(),
    val selectedArea: String = "",
    val messages: List<MessageModel> = emptyList(),
    val netmailMessages: List<MessageModel> = emptyList(),
    val selectedMessage: MessageModel? = null,
    val currentReadingThread: List<MessageModel> = emptyList(),
    val readingTargetMsgId: String = "",
    val searchQuery: String = "",
    val isSearchOpen: Boolean = false,
    val timeFilter: String = "all",
    val filterUnreadOnly: Boolean = false,
    val filterOwnOnly: Boolean = false,
    val sortMode: String = "activity",
    val isPurgeDialogOpen: Boolean = false,
    val isAreaModerator: Boolean = false,
    val torConfirmRequired: Boolean = false
)

data class ChatUiSlice(
    val chatDialogs: List<ChatDialogModel> = emptyList(),
    val activeChat: ActiveChatState = ActiveChatState(),
    val incomingDM: IncomingDMState = IncomingDMState(),
    val isGiftWrapEnabled: Boolean = true,
    val isBurnOnReadEnabled: Boolean = false,
    val isEphemeralDmEnabled: Boolean = false
)

data class VoiceCallUiSlice(
    val activeCall: VoiceCallState = VoiceCallState(),
    val incomingCall: IncomingCallState = IncomingCallState()
)

data class SecretGroupsUiSlice(
    val secretGroups: List<SecretGroupModel> = emptyList(),
    val selectedSecretGroupId: String? = null,
    val secretGroupMessages: List<SecretGroupMessageModel> = emptyList(),
    val secretGroupVoiceState: SecretGroupVoiceState = SecretGroupVoiceState(),
    val isSecretGroupVoiceMuted: Boolean = false
)

data class PendingLargeMediaConfirm(
    val msgId: String,
    val reason: String
)

data class PendingBlockedBlossomDownload(
    val msgId: String,
    val canRequestRelay: Boolean,
    val fileSize: Long
)

data class FilesUiSlice(
    val incomingFileOffer: IncomingFileOfferState? = null,
    val activeFileTransfer: ActiveFileTransferState? = null,
    val lastFailedTransfer: FailedTransferInfo? = null,
    val fileTransfers: List<FileTransferModel> = emptyList(),
    val downloadedFiles: List<DownloadedFileInfo> = emptyList(),
    val downloadingAttachmentMsgIds: Set<String> = emptySet(),
    val pendingLargeMediaConfirm: PendingLargeMediaConfirm? = null,
    val pendingBlockedBlossomDownload: PendingBlockedBlossomDownload? = null,
    val blossomStatus: String = "unknown",
    val blossomReachableCount: Int = 0,
    val blossomTotalCount: Int = 5,
    val mediaTransportMode: String = "auto",
    val isUploadingMedia: Boolean = false,
    val uploadingFileName: String = ""
)

data class AccountsNetworkUiSlice(
    val currentProfile: String? = null,
    val currentProfileName: String? = null,
    val currentNickname: String? = null,
    val myNpub: String = "",
    val myPubkey: String = "",
    val currentNetworkName: String = "Public Nostr BBS",
    val currentNetworkKey: String = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey(),
    val accounts: List<AccountModel> = emptyList(),
    val networks: List<NetworkModel> = emptyList(),
    val contacts: List<ContactModel> = emptyList(),
    val blockedUsers: List<BlockedUserModel> = emptyList(),
    val directoryUsers: List<DirectoryUserModel> = emptyList(),
    val isDirectoryPublished: Boolean = false,
    val isDirectoryLoading: Boolean = false,
    val isDirectoryOpen: Boolean = false,
    val isTorConnected: Boolean = false,
    val isTorRunning: Boolean = false,
    val isTorEnabled: Boolean = false,
    val torProxyAddr: String = "",
    val isTorDialogOpen: Boolean = false,
    val isStartupPickerOpen: Boolean = true,
    val isProfileLoading: Boolean = false
)

data class UpdaterUiSlice(
    val updateInfo: AppUpdateInfo? = null,
    val updateDownloadProgress: Int = -1,
    val updateDownloadStatus: String? = null,
    val stagedApkPath: String? = null
)
