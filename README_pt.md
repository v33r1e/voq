<div align="center">
  <img src="assets/icons/voq.png" alt="Logo do VOQ" width="80" height="80" />
  <h1>VOQ — Voice Over Quantum</h1>
  <p><strong>Mensageiro descentralizado com criptografia pós-quântica, cliente de voz de baixo bitrate e BBS sobre Nostr.</strong></p>
  <p>Sem servidores centrais. Sem números de telefone. Sem gateways push do Google ou da Apple.</p>
  <p><strong>Site e Downloads: <a href="https://v33r1e.github.io/voq/">v33r1e.github.io/voq</a></strong></p>
  <p>
    <a href="README.md">English</a> ·
    <a href="README_ru.md">Русский</a> ·
    <a href="README_zh.md">中文</a> ·
    <a href="README_fa.md">فارسی</a> ·
    <a href="README_es.md">Español</a> ·
    <a href="README_de.md">Deutsch</a> ·
    <strong>Português</strong>
  </p>
  <p>
    <a href="#o-que-diferencia-o-voq">Por que VOQ</a> ·
    <a href="#arquitetura">Arquitetura</a> ·
    <a href="#comparativo">Comparativo</a> ·
    <a href="#recursos-principais">Recursos</a> ·
    <a href="#início-rápido-e-instalação">Instalação</a> ·
    <a href="#documentação-do-usuário">Documentação</a> ·
    <a href="#criptografia-e-modelo-de-ameaças">Segurança</a> ·
    <a href="#licença">Licença</a>
  </p>
</div>

---

O VOQ combina troca de chaves pós-quântica híbrida tripla (`secp256k1 + ML-KEM-768 + HQC-128`), modo de transporte Tor fail-closed, voz Codec2 a 1,2 kbps com modulador DSP em tempo real e conferências de eco no estilo FidoNet em uma única base de código nativa em Go para macOS, Linux, Windows, Android e Terminal (TUI).

---

## O que diferencia o VOQ

- **Criptografia pós-quântica híbrida tripla** — O acordo de chaves combina três primitivas matematicamente independentes: `secp256k1` ECDH clássico, `ML-KEM-768` baseado em reticulados (FIPS 203) e `HQC-128` baseado em códigos. Quebrar a confidencialidade exige quebrar as três camadas simultaneamente, com derivação determinística a partir de uma única chave `nsec` e compatibilidade retroativa automática com clientes v1.
- **Modos explícitos de privacidade (`Secret` e `Normal`)** — O modo `Secret` força todo o tráfego pelo Tor SOCKS5 local (`9050`, `9150`, `9052` ou gateway Whonix) com kill-switch fail-closed: se o Tor cair, todas as mensagens de saída, chamadas, assinaturas e notificações são bloqueadas sem jamais recorrer à clearnet. O modo `Normal` permite conexão direta ou VPN quando o Tor não for necessário.
- **Voz a 1,2 kbps + Scrambler DSP em tempo real** — As chamadas alternam entre Opus HD e o vocoder `Codec2` (1200 bps), mantendo fala inteligível em circuitos Tor, redes 2G/EDGE ou links congestionados. Um scrambler DSP embutido (Robot, Deep, Radio) altera formantes vocais em tempo real antes da codificação para dificultar biometria de voz automatizada.
- **Proteção de metadados e contra análise de tráfego** — Mensagens diretas usam `NIP-59` Gift Wrap em três camadas (`Rumor -> Seal -> Wrap`) com chaves descartáveis e jitter aleatório de timestamp, combinado com preenchimento de tamanho fixo (**Bucket Padding**) e tráfego de cobertura em segundo plano (**Cover Traffic**).
- **Redes overlay isoladas e ecos BBS** — Além do Nostr público, qualquer equipe pode criar uma rede overlay privada usando uma chave hexadecimal de 64 caracteres (`network_key`), invisível a clientes públicos, junto com conferências em árvore estilo FidoNet para leitura offline.
- **Zero infraestrutura central** — Sem contas, sem números de telefone, sem tokens ou taxas de blockchain e sem gateways push Google FCM ou Apple APNs. Os clientes se conectam diretamente a relays Nostr públicos, próprios ou `.onion`.

---

## Arquitetura

