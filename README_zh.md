<div align="center">
  <img src="assets/icons/voq.png" alt="VOQ 标志" width="80" height="80" />
  <h1>VOQ — Voice Over Quantum</h1>
  <p><strong>基于 Nostr 的无服务器后量子加密即时通讯、超低码率语音客户端与 BBS。</strong></p>
  <p>无中心服务器。无手机号绑定。无 Google/Apple 推送网关。</p>
  <p><strong>官网与下载：<a href="https://v33r1e.github.io/voq/">v33r1e.github.io/voq</a></strong></p>
  <p>
    <a href="README.md">English</a> ·
    <a href="README_ru.md">Русский</a> ·
    <strong>中文</strong> ·
    <a href="README_fa.md">فارسی</a> ·
    <a href="README_es.md">Español</a> ·
    <a href="README_de.md">Deutsch</a> ·
    <a href="README_pt.md">Português</a>
  </p>
  <p>
    <a href="#voq-的核心特点">为何选择 VOQ</a> ·
    <a href="#架构概览">架构</a> ·
    <a href="#横向对比">对比</a> ·
    <a href="#核心功能">功能</a> ·
    <a href="#快速开始与安装">安装</a> ·
    <a href="#用户文档">文档</a> ·
    <a href="#密码学与威胁模型">安全</a> ·
    <a href="#许可证">许可证</a>
  </p>
</div>

---

VOQ 将三层混合后量子密钥交换（`secp256k1 + ML-KEM-768 + HQC-128`）、故障关闭（Fail-Closed）Tor 传输模式、支持实时 DSP 变声的 1.2 kbps Codec2 语音以及 FidoNet 风格回声讨论区整合到单一原生 Go 代码库中，支持 macOS、Linux、Windows、Android 与终端（TUI）。

---

## VOQ 的核心特点

- **三重混合后量子加密** — 密钥协商同时结合三种数学上独立的原语：经典 `secp256k1` ECDH、格密码 `ML-KEM-768`（FIPS 203）与基于编码的 `HQC-128`。攻破机密性必须同时攻破全部三层。所有密钥均由单一 `nsec` 身份确定性派生，并自动向下兼容 v1 客户端。
- **显式隐私模式（`Secret` 与 `Normal`）** — `Secret` 模式强制全部流量经由本地 Tor SOCKS5（`9050`、`9150`、`9052` 或 Whonix 网关）传输并启用故障关闭开关：一旦 Tor 离线，所有外发消息、通话、订阅和通知将被立即阻断，绝不回退至明网。`Normal` 模式允许在无需 Tor 时使用直连或 VPN。
- **1.2 kbps 语音 + 实时 DSP 变声** — 通话可在 Opus HD 与 `Codec2`（1200 bps）声码器间切换，即便在 Tor 链路、2G/EDGE 或拥塞网络下也能保持清晰语音。内置 DSP 变声器（Robot、Deep、Radio）在编码前实时修改声道共振峰，对抗自动化声纹识别。
- **元数据与流量分析防护** — 私聊采用三层 `NIP-59` Gift Wrap（`Rumor -> Seal -> Wrap`），配合一次性密钥、随机时间戳抖动、固定分桶填充（**Bucket Padding**）与后台掩护流量生成器（**Cover Traffic**）。
- **隔离覆盖网络与 BBS 讨论区** — 除公共 Nostr 外，任何团队均可通过 64 位十六进制 `network_key` 建立对公共中继不可见的私有覆盖网络，并支持 FidoNet 风格的树状回声会议与离线阅读。
- **零中心化基础设施** — 无需注册账号、手机号、代币或区块链手续费，不依赖 Google FCM 或 Apple APNs 推送服务。客户端直连公共、自建或 `.onion` Nostr 中继。

---

## 架构概览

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

## 横向对比

