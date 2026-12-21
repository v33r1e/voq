<div align="center">
  <h1>VOQ — 媒体资料包与推广文案</h1>
  <p><strong>想帮助更多人了解 VOQ？欢迎复制、改写并分享以下现成文案。</strong></p>
  <p>
    <a href="PRESS_RELEASE.md">English</a> ·
    <a href="PRESS_RELEASE_ru.md">Русский</a> ·
    <strong>中文</strong> ·
    <a href="PRESS_RELEASE_fa.md">فارسی</a> ·
    <a href="PRESS_RELEASE_es.md">Español</a> ·
    <a href="PRESS_RELEASE_de.md">Deutsch</a> ·
    <a href="PRESS_RELEASE_pt.md">Português</a>
  </p>
  <p><a href="../../README_zh.md">← 返回 README</a> · <a href="https://v33r1e.github.io/voq/">官网与下载</a></p>
</div>

---

## 1. 一句话简介（导航站、个人简介、Awesome 列表）

```text
VOQ (Voice Over Quantum) — 基于 Nostr 的无服务器后量子加密通讯工具（secp256k1 + ML-KEM-768 + HQC-128），支持 1.2 kbps Codec2 语音、实时 DSP 变声、Tor 故障关闭模式与 FidoNet 风格 BBS。GPL-3.0。
https://v33r1e.github.io/voq/
```

---

## 2. 短帖（Nostr、Mastodon、X / Twitter）

```text
推荐 VOQ —— 基于 Nostr 的无服务器后量子加密即时通讯、语音客户端与 BBS。

• 三重混合后量子加密：secp256k1 + ML-KEM-768 + HQC-128
• 内置 Tor 故障关闭模式（杜绝明网泄露）
• 1.2 kbps Codec2 语音 + 实时 DSP 变声器
• 无中心服务器、无手机号、无 Google/Apple 推送

支持 macOS / Linux / Windows / Android / 终端 TUI · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## 3. 聊天群转发（Telegram、Signal、好友分享）

```text
分享一个值得关注的开源隐私项目：VOQ (Voice Over Quantum)。

它是一个基于 Nostr 的去中心化即时通讯、语音通话与 BBS 工具，无需中心服务器、无需手机号，也不依赖 Google/Apple 推送网关。

核心亮点：
- 三重混合后量子加密（secp256k1 + ML-KEM-768 + HQC-128）+ Double Ratchet
- 内置 Tor 故障关闭模式（Secret 模式下 Tor 断开即阻断所有外发流量）
- 低至 1.2 kbps 的 Codec2 语音通话（可在 Tor 下畅通）+ 实时变声器
- 通过 64 位十六进制 network_key 创建隔离私有网络，以及 FidoNet 风格回声讨论区
- 支持 macOS、Linux、Windows、Android 与终端 TUI

完全开源（GPL-3.0）：
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## 4. 技术社区发帖（Hacker News、Reddit、V2EX、技术论坛）

**推荐标题：**
```text
VOQ：基于 Nostr 的无服务器后量子加密通讯（ML-KEM-768 + HQC-128）、1.2 kbps Codec2 语音与 BBS
```

**正文：**
```text
VOQ (Voice Over Quantum) 是一款原生 Go 编写（macOS / Linux / Windows / Android / TUI）的去中心化通讯与 BBS 客户端，直接运行在 Nostr 中继之上，无中心服务器、无手机号绑定、无 FCM/APNs 推送。

技术要点：
- 三重混合 PQC：secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128（纯 Go，零 CGO），在 Double Ratchet 每步 DH 中轮换并自动兼容 v1。
- 元数据与流量分析防护：三层 NIP-59 Gift Wrap（Rumor -> Seal -> Wrap）、固定分桶填充（Bucket Padding）与后台 NIP-40 掩护流量（Cover Traffic）。
- 双隐私模式：Secret 模式（Tor SOCKS5 故障关闭，强制中继传输防 WebRTC IP 泄露）与 Normal 模式（直连 / VPN）。
- 极低码率语音与变声：Opus HD / Codec2 (1200 bps) 自适应切换，支持 Tor 与弱网环境，内置发送端 DSP 变声器与 ASCII 视频。
- 私有覆盖网络与 BBS：通过 64 位十六进制 network_key 隔离网络，对公共 Nostr 不可见，并支持 FidoNet 风格离线回声会议。
- 后量子供应链安全：通过 Nostr 分发的 OTA 更新采用 Ed25519 + ML-DSA-65 (FIPS 204) 混合签名与 SHA-256 / SHA3-512 双重校验。

GNU GPL-3.0 开源许可。
官网与下载：https://v33r1e.github.io/voq/
代码仓库与威胁模型：https://github.com/v33r1e/voq
```

---

## 5. 完整新闻稿 / 博客公告

**标题：** VOQ (Voice Over Quantum) 发布开源后量子加密通讯、超低码率语音与 Nostr BBS 客户端

**概要：**
VOQ 是一款采用 GNU GPL-3.0 许可的自由开源通讯套件，面向无法依赖中心服务器、手机号实名、大厂推送网关或高速带宽的环境。VOQ 使用单一原生 Go 代码库覆盖 macOS、Linux、Windows、Android 与终端（TUI），直接运行于公共、自建或 Tor `.onion` Nostr 中继之上。

**纵深防御密码学：**
为抵御“先截获、后解密”量子威胁及单一数学难题失效风险，VOQ 在 Double Ratchet 中集成了三重混合密钥封装机制（`secp256k1 + ML-KEM-768 + HQC-128`）。私聊采用三层 `NIP-59` Gift Wrap 封装、分桶填充与掩护流量；去中心化 OTA 更新则由混合后量子签名 `Ed25519 + ML-DSA-65`（FIPS 204）验证。

**高韧性语音与私有网络：**
除加密聊天与秘密群组外，VOQ 内置可降至 `Codec2` 1.2 kbps 的自适应语音引擎与实时 DSP 变声器，使语音通话在 Tor 链路与受限网络下依然可用。团队还可通过 64 位 `network_key` 建立完全隔离的私有覆盖网络与 FidoNet 风格回声讨论区。

**获取方式：**
VOQ 现已在 **https://v33r1e.github.io/voq/** 与 **https://github.com/v33r1e/voq** 以 GNU GPL-3.0 协议公开发布。

---

## 6. 快速资料表（供媒体与收录目录使用）

| 项目 | 内容 |
| :--- | :--- |
| **项目名称** | VOQ — Voice Over Quantum |
| **类别** | 后量子即时通讯 · 加密 VoIP · Nostr BBS |
| **开源协议** | GNU General Public License v3.0 (GPL-3.0) |
| **支持平台** | macOS (Apple Silicon)、Linux (amd64/arm64)、Windows (x64)、Android、Terminal (TUI) |
| **密钥交换** | 三重混合：`secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **传输层** | Nostr 中继（公共 / 私有 / `.onion`）· Tor Fail-Closed `Secret` 模式 |
| **语音引擎** | Opus HD + Codec2 (1.2 kbps) + 实时 DSP 变声器 |
| **官网** | `https://v33r1e.github.io/voq/` |
| **仓库** | `https://github.com/v33r1e/voq` |