```text
+-----------------------------------------------------------------------+
|  VOQ Client  (macOS / Linux / Windows GUI · Android · Terminal TUI)   |
|  Local SQLite (Argon2id + AES-256-GCM) · Android KeyStore             |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Cryptographic Pipeline                                               |
|  * Triple-Hybrid KEM: secp256k1 + ML-KEM-768 + HQC-128 (per-step DR)  |
|  * Authenticated Payload: AES-256-GCM + domain-separated HKDF-SHA256  |
|  * Metadata Layer: NIP-59 Gift Wrap + Bucket Padding + Cover Traffic  |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Transport Policy                                                     |
|  * Secret Mode : Tor SOCKS5 Fail-Closed (blocks all clearnet leaks)   |
|  * Normal Mode : Direct / VPN WebSocket & optional P2P                |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Decentralized Nostr Relays  (Public · Private · Tor Onion v3)        |
|  Relays store only encrypted envelopes — zero central server          |
+-----------------------------------------------------------------------+
```

---

## Comparativo

| Recurso | VOQ | Signal | Session | SimpleX Chat | Matrix (Element / FluffyChat) | Telegram |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **E2E por padrão (chats e grupos)** | Sim | Sim | Sim | Sim | Parcial (por sala) | Não (apenas Secret Chats 1:1) |
| **Criptografia pós-quântica (PQC)** | Híbrido triplo (`ML-KEM-768` + `HQC-128`) | `PQXDH` + `SPQR` | Não | Não | Não | Não |
| **Forward Secrecy e PCS (1:1)** | Double Ratchet | Double Ratchet | Não | Double Ratchet | Olm / Megolm (PCS limitado) | Apenas Secret Chats |
| **Sem telefone / Sem KYC** | Sim (chave `nsec`) | Não | Sim | Sim | Sim (conta em homeserver) | Não |
| **Sem servidores centrais** | Sim (relays Nostr) | Não | Nós Oxen | Servidores de fila | Homeservers federados | Não |
| **Modo Tor Fail-Closed** | Integrado (`Secret`) | Não | Onion integrado | Orbot/Tor externo | Não | Não |
| **Padding + Cover Traffic** | Ambos | Apenas Padding | Não | Blocos fixos | Não | Não |
| **Sem vazamentos FCM / APNs** | Sim | Não | Opcional | Sim | Depende do cliente | Não |
| **Voz 1,2 kbps + Scrambler** | Sim | Não | Não | Não | Não | Não |
| **Atualizações OTA com PQC** | `Ed25519` + `ML-DSA-65` | Loja / SO | Loja / SO | Loja / SO | Loja / SO | Loja / SO |

---

## Recursos principais

### Mensagens e grupos secretos
- **Mensagens diretas 1:1**: Double Ratchet com encapsulamento `secp256k1 + ML-KEM-768 + HQC-128` a cada passo DH, resiliência a pacotes fora de ordem nos relays e atualização ao vivo de sessões v1 para v2 sem reiniciar o chat.
- **Grupos secretos**: `MasterSecret` de 256 bits por grupo com tópicos cegos por época (`sg_*`) via `HMAC-SHA256`, criptografia `AES-256-GCM` e rotação automática de chaves quando um membro sai ou é removido.
- **Mensagens efêmeras e mídia única**: Comando `/live` para mensagens apenas em memória que somem após a leitura, além de mídia burn-after-unblur para visualização única.
- **Multiperfil**: Execute múltiplas identidades isoladas simultaneamente na mesma máquina, cada uma com armazenamento e políticas de segurança próprios.

### Voz e vídeo ASCII
- **Pilha de voz adaptativa**: Alternância entre Opus HD e `Codec2` (1200 bps) para conexões muito restritas e rotas Tor.
- **Sem vazamento de IP via WebRTC**: No modo `Secret` (Tor), voz e transferências de arquivos usam obrigatoriamente transporte cifrado via relay, desativando UDP/ICE/STUN direto.
- **Scrambler DSP**: Modulação vocal em tempo real (`Robot`, `Deep`, `Radio`) no remetente antes da codificação.
- **Vídeo ASCII**: Fluxo de vídeo em caracteres com consumo mínimo de banda para links limitados e uso em terminal.

### BBS e redes overlay privadas
- **Conferências echo estilo FidoNet**: Discussões em árvore, leitura offline e assinaturas de eco na GUI Desktop, Android e TUI.
- **Isolamento espacial (`network_key`)**: Crie redes overlay privadas com uma chave hexadecimal de 64 caracteres, invisíveis a clientes Nostr públicos.

