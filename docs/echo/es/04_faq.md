---
id: 04_faq
lang: es
areas:
  - ES.VOQ.GENERAL
subject: "FAQ: preguntas frecuentes sobre VOQ"
pin: true
---
### ¿Qué pasa si pierdo mi `nsec`?
No se puede recuperar. VOQ no tiene servidor central, soporte con acceso a cuentas ni restablecimiento de contraseña. Guarda tu `nsec` sin conexión justo al crear el perfil.

### ¿Los relays ven mis mensajes y contactos?
- **Mensajes directos (NETMAIL):** los relays solo ven un sobre cifrado NIP-59 sin remitente ni hora exacta. El contenido está protegido con triple-híbrido `ML-KEM-768 + HQC-128 + secp256k1` y Double Ratchet.
- **Grupos secretos y redes:** cifrados con la clave del grupo/red (`AES-256-GCM`).
- **Importante:** sin Tor, el relay ve tu IP y la etiqueta externa `#p` del destinatario. Para anonimato de red completo, activa el **Modo Secreto (Solo Tor)**.

### ¿Por qué no hay registro por teléfono ni Push de Google/Apple?
El número telefónico te vincula directamente a tu identidad, y FCM/APNs filtran metadatos de notificaciones a corporaciones. VOQ se conecta directo a los relays, sin intermediarios.

### ¿Por qué las imágenes y archivos no se descargan automáticamente?
Es protección contra exploits y fugas (especialmente en el preajuste **Paranoico**). Los medios y documentos solo se descargan bajo tu clic y pasan por saneamiento (CDR / limpieza EXIF / remux de vídeo).

### ¿Cómo llamar con mala conexión o mediante Tor?
VOQ cambia del códec HD Opus al vocoder **Codec2 (1,2 kbps)**: la voz clara pasa incluso por Tor, 2G/EDGE y redes saturadas.

### ¿Puedo usar varias cuentas a la vez?
Sí. VOQ soporta múltiples perfiles con bases de datos aisladas y políticas de seguridad independientes para cada perfil.

### ¿Cómo llegan las actualizaciones sin App Store ni Google Play?
Mediante el actualizador OTA descentralizado sobre Nostr. Cada versión se verifica con doble hash (`SHA-256 + SHA3-512`) y firma poscuántica híbrida (`Ed25519 + ML-DSA-65`).

### ¿Se necesitan criptomonedas, tokens o pagos para enviar mensajes?
No. Cero comisiones, cero tokens, cero blockchain.

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
