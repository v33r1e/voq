package org.nostr.golded.viewmodel

import android.app.DownloadManager
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import android.util.Log
import android.webkit.MimeTypeMap
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.service.NostrCoreForegroundService
import java.io.File
import java.io.FileInputStream
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

interface FilesActions {
    val filesState: StateFlow<FilesUiSlice>

    fun saveAttachment(msgId: String, context: Context? = null)
    fun openFileManager(context: Context, file: File? = null)
    fun openAttachmentInExplorer(msgId: String, context: Context)
    fun openAttachment(msgId: String, context: Context)
    fun openFile(context: Context, file: File)
    fun saveToDownloads(context: Context, sourceFile: File, displayName: String)
    fun shareFile(context: Context, file: File)
    fun deleteDownloadedFile(file: File)
    fun loadDownloadedFiles()
    fun loadFileTransfers()
    fun deleteTransfer(sessionId: String)
    fun onIncomingFileOffer(offerJSON: String?)
    fun onP2PTransferUpdate(fileId: String?, status: String?, progress: Double, speed: String?)
    fun cancelActiveTransfer(sessionId: String = "")
    fun retryFileTransfer(sessionId: String = "")
    fun dismissFailedTransfer()
    fun acceptIncomingFileOffer(sessionId: String = "")
    fun rejectIncomingFileOffer(sessionId: String = "")
    fun confirmLargeMediaDownload()
    fun dismissLargeMediaConfirm()
    fun checkBlossomAvailability()
    fun loadMediaTransportMode()
    fun setMediaTransportMode(mode: String)
    fun requestMediaViaRelays(msgId: String)
    fun dismissBlockedBlossomDialog()
    fun touchUserActivity()
    fun formatFileSize(bytes: Long): String
}

object OutboxRetryPolicy {
    fun canRetryOutgoingTransfer(status: String, filePath: String, fileExists: Boolean): Boolean {
        val s = status.trim().uppercase()
        if (s == "PENDING" || s == "ERROR" || s == "FAILED") return true
        if (s == "CANCELLED" || s == "CANCELED") {
            return filePath.isNotBlank() && fileExists
        }
        return false
    }

    fun shouldDisplayErrorMessage(status: String, errorMsg: String): Boolean {
        if (errorMsg.isBlank()) return false
        val s = status.trim().uppercase()
        return s == "ERROR" || s == "FAILED" || s == "PENDING"
    }
}

class FilesSubViewModel(private val host: ViewModelHost) : FilesActions {
    private var pendingLargeMediaRetry: (() -> Unit)? = null

    override val filesState: StateFlow<FilesUiSlice> = host.uiState.mapState(host.scope) { state ->
        FilesUiSlice(
            incomingFileOffer = state.incomingFileOffer,
            activeFileTransfer = state.activeFileTransfer,
            lastFailedTransfer = state.lastFailedTransfer,
            fileTransfers = state.fileTransfers,
            downloadedFiles = state.downloadedFiles,
            downloadingAttachmentMsgIds = state.downloadingAttachmentMsgIds,
            pendingLargeMediaConfirm = state.pendingLargeMediaConfirm,
            pendingBlockedBlossomDownload = state.pendingBlockedBlossomDownload,
            blossomStatus = state.blossomStatus,
            blossomReachableCount = state.blossomReachableCount,
            blossomTotalCount = state.blossomTotalCount,
            mediaTransportMode = state.mediaTransportMode,
            isUploadingMedia = state.isUploadingMedia,
            uploadingFileName = state.uploadingFileName
        )
    }

    override fun formatFileSize(bytes: Long): String = host.formatFileSize(bytes)