| 特性 | VOQ | Signal | Session | SimpleX Chat | Matrix (Element / FluffyChat) | Telegram |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **默认端到端加密（私聊与群组）** | 是 | 是 | 是 | 是 | 部分（取决于房间设置） | 否（仅 1:1 加密聊天） |
| **后量子密码学（PQC）** | 三重混合（`ML-KEM-768` + `HQC-128`） | `PQXDH` + `SPQR` | 否 | 否 | 否 | 否 |
| **前向保密与事后恢复（1:1）** | Double Ratchet | Double Ratchet | 否 | Double Ratchet | Olm / Megolm（PCS 受限） | 仅加密聊天 |
| **无手机号 / 无 KYC** | 是（`nsec` 密钥） | 否 | 是 | 是 | 是（homeserver 账号） | 否 |
| **无中心服务器** | 是（Nostr 中继） | 否 | Oxen 节点 | 队列服务器 | 联邦 homeserver | 否 |
| **Tor 故障关闭模式** | 内置（`Secret` 模式） | 否 | 内置洋葱路由 | 外部 Orbot/Tor | 否 | 否 |
| **长度填充 + 掩护流量** | 两者皆有 | 仅填充 | 否 | 固定分块 | 否 | 否 |
| **无 FCM / APNs 推送泄露** | 是 | 否 | 可选 | 是 | 取决于客户端 | 否 |
| **1.2 kbps 语音 + 变声器** | 是 | 否 | 否 | 否 | 否 | 否 |
| **PQC 签名 OTA 更新** | `Ed25519` + `ML-DSA-65` | 应用商店 / OS | 应用商店 / OS | 应用商店 / OS | 应用商店 / OS | 应用商店 / OS |

---

## 核心功能

### 即时通讯与秘密群组
- **1:1 私聊**：Double Ratchet 在每个 DH 棘轮步进中执行 `secp256k1 + ML-KEM-768 + HQC-128` 封装，容忍中继乱序到达，并支持 v1 会话无重置平滑升级至 v2。
- **秘密群组**：基于群组级 256 位 `MasterSecret`、`HMAC-SHA256` 盲化纪元主题（`sg_*`）与 `AES-256-GCM` 加密，成员退出或被移除时自动轮换密钥。
- **阅后即焚与敏感媒体**：`/live` 内存消息阅读后即刻销毁；支持解除模糊后自动销毁（burn-after-unblur）的一次性媒体查看。
- **多配置文件**：可在同一设备上并行运行多个相互隔离的身份配置文件，各自拥有独立存储与安全策略。

### 语音通话与 ASCII 视频
- **自适应语音栈**：在 Opus HD 与 `Codec2`（1200 bps）之间按需切换，适应 Tor 电路与极低带宽链路。
- **杜绝 WebRTC IP 泄露**：在 `Secret`（Tor）模式下，语音与文件传输强制走加密中继通道，彻底禁用直连 UDP/ICE/STUN 候选地址暴露。
- **DSP 实时变声**：发送端编码前实时应用 `Robot`、`Deep`、`Radio` 声音调制。
- **ASCII 视频**：面向受限网络与终端环境的超低带宽字符流视频。

### BBS 与私有覆盖网络
- **FidoNet 风格回声会议**：跨桌面 GUI、Android 与终端 TUI 的树状讨论区、离线阅读与回声签名。
- **空间网络隔离（`network_key`）**：使用 64 位十六进制密钥创建独立覆盖网络，使房间与流量对公共 Nostr 客户端完全不可见。

### 本地存储与供应链安全
- **加密本地数据库**：敏感数据库字段采用 `Argon2id` 派生密钥与 `AES-256-GCM` 加密；Android 支持基于 KeyStore 的密钥管理，无需将 `db.key` 写入磁盘。
- **去中心化 PQC OTA 更新**：经 `Ed25519 + ML-DSA-65`（FIPS 204）混合签名的发布清单（`Kind 30099`）与 32 KB 分片（`Kind 30100`）通过 Nostr 中继分发，结合 `SHA-256` + `SHA3-512` 双重校验与严格的 `version_code` 防降级检查。

---

## 快速开始与安装

