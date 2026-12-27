<div align="center">
  <img src="assets/icons/voq.png" alt="Logo de VOQ" width="80" height="80" />
  <h1>VOQ — Voice Over Quantum</h1>
  <p><strong>Mensajero descentralizado con cifrado poscuántico, cliente de voz de bajo bitrate y BBS sobre Nostr.</strong></p>
  <p>Sin servidores centrales. Sin números de teléfono. Sin pasarelas push de Google ni Apple.</p>
  <p><strong>Sitio web y descargas: <a href="https://v33r1e.github.io/voq/">v33r1e.github.io/voq</a></strong></p>
  <p>
    <a href="README.md">English</a> ·
    <a href="README_ru.md">Русский</a> ·
    <a href="README_zh.md">中文</a> ·
    <a href="README_fa.md">فارسی</a> ·
    <strong>Español</strong> ·
    <a href="README_de.md">Deutsch</a> ·
    <a href="README_pt.md">Português</a>
  </p>
  <p>
    <a href="#qué-hace-diferente-a-voq">Por qué VOQ</a> ·
    <a href="#arquitectura">Arquitectura</a> ·
    <a href="#comparativa">Comparativa</a> ·
    <a href="#capacidades-principales">Capacidades</a> ·
    <a href="#inicio-rápido-e-instalación">Instalación</a> ·
    <a href="#documentación-de-usuario">Documentación</a> ·
    <a href="#criptografía-y-modelo-de-amenazas">Seguridad</a> ·
    <a href="#licencia">Licencia</a>
  </p>
</div>

---

VOQ reúne intercambio de claves poscuántico triple híbrido (`secp256k1 + ML-KEM-768 + HQC-128`), modo de transporte Tor con bloqueo ante fallos (fail-closed), voz Codec2 a 1.2 kbps con distorsionador DSP en tiempo real y conferencias tipo FidoNet en una sola base de código nativa en Go para macOS, Linux, Windows, Android y Terminal (TUI).

---

## Qué hace diferente a VOQ

- **Cifrado poscuántico triple híbrido** — El establecimiento de claves combina tres primitivas matemáticamente independientes: `secp256k1` ECDH clásico, `ML-KEM-768` basado en retículos (FIPS 203) y `HQC-128` basado en códigos. Comprometer la confidencialidad exige romper las tres capas a la vez, con derivación determinista desde una única clave `nsec` y compatibilidad automática con clientes v1.
- **Modos de privacidad explícitos (`Secret` y `Normal`)** — El modo `Secret` fuerza todo el tráfico por Tor SOCKS5 local (`9050`, `9150`, `9052` o pasarela Whonix) con un kill-switch fail-closed: si Tor cae, todos los mensajes salientes, llamadas, suscripciones y notificaciones se bloquean sin volver nunca a clearnet. El modo `Normal` permite conexión directa o VPN cuando no se requiere Tor.
- **Voz a 1.2 kbps + distorsionador DSP en tiempo real** — Las llamadas alternan entre Opus HD y el vocoder `Codec2` (1200 bps), manteniendo voz inteligible sobre circuitos Tor, redes 2G/EDGE o enlaces saturados. Un distorsionador DSP integrado (Robot, Deep, Radio) modifica los formantes vocales en tiempo real antes de codificar para dificultar la biometría de voz automatizada.
- **Defensa de metadatos y contra análisis de tráfico** — Los mensajes directos usan `NIP-59` Gift Wrap de tres capas (`Rumor -> Seal -> Wrap`) con claves desechables y desplazamiento aleatorio de marcas de tiempo, junto con relleno de tamaño fijo (**Bucket Padding**) y tráfico de cobertura en segundo plano (**Cover Traffic**).
- **Redes overlay aisladas y ecos BBS** — Además del Nostr público, cualquier equipo puede crear una red overlay privada mediante una clave hexadecimal de 64 caracteres (`network_key`), invisible para clientes públicos, junto con conferencias en árbol estilo FidoNet para lectura sin conexión.
- **Cero infraestructura central** — Sin cuentas, sin números de teléfono, sin tokens ni comisiones blockchain y sin notificaciones push vía Google FCM o Apple APNs. Los clientes se conectan directamente a relés Nostr públicos, propios o `.onion`.

