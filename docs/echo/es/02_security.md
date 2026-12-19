---
id: 02_security
lang: es
areas:
  - ES.VOQ.ANNOUNCE
subject: "Seguridad de VOQ: dónde, qué y cómo ciframos"
pin: true
---
VOQ no tiene ningún servidor central que almacene tus mensajes o contactos. La protección actúa en varias capas independientes: desde la criptografía hasta la red y el almacenamiento local.

### 1. Mensajes directos (NETMAIL / DM)
- **Cifrado poscuántico triple-híbrido:** `ML-KEM-768` (FIPS 203, retículos) + `HQC-128` (NIST Round 4, códigos) + `secp256k1 ECDH` + `AES-256-GCM`. Para descifrar tus chats —incluso en la era cuántica— habría que romper **los tres** algoritmos independientes.
- **Double Ratchet + Signed Pre-Keys (nivel Signal/OMEMO):** intercambio asíncrono y renovación de claves en cada mensaje (Forward Secrecy y Post-Compromise Security).
- **Protección del grafo social (NIP-59 Gift Wrap):** sobres desechables con variación aleatoria de hora que ocultan remitente, vínculos y ritmo de mensajes frente a los relays.

### 2. Grupos secretos y redes
- **Grupos secretos:** intercambio poscuántico de claves, `AES-256-GCM`, temas ciegos por época (protección del grafo de miembros), firma interna del sobre, **Ratchet** periódico y **Rekey** automático al salir o expulsar a un miembro.
- **Redes aisladas (`Network Key`):** incluso `VOQ.BBS` cifra el tráfico con su clave de red; una red propia con clave hex de 64 caracteres es totalmente invisible para el Nostr público.

### 3. Voz y archivos
- **VoIP y modulador de voz:** `AES-256-GCM` sobre Opus HD o Codec2 (1,2 kbps). Con Tor activo, el P2P directo se bloquea para que tu IP nunca se filtre. El **modulador DSP de voz** integrado (Ciber-tono / Robot / Radio) protege contra biometría vocal y análisis fonoscópico.
- **Archivos y medios:** cifrado E2E `AES-256-GCM` con clave efímera y `SHA-256`, fotos autodestructivas con bloqueo de capturas y borrado al perder el foco, más saneamiento de adjuntos (Image CDR, limpieza de EXIF/PDF/Office, remux de vídeo).

### 4. Red, disco y actualizaciones
- **Red:** **Tor Fail-Closed Kill-Switch** (bloquea Clearnet si cae Tor), **Bucket Padding**, **Cover Traffic** y protección contra DoS por descifrado de prueba.
- **BD local:** cifrado completo de SQLite (**ChaCha20 / SQLite3MultipleCiphers**) con `Argon2id`; en Android, vinculado a Android KeyStore.
- **Actualizaciones (OTA):** doble hash (`SHA-256 + SHA3-512`), firma poscuántica (`Ed25519 + ML-DSA-65`) y protección contra downgrade.

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
