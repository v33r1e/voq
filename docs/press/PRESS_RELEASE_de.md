<div align="center">
  <h1>VOQ — Presse- &amp; Share-Kit</h1>
  <p><strong>Du möchtest helfen, VOQ bekannter zu machen? Kopiere, passe an und teile einfach einen der fertigen Texte unten.</strong></p>
  <p>
    <a href="PRESS_RELEASE.md">English</a> ·
    <a href="PRESS_RELEASE_ru.md">Русский</a> ·
    <a href="PRESS_RELEASE_zh.md">中文</a> ·
    <a href="PRESS_RELEASE_fa.md">فارسی</a> ·
    <a href="PRESS_RELEASE_es.md">Español</a> ·
    <strong>Deutsch</strong> ·
    <a href="PRESS_RELEASE_pt.md">Português</a>
  </p>
  <p><a href="../../README_de.md">← Zurück zum README</a> · <a href="https://v33r1e.github.io/voq/">Website &amp; Downloads</a></p>
</div>

---

## 1. Einzeiler (Verzeichnisse, Profile, Awesome-Listen)

```text
VOQ (Voice Over Quantum) — Serverloser Post-Quanten-Messenger (secp256k1 + ML-KEM-768 + HQC-128), 1,2-kbps-Codec2-VoIP mit Echtzeit-Stimmenverzerrer und FidoNet-BBS über Nostr mit Fail-Closed-Tor-Modus. GPL-3.0.
https://v33r1e.github.io/voq/
```

---

## 2. Kurzbeitrag (Nostr, Mastodon, X / Twitter)

```text
VOQ — ein serverloser, post-quantenverschlüsselter Messenger, Voice-Client und BBS auf Basis von Nostr.

• Dreifach-Hybrid-PQC: secp256k1 + ML-KEM-768 + HQC-128
• Fail-Closed-Tor-Modus (keine Clearnet-Leaks)
• 1,2-kbps-Codec2-Sprache + Echtzeit-DSP-Stimmenverzerrer
• Keine Server, keine Telefonnummer, kein Google/Apple-Push

macOS, Linux, Windows, Android & Terminal (TUI) · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## 3. Chat-Weiterleitung (Gruppen & Freunde)

```text
Ein spannendes Open-Source-Projekt zum Anschauen: VOQ (Voice Over Quantum).

Ein dezentraler Messenger, Voice-Client und BBS über Nostr — ganz ohne zentrale Server, ohne Telefonnummer und ohne Google/Apple-Push-Gateways.

Highlights:
- Dreifach-hybride Post-Quanten-Verschlüsselung (secp256k1 + ML-KEM-768 + HQC-128) + Double Ratchet
- Integrierter Fail-Closed-Tor-Modus („Secret“ blockiert allen Verkehr, falls Tor ausfällt)
- Sprachanrufe bis 1,2 kbps (Codec2), die auch über Tor laufen + Echtzeit-Stimmenverzerrer
- Isolierte Privatnetzwerke per 64-Hex-Schlüssel & Echo-Konferenzen im FidoNet-Stil
- Läuft auf macOS, Linux, Windows, Android und im Terminal (TUI)

Freie Software (GPL-3.0):
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## 4. Technischer Beitrag (Reddit, Hacker News, Foren)

**Titelvorschlag:**
```text
VOQ – Serverloser Post-Quanten-Messenger (ML-KEM-768 + HQC-128), 1,2-kbps-Codec2-VoIP über Tor & BBS auf Nostr
```