---

## Arquitectura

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

## Comparativa

| Capacidad | VOQ | Signal | Session | SimpleX Chat | Matrix (Element / FluffyChat) | Telegram |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **E2E por defecto (chats y grupos)** | Sí | Sí | Sí | Sí | Parcial (según sala) | No (solo Secret Chats 1:1) |
| **Criptografía poscuántica (PQC)** | Triple híbrido (`ML-KEM-768` + `HQC-128`) | `PQXDH` + `SPQR` | No | No | No | No |
| **Forward Secrecy y PCS (1:1)** | Double Ratchet | Double Ratchet | No | Double Ratchet | Olm / Megolm (PCS limitado) | Solo Secret Chats |
| **Sin teléfono / Sin KYC** | Sí (clave `nsec`) | No | Sí | Sí | Sí (cuenta en homeserver) | No |
| **Sin servidores centrales** | Sí (relés Nostr) | No | Nodos Oxen | Servidores de cola | Homeservers federados | No |
| **Modo Tor Fail-Closed** | Integrado (`Secret`) | No | Onion integrado | Orbot/Tor externo | No | No |
| **Padding + Cover Traffic** | Ambos | Solo Padding | No | Bloques fijos | No | No |
| **Sin fugas FCM / APNs** | Sí | No | Opcional | Sí | Depende del cliente | No |
| **Voz 1.2 kbps + Scrambler** | Sí | No | No | No | No | No |
| **Actualizaciones OTA con PQC** | `Ed25519` + `ML-DSA-65` | Tienda / SO | Tienda / SO | Tienda / SO | Tienda / SO | Tienda / SO |

---

## Capacidades principales

### Mensajería y grupos secretos
- **Mensajes directos 1:1**: Double Ratchet con encapsulación `secp256k1 + ML-KEM-768 + HQC-128` en cada paso DH, tolerancia a mensajes desordenados en relés y actualización en vivo de sesiones v1 a v2 sin reiniciar chats.
- **Grupos secretos**: `MasterSecret` de 256 bits por grupo con temas cegados por época (`sg_*`) vía `HMAC-SHA256`, cifrado `AES-256-GCM` y rotación automática de claves al salir o expulsar un miembro.
- **Mensajes efímeros y multimedia de un solo uso**: Comando `/live` para mensajes en memoria que desaparecen al leerse, y multimedia burn-after-unblur para visualización única.
- **Multiperfil**: Ejecuta múltiples identidades aisladas en paralelo en el mismo equipo con almacenamiento y políticas de seguridad independientes.

### Voz y vídeo ASCII
- **Pila de voz adaptativa**: Cambio entre Opus HD y `Codec2` (1200 bps) para enlaces muy limitados y rutas Tor.
- **Sin fugas de IP por WebRTC**: En modo `Secret` (Tor), la voz y las transferencias de archivos van forzadamente por transporte cifrado vía relé, desactivando UDP/ICE/STUN directo.
- **Distorsionador DSP**: Modulación de voz en tiempo real (`Robot`, `Deep`, `Radio`) en el emisor antes de codificar.
- **Vídeo ASCII**: Flujo de vídeo en caracteres de ancho de banda mínimo para conexiones restringidas y terminal.

### BBS y redes overlay privadas
- **Conferencias echo estilo FidoNet**: Hilos de discusión, lectura sin conexión y firmas de eco en GUI de escritorio, Android y TUI.
- **Aislamiento espacial (`network_key`)**: Crea redes overlay privadas con una clave hexadecimal de 64 caracteres, invisibles para clientes Nostr públicos.

### Almacenamiento y seguridad de la cadena de suministro
- **Almacenamiento local cifrado**: Campos sensibles de la base de datos cifrados con `AES-256-GCM` y claves derivadas con `Argon2id`; Android admite Android KeyStore sin guardar `db.key` en disco.
- **Actualizador OTA poscuántico descentralizado**: Manifiestos firmados (`Kind 30099`) y fragmentos binarios de 32 KB (`Kind 30100`) distribuidos en relés Nostr, verificados con firmas híbridas `Ed25519 + ML-DSA-65` (FIPS 204), doble hash `SHA-256` + `SHA3-512` y control estricto anti-downgrade (`version_code`).

