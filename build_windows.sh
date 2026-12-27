#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

CHANNEL="prod"
SUFFIX=""
NOGUI=false

while [[ $# -gt 0 ]]; do
    case "$1" in
        --test)
            CHANNEL="test"
            SUFFIX="_test"
            shift
            ;;
        --nogui)
            NOGUI=true
            shift
            ;;
        -h|--help)
            cat <<USAGE
Usage: ./build_windows.sh [options]
Run inside MSYS2 UCRT64 shell on Windows.
Options:
  --test    Build test channel (_test suffix)
  --nogui   Optional TUI-only build (-tags nogui; no WebView2 GUI)
USAGE
            exit 0
            ;;
        *)
            echo "Unknown option: $1" >&2
            exit 1
            ;;
    esac
done

UNAME_S="$(uname -s)"
if [[ "${UNAME_S}" != MINGW* && "${UNAME_S}" != MSYS* && "${UNAME_S}" != CYGWIN* ]]; then
    echo "Error: ./build_windows.sh must be run natively on Windows inside MSYS2 UCRT64." >&2
    echo "See INSTALL.md for MSYS2 UCRT64 setup instructions." >&2
    exit 1
fi

echo "Building VOQ for Windows AMD64 (.exe) [channel=${CHANNEL}]..."

mkdir -p "${ROOT_DIR}/go/pkg/gui/web/sounds" "${ROOT_DIR}/sounds"
MUSIC_FILE=$(find "${ROOT_DIR}/music" "${ROOT_DIR}/sounds" -type f -name "*.mp3" 2>/dev/null | head -n 1 || true)
if [[ -n "${MUSIC_FILE}" && -f "${MUSIC_FILE}" ]]; then
    echo "Embedding MP3 ringtone: ${MUSIC_FILE}"
    cp -f "${MUSIC_FILE}" "${ROOT_DIR}/go/pkg/gui/web/sounds/ringtone.mp3"
    cp -f "${MUSIC_FILE}" "${ROOT_DIR}/sounds/ringtone.mp3"
fi

OUT_NAME="voq_windows_amd64${SUFFIX}.exe"
WIN_HARDEN_LDFLAGS=""
if [[ "${CHANNEL}" == "prod" ]]; then
    WIN_HARDEN_LDFLAGS="-Wl,--dynamicbase -Wl,--nxcompat -Wl,--high-entropy-va"
fi

EXTRA_TAGS=()
LDFLAGS="-H=windowsgui -s -w -X nostr_bbs/pkg/models.BuildChannel=${CHANNEL} -extldflags '-static'"
if [[ "${NOGUI}" == "true" ]]; then
    echo "Building Windows AMD64 TUI-only [channel=${CHANNEL}]..."
    EXTRA_TAGS=(-tags nogui)
    LDFLAGS="-s -w -X nostr_bbs/pkg/models.BuildChannel=${CHANNEL}"
else
    echo "Building Windows AMD64 Desktop GUI [channel=${CHANNEL}] (MSYS2 UCRT64 + WebView2 + WASAPI + static libopus)..."
fi

(
    cd "${ROOT_DIR}/go"
    if [[ "${NOGUI}" == "false" && -f ./cmd/nostr_golded/voq_windows.rc && -f ../assets/icons/voq.ico ]] && command -v windres >/dev/null 2>&1; then
        echo "Embedding Windows icon (voq.ico -> rsrc_windows_amd64.syso)..."
        windres -i ./cmd/nostr_golded/voq_windows.rc -O coff -o ./cmd/nostr_golded/rsrc_windows_amd64.syso --include-dir=./cmd/nostr_golded
    fi

    CGO_ENABLED=1 GOOS=windows GOARCH=amd64 \
        CGO_CFLAGS="-O2 -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~" \
        CGO_CXXFLAGS="-O2 -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~" \
        CGO_LDFLAGS="${WIN_HARDEN_LDFLAGS}" \
        go build -trimpath -buildvcs=false "${EXTRA_TAGS[@]}" -ldflags="${LDFLAGS}" \
        -o "${ROOT_DIR}/${OUT_NAME}" ./cmd/nostr_golded
)

if [[ "${NOGUI}" == "false" ]] && command -v objdump >/dev/null 2>&1; then
    if objdump -p "${ROOT_DIR}/${OUT_NAME}" | grep -iE "DLL Name:.*(libopus|libgcc|libstdc\+\+|libwinpthread)"; then
        echo "Error: non-system MinGW/Opus DLL dependency detected!" >&2
        exit 1
    fi
fi

cp -f "${ROOT_DIR}/${OUT_NAME}" "${ROOT_DIR}/voq${SUFFIX}.exe"

# Optional Inno Setup installer (VOQ-Setup-x64.exe) when ISCC.exe is installed
if [[ "${CHANNEL}" == "prod" && "${NOGUI}" == "false" && -f "${ROOT_DIR}/scripts/windows/voq_setup.iss" ]]; then
    ISCC_BIN=""
    for cand in \
        "/c/Program Files (x86)/Inno Setup 6/ISCC.exe" \
        "/c/Program Files/Inno Setup 6/ISCC.exe" \
        "${LOCALAPPDATA:+$(cygpath -u "${LOCALAPPDATA}")/Programs/Inno Setup 6/ISCC.exe}"; do
        if [[ -n "${cand}" && -f "${cand}" ]]; then
            ISCC_BIN="${cand}"
            break
        fi
    done

    if [[ -n "${ISCC_BIN}" ]]; then
        APP_VERSION="$(grep -E 'CurrentAppVersionName\s*=' "${ROOT_DIR}/go/pkg/updater/manifest.go" | sed -E 's/.*"([^"]+)".*/\1/' | head -n 1 || echo "1.0.0")"
        [[ -z "${APP_VERSION}" ]] && APP_VERSION="1.0.0"
        WIN_ROOT="$(cygpath -w "${ROOT_DIR}")"
        echo "Building VOQ-Setup-x64.exe with Inno Setup (version=${APP_VERSION})..."
        MSYS2_ARG_CONV_EXCL="*" "${ISCC_BIN}" \
            "/DAppVersion=${APP_VERSION}" \
            "/DSourceBinary=${WIN_ROOT}\\${OUT_NAME}" \
            "/DOutputDirPath=${WIN_ROOT}" \
            "/DIconFile=${WIN_ROOT}\\assets\\icons\\voq.ico" \
            "${WIN_ROOT}\\scripts\\windows\\voq_setup.iss"
    else
        echo "Note: Inno Setup 6 (ISCC.exe) not found; skipping VOQ-Setup-x64.exe installer."
    fi
fi

echo "Done! Windows artifacts (${CHANNEL}) ready:"
ls -lh "${ROOT_DIR}/${OUT_NAME}" "${ROOT_DIR}/voq${SUFFIX}.exe" "${ROOT_DIR}/VOQ-Setup-x64.exe" 2>/dev/null || true
