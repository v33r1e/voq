# VOQ Privacy Policy

**Effective Date:** January 1, 2027  
**Application:** VOQ (Voice Over Quantum)  
**Source Repository:** https://github.com/v33r1e/voq  
**Website:** https://v33r1e.github.io/voq/

## 1. Overview & Zero-Telemetry Architecture

VOQ (Voice Over Quantum) is an open-source (GNU GPLv3), serverless messaging, encrypted voice and ASCII video calling, and FidoNet-style BBS client built on the Nostr protocol and Tor.

- **No central servers:** VOQ does not operate any central user database, authentication server, or message storage backend.
- **No accounts or personal identifiers:** VOQ does not require a phone number, email address, or real name. Your cryptographic identity is generated and kept locally on your device.
- **No telemetry or tracking:** VOQ collects no analytics, crash diagnostics, advertising identifiers, or usage telemetry.

## 2. Data Stored Locally on Your Device

To function as a local-first messenger, VOQ persists the following data exclusively on your device:

- **Cryptographic Identities & Profiles:** Nostr keypairs (`nsec`/`npub`), post-quantum key exchange material (`secp256k1`, `ML-KEM-768`, `HQC-128`), and local profile settings.
- **Encrypted Local History:** Contacts, direct messages, secret group chats, BBS echo messages, call history, and cached media metadata are stored in an encrypted local SQLite database (SQLite3MC / SQLCipher with Argon2id key derivation).
- **Media & Ephemeral Content:** Attachments and cached media are stored locally in the application data directory. Burn-after-read media is removed locally once viewed or expired.
- **Device Permissions (Microphone / Camera):** Microphone and camera access is used strictly during user-initiated voice calls, ASCII video calls, or media capture and is never recorded or transmitted in the background.

## 3. Network Communications & Third-Party Infrastructure

VOQ transmits data over the network only to perform user-requested communications:

- **Nostr Relays:** Messages, public BBS echo posts, profile metadata, and call signaling events are transmitted to default or user-configured Nostr relays. Direct messages, secret groups, and voice/ASCII video calls are end-to-end encrypted (NIP-44, NIP-59 Gift Wrap, Double Ratchet, and triple-hybrid post-quantum cryptography). Independent relay operators may observe connection metadata (such as your IP address when not using Tor) and any publicly published Nostr events.
- **Media / Blossom Servers:** Encrypted media attachments may be uploaded to user-configured Blossom servers or relayed via Nostr relays so recipients can retrieve them.
- **Transport & Tor Privacy Modes:**
  - **Clearnet:** Direct network connections to configured Nostr relays.
  - **Standard:** Automatic Tor SOCKS5 routing when Tor is available.
  - **Secret (fail-closed):** Strictly Tor-only routing with traffic padding and cover traffic; refuses any clearnet fallback.
- **Software Update Checks:** Standard desktop and APK builds may check signed release manifests (via Nostr or GitHub Releases) to notify users of new versions without transmitting personal data or device identifiers. Dedicated F-Droid builds (`voq-fdroid.apk`) disable in-app update checks entirely.

## 4. Data Sharing & Third Parties

VOQ does not sell, rent, monetize, or share personal data with third parties, advertisers, or analytics services. Data leaves your device solely to communicate with the Nostr relays, Tor network, or Blossom servers you connect to.

## 5. User Control, Retention & Deletion

- You have full control over all locally stored data and cryptographic keys.
- You can clear local history or permanently delete all locally stored data at any time by removing the local VOQ application data directory and uninstalling VOQ.
- **Decentralized Network Notice:** Public Nostr events you intentionally broadcast (such as public BBS messages or public profile metadata) are replicated across independent third-party Nostr relays and may remain cached on those relays even after local deletion.

## 6. Open Source Transparency & Contact

VOQ's complete source code is publicly auditable at https://github.com/v33r1e/voq under the GNU General Public License v3.0 or later (`GPL-3.0-or-later`).

For privacy-related questions or security disclosures, please open an issue at https://github.com/v33r1e/voq/issues.
