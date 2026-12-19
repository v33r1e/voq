---
id: 07_voice_and_files
lang: en
areas:
  - EN.VOQ.GENERAL
  - EN.VOQ.ANNOUNCE
  - VOQ.VOX
  - VOQ.DEADROP
subject: "Voice Calls, Scrambler & Encrypted File Transfers"
pin: true
---
VOQ lets you make voice calls and exchange files with no central servers and no IP address leaks.

### Voice Calls (VoIP)
- **Two codecs:** **Opus HD** for crystal-clear audio on good links, and **Codec2 (1.2 kbps)** for ultra-weak networks, 2G/EDGE, and stable calls over Tor.
- **End-to-end encryption:** every voice frame is encrypted with `AES-256-GCM`.
- **IP protection:** in **Secret Mode (Tor-Only)**, direct P2P UDP is forcibly disabled — calls route through relays/Tor so peers never see your IP.
- **DSP Voice Scrambler:** toggle real-time voice distortion right during a call (**Cyber-Pitch / Robot / Radio**) to defeat voice biometrics and recognition.

### File Transfers (P2P / Deadrop)
- Every file is encrypted with a fresh 256-bit ephemeral key (`AES-256-GCM`), verified with `SHA-256`, and protected against Path Traversal attacks.
- Works both directly and over relay streams / Tor (without exposing your IP).
- **Attachment sanitization (Content Security):**
  - incoming photos are rebuilt via **Image CDR** (neutralizing hidden exploits);
  - outbound files are automatically stripped of **EXIF and GPS metadata**;
  - videos undergo safe remuxing, PDF/Office files are sanitized, and executables are blocked in strict mode.

**Recommendation:** for confidential files, use the **Paranoid** preset and verify your peer's key fingerprint before sending.

---
📥 **Download & install VOQ:** https://v33r1e.github.io/voq
