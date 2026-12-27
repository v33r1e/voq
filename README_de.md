<div align="center">
  <img src="assets/icons/voq.png" alt="VOQ Logo" width="80" height="80" />
  <h1>VOQ — Voice Over Quantum</h1>
  <p><strong>Serverloser, post-quantenverschlüsselter Messenger, Low-Bitrate-Voice-Client und BBS auf Basis von Nostr.</strong></p>
  <p>Keine zentralen Server. Keine Telefonnummern. Keine Push-Gateways von Google oder Apple.</p>
  <p><strong>Website &amp; Downloads: <a href="https://v33r1e.github.io/voq/">v33r1e.github.io/voq</a></strong></p>
  <p>
    <a href="README.md">English</a> ·
    <a href="README_ru.md">Русский</a> ·
    <a href="README_zh.md">中文</a> ·
    <a href="README_fa.md">فارسی</a> ·
    <a href="README_es.md">Español</a> ·
    <strong>Deutsch</strong> ·
    <a href="README_pt.md">Português</a>
  </p>
  <p>
    <a href="#was-voq-unterscheidet">Warum VOQ</a> ·
    <a href="#architektur-im-überblick">Architektur</a> ·
    <a href="#vergleich">Vergleich</a> ·
    <a href="#kernfunktionen">Funktionen</a> ·
    <a href="#schnellstart--installation">Installation</a> ·
    <a href="#benutzerdokumentation">Dokumentation</a> ·
    <a href="#kryptografie--bedrohungsmodell">Sicherheit</a> ·
    <a href="#lizenz">Lizenz</a>
  </p>
</div>

---

VOQ kombiniert einen dreifach-hybriden Post-Quanten-Schlüsselaustausch (`secp256k1 + ML-KEM-768 + HQC-128`), einen Fail-Closed-Tor-Transportmodus, 1,2-kbps-Codec2-Sprachübertragung mit Echtzeit-DSP-Stimmenverzerrer und Echo-Konferenzen im FidoNet-Stil in einer einzigen nativen Go-Codebasis für macOS, Linux, Windows, Android und Terminal (TUI).

---

## Was VOQ unterscheidet

- **Dreifach-hybride Post-Quanten-Verschlüsselung** — Der Schlüsselaustausch kombiniert drei mathematisch unabhängige Primitive: klassisches `secp256k1` ECDH, gitterbasiertes `ML-KEM-768` (FIPS 203) und codebasiertes `HQC-128`. Um die Vertraulichkeit zu brechen, müssen alle drei Ebenen gleichzeitig gebrochen werden. Alle Schlüssel werden deterministisch aus einem einzigen `nsec`-Schlüssel abgeleitet, mit automatischer Abwärtskompatibilität zu v1-Clients.
- **Explizite Datenschutzmodi (`Secret` vs. `Normal`)** — Der Modus `Secret` erzwingt Tor-only-Routing über lokales SOCKS5 (`9050`, `9150`, `9052` oder Whonix-Gateway) mit Fail-Closed-Kill-Switch: Fällt Tor aus, werden alle ausgehenden Nachrichten, Anrufe, Abonnements und Benachrichtigungen blockiert statt ins Clearnet auszuweichen. Der Modus `Normal` erlaubt direkte Verbindungen oder VPN.
- **Sprache bei 1,2 kbps + Echtzeit-DSP-Scrambler** — Anrufe wechseln zwischen Opus HD und dem `Codec2`-Vocoder (1200 bps) und ermöglichen verständliche Sprache über Tor-Circuits, 2G/EDGE oder überlastete Leitungen. Ein integrierter DSP-Scrambler (Robot, Deep, Radio) verändert Stimmformanten vor der Kodierung in Echtzeit gegen automatisierte Stimmbiometrie.
- **Schutz von Metadaten & gegen Verkehrsanalyse** — Direktnachrichten nutzen dreischichtiges `NIP-59` Gift Wrap (`Rumor -> Seal -> Wrap`) mit Wegwerfschlüsseln und zufälligem Zeitstempel-Jitter, kombiniert mit festem **Bucket Padding** und einem Hintergrund-Generator für **Cover Traffic**.
- **Isolierte Overlay-Netzwerke & BBS-Echos** — Neben dem öffentlichen Nostr kann jede Gruppe über einen 64-stelligen Hex-Schlüssel (`network_key`) ein privates Overlay-Netzwerk betreiben, das für öffentliche Clients unsichtbar bleibt — inklusive verschachtelter FidoNet-Echo-Konferenzen für Offline-Lektüre.
- **Keine zentrale Infrastruktur** — Keine Konten, keine Telefonnummern, keine Token oder Blockchain-Gebühren und keine Push-Gateways von Google FCM oder Apple APNs. Clients sprechen direkt mit öffentlichen, eigenen oder `.onion`-Nostr-Relays.

