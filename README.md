<div align="center">
  <img src="assets/icons/voq.png" alt="VOQ Logo" width="80" height="80" />
  <h1>VOQ — Voice Over Quantum</h1>
  <p><strong>Serverless, post-quantum encrypted messenger, low-bitrate voice client, and BBS built on Nostr.</strong></p>
  <p>No central servers. No phone numbers. No Google/Apple push gateways.</p>
  <p><strong>Website &amp; Downloads: <a href="https://v33r1e.github.io/voq/">v33r1e.github.io/voq</a></strong></p>
  <p>
    <strong>English</strong> ·
    <a href="README_ru.md">Русский</a> ·
    <a href="README_zh.md">中文</a> ·
    <a href="README_fa.md">فارسی</a> ·
    <a href="README_es.md">Español</a> ·
    <a href="README_de.md">Deutsch</a> ·
    <a href="README_pt.md">Português</a>
  </p>
  <p>
    <a href="#what-makes-voq-different">Why VOQ</a> ·
    <a href="#architecture-at-a-glance">Architecture</a> ·
    <a href="#how-voq-compares">Compare</a> ·
    <a href="#core-capabilities">Capabilities</a> ·
    <a href="#quick-start--installation">Install</a> ·
    <a href="#user-documentation">Docs</a> ·
    <a href="#cryptography--threat-model">Security</a> ·
    <a href="#license">License</a>
  </p>
</div>

---

VOQ combines a three-layer post-quantum key exchange (`secp256k1 + ML-KEM-768 + HQC-128`), a fail-closed Tor transport mode, 1.2 kbps Codec2 voice with a real-time DSP voice scrambler, and FidoNet-style echo conferences in a single native Go codebase for macOS, Linux, Windows, Android, and Terminal (TUI).

---

## What Makes VOQ Different

- **Triple-Hybrid Post-Quantum Encryption** — Key establishment combines three mathematically independent primitives: classical `secp256k1` ECDH, lattice-based `ML-KEM-768` (FIPS 203), and code-based `HQC-128`. Breaking confidentiality requires breaking all three, with deterministic key derivation from a single `nsec` identity and automatic backward compatibility with v1 clients.
- **Explicit Privacy Modes (`Secret` vs `Normal`)** — `Secret` mode enforces Tor-only SOCKS5 routing (`9050`, `9150`, `9052`, or Whonix gateway) with a fail-closed kill-switch: if Tor is offline, all outbound messages, calls, subscriptions, and notifications are blocked rather than falling back to clearnet. `Normal` mode permits direct or VPN connections when Tor is not needed.
- **Voice at 1.2 kbps + Real-Time DSP Scrambler** — Calls switch between Opus HD and the `Codec2` (1200 bps) vocoder, allowing intelligible speech over Tor circuits, 2G/EDGE, or congested links. A built-in DSP scrambler (Robot, Deep, Radio) alters vocal formants in real time to counter automated voice biometrics.
- **Metadata & Traffic Analysis Defense** — Direct messages use three-layer `NIP-59` Gift Wrap (`Rumor -> Seal -> Wrap`) with throwaway keys and randomized timestamp jitter, combined with fixed-size **Bucket Padding** and a background **Cover Traffic** generator.
- **Isolated Overlay Networks & BBS Echoes** — Beyond public Nostr, any team or community can spin up a private overlay network keyed by a 64-hex `network_key`, invisible to public relays, alongside threaded FidoNet-style echo conferences for offline reading.
- **Zero Central Infrastructure** — No accounts, no phone numbers, no tokens or blockchain fees, and no Google FCM or Apple APNs push gateways. Clients talk directly to public, self-hosted, or `.onion` Nostr relays.

---

## Architecture at a Glance

