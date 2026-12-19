---
id: 03_paranoid_opsec
lang: en
areas:
  - VOQ.OPSEC
  - EN.VOQ.ANNOUNCE
subject: "Paranoid Mode & OPSEC: what to enable and what to do"
pin: true
---
If your threat model is above average, enable maximum protection in VOQ and follow basic operational security. Cryptography alone won't save you if OPSEC fails.

### What to Enable in VOQ Settings
1. **Secret Mode (Tor-Only):** all traffic, calls, and subscriptions go strictly over Tor SOCKS5 (`127.0.0.1:9050 / 9150`). Clearnet and direct P2P UDP are blocked; if Tor drops, the Fail-Closed Kill-Switch triggers.
2. **Content Security Preset — "Paranoid":**
   - auto-download of files and media is disabled for everyone;
   - incoming photos pass through **Image CDR** (pixel rebuild neutralizing exploits);
   - outbound files are stripped of EXIF and metadata;
   - videos are remuxed; unverified PDFs and executables are blocked.
3. **Cover Traffic:** enable background decoy traffic (on Wi-Fi/desktop) to mask the timing and rhythm of your activity.
4. **Local DB Master Password:** strongly recommended on Desktop and Android. Without it on Desktop, `db.key` resides on disk.
5. **Voice Scrambler:** enable voice distortion during calls (Cyber-Pitch / Robot / Radio) against voice biometrics and forensics.

### How to Operate Safely
- **Compartmentalize roles:** keep separate profiles for public echoes and private work.
- **Move to your own network:** for a closed team, create an isolated network with its own `Network Key` — completely invisible to `VOQ.BBS`.
- **Ephemeral messaging:** for extra-sensitive notes, use `/live` — messages exist only in RAM and disappear after reading.
- **Minimize traces:** purge history regularly and avoid keeping original files from others.

### What NOT to Do
- Never switch a sensitive profile to Clearnet "just for a second" — relays and ISPs will link your IP to your `npub`.
- Don't reuse real-life nicknames, photos, avatars, or writing habits.
- Don't open attachments from strangers outside a sandbox, even if asked to "just check a PDF."
- Never store `nsec` in cloud drives, phone notes, or "Saved Messages" in other messengers.

---
📥 **Download & install VOQ:** https://v33r1e.github.io/voq
