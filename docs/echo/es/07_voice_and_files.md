---
id: 07_voice_and_files
lang: es
areas:
  - ES.VOQ.GENERAL
  - ES.VOQ.ANNOUNCE
subject: "Llamadas de voz, modulador y transferencia cifrada de archivos"
pin: true
---
VOQ te permite hacer llamadas de voz y enviar archivos sin servidores centrales y sin filtrar tu dirección IP.

### Llamadas de voz (VoIP)
- **Dos códecs:** **Opus HD** para audio nítido en buenas redes y **Codec2 (1,2 kbps)** para conexiones muy débiles, 2G/EDGE y llamadas estables por Tor.
- **Cifrado de extremo a extremo:** cada trama de voz se cifra con `AES-256-GCM`.
- **Protección de IP:** en **Modo Secreto (Solo Tor)** el P2P UDP directo queda desactivado por la fuerza — la llamada pasa por relays/Tor y tu contacto no ve tu IP.
- **Modulador DSP de voz:** activa la distorsión de voz durante la llamada (**Ciber-tono / Robot / Radio**) para protegerte de biometría y reconocimiento vocal.

### Transferencia de archivos (P2P / Deadrop)
- Cada archivo se cifra con una clave efímera de 256 bits (`AES-256-GCM`), verificación `SHA-256` y protección contra Path Traversal.
- Funciona tanto de forma directa como mediante flujo por relay / Tor (sin exponer tu IP).
- **Saneamiento de adjuntos (Content Security):**
  - las fotos entrantes se reconstruyen con **Image CDR** (neutralizando exploits ocultos);
  - los archivos salientes se limpian automáticamente de **metadatos EXIF y GPS**;
  - los vídeos pasan por remux seguro, PDF y Office se sanean y los ejecutables se bloquean en modo estricto.

**Recomendación:** para archivos confidenciales usa el preajuste **Paranoico** y verifica la huella de clave de tu contacto antes de enviar.

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
