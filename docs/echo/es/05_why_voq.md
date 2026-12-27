---
id: 05_why_voq
lang: es
areas:
  - ES.VOQ.ANNOUNCE
  - ES.VOQ.GENERAL
subject: "Por qué VOQ supera a otros mensajeros"
pin: true
---
La mayoría de los mensajeros obligan a elegir: comodidad con vigilancia/censura, o anonimato sin voz, grupos ni protección poscuántica. VOQ reúne todo en un solo cliente.

### Frente a mensajeros masivos (Telegram, WhatsApp)
- **Telegram:** los chats y grupos normales **no tienen cifrado E2E por defecto** — tus mensajes y grafo de contactos viven en servidores centrales y exige número de teléfono. VOQ no tiene servidores ni KYC, y los DM y grupos secretos van cifrados E2E por defecto.
- **WhatsApp:** código cerrado, servidores de Meta, número obligatorio, recolección masiva de metadatos (quién, con quién, cuándo, desde dónde) y copias en la nube. VOQ elimina corporaciones y oculta metadatos con NIP-59 y Tor.

### Frente a mensajeros privados
- **Signal:** excelente protocolo, pero servidores centralizados (bloqueables), teléfono obligatorio al registrarse, dependencia de Push de Google/Apple y sin Tor Kill-Switch ni Cover Traffic integrados.
- **Session:** tiene enrutamiento Onion, pero eliminó Double Ratchet (sin Forward Secrecy) y carece de criptografía poscuántica. VOQ combina **Double Ratchet** (nivel Signal/OMEMO), **ML-KEM-768 + HQC-128** y **Cover Traffic**.
- **SimpleX Chat:** fuerte por no usar identificadores, pero sin PQC, sin Cover Traffic integrado y dependiente de los servidores de cola elegidos. En VOQ los relays son intercambiables y redundantes.
- **Matrix (Element):** los homeservers federados ven el grafo de salas y participantes; sin PQC ni arquitectura Tor-first.

### Qué ofrece VOQ a la vez
- **Sin teléfono, correo ni servidor central** — solo una clave `nsec`.
- **Protección poscuántica triple:** `ML-KEM-768` + `HQC-128` + `secp256k1` en mensajes y `ML-DSA-65` en actualizaciones.
- **Double Ratchet + protección del grafo social:** NIP-59, temas ciegos, Tor Fail-Closed Kill-Switch, Padding y Cover Traffic.
- **Voz a 1,2 kbps (Codec2) + modulador DSP** para llamadas incluso sobre Tor.
- **Redes privadas aisladas (`Network Key`)** y conferencias BBS en una sola app (Desktop, Android, TUI).

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
