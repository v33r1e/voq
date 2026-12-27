---
id: 02_security
lang: zh
areas:
  - ZH.VOQ.ANNOUNCE
subject: "VOQ 安全架构：我们在哪里、如何加密保护你的数据"
pin: true
---
VOQ 没有任何存储消息或联系人的中心服务器。安全防护分布在多个独立层级——从密码学协议到网络传输与本地存储。

### 1. 一对一私信（NETMAIL / DM）
- **三重混合抗量子加密：** `ML-KEM-768`（FIPS 203，格密码）+ `HQC-128`（NIST 第4轮，纠错码）+ `secp256k1 ECDH` + `AES-256-GCM`。即使在量子计算时代，攻击者也必须同时攻破**全部三种**独立算法才能解密。
- **Double Ratchet + Signed Pre-Keys（Signal/OMEMO 级别）：** 支持异步密钥协商，每条消息自动轮换密钥（前向保密与泄露后恢复）。
- **社交关系图谱保护（NIP-59 Gift Wrap）：** 一次性封装信封与随机时间抖动，向中继隐藏发送者、联系关系与发信节奏。

### 2. 秘密群组与隔离网络
- **秘密群组：** 抗量子密钥交换、`AES-256-GCM`、盲周期主题（隐藏成员关系图谱）、内部信封签名、定期 **Ratchet** 以及成员退出/移出时自动 **Rekey**。
- **隔离网络（`Network Key`）：** 默认的 `VOQ.BBS` 同样使用网络密钥加密流量；自建的 64 位十六进制密钥网络对外部公共 Nostr 完全不可见。

### 3. 语音与文件
- **VoIP 与变声器：** 在 Opus HD 或超低码率 Codec2（1.2 kbps）上使用 `AES-256-GCM` 加密。开启 Tor 时强制禁用直连 P2P，绝不向对方泄露 IP。内置 **DSP 语音变声器**（赛博音高 / 机器人 / 对讲机）可防范声纹识别与语音取证。
- **文件与媒体：** 一次性密钥端到端 `AES-256-GCM` + `SHA-256` 校验、阅后即焚图片（防截屏、失焦即焚），以及附件净化（Image CDR、清除 EXIF/PDF/Office 元数据、视频重封装）。

### 4. 网络、本地存储与更新
- **网络层：** **Tor Fail-Closed Kill-Switch**（Tor 断开即阻断明网）、**Bucket Padding**、**Cover Traffic** 及防试探解密 DoS 限流。
- **本地数据库：** SQLite 全库加密（**ChaCha20 / SQLite3MultipleCiphers**）+ `Argon2id` 密钥派生；Android 端绑定 Android KeyStore。
- **应用更新（OTA）：** 双哈希校验（`SHA-256 + SHA3-512`）、抗量子混合签名（`Ed25519 + ML-DSA-65`）与防降级保护。

---
📥 **下载与安装 VOQ：** https://v33r1e.github.io/voq