    override fun checkBlossomAvailability() {
        host.uiState.update { it.copy(blossomStatus = "checking") }
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                val raw = eng.checkBlossomAvailability()
                val obj = JSONObject(raw)
                val status = obj.optString("status", "blocked")
                val reachable = obj.optInt("reachable_count", 0)
                val total = obj.optInt("total_count", 5)
                host.uiState.update {
                    it.copy(
                        blossomStatus = status,
                        blossomReachableCount = reachable,
                        blossomTotalCount = total
                    )
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "checkBlossomAvailability error: ${e.message}")
                host.uiState.update { it.copy(blossomStatus = "blocked", blossomReachableCount = 0) }
            }
        }
    }

    override fun loadMediaTransportMode() {
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                val mode = eng.mediaTransportMode.ifBlank { "auto" }
                host.uiState.update { it.copy(mediaTransportMode = mode) }
            } catch (_: Exception) {}
        }
    }

    override fun setMediaTransportMode(mode: String) {
        val norm = if (mode.equals("relay_only", ignoreCase = true)) "relay_only" else "auto"
        host.uiState.update { it.copy(mediaTransportMode = norm) }
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                eng.setMediaTransportMode(norm)
            } catch (e: Exception) {
                Log.w("NostrGoldED", "setMediaTransportMode error: ${e.message}")
            }
        }
    }

    override fun requestMediaViaRelays(msgId: String) {
        host.uiState.update { it.copy(pendingBlockedBlossomDownload = null) }
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                eng.requestMediaViaRelays(msgId)
                host.uiState.update {
                    it.copy(statusMessage = "📡 Relay re-upload requested from sender")
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "requestMediaViaRelays error: ${e.message}")
                host.uiState.update { it.copy(errorMessage = "Relay request error: ${e.message}") }
            }
        }
    }

    override fun dismissBlockedBlossomDialog() {
        host.uiState.update { it.copy(pendingBlockedBlossomDownload = null) }
    }

    override fun touchUserActivity() {
        val eng = host.requireOrGetEngine() ?: return
        try {
            val m = eng.javaClass.getMethod("touchUserActivity")
            m.invoke(eng)
        } catch (_: Exception) {
            // Safe no-op if bundled mobile.aar predates touchUserActivity.
        }
    }

    override fun confirmLargeMediaDownload() {
        val retry = pendingLargeMediaRetry
        pendingLargeMediaRetry = null
        host.uiState.update { it.copy(pendingLargeMediaConfirm = null) }
        retry?.invoke()
    }

    override fun dismissLargeMediaConfirm() {
        pendingLargeMediaRetry = null
        host.uiState.update { it.copy(pendingLargeMediaConfirm = null) }
    }

    private fun invokeSaveAttachment(eng: Any, msgId: String, destDir: String, confirmLarge: Boolean): String {
        if (confirmLarge) {
            try {
                val m = eng.javaClass.getMethod(
                    "saveAttachmentWithConfirm",
                    String::class.java,
                    String::class.java,
                    Boolean::class.javaPrimitiveType
                )
                return m.invoke(eng, msgId, destDir, true) as String
            } catch (_: NoSuchMethodException) {
                // Fall back to standard saveAttachment if bundled mobile.aar predates R1 confirmation API.
            }
        }
        val m = eng.javaClass.getMethod("saveAttachment", String::class.java, String::class.java)
        return m.invoke(eng, msgId, destDir) as String
    }

    private fun extractAttachment(
        msgId: String,
        cacheBaseDir: File,
        downloadsContext: Context?,
        defaultError: String,
        surfaceCatchError: Boolean,
        logTag: String,
        confirmLarge: Boolean = false,
        onSuccessMain: (File) -> Unit
    ) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            host.uiState.update { it.copy(downloadingAttachmentMsgIds = it.downloadingAttachmentMsgIds + msgId) }
            try {
                val cacheDir = File(cacheBaseDir, "attachments").apply { mkdirs() }
                val resJSON = invokeSaveAttachment(eng, msgId, cacheDir.absolutePath, confirmLarge)
                val obj = JSONObject(resJSON)
                if (obj.optBoolean("ok", false)) {
                    val path = obj.optString("path", "")
                    val fileName = obj.optString("filename", File(path).name)
                    val srcFile = File(path)
                    if (downloadsContext != null && srcFile.exists()) {
                        saveToDownloads(downloadsContext, srcFile, fileName)
                    }
                    loadDownloadedFiles()
                    if (path.isNotBlank()) {
                        host.uiState.update { state ->
                            val updateMsg: (MessageModel) -> MessageModel = { m ->
                                if (m.id == msgId) m.copy(attachmentPath = path) else m
                            }
                            state.copy(
                                messages = state.messages.map(updateMsg),
                                netmailMessages = state.netmailMessages.map(updateMsg),
                                currentReadingThread = state.currentReadingThread.map(updateMsg),
                                selectedMessage = state.selectedMessage?.let { if (it.id == msgId) it.copy(attachmentPath = path) else it }
                            )
                        }
                    }
                    host.refreshAreasAndMessages()
                    if (host.uiState.value.activeChat.isOpen) {
                        host.loadChatMessages()
                    }
                    withContext(Dispatchers.Main) {
                        onSuccessMain(srcFile)
                    }
                } else {
                    val err = obj.optString("error", defaultError)
                    val needsLargeConfirm = !confirmLarge && (
                        obj.optBoolean("needs_large_confirm", false) ||
                            err.contains("MEDIA_SIZE_CONFIRMATION_REQUIRED", ignoreCase = true)
                        )
                    val isBlossomBlocked = obj.optBoolean("blossom_blocked", false) ||
                        err.contains("BLOSSOM_BLOCKED", ignoreCase = true)
                    if (needsLargeConfirm) {
                        pendingLargeMediaRetry = {
                            extractAttachment(
                                msgId = msgId,
                                cacheBaseDir = cacheBaseDir,
                                downloadsContext = downloadsContext,
                                defaultError = defaultError,
                                surfaceCatchError = surfaceCatchError,
                                logTag = logTag,
                                confirmLarge = true,
                                onSuccessMain = onSuccessMain
                            )
                        }
                        host.uiState.update {
                            it.copy(
                                pendingLargeMediaConfirm = PendingLargeMediaConfirm(
                                    msgId = msgId,
                                    reason = err.removePrefix("MEDIA_SIZE_CONFIRMATION_REQUIRED:").trim()
                                )
                            )
                        }
                    } else if (isBlossomBlocked) {
                        host.uiState.update {
                            it.copy(
                                pendingBlockedBlossomDownload = PendingBlockedBlossomDownload(
                                    msgId = msgId,
                                    canRequestRelay = obj.optBoolean("can_request_relay", false),
                                    fileSize = obj.optLong("file_size", 0L)
                                )
                            )
                        }
                    } else {
                        host.uiState.update { it.copy(errorMessage = err) }
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "$logTag error: ${e.message}")
                if (surfaceCatchError) {
                    host.uiState.update { it.copy(errorMessage = "Attachment save error: ${e.message}") }
                }
            } finally {
                host.uiState.update { it.copy(downloadingAttachmentMsgIds = it.downloadingAttachmentMsgIds - msgId) }
            }
        }
    }

    override fun saveAttachment(msgId: String, context: Context?) {
        val targetContext = context ?: host.app
        extractAttachment(
            msgId = msgId,
            cacheBaseDir = host.app.cacheDir,
            downloadsContext = targetContext,
            defaultError = "Save error",
            surfaceCatchError = true,
            logTag = "Save attachment"
        ) { srcFile ->
            if (context != null && srcFile.exists()) {
                openFileManager(context, srcFile)
            }
        }
    }

    override fun openFileManager(context: Context, file: File?) {
        var launched = false
        try {
            val intent = Intent(DownloadManager.ACTION_VIEW_DOWNLOADS).apply {
                flags = Intent.FLAG_ACTIVITY_NEW_TASK
            }
            context.startActivity(intent)
            launched = true
        } catch (e: Exception) {
            Log.w("NostrGoldED", "DownloadManager.ACTION_VIEW_DOWNLOADS error: ${e.message}")
        }
        if (!launched) {
            try {
                val intent = Intent(Intent.ACTION_VIEW).apply {
                    setDataAndType(Uri.parse(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS).path), "*/*")
                    flags = Intent.FLAG_ACTIVITY_NEW_TASK
                }
                context.startActivity(intent)
                launched = true
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Downloads path intent error: ${e.message}")
            }
        }
        if (!launched && file != null && file.exists()) {
            openFile(context, file)
        }
    }

    override fun openAttachmentInExplorer(msgId: String, context: Context) {
        extractAttachment(
            msgId = msgId,
            cacheBaseDir = context.cacheDir,
            downloadsContext = context,
            defaultError = "Failed to extract file",
            surfaceCatchError = false,
            logTag = "Open attachment in explorer"
        ) { srcFile ->
            openFileManager(context, srcFile)
        }
    }

    override fun openAttachment(msgId: String, context: Context) {
        extractAttachment(
            msgId = msgId,
            cacheBaseDir = context.cacheDir,
            downloadsContext = null,
            defaultError = "Failed to extract file",
            surfaceCatchError = false,
            logTag = "Open attachment"
        ) { file ->
            openFile(context, file)
        }
    }

    override fun openFile(context: Context, file: File) {
        try {
            if (!file.exists()) {
                host.uiState.update { it.copy(errorMessage = "File not found") }
                return
            }
            val uri = FileProvider.getUriForFile(
                context,
                "${context.packageName}.fileprovider",
                file
            )
            val ext = file.extension.lowercase()
            val mimeType = MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext) ?: "*/*"
            val intent = Intent(Intent.ACTION_VIEW).apply {
                setDataAndType(uri, mimeType)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            val chooser = Intent.createChooser(intent, "Open file").apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            context.startActivity(chooser)
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Error opening file via FileProvider: ${e.message}")
            host.uiState.update { it.copy(errorMessage = "No suitable app for file (${file.name})") }
        }
    }

    override fun saveToDownloads(context: Context, sourceFile: File, displayName: String) {
        try {
            if (!sourceFile.exists()) {
                host.uiState.update { it.copy(errorMessage = "Source file does not exist") }
                return
            }
            val ext = sourceFile.extension.lowercase()
            val mimeType = MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext) ?: "application/octet-stream"

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                val values = ContentValues().apply {
                    put(MediaStore.Downloads.DISPLAY_NAME, displayName)
                    put(MediaStore.Downloads.MIME_TYPE, mimeType)
                    put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS)
                    put(MediaStore.Downloads.IS_PENDING, 1)
                }
                val resolver = context.contentResolver
                val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                if (uri != null) {
                    resolver.openOutputStream(uri)?.use { out ->
                        FileInputStream(sourceFile).use { input ->
                            input.copyTo(out)
                        }
                    }
                    values.clear()
                    values.put(MediaStore.Downloads.IS_PENDING, 0)
                    resolver.update(uri, values, null, null)
                    host.uiState.update { it.copy(statusMessage = "💾 File saved to Downloads: $displayName") }
                } else {
                    host.uiState.update { it.copy(errorMessage = "Failed to save file to Downloads") }
                }
            } else {
                val downloadsDir = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS)
                if (!downloadsDir.exists()) downloadsDir.mkdirs()
                val target = File(downloadsDir, displayName)
                sourceFile.copyTo(target, overwrite = true)
                host.uiState.update { it.copy(statusMessage = "💾 File saved to Downloads: $displayName") }
            }
            loadDownloadedFiles()
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Save to downloads error: ${e.message}")
            host.uiState.update { it.copy(errorMessage = "Save to Downloads error: ${e.message}") }
        }
    }

    override fun shareFile(context: Context, file: File) {
        try {
            if (!file.exists()) {
                host.uiState.update { it.copy(errorMessage = "File not found") }
                return
            }
            val uri = FileProvider.getUriForFile(
                context,
                "${context.packageName}.fileprovider",
                file
            )
            val ext = file.extension.lowercase()
            val mimeType = MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext) ?: "*/*"
            val intent = Intent(Intent.ACTION_SEND).apply {
                type = mimeType
                putExtra(Intent.EXTRA_STREAM, uri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            val chooser = Intent.createChooser(intent, "Share file").apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            context.startActivity(chooser)
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Share file error: ${e.message}")
            host.uiState.update { it.copy(errorMessage = "Failed to share file: ${e.message}") }
        }
    }

    override fun deleteDownloadedFile(file: File) {
        host.scope.launch(Dispatchers.IO) {
            try {
                if (file.exists()) {
                    val deleted = file.delete()
                    if (deleted) {
                        host.uiState.update { it.copy(statusMessage = "File deleted: ${file.name}") }
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete file error: ${e.message}")
                host.uiState.update { it.copy(errorMessage = "File delete error: ${e.message}") }
            }
            loadDownloadedFiles()
        }
    }

    override fun loadDownloadedFiles() {
        host.scope.launch(Dispatchers.IO) {
            val app = host.app
            val candidateDirs = mutableListOf<File>()

            candidateDirs.add(File(app.cacheDir, "attachments"))
            candidateDirs.add(File(app.filesDir, "downloads"))
            candidateDirs.add(File(app.filesDir, "outbox"))
            app.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS)?.let { candidateDirs.add(it) }

            try {
                val pubDownloads = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS)
                if (pubDownloads.exists() && pubDownloads.canRead()) {
                    candidateDirs.add(pubDownloads)
                }
            } catch (_: Exception) {}

            try {
                app.filesDir.listFiles { f -> f.isDirectory }?.forEach { sub ->
                    val d = File(sub, "downloads")
                    if (d.exists() && d.isDirectory) candidateDirs.add(d)
                    val a = File(sub, "attachments")
                    if (a.exists() && a.isDirectory) candidateDirs.add(a)
                    val o = File(sub, "outbox")
                    if (o.exists() && o.isDirectory) candidateDirs.add(o)
                }
            } catch (_: Exception) {}

            val list = mutableListOf<DownloadedFileInfo>()
            val seenPaths = mutableSetOf<String>()
            val sdf = SimpleDateFormat("dd.MM.yyyy HH:mm", Locale.getDefault())

            for (dir in candidateDirs) {
                if (!dir.exists() || !dir.isDirectory) continue
                dir.listFiles()?.forEach { file ->
                    if (file.isFile && !file.name.startsWith(".") && !file.name.endsWith(".part") && file.length() > 0 && seenPaths.add(file.absolutePath)) {
                        list.add(
                            DownloadedFileInfo(
                                file = file,
                                name = file.name,
                                sizeFormatted = host.formatFileSize(file.length()),
                                dateFormatted = sdf.format(Date(file.lastModified())),
                                extension = file.extension.lowercase()
                            )
                        )
                    }
                }
            }
            list.sortByDescending { it.file.lastModified() }
            host.uiState.update { it.copy(downloadedFiles = list) }
        }
    }

    override fun loadFileTransfers() {
        host.scope.launch(Dispatchers.IO) {
            try {
                val jsonStr = host.requireOrGetEngine()?.getFileTransfers("") ?: "[]"
                val list = mutableListOf<FileTransferModel>()
                val arr = JSONArray(jsonStr)
                for (i in 0 until arr.length()) {
                    val obj = arr.getJSONObject(i)
                    list.add(
                        FileTransferModel(
                            id = obj.optString("id"),
                            direction = obj.optString("direction", "INBOX"),
                            status = obj.optString("status", "PENDING"),
                            peerNick = obj.optString("peer_nick"),
                            peerPk = obj.optString("peer_pk"),
                            fileName = obj.optString("file_name"),
                            fileSize = obj.optLong("file_size"),
                            bytesDone = obj.optLong("bytes_done"),
                            percent = obj.optInt("percent"),
                            speed = obj.optLong("speed"),
                            savedPath = obj.optString("saved_path"),
                            filePath = obj.optString("file_path"),
                            errorMsg = obj.optString("error_msg"),
                            createdAt = obj.optLong("created_at")
                        )
                    )
                }
                host.uiState.update { it.copy(fileTransfers = list) }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error loading file transfers: ${e.message}")
            }
        }
    }

    override fun deleteTransfer(sessionId: String) {
        host.scope.launch(Dispatchers.IO) {
            try {
                host.requireOrGetEngine()?.deleteTransfer(sessionId)
                loadFileTransfers()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error deleting transfer: ${e.message}")
            }
        }
    }

    override fun onIncomingFileOffer(offerJSON: String?) {
        if (offerJSON.isNullOrBlank()) return
        host.scope.launch(Dispatchers.Main) {
            try {
                val obj = JSONObject(offerJSON)
                val sessId = obj.optString("session_id", "")
                val fName = obj.optString("file_name", "")
                val fSize = obj.optLong("file_size", 0L)
                val sNick = obj.optString("sender_nick", "Peer")
                val sPK = obj.optString("sender_pk", "")
                val sNpub = obj.optString("sender_npub", "")
                val txt = obj.optString("text", "")

                val state = IncomingFileOfferState(
                    isIncoming = true,
                    sessionId = sessId,
                    fileName = fName,
                    fileSize = fSize,
                    senderNick = sNick,
                    senderPK = sPK,
                    senderNpub = sNpub,
                    text = txt
                )
                host.uiState.update { it.copy(incomingFileOffer = state) }
                CyberSoundFX.playFileOffer()
                host.showSystemNotification(
                    title = "📁 Incoming file from $sNick",
                    message = "$fName (${host.formatFileSize(fSize)})",
                    fromNick = sNick,
                    fromPK = sPK
                )
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error handling incoming file offer: ${e.message}")
            }
        }
    }

    override fun onP2PTransferUpdate(fileId: String?, status: String?, progress: Double, speed: String?) {
        Log.d("NostrGoldED", "P2P transfer update: $fileId, $status, $progress, speed=$speed")
        NostrCoreForegroundService.instance?.updateTransferProgress(fileId ?: "", status ?: "", progress, speed ?: "")

        val s = status?.lowercase()?.trim() ?: ""
        val isTransferring = (s == "transferring" || s == "transfer" || s == "pending") && progress < 100.0
        val isCompleted = (s == "completed" || s == "complete" || progress >= 100.0)
        val isFailed = (s == "error" || s == "failed" || s == "cancelled" || s == "cancel")

        host.scope.launch(Dispatchers.Main) {
            if (isTransferring) {
                host.uiState.update {
                    it.copy(
                        activeFileTransfer = ActiveFileTransferState(
                            isActive = true,
                            sessionId = fileId ?: "",
                            status = status ?: "",
                            progress = progress,
                            speed = speed ?: ""
                        )
                    )
                }
                loadFileTransfers()
            } else if (isCompleted) {
                if (host.uiState.value.activeFileTransfer != null) {
                    CyberSoundFX.playFileComplete()
                }
                host.loadChatMessages()
                loadDownloadedFiles()
                loadFileTransfers()
                host.uiState.update {
                    it.copy(
                        activeFileTransfer = null,
                        lastFailedTransfer = null,
                        statusMessage = "✅ File received and saved successfully!"
                    )
                }
                host.scope.launch(Dispatchers.IO) {
                    host.requireOrGetEngine()?.clearActiveFileProgress()
                }
            } else if (isFailed) {
                val currentTarget = host.uiState.value.activeChat.target
                loadFileTransfers()
                host.uiState.update {
                    it.copy(
                        activeFileTransfer = null,
                        lastFailedTransfer = FailedTransferInfo(
                            sessionId = fileId ?: "",
                            target = currentTarget,
                            errorMsg = "File transfer failed"
                        ),
                        statusMessage = if (s == "cancelled" || s == "cancel") "⚠️ File transfer cancelled" else "❌ File transfer error"
                    )
                }
                host.scope.launch(Dispatchers.IO) {
                    host.requireOrGetEngine()?.clearActiveFileProgress()
                }
            }
        }
    }

    override fun cancelActiveTransfer(sessionId: String) {
        val targetId = sessionId.ifBlank { host.uiState.value.activeFileTransfer?.sessionId ?: "" }
        host.uiState.update { it.copy(activeFileTransfer = null, lastFailedTransfer = null) }
        NostrCoreForegroundService.instance?.clearTransferNotification()
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine()
                if (targetId.isNotBlank()) {
                    eng?.cancelTransfer(targetId)
                } else {
                    eng?.rejectFileOffer("")
                }
                eng?.clearActiveFileProgress()
                host.loadChatMessages()
                loadFileTransfers()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Cancel transfer error: ${e.message}")
            }
        }
    }

    override fun retryFileTransfer(sessionId: String) {
        val targetId = sessionId.ifBlank { host.uiState.value.lastFailedTransfer?.sessionId ?: "" }
        host.uiState.update {
            it.copy(
                lastFailedTransfer = null,
                activeFileTransfer = ActiveFileTransferState(
                    isActive = true,
                    sessionId = targetId,
                    status = "Resuming transfer...",
                    progress = 0.0,
                    speed = "Requesting missing parts..."
                ),
                statusMessage = "🔄 Requesting missing file blocks..."
            )
        }
        NostrCoreForegroundService.instance?.acquireTransferLocks()
        host.scope.launch(Dispatchers.IO) {
            try {
                host.requireOrGetEngine()?.retryTransfer(targetId)
                host.loadChatMessages()
                loadFileTransfers()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Retry transfer failed: ${e.message}")
                host.uiState.update {
                    it.copy(
                        activeFileTransfer = null,
                        errorMessage = "Retry error: ${e.message}",
                        statusMessage = "❌ Retry error: ${e.message}"
                    )
                }
                loadFileTransfers()
            }
        }
    }

    override fun dismissFailedTransfer() {
        host.uiState.update { it.copy(lastFailedTransfer = null) }
    }

    override fun acceptIncomingFileOffer(sessionId: String) {
        val targetSession = sessionId.ifBlank { host.uiState.value.incomingFileOffer?.sessionId ?: "" }
        host.uiState.update { it.copy(incomingFileOffer = null) }
        NostrCoreForegroundService.instance?.acquireTransferLocks()
        host.scope.launch(Dispatchers.IO) {
            try {
                host.requireOrGetEngine()?.acceptFileOffer(targetSession)
                host.loadChatMessages()
                loadFileTransfers()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error accepting file offer: ${e.message}")
            }
        }
    }

    override fun rejectIncomingFileOffer(sessionId: String) {
        val targetSession = sessionId.ifBlank { host.uiState.value.incomingFileOffer?.sessionId ?: "" }
        host.uiState.update { it.copy(incomingFileOffer = null) }
        host.scope.launch(Dispatchers.IO) {
            try {
                host.requireOrGetEngine()?.rejectFileOffer(targetSession)
                loadFileTransfers()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error rejecting file offer: ${e.message}")
            }
        }
    }
}
