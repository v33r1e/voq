---
id: 03_paranoid_opsec
lang: pt
areas:
  - PT.VOQ.ANNOUNCE
subject: "Modo Paranoico e OPSEC: o que ativar e o que fazer"
pin: true
---
Se o seu modelo de ameaças está acima do comum, ative a proteção máxima no VOQ e siga a higiene digital básica. Criptografia sozinha não salva de falhas de OPSEC.

### O que ativar nas Configurações do VOQ
1. **Modo Secreto (Somente Tor):** todo o tráfego, chamadas e assinaturas passam estritamente por Tor SOCKS5 (`127.0.0.1:9050 / 9150`). Clearnet e P2P UDP direto são bloqueados; se o Tor cair, entra o Kill-Switch Fail-Closed.
2. **Predefinição de conteúdo «Paranoico»:**
   - download automático de arquivos e mídia desativado para todos;
   - fotos recebidas passam por **Image CDR** (reconstrução de pixels contra exploits);
   - arquivos enviados têm EXIF e metadados removidos;
   - vídeos passam por remux; PDFs não verificados e executáveis são bloqueados.
3. **Cover Traffic:** ative o tráfego de cobertura (no Wi-Fi/desktop) para mascarar o momento e o ritmo das conversas.
4. **Senha mestra no banco local:** essencial no Desktop e Android; sem ela no PC, o arquivo `db.key` fica salvo no disco.
5. **Modulador de voz:** ative a distorção durante chamadas (Cyber-Pitch / Robô / Rádio) contra biometria vocal e perícia.

### Como operar com segurança
- **Separe papéis:** mantenha perfis distintos para ecos públicos e uso privado.
- **Crie sua própria rede:** para equipes fechadas, crie uma rede isolada com seu próprio `Network Key`, invisível à `VOQ.BBS`.
- **Mensagens efêmeras:** para informações críticas use `/live` — vivem apenas na RAM e somem após a leitura.
- **Reduza rastros:** limpe o histórico com frequência e evite guardar arquivos originais de terceiros.

### O que NÃO fazer
- Nunca passe um perfil sensível para Clearnet «só por um minuto» — relays e provedores ligam seu IP ao `npub`.
- Não reutilize apelidos, fotos, avatares ou trejeitos de escrita da vida real.
- Não abra anexos de desconhecidos fora de uma sandbox, mesmo que peçam para «só olhar um PDF».
- Nunca guarde seu `nsec` na nuvem, notas do celular ou em «Mensagens Salvas» de outros mensageiros.

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