### Armazenamento e segurança da cadeia de suprimentos
- **Armazenamento local criptografado**: Campos sensíveis do banco cifrados com `AES-256-GCM` e derivação `Argon2id`; no Android há suporte ao Android KeyStore sem gravar `db.key` em disco.
- **Atualizador OTA pós-quântico descentralizado**: Manifestos assinados (`Kind 30099`) e blocos binários de 32 KB (`Kind 30100`) distribuídos por relays Nostr, validados com assinaturas híbridas `Ed25519 + ML-DSA-65` (FIPS 204), hash duplo `SHA-256` + `SHA3-512` e proteção anti-downgrade (`version_code`).

---

## Início rápido e instalação

O VOQ roda nativamente em **macOS (Apple Silicon)**, **Linux (amd64 / arm64)**, **Windows (x64)**, **Android** e **Terminal (TUI)** sem privilégios de administrador ou `sudo`.

### Primeira execução: escolha do modo de privacidade
Ao iniciar pela primeira vez, o VOQ solicita a escolha do modo operacional (salvo entre reinicializações e alterável depois nas configurações):
- **Modo `Secret` (recomendado para anonimato)**: Roteia todo o tráfego pelo Tor SOCKS5 local (`127.0.0.1:9050`, Tor Browser `9150`, Orbot `9050` ou Whonix `10.152.152.10`). Se o Tor não estiver rodando, o VOQ bloqueia envios/chamadas e orienta como iniciar o Tor ou Orbot.
- **Modo `Normal`**: Conecta diretamente pela rede comum ou VPN sem exigir Tor local.

<details>
<summary><strong>Compilar do código-fonte e instaladores (macOS, Linux, Windows, Android)</strong></summary>

Requer **Go 1.26+** (criptografia em Go puro, sem CGO para HQC-128 / ML-KEM-768).

- **macOS**:
  ```bash
  ./build.sh
  ```
  Compila `voq`, `voq_darwin_arm64` e o instalador autoextraível `voq-installer-macos-arm64.sh` (instala em `~/Applications/VOQ.app` e `~/.local/bin/voq` sem `sudo`).

- **Linux**:
  ```bash
  ./build_linux.sh
  ```
  Compila `voq_linux_amd64`, `voq_linux_arm64` e os instaladores `voq-installer-linux-<arch>.sh` (instala em `~/.local/bin/voq` e `~/.local/share/applications/voq.desktop` sem `sudo`).

- **Windows**:
  ```bash
  ./build_windows.sh
  ```
  Compila `voq.exe` (`voq_windows_amd64.exe`) e o instalador Inno Setup `VOQ-Setup-x64.exe` (instala em `%LOCALAPPDATA%\Programs\VOQ\voq.exe` sem UAC).

- **Android**:
  ```bash
  ./build.sh mobile
  ./install_android.sh
  ```

</details>

<details>
<summary><strong>Diretórios de dados locais e variáveis de ambiente</strong></summary>

- **Linux / macOS**: `~/.voq` (`~/.voq-test` para builds `--test`), permissões `0700` no diretório e `0600` em `db.key`.
- **Windows**: `%LOCALAPPDATA%\VOQ` (`%LOCALAPPDATA%\VOQ-Test` para `--test`), cache WebView2 isolado em `%LOCALAPPDATA%\VOQ\webview2`.
- **Android**: Diretório privado do app + Android KeyStore.
- **Caminho personalizado**: Variável de ambiente `NOSTR_BBS_DATA_DIR` (ou `NOSTR_GOLDED_HOME` no Windows).
- Reinstalar ou desinstalar preserva os dados existentes por padrão, salvo confirmação explícita de exclusão.

</details>

---

## Documentação do usuário

| # | Guia |
| :-: | :--- |
| 1 | [Bem-vindo ao VOQ: o quê, onde e como](docs/echo/pt/01_welcome.md) |
| 2 | [Segurança do VOQ: onde, o quê e como criptografamos](docs/echo/pt/02_security.md) |
| 3 | [Modo Paranoico e OPSEC: o que ativar e o que fazer](docs/echo/pt/03_paranoid_opsec.md) |
| 4 | [FAQ: perguntas frequentes sobre o VOQ](docs/echo/pt/04_faq.md) |
| 5 | [Por que o VOQ é melhor que outros mensageiros](docs/echo/pt/05_why_voq.md) |
| 6 | [Grupos Secretos e Redes Isoladas (Network Key)](docs/echo/pt/06_secret_networks.md) |
| 7 | [Chamadas de voz, modulador e transferência segura de arquivos](docs/echo/pt/07_voice_and_files.md) |
| 8 | [Como fazer contatos com segurança e regras do eco MEET](docs/echo/pt/08_meet_etiquette.md) |