---

## Inicio rápido e instalación

VOQ se ejecuta de forma nativa en **macOS (Apple Silicon)**, **Linux (amd64 / arm64)**, **Windows (x64)**, **Android** y **Terminal (TUI)** sin permisos de administrador ni `sudo`.

### Primer inicio: selección del modo de privacidad
Al abrir VOQ por primera vez, elegirás el modo de operación (se guarda y puede cambiarse después en ajustes):
- **Modo `Secret` (recomendado para anonimato)**: Enruta todo el tráfico por Tor SOCKS5 local (`127.0.0.1:9050`, Tor Browser `9150`, Orbot `9050` o Whonix `10.152.152.10`). Si Tor no está activo, VOQ bloquea envíos y llamadas e indica cómo iniciar Tor u Orbot.
- **Modo `Normal`**: Conecta directamente por tu red habitual o VPN sin requerir Tor local.

<details>
<summary><strong>Compilar desde el código fuente e instaladores (macOS, Linux, Windows, Android)</strong></summary>

Requiere **Go 1.26+** (criptografía en Go puro, sin CGO para HQC-128 ni ML-KEM-768).

- **macOS**:
  ```bash
  ./build.sh
  ```
  Compila `voq`, `voq_darwin_arm64` y el instalador `voq-installer-macos-arm64.sh` (instala en `~/Applications/VOQ.app` y `~/.local/bin/voq` sin `sudo`).

- **Linux**:
  ```bash
  ./build_linux.sh
  ```
  Compila `voq_linux_amd64`, `voq_linux_arm64` y los instaladores `voq-installer-linux-<arch>.sh` (instala en `~/.local/bin/voq` y `~/.local/share/applications/voq.desktop` sin `sudo`).

- **Windows**:
  ```bash
  ./build_windows.sh
  ```
  Compila `voq.exe` (`voq_windows_amd64.exe`) y el instalador Inno Setup `VOQ-Setup-x64.exe` (instala en `%LOCALAPPDATA%\Programs\VOQ\voq.exe` sin UAC).

- **Android**:
  ```bash
  ./build.sh mobile
  ./install_android.sh
  ```

</details>

<details>
<summary><strong>Directorios de datos locales y variables de entorno</strong></summary>

- **Linux / macOS**: `~/.voq` (`~/.voq-test` para compilaciones `--test`), permisos de directorio `0700`, `db.key` con `0600`.
- **Windows**: `%LOCALAPPDATA%\VOQ` (`%LOCALAPPDATA%\VOQ-Test` para `--test`), caché de WebView2 aislada en `%LOCALAPPDATA%\VOQ\webview2`.
- **Android**: Directorio privado de la app + Android KeyStore.
- **Ruta personalizada**: Variable de entorno `NOSTR_BBS_DATA_DIR` (o `NOSTR_GOLDED_HOME` en Windows).
- Reinstalar o desinstalar conserva los datos existentes por defecto salvo confirmación explícita de borrado.

</details>

---

## Documentación de usuario

| # | Guía |
| :-: | :--- |
| 1 | [Bienvenido a VOQ: qué, dónde y cómo](docs/echo/es/01_welcome.md) |
| 2 | [Seguridad de VOQ: dónde, qué y cómo ciframos](docs/echo/es/02_security.md) |
| 3 | [Modo paranoico y OPSEC: qué activar y qué hacer](docs/echo/es/03_paranoid_opsec.md) |
| 4 | [FAQ: preguntas frecuentes sobre VOQ](docs/echo/es/04_faq.md) |
| 5 | [Por qué VOQ supera a otros mensajeros](docs/echo/es/05_why_voq.md) |
| 6 | [Grupos secretos y redes aisladas (Network Key)](docs/echo/es/06_secret_networks.md) |
| 7 | [Llamadas de voz, modulador y transferencia cifrada de archivos](docs/echo/es/07_voice_and_files.md) |
| 8 | [Cómo conocerse con seguridad y reglas del eco MEET](docs/echo/es/08_meet_etiquette.md) |

