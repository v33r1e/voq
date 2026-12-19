---
id: 02_security
lang: en
areas:
  - EN.VOQ.ANNOUNCE
  - VOQ.OPSEC
subject: "VOQ Security: where, what, and how we encrypt"
pin: true
---
VOQ has no central server storing your messages or contacts. Protection works across multiple independent layers — from cryptography to network transport and local storage.

### 1. Direct Messages (NETMAIL / DM)
- **Triple-hybrid post-quantum encryption:** `ML-KEM-768` (FIPS 203, lattices) + `HQC-128` (NIST Round 4, codes) + `secp256k1 ECDH` + `AES-256-GCM`. Decrypting traffic — even in the quantum era — requires breaking **all three** independent algorithms.
- **Double Ratchet + Signed Pre-Keys (Signal/OMEMO-class):** asynchronous key agreement with per-message key rotation (Forward Secrecy and Post-Compromise Security).
- **Social graph protection (NIP-59 Gift Wrap):** throwaway envelopes with random timestamp jitter hide the sender, relationships, and messaging rhythm from relays.

### 2. Secret Groups & Networks
- **Secret Groups:** post-quantum key exchange, `AES-256-GCM`, blind epoch topics (protecting the member graph), inner envelope signatures, periodic **Ratchet**, and automatic **Rekey** when a member leaves or is removed.
- **Isolated Networks (`Network Key`):** even the default `VOQ.BBS` encrypts relay traffic with its network key; your own 64-hex network key is completely invisible to public Nostr.

### 3. Voice & Files
- **VoIP & Voice Scrambler:** `AES-256-GCM` over Opus HD or Codec2 (1.2 kbps). With Tor active, direct P2P is forcibly disabled so your IP never leaks to peers. The built-in **DSP Voice Scrambler** (Cyber-Pitch / Robot / Radio) protects against voice biometrics and forensics.
- **Files & Media:** end-to-end `AES-256-GCM` with ephemeral keys and `SHA-256` verification, burn-after-view photos with screenshot blocking and burn on focus loss, plus attachment sanitization (Image CDR, EXIF/PDF/Office stripping, video remux).

### 4. Network, Storage & Updates
- **Network:** **Tor Fail-Closed Kill-Switch** (Clearnet is blocked if Tor drops), **Bucket Padding**, **Cover Traffic**, and Trial Decryption DoS protection.
- **Local DB:** full SQLite database encryption (**ChaCha20 / SQLite3MultipleCiphers**) with `Argon2id` key derivation; hardware-backed Android KeyStore on Android.
- **Updates (OTA):** dual hash (`SHA-256 + SHA3-512`), post-quantum signature (`Ed25519 + ML-DSA-65`), and anti-downgrade protection.

---
📥 **Download & install VOQ:** https://v33r1e.github.io/voq