> **Quer ajudar a divulgar o VOQ?** Posts prontos, mensagens para grupos e press release: [Kit de imprensa e divulgação](docs/press/PRESS_RELEASE_pt.md).

---

## Criptografia e modelo de ameaças

<details>
<summary><strong>Primitivas criptográficas e proteções de protocolo</strong></summary>

| Componente | Primitivas e construção |
| :--- | :--- |
| **Troca de chaves híbrida (v2)** | `secp256k1` ECDH + `ML-KEM-768` (FIPS 203) + `HQC-128` (v5) combinados com `HKDF-SHA256` com separação de domínio |
| **Ratchet 1:1** | Double Ratchet com encapsulamento `ML-KEM-768` + `HQC-128` a cada passo DH, `HMAC-SHA256` e limpeza explícita de memória (`MemZero`) |
| **AEAD de mensagens** | `AES-256-GCM` com nonces aleatórios de 12 bytes e separação de domínio (`NIP-04` AES-CBC removido por completo) |
| **Envelope de metadados** | `NIP-59` Gift Wrap (`Kind 14` -> `Kind 13` -> `Kind 1059`/`20004`) com chaves efêmeras e jitter temporal aleatório |
| **Defesa contra análise de tráfego** | Bucket Padding (`512 B` a `32 KB`, passos de `2 KB` acima de `16 KB`) + Cover Traffic NIP-40 + limitador de trial-decryption |
| **Grupos secretos** | `MasterSecret` de 256 bits -> tópicos cegos `HMAC-SHA256` (`sg_*`) + `AES-256-GCM` + `RekeyGroupOnMemberLeave` |
| **Voz e transferência de arquivos** | `AES-256-GCM` sobre quadros Opus/Codec2 e chaves efêmeras de 256 bits + `SHA-256` + proteção contra Path Traversal |
| **Dados em repouso** | Criptografia por campo `AES-256-GCM` (`enc:v1:`) com `Argon2id` (`64 MB` RAM, `4` threads, salt `16 B`) e Android KeyStore |
| **OTA da cadeia de suprimentos** | Assinaturas híbridas `Ed25519 + ML-DSA-65` (FIPS 204) + hash duplo `SHA-256` / `SHA3-512` + anti-downgrade |

</details>

### Modelo de ameaças

**Projetado para resistir a:**
- **Ataques “coletar agora, decifrar depois” (HNDL)** por adversários quânticos (mitigado pelo híbrido triplo `secp256k1 + ML-KEM-768 + HQC-128`).
- **Vigilância de relays e provedores** sobre conteúdo, remetentes e tamanhos de pacote (`NIP-59`, Bucket Padding, Cover Traffic e modo `Secret` via Tor).
- **Bloqueios centralizados e intimações de metadados** (sem servidor central, sem número de telefone e sem servidores push).
- **Identificação biométrica automatizada de voz** em áudio interceptado (E2E + scrambler DSP no remetente).
- **Atualizações adulteradas** (manifestos OTA assinados com PQC e verificação anti-downgrade).

**Fora de escopo / limites conhecidos:**
- **Dispositivo ou SO comprometido**: se um invasor controla seu dispositivo, teclado ou tela, a criptografia de transporte não protege sessões ativas.
- **Adversário passivo global**: um observador que monitore nós de entrada e saída do Tor simultaneamente ainda pode realizar correlação temporal.
- **Conexão direta no modo `Normal`**: As conexões com os relays são criptografadas e protegidas por Cover Traffic em relays distribuídos, mas, como em qualquer conexão comum à internet sem Tor ou VPN, o endereço IP permanece visível na camada de rede (mas apenas para relays aleatórios cuja escolha é desconhecida de antemão por qualquer observador). Quando precisar ocultar seu IP, basta alternar para o modo `Secret` (Tor).
- **Disco de desktop sem criptografia**: sem senha mestra no desktop, `db.key` fica salvo localmente (`0600`) e o esquema/timestamps do SQLite permanecem abertos em disco. Utilize criptografia de disco completo e senha mestra forte.

---

## Licença

Copyright (c) 2026 VOQ Contributors.

O VOQ é software livre licenciado sob a **GNU General Public License v3.0 (GPL-3.0)**. Veja o texto completo em [LICENSE](LICENSE).