```text
+-----------------------------------------------------------------------+
|  VOQ Client  (macOS / Linux / Windows GUI · Android · Terminal TUI)   |
|  Local SQLite (Argon2id + AES-256-GCM) · Android KeyStore             |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Cryptographic Pipeline                                               |
|  * Triple-Hybrid KEM: secp256k1 + ML-KEM-768 + HQC-128 (per-step DR)  |
|  * Authenticated Payload: AES-256-GCM + domain-separated HKDF-SHA256  |
|  * Metadata Layer: NIP-59 Gift Wrap + Bucket Padding + Cover Traffic  |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Transport Policy                                                     |
|  * Secret Mode : Tor SOCKS5 Fail-Closed (blocks all clearnet leaks)   |
|  * Normal Mode : Direct / VPN WebSocket & optional P2P                |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Decentralized Nostr Relays  (Public · Private · Tor Onion v3)        |
|  Relays store only encrypted envelopes — zero central server          |
+-----------------------------------------------------------------------+
```

---

## How VOQ Compares

| Capability | VOQ | Signal | Session | SimpleX Chat | Matrix (Element / FluffyChat) | Telegram |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **E2E by default (DMs & groups)** | Yes | Yes | Yes | Yes | Partial (per-room) | No (1:1 Secret Chats only) |
| **Post-Quantum Cryptography** | Triple-Hybrid (`ML-KEM-768` + `HQC-128`) | `PQXDH` + `SPQR` | No | No | No | No |
| **Forward Secrecy & PCS (1:1)** | Double Ratchet | Double Ratchet | No | Double Ratchet | Olm / Megolm (limited PCS) | Secret Chats only |
| **No Phone Number / No KYC** | Yes (`nsec` key) | No | Yes | Yes | Yes (homeserver account) | No |
| **No Central Servers** | Yes (Nostr relays) | No | Oxen nodes | Queue servers | Federated homeservers | No |
| **Tor Fail-Closed Mode** | Built-in (`Secret` mode) | No | Built-in onion | External Orbot/Tor | No | No |
| **Padding + Cover Traffic** | Both | Padding only | No | Fixed blocks | No | No |
| **No FCM / APNs Push Leaks** | Yes | No | Optional | Yes | Client-dependent | No |
| **1.2 kbps Voice + Scrambler** | Yes | No | No | No | No | No |
| **PQC-Signed OTA Updates** | `Ed25519` + `ML-DSA-65` | Store / OS | Store / OS | Store / OS | Store / OS | Store / OS |

---

## Core Capabilities

### Messaging & Secret Groups
- **1:1 Direct Messages**: Double Ratchet with per-step `secp256k1 + ML-KEM-768 + HQC-128` encapsulation, out-of-order relay resilience, and zero-reset live upgrades from v1 sessions.
- **Secret Groups**: Group-scoped 256-bit `MasterSecret` with `HMAC-SHA256` blinded epoch topics (`sg_*`), `AES-256-GCM` encryption, and automatic rekeying when a member leaves or is removed.
- **Ephemeral & Sensitive Media**: `/live` in-memory messages that vanish after reading, plus burn-after-unblur media for one-time viewing.
- **Multi-Profile**: Run multiple isolated identities side by side on the same machine, each with profile-scoped storage and security settings.

### Voice & ASCII Video
- **Adaptive Voice Stack**: Switch between Opus HD and `Codec2` (1200 bps) for ultra-low-bandwidth links and Tor routing.
- **No WebRTC IP Leaks**: In `Secret` mode (Tor), voice and file streams are forced through encrypted relay transport, disabling direct UDP/ICE/STUN candidate exposure.
- **DSP Voice Scrambler**: Real-time vocal modulation (`Robot`, `Deep`, `Radio`) on the sender side before encoding.
- **ASCII Video**: Ultra-low-bandwidth character-stream video for constrained connections and terminal workflows.

### BBS & Private Overlay Networks
- **FidoNet-Style Echo Conferences**: Threaded discussions, offline reading, and echo signatures across Desktop GUI, Android, and Terminal TUI.
- **Spatial Network Isolation (`network_key`)**: Create completely private overlay networks using a 64-hex key so traffic and rooms remain invisible to public Nostr clients.

