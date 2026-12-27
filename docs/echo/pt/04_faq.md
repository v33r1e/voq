---
id: 04_faq
lang: pt
areas:
  - PT.VOQ.GENERAL
subject: "FAQ: perguntas frequentes sobre o VOQ"
pin: true
---
### O que acontece se eu perder meu `nsec`?
Não é possível recuperá-lo. O VOQ não tem servidor central, suporte com acesso a contas nem redefinição de senha. Faça backup offline do `nsec` logo após criar o perfil.

### Os relays conseguem ver minhas mensagens e contatos?
- **Mensagens diretas (NETMAIL):** os relays veem apenas um envelope cifrado NIP-59 sem remetente nem horário exato. O conteúdo é protegido por triplo-híbrido `ML-KEM-768 + HQC-128 + secp256k1` e Double Ratchet.
- **Grupos secretos e redes:** cifrados com a chave do grupo/rede (`AES-256-GCM`).
- **Importante:** sem Tor, o relay vê seu endereço IP e a tag externa `#p` do destinatário. Para anonimato de rede total, ative o **Modo Secreto (Somente Tor)**.

### Por que não há cadastro por telefone nem Push do Google/Apple?
O número de telefone liga você diretamente à sua identidade, e FCM/APNs vazam metadados de notificações para corporações. O VOQ conecta-se direto aos relays, sem intermediários.

### Por que imagens e arquivos não baixam automaticamente?
É proteção contra exploits e vazamentos (especialmente na predefinição **Paranoico**). Mídias e documentos só baixam ao clicar e passam por sanitização (CDR / remoção de EXIF / remux de vídeo).

### Como ligar em internet fraca ou via Tor?
O VOQ alterna do codec HD Opus para o vocoder **Codec2 (1,2 kbps)** — a voz inteligível passa até pelo Tor, 2G/EDGE e redes congestionadas.

### Posso usar várias contas ao mesmo tempo?
Sim. O VOQ suporta múltiplos perfis com bancos de dados isolados e configurações de segurança independentes para cada perfil.

### Como chegam as atualizações sem App Store ou Google Play?
Pelo atualizador OTA descentralizado sobre Nostr. Cada versão é verificada por hash duplo (`SHA-256 + SHA3-512`) e assinatura pós-quântica híbrida (`Ed25519 + ML-DSA-65`).

### Precisa de criptomoedas, tokens ou taxas para enviar mensagens?
Não. Zero taxas, zero tokens, zero blockchain.

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
