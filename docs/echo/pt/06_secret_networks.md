---
id: 06_secret_networks
lang: pt
areas:
  - PT.VOQ.GENERAL
  - PT.VOQ.ANNOUNCE
subject: "Grupos Secretos e Redes Isoladas (Network Key)"
pin: true
---
O VOQ oferece dois níveis de comunicação privada para equipes, amigos e famílias: **Grupos Secretos** dentro de uma rede e **Redes Secretas Isoladas**.

### 1. Grupos Secretos (`🔒 Grupos Secretos`)
Ideais para chat fechado e sala de voz criptografada dentro da rede atual.
- Protegidos por `MasterSecret` de 256 bits e `AES-256-GCM`.
- Usam tópicos cegos por época — de fora não é possível saber quem está no grupo.
- Rotação automática de chave (**Rekey**) quando alguém sai ou é removido: ex-membros não leem novas mensagens.
- Suportam **🎙️ Canal de Voz** criptografado integrado.

### 2. Redes Isoladas (`Network Key`)
Precisa de um «BBS de bolso» totalmente separado? Crie sua própria rede secreta.
- Gera uma chave secreta longa (`Network Key` em 64-hex ou frase forte).
- Todo o tráfego de ecos, listas e mensagens dentro da rede é cifrado com a chave de rede e fica **completamente invisível** para usuários do `VOQ.BBS` e do Nostr público.
- Crie seus próprios ecos, regras e círculo de confiança.

### Como lançar sua rede com segurança
1. Abra o seletor de redes na barra superior → **Ecossistemas e Redes Secretas**.
2. Gere uma chave aleatória (evite senhas de dicionário como `team123`).
3. Compartilhe o convite apenas por canal seguro (`NETMAIL` criptografado ou pessoalmente via QR code).
4. Nunca publique sua `Network Key` em ecos públicos ou outros mensageiros.

**Dica:** para isolamento máximo, crie um perfil dedicado à sua rede privada para nunca postar por engano em um eco público.

---
📥 **Baixar e instalar o VOQ:** https://v33r1e.github.io/voq