### Storage & Supply-Chain Security
- **Encrypted Local Storage**: Sensitive database fields encrypted with `AES-256-GCM` using keys derived via `Argon2id`; Android supports KeyStore-backed keys without persisting `db.key` to disk.
- **Decentralized PQC OTA Updater**: Signed release manifests (`Kind 30099`) and 32 KB binary chunks (`Kind 30100`) distributed over Nostr relays, verified with hybrid `Ed25519 + ML-DSA-65` (FIPS 204) signatures, dual `SHA-256` + `SHA3-512` hashes, and strict `version_code` anti-downgrade checks.

---

## Quick Start & Installation

VOQ runs natively on **macOS (Apple Silicon)**, **Linux (amd64 / arm64)**, **Windows (x64)**, **Android**, and **Terminal (TUI)** without administrator/root privileges.

### First Launch: Choosing a Privacy Mode
On first start, VOQ asks you to choose an operating mode (persisted across restarts and changeable later in settings):
- **`Secret` mode (Recommended for anonymity)**: Routes all traffic through local Tor SOCKS5 (`127.0.0.1:9050`, Tor Browser `9150`, Orbot `9050`, or Whonix `10.152.152.10`). If Tor is not running, VOQ blocks outbound sends/calls and prompts you to start Tor or Orbot.
- **`Normal` mode**: Connects directly over your regular network or VPN without requiring a local Tor daemon.

<details>
<summary><strong>Build from Source & Installers (macOS, Linux, Windows, Android)</strong></summary>

Requires **Go 1.26+** (pure-Go cryptography, zero CGO required for HQC-128 / ML-KEM-768).

- **macOS**:
  ```bash
  ./build.sh
  ```
  Builds `voq`, `voq_darwin_arm64`, and the self-extracting installer `voq-installer-macos-arm64.sh` (installs to `~/Applications/VOQ.app` and `~/.local/bin/voq` without `sudo`).

- **Linux**:
  ```bash
  ./build_linux.sh
  ```
  Builds `voq_linux_amd64`, `voq_linux_arm64`, and self-extracting installers `voq-installer-linux-<arch>.sh` (installs to `~/.local/bin/voq` and `~/.local/share/applications/voq.desktop` without `sudo`).

- **Windows**:
  ```bash
  ./build_windows.sh
  ```
  Builds `voq.exe` (`voq_windows_amd64.exe`) and the Inno Setup installer `VOQ-Setup-x64.exe` (installs to `%LOCALAPPDATA%\Programs\VOQ\voq.exe` without UAC).

- **Android**:
  ```bash
  ./build.sh mobile
  ./install_android.sh
  ```

</details>

<details>
<summary><strong>Local Data Directories & Environment Overrides</strong></summary>

- **Linux / macOS**: `~/.voq` (`~/.voq-test` for `--test` builds), directory permissions `0700`, `db.key` permissions `0600`.
- **Windows**: `%LOCALAPPDATA%\VOQ` (`%LOCALAPPDATA%\VOQ-Test` for `--test` builds), WebView2 cache isolated under `%LOCALAPPDATA%\VOQ\webview2`.
- **Android**: App-private files directory + Android KeyStore.
- **Custom path override**: Set `NOSTR_BBS_DATA_DIR` (or `NOSTR_GOLDED_HOME` on Windows).
- Reinstalling or uninstalling preserves existing user data by default unless deletion is explicitly confirmed.

</details>

---

## User Documentation

| # | Guide |
| :-: | :--- |
| 1 | [Welcome to VOQ: what, where, and how](docs/echo/en/01_welcome.md) |
| 2 | [VOQ Security: where, what, and how we encrypt](docs/echo/en/02_security.md) |
| 3 | [Paranoid Mode & OPSEC: what to enable and what to do](docs/echo/en/03_paranoid_opsec.md) |
| 4 | [FAQ: frequently asked questions about VOQ](docs/echo/en/04_faq.md) |
| 5 | [Why VOQ beats other messengers](docs/echo/en/05_why_voq.md) |
| 6 | [Secret Groups & Isolated Networks (Network Key)](docs/echo/en/06_secret_networks.md) |
| 7 | [Voice Calls, Scrambler & Encrypted File Transfers](docs/echo/en/07_voice_and_files.md) |
| 8 | [How to Meet Safely & MEET Echo Rules](docs/echo/en/08_meet_etiquette.md) |

