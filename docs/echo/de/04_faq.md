---
id: 04_faq
lang: de
areas:
  - DE.VOQ.GENERAL
subject: "FAQ: Häufige Fragen zu VOQ"
pin: true
---
### Was passiert, wenn ich meinen `nsec` verliere?
Er lässt sich nicht wiederherstellen. VOQ hat keinen zentralen Server, keinen Support mit Kontozugriff und kein Passwort-Reset. Sichere deinen `nsec` direkt nach dem Erstellen offline.

### Können Relays meine Nachrichten und Kontakte sehen?
- **Direktnachrichten (NETMAIL):** Relays sehen nur einen verschlüsselten NIP-59-Umschlag ohne Absender und genaue Uhrzeit. Der Inhalt ist dreifach-hybrid mit `ML-KEM-768 + HQC-128 + secp256k1` und Double Ratchet geschützt.
- **Geheime Gruppen & Netzwerke:** verschlüsselt mit dem Gruppen-/Netzwerkschlüssel (`AES-256-GCM`).
- **Wichtig:** Ohne Tor sieht ein Relay deine IP-Adresse und das äußere Empfänger-Tag `#p`. Für volle Netzwerkanonymität aktiviere den **Geheimmodus (Tor-Only)**.

### Warum gibt es keine Telefonnummer und kein Google/Apple Push?
Telefonnummern sind direkt an deine Identität gekoppelt, und FCM/APNs geben Benachrichtigungs-Metadaten an Konzerne weiter. VOQ verbindet sich direkt mit Relays ohne Vermittler.

### Warum werden Bilder und Dateien nicht automatisch geladen?
Das schützt vor Exploits und Datenlecks (besonders im Preset **Paranoid**). Medien und Dokumente werden erst per Klick geladen und bereinigt (CDR / EXIF-Entfernung / Video-Remux).

### Wie funktionieren Anrufe über schwaches Internet oder Tor?
VOQ wechselt von HD Opus auf den **Codec2-Vocoder (1,2 kbit/s)** — verständliche Sprache funktioniert selbst über Tor, 2G/EDGE und überlastete Leitungen.

### Kann ich mehrere Konten gleichzeitig nutzen?
Ja. VOQ unterstützt Multi-Profile mit isolierten Datenbanken und eigenen Sicherheitseinstellungen pro Profil.

### Wie kommen Updates ohne App Store / Google Play?
Über den eingebauten dezentralen OTA-Updater via Nostr. Jedes Release wird per Doppel-Hash (`SHA-256 + SHA3-512`) und hybrider Post-Quanten-Signatur (`Ed25519 + ML-DSA-65`) geprüft.

### Braucht man Krypto, Token oder Gebühren für Nachrichten?
Nein. Null Gebühren, null Token, null Blockchain.

---
📥 **VOQ herunterladen & installieren:** https://v33r1e.github.io/voq
