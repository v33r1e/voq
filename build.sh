#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if [[ "${1:-}" == "mobile" || "${1:-}" == "android" || "${1:-}" == "apk" ]]; then
    exec "${ROOT_DIR}/scripts/build_mobile.sh" "${@:2}"
fi

CHANNEL="prod"
for arg in "$@"; do
    case "$arg" in
        --test)
            CHANNEL="test"
            ;;
        -h|--help)
            cat <<USAGE
Usage: ./build.sh [options | android]
Options:
  --test    Build test channel (_test suffix)
  android   Delegate to ./scripts/build_mobile.sh (Android APK build)
USAGE
            exit 0
            ;;
        *)
            echo "Unknown option: $arg" >&2
            exit 1
            ;;
    esac
done

# Optional custom ringtone embedding
mkdir -p "${ROOT_DIR}/go/pkg/gui/web/sounds" "${ROOT_DIR}/sounds"
MUSIC_FILE=$(find "${ROOT_DIR}/music" "${ROOT_DIR}/sounds" -type f -name "*.mp3" 2>/dev/null | head -n 1 || true)
if [[ -n "${MUSIC_FILE}" && -f "${MUSIC_FILE}" ]]; then
    echo "Embedding MP3 ringtone: ${MUSIC_FILE}"
    cp -f "${MUSIC_FILE}" "${ROOT_DIR}/go/pkg/gui/web/sounds/ringtone.mp3"
    cp -f "${MUSIC_FILE}" "${ROOT_DIR}/sounds/ringtone.mp3"
fi

if [[ "$(uname -s)" == "Linux" ]]; then
    exec "${ROOT_DIR}/build_linux.sh" "$@"
elif [[ "$(uname -s)" == MINGW* || "$(uname -s)" == MSYS* || "$(uname -s)" == CYGWIN* ]]; then
    exec "${ROOT_DIR}/build_windows.sh" "$@"
fi

HOST_ARCH="$(uname -m)"
case "${HOST_ARCH}" in
    arm64|aarch64) GOARCH_TARGET="arm64" ;;
    x86_64|amd64)  GOARCH_TARGET="amd64" ;;
    *) echo "Unsupported macOS architecture: ${HOST_ARCH}" >&2; exit 1 ;;
esac

cd "${ROOT_DIR}/go"

if [[ -z "${SDKROOT:-}" ]]; then
    for sdk in \
        "/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk" \
        "/Library/Developer/CommandLineTools/SDKs/MacOSX26.sdk" \
        "/Library/Developer/CommandLineTools/SDKs/MacOSX26.5.sdk"; do
        if [[ -d "${sdk}" ]]; then
            export SDKROOT="${sdk}"
            break
        fi
    done
fi

echo "Building VOQ for macOS (${GOARCH_TARGET}) [channel=${CHANNEL}] (Desktop GUI + TUI)..."
export CGO_ENABLED=1
export CGO_CFLAGS="${CGO_CFLAGS:-} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~"
export CGO_CXXFLAGS="${CGO_CXXFLAGS:-} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~"
LDFLAGS="-s -w -X nostr_bbs/pkg/models.BuildChannel=${CHANNEL}"
if [[ -f "${ROOT_DIR}/go/cmd/nostr_golded/Info_darwin.plist" ]]; then
    LDFLAGS="${LDFLAGS} -extldflags=-Wl,-sectcreate,__TEXT,__info_plist,${ROOT_DIR}/go/cmd/nostr_golded/Info_darwin.plist"
fi

if [[ "${CHANNEL}" == "test" ]]; then
    OUT_BIN="${ROOT_DIR}/voq_test"
    ARCH_BIN="${ROOT_DIR}/voq_darwin_${GOARCH_TARGET}_test"
else
    OUT_BIN="${ROOT_DIR}/voq"
    ARCH_BIN="${ROOT_DIR}/voq_darwin_${GOARCH_TARGET}"
fi

rm -f "${OUT_BIN}" "${ARCH_BIN}"
go build -trimpath -buildvcs=false -ldflags="${LDFLAGS}" -o "${OUT_BIN}" ./cmd/nostr_golded
cp -f "${OUT_BIN}" "${ARCH_BIN}"

if command -v codesign >/dev/null 2>&1; then
    codesign --force --sign - "${OUT_BIN}" "${ARCH_BIN}" >/dev/null 2>&1 || true
fi

if [[ "${CHANNEL}" == "prod" && -x "${ROOT_DIR}/scripts/pack_installer.sh" ]]; then
    "${ROOT_DIR}/scripts/pack_installer.sh" macos "${ARCH_BIN}" "${ROOT_DIR}/voq-installer-macos-${GOARCH_TARGET}.sh"
fi

echo "Done! macOS artifacts (${CHANNEL}) in project root:"
ls -lh "${OUT_BIN}" "${ARCH_BIN}" "${ROOT_DIR}"/voq-installer-macos-* 2>/dev/null || true