VOQ 原生支持 **macOS (Apple Silicon)**、**Linux (amd64 / arm64)**、**Windows (x64)**、**Android** 及 **终端 (TUI)**，安装与运行均无需管理员或 `sudo` 权限。

### 首次启动：选择隐私模式
首次启动时，VOQ 会引导您选择运行模式（设置会持久保存，后续可在设置中随时切换）：
- **`Secret` 模式（匿名场景推荐）**：所有流量通过本地 Tor SOCKS5（`127.0.0.1:9050`、Tor Browser `9150`、Orbot `9050` 或 Whonix `10.152.152.10`）路由。若 Tor 未运行，VOQ 将阻断发送与通话并提示启动 Tor 或 Orbot。
- **`Normal` 模式**：直接通过常规网络或 VPN 连接，无需运行本地 Tor 守护进程。

<details>
<summary><strong>从源码构建与安装包（macOS、Linux、Windows、Android）</strong></summary>

需要 **Go 1.26+**（纯 Go 密码学实现，HQC-128 与 ML-KEM-768 无需 CGO）。

- **macOS**：
  ```bash
  ./build.sh
  ```
  构建 `voq`、`voq_darwin_arm64` 以及自解压安装包 `voq-installer-macos-arm64.sh`（免 `sudo` 安装至 `~/Applications/VOQ.app` 和 `~/.local/bin/voq`）。

- **Linux**：
  ```bash
  ./build_linux.sh
  ```
  构建 `voq_linux_amd64`、`voq_linux_arm64` 及自解压安装包 `voq-installer-linux-<arch>.sh`（免 `sudo` 安装至 `~/.local/bin/voq` 和 `~/.local/share/applications/voq.desktop`）。

- **Windows**：
  ```bash
  ./build_windows.sh
  ```
  构建 `voq.exe`（`voq_windows_amd64.exe`）及 Inno Setup 安装程序 `VOQ-Setup-x64.exe`（免 UAC 安装至 `%LOCALAPPDATA%\Programs\VOQ\voq.exe`）。

- **Android**：
  ```bash
  ./build.sh mobile
  ./install_android.sh
  ```

</details>

<details>
<summary><strong>本地数据目录与环境变量覆盖</strong></summary>

- **Linux / macOS**：`~/.voq`（`--test` 构建为 `~/.voq-test`），目录权限 `0700`，`db.key` 权限 `0600`。
- **Windows**：`%LOCALAPPDATA%\VOQ`（`--test` 构建为 `%LOCALAPPDATA%\VOQ-Test`），WebView2 缓存隔离于 `%LOCALAPPDATA%\VOQ\webview2`。
- **Android**：应用私有文件目录 + Android KeyStore。
- **自定义路径**：通过环境变量 `NOSTR_BBS_DATA_DIR`（Windows 亦支持 `NOSTR_GOLDED_HOME`）覆盖。
- 重新安装或卸载默认保留现有用户数据，除非用户明确确认删除。

</details>

---

## 用户文档

| # | 指南 |
| :-: | :--- |
| 1 | [欢迎来到 VOQ：功能、分区与入门指南](docs/echo/zh/01_welcome.md) |
| 2 | [VOQ 安全架构：我们在哪里、如何加密保护你的数据](docs/echo/zh/02_security.md) |
| 3 | [偏执模式与 OPSEC 指南：该开启什么、该如何操作](docs/echo/zh/03_paranoid_opsec.md) |
| 4 | [FAQ：关于 VOQ 的常见问题解答](docs/echo/zh/04_faq.md) |
| 5 | [为什么 VOQ 优于其他即时通讯工具](docs/echo/zh/05_why_voq.md) |
| 6 | [秘密群组与隔离网络（Network Key）指南](docs/echo/zh/06_secret_networks.md) |
| 7 | [加密语音通话、变声器与安全文件传输](docs/echo/zh/07_voice_and_files.md) |
| 8 | [如何安全交友与 MEET 分区规则](docs/echo/zh/08_meet_etiquette.md) |

