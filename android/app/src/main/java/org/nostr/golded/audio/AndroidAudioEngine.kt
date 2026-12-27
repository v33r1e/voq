package org.nostr.golded.audio

import android.annotation.SuppressLint
import android.content.Context
import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.AudioTrack
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AutomaticGainControl
import android.media.audiofx.NoiseSuppressor
import android.os.Build
import android.os.PowerManager
import android.util.Base64
import android.util.Log
import mobile.Engine
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

/**
 * AndroidAudioEngine manages low-latency hardware audio capture (AudioRecord)
 * and audio playback (AudioTrack) for encrypted Nostr BBS voice calls.
 *
 * Key features:
 * 1. 16kHz 16-bit mono PCM pipeline matched with Go core VoIP codec.
 * 2. Generational execution tokens to prevent thread race conditions during rapid call setup/teardown.
 * 3. Modern Android 12+ (API 31+) setCommunicationDevice speakerphone routing with legacy fallback.
 * 4. Zero-allocation reusable buffer pool for microphone capture to prevent garbage collection pauses.
 * 5. Hardware DSP acoustic echo cancellation (AEC), noise suppression (NS), and automatic gain control (AGC).
 * 6. Defensive exception handling preventing native audio driver crashes or null pointer dereferences.
 * 7. Hardware Proximity Screen-Off WakeLock: automatically blanks and locks screen when held to ear.
 */
object AndroidAudioEngine {
    private const val TAG = "AndroidAudioEngine"
    private const val SAMPLE_RATE = 16000
    private const val FRAME_BYTES = 1280 // 40ms @ 16kHz S16LE mono (640 samples * 2 bytes)

    private val isRunning = AtomicBoolean(false)
    private val isSpeakerphoneActive = AtomicBoolean(false)
    private val isGroupVoiceActive = AtomicBoolean(false)
    private val currentGeneration = AtomicInteger(0)

    private var recordThread: Thread? = null
    private var playThread: Thread? = null

    private var audioRecord: AudioRecord? = null
    private var audioTrack: AudioTrack? = null
    private var audioManager: AudioManager? = null

    private var echoCanceler: AcousticEchoCanceler? = null
    private var noiseSuppressor: NoiseSuppressor? = null
    private var gainControl: AutomaticGainControl? = null

    private var powerManager: PowerManager? = null
    private var proximityWakeLock: PowerManager.WakeLock? = null

    private fun initProximityWakeLock(context: Context) {
        try {
            if (powerManager == null) {
                powerManager = context.applicationContext.getSystemService(Context.POWER_SERVICE) as? PowerManager
            }
            val pm = powerManager ?: return
            if (proximityWakeLock == null) {
                if (pm.isWakeLockLevelSupported(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK)) {
                    proximityWakeLock = pm.newWakeLock(
                        PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK,
                        "NostrGoldED::ProximityScreenOff"
                    ).apply {
                        setReferenceCounted(false)
                    }
                    Log.d(TAG, "Hardware Proximity Screen-Off WakeLock initialized successfully")
                } else {
                    Log.i(TAG, "Hardware Proximity Screen-Off WakeLock is not supported on this device")
                }
            }
        } catch (e: Throwable) {
            Log.w(TAG, "Failed to initialize proximity wake lock: ${e.message}")
        }
    }