---

## Architektur im Überblick

```text
+-----------------------------------------------------------------------+
|  VOQ Client  (macOS / Linux / Windows GUI · Android · Terminal TUI)   |
|  Local SQLite (Argon2id + AES-256-GCM) · Android KeyStore             |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Cryptographic Pipeline                                               |
|  * Triple-Hybrid KEM: secp256k1 + ML-KEM-768 + HQC-128 (per-step DR)  |
|  * Authenticated Payload: AES-256-GCM + domain-separated HKDF-SHA256  |
|  * Metadata Layer: NIP-59 Gift Wrap + Bucket Padding + Cover Traffic  |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Transport Policy                                                     |
|  * Secret Mode : Tor SOCKS5 Fail-Closed (blocks all clearnet leaks)   |
|  * Normal Mode : Direct / VPN WebSocket & optional P2P                |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Decentralized Nostr Relays  (Public · Private · Tor Onion v3)        |
|  Relays store only encrypted envelopes — zero central server          |
+-----------------------------------------------------------------------+
```

---

## Vergleich

| Funktion | VOQ | Signal | Session | SimpleX Chat | Matrix (Element / FluffyChat) | Telegram |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **Standardmäßig E2E (Chats & Gruppen)** | Ja | Ja | Ja | Ja | Teilweise (je nach Raum) | Nein (nur 1:1 Secret Chats) |
| **Post-Quanten-Kryptografie (PQC)** | Dreifach-Hybrid (`ML-KEM-768` + `HQC-128`) | `PQXDH` + `SPQR` | Nein | Nein | Nein | Nein |
| **Forward Secrecy & PCS (1:1)** | Double Ratchet | Double Ratchet | Nein | Double Ratchet | Olm / Megolm (eingeschränktes PCS) | Nur Secret Chats |
| **Keine Telefonnummer / Kein KYC** | Ja (`nsec`-Schlüssel) | Nein | Ja | Ja | Ja (Homeserver-Konto) | Nein |
| **Keine zentralen Server** | Ja (Nostr-Relays) | Nein | Oxen-Nodes | Queue-Server | Föderierte Homeserver | Nein |
| **Tor Fail-Closed Modus** | Integriert (`Secret`) | Nein | Integriertes Onion | Externes Orbot/Tor | Nein | Nein |
| **Padding + Cover Traffic** | Beides | Nur Padding | Nein | Feste Blöcke | Nein | Nein |
| **Keine FCM / APNs Push-Leaks** | Ja | Nein | Optional | Ja | Client-abhängig | Nein |
| **1,2-kbps-Voice + Scrambler** | Ja | Nein | Nein | Nein | Nein | Nein |
| **PQC-signierte OTA-Updates** | `Ed25519` + `ML-DSA-65` | Store / OS | Store / OS | Store / OS | Store / OS | Store / OS |

---

## Kernfunktionen

