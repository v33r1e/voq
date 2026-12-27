---
id: 03_paranoid_opsec
lang: de
areas:
  - DE.VOQ.ANNOUNCE
subject: "Paranoid-Modus & OPSEC: Was aktivieren und was beachten"
pin: true
---
Wenn dein Bedrohungsmodell höher ist als normal, aktiviere den maximalen Schutz in VOQ und beachte grundlegende OPSEC-Regeln. Kryptografie allein hilft nicht bei operativen Fehlern.

### Was in den VOQ-Einstellungen aktivieren
1. **Geheimmodus (Tor-Only):** Sämtlicher Verkehr, Anrufe und Abos laufen strikt über Tor SOCKS5 (`127.0.0.1:9050 / 9150`). Clearnet und direktes P2P-UDP sind gesperrt; bei Tor-Ausfall greift der Fail-Closed Kill-Switch.
2. **Inhaltssicherheit-Preset „Paranoid“:**
   - automatischer Download von Dateien und Medien für alle deaktiviert;
   - eingehende Fotos durchlaufen **Image CDR** (Pixel-Neuaufbau gegen Exploits);
   - ausgehende Dateien werden von EXIF und Metadaten bereinigt;
   - Videos werden remuxt; ungeprüfte PDFs und ausführbare Dateien werden blockiert.
3. **Cover Traffic:** Aktiviere den Hintergrund-Rauschverkehr (WLAN/Desktop), um Zeitpunkt und Rhythmus deiner Aktivität zu verschleiern.
4. **Master-Passwort für die lokale DB:** auf Desktop und Android dringend empfohlen — ohne Passwort liegt `db.key` auf dem Desktop auf der Platte.
5. **Stimmenverzerrer:** Aktiviere bei Anrufen die Stimmmodulation (Cyber-Pitch / Roboter / Funk) gegen Biometrie und Forensik.

### Sicher arbeiten
- **Rollen trennen:** Nutze getrennte Profile für öffentliche Echos und private Kommunikation.
- **Eigenes Netzwerk nutzen:** Für geschlossene Teams erstelle ein separates Netzwerk mit eigenem `Network Key` — völlig isoliert von `VOQ.BBS`.
- **Flüchtige Nachrichten:** Für besonders sensible Inhalte nutze `/live` — Nachrichten existieren nur im RAM und verschwinden nach dem Lesen.
- **Spuren minimieren:** Verlauf regelmäßig bereinigen und keine fremden Originaldateien aufbewahren.

### Was du NICHT tun solltest
- Schalte ein sensibles Profil nie „nur kurz“ auf Clearnet — Relays und Provider sehen sofort die Verbindung zwischen IP und `npub`.
- Verwende keine alten Spitznamen, Fotos, Avatare oder Sprachgewohnheiten aus dem echten Leben.
- Öffne keine Anhänge von Fremden außerhalb einer Sandbox — auch kein „harmloses PDF“.
- Speichere deinen `nsec` niemals in der Cloud, in Handy-Notizen oder in „Gespeicherten Nachrichten“ anderer Messenger.

---
📥 **VOQ herunterladen & installieren:** https://v33r1e.github.io/voq