**Text:**
```text
VOQ (Voice Over Quantum) ist ein nativer Go-Client (macOS, Linux, Windows, Android, TUI) für verschlüsseltes Messaging, VoIP und BBS über Nostr-Relays — ohne zentrale Server, Telefonnummern oder FCM/APNs.

Technische Eckdaten:
- Dreifach-Hybrid-PQC: secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128 (reines Go, kein CGO), Rotation bei jedem DH-Schritt im Double Ratchet mit v1-Abwärtskompatibilität.
- Metadaten- & Verkehrsanalyse-Schutz: NIP-59 Gift Wrap (Rumor -> Seal -> Wrap), Bucket Padding und NIP-40 Cover Traffic im Hintergrund.
- Datenschutzmodi: Expliziter Secret-Modus (Tor SOCKS5 Fail-Closed + erzwungener Relay-Transport gegen WebRTC-IP-Leaks) und Normal-Modus (Direkt / VPN).
- Low-Bitrate-Voice & Video: Opus HD / Codec2 (1200 bps) für Tor und 2G/EDGE, senderseitiger DSP-Stimmenverzerrer und ASCII-Video.
- Private Overlays & BBS: 64-Hex network_key für unsichtbare Privatnetze plus FidoNet-Echo-Konferenzen.
- PQC-Supply-Chain: Dezentrale Nostr-OTA-Updates mit hybriden Ed25519 + ML-DSA-65-Signaturen (FIPS 204) und doppelter SHA-256 / SHA3-512-Prüfung.

Lizenziert unter GNU GPL-3.0.
Website & Downloads: https://v33r1e.github.io/voq/
Repository & Bedrohungsmodell: https://github.com/v33r1e/voq
```

---

## 5. Vollständige Pressemitteilung / Blog-Ankündigung

**Überschrift:** VOQ (Voice Over Quantum): Open-Source-Post-Quanten-Messenger, Low-Bitrate-VoIP und BBS über Nostr

**Zusammenfassung:**
VOQ ist eine freie, quelloffene Kommunikationssuite (GNU GPL-3.0) für Umgebungen, in denen zentrale Server, Telefonnummern-KYC, Push-Gateways großer Konzerne oder schnelle Leitungen nicht vorausgesetzt werden können. Entwickelt in einer einzigen nativen Go-Codebasis für macOS, Linux, Windows, Android und Terminal (TUI), kommuniziert VOQ direkt über öffentliche, private oder `.onion`-Nostr-Relays.

**Mehrschichtige Kryptografie:**
Um „Harvest now, decrypt later“-Angriffen sowie möglichen Durchbrüchen gegen eine einzelne mathematische Problemklasse entgegenzuwirken, kombiniert VOQ drei unabhängige Schlüsselaustausch-Verfahren (`secp256k1 + ML-KEM-768 + HQC-128`) im Double Ratchet. Direktnachrichten nutzen `NIP-59` Gift Wrap, Bucket Padding und Cover Traffic; OTA-Updates werden mit hybriden `Ed25519 + ML-DSA-65`-Signaturen (FIPS 204) geprüft.

**Robuste Sprache & isolierte Netze:**
Neben verschlüsselten Chats und geheimen Gruppen bietet VOQ eine adaptive Voice-Engine bis hinunter zu `Codec2` (1,2 kbps) — nutzbar über Tor — inklusive Echtzeit-DSP-Stimmenverzerrer. Teams können per 64-Hex-`network_key` eigene isolierte Overlay-Netzwerke sowie FidoNet-Echo-Konferenzen betreiben.

**Verfügbarkeit:**
VOQ ist ab sofort unter der GNU General Public License v3.0 auf **https://v33r1e.github.io/voq/** und **https://github.com/v33r1e/voq** verfügbar.

---

## 6. Kurzprofil (für Redaktionen & Verzeichnisse)

| Feld | Wert |
| :--- | :--- |
| **Projektname** | VOQ — Voice Over Quantum |
| **Kategorie** | Post-Quanten-Messenger · Verschlüsseltes VoIP · Nostr BBS |
| **Lizenz** | GNU General Public License v3.0 (GPL-3.0) |
| **Plattformen** | macOS (Apple Silicon), Linux (amd64/arm64), Windows (x64), Android, Terminal (TUI) |
| **Schlüsselaustausch** | Dreifach-Hybrid: `secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **Transport** | Nostr-Relays (Öffentlich / Privat / `.onion`) · Fail-Closed-Tor-Modus `Secret` |
| **Voice-Engine** | Opus HD + Codec2 (1,2 kbps) + Echtzeit-DSP-Stimmenverzerrer |
| **Website** | `https://v33r1e.github.io/voq/` |
| **Repository** | `https://github.com/v33r1e/voq` |
