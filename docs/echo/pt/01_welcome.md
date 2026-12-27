---
id: 01_welcome
lang: pt
areas:
  - PT.VOQ.GENERAL
  - PT.VOQ.ANNOUNCE
subject: "Bem-vindo ao VOQ: o quê, onde e como"
pin: true
---
**VOQ (Voice Over Quantum)** é um mensageiro descentralizado, cliente de conferências BBS e voz segura sobre o protocolo aberto Nostr. Ele combina **criptografia pós-quântica tripla-híbrida (`ML-KEM-768` + `HQC-128` + `secp256k1`)**, **Double Ratchet** com rotação de pré-chaves (nível Signal/OMEMO) e **proteção do grafo social** (NIP-59, tópicos cegos, Tor, tráfego de cobertura). Sem servidores centrais, números de telefone, taxas ou Push do Google/Apple.

### Recomendações básicas
- **Crie sua própria Rede Secreta desde já** para uso pessoal ou de equipe — ou entre em uma existente por **QR code** (convite). Os ecos públicos do `VOQ.BBS` são para conversa aberta; assuntos privados ficam melhor em uma rede isolada.
- **Adicione contatos** via QR code do perfil (`voq:`) ou `npub` verificado e confirme a chave por um segundo canal para contatos importantes.
- **Não use apelidos da vida real** se quiser manter o anonimato.

### 3 passos após a instalação
1. **Faça backup do seu `nsec` (chave privada)** — obrigatório, em local offline seguro (papel ou gerenciador de senhas). Se perder a chave, não há como recuperar: não existem servidores com «redefinir senha».
2. **Defina uma senha mestra para o banco local** *(opcional)* — em Configurações, para manter as mensagens protegidas no disco em caso de acesso físico ao aparelho.
3. **Verifique relays e Tor** *(opcional)* — na barra superior. Para anonimato máximo, mude o perfil para **Modo Secreto (Somente Tor)**.

### Mapa de ecos do VOQ.BBS
- **NETMAIL** — mensagens privadas criptografadas (E2E, PQC, Double Ratchet).
- **PT.VOQ.GENERAL** — conversas e discussões principais em português.
- **PT.VOQ.MEET** — apresentações e troca de contatos.
- **PT.VOQ.ANNOUNCE** — anúncios importantes, lançamentos e guias.
- **EN.VOQ.BUSINESS** — negócios e projetos (EN).
- **VOQ.SECRETS** — grupos secretos e redes isoladas.
- **VOQ.DEADROP** — troca criptografada de arquivos.
- **VOQ.OPSEC** — privacidade, Tor e modo paranoico.
- **VOQ.VOX** — chamadas de voz e modulador (scrambler).
- **VOQ.NEWS** — notícias e resumos.
- **VOQ.SUPPORT** — ajuda com instalação, relays e bugs.

Bem-vindo ao ar. Se você está lendo isto — a resistência é você.

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
