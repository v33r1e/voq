# Building and Installing VOQ from Source

> Languages: **English** | [Vlaams (Nederlands)](INSTALL_nl.md)

This guide explains how to build, test, and run **VOQ** locally from source on **Linux**, **macOS**, **Windows**, and **Android**.

All production builds embed the official public maintainer verification roster (`go/pkg/updater/trusted_roster.json`) so your self-built client verifies signed OTA updates automatically while generating your own local Nostr identity keypair on first launch.

---

## 1. Common Prerequisites

- **Go 1.26+** (`go version`)
- **Git** and standard C/C++ compiler toolchain (`CGO_ENABLED=1`)
- **Tor** (optional, recommended for privacy-routed relay connections)

Verify the Go core unit tests before or after building:

```bash
cd go
go test ./pkg/...
```

---

## 2. Linux (Native Desktop GUI + Installer)

### Prerequisites (Ubuntu / Debian)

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

*(On newer distributions where `libwebkit2gtk-4.0-dev` is replaced by `4.1`, install `libwebkit2gtk-4.1-dev`.)*

### Build

```bash
./build_linux.sh
```

### Output Artifacts

- `./voq_linux_<arch>` and `./voq_linux` — standalone Desktop GUI binary (WebKitGTK + audio + Opus)
- `./voq-installer-linux-<arch>.sh` — self-extracting Linux installer (installs binary, icon, and `.desktop` launcher)

### Optional: Reproducible Docker Build

If you prefer building inside a clean Ubuntu 22.04 container:

```bash
./build_linux.sh --docker
# Or specify target architecture:
./build_linux.sh --docker --arch amd64
./build_linux.sh --docker --arch arm64
```

### Run

```bash
./voq_linux
# Or install to your user profile:
./voq-installer-linux-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').sh
```

---

## 3. macOS (Native Desktop GUI + Installer)

### Prerequisites

- **Xcode Command Line Tools**: `xcode-select --install`
- **Go 1.26+**
- **libopus** (if building with Homebrew: `brew install opus pkg-config`)

### Build

```bash
./build.sh
```

### Output Artifacts

- `./voq` and `./voq_darwin_<arch>` — ad-hoc signed macOS Desktop GUI binary (WebKit + CoreAudio)
- `./voq-installer-macos-<arch>.sh` — self-extracting macOS `.app` bundle installer

### Run

```bash
./voq
# Or install VOQ.app:
./voq-installer-macos-arm64.sh
```

---

## 4. Windows (Native Desktop GUI + Installer)

VOQ for Windows builds natively using **MSYS2 UCRT64** (producing a standalone `.exe` with WebView2 GUI, WASAPI audio, embedded icon, and statically linked `libopus` with zero external MinGW DLL dependencies).

### Prerequisites

1. Install **Go 1.26+** for Windows (`https://go.dev/dl/`).
2. Install **MSYS2** (`https://www.msys2.org/`).
3. Open the **MSYS2 UCRT64** terminal and install the build toolchain:

```bash
pacman -Syu --noconfirm
pacman -S --needed --noconfirm \
  mingw-w64-ucrt-x86_64-gcc \
  mingw-w64-ucrt-x86_64-pkgconf \
  mingw-w64-ucrt-x86_64-opus \
  mingw-w64-ucrt-x86_64-binutils
```

4. *(Optional)* Install **Inno Setup 6** to automatically package `VOQ-Setup-x64.exe`.
5. Ensure Microsoft **WebView2 Runtime** is present (preinstalled on Windows 10/11).

### Build (inside MSYS2 UCRT64 shell)

```bash
export PATH="/ucrt64/bin:/c/Go/bin:$PATH"
./build_windows.sh
```

### Output Artifacts

- `./voq_windows_amd64.exe` and `./voq.exe` — standalone Windows Desktop GUI executable
- `./VOQ-Setup-x64.exe` — Windows installer (generated automatically when Inno Setup 6 `ISCC.exe` is installed)

---

## 5. Android (Native APK)

### Prerequisites

- **JDK 17** (`JAVA_HOME`)
- **Go 1.26+** and **`gomobile`**:
  ```bash
  go install golang.org/x/mobile/cmd/gomobile@latest
  go install golang.org/x/mobile/cmd/gobind@latest
  gomobile init
  ```
- **Android SDK** (API 35 platform + build-tools) and **Android NDK** (API 26+ support)
- Export environment variables:
  ```bash
  export JAVA_HOME=/path/to/jdk-17
  export ANDROID_HOME=/path/to/android-sdk
  export ANDROID_NDK_HOME=/path/to/android-sdk/ndk/<version>
  ```

### Build

Production release builds are **fail-closed** and require an explicit Android release keystore (there is no silent fallback to `debug.keystore`):

```bash
export ANDROID_KEYSTORE_FILE=/path/to/your.keystore
export ANDROID_KEYSTORE_PASSWORD=...
export ANDROID_KEY_ALIAS=...
export ANDROID_KEY_PASSWORD=...

# Standard flavor (with PQC-signed Nostr OTA updater) -> ./voq.apk
./scripts/build_mobile.sh
# Equivalent shortcut:
./build.sh android

# F-Droid compliant flavor (zero self-updater, zero REQUEST_INSTALL_PACKAGES) -> ./voq-fdroid.apk
./scripts/build_mobile.sh --fdroid

# Build both flavors sequentially:
./scripts/build_mobile.sh --all-flavors
```

For reproducible unsigned builds (e.g., F-Droid build servers that sign externally):

```bash
./scripts/build_mobile.sh --fdroid --unsigned
```

### Output Artifacts

- `./android/app/libs/mobile.aar` — compiled Go core JNI library (`arm64-v8a` + `armeabi-v7a`)
- `./voq.apk` — standard release Android APK (`io.github.v33r1e.voq`, R8-minified, native debug symbols stripped)
- `./voq-fdroid.apk` — F-Droid compliant release Android APK (`io.github.v33r1e.voq`, store-managed updates, no `REQUEST_INSTALL_PACKAGES`)

---

## 6. Build Channels

All scripts default to the production channel (`VOQ.BBS`). To build an isolated local test-channel binary (`NOSTR.BBS`) that installs side-by-side without touching production data, pass `--test`:

```bash
./build.sh --test
./build_linux.sh --test
./build_windows.sh --test
./scripts/build_mobile.sh --test
```
