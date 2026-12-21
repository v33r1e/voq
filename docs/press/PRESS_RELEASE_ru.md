<div align="center">
  <h1>VOQ — Пресс-кит и тексты для распространения</h1>
  <p><strong>Хотите помочь рассказать о VOQ? Скопируйте, адаптируйте и поделитесь любым из готовых форматов ниже.</strong></p>
  <p>
    <a href="PRESS_RELEASE.md">English</a> ·
    <strong>Русский</strong> ·
    <a href="PRESS_RELEASE_zh.md">中文</a> ·
    <a href="PRESS_RELEASE_fa.md">فارسی</a> ·
    <a href="PRESS_RELEASE_es.md">Español</a> ·
    <a href="PRESS_RELEASE_de.md">Deutsch</a> ·
    <a href="PRESS_RELEASE_pt.md">Português</a>
  </p>
  <p><a href="../../README_ru.md">← Назад к README</a> · <a href="https://v33r1e.github.io/voq/">Сайт и загрузки</a></p>
</div>

---

## 1. Короткое описание в одну строку (каталоги, профили, Awesome-списки)

```text
VOQ (Voice Over Quantum) — бессерверный постквантовый мессенджер (secp256k1 + ML-KEM-768 + HQC-128), голос Codec2 1.2 кбит/с со скремблером и BBS в стиле FidoNet поверх Nostr с fail-closed режимом Tor. GPL-3.0.
https://v33r1e.github.io/voq/
```

---

## 2. Короткий пост (Nostr, Mastodon, X / Twitter)

```text
Знакомьтесь с VOQ — бессерверным постквантовым мессенджером, голосовым клиентом и BBS поверх Nostr.

• Тройной гибрид PQC: secp256k1 + ML-KEM-768 + HQC-128
• Fail-closed режим Tor (без утечек в clearnet)
• Голос Codec2 1.2 кбит/с + DSP-скремблер в реальном времени
• Без серверов, номеров телефона и push-шлюзов Google/Apple

Desktop (macOS/Linux/Windows), Android и TUI · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## 3. Сообщение для пересылки в чаты (Telegram, Signal, друзьям)

```text
Делюсь интересным open-source проектом — VOQ (Voice Over Quantum).

Это децентрализованный мессенджер, голос и BBS поверх Nostr: без центральных серверов, без регистрации по номеру телефона и без Google/Apple Push.

Что внутри:
- Тройное гибридное постквантовое шифрование (secp256k1 + ML-KEM-768 + HQC-128) + Double Ratchet
- Встроенный fail-closed режим Tor («Secret» блокирует любой трафик при обрыве Tor)
- Звонки на 1.2 кбит/с (Codec2), работающие даже через Tor + скремблер голоса в реальном времени
- Изолированные приватные сети по 64-символьному ключу и эхоконференции в духе FidoNet
- Работает на macOS, Linux, Windows, Android и в терминале (TUI)

Открытый код под GPL-3.0:
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## 4. Технический пост (Хабр, Reddit, форумы, IT-каналы)

**Заголовок:**
```text
VOQ — бессерверный постквантовый мессенджер (ML-KEM-768 + HQC-128), голос 1.2 кбит/с через Tor и BBS поверх Nostr
```

**Текст:**
```text
VOQ (Voice Over Quantum) — нативный Go-клиент (macOS, Linux, Windows, Android, TUI), объединяющий защищённый мессенджер, VoIP и BBS поверх релеев Nostr без центральных серверов, номеров телефона и FCM/APNs.

Инженерные детали:
- Тройной гибрид PQC: secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128 (чистый Go, без CGO) с ротацией на каждом шаге Double Ratchet и обратной совместимостью с v1.
- Защита метаданных и трафика: трёхуровневый NIP-59 Gift Wrap (Rumor -> Seal -> Wrap), Bucket Padding и фоновый Cover Traffic с NIP-40 expiration.
- Режимы приватности: «Secret» (Tor SOCKS5 fail-closed kill-switch + принудительный релейный транспорт без утечек IP через WebRTC) и «Normal» (прямое подключение / VPN).
- Голос и видео: адаптивный Opus HD / Codec2 (1200 bps) для Tor и 2G/EDGE, DSP-скремблер голоса на стороне отправителя и ASCII-видео.
- Приватные оверлеи и BBS: изолированные сети по 64-hex network_key, невидимые публичному Nostr, плюс древовидные эхоконференции в стиле FidoNet.
- Безопасность обновлений: децентрализованный OTA через Nostr с гибридной подписью Ed25519 + ML-DSA-65 (FIPS 204) и двойным хешем SHA-256 / SHA3-512.

Лицензия GNU GPL-3.0.
Сайт и загрузки: https://v33r1e.github.io/voq/
Репозиторий и Threat Model: https://github.com/v33r1e/voq
```

---

## 5. Полный пресс-релиз / анонс для блога

**Заголовок:** VOQ (Voice Over Quantum) — открытый постквантовый мессенджер, низкобитрейтный VoIP и BBS поверх Nostr

**Суть:**
VOQ — свободный коммуникационный комплекс под лицензией GNU GPL-3.0, созданный для сценариев, где нельзя полагаться на центральные серверы, регистрацию по номеру телефона, push-шлюзы корпораций или стабильный широкополосный интернет. Написанный на чистом Go для macOS, Linux, Windows, Android и терминала (TUI), VOQ работает напрямую поверх публичных, приватных или `.onion`-релеев Nostr.

**Эшелонированная криптография:**
Чтобы противостоять атакам «собирай сейчас, расшифруй потом» и возможному прорыву в одном классе криптографических задач, VOQ объединяет три независимых механизма обмена ключами (`secp256k1 + ML-KEM-768 + HQC-128`) внутри Double Ratchet. Личные сообщения защищены `NIP-59` Gift Wrap, выравниванием размеров пакетов и шумовым трафиком Cover Traffic. Обновления приложения распространяются по Nostr и проверяются гибридной постквантовой подписью `Ed25519 + ML-DSA-65` (FIPS 204).

**Связь в любых условиях и изолированные сети:**
Помимо чатов и секретных групп, VOQ включает голосовой движок с вокодером `Codec2` (1.2 кбит/с) для звонков через Tor и слабые каналы, встроенный DSP-скремблер голоса и ASCII-видео. Команды могут разворачивать собственные изолированные оверлейные сети по 64-символьному ключу `network_key` и использовать офлайн-эхоконференции в духе FidoNet.

**Доступность:**
VOQ доступен бесплатно под лицензией GNU GPL-3.0 на **https://v33r1e.github.io/voq/** и в репозитории **https://github.com/v33r1e/voq**.

---

## 6. Справка (для журналистов и каталогов)

| Поле | Значение |
| :--- | :--- |
| **Название** | VOQ — Voice Over Quantum |
| **Категория** | Постквантовый мессенджер · Шифрованный VoIP · Nostr BBS |
| **Лицензия** | GNU General Public License v3.0 (GPL-3.0) |
| **Платформы** | macOS (Apple Silicon), Linux (amd64/arm64), Windows (x64), Android, Terminal (TUI) |
| **Обмен ключами** | Тройной гибрид: `secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **Транспорт** | Релеи Nostr (Public / Private / `.onion`) · Tor Fail-Closed режим `Secret` |
| **Голос** | Opus HD + Codec2 (1.2 кбит/с) + DSP-скремблер в реальном времени |
| **Сайт** | `https://v33r1e.github.io/voq/` |
| **Репозиторий** | `https://github.com/v33r1e/voq` |
