---
id: 06_secret_networks
lang: en
areas:
  - EN.VOQ.GENERAL
  - EN.VOQ.ANNOUNCE
  - VOQ.SECRETS
subject: "Secret Groups & Isolated Networks (Network Key)"
pin: true
---
VOQ offers two levels of private communication for teams, friends, and families: **Secret Groups** inside a network and **Isolated Secret Networks**.

### 1. Secret Groups (`🔒 Secret Groups`)
Ideal for private group chat and encrypted voice rooms within your current network.
- Protected with a 256-bit `MasterSecret` and `AES-256-GCM`.
- Uses blind epoch topics — outsiders cannot tell who is in the group.
- Automatic key rotation (**Rekey**) when a member leaves or is removed: former members cannot read new messages.
- Includes built-in encrypted **🎙️ Voice Room**.

### 2. Isolated Networks (`Network Key`)
Need a completely separate "pocket BBS"? Create your own secret network.
- Uses a long secret key (`Network Key` — 64-hex or a strong passphrase).
- All echo traffic, directory lists, and messages inside the network are encrypted with the network key and are **completely invisible** to `VOQ.BBS` and public Nostr users.
- Create your own echo areas, rules, and trusted circle.

### How to Launch Your Network Safely
1. Open the network switcher in the top bar → **Secret Ecosystems & Networks**.
2. Generate a random key (avoid dictionary passwords like `team123`).
3. Share the invite only over a secure channel (encrypted `NETMAIL` or in person via QR code).
4. Never post your `Network Key` in public echoes or third-party messengers.

**Tip:** for maximum compartmentalization, create a dedicated profile for your private network so you never accidentally post to a public echo.

---
📥 **Download & install VOQ:** https://v33r1e.github.io/voq
