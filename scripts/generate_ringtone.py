#!/usr/bin/env python3
"""VOQ Procedural Ringtone Generator (Deterministic FOSS Audio)

License: Dual-licensed under GNU GPLv3 (same as VOQ) and CC0-1.0 Public Domain.
Author:  VOQ project contributors (v33r1e/voq)

Synthesizes a lightweight, seamless 6-second futuristic quantum chime ringtone
from pure mathematical waveforms using only the Python standard library, then
encodes a clean, metadata-free MP3 via ffmpeg (zero ID3, EXIF, C2PA, or Xing
encoder tags).

Usage:
    python3 scripts/generate_ringtone.py
    python3 scripts/generate_ringtone.py --output music/ringtone.mp3
    python3 scripts/generate_ringtone.py --wav /tmp/ringtone.wav --no-mp3
"""

from __future__ import annotations

import argparse
import hashlib
import math
import shutil
import struct
import subprocess
import sys
import tempfile
import wave
from pathlib import Path

SAMPLE_RATE = 44100
DURATION_SEC = 6.0
NUM_SAMPLES = int(SAMPLE_RATE * DURATION_SEC)
TWO_PI = 2.0 * math.pi


def _bell_voice(
    buf_l: list[float],
    buf_r: list[float],
    start_sec: float,
    dur_sec: float,
    freq: float,
    amp: float,
    pan: float = 0.0,
    mod_index: float = 1.6,
) -> None:
    """Render a crystalline FM glass-bell note with smooth attack and decay."""
    start_idx = max(0, int(start_sec * SAMPLE_RATE))
    end_idx = min(NUM_SAMPLES, int((start_sec + dur_sec) * SAMPLE_RATE))
    if end_idx <= start_idx:
        return

    attack = 0.008
    decay_tau = dur_sec * 0.34
    mod_tau = dur_sec * 0.16

    # Stereo equal-power pan (-1.0 left .. +1.0 right)
    angle = (pan + 1.0) * (math.pi * 0.25)
    gain_l = amp * math.cos(angle)
    gain_r = amp * math.sin(angle)

    # Subtle stereo chorus detune for spaciousness
    w_c_l = TWO_PI * (freq - 0.35)
    w_c_r = TWO_PI * (freq + 0.35)
    w_m = TWO_PI * (freq * 2.0)
    w_h3 = TWO_PI * (freq * 3.0)

    for i in range(start_idx, end_idx):
        t = (i - start_idx) / SAMPLE_RATE
        env_atk = 1.0 if t >= attack else (t / attack)
        env = env_atk * math.exp(-t / decay_tau)
        # Smooth tail taper in final 40ms to guarantee zero click
        rem = dur_sec - t
        if rem < 0.04:
            env *= max(0.0, rem / 0.04)

        m_env = mod_index * math.exp(-t / mod_tau)
        mod = m_env * math.sin(w_m * t)

        s_l = math.sin(w_c_l * t + mod) + 0.14 * math.sin(w_h3 * t) * math.exp(-t / (decay_tau * 0.5))
        s_r = math.sin(w_c_r * t + mod) + 0.14 * math.sin(w_h3 * t) * math.exp(-t / (decay_tau * 0.5))

        buf_l[i] += s_l * env * gain_l
        buf_r[i] += s_r * env * gain_r


def _warm_pad(
    buf_l: list[float],
    buf_r: list[float],
    start_sec: float,
    dur_sec: float,
    freq: float,
    amp: float,
) -> None:
    """Render a soft, rounded low harmonic pad supporting the chime phrases."""
    start_idx = max(0, int(start_sec * SAMPLE_RATE))
    end_idx = min(NUM_SAMPLES, int((start_sec + dur_sec) * SAMPLE_RATE))
    if end_idx <= start_idx:
        return

    attack = 0.18
    release = 0.65
    w1_l = TWO_PI * (freq - 0.25)
    w1_r = TWO_PI * (freq + 0.25)
    w2 = TWO_PI * (freq * 2.0)

    for i in range(start_idx, end_idx):
        t = (i - start_idx) / SAMPLE_RATE
        rem = dur_sec - t
        env = 1.0
        if t < attack:
            env *= 0.5 * (1.0 - math.cos(math.pi * t / attack))
        if rem < release:
            env *= 0.5 * (1.0 - math.cos(math.pi * max(0.0, rem) / release))

        val_l = 0.80 * math.sin(w1_l * t) + 0.20 * math.sin(w2 * t)
        val_r = 0.80 * math.sin(w1_r * t) + 0.20 * math.sin(w2 * t)
        buf_l[i] += val_l * env * amp
        buf_r[i] += val_r * env * amp


