---
id: 05_why_voq
lang: pt
areas:
  - PT.VOQ.ANNOUNCE
  - PT.VOQ.GENERAL
subject: "Por que o VOQ é melhor que outros mensageiros"
pin: true
---
A maioria dos mensageiros obriga a escolher: conveniência com vigilância/censura, ou anonimato sem voz, grupos e proteção pós-quântica. O VOQ reúne tudo em um único cliente.

### Contra mensageiros populares (Telegram, WhatsApp)
- **Telegram:** chats e grupos comuns **não têm criptografia E2E por padrão** — mensagens e grafo de contatos ficam em servidores centrais e exige número de telefone. O VOQ não tem servidores nem KYC, e DMs e grupos secretos têm E2E por padrão.
- **WhatsApp:** código fechado, servidores da Meta, telefone obrigatório, coleta intensa de metadados (quem, com quem, quando, de onde) e backups na nuvem. O VOQ elimina corporações e oculta metadados com NIP-59 e Tor.

### Contra mensageiros de privacidade
- **Signal:** ótimo protocolo, mas servidores centralizados (bloqueáveis), telefone obrigatório no cadastro, dependência de Push do Google/Apple e sem Tor Kill-Switch ou Cover Traffic integrados.
- **Session:** oferece roteamento Onion, mas abandonou o Double Ratchet (sem Forward Secrecy) e não tem criptografia pós-quântica. O VOQ combina **Double Ratchet** (nível Signal/OMEMO), **ML-KEM-768 + HQC-128** e **Cover Traffic**.
- **SimpleX Chat:** forte por não usar identificadores, mas sem PQC, sem Cover Traffic integrado e dependente dos servidores de fila escolhidos. No VOQ, os relays são intercambiáveis e redundantes.
- **Matrix (Element):** homeservers federados veem o grafo de salas e participantes; sem PQC nem arquitetura Tor-first.

### O que o VOQ oferece ao mesmo tempo
- **Sem telefone, e-mail ou servidor central** — apenas uma chave `nsec`.
- **Proteção pós-quântica tripla:** `ML-KEM-768` + `HQC-128` + `secp256k1` nas mensagens e `ML-DSA-65` nas atualizações.
- **Double Ratchet + proteção do grafo social:** NIP-59, tópicos cegos, Tor Fail-Closed Kill-Switch, Padding e Cover Traffic.
- **Voz a 1,2 kbps (Codec2) + modulador DSP** para chamadas mesmo via Tor.
- **Redes privadas isoladas (`Network Key`)** e conferências BBS em um só app (Desktop, Android, TUI).

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
