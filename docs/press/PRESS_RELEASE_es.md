<div align="center">
  <h1>VOQ — Kit de prensa y difusión</h1>
  <p><strong>¿Quieres ayudar a dar a conocer VOQ? Copia, adapta y comparte cualquiera de los mensajes listos para usar de abajo.</strong></p>
  <p>
    <a href="PRESS_RELEASE.md">English</a> ·
    <a href="PRESS_RELEASE_ru.md">Русский</a> ·
    <a href="PRESS_RELEASE_zh.md">中文</a> ·
    <a href="PRESS_RELEASE_fa.md">فارسی</a> ·
    <strong>Español</strong> ·
    <a href="PRESS_RELEASE_de.md">Deutsch</a> ·
    <a href="PRESS_RELEASE_pt.md">Português</a>
  </p>
  <p><a href="../../README_es.md">← Volver al README</a> · <a href="https://v33r1e.github.io/voq/">Sitio web y descargas</a></p>
</div>

---

## 1. Descripción en una línea (directorios, perfiles, listas Awesome)

```text
VOQ (Voice Over Quantum) — Mensajero poscuántico sin servidores (secp256k1 + ML-KEM-768 + HQC-128), voz Codec2 a 1.2 kbps con distorsionador DSP y BBS estilo FidoNet sobre Nostr con modo Tor fail-closed. GPL-3.0.
https://v33r1e.github.io/voq/
```

---

## 2. Publicación corta (Nostr, Mastodon, X / Twitter)

```text
Conoce VOQ — mensajero descentralizado con cifrado poscuántico, cliente de voz y BBS sobre Nostr.

• Cifrado poscuántico triple híbrido: secp256k1 + ML-KEM-768 + HQC-128
• Modo Tor fail-closed (sin fugas a clearnet)
• Voz Codec2 a 1.2 kbps + distorsionador DSP en tiempo real
• Sin servidores centrales, sin teléfono, sin push de Google/Apple

macOS, Linux, Windows, Android y Terminal (TUI) · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## 3. Mensaje para reenviar en chats (Telegram, Signal, grupos)

```text
Comparto un proyecto open-source que merece la pena conocer: VOQ (Voice Over Quantum).

Es un mensajero descentralizado, app de voz y BBS sobre Nostr sin servidores centrales, sin número de teléfono y sin notificaciones push de Google/Apple.

Lo más destacable:
- Cifrado poscuántico triple híbrido (secp256k1 + ML-KEM-768 + HQC-128) + Double Ratchet
- Modo Tor fail-closed integrado (el modo Secret bloquea todo el tráfico si Tor se detiene)
- Llamadas de voz hasta 1.2 kbps (Codec2) funcionales sobre Tor + distorsionador de voz en tiempo real
- Redes privadas aisladas mediante clave hexadecimal de 64 caracteres y conferencias estilo FidoNet
- Disponible para macOS, Linux, Windows, Android y Terminal (TUI)

Software libre (GPL-3.0):
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## 4. Publicación técnica (Reddit, Hacker News, foros)

**Título sugerido:**
```text
VOQ – Mensajero poscuántico sin servidores (ML-KEM-768 + HQC-128), voz Codec2 a 1.2 kbps sobre Tor y BBS en Nostr
```

**Cuerpo:**
```text
VOQ (Voice Over Quantum) es un cliente nativo en Go (macOS, Linux, Windows, Android, TUI) que combina mensajería, VoIP y BBS sobre relés Nostr sin servidores centrales, números de teléfono ni pasarelas FCM/APNs.

Detalles técnicos:
- PQC Triple Híbrido: secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128 (Go puro, sin CGO) con rotación en cada paso DH de Double Ratchet y compatibilidad retroactiva v1.
- Protección de metadatos y tráfico: NIP-59 Gift Wrap (Rumor -> Seal -> Wrap), Bucket Padding y Cover Traffic en segundo plano con expiración NIP-40.
- Modos de privacidad: modo Secret (Tor SOCKS5 fail-closed y transporte forzado por relé para evitar fugas IP de WebRTC) y modo Normal (directo / VPN).
- Voz de bajo bitrate y vídeo: Opus HD / Codec2 (1200 bps) para Tor y redes 2G/EDGE, distorsionador DSP en origen y vídeo ASCII.
- Redes privadas y BBS: overlays aislados por clave network_key de 64 caracteres hexadecimales + conferencias echo estilo FidoNet.
- Cadena de suministro PQC: actualizaciones OTA por Nostr firmadas con Ed25519 + ML-DSA-65 (FIPS 204) y doble verificación SHA-256 / SHA3-512.

Licencia GNU GPL-3.0.
Sitio web y descargas: https://v33r1e.github.io/voq/
Repositorio y modelo de amenazas: https://github.com/v33r1e/voq
```

---

## 5. Nota de prensa completa / anuncio de blog

**Titular:** VOQ (Voice Over Quantum): mensajero poscuántico de código abierto, voz de bajo bitrate y BBS sobre Nostr

**Resumen:**
VOQ es una suite de comunicación libre (GNU GPL-3.0) pensada para entornos donde no se puede confiar en servidores centrales, registro por número de teléfono, servicios push corporativos ni conexiones de gran ancho de banda. Construido en una única base de código nativa en Go para macOS, Linux, Windows, Android y Terminal (TUI), VOQ opera directamente sobre relés Nostr públicos, privados o `.onion`.

**Criptografía en profundidad:**
Para defenderse contra ataques «capturar ahora, descifrar después» y posibles avances criptoanalíticos contra una sola familia matemática, VOQ integra un intercambio de claves triple híbrido (`secp256k1 + ML-KEM-768 + HQC-128`) dentro de Double Ratchet. Los mensajes usan `NIP-59` Gift Wrap, relleno de tamaño fijo y tráfico de cobertura, mientras que las actualizaciones OTA se verifican con firmas poscuánticas `Ed25519 + ML-DSA-65` (FIPS 204).

**Voz resistente y redes aisladas:**
Además de chats cifrados y grupos secretos, VOQ incluye un motor de voz adaptativo con `Codec2` a 1.2 kbps —viable incluso sobre circuitos Tor— junto a un distorsionador DSP en tiempo real. Los equipos también pueden levantar redes overlay privadas mediante `network_key` y foros tipo FidoNet.

**Disponibilidad:**
VOQ está disponible bajo licencia GNU GPL-3.0 en **https://v33r1e.github.io/voq/** y **https://github.com/v33r1e/voq**.

---

## 6. Ficha rápida (para periodistas y directorios)

| Campo | Valor |
| :--- | :--- |
| **Nombre** | VOQ — Voice Over Quantum |
| **Categoría** | Mensajero poscuántico · VoIP cifrado · Nostr BBS |
| **Licencia** | GNU General Public License v3.0 (GPL-3.0) |
| **Plataformas** | macOS (Apple Silicon), Linux (amd64/arm64), Windows (x64), Android, Terminal (TUI) |
| **Intercambio de claves** | Triple híbrido: `secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **Transporte** | Relés Nostr (Públicos / Privados / `.onion`) · Modo Tor Fail-Closed `Secret` |
| **Motor de voz** | Opus HD + Codec2 (1.2 kbps) + Distorsionador DSP en tiempo real |
| **Sitio web** | `https://v33r1e.github.io/voq/` |
| **Repositorio** | `https://github.com/v33r1e/voq` |