> **想帮助推广 VOQ？** 现成短帖、群聊转发与新闻稿见：[媒体资料包与推广文案](docs/press/PRESS_RELEASE_zh.md)。

---

## 密码学与威胁模型

<details>
<summary><strong>密码学原语与协议保护详情</strong></summary>

| 组件 | 原语与构造 |
| :--- | :--- |
| **混合密钥交换（v2）** | `secp256k1` ECDH + `ML-KEM-768`（FIPS 203）+ `HQC-128`（v5），经域分离 `HKDF-SHA256` 与抄本绑定组合 |
| **1:1 棘轮协议** | Double Ratchet，每步 DH 均执行 `ML-KEM-768` + `HQC-128` 封装，链密钥使用 `HMAC-SHA256` 并显式清零内存（`MemZero`） |
| **消息 AEAD** | `AES-256-GCM` 配合随机 12 字节 nonce 与域分离（已彻底移除旧版 `NIP-04` AES-CBC） |
| **元数据封装** | `NIP-59` Gift Wrap（`Kind 14` Rumor -> `Kind 13` Seal -> `Kind 1059`/`20004` Wrap），使用临时密钥与随机时间抖动 |
| **流量分析防护** | 固定分桶密码学填充（`512 B` 至 `32 KB`，`16 KB` 以上步进 `2 KB`）+ NIP-40 过期掩护流量 + 试探解密速率限制 |
| **秘密群组** | 256 位 `MasterSecret` -> `HMAC-SHA256` 盲化主题（`sg_*`）+ `AES-256-GCM` + `RekeyGroupOnMemberLeave` |
| **语音与文件传输** | Opus/Codec2 帧采用 `AES-256-GCM`；文件传输采用临时 256 位密钥 + `SHA-256` 校验 + 路径穿越防护 |
| **静态数据加密** | 字段级 `AES-256-GCM`（`enc:v1:`）配合 `Argon2id`（`64 MB` 内存、`4` 线程、`16 B` 盐），Android 支持 KeyStore |
| **供应链 OTA** | 混合 `Ed25519 + ML-DSA-65`（FIPS 204）清单签名 + `SHA-256` / `SHA3-512` 双重完整性校验 + 防降级 |

</details>

### 威胁模型

**设计旨在抵御：**
- **“先截获、后解密”（HNDL）量子攻击**：由三重混合 `secp256k1 + ML-KEM-768 + HQC-128` 缓解。
- **中继与 ISP 对消息内容、发送者身份及报文大小的监控**：由 `NIP-59`、Bucket Padding、Cover Traffic 与 `Secret` Tor 模式缓解。
- **中心化关停与元数据传票**：无中心服务器、无手机号、无推送网关。
- **截获音频的自动化声纹识别**：由端到端加密 + 发送端实时 DSP 变声器缓解。
- **软件更新篡改**：由 PQC 签名 Nostr OTA 清单与防降级检查缓解。

**保护范围之外 / 已知限制：**
- **终端设备或操作系统已被攻破**：若攻击者控制了您的设备、键盘或屏幕，传输加密无法保护当前会话。
- **全局被动观察者**：同时监控 Tor 入口与出口节点的对手仍可能实施端到端时序关联分析。
- **`Normal` 模式下的直连网络**：中继连接已加密，并通过分布式中继上的 Cover Traffic 混淆活动，但与任何未启用 Tor 或 VPN 的常规网络连接一样，网络层仍可见连接 IP（但仅对随机分布、外部观察者无法预先获知的中继可见）。需要隐藏 IP 时，切换至 `Secret`（Tor）模式即可。
- **未加密的桌面磁盘**：桌面端未设置主密码时，`db.key` 保存在本地（`0600`），且 SQLite 表结构与时间戳在磁盘上未加密。请配合全盘加密与强主密码使用。

---

## 许可证

Copyright (c) 2026 VOQ Contributors.

VOQ 是基于 **GNU General Public License v3.0 (GPL-3.0)** 发布的自由软件。完整许可证文本请见 [LICENSE](LICENSE)。
