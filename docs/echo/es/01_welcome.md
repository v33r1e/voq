---
id: 01_welcome
lang: es
areas:
  - ES.VOQ.GENERAL
  - ES.VOQ.ANNOUNCE
subject: "Bienvenido a VOQ: qué, dónde y cómo"
pin: true
---
**VOQ (Voice Over Quantum)** es un mensajero descentralizado, sistema de conferencias BBS y voz cifrada sobre el protocolo abierto Nostr. Combina **cifrado poscuántico triple-híbrido (`ML-KEM-768` + `HQC-128` + `secp256k1`)**, **Double Ratchet** con rotación de pre-claves (nivel Signal/OMEMO) y **protección del grafo social** (NIP-59, temas ciegos, Tor, tráfico señuelo). Sin servidores centrales, números de teléfono, comisiones ni notificaciones Push de Google/Apple.

### Recomendaciones básicas
- **Crea tu propia Red Secreta de inmediato** para tus asuntos personales o de equipo — o únete a una existente mediante **código QR** (invitación). Los ecos públicos de `VOQ.BBS` son para conversación abierta; lo privado debe ir en una red aislada.
- **Añade contactos** mediante código QR (`voq:`) o `npub` verificado, y confirma la clave por un segundo canal para contactos importantes.
- **No uses apodos de tu vida real** si deseas mantener el anonimato.

### 3 pasos tras la instalación
1. **Guarda tu `nsec` (clave privada)** — obligatorio, en un lugar seguro sin conexión (papel o gestor de contraseñas). No existe recuperación: no hay servidores con «restablecer contraseña».
2. **Establece una contraseña maestra para la BD local** *(opcional)* — en Ajustes, para proteger los mensajes en disco ante acceso físico al dispositivo.
3. **Revisa los relays y Tor** *(opcional)* — en la barra superior. Para máxima anonimidad, activa el **Modo Secreto (Solo Tor)**.

### Mapa de ecos de VOQ.BBS
- **NETMAIL** — mensajes privados cifrados (E2E, PQC, Double Ratchet).
- **ES.VOQ.GENERAL** — charlas y debates principales en español.
- **ES.VOQ.MEET** — presentaciones e intercambio de contactos.
- **ES.VOQ.ANNOUNCE** — anuncios importantes, lanzamientos y guías.
- **EN.VOQ.BUSINESS** — negocios y proyectos (EN).
- **VOQ.SECRETS** — grupos secretos y redes aisladas.
- **VOQ.DEADROP** — intercambio cifrado de archivos.
- **VOQ.OPSEC** — privacidad, Tor y modo paranoico.
- **VOQ.VOX** — llamadas de voz y modulador (scrambler).
- **VOQ.NEWS** — noticias y resúmenes.
- **VOQ.SUPPORT** — ayuda con instalación, relays y errores.

Bienvenido al aire. Si estás leyendo esto — la resistencia eres tú.

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
