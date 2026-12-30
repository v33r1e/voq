# VOQ bouwen en installeren vanuit broncode

> Talen: [English](INSTALL.md) | **Vlaams (Nederlands)**

Deze handleiding legt uit hoe u **VOQ** lokaal vanuit broncode kunt bouwen, testen en uitvoeren op **Linux**, **macOS**, **Windows** en **Android**.

Alle productiebuilds bevatten de officiële publieke verificatiesleutels van de beheerders (`go/pkg/updater/trusted_roster.json`), zodat uw zelf gebouwde client gesigneerde OTA-updates automatisch kan verifiëren, terwijl bij de eerste start een eigen lokaal Nostr-sleutelpaar wordt aangemaakt.

---

## 1. Algemene vereisten

- **Go 1.26+** (`go version`)
- **Git** en een standaard C/C++-compiler (`CGO_ENABLED=1`)
- **Tor** (optioneel, aanbevolen voor privacygerichte relay-verbindingen)

Controleer de Go-unittests voor of na het bouwen:

```bash
cd go
go test ./pkg/...
```

---

## 2. Linux (Native Desktop GUI + Installer)

### Vereisten (Ubuntu / Debian)

```bash
sudo apt-get update
sudo apt-get install -y \
  build-essential \
  pkg-config \
  libgtk-3-dev \
  libwebkit2gtk-4.0-dev \
  libopus-dev \
  libasound2-dev \
  python3 \
  gzip
```

*(Gebruik op nieuwere distributies `libwebkit2gtk-4.1-dev` wanneer `4.0` vervangen is.)*

### Bouwen

```bash
./build_linux.sh
```

### Gegenereerde bestanden

- `./voq_linux_<arch>` en `./voq_linux` — zelfstandige Desktop GUI-binary (WebKitGTK + audio + Opus)
- `./voq-installer-linux-<arch>.sh` — zelfuitpakkende Linux-installer (installeert de binary, het pictogram en het `.desktop`-startbestand)

### Optioneel: Reproduceerbare Docker-build

Indien u liever bouwt in een propere Ubuntu 22.04-container:

```bash
./build_linux.sh --docker
# Of geef de doelarchitectuur op:
./build_linux.sh --docker --arch amd64
./build_linux.sh --docker --arch arm64
```

### Uitvoeren

```bash
./voq_linux
# Of installeer voor uw gebruikersprofiel:
./voq-installer-linux-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').sh
```

---

## 3. macOS (Native Desktop GUI + Installer)

### Vereisten

- **Xcode Command Line Tools**: `xcode-select --install`
- **Go 1.26+**
- **libopus** (via Homebrew: `brew install opus pkg-config`)

### Bouwen

```bash
./build.sh
```

### Gegenereerde bestanden

- `./voq` en `./voq_darwin_<arch>` — ad-hoc gesigneerde macOS Desktop GUI-binary (WebKit + CoreAudio)
- `./voq-installer-macos-<arch>.sh` — zelfuitpakkende macOS `.app`-installer

### Uitvoeren

```bash
./voq
# Of installeer VOQ.app:
./voq-installer-macos-arm64.sh
```

---

## 4. Windows (Native Desktop GUI + Installer)

VOQ voor Windows wordt lokaal gebouwd met **MSYS2 UCRT64** (levert een zelfstandige `.exe` met WebView2 GUI, WASAPI-audio, ingebed pictogram en statisch gelinkte `libopus`, zonder externe MinGW-DLL's).

### Vereisten

1. Installeer **Go 1.26+** voor Windows (`https://go.dev/dl/`).
2. Installeer **MSYS2** (`https://www.msys2.org/`).
3. Open de **MSYS2 UCRT64**-terminal en installeer de ontwikkeltools:

```bash
pacman -Syu --noconfirm
pacman -S --needed --noconfirm \
  mingw-w64-ucrt-x86_64-gcc \
  mingw-w64-ucrt-x86_64-pkgconf \
  mingw-w64-ucrt-x86_64-opus \
  mingw-w64-ucrt-x86_64-binutils
```

4. *(Optioneel)* Installeer **Inno Setup 6** om automatisch `VOQ-Setup-x64.exe` aan te maken.
5. Zorg dat de Microsoft **WebView2 Runtime** aanwezig is (standaard aanwezig op Windows 10/11).

### Bouwen (in de MSYS2 UCRT64-shell)

```bash
export PATH="/ucrt64/bin:/c/Go/bin:$PATH"
./build_windows.sh
```

### Gegenereerde bestanden

- `./voq_windows_amd64.exe` en `./voq.exe` — zelfstandige Windows Desktop GUI-toepassing
- `./VOQ-Setup-x64.exe` — Windows-installer (wordt automatisch gebouwd wanneer Inno Setup 6 `ISCC.exe` geïnstalleerd is)

---

## 5. Android (Native APK)

### Vereisten

- **JDK 17** (`JAVA_HOME`)
- **Go 1.26+** en **`gomobile`**:
  ```bash
  go install golang.org/x/mobile/cmd/gomobile@latest
  go install golang.org/x/mobile/cmd/gobind@latest
  gomobile init
  ```
- **Android SDK** (API 35-platform + build-tools) en **Android NDK** (API 26+)
- Stel de omgevingsvariabelen in:
  ```bash
  export JAVA_HOME=/pad/naar/jdk-17
  export ANDROID_HOME=/pad/naar/android-sdk
  export ANDROID_NDK_HOME=/pad/naar/android-sdk/ndk/<versie>
  ```

### Bouwen

Productie-releasebuilds werken **fail-closed** en vereisen een expliciete Android-release-keystore (er is geen automatische terugval op `debug.keystore`):

```bash
export ANDROID_KEYSTORE_FILE=/pad/naar/uw.keystore
export ANDROID_KEYSTORE_PASSWORD=...
export ANDROID_KEY_ALIAS=...
export ANDROID_KEY_PASSWORD=...

# Standaardvariant (met PQC-gesigneerde Nostr OTA-updater) -> ./voq.apk
./scripts/build_mobile.sh
# Of via de snelkoppeling:
./build.sh android

# F-Droid-conforme variant (zonder self-updater, zonder REQUEST_INSTALL_PACKAGES) -> ./voq-fdroid.apk
./scripts/build_mobile.sh --fdroid

# Beide varianten na elkaar bouwen:
./scripts/build_mobile.sh --all-flavors
```

Voor niet-gesigneerde builds (bijv. F-Droid-buildservers die extern signeren):

```bash
./scripts/build_mobile.sh --fdroid --unsigned
```

### Gegenereerde bestanden

- `./android/app/libs/mobile.aar` — gecompileerde Go-kernbibliotheek voor JNI (`arm64-v8a` + `armeabi-v7a`)
- `./voq.apk` — standaard release Android APK (`io.github.v33r1e.voq`, R8-geoptimaliseerd, zonder debugsymbolen)
- `./voq-fdroid.apk` — F-Droid-conforme release Android APK (`io.github.v33r1e.voq`, updates via de store, zonder `REQUEST_INSTALL_PACKAGES`)

---

## 6. Build-kanalen

Alle scripts bouwen standaard het productiekanaal (`VOQ.BBS`). Om een afzonderlijke testbuild (`NOSTR.BBS`) te maken zonder productiegegevens aan te raken, geeft u `--test` mee:

```bash
./build.sh --test
./build_linux.sh --test
./build_windows.sh --test
./scripts/build_mobile.sh --test
```
