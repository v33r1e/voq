---
id: 05_why_voq
lang: zh
areas:
  - ZH.VOQ.ANNOUNCE
  - ZH.VOQ.GENERAL
subject: "为什么 VOQ 优于其他即时通讯工具"
pin: true
---
大多数通讯软件迫使你二选一：要么方便但受审查与监控，要么匿名但缺少语音、群组与抗量子保护。VOQ 将这一切集于一身。

### 对比大众通讯软件（Telegram、WhatsApp）
- **Telegram：** 普通聊天与群组默认**没有端到端加密**——全部消息与联系人关系图谱都存放在中心服务器上，且强制绑定手机号。VOQ 无服务器、无 KYC，私信与秘密群组默认端到端加密。
- **WhatsApp：** 闭源、归属 Meta 服务器、强制手机号、系统性收集元数据（谁、与谁、何时、何地）且依赖云备份。VOQ 摆脱大公司控制，通过 NIP-59 与 Tor 隐藏元数据。

### 对比隐私通讯软件
- **Signal：** 协议优秀，但服务器中心化（易被封锁）、注册必须手机号、依赖 Google/Apple 推送，且无内置 Tor Kill-Switch 或掩护流量。
- **Session：** 具备洋葱路由，但移除了 Double Ratchet（失去前向保密）且无抗量子加密。VOQ 同时具备 **Double Ratchet**（Signal/OMEMO 级别）、**ML-KEM-768 + HQC-128** 与 **Cover Traffic**。
- **SimpleX Chat：** 无固定标识符是一大优势，但尚无抗量子加密、无内置掩护流量，且依赖所选队列服务器的可用性。VOQ 的中继可互换且天然冗余。
- **Matrix（Element）：** 联邦主服务器可见完整房间与成员关系图谱，且缺乏 PQC 与 Tor 优先架构。

### VOQ 同时具备的核心优势
- **无需手机号、邮箱与中心服务器**——仅需一把 `nsec` 密钥。
- **三重抗量子防护：** 消息采用 `ML-KEM-768` + `HQC-128` + `secp256k1`，更新采用 `ML-DSA-65`。
- **Double Ratchet + 社交图谱保护：** NIP-59、盲主题、Tor Fail-Closed Kill-Switch、数据包填充与掩护流量。
- **1.2 kbps 语音（Codec2）+ DSP 变声器**，即使通过 Tor 也能清晰通话。
- **专属隔离网络（`Network Key`）** 与 BBS 回音讨论区合二为一（Desktop、Android、TUI）。

---
📥 **下载与安装 VOQ：** https://v33r1e.github.io/voq
