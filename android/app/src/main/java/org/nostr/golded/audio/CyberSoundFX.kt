package org.nostr.golded.audio

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import android.media.MediaPlayer
import android.net.Uri
import android.util.Log
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.io.File
import kotlin.math.PI
import kotlin.math.exp
import kotlin.math.sin

/**
 * CyberSoundFX: Procedural & Custom MP3 Audio Synthesizer for Android.
 * Generates pure 16-bit 44.1kHz PCM soundscapes on the fly, with support
 * for custom MP3 ringtones placed in res/raw/ringtone.mp3 or external storage.
 */
object CyberSoundFX {
    private const val TAG = "CyberSoundFX"
    private const val SAMPLE_RATE = 44100 // CD-quality audio sampling rate for procedural sound effects
    private val scope = CoroutineScope(Dispatchers.Default + kotlinx.coroutines.SupervisorJob())

    private var callRingtoneJob: Job? = null
    private var mediaPlayer: MediaPlayer? = null

    private val activeAudioTracks = java.util.Collections.synchronizedList(mutableListOf<AudioTrack>())

    /**
     * Plays raw 16-bit PCM mono samples via an ephemeral AudioTrack instance.
     *
     * @param samples Array of 16-bit PCM mono audio samples.
     * @param volume Linear volume scale between 0.0f and 1.0f.
     * @param isRingtone If true, routes audio to USAGE_NOTIFICATION_RINGTONE for incoming calls.
     */
    private fun playPCM(samples: ShortArray, volume: Float = 1.0f, isRingtone: Boolean = false) {
        scope.launch {
            var track: AudioTrack? = null
            try {
                val minBuf = AudioTrack.getMinBufferSize(SAMPLE_RATE, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_16BIT)
                val byteCount = maxOf(samples.size * 2, if (minBuf > 0) minBuf else samples.size * 2)
                val usage = if (isRingtone) AudioAttributes.USAGE_NOTIFICATION_RINGTONE else AudioAttributes.USAGE_ASSISTANCE_SONIFICATION
                track = AudioTrack.Builder()
                    .setAudioAttributes(
                        AudioAttributes.Builder()
                            .setUsage(usage)
                            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                            .build()
                    )
                    .setAudioFormat(
                        AudioFormat.Builder()
                            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                            .setSampleRate(SAMPLE_RATE)
                            .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                            .build()
                    )
                    .setBufferSizeInBytes(byteCount)
                    .setTransferMode(AudioTrack.MODE_STATIC)
                    .build()

                track.setVolume(volume.coerceIn(0f, 1f))
                track.write(samples, 0, samples.size)
                activeAudioTracks.add(track)
                track.play()

                val durationMs = (samples.size * 1000L) / SAMPLE_RATE + 200L
                delay(durationMs)
            } catch (e: Throwable) {
                Log.w(TAG, "Failed to play procedural sound: ${e.message}")
            } finally {
                track?.let {
                    activeAudioTracks.remove(it)
                    try { it.stop() } catch (_: Throwable) {}
                    try { it.release() } catch (_: Throwable) {}
                }
            }
        }
    }

    /**
     * Incoming DM sound disabled per user preference.
     */
    fun playIncomingDM() {
        // Disabled per user request
    }