> **¿Quieres ayudar a difundir VOQ?** Publicaciones listas, mensajes para chats y nota de prensa: [Kit de prensa y difusión](docs/press/PRESS_RELEASE_es.md).

---

## Criptografía y modelo de amenazas

<details>
<summary><strong>Primitivas criptográficas y protecciones de protocolo</strong></summary>

| Componente | Primitivas y construcción |
| :--- | :--- |
| **Intercambio de claves híbrido (v2)** | `secp256k1` ECDH + `ML-KEM-768` (FIPS 203) + `HQC-128` (v5) combinados con `HKDF-SHA256` separado por dominio |
| **Ratchet 1:1** | Double Ratchet con encapsulación `ML-KEM-768` + `HQC-128` en cada paso DH, `HMAC-SHA256` y borrado de memoria (`MemZero`) |
| **AEAD de mensajes** | `AES-256-GCM` con nonces aleatorios de 12 bytes y separación de dominios (`NIP-04` AES-CBC eliminado por completo) |
| **Sobre de metadatos** | `NIP-59` Gift Wrap (`Kind 14` -> `Kind 13` -> `Kind 1059`/`20004`) con claves efímeras y jitter temporal aleatorio |
| **Defensa contra análisis de tráfico** | Bucket Padding (`512 B` a `32 KB`, pasos de `2 KB` sobre `16 KB`) + Cover Traffic con expiración NIP-40 + límite de trial-decryption |
| **Grupos secretos** | `MasterSecret` de 256 bits -> temas cegados `HMAC-SHA256` (`sg_*`) + `AES-256-GCM` + `RekeyGroupOnMemberLeave` |
| **Voz y archivos** | `AES-256-GCM` sobre tramas Opus/Codec2 y claves efímeras de 256 bits + `SHA-256` + protección contra Path Traversal |
| **Datos en reposo** | Cifrado por campo `AES-256-GCM` (`enc:v1:`) con `Argon2id` (`64 MB` RAM, `4` hilos, sal `16 B`) y Android KeyStore |
| **OTA de cadena de suministro** | Firmas híbridas `Ed25519 + ML-DSA-65` (FIPS 204) + doble hash `SHA-256` / `SHA3-512` + anti-downgrade |

</details>

### Modelo de amenazas

**Diseñado para resistir:**
- **Ataques «capturar ahora, descifrar después» (HNDL)** por adversarios cuánticos (mitigado con el triple híbrido `secp256k1 + ML-KEM-768 + HQC-128`).
- **Vigilancia de relés e ISP** sobre contenido, remitentes y tamaño de mensajes (`NIP-59`, Bucket Padding, Cover Traffic y modo `Secret` por Tor).
- **Cierres centralizados y requerimientos de metadatos** (sin servidor central, sin teléfono y sin servidores push).
- **Identificación biométrica automática de voz** sobre audio interceptado (E2E + distorsionador DSP en origen).
- **Actualizaciones manipuladas** (manifiestos OTA firmados con PQC y protección anti-downgrade).

**Fuera de alcance / límites conocidos:**
- **Dispositivo o SO comprometido**: si un atacante controla tu equipo, teclado o pantalla, el cifrado de red no protege sesiones activas.
- **Adversario pasivo global**: un actor que observe simultáneamente nodos de entrada y salida de Tor puede realizar correlación temporal.
- **Conexión directa en modo `Normal`**: Las conexiones con los relés están cifradas y protegidas por Cover Traffic en relés distribuidos, pero como en cualquier conexión a internet sin Tor ni VPN, la dirección IP sigue siendo visible a nivel de red (aunque solo para relés elegidos al azar y desconocidos de antemano para cualquier observador). Cuando necesites ocultar tu IP, cambia al modo `Secret` (Tor).
- **Disco de escritorio sin cifrar**: sin contraseña maestra en escritorio, `db.key` se guarda localmente (`0600`) y el esquema/marcas de tiempo de SQLite permanecen sin cifrar en disco. Usa cifrado de disco completo y contraseña maestra.

---

## Licencia

Copyright (c) 2026 VOQ Contributors.

VOQ es software libre bajo licencia **GNU General Public License v3.0 (GPL-3.0)**. Consulta el texto completo en [LICENSE](LICENSE).
