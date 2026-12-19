---
id: 05_why_voq
lang: en
areas:
  - EN.VOQ.ANNOUNCE
  - EN.VOQ.GENERAL
subject: "Why VOQ beats other messengers"
pin: true
---
Most messengers force a trade-off: convenience with surveillance/censorship, or anonymity without voice, groups, and post-quantum security. VOQ combines all of it in one client.

### Against Mainstream Messengers (Telegram, WhatsApp)
- **Telegram:** regular chats and groups have **no E2E encryption by default** — messages and your contact graph live on central servers, and a phone number is required. VOQ has no servers or KYC, and DMs and secret groups are E2E-encrypted by default.
- **WhatsApp:** closed source, Meta servers, mandatory phone number, heavy metadata collection (who, whom, when, where), and cloud backups. VOQ is open-protocol, corporation-free, and hides metadata with NIP-59 and Tor.

### Against Privacy Messengers
- **Signal:** great protocol, but centralized servers (blockable), mandatory phone number at signup, Google/Apple Push dependency, and no built-in Tor Kill-Switch or Cover Traffic.
- **Session:** offers onion routing, but dropped Double Ratchet (no Forward Secrecy) and lacks post-quantum crypto. VOQ combines **Double Ratchet** (Signal/OMEMO-class), **ML-KEM-768 + HQC-128**, and **Cover Traffic**.
- **SimpleX Chat:** strong on zero identifiers, but lacks PQC, has no built-in Cover Traffic, and depends on specific queue servers. In VOQ, relays are interchangeable and redundant.
- **Matrix (Element):** federated homeservers see the full room/member graph, with no PQC or Tor-first design.

### What VOQ Delivers Together
- **No phone, no email, no central server** — just one `nsec` key.
- **Triple post-quantum protection:** `ML-KEM-768` + `HQC-128` + `secp256k1` for messages and `ML-DSA-65` for updates.
- **Double Ratchet + social graph protection:** NIP-59, blind topics, Tor Fail-Closed Kill-Switch, Padding, and Cover Traffic.
- **1.2 kbps voice (Codec2) + DSP Scrambler** for calls even over Tor.
- **Private isolated networks (`Network Key`)** and BBS echo conferences in one app (Desktop, Android, TUI).

---
📥 **Download & install VOQ:** https://v33r1e.github.io/voq