    private fun updateProximityLock(isSpeakerphone: Boolean) {
        val lock = proximityWakeLock ?: return
        try {
            if (!isSpeakerphone && isRunning.get()) {
                if (!lock.isHeld) {
                    lock.acquire()
                    Log.d(TAG, "Proximity Screen-Off WakeLock ACQUIRED (earpiece active, screen turns off at ear)")
                }
            } else {
                if (lock.isHeld) {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
                        lock.release(PowerManager.RELEASE_FLAG_WAIT_FOR_NO_PROXIMITY)
                    } else {
                        lock.release()
                    }
                    Log.d(TAG, "Proximity Screen-Off WakeLock RELEASED (speakerphone=$isSpeakerphone, running=${isRunning.get()})")
                }
            }
        } catch (e: Throwable) {
            Log.w(TAG, "Error updating proximity wake lock: ${e.message}")
        }
    }

    private fun releaseProximityLock() {
        try {
            if (proximityWakeLock?.isHeld == true) {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
                    proximityWakeLock?.release(PowerManager.RELEASE_FLAG_WAIT_FOR_NO_PROXIMITY)
                } else {
                    proximityWakeLock?.release()
                }
                Log.d(TAG, "Proximity Screen-Off WakeLock released on call teardown")
            }
            proximityWakeLock = null
        } catch (e: Throwable) {
            Log.w(TAG, "Error releasing proximity wake lock: ${e.message}")
        }
    }

    /**
     * Initializes and starts hardware audio capture and playback for a voice call.
     *
     * @param context Application context for accessing system audio services.
     * @param engine Go mobile engine bridge instance for pushing mic audio and polling incoming playback PCM.
     */
    @SuppressLint("MissingPermission")
    @Synchronized
    fun start(context: Context, engine: Engine) {
        if (isGroupVoiceActive.get()) {
            Log.d(TAG, "Stopping active group voice before starting 1-on-1 call to avoid hardware contention")
            stop()
        }

        // If already running for active call, do not restart audio hardware
        if (isRunning.get()) {
            Log.d(TAG, "Android audio engine is already active, ensuring audio route: speakerphone=${isSpeakerphoneActive.get()}")
            setSpeakerphone(isSpeakerphoneActive.get())
            return
        }

        val myGen = currentGeneration.incrementAndGet()
        recordThread = null
        playThread = null

        try {
            initProximityWakeLock(context)
            audioManager = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
            audioManager?.mode = AudioManager.MODE_IN_COMMUNICATION

            // Route to earpiece by default
            setSpeakerphone(false)

            // 1. Configure AudioRecord with Multi-Source Fallback (VOICE_COMMUNICATION -> MIC -> DEFAULT)
            val minRecBuf = AudioRecord.getMinBufferSize(
                SAMPLE_RATE,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT
            )
            val recBufSize = maxOf(minRecBuf, FRAME_BYTES * 2)

            val candidateSources = intArrayOf(
                MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                MediaRecorder.AudioSource.MIC,
                MediaRecorder.AudioSource.DEFAULT
            )

            var record: AudioRecord? = null
            var activeSource = MediaRecorder.AudioSource.VOICE_COMMUNICATION

            for (src in candidateSources) {
                try {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                        val recBuilder = AudioRecord.Builder()
                            .setAudioSource(src)
                            .setAudioFormat(
                                AudioFormat.Builder()
                                    .setSampleRate(SAMPLE_RATE)
                                    .setChannelMask(AudioFormat.CHANNEL_IN_MONO)
                                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                                    .build()
                            )
                            .setBufferSizeInBytes(recBufSize)
                        val r = recBuilder.build()
                        if (r.state == AudioRecord.STATE_INITIALIZED) {
                            record = r
                            activeSource = src
                            Log.d(TAG, "AudioRecord (Builder) initialized successfully with source=$src")
                            break
                        } else {
                            try { r.release() } catch (_: Throwable) {}
                        }
                    } else {
                        val r = AudioRecord(
                            src,
                            SAMPLE_RATE,
                            AudioFormat.CHANNEL_IN_MONO,
                            AudioFormat.ENCODING_PCM_16BIT,
                            recBufSize
                        )
                        if (r.state == AudioRecord.STATE_INITIALIZED) {
                            record = r
                            activeSource = src
                            Log.d(TAG, "AudioRecord initialized successfully with audioSource=$src")
                            break
                        } else {
                            try { r.release() } catch (_: Throwable) {}
                        }
                    }
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to initialize AudioRecord with source $src: ${e.message}")
                }
            }

            if (record == null || record.state != AudioRecord.STATE_INITIALIZED) {
                Log.e(TAG, "Failed to initialize AudioRecord with any audio source")
                return
            }

            // Attach hardware/OS AcousticEchoCanceler, NoiseSuppressor, and AGC
            val sessionId = record.audioSessionId
            if (AcousticEchoCanceler.isAvailable()) {
                try {
                    echoCanceler = AcousticEchoCanceler.create(sessionId)?.apply {
                        enabled = true
                    }
                    Log.d(TAG, "AcousticEchoCanceler enabled on session $sessionId")
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to enable AcousticEchoCanceler: ${e.message}")
                }
            }
            if (NoiseSuppressor.isAvailable()) {
                try {
                    noiseSuppressor = NoiseSuppressor.create(sessionId)?.apply {
                        enabled = true
                    }
                    Log.d(TAG, "Hardware NoiseSuppressor enabled on session $sessionId")
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to enable NoiseSuppressor: ${e.message}")
                }
            }
            if (AutomaticGainControl.isAvailable()) {
                try {
                    val agcEnabled = !isSpeakerphoneActive.get()
                    gainControl = AutomaticGainControl.create(sessionId)?.apply {
                        enabled = agcEnabled
                    }
                    Log.d(TAG, "Hardware AutomaticGainControl initialized (enabled=$agcEnabled) on session $sessionId")
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to enable AutomaticGainControl: ${e.message}")
                }
            }

            // 2. Configure AudioTrack for low-latency voice communication playout (< 30ms hardware delay)
            val minTrackBuf = AudioTrack.getMinBufferSize(
                SAMPLE_RATE,
                AudioFormat.CHANNEL_OUT_MONO,
                AudioFormat.ENCODING_PCM_16BIT
            )
            val trackBufSize = maxOf(minTrackBuf, FRAME_BYTES * 2)

            var track: AudioTrack? = null
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                try {
                    val trackBuilder = AudioTrack.Builder()
                        .setAudioAttributes(
                            AudioAttributes.Builder()
                                .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                                .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                                .build()
                        )
                        .setAudioFormat(
                            AudioFormat.Builder()
                                .setSampleRate(SAMPLE_RATE)
                                .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                                .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                                .build()
                        )
                        .setBufferSizeInBytes(trackBufSize)
                        .setTransferMode(AudioTrack.MODE_STREAM)
                        .setSessionId(sessionId)
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                        trackBuilder.setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY)
                    }
                    val t = trackBuilder.build()
                    if (t.state == AudioTrack.STATE_INITIALIZED) {
                        track = t
                        Log.d(TAG, "AudioTrack (Builder) initialized successfully with size=$trackBufSize, sessionId=$sessionId, lowLatency=true")
                    }
                } catch (e: Throwable) {
                    Log.w(TAG, "AudioTrack.Builder failed: ${e.message}")
                }
            }

            if (track == null) {
                track = AudioTrack(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                        .build(),
                    AudioFormat.Builder()
                        .setSampleRate(SAMPLE_RATE)
                        .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                        .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                        .build(),
                    trackBufSize,
                    AudioTrack.MODE_STREAM,
                    sessionId
                )
            }

            if (track.state != AudioTrack.STATE_INITIALIZED) {
                Log.e(TAG, "Failed to initialize AudioTrack")
                try { record.release() } catch (_: Throwable) {}
                try { track.release() } catch (_: Throwable) {}
                return
            }

            // On Android 8.0+ (API 26+), configure low-latency hardware buffer frame count
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                try {
                    val frameCapacity = track.bufferCapacityInFrames
                    val targetFrames = maxOf(minTrackBuf / 2, (FRAME_BYTES * 2) / 2)
                    if (targetFrames > 0 && targetFrames <= frameCapacity) {
                        track.setBufferSizeInFrames(targetFrames)
                        Log.d(TAG, "AudioTrack setBufferSizeInFrames: $targetFrames / $frameCapacity")
                    }
                } catch (_: Throwable) {}
            }

            try {
                track.setVolume(1.0f)
            } catch (_: Throwable) {}

            audioRecord = record
            audioTrack = track
            isRunning.set(true)
            updateProximityLock(isSpeakerphoneActive.get())

            try {
                record.startRecording()
                Log.d(TAG, "AudioRecord startRecording state: ${record.recordingState}")
            } catch (e: Throwable) {
                Log.e(TAG, "Error starting AudioRecord: ${e.message}", e)
            }

            try {
                track.play()
                Log.d(TAG, "AudioTrack play state: ${track.playState}")
            } catch (e: Throwable) {
                Log.e(TAG, "Error starting AudioTrack: ${e.message}", e)
            }

            // 3. Microphone Recording Loop: AudioRecord -> Go Mobile Engine with Zero-Allocation Buffer Pool
            val localRecord = record
            recordThread = Thread({
                try {
                    android.os.Process.setThreadPriority(android.os.Process.THREAD_PRIORITY_URGENT_AUDIO)
                    // Pre-allocate 4 reusable buffers to prevent GC allocations during active calls
                    val bufferPool = Array(4) { ByteArray(FRAME_BYTES) }
                    var poolIdx = 0
                    var packetCount = 0

                    while (isRunning.get() && currentGeneration.get() == myGen) {
                        try {
                            if (localRecord.recordingState != AudioRecord.RECORDSTATE_RECORDING) {
                                if (isRunning.get()) {
                                    try { localRecord.startRecording() } catch (_: Throwable) {}
                                    Thread.sleep(20)
                                    continue
                                }
                                break
                            }
                            val targetBuf = bufferPool[poolIdx % bufferPool.size]
                            poolIdx++

                            val bytesRead = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                                localRecord.read(targetBuf, 0, targetBuf.size, AudioRecord.READ_BLOCKING)
                            } else {
                                localRecord.read(targetBuf, 0, targetBuf.size)
                            }
                            if (bytesRead > 0 && isRunning.get() && currentGeneration.get() == myGen) {
                                packetCount++
                                if (packetCount % 100 == 0) {
                                    Log.d(TAG, "Mic input (gen=$myGen): pkts=$packetCount, bytes=$bytesRead")
                                }
                                if (bytesRead == targetBuf.size) {
                                    engine.pushAudioInput(targetBuf)
                                } else {
                                    engine.pushAudioInput(targetBuf.copyOf(bytesRead))
                                }
                            } else if (bytesRead < 0) {
                                Log.w(TAG, "AudioRecord.read error code: $bytesRead")
                                Thread.sleep(10)
                            }
                        } catch (e: Throwable) {
                            Log.w(TAG, "Recording loop iteration exception: ${e.message}")
                            if (isRunning.get()) {
                                Thread.sleep(20)
                                continue
                            }
                            break
                        }
                    }
                } finally {
                    try {
                        if (localRecord.recordingState == AudioRecord.RECORDSTATE_RECORDING) {
                            localRecord.stop()
                        }
                    } catch (_: Throwable) {}
                    try { localRecord.release() } catch (_: Throwable) {}
                    Log.d(TAG, "AudioRecorder thread $myGen cleanly released hardware")
                }
            }, "NostrGoldED-AudioRecorder-$myGen").apply {
                priority = Thread.MAX_PRIORITY
                start()
            }

            // 4. Playback Loop: Ultra-low latency playout with immediate non-blocking dispatch
            val localTrack = track
            playThread = Thread({
                try {
                    android.os.Process.setThreadPriority(android.os.Process.THREAD_PRIORITY_URGENT_AUDIO)
                    var playbackPkts = 0

                    while (isRunning.get() && currentGeneration.get() == myGen) {
                        try {
                            if (localTrack.playState != AudioTrack.PLAYSTATE_PLAYING) {
                                if (isRunning.get()) {
                                    try { localTrack.play() } catch (_: Throwable) {}
                                    Thread.sleep(20)
                                    continue
                                }
                                break
                            }
                            val pcm = engine.pollAudioOutput()
                            if (pcm != null && pcm.isNotEmpty() && isRunning.get() && currentGeneration.get() == myGen) {
                                playbackPkts++
                                localTrack.write(pcm, 0, pcm.size, AudioTrack.WRITE_BLOCKING)

                                if (playbackPkts % 50 == 0) {
                                    Log.d(TAG, "Audio playback: frames=$playbackPkts, size=${pcm.size}")
                                }
                            } else {
                                // No audio ready in Go buffer (silence / inter-word pause):
                                // Sleep 8ms to let hardware buffer drain naturally, avoiding queue bloat
                                Thread.sleep(8)
                            }
                        } catch (e: Throwable) {
                            Log.w(TAG, "Playback loop iteration exception: ${e.message}")
                            if (isRunning.get()) {
                                Thread.sleep(20)
                                continue
                            }
                            break
                        }
                    }
                } finally {
                    try {
                        if (localTrack.playState == AudioTrack.PLAYSTATE_PLAYING) {
                            localTrack.pause()
                            localTrack.flush()
                            localTrack.stop()
                        }
                    } catch (_: Throwable) {}
                    try { localTrack.release() } catch (_: Throwable) {}
                    Log.d(TAG, "AudioPlayer thread $myGen cleanly released hardware")
                }
            }, "NostrGoldED-AudioPlayer-$myGen").apply {
                priority = Thread.MAX_PRIORITY
                start()
            }

            Log.i(TAG, "Android native voice audio engine started successfully (gen=$myGen, src=$activeSource, speakerphone=${isSpeakerphoneActive.get()}, 16kHz full-duplex)")
        } catch (e: Throwable) {
            Log.e(TAG, "Failed to start Android audio engine: ${e.message}", e)
            stop()
        }
    }

    /**
     * Toggles or sets speakerphone (loudspeaker vs earpiece) with Android 12+ API 31+ setCommunicationDevice support.
     *
     * @param enable True to route audio to loudspeaker, false for earpiece receiver.
     */
    fun setSpeakerphone(enable: Boolean) {
        isSpeakerphoneActive.set(enable)
        updateProximityLock(enable)
        try {
            // In loudspeaker mode, disable AGC to prevent Larsen acoustic feedback howling; enable on earpiece
            gainControl?.enabled = !enable
            Log.d(TAG, "Dynamic AGC updated for speakerphone=$enable: gainControl.enabled=${!enable}")
        } catch (e: Throwable) {
            Log.w(TAG, "Failed to update gainControl state for speakerphone: ${e.message}")
        }
        val am = audioManager ?: return
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                if (enable) {
                    val devices = am.availableCommunicationDevices
                    val speaker = devices.firstOrNull { it.type == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER }
                    if (speaker != null) {
                        am.setCommunicationDevice(speaker)
                        Log.d(TAG, "Set communication device to TYPE_BUILTIN_SPEAKER")
                    } else {
                        @Suppress("DEPRECATION")
                        am.isSpeakerphoneOn = true
                    }
                } else {
                    val devices = am.availableCommunicationDevices
                    val earpiece = devices.firstOrNull { it.type == AudioDeviceInfo.TYPE_BUILTIN_EARPIECE }
                    if (earpiece != null) {
                        am.setCommunicationDevice(earpiece)
                        Log.d(TAG, "Set communication device to TYPE_BUILTIN_EARPIECE")
                    } else {
                        am.clearCommunicationDevice()
                        @Suppress("DEPRECATION")
                        am.isSpeakerphoneOn = false
                    }
                }
            } else {
                @Suppress("DEPRECATION")
                am.isSpeakerphoneOn = enable
                Log.d(TAG, "Set legacy isSpeakerphoneOn=$enable")
            }
        } catch (e: Throwable) {
            Log.w(TAG, "Error setting speakerphone to $enable: ${e.message}")
        }
    }

    /**
     * Returns true if speakerphone is currently engaged.
     */
    fun isSpeakerphoneOn(): Boolean = isSpeakerphoneActive.get()

    /**
     * Stops hardware audio capture and playback, releasing all OS resources.
     */
    @Synchronized
    fun stop() {
        currentGeneration.incrementAndGet()
        isRunning.set(false)
        isSpeakerphoneActive.set(false)
        isGroupVoiceActive.set(false)
        releaseProximityLock()

        try {
            // Signal AudioRecord and AudioTrack to stop producing/consuming data
            try {
                if (audioRecord?.recordingState == AudioRecord.RECORDSTATE_RECORDING) {
                    audioRecord?.stop()
                }
            } catch (_: Throwable) {}

            try {
                if (audioTrack?.playState == AudioTrack.PLAYSTATE_PLAYING) {
                    audioTrack?.pause()
                    audioTrack?.flush()
                    audioTrack?.stop()
                }
            } catch (_: Throwable) {}

            recordThread?.interrupt()
            playThread?.interrupt()

            // Safely release hardware DSP effects
            try { echoCanceler?.release() } catch (_: Throwable) {}
            echoCanceler = null

            try { noiseSuppressor?.release() } catch (_: Throwable) {}
            noiseSuppressor = null

            try { gainControl?.release() } catch (_: Throwable) {}
            gainControl = null

            audioRecord = null
            audioTrack = null

            audioManager?.apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    clearCommunicationDevice()
                }
                mode = AudioManager.MODE_NORMAL
                @Suppress("DEPRECATION")
                isSpeakerphoneOn = false
            }
            audioManager = null

            Log.i(TAG, "Android native voice audio engine stopped cleanly")
        } catch (e: Throwable) {
            Log.w(TAG, "Error stopping audio engine: ${e.message}")
        }
    }

    /**
     * Returns true if the native audio capture/playback engine is running.
     */
    fun isRunning(): Boolean = isRunning.get()
    fun isAudioRunning(): Boolean = isRunning.get()

    /**
     * Starts hardware audio capture and playback for group voice rooms.
     */
    @SuppressLint("MissingPermission")
    @Synchronized
    fun startGroupVoice(context: Context, engine: Engine) {
        if (isRunning.get()) {
            stop()
        }

        isGroupVoiceActive.set(true)
        val myGen = currentGeneration.incrementAndGet()
        recordThread = null
        playThread = null

        try {
            initProximityWakeLock(context)
            audioManager = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
            audioManager?.mode = AudioManager.MODE_IN_COMMUNICATION
            setSpeakerphone(true) // Default to loudspeaker for group voice room conference

            if (androidx.core.content.ContextCompat.checkSelfPermission(
                    context,
                    android.Manifest.permission.RECORD_AUDIO
                ) != android.content.pm.PackageManager.PERMISSION_GRANTED
            ) {
                Log.e(TAG, "Cannot start group voice: RECORD_AUDIO permission is not granted")
                stop()
                return
            }

            val minRecBuf = AudioRecord.getMinBufferSize(
                SAMPLE_RATE,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT
            )
            val recBufSize = maxOf(minRecBuf, FRAME_BYTES * 2)

            val candidateSources = intArrayOf(
                MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                MediaRecorder.AudioSource.MIC,
                MediaRecorder.AudioSource.DEFAULT
            )

            var record: AudioRecord? = null
            var activeSource = MediaRecorder.AudioSource.VOICE_COMMUNICATION

            for (src in candidateSources) {
                try {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                        val recBuilder = AudioRecord.Builder()
                            .setAudioSource(src)
                            .setAudioFormat(
                                AudioFormat.Builder()
                                    .setSampleRate(SAMPLE_RATE)
                                    .setChannelMask(AudioFormat.CHANNEL_IN_MONO)
                                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                                    .build()
                            )
                            .setBufferSizeInBytes(recBufSize)
                        val r = recBuilder.build()
                        if (r.state == AudioRecord.STATE_INITIALIZED) {
                            record = r
                            activeSource = src
                            Log.d(TAG, "GroupVoice AudioRecord (Builder) initialized successfully with source=$src")
                            break
                        } else {
                            try { r.release() } catch (_: Throwable) {}
                        }
                    } else {
                        val r = AudioRecord(
                            src,
                            SAMPLE_RATE,
                            AudioFormat.CHANNEL_IN_MONO,
                            AudioFormat.ENCODING_PCM_16BIT,
                            recBufSize
                        )
                        if (r.state == AudioRecord.STATE_INITIALIZED) {
                            record = r
                            activeSource = src
                            Log.d(TAG, "GroupVoice AudioRecord initialized successfully with audioSource=$src")
                            break
                        } else {
                            try { r.release() } catch (_: Throwable) {}
                        }
                    }
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to initialize GroupVoice AudioRecord with source $src: ${e.message}")
                }
            }

            if (record == null || record.state != AudioRecord.STATE_INITIALIZED) {
                Log.e(TAG, "Failed to initialize GroupVoice AudioRecord with any audio source")
                stop()
                return
            }

            val sessionId = record.audioSessionId
            val minTrackBuf = AudioTrack.getMinBufferSize(
                SAMPLE_RATE,
                AudioFormat.CHANNEL_OUT_MONO,
                AudioFormat.ENCODING_PCM_16BIT
            )
            val trackBufSize = maxOf(minTrackBuf, FRAME_BYTES * 2)

            var track: AudioTrack? = null
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                try {
                    val trackBuilder = AudioTrack.Builder()
                        .setAudioAttributes(
                            AudioAttributes.Builder()
                                .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                                .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                                .build()
                        )
                        .setAudioFormat(
                            AudioFormat.Builder()
                                .setSampleRate(SAMPLE_RATE)
                                .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                                .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                                .build()
                        )
                        .setBufferSizeInBytes(trackBufSize)
                        .setTransferMode(AudioTrack.MODE_STREAM)
                        .setSessionId(sessionId)
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                        trackBuilder.setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY)
                    }
                    val t = trackBuilder.build()
                    if (t.state == AudioTrack.STATE_INITIALIZED) {
                        track = t
                        Log.d(TAG, "GroupVoice AudioTrack (Builder) initialized successfully with size=$trackBufSize, sessionId=$sessionId, lowLatency=true")
                    }
                } catch (e: Throwable) {
                    Log.w(TAG, "GroupVoice AudioTrack.Builder failed: ${e.message}")
                }
            }

            if (track == null) {
                val t = AudioTrack(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                        .build(),
                    AudioFormat.Builder()
                        .setSampleRate(SAMPLE_RATE)
                        .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                        .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                        .build(),
                    trackBufSize,
                    AudioTrack.MODE_STREAM,
                    sessionId
                )
                if (t.state == AudioTrack.STATE_INITIALIZED) {
                    track = t
                } else {
                    try { t.release() } catch (_: Throwable) {}
                }
            }

            if (track == null || track.state != AudioTrack.STATE_INITIALIZED) {
                Log.e(TAG, "Failed to initialize GroupVoice AudioTrack")
                try { record.release() } catch (_: Throwable) {}
                stop()
                return
            }
            if (AcousticEchoCanceler.isAvailable()) {
                try {
                    echoCanceler = AcousticEchoCanceler.create(sessionId)?.apply {
                        enabled = true
                    }
                    Log.d(TAG, "GroupVoice AcousticEchoCanceler enabled on session $sessionId")
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to enable GroupVoice AcousticEchoCanceler: ${e.message}")
                }
            }
            if (NoiseSuppressor.isAvailable()) {
                try {
                    noiseSuppressor = NoiseSuppressor.create(sessionId)?.apply {
                        enabled = true
                    }
                    Log.d(TAG, "GroupVoice NoiseSuppressor enabled on session $sessionId")
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to enable GroupVoice NoiseSuppressor: ${e.message}")
                }
            }
            if (AutomaticGainControl.isAvailable()) {
                try {
                    val agcEnabled = !isSpeakerphoneActive.get()
                    gainControl = AutomaticGainControl.create(sessionId)?.apply {
                        enabled = agcEnabled
                    }
                    Log.d(TAG, "GroupVoice AutomaticGainControl initialized (enabled=$agcEnabled) on session $sessionId")
                } catch (e: Throwable) {
                    Log.w(TAG, "Failed to enable GroupVoice AutomaticGainControl: ${e.message}")
                }
            }

            audioRecord = record
            audioTrack = track
            isRunning.set(true)
            updateProximityLock(isSpeakerphoneActive.get())

            record.startRecording()
            track.play()

            // Mic recording loop -> injects raw PCM directly into Go audio pipeline
            recordThread = Thread({
                try {
                    android.os.Process.setThreadPriority(android.os.Process.THREAD_PRIORITY_URGENT_AUDIO)
                    val buffer = ByteArray(FRAME_BYTES)
                    while (isRunning.get() && isGroupVoiceActive.get() && currentGeneration.get() == myGen) {
                        val bytesRead = record.read(buffer, 0, buffer.size)
                        if (bytesRead > 0 && isRunning.get() && currentGeneration.get() == myGen) {
                            val chunk = if (bytesRead == buffer.size) buffer else buffer.copyOf(bytesRead)
                            engine.pushAudioInput(chunk)
                        } else if (bytesRead < 0) {
                            Thread.sleep(10)
                        }
                    }
                } catch (_: Throwable) {
                } finally {
                    try { record.stop() } catch (_: Throwable) {}
                    try { record.release() } catch (_: Throwable) {}
                }
            }, "GroupVoice-Recorder-$myGen").apply {
                priority = Thread.MAX_PRIORITY
                start()
            }

            // Playback thread -> polls engine.pollAudioOutput() with low-latency AudioTrack playout
            val localTrack = track
            playThread = Thread({
                try {
                    android.os.Process.setThreadPriority(android.os.Process.THREAD_PRIORITY_URGENT_AUDIO)
                    while (isRunning.get() && isGroupVoiceActive.get() && currentGeneration.get() == myGen) {
                        try {
                            if (localTrack.playState != AudioTrack.PLAYSTATE_PLAYING) {
                                if (isRunning.get() && isGroupVoiceActive.get()) {
                                    try { localTrack.play() } catch (_: Throwable) {}
                                    Thread.sleep(20)
                                    continue
                                }
                                break
                            }
                            val pcm = engine.pollAudioOutput()
                            if (pcm != null && pcm.isNotEmpty() && isRunning.get() && currentGeneration.get() == myGen) {
                                localTrack.write(pcm, 0, pcm.size, AudioTrack.WRITE_BLOCKING)
                            } else {
                                Thread.sleep(8)
                            }
                        } catch (e: Throwable) {
                            if (isRunning.get() && isGroupVoiceActive.get()) {
                                Thread.sleep(20)
                                continue
                            }
                            break
                        }
                    }
                } finally {
                    try {
                        if (localTrack.playState == AudioTrack.PLAYSTATE_PLAYING) {
                            localTrack.pause()
                            localTrack.flush()
                            localTrack.stop()
                        }
                    } catch (_: Throwable) {}
                    try { localTrack.release() } catch (_: Throwable) {}
                }
            }, "GroupVoice-Player-$myGen").apply {
                priority = Thread.MAX_PRIORITY
                start()
            }

            Log.i(TAG, "Group voice native audio started successfully (gen=$myGen)")
        } catch (e: Throwable) {
            Log.e(TAG, "Failed to start group voice native audio: ${e.message}", e)
            stop()
        }
    }

    /**
     * Plays decoded incoming PCM audio frames from group voice room.
     */
    fun playGroupVoicePCM(pcmBytes: ByteArray) {
        if (!isRunning.get() || !isGroupVoiceActive.get()) return
        if (playThread != null) return // Pulled smoothly by playThread via engine.pollAudioOutput()
        val track = audioTrack ?: return
        try {
            track.write(pcmBytes, 0, pcmBytes.size)
        } catch (e: Throwable) {
            Log.w(TAG, "Error playing group voice PCM: ${e.message}")
        }
    }

    /**
     * Stops group voice session.
     */
    fun stopGroupVoice() {
        if (isGroupVoiceActive.get()) {
            stop()
        }
    }
}