### Messaging & Geheime Gruppen
- **1:1-Direktnachrichten**: Double Ratchet mit `secp256k1 + ML-KEM-768 + HQC-128`-Kapselung in jedem DH-Schritt, Robustheit gegen vertauschte Relay-Pakete und Live-Upgrade bestehender v1-Sitzungen auf v2 ohne Chat-Reset.
- **Geheime Gruppen**: Gruppenweites 256-Bit-`MasterSecret` mit geblindeten Epochen-Topics (`sg_*`) über `HMAC-SHA256`, `AES-256-GCM`-Verschlüsselung und automatischem Rekeying beim Austritt oder Entfernen eines Mitglieds.
- **Flüchtige Nachrichten & Einmalmedien**: `/live`-Nachrichten existieren nur im RAM und verschwinden nach dem Lesen; Burn-after-Unblur-Medien für einmaliges Ansehen.
- **Multi-Profil**: Mehrere isolierte Identitäten parallel auf demselben Gerät mit getrenntem Speicher und eigenen Sicherheitsrichtlinien.

### Sprache & ASCII-Video
- **Adaptiver Voice-Stack**: Wechsel zwischen Opus HD und `Codec2` (1200 bps) für extrem schmale Bandbreiten und Tor-Verbindungen.
- **Keine WebRTC-IP-Leaks**: Im `Secret`-Modus (Tor) laufen Sprach- und Dateiübertragungen zwingend über verschlüsselten Relay-Transport — direktes UDP/ICE/STUN ist deaktiviert.
- **DSP-Stimmenverzerrer**: Echtzeit-Modulation (`Robot`, `Deep`, `Radio`) senderseitig vor der Kodierung.
- **ASCII-Video**: Extrem bandbreitensparendes Zeichen-Video für eingeschränkte Netze und Terminal-Workflows.

### BBS & Private Overlay-Netzwerke
- **FidoNet-Echo-Konferenzen**: Thread-Diskussionen, Offline-Lesen und Echo-Signaturen über Desktop-GUI, Android und Terminal-TUI.
- **Räumliche Netzwerktrennung (`network_key`)**: Vollständig isolierte Overlay-Netzwerke per 64-Hex-Schlüssel, unsichtbar für öffentliche Nostr-Clients.

### Lokaler Speicher & Supply-Chain-Sicherheit
- **Verschlüsselte lokale Datenbank**: Sensible Felder mit `AES-256-GCM` und `Argon2id`-Schlüsselableitung; Android unterstützt den Android KeyStore ohne `db.key` auf dem Dateisystem.
- **Dezentraler PQC-OTA-Updater**: Signierte Release-Manifeste (`Kind 30099`) und 32-KB-Chunks (`Kind 30100`) über Nostr-Relays, geprüft mit hybriden `Ed25519 + ML-DSA-65`-Signaturen (FIPS 204), doppelten `SHA-256` + `SHA3-512`-Hashes und striktem Anti-Downgrade (`version_code`).

---

## Schnellstart & Installation

VOQ läuft nativ auf **macOS (Apple Silicon)**, **Linux (amd64 / arm64)**, **Windows (x64)**, **Android** und im **Terminal (TUI)** ohne Administrator- oder `sudo`-Rechte.

### Erster Start: Datenschutzmodus wählen
Beim ersten Start fragt VOQ nach dem Betriebsmodus (wird gespeichert und lässt sich später in den Einstellungen ändern):
- **Modus `Secret` (empfohlen für Anonymität)**: Leitet den gesamten Verkehr über lokales Tor SOCKS5 (`127.0.0.1:9050`, Tor Browser `9150`, Orbot `9050` oder Whonix `10.152.152.10`). Läuft Tor nicht, blockiert VOQ ausgehende Nachrichten/Anrufe und weist auf den Start von Tor oder Orbot hin.
- **Modus `Normal`**: Verbindet sich direkt über das normale Netz oder VPN ohne lokalen Tor-Daemon.

<details>
<summary><strong>Aus dem Quellcode bauen & Installer (macOS, Linux, Windows, Android)</strong></summary>

Erfordert **Go 1.26+** (reines Go, kein CGO für HQC-128 / ML-KEM-768 erforderlich).

