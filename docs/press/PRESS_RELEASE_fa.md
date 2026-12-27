<div align="center">
  <h1>VOQ — بسته رسانه‌ای و متن‌های آماده اشتراک‌گذاری</h1>
  <p dir="rtl"><strong>می‌خواهید به معرفی VOQ کمک کنید؟ هر یک از متن‌های آماده زیر را کپی، ویرایش و منتشر کنید.</strong></p>
  <p>
    <a href="PRESS_RELEASE.md">English</a> ·
    <a href="PRESS_RELEASE_ru.md">Русский</a> ·
    <a href="PRESS_RELEASE_zh.md">中文</a> ·
    <strong>فارسی</strong> ·
    <a href="PRESS_RELEASE_es.md">Español</a> ·
    <a href="PRESS_RELEASE_de.md">Deutsch</a> ·
    <a href="PRESS_RELEASE_pt.md">Português</a>
  </p>
  <p><a href="../../README_fa.md">← بازگشت به README</a> · <a href="https://v33r1e.github.io/voq/">وب‌سایت و دانلود</a></p>
</div>

---

<div dir="rtl">

## ۱. معرفی تک‌خطی (پروفایل‌ها، دایرکتوری‌ها، لیست‌های Awesome)

```text
VOQ (Voice Over Quantum) — پیام‌رسان غیرمتمرکز پساکوانتومی (secp256k1 + ML-KEM-768 + HQC-128)، تماس صوتی Codec2 با نرخ 1.2 kbps همراه با مبدل صدا و سیستم BBS روی Nostr با حالت Tor Fail-Closed. مجوز GPL-3.0.
https://v33r1e.github.io/voq/
```

---

## ۲. پست کوتاه (Nostr، Mastodon، X / Twitter)

```text
با VOQ آشنا شوید — پیام‌رسان بدون سرور با رمزنگاری پساکوانتومی، تماس صوتی و BBS بر بستر Nostr.

• رمزنگاری پساکوانتومی سه‌لایه: secp256k1 + ML-KEM-768 + HQC-128
• حالت Tor Fail-Closed (بدون نشت به اینترنت عادی)
• تماس صوتی Codec2 با نرخ 1.2 kbps + مبدل صدای DSP لحظه‌ای
• بدون سرور مرکزی، بدون شماره تلفن، بدون سرویس اعلان Google/Apple

برای macOS، Linux، Windows، Android و ترمینال TUI · GPL-3.0
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq

#VOQ #Nostr #PostQuantum #Privacy #Tor #FOSS
```

---

## ۳. پیام برای فوروارد در گروه‌ها و به دوستان

```text
یک پروژه متن‌باز و جذاب در حوزه حریم خصوصی برای معرفی: VOQ (Voice Over Quantum).

یک پیام‌رسان غیرمتمرکز، تماس صوتی و BBS روی Nostr — بدون سرور مرکزی، بدون نیاز به شماره تلفن و بدون سرویس اعلان گوگل و اپل.

ویژگی‌های مهم:
- رمزنگاری پساکوانتومی ترکیبی سه‌لایه (secp256k1 + ML-KEM-768 + HQC-128) + Double Ratchet
- حالت داخلی Tor Fail-Closed (در حالت Secret با قطع شدن Tor تمام ترافیک مسدود می‌شود)
- تماس صوتی کم‌مصرف 1.2 kbps (Codec2) قابل استفاده روی Tor + مبدل صدای لحظه‌ای
- شبکه‌های خصوصی ایزوله با کلید ۶۴ کاراکتری و انجمن‌های سبک FidoNet
- اجرا روی macOS، Linux، Windows، Android و ترمینال (TUI)

آزاد و متن‌باز (GPL-3.0):
https://v33r1e.github.io/voq/
https://github.com/v33r1e/voq
```

---

## ۴. پست فنی (انجمن‌ها، Reddit، Hacker News)

**عنوان پیشنهادی:**
```text
VOQ — پیام‌رسان پساکوانتومی بدون سرور (ML-KEM-768 + HQC-128)، تماس صوتی 1.2 kbps روی Tor و BBS بر بستر Nostr
```

