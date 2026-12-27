---
id: 07_voice_and_files
lang: de
areas:
  - DE.VOQ.GENERAL
  - DE.VOQ.ANNOUNCE
subject: "Sprachanrufe, Stimmenverzerrer & sicherer Dateitransfer"
pin: true
---
Mit VOQ kannst du ohne zentrale Server und ohne IP-Lecks telefonieren und Dateien austauschen.

### Sprachanrufe (VoIP)
- **Zwei Codecs:** **Opus HD** für klaren Klang bei guter Leitung und **Codec2 (1,2 kbit/s)** für extrem schwache Netze, 2G/EDGE und stabile Anrufe über Tor.
- **Ende-zu-Ende-Verschlüsselung:** Alle Sprachpakete werden mit `AES-256-GCM` verschlüsselt.
- **IP-Schutz:** Im **Geheimmodus (Tor-Only)** ist direktes P2P-UDP erzwungen deaktiviert — der Anruf läuft über Relays/Tor, dein Gegenüber sieht deine IP nicht.
- **DSP-Stimmenverzerrer:** Direkt während des Gesprächs lässt sich die Stimme verzerren (**Cyber-Pitch / Roboter / Funk**) zum Schutz vor Stimmbiometrie und Spracherkennung.

### Dateitransfer (P2P / Deadrop)
- Jede Datei wird mit einem einmaligen 256-Bit-Schlüssel (`AES-256-GCM`) verschlüsselt, per `SHA-256` geprüft und gegen Path-Traversal geschützt.
- Funktioniert sowohl direkt als auch über Relay-Stream / Tor (ohne IP-Offenlegung).
- **Anhangs-Sanitisierung (Content Security):**
  - Fotos werden über **Image CDR** neu aufgebaut (Neutralisierung versteckter Exploits);
  - ausgehende Dateien werden automatisch von **EXIF- und GPS-Metadaten** bereinigt;
  - Videos werden sicher remuxt, PDF- und Office-Dokumente bereinigt, ausführbare Dateien im strengen Modus blockiert.

**Empfehlung:** Nutze für vertrauliche Dateien das Preset **Paranoid** und prüfe vor dem Versand den Schlüssel-Fingerprint deines Gegenübers.

---
📥 **VOQ herunterladen & installieren:** https://v33r1e.github.io/voq