- **macOS**:
  ```bash
  ./build.sh
  ```
  Erstellt `voq`, `voq_darwin_arm64` sowie den selbstextrahierenden Installer `voq-installer-macos-arm64.sh` (installiert nach `~/Applications/VOQ.app` und `~/.local/bin/voq` ohne `sudo`).

- **Linux**:
  ```bash
  ./build_linux.sh
  ```
  Erstellt `voq_linux_amd64`, `voq_linux_arm64` und die Installer `voq-installer-linux-<arch>.sh` (installiert nach `~/.local/bin/voq` und `~/.local/share/applications/voq.desktop` ohne `sudo`).

- **Windows**:
  ```bash
  ./build_windows.sh
  ```
  Erstellt `voq.exe` (`voq_windows_amd64.exe`) und den Inno-Setup-Installer `VOQ-Setup-x64.exe` (installiert nach `%LOCALAPPDATA%\Programs\VOQ\voq.exe` ohne UAC).

- **Android**:
  ```bash
  ./build.sh mobile
  ./install_android.sh
  ```

</details>

<details>
<summary><strong>Lokale Datenverzeichnisse & Umgebungsvariablen</strong></summary>

- **Linux / macOS**: `~/.voq` (`~/.voq-test` für `--test`-Builds), Verzeichnisrechte `0700`, `db.key` mit `0600`.
- **Windows**: `%LOCALAPPDATA%\VOQ` (`%LOCALAPPDATA%\VOQ-Test` für `--test`), WebView2-Cache isoliert unter `%LOCALAPPDATA%\VOQ\webview2`.
- **Android**: App-privates Verzeichnis + Android KeyStore.
- **Benutzerdefinierter Pfad**: Umgebungsvariable `NOSTR_BBS_DATA_DIR` (oder `NOSTR_GOLDED_HOME` unter Windows).
- Neuinstallation oder Deinstallation behält Benutzerdaten standardmäßig bei, sofern das Löschen nicht ausdrücklich bestätigt wird.

</details>

---

## Benutzerdokumentation

| # | Anleitung |
| :-: | :--- |
| 1 | [Willkommen bei VOQ: Was, wo und wie](docs/echo/de/01_welcome.md) |
| 2 | [VOQ-Sicherheit: Wo, was und wie wir verschlüsseln](docs/echo/de/02_security.md) |
| 3 | [Paranoid-Modus & OPSEC: Was aktivieren und was beachten](docs/echo/de/03_paranoid_opsec.md) |
| 4 | [FAQ: Häufige Fragen zu VOQ](docs/echo/de/04_faq.md) |
| 5 | [Warum VOQ besser ist als andere Messenger](docs/echo/de/05_why_voq.md) |
| 6 | [Geheime Gruppen & isolierte Netzwerke (Network Key)](docs/echo/de/06_secret_networks.md) |
| 7 | [Sprachanrufe, Stimmenverzerrer & sicherer Dateitransfer](docs/echo/de/07_voice_and_files.md) |
| 8 | [Sicher kennenlernen & Regeln für das MEET-Echo](docs/echo/de/08_meet_etiquette.md) |

> **Du möchtest helfen, VOQ zu verbreiten?** Fertige Beiträge, Chat-Texte und Pressemitteilung: [Presse- & Share-Kit](docs/press/PRESS_RELEASE_de.md).

---

## Kryptografie & Bedrohungsmodell

<details>
<summary><strong>Kryptografische Primitive & Protokollschutz</strong></summary>