> **Want to help spread the word?** Ready-to-share posts, chat forwards, and press copy: [Press & Share Kit](docs/press/PRESS_RELEASE.md).

---

## Cryptography & Threat Model

<details>
<summary><strong>Cryptographic Primitives & Wire Protections</strong></summary>

| Component | Primitives & Construction |
| :--- | :--- |
| **Hybrid Key Exchange (v2)** | `secp256k1` ECDH + `ML-KEM-768` (FIPS 203) + `HQC-128` (v5) combined via domain-separated `HKDF-SHA256` with transcript binding |
| **1:1 Ratcheting** | Double Ratchet with per-DH-step `ML-KEM-768` + `HQC-128` encapsulation, `HMAC-SHA256` chain KDF, and explicit memory zeroing (`MemZero`) |
| **Message AEAD** | `AES-256-GCM` with random 12-byte nonces and domain separation (legacy `NIP-04` AES-CBC completely removed) |
| **Metadata Envelope** | `NIP-59` Gift Wrap (`Kind 14` Rumor -> `Kind 13` Seal -> `Kind 1059`/`20004` Wrap) with ephemeral keys and randomized timestamps |
| **Traffic Analysis Defense** | Fixed-bucket cryptographic padding (`512 B` to `32 KB`, `2 KB` steps above `16 KB`) + NIP-40 expiring Cover Traffic + trial-decryption rate limiter |
| **Secret Groups** | 256-bit `MasterSecret` -> `HMAC-SHA256` blinded topics (`sg_*`) + `AES-256-GCM` + `RekeyGroupOnMemberLeave` |
| **Voice & File Transfer** | `AES-256-GCM` over Opus/Codec2 frames and ephemeral 256-bit keys + `SHA-256` + path-traversal checks for file transfers |
| **Data at Rest** | Field-level `AES-256-GCM` (`enc:v1:`) with `Argon2id` KDF (`64 MB` memory, `4` threads, `16 B` salt) and KeyStore support on Android |
| **Supply-Chain OTA** | Hybrid `Ed25519 + ML-DSA-65` (FIPS 204) manifest signatures + dual `SHA-256` / `SHA3-512` integrity checks + anti-downgrade |

</details>

### Threat Model

**Designed to resist:**
- **Harvest-now, decrypt-later (HNDL)** attacks by quantum-capable adversaries (mitigated by Triple-Hybrid `secp256k1 + ML-KEM-768 + HQC-128`).
- **Relay and ISP surveillance** of message contents, sender identities, and message sizes (mitigated by `NIP-59`, Bucket Padding, Cover Traffic, and `Secret` Tor mode).
- **Centralized takedowns and metadata subpoenas** (no central server, no phone numbers, no push-notification servers).
- **Automated voice-print identification** on intercepted audio (mitigated by E2E encryption + sender-side DSP Voice Scrambler).
- **Tampered software updates** (mitigated by PQC-signed Nostr OTA manifests and anti-downgrade checks).

**Out of scope / Known limits:**
- **Compromised endpoint or OS**: If an attacker controls your device, keyboard, or screen, encryption cannot protect active sessions.
- **Global passive adversary**: An adversary observing both Tor entry and exit relays simultaneously may still perform end-to-end timing correlation.
- **Direct connections in `Normal` mode**: Relay connections are encrypted and protected by Cover Traffic across distributed relays, but as with any direct internet connection without Tor or a VPN, the connecting IP address remains visible at the network layer (though only to randomly distributed relays whose selection is unknown to an observer in advance). Switch to `Secret` mode (Tor) whenever IP-level anonymity is needed.
- **Unprotected desktop disk**: Without a master password on Desktop, `db.key` is stored locally (`0600`) and SQLite schema/timestamps remain unencrypted on disk. Use full-disk encryption and a strong master password.

---

## License

Copyright (c) 2026 VOQ Contributors.

VOQ is free software licensed under the **GNU General Public License v3.0 (GPL-3.0)**. See [LICENSE](LICENSE) for the full license text.
