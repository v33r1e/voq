# VOQ Ringtone Asset

`ringtone.mp3` is a deterministic, procedurally synthesized ringtone generated entirely from pure mathematical waveforms by [`scripts/generate_ringtone.py`](../scripts/generate_ringtone.py) using only the Python standard library and metadata-free `ffmpeg` MP3 encoding.

## Provenance & License

- **Origin**: 100% original procedural synthesis created specifically for VOQ (zero third-party samples, zero external copyright encumbrances, zero AI-generated media).
- **License**: Dual-licensed under **GNU GPLv3** (matching VOQ) and **CC0-1.0** (Public Domain Dedication).
- **Metadata**: Stripped of all ID3, EXIF, C2PA, and encoder tags (`-map_metadata -1 -id3v2_version 0 -write_id3v1 0 -write_xing 0`).

## Regenerating from Source

To deterministically regenerate `music/ringtone.mp3` (and update embedded Desktop/Android copies):

```bash
python3 scripts/generate_ringtone.py
```

During `./build.sh` and `./scripts/build_mobile.sh`, `music/ringtone.mp3` is automatically embedded into the Desktop binary and Android APK (`res/raw/ringtone.mp3`).
