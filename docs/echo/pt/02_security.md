---
id: 02_security
lang: pt
areas:
  - PT.VOQ.ANNOUNCE
subject: "Segurança do VOQ: onde, o quê e como criptografamos"
pin: true
---
O VOQ não tem servidor central armazenando suas mensagens ou contatos. A proteção atua em várias camadas independentes — da criptografia ao transporte de rede e ao disco local.

### 1. Mensagens diretas (NETMAIL / DM)
- **Criptografia pós-quântica tripla-híbrida:** `ML-KEM-768` (FIPS 203, reticulados) + `HQC-128` (NIST Round 4, códigos) + `secp256k1 ECDH` + `AES-256-GCM`. Para decifrar suas conversas — mesmo na era quântica — seria preciso quebrar **todos os três** algoritmos independentes.
- **Double Ratchet + Signed Pre-Keys (nível Signal/OMEMO):** acordo de chaves assíncrono com rotação a cada mensagem (Forward Secrecy e Post-Compromise Security).
- **Proteção do grafo social (NIP-59 Gift Wrap):** envelopes descartáveis com variação aleatória de horário ocultam remetente, vínculos e ritmo de mensagens dos relays.

### 2. Grupos secretos e redes
- **Grupos secretos:** troca de chaves pós-quântica, `AES-256-GCM`, tópicos cegos por época (proteção do grafo de membros), assinatura interna do envelope, **Ratchet** periódico e **Rekey** automático ao sair ou remover um membro.
- **Redes isoladas (`Network Key`):** até a `VOQ.BBS` padrão criptografa o tráfego com chave de rede; uma rede própria com chave hex de 64 caracteres fica totalmente invisível ao Nostr público.

### 3. Voz e arquivos
- **VoIP e modulador de voz:** `AES-256-GCM` sobre Opus HD ou Codec2 (1,2 kbps). Com o Tor ativo, o P2P direto é bloqueado para que seu IP nunca vaze ao contato. O **modulador DSP de voz** integrado (Cyber-Pitch / Robô / Rádio) protege contra biometria vocal e perícia.
- **Arquivos e mídia:** `AES-256-GCM` ponta a ponta com chave efêmera e `SHA-256`, fotos autodestrutivas com bloqueio de captura de tela e queima ao perder o foco, além de sanitização de anexos (Image CDR, remoção de EXIF/PDF/Office, remux de vídeo).

### 4. Rede, disco e atualizações
- **Rede:** **Tor Fail-Closed Kill-Switch** (bloqueia Clearnet se o Tor cair), **Bucket Padding**, **Cover Traffic** e proteção contra DoS de decifragem.
- **Banco local:** criptografia completa do SQLite (**ChaCha20 / SQLite3MultipleCiphers**) com `Argon2id`; no Android, integrado ao Android KeyStore.
- **Atualizações (OTA):** hash duplo (`SHA-256 + SHA3-512`), assinatura pós-quântica (`Ed25519 + ML-DSA-65`) e proteção contra downgrade.

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