    /**
     * Swift Cybernetic Confirmation Click (Message Sent / Relay Acknowledged)
     * High-tech 45ms pitch glide (800Hz -> 2100Hz) with transient click.
     */
    fun playSent() {
        scope.launch {
            val durationSec = 0.055
            val numSamples = (SAMPLE_RATE * durationSec).toInt()
            val samples = ShortArray(numSamples)

            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE
                val progress = t / durationSec
                val env = (1.0 - progress) * (1.0 - progress)

                // Exponential pitch glide 800Hz -> 2100Hz
                val freq = 800.0 * Math.pow(2100.0 / 800.0, progress)
                val tone = sin(2.0 * PI * freq * t)

                // High-tech transient pulse at start
                val click = if (i < 30) (if (i % 2 == 0) 0.8 else -0.8) else 0.0

                val mixed = (tone * 0.7 + click * 0.3) * env
                val clamped = (mixed * Short.MAX_VALUE * 0.7).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }
            playPCM(samples, 0.8f)
        }
    }

    /**
     * P2P Secure File Offer (Futuristic Encrypted Stream Ping)
     * Ascending 3-harmonic futuristic cyber-arpeggio (F#5, A#5, C#6) with resonant swell.
     */
    fun playFileOffer() {
        scope.launch {
            val durationSec = 0.65
            val numSamples = (SAMPLE_RATE * durationSec).toInt()
            val samples = ShortArray(numSamples)

            val notes = doubleArrayOf(739.99, 932.33, 1108.73) // F#5, A#5, C#6
            val noteDuration = 0.12

            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE
                var mixed = 0.0

                for ((idx, freq) in notes.withIndex()) {
                    val noteStart = idx * noteDuration
                    if (t >= noteStart) {
                        val dt = t - noteStart
                        val env = exp(-7.0 * dt)
                        val mod = sin(2.0 * PI * (freq * 1.5) * dt) * 0.25
                        mixed += sin(2.0 * PI * (freq + 80.0 * mod) * dt) * env * 0.4
                    }
                }

                val clamped = (mixed * Short.MAX_VALUE * 0.8).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }
            playPCM(samples, 0.9f)
        }
    }

    /**
     * P2P File Transfer Complete (Cyber-Burst Acknowledgment)
     * Dual chord cybernetic burst (880Hz + 1320Hz + 1760Hz).
     */
    fun playFileComplete() {
        scope.launch {
            val durationSec = 0.45
            val numSamples = (SAMPLE_RATE * durationSec).toInt()
            val samples = ShortArray(numSamples)

            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE
                val env = exp(-8.0 * t)

                val c1 = sin(2.0 * PI * 880.0 * t) * 0.4
                val c2 = sin(2.0 * PI * 1318.51 * t) * 0.35
                val c3 = sin(2.0 * PI * 1760.0 * t) * 0.25

                val mixed = (c1 + c2 + c3) * env
                val clamped = (mixed * Short.MAX_VALUE * 0.85).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }
            playPCM(samples, 0.85f)
        }
    }

    /**
     * Burn-on-Read / Message Self-Destruct (Decaying Cyber Glitch Fizzle)
     * Noise-modulated descending tone (1200Hz -> 150Hz) simulating quantum data dissolve.
     */
    fun playBurn() {
        scope.launch {
            val durationSec = 0.4
            val numSamples = (SAMPLE_RATE * durationSec).toInt()
            val samples = ShortArray(numSamples)

            var lastNoise = 0.0
            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE
                val progress = t / durationSec
                val env = (1.0 - progress) * exp(-3.0 * progress)

                // Downward frequency sweep
                val freq = 1200.0 * (1.0 - progress * 0.85)
                val tone = sin(2.0 * PI * freq * t)

                // Glitch noise filter
                val rawNoise = (Math.random() * 2.0 - 1.0)
                lastNoise = lastNoise * 0.7 + rawNoise * 0.3 // Lowpass noise

                val mixed = (tone * 0.5 + lastNoise * 0.5) * env
                val clamped = (mixed * Short.MAX_VALUE * 0.75).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }
            playPCM(samples, 0.8f)
        }
    }

    /**
     * Starts looping Ringtone for Incoming Voice Calls.
     * 1. Checks if custom MP3 exists in res/raw/ringtone.mp3 or external storage.
     * 2. If found, plays MP3 in a loop via MediaPlayer with USAGE_NOTIFICATION_RINGTONE.
     * 3. Otherwise falls back to procedural Cyber-Sonar synth.
     */
    @Synchronized
    fun startIncomingCallLoop(context: Context? = null) {
        if (mediaPlayer != null || callRingtoneJob?.isActive == true) {
            return
        }
        stopIncomingCallLoop()

        // 1. Try to play custom MP3 if context is provided
        if (context != null) {
            try {
                // A. Check soundUri via CallNotificationHelper.getCallSoundUri with USAGE_NOTIFICATION_RINGTONE
                try {
                    val soundUri = org.nostr.golded.service.CallNotificationHelper.getCallSoundUri(context)
                    val ringtoneAttributes = AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                        .build()

                    val mp = MediaPlayer().apply {
                        setAudioAttributes(ringtoneAttributes)
                        setDataSource(context, soundUri)
                        isLooping = true
                        setOnErrorListener { _, _, _ ->
                            stopIncomingCallLoop()
                            true
                        }
                        prepare()
                    }
                    mediaPlayer = mp
                    mp.start()
                    Log.i(TAG, "Playing ringtone from Uri: $soundUri with USAGE_NOTIFICATION_RINGTONE")
                    return
                } catch (e: Throwable) {
                    Log.w(TAG, "MediaPlayer(soundUri) error: ${e.message}, falling back to file checks")
                }

                // B. Check app files: sounds/ringtone.mp3
                val candidates = listOf(
                    File(context.getExternalFilesDir("sounds"), "ringtone.mp3"),
                    File(context.filesDir, "sounds/ringtone.mp3"),
                    File(context.filesDir, "ringtone.mp3")
                )
                for (file in candidates) {
                    if (file.exists() && file.length() > 0) {
                        val ringtoneAttributes = AudioAttributes.Builder()
                            .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                            .build()

                        val mp = MediaPlayer().apply {
                            setAudioAttributes(ringtoneAttributes)
                            setDataSource(context, Uri.fromFile(file))
                            isLooping = true
                            setOnErrorListener { _, _, _ ->
                                stopIncomingCallLoop()
                                true
                            }
                            prepare()
                        }
                        mediaPlayer = mp
                        mp.start()
                        Log.i(TAG, "Playing custom MP3 ringtone from ${file.absolutePath}")
                        return
                    }
                }
            } catch (e: Throwable) {
                Log.w(TAG, "Failed to initialize custom MP3 ringtone: ${e.message}")
            }
        }

        // 2. Fallback to procedural Cyber-Sonar 16-bit PCM synth
        callRingtoneJob = scope.launch {
            val durationSec = 0.85
            val numSamples = (SAMPLE_RATE * durationSec).toInt()
            val samples = ShortArray(numSamples)

            val notes = doubleArrayOf(440.0, 554.37, 659.25) // A4, C#5, E5
            val subDuration = 0.16

            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE
                var mixed = 0.0

                for ((idx, freq) in notes.withIndex()) {
                    val noteStart = idx * subDuration
                    if (t >= noteStart) {
                        val dt = t - noteStart
                        val env = exp(-8.0 * dt)
                        val mod = sin(2.0 * PI * (freq * 2.0) * dt) * 0.2
                        mixed += sin(2.0 * PI * (freq + 60.0 * mod) * dt) * env * 0.45
                    }
                }
                val clamped = (mixed * Short.MAX_VALUE * 0.85).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }

            while (isActive) {
                playPCM(samples, 0.95f, isRingtone = true)
                delay(2200)
            }
        }
    }

    @Synchronized
    fun stopIncomingCallLoop() {
        val mp = mediaPlayer
        mediaPlayer = null
        try {
            mp?.stop()
        } catch (_: Throwable) {}
        try {
            mp?.reset()
        } catch (_: Throwable) {}
        try {
            mp?.release()
        } catch (_: Throwable) {}

        callRingtoneJob?.cancel()
        callRingtoneJob = null

        // Unconditionally terminate any pending procedural AudioTracks
        synchronized(activeAudioTracks) {
            for (t in activeAudioTracks) {
                try { t.stop() } catch (_: Throwable) {}
                try { t.release() } catch (_: Throwable) {}
            }
            activeAudioTracks.clear()
        }
    }

    private var dialingToneJob: Job? = null
    private var dialingMediaPlayer: MediaPlayer? = null

    /**
     * Cyberpunk Dialing / Ringback Tone (Outgoing Call / Relay Waiting / Reconnecting)
     * Rhythmic 1.15s soft dual-harmonic chord (432Hz + 648Hz) with warm 216Hz sub and 4.2Hz FM quantum shimmer,
     * followed by 2.35s quiet gap (3.5s cycle). Completely non-intrusive and relaxing.
     */
    @Synchronized
    fun startDialingToneLoop(context: Context? = null) {
        if (dialingMediaPlayer != null || dialingToneJob?.isActive == true) {
            return
        }
        stopDialingToneLoop()

        // 1. Try to play embedded dialing.mp3 if context is available
        if (context != null) {
            try {
                var mp: MediaPlayer? = null
                try {
                    mp = MediaPlayer.create(context, org.nostr.golded.R.raw.dialing)
                } catch (e: Throwable) {
                    Log.w(TAG, "MediaPlayer.create with R.raw.dialing failed: ${e.message}")
                }
                if (mp == null) {
                    val resId = context.resources.getIdentifier("dialing", "raw", context.packageName)
                    if (resId != 0) {
                        try {
                            mp = MediaPlayer.create(context, resId)
                        } catch (_: Throwable) {}
                    }
                }
                if (mp == null) {
                    val candidates = listOf(
                        File(context.filesDir, "sounds/dialing.mp3"),
                        File(context.getExternalFilesDir("sounds"), "dialing.mp3"),
                        File(context.filesDir, "dialing.mp3")
                    )
                    for (f in candidates) {
                        if (f.exists() && f.length() > 0) {
                            try {
                                val uri = Uri.fromFile(f)
                                val testMp = MediaPlayer()
                                testMp.setDataSource(context, uri)
                                testMp.prepare()
                                mp = testMp
                                break
                            } catch (_: Throwable) {}
                        }
                    }
                }

                if (mp != null) {
                    val attrs = AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION_SIGNALLING)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                        .build()
                    try { mp.setAudioAttributes(attrs) } catch (_: Throwable) {}
                    mp.isLooping = true
                    mp.setVolume(0.40f, 0.40f)
                    mp.setOnErrorListener { _, _, _ ->
                        stopDialingToneLoop()
                        true
                    }
                    dialingMediaPlayer = mp
                    mp.start()
                    Log.i(TAG, "Playing dialing ringback tone via MediaPlayer (dialing.mp3)")
                    return
                }
            } catch (e: Throwable) {
                Log.w(TAG, "MediaPlayer dialing tone failed: ${e.message}, falling back to procedural synth")
            }
        }

        // 2. Procedural 16-bit 44.1kHz PCM classic telephone dialing loop (425 Hz GOST / standard)
        dialingToneJob = scope.launch {
            val toneSec = 1.00
            val numSamples = (SAMPLE_RATE * toneSec).toInt()
            val samples = ShortArray(numSamples)
            val attackSamples = (SAMPLE_RATE * 0.025).toInt()
            val releaseSamples = (SAMPLE_RATE * 0.025).toInt()

            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE

                // Smooth raised cosine envelope without clicks
                val env = when {
                    i < attackSamples -> 0.5 * (1.0 - Math.cos(PI * i / attackSamples))
                    i > (numSamples - releaseSamples) -> {
                        val dt = (i - (numSamples - releaseSamples)).toDouble()
                        0.5 * (1.0 + Math.cos(PI * dt / releaseSamples))
                    }
                    else -> 1.0
                }

                // Friendly 425 Hz telephone tone + warm subtle 2nd harmonic (850 Hz)
                val primary = sin(2.0 * PI * 425.0 * t) * 0.88
                val harmonic = sin(2.0 * PI * 850.0 * t) * 0.08

                val mixed = (primary + harmonic) * env * 0.40
                val clamped = (mixed * Short.MAX_VALUE).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }

            while (isActive) {
                playPCM(samples, 0.40f, isRingtone = false)
                delay(4500) // 1.0s tone + 3.5s silence (standard 4.5s cadence)
            }
        }
    }

    @Synchronized
    fun stopDialingToneLoop() {
        val mp = dialingMediaPlayer
        dialingMediaPlayer = null
        try { mp?.stop() } catch (_: Throwable) {}
        try { mp?.reset() } catch (_: Throwable) {}
        try { mp?.release() } catch (_: Throwable) {}

        dialingToneJob?.cancel()
        dialingToneJob = null
    }

    /**
     * Single Cyber Waiting Pulse (used when cycling relays or reconnecting)
     * A brief, elegant 420ms cyber-pulse indicating active route negotiation.
     */
    fun playWaitingPulse() {
        scope.launch {
            val durationSec = 0.42
            val numSamples = (SAMPLE_RATE * durationSec).toInt()
            val samples = ShortArray(numSamples)
            val attack = (SAMPLE_RATE * 0.05).toInt()
            val release = (SAMPLE_RATE * 0.09).toInt()

            for (i in 0 until numSamples) {
                val t = i.toDouble() / SAMPLE_RATE
                val env = when {
                    i < attack -> 0.5 * (1.0 - Math.cos(PI * i / attack))
                    i > (numSamples - release) -> {
                        val dt = (i - (numSamples - release)).toDouble()
                        0.5 * (1.0 + Math.cos(PI * dt / release))
                    }
                    else -> 1.0
                }
                val root = sin(2.0 * PI * 432.0 * t) * 0.5
                val fifth = sin(2.0 * PI * 648.0 * t) * 0.35
                val mixed = (root + fifth) * env * 0.38
                val clamped = (mixed * Short.MAX_VALUE).toInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
                samples[i] = clamped.toShort()
            }
            playPCM(samples, 0.38f)
        }
    }
}
