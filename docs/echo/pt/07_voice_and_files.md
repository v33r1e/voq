---
id: 07_voice_and_files
lang: pt
areas:
  - PT.VOQ.GENERAL
  - PT.VOQ.ANNOUNCE
subject: "Chamadas de voz, modulador e transferência segura de arquivos"
pin: true
---
O VOQ permite fazer chamadas de voz e enviar arquivos sem servidores centrais e sem vazamento de endereço IP.

### Chamadas de voz (VoIP)
- **Dois codecs:** **Opus HD** para áudio cristalino em boas redes e **Codec2 (1,2 kbps)** para redes muito fracas, 2G/EDGE e chamadas estáveis via Tor.
- **Criptografia ponta a ponta:** todos os quadros de voz são cifrados com `AES-256-GCM`.
- **Proteção de IP:** no **Modo Secreto (Somente Tor)**, o P2P UDP direto é desativado à força — a chamada passa por relays/Tor e o contato não vê seu IP.
- **Modulador DSP de voz:** ative a distorção de voz durante a chamada (**Cyber-Pitch / Robô / Rádio**) para se proteger contra biometria e reconhecimento de voz.

### Transferência de arquivos (P2P / Deadrop)
- Cada arquivo é cifrado com chave efêmera de 256 bits (`AES-256-GCM`), verificação `SHA-256` e proteção contra Path Traversal.
- Funciona tanto diretamente quanto por stream via relay / Tor (sem expor seu IP).
- **Sanitização de anexos (Content Security):**
  - fotos recebidas passam por **Image CDR** (neutralizando exploits ocultos);
  - arquivos enviados têm **metadados EXIF e GPS** removidos automaticamente;
  - vídeos passam por remux seguro, PDF e Office são sanitizados e executáveis são bloqueados no modo estrito.

**Recomendação:** para arquivos confidenciais, use a predefinição **Paranoico** e confira a impressão digital da chave do contato antes de enviar.

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