def _apply_stereo_delay(buf_l: list[float], buf_r: list[float]) -> None:
    """Add a clean deterministic ping-pong ambient delay tail."""
    taps = [
        (int(0.115 * SAMPLE_RATE), 0.24, True),
        (int(0.230 * SAMPLE_RATE), 0.15, False),
        (int(0.365 * SAMPLE_RATE), 0.09, True),
    ]
    dry_l = buf_l[:]
    dry_r = buf_r[:]
    for delay, gain, cross in taps:
        for i in range(delay, NUM_SAMPLES):
            if cross:
                buf_l[i] += dry_r[i - delay] * gain
                buf_r[i] += dry_l[i - delay] * gain
            else:
                buf_l[i] += dry_l[i - delay] * gain
                buf_r[i] += dry_r[i - delay] * gain


def synthesize_stereo_pcm() -> bytes:
    """Synthesize deterministic 16-bit signed stereo PCM frames."""
    buf_l = [0.0] * NUM_SAMPLES
    buf_r = [0.0] * NUM_SAMPLES

    # Phrase 1 (0.05s - 2.40s): D minor 9 ascending quantum chime
    _warm_pad(buf_l, buf_r, 0.05, 2.25, 146.832, 0.18)  # D3
    _warm_pad(buf_l, buf_r, 0.05, 2.25, 220.000, 0.10)  # A3
    phrase_1 = [
        (0.06, 1.10, 587.330, 0.34, -0.35),  # D5
        (0.24, 1.10, 880.000, 0.32, +0.30),  # A5
        (0.42, 1.15, 698.456, 0.30, -0.20),  # F5
        (0.60, 1.35, 1046.502, 0.33, +0.40), # C6
        (0.84, 1.55, 880.000, 0.28, 0.00),   # A5
    ]
    for start, dur, freq, amp, pan in phrase_1:
        _bell_voice(buf_l, buf_r, start, dur, freq, amp, pan=pan)

    # Phrase 2 (2.95s - 5.45s): Harmonic lift resolving cleanly to D6
    _warm_pad(buf_l, buf_r, 2.95, 2.35, 146.832, 0.18)  # D3
    _warm_pad(buf_l, buf_r, 2.95, 2.35, 293.665, 0.09)  # D4
    phrase_2 = [
        (2.96, 1.10, 587.330, 0.34, -0.35),  # D5
        (3.14, 1.10, 880.000, 0.32, +0.30),  # A5
        (3.32, 1.15, 783.991, 0.31, -0.25),  # G5
        (3.50, 1.35, 1318.510, 0.31, +0.38), # E6
        (3.74, 1.75, 1174.659, 0.34, 0.00),  # D6
    ]
    for start, dur, freq, amp, pan in phrase_2:
        _bell_voice(buf_l, buf_r, start, dur, freq, amp, pan=pan)

    _apply_stereo_delay(buf_l, buf_r)

    # Smooth loop boundary fade-in (12ms) and fade-out (90ms)
    fade_in = int(0.012 * SAMPLE_RATE)
    fade_out = int(0.090 * SAMPLE_RATE)
    for i in range(fade_in):
        g = i / fade_in
        buf_l[i] *= g
        buf_r[i] *= g
    for i in range(fade_out):
        idx = NUM_SAMPLES - 1 - i
        g = i / fade_out
        buf_l[idx] *= g
        buf_r[idx] *= g

    # Peak normalize to -1.5 dBFS (0.841) with soft tanh ceiling for headroom
    peak = max(
        max((abs(x) for x in buf_l), default=1e-9),
        max((abs(x) for x in buf_r), default=1e-9),
        1e-9,
    )
    scale = 0.841 / peak

    pcm = bytearray(NUM_SAMPLES * 4)
    pack = struct.pack_into
    for i in range(NUM_SAMPLES):
        sl = max(-1.0, min(1.0, math.tanh(buf_l[i] * scale * 1.05)))
        sr = max(-1.0, min(1.0, math.tanh(buf_r[i] * scale * 1.05)))
        pack("<hh", pcm, i * 4, int(round(sl * 32767.0)), int(round(sr * 32767.0)))
    return bytes(pcm)


