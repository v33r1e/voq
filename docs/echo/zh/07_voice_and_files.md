---
id: 07_voice_and_files
lang: zh
areas:
  - ZH.VOQ.GENERAL
  - ZH.VOQ.ANNOUNCE
subject: "加密语音通话、变声器与安全文件传输"
pin: true
---
VOQ 让你无需中心服务器、不泄露 IP 地址即可进行语音通话和文件传输。

### 语音通话（VoIP）
- **双编解码器：** 网络良好时使用高清 **Opus HD**，在极弱网络、2G/EDGE 和 Tor 下自动切换至 **Codec2（1.2 kbps）**，保持通话清晰稳定。
- **端到端加密：** 每一帧语音均采用 `AES-256-GCM` 加密。
- **IP 保护：** 在**秘密模式（仅限 Tor）**下强制禁用直连 P2P UDP——通话经由中继/Tor 转发，对方无法看到你的 IP。
- **DSP 语音变声器：** 通话过程中可随时开启实时变声（**赛博音高 / 机器人 / 对讲机**），防范声纹识别与语音分析。

### 文件传输（P2P / Deadrop）
- 每个文件都使用一次性 256 位密钥（`AES-256-GCM`）加密，附带 `SHA-256` 完整性校验和路径穿越（Path Traversal）防护。
- 同时支持直连传输与中继流 / Tor 传输（不暴露 IP）。
- **附件净化（Content Security）：**
  - 接收图片通过 **Image CDR** 重建像素（消除隐藏漏洞）；
  - 发送文件自动清除 **EXIF 与 GPS 元数据**；
  - 视频经过安全重封装，PDF 与 Office 文档自动净化，严格模式下直接拦截可执行文件。

**建议：** 传输机密文件时请使用**偏执（Paranoid）**预设，并在发送前核对对方密钥指纹。

---
📥 **下载与安装 VOQ：** https://v33r1e.github.io/voq
