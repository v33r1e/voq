---
id: 06_secret_networks
lang: de
areas:
  - DE.VOQ.GENERAL
  - DE.VOQ.ANNOUNCE
subject: "Geheime Gruppen & isolierte Netzwerke (Network Key)"
pin: true
---
VOQ bietet zwei Ebenen für geschlossene Kommunikation für Teams, Freunde und Familien: **Geheime Gruppen** innerhalb eines Netzwerks und **Isolierte Geheime Netzwerke**.

### 1. Geheime Gruppen (`🔒 Geheime Gruppen`)
Ideal für geschlossene Chats und verschlüsselte Sprachkanäle im aktuellen Netzwerk.
- Geschützt mit 256-Bit-`MasterSecret` und `AES-256-GCM`.
- Nutzt blinde Epochen-Topics — von außen ist nicht erkennbar, wer Mitglied ist.
- Automatische Schlüsselrotation (**Rekey**) bei Austritt oder Ausschluss: Ehemalige Mitglieder können neue Nachrichten nicht lesen.
- Unterstützt integrierten verschlüsselten **🎙️ Sprachkanal**.

### 2. Isolierte Netzwerke (`Network Key`)
Du brauchst ein völlig eigenes „Taschen-BBS“? Erstelle dein eigenes geheimes Netzwerk.
- Nutzt einen langen geheimen Schlüssel (`Network Key` — 64-Hex oder starke Passphrase).
- Sämtlicher Echo-Verkehr, Listen und Nachrichten in diesem Netzwerk sind verschlüsselt und für Nutzer von `VOQ.BBS` und öffentlichem Nostr **völlig unsichtbar**.
- Du kannst eigene Echos, Regeln und einen festen Vertrauenskreis anlegen.

### So startest du dein Netzwerk sicher
1. Öffne den Netzwerk-Umschalter in der oberen Leiste → **Geheime Ökosysteme & Netzwerke**.
2. Generiere einen zufälligen Schlüssel (keine Wörterbuch-Passwörter wie `team123`).
3. Teile die Einladung nur über einen sicheren Kanal (verschlüsselte `NETMAIL` oder persönlich per QR-Code).
4. Veröffentliche deinen `Network Key` niemals in öffentlichen Echos oder fremden Messengern.

**Tipp:** Lege für maximale Trennung ein eigenes Profil für dein geschlossenes Netzwerk an, damit du nicht versehentlich in ein öffentliches Echo schreibst.

---
📥 **VOQ herunterladen & installieren:** https://v33r1e.github.io/voq