def write_wav(path: Path, pcm: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with wave.open(str(path), "wb") as wf:
        wf.setnchannels(2)
        wf.setsampwidth(2)
        wf.setframerate(SAMPLE_RATE)
        wf.writeframes(pcm)


def encode_clean_mp3(wav_path: Path, mp3_path: Path, bitrate: str = "96k") -> None:
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        raise RuntimeError(
            "ffmpeg is required to encode metadata-free MP3. "
            "Install ffmpeg or pass --wav <path> --no-mp3."
        )
    mp3_path.parent.mkdir(parents=True, exist_ok=True)
    cmd = [
        ffmpeg,
        "-y",
        "-v",
        "error",
        "-i",
        str(wav_path),
        "-vn",
        "-sn",
        "-dn",
        "-c:a",
        "libmp3lame",
        "-b:a",
        bitrate,
        "-ar",
        str(SAMPLE_RATE),
        "-ac",
        "2",
        "-map_metadata",
        "-1",
        "-id3v2_version",
        "0",
        "-write_id3v1",
        "0",
        "-write_xing",
        "0",
        "-fflags",
        "+bitexact",
        "-flags:a",
        "+bitexact",
        str(mp3_path),
    ]
    subprocess.run(cmd, check=True)


def main() -> int:
    repo_root = Path(__file__).resolve().parent.parent
    parser = argparse.ArgumentParser(
        description="Deterministically generate VOQ's FOSS procedural ringtone."
    )
    parser.add_argument(
        "--output",
        type=Path,
        default=repo_root / "music" / "ringtone.mp3",
        help="Destination MP3 path (default: music/ringtone.mp3)",
    )
    parser.add_argument(
        "--wav",
        type=Path,
        default=None,
        help="Optional path to also write raw uncompressed PCM WAV",
    )
    parser.add_argument(
        "--no-mp3",
        action="store_true",
        help="Skip MP3 encoding (requires --wav)",
    )
    parser.add_argument(
        "--bitrate",
        default="96k",
        help="MP3 bitrate passed to libmp3lame (default: 96k)",
    )
    parser.add_argument(
        "--no-sync",
        action="store_true",
        help="Do not copy the generated MP3 to embedded Android/Desktop resource paths",
    )
    args = parser.parse_args()

    if args.no_mp3 and args.wav is None:
        print("Error: --no-mp3 requires --wav <path>", file=sys.stderr)
        return 1

    pcm = synthesize_stereo_pcm()
    pcm_sha256 = hashlib.sha256(pcm).hexdigest()

    if args.wav is not None:
        write_wav(args.wav, pcm)
        print(f"Wrote WAV: {args.wav} ({args.wav.stat().st_size} bytes, PCM SHA-256: {pcm_sha256})")

    if not args.no_mp3:
        if args.wav is not None:
            encode_clean_mp3(args.wav, args.output, bitrate=args.bitrate)
        else:
            with tempfile.TemporaryDirectory() as tmpdir:
                tmp_wav = Path(tmpdir) / "ringtone.wav"
                write_wav(tmp_wav, pcm)
                encode_clean_mp3(tmp_wav, args.output, bitrate=args.bitrate)

        mp3_bytes = args.output.read_bytes()
        mp3_sha256 = hashlib.sha256(mp3_bytes).hexdigest()
        print(
            f"Wrote clean MP3: {args.output} "
            f"({len(mp3_bytes)} bytes, SHA-256: {mp3_sha256}, PCM SHA-256: {pcm_sha256})"
        )

        if not args.no_sync and args.output.resolve() == (repo_root / "music" / "ringtone.mp3").resolve():
            sync_targets = [
                repo_root / "android" / "app" / "src" / "main" / "res" / "raw" / "ringtone.mp3",
                repo_root / "go" / "pkg" / "gui" / "web" / "sounds" / "ringtone.mp3",
                repo_root / "sounds" / "ringtone.mp3",
            ]
            for target in sync_targets:
                if target.parent.is_dir():
                    shutil.copy2(args.output, target)
                    print(f"Synced embedded ringtone: {target}")

    return 0


if __name__ == "__main__":
    sys.exit(main())