**متن:**
```text
VOQ (Voice Over Quantum) یک کلاینت بومی با زبان Go (برای macOS، Linux، Windows، Android و TUI) است که پیام‌رسانی، VoIP و BBS را مستقیماً روی رله‌های Nostr بدون سرور مرکزی، شماره تلفن یا FCM/APNs فراهم می‌کند.

جزئیات فنی:
- رمزنگاری سه‌لایه PQC: ترکیب secp256k1 ECDH + ML-KEM-768 (FIPS 203) + HQC-128 (خالص Go، بدون CGO) در هر گام Double Ratchet.
- محافظت فراداده و ترافیک: بسته‌بندی NIP-59 Gift Wrap، هم‌اندازه‌سازی Bucket Padding و تولید ترافیک پوششی Cover Traffic.
- حالت‌های حریم خصوصی: حالت Secret (Tor SOCKS5 Fail-Closed و جلوگیری از نشت IP در WebRTC) و حالت Normal (مستقیم / VPN).
- تماس صوتی و ویدئو: Opus HD و Codec2 (1200 bps) مناسب Tor و شبکه‌های ضعیف، همراه با مبدل صدای DSP و ویدئوی ASCII.
- شبکه‌های خصوصی و BBS: شبکه‌های ایزوله با کلید network_key و انجمن‌های درختی سبک FidoNet.
- امنیت به‌روزرسانی: OTA غیرمتمرکز روی Nostr با امضای پساکوانتومی Ed25519 + ML-DSA-65 (FIPS 204) و هش دوگانه SHA-256 / SHA3-512.

مجوز GNU GPL-3.0.
وب‌سایت و دانلود: https://v33r1e.github.io/voq/
مخزن کد و مدل تهدید: https://github.com/v33r1e/voq
```

---

## ۵. بیانیه مطبوعاتی / معرفی کامل برای وبلاگ

**تیتر:** انتشار VOQ (Voice Over Quantum): پیام‌رسان متن‌باز پساکوانتومی، تماس صوتی کم‌مصرف و BBS بر بستر Nostr

**خلاصه:**
VOQ یک مجموعه ارتباطی آزاد و متن‌باز تحت مجوز GNU GPL-3.0 است که برای شرایطی طراحی شده که نمی‌توان به سرورهای مرکزی، احراز هویت با شماره تلفن، سرویس‌های اعلان شرکتی یا اینترنت پرسرعت اتکا کرد. VOQ با یک کدبیس بومی Go روی macOS، Linux، Windows، Android و ترمینال (TUI) اجرا می‌شود و مستقیماً از طریق رله‌های عمومی، شخصی یا `.onion` شبکه Nostr کار می‌کند.

**رمزنگاری چندلایه:**
برای مقابله با حملات «اکنون ذخیره کن، بعداً رمزگشایی کن» و کاهش ریسک شکست یک خانواده ریاضی، VOQ تبادل کلید ترکیبی سه‌لایه (`secp256k1 + ML-KEM-768 + HQC-128`) را درون Double Ratchet پیاده‌سازی کرده است. پیام‌ها با `NIP-59` Gift Wrap، Bucket Padding و Cover Traffic محافظت می‌شوند و به‌روزرسانی‌های نرم‌افزار با امضای پساکوانتومی `Ed25519 + ML-DSA-65` (FIPS 204) راستی‌آزمایی می‌گردند.

**تماس مقاوم و شبکه‌های ایزوله:**
علاوه بر چت و گروه‌های محرمانه، موتور صوتی VOQ با کدک `Codec2` (1.2 kbps) و مبدل صدای DSP لحظه‌ای امکان تماس رمزنگاری‌شده روی Tor و خطوط ضعیف را فراهم می‌کند. تیم‌ها همچنین می‌توانند با کلید ۶۴ کاراکتری `network_key` شبکه‌های کاملاً خصوصی بسازند.

**دسترسی:**
نسخه آزاد VOQ با مجوز GNU GPL-3.0 در **https://v33r1e.github.io/voq/** و **https://github.com/v33r1e/voq** در دسترس است.

---

## ۶. مشخصات سریع (برای خبرنگاران و دایرکتوری‌ها)

| بخش | مقدار |
| :--- | :--- |
| **نام پروژه** | VOQ — Voice Over Quantum |
| **دسته‌بندی** | پیام‌رسان پساکوانتومی · VoIP رمزنگاری‌شده · Nostr BBS |
| **مجوز** | GNU General Public License v3.0 (GPL-3.0) |
| **پلتفرم‌ها** | macOS (Apple Silicon)، Linux (amd64/arm64)، Windows (x64)، Android، Terminal (TUI) |
| **تبادل کلید** | ترکیبی سه‌لایه: `secp256k1` + `ML-KEM-768` (FIPS 203) + `HQC-128` |
| **انتقال** | رله‌های Nostr (عمومی / خصوصی / `.onion`) · حالت `Secret` روی Tor Fail-Closed |
| **موتور صوتی** | Opus HD + Codec2 (1.2 kbps) + مبدل صدای DSP لحظه‌ای |
| **وب‌سایت** | `https://v33r1e.github.io/voq/` |
| **مخزن کد** | `https://github.com/v33r1e/voq` |

</div>
