<div align="center">
  <h1>VOQ — Kit de imprensa e divulgação</h1>
  <p><strong>Quer ajudar a divulgar o VOQ? Copie, adapte e compartilhe qualquer uma das mensagens prontas abaixo.</strong></p>
  <p>
    <a href="PRESS_RELEASE.md">English</a> ·
    <a href="PRESS_RELEASE_ru.md">Русский</a> ·
    <a href="PRESS_RELEASE_zh.md">中文</a> ·
    <a href="PRESS_RELEASE_fa.md">فارسی</a> ·
    <a href="PRESS_RELEASE_es.md">Español</a> ·
    <a href="PRESS_RELEASE_de.md">Deutsch</a> ·
    <strong>Português</strong>
  </p>
  <p><a href="../../README_pt.md">← Voltar ao README</a> · <a href="https://v33r1e.github.io/voq/">Site e Downloads</a></p>
</div>

---

## 1. Resumo em uma linha (diretórios, perfis, listas Awesome)

```text
VOQ (Voice Over Quantum) — Mensageiro pós-quântico sem servidores (secp256k1 + ML-KEM-768 + HQC-128), voz Codec2 a 1,2 kbps com scrambler DSP e BBS estilo FidoNet sobre Nostr com modo Tor fail-closed. GPL-3.0.
https://v33r1e.github.io/voq/
```

---

## 2. Post curto (Nostr, Mastodon, X / Twitter)

```text
Conheça o VOQ — mensageiro sem servidores com criptografia pós-quântica, cliente de voz e BBS sobre Nostr.

• PQC híbrido triplo: secp256k1 + ML-KEM-768 + HQC-128
• Modo Tor fail-closed (sem vazamentos para clearnet)
• Voz Codec2 a 1,2 kbps + scrambler DSP em tempo real
• Sem servidores centrais, sem telefone, sem push do Google/Apple

macOS, Linux, Windows, Android e Terminal (TUI) · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## 3. Mensagem para encaminhar em chats (Telegram, Signal, amigos)

```text
Compartilhando um projeto open-source que vale conhecer: VOQ (Voice Over Quantum).

É um mensageiro descentralizado, app de voz e BBS sobre Nostr sem servidores centrais, sem número de telefone e sem gateways push do Google ou da Apple.

Destaques:
- Criptografia pós-quântica híbrida tripla (secp256k1 + ML-KEM-768 + HQC-128) + Double Ratchet
- Modo Tor fail-closed embutido (o modo Secret bloqueia todo o tráfego se o Tor cair)
- Chamadas de voz de até 1,2 kbps (Codec2) que funcionam via Tor + modulador de voz em tempo real
- Redes privadas isoladas com chave hexadecimal de 64 caracteres e conferências estilo FidoNet
- Roda em macOS, Linux, Windows, Android e Terminal (TUI)

Software livre (GPL-3.0):
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## 4. Post técnico (Reddit, Hacker News, fóruns)

**Título sugerido:**
```text
VOQ – Mensageiro pós-quântico sem servidores (ML-KEM-768 + HQC-128), voz Codec2 a 1,2 kbps sobre Tor e BBS no Nostr
```

**Texto:**
```text
VOQ (Voice Over Quantum) é um cliente nativo em Go (macOS, Linux, Windows, Android, TUI) que reúne mensagens, VoIP e BBS sobre relays Nostr sem servidores centrais, números de telefone ou FCM/APNs.

Detalhes técnicos:
- PQC Híbrido Triplo: secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128 (Go puro, sem CGO), com rotação a cada passo DH no Double Ratchet e retrocompatibilidade v1.
- Proteção de metadados e tráfego: NIP-59 Gift Wrap (Rumor -> Seal -> Wrap), Bucket Padding e Cover Traffic em segundo plano com expiração NIP-40.
- Modos de privacidade: modo Secret (Tor SOCKS5 fail-closed e transporte forçado via relay para evitar vazamento de IP WebRTC) e modo Normal (direto / VPN).
- Voz de baixo bitrate e vídeo: Opus HD / Codec2 (1200 bps) para Tor e redes 2G/EDGE, scrambler DSP no remetente e vídeo ASCII.
- Overlays privados e BBS: redes isoladas por chave network_key de 64 caracteres hexadecimais + conferências echo estilo FidoNet.
- Cadeia de suprimentos PQC: atualizações OTA via Nostr assinadas com Ed25519 + ML-DSA-65 (FIPS 204) e dupla verificação SHA-256 / SHA3-512.

Licença GNU GPL-3.0.
Site e Downloads: https://v33r1e.github.io/voq/
Repositório e modelo de ameaças: https://github.com/v33r1e/voq
```

---

## 5. Press release completo / anúncio de blog

**Título:** VOQ (Voice Over Quantum): mensageiro pós-quântico de código aberto, voz de baixo bitrate e BBS sobre Nostr

**Resumo:**
O VOQ é uma suíte de comunicação livre (GNU GPL-3.0) projetada para cenários onde servidores centrais, cadastro por telefone, gateways de notificação corporativos ou conexões de alta velocidade não podem ser assumidos. Desenvolvido em uma única base de código nativa em Go para macOS, Linux, Windows, Android e Terminal (TUI), o VOQ opera diretamente sobre relays Nostr públicos, privados ou `.onion`.

**Criptografia em camadas:**
Para resistir a ataques “coletar agora, decifrar depois” e a possíveis avanços criptoanalíticos contra uma única família matemática, o VOQ implementa troca de chaves híbrida tripla (`secp256k1 + ML-KEM-768 + HQC-128`) integrada ao Double Ratchet. As mensagens utilizam `NIP-59` Gift Wrap, Bucket Padding e Cover Traffic, enquanto atualizações OTA são validadas por assinaturas pós-quânticas `Ed25519 + ML-DSA-65` (FIPS 204).

**Voz resiliente e redes isoladas:**
Além de chats criptografados e grupos secretos, o VOQ traz um motor de voz adaptativo capaz de operar em `Codec2` a 1,2 kbps — viável inclusive em circuitos Tor — acompanhado de um scrambler DSP em tempo real. Equipes também podem criar redes overlay isoladas via `network_key` e conferências offline no estilo FidoNet.

**Disponibilidade:**
O VOQ está disponível sob a licença GNU GPL-3.0 em **https://v33r1e.github.io/voq/** e **https://github.com/v33r1e/voq**.

---

## 6. Ficha rápida (para jornalistas e diretórios)

| Campo | Valor |
| :--- | :--- |
| **Nome** | VOQ — Voice Over Quantum |
| **Categoria** | Mensageiro pós-quântico · VoIP criptografado · Nostr BBS |
| **Licença** | GNU General Public License v3.0 (GPL-3.0) |
| **Plataformas** | macOS (Apple Silicon), Linux (amd64/arm64), Windows (x64), Android, Terminal (TUI) |
| **Troca de chaves** | Híbrido triplo: `secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **Transporte** | Relays Nostr (Públicos / Privados / `.onion`) · Modo Tor Fail-Closed `Secret` |
| **Motor de voz** | Opus HD + Codec2 (1,2 kbps) + Scrambler DSP em tempo real |
| **Site** | `https://v33r1e.github.io/voq/` |
| **Repositório** | `https://github.com/v33r1e/voq` |