| Komponente | Primitive & Konstruktion |
| :--- | :--- |
| **Hybrider Schlüsselaustausch (v2)** | `secp256k1` ECDH + `ML-KEM-768` (FIPS 203) + `HQC-128` (v5), kombiniert via domänengetrenntem `HKDF-SHA256` mit Transkript-Bindung |
| **1:1-Ratcheting** | Double Ratchet mit `ML-KEM-768` + `HQC-128` pro DH-Schritt, `HMAC-SHA256`-Chain-KDF und explizitem Speicherlöschen (`MemZero`) |
| **Nachrichten-AEAD** | `AES-256-GCM` mit zufälligen 12-Byte-Nonces und Domänentrennung (veraltetes `NIP-04` AES-CBC vollständig entfernt) |
| **Metadaten-Umschlag** | `NIP-59` Gift Wrap (`Kind 14` -> `Kind 13` -> `Kind 1059`/`20004`) mit ephemeren Schlüsseln und zufälligem Zeitstempel-Jitter |
| **Schutz vor Verkehrsanalyse** | Bucket Padding (`512 B` bis `32 KB`, `2 KB`-Schritte über `16 KB`) + NIP-40 Cover Traffic + Trial-Decryption-Rate-Limiter |
| **Geheime Gruppen** | 256-Bit-`MasterSecret` -> geblindete `HMAC-SHA256`-Topics (`sg_*`) + `AES-256-GCM` + `RekeyGroupOnMemberLeave` |
| **Sprache & Dateiübertragung** | `AES-256-GCM` für Opus/Codec2-Frames; ephemere 256-Bit-Schlüssel + `SHA-256` + Path-Traversal-Schutz für Dateien |
| **Daten im Ruhezustand** | Feldverschlüsselung `AES-256-GCM` (`enc:v1:`) mit `Argon2id` (`64 MB` RAM, `4` Threads, `16 B` Salt) und Android KeyStore |
| **Supply-Chain-OTA** | Hybride `Ed25519 + ML-DSA-65`-Signaturen (FIPS 204) + doppelte `SHA-256` / `SHA3-512`-Prüfung + Anti-Downgrade |

</details>

### Bedrohungsmodell

**Entwickelt zur Abwehr von:**
- **„Harvest now, decrypt later“ (HNDL)** durch quantenfähige Angreifer (abgesichert durch Dreifach-Hybrid `secp256k1 + ML-KEM-768 + HQC-128`).
- **Überwachung durch Relays und ISPs** bezüglich Inhalt, Absender und Nachrichtengröße (`NIP-59`, Bucket Padding, Cover Traffic und `Secret`-Tor-Modus).
- **Zentralen Abschaltungen und Metadaten-Anfragen** (kein zentraler Server, keine Telefonnummern, keine Push-Server).
- **Automatisierter Stimmbiometrie** bei abgehörtem Audio (E2E-Verschlüsselung + senderseitiger DSP-Scrambler).
- **Manipulierten Updates** (PQC-signierte Nostr-OTA-Manifeste und Anti-Downgrade-Prüfung).

**Außerhalb des Schutzbereichs / bekannte Grenzen:**
- **Kompromittiertes Endgerät oder Betriebssystem**: Kontrolliert ein Angreifer Gerät, Tastatur oder Bildschirm, schützt Transportverschlüsselung keine aktive Sitzung.
- **Globaler passiver Beobachter**: Ein Gegner, der Ein- und Ausgangsknoten von Tor gleichzeitig überwacht, kann weiterhin Zeitkorrelationen durchführen.
- **Direktverbindung im `Normal`-Modus**: Relay-Verbindungen sind verschlüsselt und durch Cover Traffic über verteilte Relays geschützt; wie bei jeder direkten Internetverbindung ohne Tor oder VPN bleibt die IP-Adresse jedoch auf Netzwerkebene sichtbar (allerdings nur für zufällig verteilte Relays, die einem Beobachter vorab nicht bekannt sind). Für IP-Anonymität einfach in den `Secret`-Modus (Tor) wechseln.
- **Unverschlüsselte Desktop-Festplatte**: Ohne Master-Passwort auf dem Desktop liegt `db.key` lokal (`0600`) und SQLite-Schema/Zeitstempel bleiben unverschlüsselt. Vollfestplattenverschlüsselung und starkes Master-Passwort nutzen.

---

## Lizenz

Copyright (c) 2026 VOQ Contributors.

VOQ ist freie Software unter der **GNU General Public License v3.0 (GPL-3.0)**. Den vollständigen Lizenztext findest du in [LICENSE](LICENSE).
