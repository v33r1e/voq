<div align="center">
  <h1>VOQ — Press &amp; Share Kit</h1>
  <p><strong>Want to help spread the word about VOQ? Copy, adapt, and share any of the ready-to-use messages below.</strong></p>
  <p>
    <strong>English</strong> ·
    <a href="PRESS_RELEASE_ru.md">Русский</a> ·
    <a href="PRESS_RELEASE_zh.md">中文</a> ·
    <a href="PRESS_RELEASE_fa.md">فارسی</a> ·
    <a href="PRESS_RELEASE_es.md">Español</a> ·
    <a href="PRESS_RELEASE_de.md">Deutsch</a> ·
    <a href="PRESS_RELEASE_pt.md">Português</a>
  </p>
  <p><a href="../../README.md">← Back to README</a> · <a href="https://v33r1e.github.io/voq/">Website &amp; Downloads</a></p>
</div>

---

## 1. One-Liner (Directories, Profiles, Awesome Lists)

```text
VOQ (Voice Over Quantum) — Serverless post-quantum messenger (secp256k1 + ML-KEM-768 + HQC-128), 1.2 kbps Codec2 VoIP + DSP voice scrambler, and FidoNet-style BBS over Nostr with fail-closed Tor mode. GPL-3.0.
https://v33r1e.github.io/voq/
```

---

## 2. Short Post (Nostr, Mastodon, X / Twitter)

```text
Meet VOQ — a serverless, post-quantum encrypted messenger, voice client, and BBS built on Nostr.

• Triple-hybrid PQC: secp256k1 + ML-KEM-768 + HQC-128
• Fail-closed Tor mode (zero clearnet leaks)
• 1.2 kbps Codec2 voice + real-time DSP voice scrambler
• No servers, no phone numbers, no FCM/APNs push

Desktop (macOS/Linux/Windows), Android & TUI · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## 3. Messenger Forward (Chat Groups & Friends)

```text
Sharing an interesting open-source project worth checking out: VOQ (Voice Over Quantum).

It's a decentralized messenger, voice app, and BBS over Nostr with no central servers, no phone number registration, and no Google/Apple push gateways.

What stands out:
- Triple-hybrid post-quantum encryption (secp256k1 + ML-KEM-768 + HQC-128) + Double Ratchet
- Built-in Tor fail-closed mode ("Secret" mode blocks all traffic if Tor drops)
- Voice calls down to 1.2 kbps (Codec2) that work over Tor + real-time voice scrambler
- Private isolated networks via a 64-hex network key & FidoNet-style echo rooms
- Runs on macOS, Linux, Windows, Android, and Terminal (TUI)

Free & open source (GPL-3.0):
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## 4. Technical Post (Hacker News, Reddit, Forums)

**Suggested Title:**
```text
Show HN: VOQ – Serverless post-quantum messenger (ML-KEM-768 + HQC-128), 1.2 kbps Codec2 VoIP, and BBS over Nostr
```

**Body:**
```text
VOQ (Voice Over Quantum) is a native Go (macOS, Linux, Windows, Android, TUI) messenger, voice client, and BBS built on Nostr relays with no central servers, no phone numbers, and no FCM/APNs push gateways.

Key engineering details:
- Triple-Hybrid PQC: secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128 (pure Go, zero CGO), rotated per DH step in Double Ratchet with automatic v1 backward compatibility.
- Metadata & Traffic Defense: NIP-59 Gift Wrap (Rumor -> Seal -> Wrap), fixed-bucket cryptographic padding, and background NIP-40 expiring Cover Traffic.
- Privacy Modes: Explicit "Secret" mode (Tor SOCKS5 fail-closed kill-switch, forces relay transport to prevent WebRTC IP leaks) and "Normal" mode (direct/VPN).
- Low-Bitrate Voice & Scrambler: Adaptive Opus HD / Codec2 (1200 bps) for Tor/2G links, plus sender-side DSP voice scrambler and ASCII video.
- Private Overlays & BBS: 64-hex network_key isolated overlay networks invisible to public Nostr, plus FidoNet-style threaded echo conferences.
- PQC Supply Chain: Nostr OTA updates signed with hybrid Ed25519 + ML-DSA-65 (FIPS 204) and dual SHA-256 / SHA3-512 verification.

Licensed under GNU GPL-3.0.
Website & Downloads: https://v33r1e.github.io/voq/
Repository & Threat Model: https://github.com/v33r1e/voq
```

---

## 5. Full Press Release / Blog Announcement

**Headline:** VOQ (Voice Over Quantum) Launches Open-Source Post-Quantum Messenger, Low-Bitrate Voice Client, and BBS Over Nostr

**Summary:**
VOQ is a free, open-source (GNU GPL-3.0) communication suite designed for environments where central servers, phone-number KYC, push-notification gateways, and high-bandwidth connections cannot be trusted or assumed. Built in a single native Go codebase for macOS, Linux, Windows, Android, and Terminal (TUI), VOQ operates directly over public, private, or Tor `.onion` Nostr relays.

**Defense-in-Depth Cryptography:**
To protect against "harvest-now, decrypt-later" adversaries and potential cryptanalytic breakthroughs in a single mathematical family, VOQ implements a Triple-Hybrid Key Encapsulation combiner (`secp256k1 + ML-KEM-768 + HQC-128`) integrated into a Double Ratchet protocol. Direct messages are wrapped in three-layer `NIP-59` Gift Wrap envelopes with fixed-bucket padding and background Cover Traffic. Software updates distributed over Nostr are verified using hybrid `Ed25519 + ML-DSA-65` (FIPS 204) post-quantum signatures.

**Resilient Voice & Isolated Networks:**
Beyond encrypted chat and Secret Groups, VOQ includes an adaptive voice engine capable of dropping down to `Codec2` at 1.2 kbps—making encrypted voice calls viable over Tor circuits and constrained links—paired with a real-time DSP voice scrambler. Teams and communities can also create completely isolated overlay networks via a 64-hex `network_key` alongside FidoNet-style offline-capable echo conferences.

**Availability:**
VOQ is available now under the GNU General Public License v3.0 at **https://v33r1e.github.io/voq/** and **https://github.com/v33r1e/voq**.

---

## 6. Quick Facts (For Journalists & Directory Maintainers)

| Field | Value |
| :--- | :--- |
| **Project Name** | VOQ — Voice Over Quantum |
| **Category** | Post-Quantum Messenger · Encrypted VoIP · Nostr BBS |
| **License** | GNU General Public License v3.0 (GPL-3.0) |
| **Platforms** | macOS (Apple Silicon), Linux (amd64/arm64), Windows (x64), Android, Terminal (TUI) |
| **Key Exchange** | Triple-Hybrid: `secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **Transport** | Nostr Relays (Public / Private / `.onion`) · Fail-Closed Tor `Secret` Mode |
| **Voice Engine** | Opus HD + Codec2 (1.2 kbps) + Real-Time DSP Voice Scrambler |
| **Website** | `https://v33r1e.github.io/voq/` |
| **Repository** | `https://github.com/v33r1e/voq` |
