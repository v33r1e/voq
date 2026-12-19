---
id: 02_security
lang: de
areas:
  - DE.VOQ.ANNOUNCE
subject: "VOQ-Sicherheit: Wo, was und wie wir verschlüsseln"
pin: true
---
Bei VOQ gibt es keinen zentralen Server, der deine Nachrichten oder Kontakte speichert. Der Schutz greift auf mehreren unabhängigen Ebenen — von der Kryptografie über das Netzwerk bis zur lokalen Datenbank.

### 1. Direktnachrichten (NETMAIL / DM)
- **Dreifach-hybride Post-Quanten-Verschlüsselung:** `ML-KEM-768` (FIPS 203, Gitter) + `HQC-128` (NIST Round 4, Codes) + `secp256k1 ECDH` + `AES-256-GCM`. Selbst im Quantenzeitalter müssten **alle drei** unabhängigen Verfahren gebrochen werden.
- **Double Ratchet + Signed Pre-Keys (Signal/OMEMO-Niveau):** asynchroner Schlüsselaustausch und Schlüsselwechsel pro Nachricht (Forward Secrecy und Post-Compromise Security).
- **Schutz des sozialen Graphen (NIP-59 Gift Wrap):** Einmal-Umschläge mit zufälligem Zeitversatz verbergen Absender, Kontakte und Schreibmuster vor den Relays.

### 2. Geheime Gruppen & Netzwerke
- **Geheime Gruppen:** Post-Quanten-Schlüsselaustausch, `AES-256-GCM`, blinde Epochen-Topics (Schutz des Mitgliedergraphen), innere Umschlagssignatur, periodischer **Ratchet** und automatischer **Rekey** beim Austritt oder Ausschluss eines Mitglieds.
- **Isolierte Netzwerke (`Network Key`):** Schon das Standardnetz `VOQ.BBS` verschlüsselt den Verkehr; ein eigenes 64-Hex-Netzwerk ist für das öffentliche Nostr völlig unsichtbar.

### 3. Sprache & Dateien
- **VoIP & Stimmenverzerrer:** `AES-256-GCM` über Opus HD oder Codec2 (1,2 kbit/s). Bei aktivem Tor wird direktes P2P erzwungen deaktiviert — deine IP leckt nie an Gesprächspartner. Der eingebaute **DSP-Stimmenverzerrer** (Cyber-Pitch / Roboter / Funk) schützt vor Stimmbiometrie und Forensik.
- **Dateien & Medien:** Ende-zu-Ende `AES-256-GCM` mit Einmalschlüssel und `SHA-256`, selbstzerstörende Fotos mit Screenshot-Sperre und Löschung bei Fokusverlust sowie Inhaltssanitisierung (Image CDR, EXIF-/PDF-/Office-Bereinigung, Video-Remux).

### 4. Netzwerk, Speicher & Updates
- **Netzwerk:** **Tor Fail-Closed Kill-Switch** (kein Clearnet-Fallback bei Tor-Ausfall), **Bucket Padding**, **Cover Traffic** und Schutz gegen Trial-Decryption-DoS.
- **Lokale DB:** vollständige SQLite-Verschlüsselung (**ChaCha20 / SQLite3MultipleCiphers**) mit `Argon2id`; unter Android an den Android KeyStore gebunden.
- **Updates (OTA):** Doppel-Hash (`SHA-256 + SHA3-512`), Post-Quanten-Signatur (`Ed25519 + ML-DSA-65`) und Schutz vor Downgrade-Angriffen.

---
📥 **VOQ herunterladen & installieren:** https://v33r1e.github.io/voq
