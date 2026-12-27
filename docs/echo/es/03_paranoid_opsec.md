---
id: 03_paranoid_opsec
lang: es
areas:
  - ES.VOQ.ANNOUNCE
subject: "Modo paranoico y OPSEC: qué activar y qué hacer"
pin: true
---
Si tu modelo de amenazas es más exigente de lo habitual, activa la máxima protección en VOQ y mantén una higiene digital estricta. La criptografía no te salvará si fallas en OPSEC.

### Qué activar en Ajustes de VOQ
1. **Modo Secreto (Solo Tor):** todo el tráfico, llamadas y suscripciones pasan estrictamente por Tor SOCKS5 (`127.0.0.1:9050 / 9150`). Clearnet y P2P UDP directo quedan bloqueados; si cae Tor, salta el Kill-Switch Fail-Closed.
2. **Preajuste de contenido «Paranoico»:**
   - descarga automática de archivos y medios desactivada para todos;
   - las fotos entrantes pasan por **Image CDR** (reconstrucción de píxeles contra exploits);
   - los archivos salientes se limpian de EXIF y metadatos;
   - el vídeo se remuxea; los PDF no verificados y ejecutables se bloquean.
3. **Cover Traffic:** activa el tráfico señuelo (en Wi-Fi/escritorio) para ocultar el hecho y el ritmo de tu actividad.
4. **Contraseña maestra para la BD local:** imprescindible en escritorio y Android; sin ella en PC, el archivo `db.key` permanece en disco.
5. **Modulador de voz:** activa la distorsión de voz en llamadas (Ciber-tono / Robot / Radio) contra biometría vocal y fonoscopia.

### Cómo trabajar de forma segura
- **Separa roles:** mantén perfiles distintos para los ecos públicos y el trabajo privado.
- **Crea tu propia red:** para un equipo cerrado, usa una red independiente con su propio `Network Key`, completamente aislada de `VOQ.BBS`.
- **Mensajes efímeros:** para datos muy sensibles usa `/live` — solo viven en memoria RAM y desaparecen al leerse.
- **Borra rastros:** limpia el historial con regularidad y no guardes archivos originales de terceros.

### Qué NO hacer
- No cambies el perfil a Clearnet «solo un minuto» — los relays y tu ISP vincularán tu IP con tu `npub`.
- No reutilices apodos, fotos, avatares ni expresiones de tu vida real.
- No abras adjuntos de desconocidos fuera de un entorno aislado, ni siquiera «un simple PDF».
- No guardes tu `nsec` en la nube, notas del teléfono ni en «Mensajes guardados» de otros mensajeros.

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
