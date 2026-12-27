---
id: 04_faq
lang: en
areas:
  - EN.VOQ.GENERAL
  - VOQ.SUPPORT
subject: "FAQ: frequently asked questions about VOQ"
pin: true
---
### What if I lose my `nsec`?
It cannot be recovered. VOQ has no central server, no support team with account access, and no password reset. Back up your `nsec` offline right after creating your profile.

### Can relays see my messages or contacts?
- **Direct Messages (NETMAIL):** relays only see an encrypted NIP-59 envelope with no sender or exact timestamp. The content is protected by triple-hybrid `ML-KEM-768 + HQC-128 + secp256k1` and Double Ratchet.
- **Secret Groups & Networks:** encrypted with the group/network key (`AES-256-GCM`).
- **Important:** without Tor, a relay sees your IP address and the outer `#p` recipient tag. For full network anonymity, enable **Secret Mode (Tor-Only)**.

### Why is there no phone registration or Google/Apple Push?
A phone number ties directly to your identity, and FCM/APNs leak notification metadata to corporations. VOQ connects directly to relays with no middlemen.

### Why don't images and files auto-download?
This protects against exploits and leaks (especially in the **Paranoid** preset). Media and documents download only when you click and are sanitized (CDR / EXIF stripping / video remux).

### How do calls work over poor connections or Tor?
VOQ switches from HD Opus to the **Codec2 (1.2 kbps)** vocoder — intelligible speech gets through even over Tor, 2G/EDGE, and congested links.

### Can I run multiple accounts at once?
Yes. VOQ supports multiple profiles with isolated databases and independent security settings for each profile.

### How do updates arrive without the App Store or Google Play?
Via the built-in decentralized OTA updater over Nostr. Every release is verified with a dual hash (`SHA-256 + SHA3-512`) and a hybrid post-quantum signature (`Ed25519 + ML-DSA-65`).

### Do I need crypto, tokens, or fees to send messages?
No. Zero fees, zero tokens, zero blockchain.

---
📥 **Download & install VOQ:** https://v33r1e.github.io/voq
