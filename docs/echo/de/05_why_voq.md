---
id: 05_why_voq
lang: de
areas:
  - DE.VOQ.ANNOUNCE
  - DE.VOQ.GENERAL
subject: "Warum VOQ besser ist als andere Messenger"
pin: true
---
Die meisten Messenger zwingen zur Wahl: Komfort mit Überwachung/Zensur oder Anonymität ohne Sprache, Gruppen und Post-Quanten-Schutz. VOQ vereint alles in einem Client.

### Gegen Massen-Messenger (Telegram, WhatsApp)
- **Telegram:** Normale Chats und Gruppen sind standardmäßig **nicht E2E-verschlüsselt** — Nachrichten und Kontaktgraph liegen auf zentralen Servern, eine Telefonnummer ist Pflicht. VOQ braucht keine Server oder KYC, und DMs sowie geheime Gruppen sind standardmäßig E2E-verschlüsselt.
- **WhatsApp:** Closed Source, Meta-Server, Telefonnummernpflicht, umfangreiche Metadaten-Sammlung (wer, mit wem, wann, wo) und Cloud-Backups. VOQ ist konzernfrei und schützt Metadaten mit NIP-59 und Tor.

### Gegen Privacy-Messenger
- **Signal:** starkes Protokoll, aber zentrale Server (blockierbar), Telefonnummer bei der Registrierung, Abhängigkeit von Google/Apple Push und kein eingebauter Tor Kill-Switch oder Cover Traffic.
- **Session:** bietet Onion-Routing, hat aber Double Ratchet abgeschafft (keine Forward Secrecy) und keine Post-Quanten-Kryptografie. VOQ bietet **Double Ratchet** (Signal/OMEMO-Niveau), **ML-KEM-768 + HQC-128** und **Cover Traffic**.
- **SimpleX Chat:** stark ohne feste IDs, aber ohne PQC, ohne eingebautes Cover Traffic und abhängig von gewählten Queue-Servern. Bei VOQ sind Relays austauschbar und redundant.
- **Matrix (Element):** föderierte Homeserver sehen den gesamten Raum- und Mitgliedergraphen; kein PQC und kein Tor-first-Design.

### Was VOQ alles gleichzeitig bietet
- **Ohne Nummer, E-Mail und zentralen Server** — nur ein `nsec`-Schlüssel.
- **Dreifacher Post-Quanten-Schutz:** `ML-KEM-768` + `HQC-128` + `secp256k1` für Nachrichten und `ML-DSA-65` für Updates.
- **Double Ratchet + Schutz des sozialen Graphen:** NIP-59, blinde Topics, Tor Fail-Closed Kill-Switch, Padding und Cover Traffic.
- **Sprache mit 1,2 kbit/s (Codec2) + DSP-Stimmenverzerrer** selbst über Tor.
- **Eigene isolierte Netzwerke (`Network Key`)** und BBS-Echokonferenzen in einer App (Desktop, Android, TUI).

---
📥 **VOQ herunterladen & installieren:** https://v33r1e.github.io/voq
